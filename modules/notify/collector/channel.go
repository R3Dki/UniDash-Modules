package main

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// kinds are the channel types, as the rows' columns name them and in the order the form offers them.
var kinds = []string{"ntfy", "telegram", "discord", "slack", "gotify", "matrix", "pushover", "email", "webhook"}

var (
	nameRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`) // channels' and secrets' names, as on-call checks them
	refRe    = regexp.MustCompile(`\$\{([A-Za-z0-9_.-]{1,64})\}`)
	topicRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	chatRe   = regexp.MustCompile(`^(@?[A-Za-z0-9_-]+)$`)
	keyRe    = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	tokenRe  = regexp.MustCompile(`^[A-Za-z0-9:_-]+$`)
	mailRe   = regexp.MustCompile(`^[A-Za-z0-9._+=-]+@[A-Za-z0-9._+=-]+$`)
	roomRe   = regexp.MustCompile(`^[#!][^:\s]+:\S+$`)
	schemeRe = regexp.MustCompile(`^[a-z+]+$`)
)

// channel is one channel ready to send to: its values with the secrets put in.
type channel struct {
	Name, Kind string
	Server     string // ntfy, gotify, matrix: scheme://host[:port][/path], without a / at the end
	Topic      string // ntfy
	User       string // ntfy, email and webhook: a login; pushover: the user key
	Password   string
	Token      string // telegram, gotify, matrix, pushover (the app's), slack (a bot's)
	Chat       string // telegram's chat, slack's channel, matrix's room
	URL        string // discord, slack (an incoming webhook), webhook
	Callbacks  bool   // telegram: buttons answer through the bot's webhook
	viaURL     bool   // a webhook whose URL is a service's: it sends in that service's format
	Host       string // email
	Port       int
	Security   string // email: starttls, tls or none
	From       string
	To         []string
	secrets    []string // what to hide in its errors
}

// field reads a text from a row's object: texts, numbers and switches as they're written.
func field(f map[string]any, key string) string {
	switch v := f[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

// build makes a channel of a kind from its fields. look finds a secret by name for ${name}.
func build(name, kind string, f map[string]any, look func(string) (string, bool)) (*channel, error) {
	c := &channel{Name: name, Kind: kind}
	var bad error
	get := func(key string, secret bool) string {
		raw := field(f, key)
		if bad != nil || raw == "" {
			return ""
		}
		v := refRe.ReplaceAllStringFunc(raw, func(ref string) string {
			n := ref[2 : len(ref)-1]
			s, ok := look(n)
			if !ok && bad == nil {
				bad = fmt.Errorf("there's no secret named %s: add %s=… to Secrets", n, n)
			}
			if len(s) > 3 {
				c.secrets = append(c.secrets, s)
			}
			return s
		})
		if secret && len(v) > 3 {
			c.secrets = append(c.secrets, v)
		}
		return v
	}
	need := func(v, what string) {
		if v == "" && bad == nil {
			bad = fmt.Errorf("it needs %s", what)
		}
	}
	switch kind {
	case "ntfy":
		c.Server, c.Topic = cmpOr(get("server", false), "https://ntfy.sh"), get("topic", false)
		c.User, c.Password = get("user", false), get("password", true)
		need(c.Topic, "a topic")
		if bad == nil && !topicRe.MatchString(c.Topic) {
			bad = errors.New("a topic is letters, digits, - and _")
		}
	case "telegram":
		c.Token, c.Chat, c.Callbacks = get("token", true), get("chat", false), f["callbacks"] == true
		need(c.Token, "the bot token")
		need(c.Chat, "a chat")
		if bad == nil && !tokenRe.MatchString(c.Token) {
			bad = errors.New("the bot token isn't valid")
		}
		if bad == nil {
			bad = checkChat(c.Chat)
		}
	case "discord":
		c.URL = get("webhook", true)
		need(c.URL, "the webhook URL")
	case "slack":
		c.URL, c.Token, c.Chat = get("webhook", true), get("token", true), get("channel", false)
		if c.Token != "" {
			need(c.Chat, "the channel's id")
		} else {
			need(c.URL, "a webhook URL or a bot token")
		}
	case "gotify":
		c.Server, c.Token = get("server", false), get("token", true)
		need(c.Server, "the server")
		need(c.Token, "the app token")
	case "matrix":
		c.Server, c.Token, c.Chat = get("server", false), get("token", true), get("room", false)
		need(c.Server, "the homeserver")
		need(c.Token, "the access token")
		need(c.Chat, "a room")
		if bad == nil && !roomRe.MatchString(c.Chat) {
			bad = errors.New("a Matrix room is like #alerts:example.org or !AbCdEf:example.org")
		}
	case "pushover":
		c.Token, c.User = get("token", true), get("user", false)
		need(c.Token, "the app token")
		need(c.User, "the user key")
		if bad == nil && (!keyRe.MatchString(c.Token) || !keyRe.MatchString(c.User)) {
			bad = errors.New("Pushover keys are letters and digits")
		}
	case "email":
		c.Host, c.Security = get("server", false), cmpOr(get("security", false), "starttls")
		c.User, c.Password, c.From = get("user", false), get("password", true), get("from", false)
		if c.From == "" && strings.Contains(c.User, "@") {
			c.From = c.User
		}
		need(c.Host, "the mail server")
		if bad == nil && !slices.Contains([]string{"starttls", "tls", "none"}, c.Security) {
			bad = errors.New("security is starttls, tls or none")
		}
		if p := get("port", false); p != "" && bad == nil {
			if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
				bad = errors.New("the port is a number from 1 to 65535")
			} else {
				c.Port = n
			}
		}
		if bad == nil && !mailRe.MatchString(c.From) {
			bad = errors.New("it needs the sender's address, like you@example.com")
		}
		if bad == nil {
			c.To, bad = addresses(cmpOr(get("to", false), c.From))
		}
	case "webhook":
		c.URL, c.User, c.Password = get("url", false), get("user", false), get("password", true)
		need(c.URL, "the URL")
	case "":
		return nil, errors.New("pick what it sends through")
	default:
		return nil, fmt.Errorf("unknown channel type: %s", kind)
	}
	if bad != nil {
		return nil, bad
	}
	var err error
	if c.Server, err = httpURL(c.Server, "the server", true); err != nil {
		return nil, err
	}
	if c.URL, err = httpURL(c.URL, "the URL", false); err != nil {
		return nil, err
	}
	if kind == "webhook" {
		c.recognize()
	}
	if u, _ := url.Parse(c.URL); u != nil { // a webhook's key may be in its path or query, which answers can quote
		for _, s := range []string{u.RawQuery, strings.TrimPrefix(u.EscapedPath(), "/")} {
			if len(s) > 3 {
				c.secrets = append(c.secrets, s)
			}
		}
	}
	for _, s := range []string{c.User, c.Password} {
		if strings.ContainsAny(s, "\r\n") {
			return nil, errors.New("the user or password has a line break")
		}
	}
	return c, nil
}

// recognize makes a webhook whose URL is a service's (Discord's, Slack's, a Telegram bot's sendMessage, ntfy.sh's,
// Gotify's message?token=) send in that service's format: the generic JSON would be an empty message to them.
func (c *channel) recognize() {
	u, err := url.Parse(c.URL)
	if err != nil {
		return
	}
	host, q := strings.ToLower(u.Hostname()), u.Query()
	switch {
	case (host == "discord.com" || host == "discordapp.com" || strings.HasSuffix(host, ".discord.com")) && strings.HasPrefix(u.Path, "/api/webhooks/"):
		c.Kind = "discord"
	case host == "hooks.slack.com" && strings.HasPrefix(u.Path, "/services/"):
		c.Kind = "slack"
	case host == "api.telegram.org" && strings.HasPrefix(u.Path, "/bot") && strings.HasSuffix(u.Path, "/sendMessage"):
		token := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/bot"), "/sendMessage")
		if !tokenRe.MatchString(token) || checkChat(q.Get("chat_id")) != nil {
			return
		}
		c.Kind, c.Token, c.Chat = "telegram", token, q.Get("chat_id")
	case host == "ntfy.sh" && topicRe.MatchString(strings.Trim(u.Path, "/")):
		c.Kind, c.Server, c.Topic = "ntfy", "https://ntfy.sh", strings.Trim(u.Path, "/")
	case strings.HasSuffix(u.Path, "/message") && q.Get("token") != "" && len(q) == 1:
		c.Kind, c.Server, c.Token = "gotify", u.Scheme+"://"+u.Host+strings.TrimSuffix(u.Path, "/message"), q.Get("token")
	default:
		return
	}
	c.viaURL = true
}

// secretFields are a kind's fields that hold secrets, kept out of the records. An ntfy topic on ntfy.sh without a
// password is one: anyone who knows it reads it.
func secretFields(kind string, f map[string]any) []string {
	switch kind {
	case "ntfy":
		if u, err := url.Parse(field(f, "server")); field(f, "password") == "" && (field(f, "server") == "" || err == nil && u.Hostname() == "ntfy.sh") {
			return []string{"password", "topic"}
		}
		return []string{"password"}
	case "telegram", "gotify", "matrix", "pushover":
		return []string{"token"}
	case "discord":
		return []string{"webhook"}
	case "slack":
		return []string{"webhook", "token"}
	case "email":
		return []string{"password"}
	case "webhook":
		return []string{"url", "password"}
	}
	return nil
}

// httpURL checks an http:// or https:// address; bare takes one without a scheme as https://.
func httpURL(s, what string, bare bool) (string, error) {
	if s == "" {
		return "", nil
	}
	if bare && !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" || strings.ContainsAny(s, " \t\r\n") {
		return "", fmt.Errorf("%s isn't an http:// or https:// address", what)
	}
	return strings.TrimRight(s, "/"), nil
}

func checkChat(chat string) error {
	if !chatRe.MatchString(chat) {
		return errors.New("a Telegram chat is its id, like 987654321, or @channelname")
	}
	return nil
}

// addresses reads email addresses separated by commas.
func addresses(s string) ([]string, error) {
	var out []string
	for _, a := range strings.Split(s, ",") {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		if !mailRe.MatchString(a) {
			return nil, errors.New("an address to send to isn't valid")
		}
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, errors.New("it needs an address to send to")
	}
	return out, nil
}

// address sends to a person's address on the channel instead of its own, for on-call's contact routes.
func (c *channel) address(addr string) error {
	switch c.Kind {
	case "ntfy":
		if !topicRe.MatchString(addr) {
			return errors.New("an ntfy topic is letters, digits, - and _")
		}
		c.Topic = addr
	case "telegram":
		if err := checkChat(addr); err != nil {
			return err
		}
		c.Chat = addr
	case "matrix":
		if !roomRe.MatchString(addr) {
			return errors.New("a Matrix room is like #alerts:example.org or !AbCdEf:example.org")
		}
		c.Chat = addr
	case "pushover":
		if !keyRe.MatchString(addr) {
			return errors.New("Pushover keys are letters and digits")
		}
		c.User = addr
	case "email":
		to, err := addresses(addr)
		if err != nil {
			return errors.New("the address isn't a valid email address")
		}
		c.To = to
	default:
		return fmt.Errorf("a %s channel has no address of a person: give them a channel of their own", c.Kind)
	}
	return nil
}

// fromURL reads a channel written as a URL, as the old Channels setting and on-call's channels of a person's own
// have them: its kind and the fields a row of that kind has.
func fromURL(raw string) (kind string, f map[string]any, err error) {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return "", nil, errors.New("not a channel URL: write it like ntfy://ntfy.sh/topic")
	}
	base, plain := strings.CutSuffix(scheme, "+http")
	switch scheme {
	case "ntfy", "ntfy+http", "telegram", "discord", "slack", "gotify", "gotify+http", "matrix", "matrix+http", "pushover",
		"smtp", "smtps", "smtp+plain", "webhook", "webhook+http":
	default:
		if !schemeRe.MatchString(scheme) {
			return "", nil, errors.New("unknown channel type")
		}
		return "", nil, fmt.Errorf("unknown channel type: %s", scheme)
	}
	if strings.ContainsAny(raw, " \t\r\n\"'\\<>") || strings.ContainsFunc(raw, func(r rune) bool { return r < 32 || r == 127 }) {
		return "", nil, errors.New("spaces, quotes, < > and backslashes must be percent-encoded")
	}
	proto := "https://"
	if plain {
		proto = "http://"
	}
	rest, query, _ := strings.Cut(rest, "?")
	all := rest
	host, path, _ := strings.Cut(rest, "/")
	userinfo := ""
	if i := strings.LastIndex(host, "@"); i >= 0 {
		userinfo, host = host[:i], host[i+1:]
	}
	u, p, _ := strings.Cut(userinfo, ":")
	user, pass := unescape(u), unescape(p)
	f = map[string]any{}
	set := func(k, v string) {
		if v != "" {
			f[k] = v
		}
	}
	shape := func(ok bool, like string) {
		if !ok && err == nil {
			err = errors.New("write it like " + like)
		}
	}
	kind = base
	switch base {
	case "ntfy":
		shape(host != "" && path != "", "ntfy://ntfy.sh/topic")
		dir, topic := "", path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			dir, topic = "/"+path[:i], path[i+1:]
		}
		set("server", proto+host+dir)
		set("topic", topic)
		set("user", user)
		set("password", pass)
	case "telegram":
		token, chat, _ := strings.Cut(all, "@")
		shape(strings.Contains(all, "@") && token != "" && chat != "", "telegram://123456:ABC-token@chat-id")
		set("token", token)
		set("chat", chat)
		if slices.Contains(strings.Split(query, "&"), "callbacks=1") {
			f["callbacks"] = true
		}
	case "discord":
		shape(host != "" && path != "", "discord://<webhook id>/<token>")
		set("webhook", "https://discord.com/api/webhooks/"+host+"/"+path)
	case "slack":
		if strings.HasPrefix(userinfo, "xox") { // a bot token and a channel: Slack's Web API, which also takes files
			shape(host != "" && path == "", "slack://xoxb-your-bot-token@C0123456789")
			set("token", userinfo)
			set("channel", host)
		} else {
			shape(path != "", "slack://T000/B000/XXXX")
			set("webhook", "https://hooks.slack.com/services/"+all)
		}
	case "gotify":
		shape(host != "" && path != "", "gotify://gotify.example.com/<app token>")
		dir, token := "", path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			dir, token = "/"+path[:i], path[i+1:]
		}
		set("server", proto+host+dir)
		set("token", token)
	case "matrix":
		token := cmpOr(pass, user)
		shape(host != "" && path != "" && token != "", "matrix://user:token@matrix.example.org/#room:example.org")
		set("server", proto+host)
		set("token", token)
		set("room", unescape(path))
	case "pushover":
		shape(userinfo != "" && host != "", "pushover://<user key>@<app token>")
		set("user", userinfo)
		set("token", host)
	case "smtp", "smtps", "smtp+plain":
		kind = "email"
		set("security", map[string]string{"smtp": "starttls", "smtps": "tls", "smtp+plain": "none"}[scheme])
		h, port := host, ""
		if i := strings.LastIndex(host, ":"); i >= 0 && !strings.HasSuffix(host, "]") {
			h, port = host[:i], host[i+1:]
		}
		shape(h != "", "smtp://user:pass@smtp.example.com/?from=a@b&to=c@d")
		set("server", strings.Trim(h, "[]"))
		set("port", port)
		set("user", user)
		set("password", pass)
		for _, kv := range strings.Split(query, "&") {
			if k, v, _ := strings.Cut(kv, "="); k == "from" || k == "to" {
				set(k, unescape(v))
			}
		}
	case "webhook":
		shape(host != "", "webhook://example.com/path")
		if query != "" {
			path += "?" + query
		}
		set("url", proto+host+"/"+path)
		set("user", user)
		set("password", pass)
	}
	if err != nil {
		return "", nil, err
	}
	if port, ok := f["port"].(string); ok {
		if n, e := strconv.Atoi(port); e == nil {
			f["port"] = float64(n)
		}
	}
	return kind, f, nil
}

