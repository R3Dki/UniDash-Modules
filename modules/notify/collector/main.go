// Notify sends UniDash's notifications through ntfy, Telegram, Discord, Slack, Gotify, Matrix, Pushover, email and
// webhooks. "run send" delivers a message from its ARG_* arguments, "run test" sends a test, and without an argument
// it reports the channels, how their last sends went and what was sent, again whenever that changes.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func main() {
	arg := ""
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	switch arg {
	case "send", "test":
		if err := send(os.Stdout, arg == "test"); err != nil {
			f := failure{1, err.Error()}
			errors.As(err, &f)
			if f.msg != "" {
				fmt.Fprintln(os.Stderr, f.msg)
			}
			os.Exit(f.code)
		}
	case "":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		status(ctx)
	default:
		fmt.Fprintf(os.Stderr, "unknown action: %s\n", arg)
		os.Exit(2)
	}
}

// The widget's data.
type view struct {
	Channels []chanView `json:"channels"`
	Problem  string     `json:"problem,omitempty"`
	Note     string     `json:"note,omitempty"`
	Kept     []string   `json:"kept,omitempty"` // secrets kept from the old Channels setting, by name
	Recent   []sentView `json:"recent"`
	Failures []sentView `json:"failures"` // those of recent that failed somewhere
	Counts   counts     `json:"counts"`
	Last     *sentItem  `json:"last"` // the latest, as the module's version 1 had it
}

type chanView struct {
	ID      string `json:"id,omitempty"` // its row's key; none for a line of the old setting
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Where   string `json:"where"`
	Default bool   `json:"default"`
	State   string `json:"state"` // sent, failed, new (nothing sent yet) or broken (it can't be used)
	Detail  string `json:"detail"`
	Time    string `json:"time,omitempty"`
	Note    string `json:"note,omitempty"`
}

type sentView struct {
	sentItem
	State   string `json:"state"` // sent, partly or failed
	Summary string `json:"summary"`
}

type counts struct {
	Channels int `json:"channels"`
	Sent     int `json:"sent"`   // notifications in the last 24 hours that reached a channel
	Failed   int `json:"failed"` // and those that failed on one
}

const showSent = 30 // notifications in the message

// status prints the widget's data when it starts and whenever the channels or what was sent change. It first moves
// the old Channels and Default channels settings into the channels table, once, trying again every minute while
// it can't.
func status(ctx context.Context) {
	a, dir := newAPI(), os.Getenv("UNIDASH_STATE")
	reload := make(chan struct{}, 1)
	go a.follow(ctx, func() {
		select {
		case reload <- struct{}{}:
		default:
		}
	})
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var printed []byte
	var note, moving string // what moving the old settings did, or why it couldn't
	var sentAt, retry time.Time
	toMove := os.Getenv("SETTING_CHANNELS") != "" || os.Getenv("SETTING_DEFAULT") != ""
	for {
		if toMove && !time.Now().Before(retry) {
			if n, err := move(ctx, a, dir); err != nil {
				moving, retry = "Couldn't move the old Channels setting into the channels here yet ("+err.Error()+"): it tries again in a minute.", time.Now().Add(time.Minute)
			} else {
				toMove, moving = false, ""
				os.Unsetenv("SETTING_CHANNELS") // gone from the source: deleting every row mustn't bring them back
				os.Unsetenv("SETTING_DEFAULT")
				if n > 0 {
					note = fmt.Sprintf("Moved %s from the old Channels setting here. Their passwords and tokens are kept by the source; a line of the same name in Secrets replaces one.", plural(n, "channel"))
				}
			}
		}
		v := buildView(ctx, a, dir)
		v.Note, v.Problem = note, strings.TrimSpace(moving+" "+v.Problem)
		if b, _ := json.Marshal(v); !bytes.Equal(b, printed) {
			os.Stdout.Write(append(b, '\n'))
			printed = b
		}
		for waiting := true; waiting; {
			select {
			case <-ctx.Done():
				return
			case <-reload:
				waiting = false
			case <-tick.C:
				if st, err := os.Stat(filepath.Join(dir, "sent.json")); dir != "" && err == nil && !st.ModTime().Equal(sentAt) {
					sentAt, waiting = st.ModTime(), false
				}
				waiting = waiting && !(toMove && !time.Now().Before(retry))
			}
		}
	}
}

