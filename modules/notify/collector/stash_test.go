package main

import (
	"os"
	"strings"
	"testing"
)

// TestStash: secrets pasted into rows work at once, go to the source's folder, and the rows are written again to name
// them, by the module itself; reading them again changes nothing more. What isn't secret stays as it was.
func TestStash(t *testing.T) {
	f := setup(t)
	dir := os.Getenv("UNIDASH_STATE")
	t.Setenv("SETTING_SECRETS", "")
	dc := "https://discord.com/api/webhooks/42/pasted-token"
	f.rows = []map[string]any{
		{"id": "channelabc", "name": "tg", "telegram": map[string]any{"token": "123456:PASTED-token", "chat": "-100123"}},
		{"id": "channeldef", "name": "dc", "discord": map[string]any{"webhook": dc}},
		{"id": "open", "name": "open", "ntfy": map[string]any{"topic": "secret-topic"}},
		{"id": "own", "name": "own", "ntfy": map[string]any{"server": f.http.URL, "topic": "alerts", "user": "u", "password": "hunter22"}},
		{"id": "hook", "name": "hook", "webhook": map[string]any{"url": f.http.URL + "/hook/k3y"}},
		{"id": "named", "name": "named", "gotify": map[string]any{"server": f.http.URL + "/gotify", "token": "${go}"}},
	}
	t.Setenv("SETTING_SECRETS", "go=AppTok3n")
	out, err := run(t, f, false, map[string]string{"ARG_TITLE": "Pasted", "ARG_CHANNELS": "tg,dc,own,hook,named"})
	if err != nil || strings.Count(out, ": sent\n") != 5 {
		t.Fatalf("the channels work at once: %v\n%s", err, out)
	}
	if r := f.find(t, func(g got) bool { return strings.HasSuffix(g.Path, "/sendMessage") }); r.Path != "/bot123456:PASTED-token/sendMessage" {
		t.Errorf("telegram: %s", r.Path)
	}
	if r := f.find(t, func(g got) bool { return g.Path == "/alerts" }); r.Header.Get("Authorization") != basic("u", "hunter22") || r.Header.Get("Title") != "Pasted" {
		t.Errorf("ntfy: %v", r.Header)
	}
	same(t, "kept", readKept(dir), map[string]string{"channelabc_token": "123456:PASTED-token", "channeldef_webhook": dc,
		"open_topic": "secret-topic", "own_password": "hunter22", "hook_url": f.http.URL + "/hook/k3y"})
	same(t, "rows written again", f.rows[:5], []map[string]any{
		{"id": "channelabc", "name": "tg", "telegram": map[string]any{"token": "${channelabc_token}", "chat": "-100123"}},
		{"id": "channeldef", "name": "dc", "discord": map[string]any{"webhook": "${channeldef_webhook}"}},
		{"id": "open", "name": "open", "ntfy": map[string]any{"topic": "${open_topic}"}},
		{"id": "own", "name": "own", "ntfy": map[string]any{"server": f.http.URL, "topic": "alerts", "user": "u", "password": "${own_password}"}},
		{"id": "hook", "name": "hook", "webhook": map[string]any{"url": "${hook_url}"}},
	})
	if len(f.puts) != 5 || f.puts[0].Header.Get("Authorization") != "Bearer tok" {
		t.Errorf("%d writes, not 5: %+v", len(f.puts), f.puts)
	}
	for _, p := range f.puts {
		if strings.Contains(p.Body, "PASTED") || strings.Contains(p.Body, "hunter22") || strings.Contains(p.Body, "k3y") {
			t.Errorf("a write still has the secret: %s", p.Body)
		}
	}

	f.reset()
	out, err = run(t, f, false, map[string]string{"ARG_TITLE": "Again", "ARG_CHANNELS": "tg,dc"})
	if err != nil || len(f.puts) != 0 {
		t.Errorf("reading them again writes nothing: %v %d %s", err, len(f.puts), out)
	}
	v := buildView(t.Context(), newAPI(), dir)
	for _, c := range v.Channels {
		if c.State == "broken" || strings.Contains(c.Where, "PASTED") || strings.Contains(c.Where, "k3y") {
			t.Errorf("%+v", c)
		}
	}
	if len(f.puts) != 0 {
		t.Errorf("the widget's reading wrote again: %+v", f.puts)
	}

	// A new paste replaces the kept value; without a folder of its own, the channel still works and says why.
	f.rows[0]["telegram"] = map[string]any{"token": "123456:NEW-token", "chat": "-100123"}
	if _, err := run(t, f, false, map[string]string{"ARG_TITLE": "x", "ARG_CHANNELS": "tg"}); err != nil || readKept(dir)["channelabc_token"] != "123456:NEW-token" {
		t.Errorf("a new paste: %v %v", err, readKept(dir))
	}
	f.rows[0]["telegram"] = map[string]any{"token": "123456:THIRD-token", "chat": "-100123"}
	f.reset()
	t.Setenv("UNIDASH_STATE", "")
	if out, err := run(t, f, false, map[string]string{"ARG_TITLE": "x", "ARG_CHANNELS": "tg"}); err != nil || len(f.puts) != 0 {
		t.Errorf("without a folder: %v %s %d", err, out, len(f.puts))
	}
	v = buildView(t.Context(), newAPI(), "")
	if !strings.Contains(v.Problem, "Couldn't keep a secret pasted into a channel out of its record") {
		t.Errorf("problem: %q", v.Problem)
	}
}

