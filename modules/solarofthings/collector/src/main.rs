//! The solarofthings module's program: reads an inverter's data from the Solar of Things cloud (solar.siseli.com) and
//! prints it for UniDash, one JSON message per line.
//!
//! - No argument: logs in, prints the newest sample every `SETTING_EVERY` seconds (default 300, as often as the
//!   inverter's dongle uploads), and, between those, loads past samples a `backfill` action asked for, printing them as
//!   `{"backfill": [...]}` parts that UniDash saves to history at their own times. After a gap (UniDash or the network
//!   was down) it fills the gap the same way by itself.
//! - `backfill`: asks the running program for past samples, `ARG_FROM` to `ARG_TO` (dates, YYYY-MM-DD), or all of
//!   them back to when the inverter started sending (`ARG_ALL=true`).
//! - `cancel`: stops loading past samples.
//!
//! The site's API is unofficial (worked out by its community) and can change without notice.

use std::collections::BTreeMap;
use std::io::Write;
use std::path::PathBuf;
use std::time::{Duration, Instant};
use std::{env, fs, thread};

use base64::Engine;
use chrono::{DateTime, NaiveDate, TimeZone, Utc};
use hmac::{Hmac, Mac};
use md5::{Digest, Md5};
use serde_json::{json, Map, Value};
use sha2::Sha256;

const BASE: &str = "https://solar.siseli.com/apis"; // SETTING_BASE changes it (a proxy, or a stand-in for tests)
const APP_ID: &str = "rBrTRfAPXz";
const APP_SECRET: &[u8] = b"CJbrtLtqFES62bJ3ZW7c"; // the vendor web portal's public app credential, the same for everyone

/// COLUMNS are the fields kept as columns of the module's history (module.json's table), for its charts; every other
/// field goes in "extra", a row per field, so it keeps its history too.
const COLUMNS: &[&str] = &[
    "pv1Power", "pv1Current", "generationPower", "pvGeneratedEnergyOfDay", "load_power", "bPhaseLoadApparentPower",
    "bPhaseLoadPercentage", "batteryPower", "positiveTerminalBatteryVoltage", "positiveTerminalBatteryCurrent",
    "negativeTerminalBatteryCurrent", "bPhaseMainsVoltage", "bPhaseMainsFrequency", "fanSpeed",
];
const PART: usize = 1000; // samples per backfill message (UniDash takes up to 5000)
const CHUNK: i64 = 7 * 86400; // seconds of history asked for at once
const EMPTY_STOP: u32 = 12; // loading everything stops after this many empty chunks in a row (12 weeks)
const OLDEST: i64 = 1_420_070_400; // 2015-01-01: loading everything never asks for anything older
const GAP: i64 = 900; // a gap this long since the last sample sent is filled from history

#[derive(Debug)]
enum Fail {
    Auth,             // the token was refused: log in again
    Login(String),    // the account or password was refused
    Offline,          // the inverter isn't sending
    Other(String),
}

type Res<T> = Result<T, Fail>;

struct Cfg {
    account: String,
    password: String,
    token: String,
    device: String,
    every: u64,
    state: PathBuf,
    base: String,
}

fn cfg() -> Result<Cfg, String> {
    let get = |k: &str| env::var(k).unwrap_or_default().trim().to_string();
    let device = get("SETTING_DEVICE");
    if device.is_empty() || !device.chars().all(|c| c.is_ascii_digit()) {
        return Err("Set the device ID in the source's settings: the long number in the inverter's address on solar.siseli.com".into());
    }
    let (account, password, token) = (get("SETTING_ACCOUNT"), env::var("SETTING_PASSWORD").unwrap_or_default(), get("SETTING_TOKEN"));
    if token.is_empty() && (account.is_empty() || password.is_empty()) {
        return Err("Set the Solar of Things account and password in the source's settings (or a token)".into());
    }
    let every = get("SETTING_EVERY").parse::<u64>().unwrap_or(300).max(60);
    let state = PathBuf::from(env::var("UNIDASH_STATE").unwrap_or_else(|_| ".".into()));
    let base = get("SETTING_BASE");
    if !base.is_empty() && !base.starts_with("https://") && !base.starts_with("http://") {
        return Err("The site address must start with https://".into());
    }
    let base = if base.is_empty() { BASE.to_string() } else { base.trim_end_matches('/').to_string() };
    Ok(Cfg { account, password, token, device, every, state, base })
}