// unescape turns %XX back into bytes (a + stays a +: it's common in email addresses).
func unescape(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

// kindNames are the kinds as people read them.
var kindNames = map[string]string{"ntfy": "ntfy", "telegram": "Telegram", "discord": "Discord", "slack": "Slack", "gotify": "Gotify",
	"matrix": "Matrix", "pushover": "Pushover", "email": "Email", "webhook": "Webhook"}

// where says what a row sends to, its kind first, from its fields as written: never a secret's value.
func where(kind string, f map[string]any) string {
	if kind == "" {
		return ""
	}
	return kindNames[kind] + " · " + destination(kind, f)
}

func destination(kind string, f map[string]any) string {
	host := func(s string) string {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			return u.Host + strings.TrimRight(u.Path, "/")
		}
		return s
	}
	join := func(parts ...string) string {
		return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
	}
	switch kind {
	case "ntfy":
		return host(cmpOr(field(f, "server"), "https://ntfy.sh")) + "/" + field(f, "topic")
	case "telegram":
		if f["callbacks"] == true {
			return "chat " + field(f, "chat") + " · buttons answer in Telegram"
		}
		return "chat " + field(f, "chat")
	case "discord":
		return "a webhook"
	case "slack":
		if field(f, "token") != "" {
			return "channel " + field(f, "channel") + " · a bot"
		}
		return "a webhook"
	case "gotify":
		return host(field(f, "server"))
	case "matrix":
		return join(field(f, "room"), host(field(f, "server")))
	case "pushover":
		return "user " + field(f, "user")
	case "email":
		return join(cmpOr(field(f, "to"), field(f, "from"), field(f, "user")), "through "+field(f, "server"))
	case "webhook":
		return host(field(f, "url"))
	}
	return ""
}

func cmpOr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
