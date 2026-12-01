package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEntry(t *testing.T) {
	line := []byte(`{"__CURSOR":"s=1;i=2","__REALTIME_TIMESTAMP":"1764400000000000","_BOOT_ID":"x","PRIORITY":"3",` +
		`"MESSAGE":[27,91,51,49,109,102,97,105,108,101,100,27,91,48,109,32,195,169,255],"SYSLOG_IDENTIFIER":["app","again"],"_PID":null}`)
	b, cursor, ok := entry(line)
	if !ok || cursor != "s=1;i=2" {
		t.Fatalf("entry: %v %q", ok, cursor)
	}
	var got map[string]string
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"MESSAGE": "failed é�", "PRIORITY": "3", "SYSLOG_IDENTIFIER": "app", "__REALTIME_TIMESTAMP": "1764400000000000"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
	if !bytes.HasSuffix(b, []byte("\n")) || bytes.Contains(b, []byte(`<`)) {
		t.Errorf("one line of JSON: %s", b)
	}
	if _, _, ok := entry([]byte("not json")); ok {
		t.Error("a line that isn't JSON is left out")
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ttext\nnext":                      "plain\ttext\nnext",
		"\x1b[1;32mgreen\x1b[0m and \x1b[2K":     "green and ",
		"\x1b]8;;http://x\x1b\\link\x1b]8;;\x07": "link",
		"bell\x07 and nul\x00 and del\x7f":       "bell and nul and del",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestArgs(t *testing.T) {
	c := config{units: []string{"nginx.service", "ssh*"}, priority: "warning", lines: "20"}
	got := c.args("")
	for _, want := range []string{"--follow", "--output=json", "--lines=20", "--unit=nginx.service", "--unit=ssh*", "--priority=warning"} {
		if !slices.Contains(got, want) {
			t.Errorf("%v has no %s", got, want)
		}
	}
	got = config{priority: "debug", lines: "lots"}.args("s=9")
	if !slices.Contains(got, "--after-cursor=s=9") || slices.ContainsFunc(got, func(a string) bool { return strings.HasPrefix(a, "--lines") || strings.HasPrefix(a, "--priority") }) {
		t.Errorf("after a cursor, everything: %v", got)
	}
	if got := (config{lines: "lots"}).args(""); !slices.Contains(got, "--lines=100") {
		t.Errorf("a bad number of lines is 100: %v", got)
	}
}

// fakeJournal is a journalctl that prints two entries, and fails on a cursor it doesn't know.
const fakeJournal = `#!/bin/sh
for a in "$@"; do
	case $a in
	--after-cursor=bad) echo "Failed to seek to cursor: Invalid argument" >&2; exit 1 ;;
	--after-cursor=*) echo '{"__CURSOR":"c3","MESSAGE":"third","PRIORITY":"6"}'; exit 0 ;;
	esac
done
echo '{"__CURSOR":"c1","MESSAGE":"first","PRIORITY":"6"}'
echo '{"__CURSOR":"c2","MESSAGE":"second","PRIORITY":"4"}'
`

func TestRunKeepsTheCursor(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "journalctl")
	if err := os.WriteFile(bin, []byte(fakeJournal), 0o755); err != nil {
		t.Fatal(err)
	}
	c := config{bin: bin, state: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := c.run(ctx, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), "\n"); got != 2 || !strings.Contains(out.String(), `"MESSAGE":"second"`) {
		t.Fatalf("first run printed %q", out.String())
	}
	if c.loadCursor() != "c2" {
		t.Fatalf("cursor %q, want c2", c.loadCursor())
	}
	out.Reset()
	if err := c.run(ctx, &out); err != nil || !strings.Contains(out.String(), "third") || strings.Contains(out.String(), "first") {
		t.Fatalf("second run: %v %q", err, out.String())
	}
	if c.loadCursor() != "c3" {
		t.Fatalf("cursor %q, want c3", c.loadCursor())
	}
	c.saveCursor("bad") // another machine's, say: it starts again as the first time
	out.Reset()
	if err := c.run(ctx, &out); err != nil || !strings.Contains(out.String(), "first") {
		t.Fatalf("after a bad cursor: %v %q", err, out.String())
	}
}