// ---- the site

struct Site {
    http: ureq::Agent,
    cfg: Cfg,
    token: String,
}

fn hex_md5(b: &[u8]) -> String {
    hex::encode(Md5::digest(b))
}

/// sign is the login request's IOT-Open-* headers, signed as the portal signs them.
fn sign(body: &str, nonce: &str) -> Vec<(&'static str, String)> {
    let mut h = vec![
        ("IOT-Open-AppID", APP_ID.to_string()),
        ("IOT-Open-Body-Hash", hex::encode(Sha256::digest(body.as_bytes()))),
        ("IOT-Open-Nonce", nonce.to_string()),
    ];
    h.sort();
    let joined = h.iter().map(|(k, v)| format!("{k}={v}")).collect::<Vec<_>>().join("&");
    let msg = base64::engine::general_purpose::STANDARD.encode(joined);
    let mut mac = Hmac::<Sha256>::new_from_slice(APP_SECRET).expect("any key length");
    mac.update(msg.as_bytes());
    h.push(("IOT-Open-Sign", hex_md5(&mac.finalize().into_bytes())));
    h
}

impl Site {
    fn new(cfg: Cfg) -> Site {
        let http = ureq::Agent::config_builder()
            .timeout_global(Some(Duration::from_secs(30)))
            .http_status_as_error(false)
            .user_agent("UniDash solarofthings module")
            .build()
            .into();
        let token = cfg.token.clone();
        Site { http, cfg, token }
    }

    fn call(&self, path: &str, body: Option<&str>, headers: &[(&str, String)], token: bool) -> Res<Value> {
        let url = format!("{}{path}", self.cfg.base);
        let res = match body {
            Some(b) => {
                let mut r = self.http.post(&url).header("Content-Type", "application/json").header("Accept-Language", "en");
                for (k, v) in headers {
                    r = r.header(*k, v);
                }
                if token {
                    r = r.header("IOT-Token", &self.token);
                }
                r.send(b)
            }
            None => {
                let mut r = self.http.get(&url).header("Accept-Language", "en");
                if token {
                    r = r.header("IOT-Token", &self.token);
                }
                r.call()
            }
        };
        let mut res = res.map_err(|e| Fail::Other(format!("Solar of Things can't be reached: {e}")))?;
        let status = res.status().as_u16();
        if status == 401 || status == 403 {
            return Err(Fail::Auth);
        }
        let text = res.body_mut().read_to_string().map_err(|e| Fail::Other(format!("reading Solar of Things' answer: {e}")))?;
        let v: Value = serde_json::from_str(&text).map_err(|_| Fail::Other(format!("Solar of Things answered {status} with something that isn't JSON")))?;
        match v["code"].as_i64() {
            Some(0) => Ok(v),
            Some(8) | Some(9) => Err(Fail::Auth),
            Some(71000) => Err(Fail::Offline),
            c => Err(Fail::Other(format!("Solar of Things error {}: {}", c.map_or("?".into(), |c| c.to_string()), v["message"].as_str().unwrap_or("")))),
        }
    }