// move copies the old Channels setting into the channels table, keeping its secrets in the source's folder, and
// then takes the old settings away. It says how many channels it moved.
func move(ctx context.Context, a *api, dir string) (int, error) {
	rows, kept := moveLines(os.Getenv("SETTING_CHANNELS"), os.Getenv("SETTING_DEFAULT"))
	if len(rows) > 0 {
		if err := keep(dir, kept); err != nil {
			return 0, err
		}
		if err := a.upsert(ctx, rows); err != nil {
			return 0, err
		}
	}
	for _, k := range []string{"channels", "default"} {
		if os.Getenv("SETTING_"+strings.ToUpper(k)) != "" {
			if err := a.dropSetting(ctx, k); err != nil {
				return 0, err
			}
		}
	}
	return len(rows), nil
}

// buildView reads the channels and what was sent into the widget's data.
func buildView(ctx context.Context, a *api, dir string) view {
	v := view{Channels: []chanView{}, Recent: []sentView{}, Failures: []sentView{}}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	entries, sec, rows, problem, err := current(ctx, a, dir)
	if err != nil {
		v.Problem = err.Error()
	} else if len(rows) > 0 && os.Getenv("SETTING_CHANNELS") == "" {
		prune(dir, rows)
	}
	v.Problem = strings.TrimSpace(v.Problem + " " + problem)
	sent := readSent(dir)
	for _, e := range entries {
		c := chanView{ID: e.ID, Name: e.Name, Kind: e.Kind, Where: e.where(), Default: e.Default, Note: e.Note, State: "new", Detail: "nothing sent yet"}
		if l, ok := sent.Last[e.Name]; ok {
			c.State, c.Detail, c.Time = "failed", l.Detail, l.Time
			if l.OK {
				c.State = "sent"
			}
		}
		if e.err != nil {
			c.State, c.Detail = "broken", e.err.Error()
			if e.Kind == "" && e.Note != "" { // a line of the old setting it couldn't read says why
				c.Detail = e.Note
			}
		}
		v.Channels = append(v.Channels, c)
	}
	if sec != nil {
		v.Problem = strings.TrimSpace(v.Problem + " " + strings.Join(sec.bad, ". "))
		for k := range sec.kept {
			if _, over := sec.set[k]; !over {
				v.Kept = append(v.Kept, k)
			}
		}
		slices.Sort(v.Kept)
	}
	v.Counts.Channels = len(entries)
	day := time.Now().Add(-24 * time.Hour)
	for i, it := range sent.Sent {
		sv := sentView{sentItem: it}
		ok, parts := 0, []string{}
		for _, r := range it.Results {
			d := r.Detail
			if r.OK {
				ok++
			} else {
				d = "failed: " + d
			}
			parts = append(parts, r.Channel+": "+d)
		}
		sv.Summary = strings.Join(parts, " · ")
		switch {
		case ok == len(it.Results):
			sv.State = "sent"
		case ok > 0:
			sv.State = "partly"
		default:
			sv.State = "failed"
		}
		if t, err := time.Parse(time.RFC3339, it.Time); err == nil && t.After(day) {
			if ok > 0 {
				v.Counts.Sent++
			}
			if sv.State != "sent" {
				v.Counts.Failed++
			}
		}
		if i < showSent {
			v.Recent = append(v.Recent, sv)
			if sv.State != "sent" {
				v.Failures = append(v.Failures, sv)
			}
		}
	}
	if len(sent.Sent) > 0 {
		v.Last = &sent.Sent[0]
	}
	return v
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprint(n, " ", what, "s")
}