// TestKnownWebhooks: a generic webhook whose URL is a service's sends in that service's format, and says so.
func TestKnownWebhooks(t *testing.T) {
	f := setup(t)
	f.rows = []map[string]any{
		{"id": "dc", "webhook": map[string]any{"url": "https://discord.com/api/webhooks/77/tok"}},
		{"id": "dcapp", "webhook": map[string]any{"url": "https://discordapp.com/api/webhooks/78/tok"}},
		{"id": "sl", "webhook": map[string]any{"url": "https://hooks.slack.com/services/T1/B1/X1"}},
		{"id": "tg", "webhook": map[string]any{"url": "https://api.telegram.org/bot123456:ABC/sendMessage?chat_id=-1001"}},
		{"id": "nt", "webhook": map[string]any{"url": "https://ntfy.sh/my-topic"}},
		{"id": "go", "webhook": map[string]any{"url": f.http.URL + "/gt/message?token=GoTok"}},
		{"id": "plain", "webhook": map[string]any{"url": f.http.URL + "/plain"}},
	}
	out, err := run(t, f, true, nil)
	if err != nil || strings.Count(out, ": sent\n") != 7 {
		t.Fatalf("%v\n%s", err, out)
	}
	msg := "UniDash test notification\nIf you can read this, this channel works."
	for _, p := range []string{"/api/webhooks/77/tok", "/api/webhooks/78/tok"} {
		r := f.find(t, func(g got) bool { return g.Path == p })
		same(t, "discord", jsonOf(t, r.Body), map[string]any{"allowed_mentions": map[string]any{"parse": []any{}}, "content": msg})
	}
	same(t, "slack", jsonOf(t, f.find(t, func(g got) bool { return g.Path == "/services/T1/B1/X1" }).Body), map[string]any{"text": msg})
	same(t, "telegram", jsonOf(t, f.find(t, func(g got) bool { return g.Path == "/bot123456:ABC/sendMessage" }).Body), map[string]any{"chat_id": "-1001", "text": msg})
	if r := f.find(t, func(g got) bool { return g.Path == "/my-topic" }); r.Header.Get("Title") != "UniDash test notification" || r.Body != "If you can read this, this channel works." {
		t.Errorf("ntfy: %+v", r)
	}
	r := f.find(t, func(g got) bool { return g.Path == "/gt/message" })
	if r.Header.Get("X-Gotify-Key") != "GoTok" {
		t.Errorf("gotify: %+v", r)
	}
	same(t, "gotify", jsonOf(t, r.Body), map[string]any{"message": "If you can read this, this channel works.", "priority": 4, "title": "UniDash test notification"})
	if b := jsonOf(t, f.find(t, func(g got) bool { return g.Path == "/plain" }).Body); b["title"] != "UniDash test notification" || b["text"] == "" {
		t.Errorf("generic: %v", b)
	}
	v := buildView(t.Context(), newAPI(), os.Getenv("UNIDASH_STATE"))
	where := map[string]string{}
	for _, c := range v.Channels {
		where[c.Name] = c.Where
	}
	same(t, "where", where, map[string]string{"dc": "Discord, from a webhook URL", "dcapp": "Discord, from a webhook URL", "sl": "Slack, from a webhook URL",
		"tg": "Telegram, from a webhook URL", "nt": "ntfy, from a webhook URL", "go": "Gotify, from a webhook URL", "plain": "Webhook · " + strings.TrimPrefix(f.http.URL, "http://")})

	// No service gets an empty message: a title alone is the text of those that read one.
	f.reset()
	if out, err := run(t, f, false, map[string]string{"ARG_TITLE": "Only a title", "ARG_CHANNELS": "plain,dc,go"}); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if b := jsonOf(t, f.find(t, func(g got) bool { return g.Path == "/plain" }).Body); b["text"] != "Only a title" {
		t.Errorf("generic text: %v", b)
	}
	if b := jsonOf(t, f.find(t, func(g got) bool { return g.Path == "/gt/message" }).Body); b["message"] != "Only a title" {
		t.Errorf("gotify message: %v", b)
	}
	if b := jsonOf(t, f.find(t, func(g got) bool { return g.Path == "/api/webhooks/77/tok" }).Body); b["content"] != "Only a title" {
		t.Errorf("discord content: %v", b)
	}
}
