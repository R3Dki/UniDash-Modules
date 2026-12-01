package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// What the module keeps in $UNIDASH_STATE: the notifications it sent with their results (sent.json), and the
// secrets it took from the old Channels setting (secrets.json), which the Secrets setting's lines of the same names
// replace. Sends run side by side (on-call notifies people at once), so writes take a lock.

const keepSent = 50 // notifications kept, the newest first

type result struct {
	Channel string `json:"channel"`
	OK      bool   `json:"ok"`
	Detail  string `json:"detail"`
}

type sentItem struct {
	Time     string   `json:"time"`
	Title    string   `json:"title"`
	Severity string   `json:"severity"`
	Test     bool     `json:"test,omitempty"`
	Results  []result `json:"results"`
}

type lastSend struct {
	Time   string `json:"time"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type sentLog struct {
	Sent []sentItem          `json:"sent"`
	Last map[string]lastSend `json:"last"` // by channel name
}

// lock holds the state folder's lock until the function it returns is called.
func lock(dir string) func() {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	return func() { f.Close() }
}

func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

// writeJSON replaces a file whole, so a reader never sees half of it.
func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readSent reads what was sent. A sent.json that isn't there yet starts from the old version's last.json.
func readSent(dir string) sentLog {
	var l sentLog
	if dir == "" || readJSON(filepath.Join(dir, "sent.json"), &l) {
		return l
	}
	var old struct {
		Time    string   `json:"time"`
		Title   string   `json:"title"`
		Results []result `json:"results"`
	}
	if readJSON(filepath.Join(dir, "last.json"), &old) && old.Time != "" {
		l.Sent = []sentItem{{Time: old.Time, Title: old.Title, Severity: "info", Results: old.Results}}
	}
	return l
}

// record adds a notification's results to what was sent.
func record(dir string, it sentItem) error {
	if dir == "" {
		return nil
	}
	defer lock(dir)()
	l := readSent(dir)
	l.Sent = append([]sentItem{it}, l.Sent...)
	l.Sent = l.Sent[:min(len(l.Sent), keepSent)]
	if l.Last == nil {
		l.Last = map[string]lastSend{}
	}
	for _, r := range it.Results {
		if r.Detail != "no such channel" {
			l.Last[r.Channel] = lastSend{it.Time, r.OK, r.Detail}
		}
	}
	return writeJSON(filepath.Join(dir, "sent.json"), l)
}

func readKept(dir string) map[string]string {
	kept := map[string]string{}
	if dir != "" {
		readJSON(filepath.Join(dir, "secrets.json"), &kept)
	}
	return kept
}

// keep adds secrets to those kept, leaving the others as they are.
func keep(dir string, add map[string]string) error {
	if len(add) == 0 {
		return nil
	}
	if dir == "" {
		return errors.New("it has no folder of its own ($UNIDASH_STATE) to keep their secrets in")
	}
	defer lock(dir)()
	kept := readKept(dir)
	for k, v := range add {
		kept[k] = v
	}
	return writeJSON(filepath.Join(dir, "secrets.json"), kept)
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