    /// login logs in with the account and password, keeping the token in the state folder until it expires.
    fn login(&mut self, force: bool) -> Res<()> {
        if !self.cfg.token.is_empty() {
            return if force { Err(Fail::Login("the token in the settings was refused or has expired".into())) } else { Ok(()) };
        }
        let cache = self.cfg.state.join("token.json");
        if !force {
            if let Some(c) = fs::read_to_string(&cache).ok().and_then(|s| serde_json::from_str::<Value>(&s).ok()) {
                if c["exp"].as_i64().unwrap_or(0) - 300 > Utc::now().timestamp() {
                    self.token = c["token"].as_str().unwrap_or("").to_string();
                    if !self.token.is_empty() {
                        return Ok(());
                    }
                }
            }
        }
        let body = format!(r#"{{"account":{},"password":{}}}"#, json!(self.cfg.account), json!(hex_md5(self.cfg.password.as_bytes())));
        let mut nonce = [0u8; 16];
        getrandom::getrandom(&mut nonce).map_err(|e| Fail::Other(e.to_string()))?;
        let v = match self.call("/login/account", Some(&body), &sign(&body, &hex::encode(nonce)), false) {
            Err(Fail::Other(e)) if e.contains("error") => return Err(Fail::Login(e)),
            Err(Fail::Auth) => return Err(Fail::Login("the account or password was refused".into())),
            r => r?,
        };
        let d = &v["data"];
        self.token = d["accessToken"].as_str().unwrap_or("").to_string();
        if self.token.is_empty() {
            return Err(Fail::Login("Solar of Things logged in without giving a token".into()));
        }
        let exp = d["accessTokenWillExpiredAt"].as_str().and_then(|s| DateTime::parse_from_rfc3339(s).ok()).map_or(0, |t| t.timestamp());
        let _ = save(&cache, &json!({"token": self.token, "exp": exp}));
        Ok(())
    }

    /// authed runs f, logging in again once if the token was refused.
    fn authed<T>(&mut self, f: impl Fn(&Site) -> Res<T>) -> Res<T> {
        if self.token.is_empty() {
            self.login(false)?;
        }
        match f(self) {
            Err(Fail::Auth) => {
                self.login(true)?;
                f(self)
            }
            r => r,
        }
    }

    fn latest(&mut self) -> Res<Value> {
        let dev = self.cfg.device.clone();
        self.authed(|s| s.call(&format!("/deviceState/simple/state/latest/v1?deviceId={dev}"), None, &[], true))
    }

    /// history is every sample from from to to (Unix seconds), oldest first, a page of 1000 at a time.
    fn history(&mut self, from: i64, to: i64) -> Res<Vec<Value>> {
        let (dev, mut pages, mut page) = (self.cfg.device.clone(), vec![], 1);
        loop {
            let body = json!({"deviceId": dev, "count": 1000, "page": page, "fromTime": iso(from), "toTime": iso(to), "orderByTimeAsc": true}).to_string();
            let p = self.authed(|s| s.call("/deviceState/simple/attribute/record/list/v1", Some(&body), &[], true))?;
            let total = p["data"]["total"].as_i64().unwrap_or(0); // the number of pages, not of samples
            pages.push(p);
            if page >= total || page >= 1000 {
                return Ok(pages);
            }
            page += 1;
            thread::sleep(Duration::from_millis(500));
        }
    }
}

fn iso(t: i64) -> String {
    Utc.timestamp_opt(t, 0).single().unwrap_or_default().format("%Y-%m-%dT%H:%M:%S+00:00").to_string()
}

// ---- samples

/// A sample: its time (Unix seconds) and its fields, numbers as numbers and status text as text.
#[derive(Debug, PartialEq)]
struct Sample {
    t: i64,
    values: BTreeMap<String, Value>,
}

fn value(v: &Value) -> Option<Value> {
    match v {
        Value::Null => None,
        Value::String(s) if s.is_empty() => None,
        Value::String(s) => Some(s.trim().parse::<f64>().ok().filter(|n| n.is_finite()).map_or_else(|| json!(s), |n| json!(n))),
        Value::Number(_) | Value::Bool(_) => Some(v.clone()),
        _ => None,
    }
}

fn time_of(s: &str) -> Option<i64> {
    DateTime::parse_from_rfc3339(s).ok().map(|t| t.timestamp())
}

/// from_latest is the newest sample's fields and their units, leaving out those the portal hides.
fn from_latest(p: &Value) -> Option<(Sample, BTreeMap<String, String>)> {
    let d = &p["data"];
    let t = time_of(d["time"].as_str()?)?;
    let (mut values, mut units) = (BTreeMap::new(), BTreeMap::new());
    for (k, f) in d["fields"].as_object()? {
        if f["isHidden"] == json!(true) {
            continue;
        }
        if let Some(v) = value(&f["value"]) {
            values.insert(k.clone(), v);
        }
        if let Some(u) = f["unit"].as_str().filter(|u| !u.is_empty()) {
            units.insert(k.clone(), u.to_string());
        }
    }
    Some((Sample { t, values }, units))
}

/// from_history is the samples of history's pages: a column of values per field, beside the times.
fn from_history(pages: &[Value]) -> Vec<Sample> {
    let mut out = vec![];
    for p in pages {
        let pl = &p["data"]["payload"];
        let Some(times) = pl["timeSeries"].as_array() else { continue };
        for (i, t) in times.iter().enumerate() {
            let Some(t) = t.as_str().and_then(time_of) else { continue };
            let mut values = BTreeMap::new();
            if let Some(fields) = pl["fields"].as_object() {
                for (k, col) in fields {
                    if let Some(v) = col.get(i).and_then(|c| value(&c["vd"])) {
                        values.insert(k.clone(), v);
                    }
                }
            }
            out.push(Sample { t, values });
        }
    }
    out
}

/// label is a field's name for people: pv1Power is "PV1 power", load_power "Load power".
fn label(name: &str) -> String {
    let mut out = String::new();
    let mut prev_lower = false;
    for c in name.replace('_', " ").chars() {
        if c.is_ascii_uppercase() && prev_lower {
            out.push(' ');
        }
        prev_lower = c.is_ascii_lowercase() || c.is_ascii_digit();
        out.push(c.to_ascii_lowercase());
    }
    let out = out.replace("pv", "PV").replace("bms", "BMS").replace(" n ", " ");
    let out = out.strip_prefix("n ").unwrap_or(&out).to_string();
    let mut c = out.chars();
    c.next().map_or(String::new(), |f| f.to_uppercase().collect::<String>() + c.as_str())
}

/// message is a sample as UniDash keeps it: its time, the fields in COLUMNS at the top, every field in "fields" (for
/// the table of all of them), and the rest in "extra", a row each, for their history.
fn message(s: &Sample, units: &BTreeMap<String, String>) -> Map<String, Value> {
    let mut m = Map::new();
    m.insert("ts".into(), json!(Utc.timestamp_opt(s.t, 0).single().unwrap_or_default().to_rfc3339()));
    let (mut fields, mut extra) = (vec![], vec![]);
    for (k, v) in &s.values {
        if COLUMNS.contains(&k.as_str()) && v.is_number() {
            m.insert(k.clone(), v.clone());
        } else if v.is_number() {
            extra.push(json!({"name": k, "value": v}));
        } else {
            extra.push(json!({"name": k, "text": v}));
        }
        let mut f = json!({"name": k, "label": label(k), "unit": units.get(k).cloned().unwrap_or_default()});
        f[if v.is_number() { "value" } else { "text" }] = v.clone();
        fields.push(f);
    }
    m.insert("extra".into(), json!(extra));
    m.insert("fields".into(), json!(fields));
    m
}

// ---- state

fn save(path: &PathBuf, v: &Value) -> std::io::Result<()> {
    let tmp = path.with_extension("tmp");
    {
        let mut o = fs::OpenOptions::new();
        o.write(true).create(true).truncate(true);
        #[cfg(unix)]
        std::os::unix::fs::OpenOptionsExt::mode(&mut o, 0o600);
        o.open(&tmp)?.write_all(v.to_string().as_bytes())?;
    }
    fs::rename(tmp, path)
}

fn load(path: &PathBuf) -> Value {
    fs::read_to_string(path).ok().and_then(|s| serde_json::from_str(&s).ok()).unwrap_or(Value::Null)
}

/// A job loads past samples, chunk by chunk from to back to from (all: back until EMPTY_STOP empty chunks in a row).
#[derive(Debug, Clone, PartialEq)]
struct Job {
    from: i64,
    to: i64,
    all: bool,
    at: i64, // the end of the next chunk to ask for
    empty: u32,
    points: u64,
    auto: bool, // filling a gap by itself, not asked for
}

impl Job {
    fn json(&self) -> Value {
        json!({"from": self.from, "to": self.to, "all": self.all, "at": self.at, "empty": self.empty, "points": self.points, "auto": self.auto})
    }
    fn of(v: &Value) -> Option<Job> {
        Some(Job {
            from: v["from"].as_i64()?, to: v["to"].as_i64()?, all: v["all"].as_bool().unwrap_or(false), at: v["at"].as_i64()?,
            empty: v["empty"].as_u64().unwrap_or(0) as u32, points: v["points"].as_u64().unwrap_or(0), auto: v["auto"].as_bool().unwrap_or(false),
        })
    }
    /// next is the next chunk to ask for, or None when it's done.
    fn next(&self) -> Option<(i64, i64)> {
        let floor = if self.all { OLDEST } else { self.from };
        if self.at <= floor || self.all && self.empty >= EMPTY_STOP {
            return None;
        }
        Some(((self.at - CHUNK).max(floor), self.at))
    }
    /// took moves it past a chunk that held n samples.
    fn took(&mut self, from: i64, n: usize) {
        self.at = from;
        self.points += n as u64;
        self.empty = if n == 0 { self.empty + 1 } else { 0 };
    }
}

fn day(s: &str) -> Option<i64> {
    NaiveDate::parse_from_str(s.trim(), "%Y-%m-%d").ok().map(|d| d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp())
}

/// ask is the backfill action: it leaves a job for the running program, which picks it up within a few seconds.
fn ask(state: &PathBuf) -> Result<String, String> {
    let arg = |k: &str| env::var(format!("ARG_{k}")).unwrap_or_default();
    let all = matches!(arg("ALL").trim(), "true" | "1" | "yes" | "on");
    let now = Utc::now().timestamp();
    let (from, to) = if all {
        (OLDEST, now)
    } else {
        let from = day(&arg("FROM")).ok_or("Give a start date (YYYY-MM-DD), or ask for all of it")?;
        let to = if arg("TO").trim().is_empty() { now } else { day(&arg("TO")).ok_or("The end date must be YYYY-MM-DD")? + 86400 };
        (from, to.min(now))
    };
    if from >= to {
        return Err("The start must be before the end".into());
    }
    let job = Job { from, to, all, at: to, empty: 0, points: 0, auto: false };
    save(&state.join("job.json"), &job.json()).map_err(|e| format!("can't save the request: {e}"))?;
    Ok(if all {
        "Loading all past data, newest first, in the background. The card shows how far it got.".into()
    } else {
        format!("Loading {} to {} in the background. The card shows how far it got.", iso(from)[..10].to_string(), iso(to - 1)[..10].to_string())
    })
}

// ---- running

fn out(m: &Value) {
    let mut o = std::io::stdout().lock();
    let _ = writeln!(o, "{m}");
    let _ = o.flush();
}

fn run(cfg: Cfg) -> ! {
    let state = cfg.state.clone();
    let every = Duration::from_secs(cfg.every);
    let mut site = Site::new(cfg);
    let mut units: BTreeMap<String, String> = serde_json::from_value(load(&state.join("units.json"))).unwrap_or_default();
    let mut last = load(&state.join("last.json"))["t"].as_i64().unwrap_or(0);
    loop {
        let started = Instant::now();
        let mut msg = Map::new();
        let mut error = String::new();
        match site.latest() {
            Ok(p) => match from_latest(&p) {
                Some((s, u)) => {
                    if u != units {
                        units = u;
                        let _ = save(&state.join("units.json"), &json!(units));
                    }
                    // after a gap, fill it from history (unless a job is running: it may cover it)
                    if last > 0 && s.t - last > GAP && Job::of(&load(&state.join("job.json"))).is_none() {
                        let job = Job { from: last + 1, to: s.t, all: false, at: s.t, empty: 0, points: 0, auto: true };
                        let _ = save(&state.join("job.json"), &job.json());
                    }
                    if s.t > last {
                        last = s.t;
                        let _ = save(&state.join("last.json"), &json!({"t": last}));
                    }
                    msg = message(&s, &units);
                    msg.insert("online".into(), json!(true));
                }
                None => error = "Solar of Things answered without a sample".into(),
            },
            Err(Fail::Offline) => {
                msg.insert("online".into(), json!(false));
                error = "The inverter isn't sending data to Solar of Things (it's offline)".into();
            }
            Err(Fail::Login(e)) => {
                // waiting long before trying again, so a wrong password doesn't get the account locked
                out(&json!({"error": format!("Can't log in to Solar of Things: {e}. Trying again in 30 minutes."), "online": false}));
                thread::sleep(Duration::from_secs(1800));
                continue;
            }
            Err(e) => error = describe(&e),
        }
        // how loading past data goes: with the newest sample, as a message of its own would become the latest one
        if let Some(j) = Job::of(&load(&state.join("job.json"))) {
            msg.insert("loading".into(), progress(&j));
            if let Some(e) = load(&state.join("job-error.json"))["error"].as_str() {
                msg.insert("loadError".into(), json!(e));
            }
        } else if let Some(n) = load(&state.join("done.json"))["points"].as_u64() {
            msg.insert("loading".into(), json!({"state": "done", "points": n}));
            msg.insert("loaded".into(), json!(format!("Loaded {n} past samples")));
            let _ = fs::remove_file(state.join("done.json")); // said once
        }
        if !error.is_empty() {
            msg.insert("error".into(), json!(error));
        }
        out(&Value::Object(msg));
        // until the next poll: past samples, a chunk at a time, if a job asks for them; a new job starts within seconds
        while started.elapsed() + Duration::from_secs(40) < every {
            let Some(mut j) = Job::of(&load(&state.join("job.json"))) else {
                thread::sleep(Duration::from_secs(5));
                continue;
            };
            let Some((from, to)) = j.next() else {
                let _ = fs::remove_file(state.join("job.json"));
                let _ = fs::remove_file(state.join("job-error.json"));
                if !j.auto {
                    let _ = save(&state.join("done.json"), &json!({"points": j.points}));
                }
                continue;
            };
            match site.history(from, to) {
                Ok(pages) => {
                    let samples = from_history(&pages);
                    for part in samples.chunks(PART) {
                        out(&json!({"backfill": part.iter().map(|s| Value::Object(message(s, &units))).collect::<Vec<_>>()}));
                    }
                    j.took(from, samples.len());
                    if Job::of(&load(&state.join("job.json"))).is_some() { // not cancelled meanwhile
                        let _ = save(&state.join("job.json"), &j.json());
                        let _ = fs::remove_file(state.join("job-error.json"));
                    }
                    thread::sleep(Duration::from_secs(2));
                }
                Err(e) => {
                    let _ = save(&state.join("job-error.json"), &json!({"error": format!("Loading past data: {}", describe(&e))}));
                    thread::sleep(Duration::from_secs(60)); // and again after that
                }
            }
        }
        thread::sleep(every.saturating_sub(started.elapsed()));
    }
}

fn progress(j: &Job) -> Value {
    json!({"state": "running", "from": if j.all { "the start".to_string() } else { iso(j.from)[..10].to_string() },
        "to": iso(j.to)[..10].to_string(), "at": iso(j.at)[..10].to_string(), "points": j.points, "auto": j.auto})
}

fn describe(e: &Fail) -> String {
    match e {
        Fail::Auth => "the login was refused".into(),
        Fail::Login(s) | Fail::Other(s) => s.clone(),
        Fail::Offline => "the inverter is offline".into(),
    }
}

fn main() {
    let action = env::args().nth(1).unwrap_or_default();
    let state = PathBuf::from(env::var("UNIDASH_STATE").unwrap_or_else(|_| ".".into()));
    match action.as_str() {
        "" => match cfg() {
            Ok(c) => run(c),
            Err(e) => {
                eprintln!("{e}");
                std::process::exit(1)
            }
        },
        "backfill" => match ask(&state) {
            Ok(s) => println!("{s}"),
            Err(e) => {
                println!("{e}");
                std::process::exit(1)
            }
        },
        "cancel" => {
            let _ = fs::remove_file(state.join("job.json"));
            println!("Stopped loading past data.");
        }
        a => {
            eprintln!("unknown action {a}");
            std::process::exit(2)
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn signs_as_the_portal() {
        // computed with the other chat's sot.py (Python) for the same body and nonce
        let body = r#"{"account":"a@example.com","password":"5f4dcc3b5aa765d61d8327deb882cf99"}"#;
        let h = sign(body, "00112233445566778899aabbccddeeff");
        assert_eq!(h.last().unwrap().0, "IOT-Open-Sign");
        assert_eq!(h.last().unwrap().1, "dcb87b120ce97be1b3e1592bc92d982b");
    }

    #[test]
    fn reads_history_and_latest() {
        let h = json!({"code": 0, "data": {"page": 1, "count": 2, "total": 1, "payload": {
            "timeSeries": ["2026-12-16T21:29:26Z", "2026-12-16T21:24:25Z"],
            "fields": {"pv1Power": [{"vd": "1.5"}, {"vd": "0.0"}], "mode": [{"vd": "Battery Mode"}, {"vd": ""}]}}}});
        let s = from_history(&[h]);
        assert_eq!(s.len(), 2);
        assert_eq!(s[0].values["pv1Power"], json!(1.5));
        assert_eq!(s[0].values["mode"], json!("Battery Mode"));
        assert!(!s[1].values.contains_key("mode"));
        let l = json!({"code": 0, "data": {"time": "2026-12-16T21:29:26Z", "fields": {
            "pv1Power": {"value": 0, "unit": "W", "isHidden": null}, "h": {"value": 1, "isHidden": true}}}});
        let (s, u) = from_latest(&l).unwrap();
        assert_eq!(s.values.len(), 1);
        assert_eq!(u["pv1Power"], "W");
    }

    #[test]
    fn messages_split_columns_and_the_rest() {
        let s = Sample { t: 1797456566, values: BTreeMap::from([("pv1Power".into(), json!(1.5)), ("fanSpeed".into(), json!(3)),
            ("nStateMachineStatus".into(), json!("Battery Mode")), ("acOutputVoltage".into(), json!(230))]) };
        let m = message(&s, &BTreeMap::from([("pv1Power".into(), "W".into())]));
        assert_eq!(m["pv1Power"], json!(1.5));
        assert!(m.get("acOutputVoltage").is_none());
        assert_eq!(m["extra"].as_array().unwrap().len(), 2);
        assert_eq!(m["fields"].as_array().unwrap().len(), 4);
        assert_eq!(m["ts"], json!("2026-12-16T21:29:26+00:00"));
        assert_eq!(label("pv1Power"), "PV1 power");
        assert_eq!(label("load_power"), "Load power");
        assert_eq!(label("nStateMachineStatus"), "State machine status");
    }

    #[test]
    fn jobs_walk_back_and_stop() {
        let mut j = Job { from: 1000, to: 1000 + 2 * CHUNK + 5, all: false, at: 1000 + 2 * CHUNK + 5, empty: 0, points: 0, auto: false };
        let mut chunks = 0;
        while let Some((f, t)) = j.next() {
            assert!(f < t && f >= 1000);
            j.took(f, 10);
            chunks += 1;
        }
        assert_eq!((chunks, j.points), (3, 30));
        let mut all = Job { from: OLDEST, to: OLDEST + 100 * CHUNK, all: true, at: OLDEST + 100 * CHUNK, empty: 0, points: 0, auto: false };
        let mut n = 0;
        while let Some((f, _)) = all.next() {
            all.took(f, if n < 3 { 5 } else { 0 });
            n += 1;
        }
        assert_eq!(n, 3 + EMPTY_STOP as usize);
        assert_eq!(Job::of(&all.json()), Some(all));
    }
}
