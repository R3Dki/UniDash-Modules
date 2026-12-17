# Solar of Things

Reads a solar inverter's data from the Solar of Things cloud (solar.siseli.com), the portal of the Wi-Fi dongles
sold with many hybrid inverters: solar power, load, battery, today's energy, and every other field the inverter
sends (74 on the one it was written for). It polls every 5 minutes, as often as the dongle uploads.

It can also **load past data** into UniDash's history: a range of days, or everything back to when the inverter
started sending. After a gap (UniDash, the network or the site was down), it fills the gap by itself.

The site's API is unofficial: the module uses what the portal and community integrations use, and it can change
without notice. If the site changes, the card shows the error it gets.

## Setting it up

Add a source (*Server settings → Server sources → Add source*, or on an agent) with the `solarofthings` module:

| Setting | |
|---|---|
| Account, Password | what you log in to solar.siseli.com with. The password is a secret setting, never sent back to the browser |
| Device ID | the long number in the inverter's address on solar.siseli.com |
| Token | instead of the account and password, an `IOT-Token` taken from the site. It expires, and isn't renewed |
| Seconds between updates | default 300. Less gains nothing: the dongle uploads every 5 minutes |
| Site address | default `https://solar.siseli.com/apis`; for a proxy, or a stand-in when testing |

The login token is kept in the source's state folder until it expires. If the site refuses the account or password,
the module waits 30 minutes before trying again, so a wrong password doesn't get the account locked.

## Widgets

- **Solar**: solar, load and battery power now, battery voltage, today's energy, and a chart of power over the
  dashboard's time range.
- **Every field**: every field with its unit.
- **Load past data**: a start and end date (empty: today) and *Load past data*, or *Load everything*, and *Stop*
  while it's loading.

## Loading past data

The program asks the site for a week of samples at a time, newest first, between the 5-minute polls, and sends them
to UniDash as `{"backfill": [...]}` messages (see *Backfill* in UniDash's docs/modules.md), which saves each at its
own time. Loading everything goes back until it finds 12 weeks in a row without samples. A request survives restarts;
asking for a range twice doesn't save its samples twice. The cards show how far it got with each new sample, every
few minutes.

The site's history has fewer fields than its latest sample (25 of 74 on the inverter it was written for), so past
data covers those.

How long past data stays depends on the history settings (*Server settings → History*): to keep everything since the
inverter was installed, give this source's history no deletion time.

## History

The table keeps the main fields as columns (`pv1Power`, `load_power`, `batteryPower`, `positiveTerminalBatteryVoltage`,
`pvGeneratedEnergyOfDay` and others: see `module.json`), and every other field in `extra`, a row per field keyed by its
name, so each one charts on its own: `{ "key": "extra/value", "where": { "name": "acOutputVoltage" } }`.

## Building

`build.sh` builds `bin/linux-amd64` with cargo, and `bin/linux-arm64` and `bin/linux-arm` (Raspberry Pis) where
`cargo-zigbuild` or `cross` is installed, or the rustup targets with their linkers. `cargo test` in `collector/`
runs its tests, among them the login's signature, checked against the portal's.
