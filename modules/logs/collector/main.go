// The journal collector: it runs journalctl to follow the systemd journal as JSON, and prints each entry for
// UniDash's log store with its text readable (journald sends text holding control characters, like colours, as a
// list of bytes). It keeps the cursor of the last entry it printed in $UNIDASH_STATE, every second and when it stops,
// so a restart, or a crash, neither repeats nor misses entries.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// fields are the journal's fields it passes on; module.json's logs says which is what. journalctl adds __CURSOR,
// __REALTIME_TIMESTAMP and a few others to every entry whatever it's asked for.
var fields = []string{"MESSAGE", "PRIORITY", "SYSLOG_IDENTIFIER", "_SYSTEMD_UNIT", "_PID", "__REALTIME_TIMESTAMP"}

// priorities are what journalctl --priority takes; "debug", everything, needs no flag.
var priorities = map[string]bool{"emerg": true, "alert": true, "crit": true, "err": true, "warning": true, "notice": true, "info": true}

const maxEntry = 4 << 20 // an entry longer than this as JSON is left out; journald keeps 48 KB lines by default

type config struct {
	bin      string   // journalctl
	units    []string // only these units (patterns work)
	priority string   // the lowest priority taken
	lines    string   // past entries to take the first time
	state    string   // folder for the cursor; empty keeps none
}

func main() {
	c := config{bin: "journalctl", units: strings.FieldsFunc(os.Getenv("SETTING_UNIT"), func(r rune) bool { return r == ' ' || r == ',' || r == '\n' || r == '\t' }),
		priority: strings.TrimSpace(os.Getenv("SETTING_PRIORITY")), lines: strings.TrimSpace(os.Getenv("SETTING_LINES")), state: os.Getenv("UNIDASH_STATE")}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := c.run(ctx, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "logs:", err)
		os.Exit(1)
	}
}

// args are journalctl's: following from after the cursor, or the last few entries the first time.
func (c config) args(cursor string) []string {
	a := []string{"--follow", "--output=json", "--output-fields=" + strings.Join(fields, ",")}
	if cursor != "" {
		a = append(a, "--after-cursor="+cursor)
	} else {
		n, err := strconv.Atoi(c.lines)
		if err != nil || n < 0 {
			n = 100
		}
		a = append(a, "--lines="+strconv.Itoa(n))
	}
	for _, u := range c.units {
		a = append(a, "--unit="+u)
	}
	if priorities[c.priority] {
		a = append(a, "--priority="+c.priority)
	}
	return a
}

// run follows the journal until ctx ends. A cursor journalctl can't use (from another machine, say) is dropped,
// and it starts again as the first time.
func (c config) run(ctx context.Context, w io.Writer) error {
	cursor := c.loadCursor()
	for {
		printed, err := c.follow(ctx, cursor, w)
		if ctx.Err() != nil {
			return nil
		}
		var bad badCursor
		if errors.As(err, &bad) && cursor != "" && !printed {
			fmt.Fprintf(os.Stderr, "logs: journalctl can't start after the saved cursor (%s); starting again\n", bad)
			cursor = ""
			continue
		}
		return err
	}
}

type badCursor string

func (b badCursor) Error() string { return string(b) }

// follow runs journalctl once, printing its entries and keeping the cursor of the last one printed, until it ends.
func (c config) follow(ctx context.Context, cursor string, w io.Writer) (printed bool, err error) {
	cmd := exec.Command(c.bin, c.args(cursor)...)
	var errs tailBuffer
	cmd.Stderr = io.MultiWriter(os.Stderr, &errs)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan struct{})
	defer close(done)
	go func() { // journalctl writes its last entries out and ends; only then is the cursor saved
		select {
		case <-ctx.Done():
			cmd.Process.Signal(syscall.SIGTERM)
		case <-done:
		}
	}()
	var mu sync.Mutex
	last, saved := cursor, cursor
	save := func() {
		mu.Lock()
		cur := last
		mu.Unlock()
		if cur != saved && c.saveCursor(cur) == nil {
			saved = cur
		}
	}
	stopSaving := make(chan struct{})
	saving := sync.WaitGroup{}
	saving.Go(func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				save()
			case <-stopSaving:
				return
			}
		}
	})
	r, bw := bufio.NewReaderSize(out, 1<<20), bufio.NewWriterSize(w, 64<<10)
	var line []byte
	pending := ""
	for {
		var rerr error
		line, rerr = readLine(r, line[:0])
		if len(line) > 0 {
			if b, cur, ok := entry(line); ok {
				bw.Write(b)
				pending, printed = cur, true
			}
		}
		if r.Buffered() == 0 || rerr != nil { // nothing more waiting: send what it has, and only then count it as sent
			if bw.Flush() != nil {
				cmd.Process.Signal(syscall.SIGTERM)
				break
			}
			if pending != "" {
				mu.Lock()
				last = pending
				mu.Unlock()
			}
		}
		if rerr != nil {
			break
		}
	}
	err = cmd.Wait()
	close(stopSaving)
	saving.Wait()
	save()
	if err != nil && ctx.Err() == nil {
		if s := errs.String(); strings.Contains(s, "cursor") {
			return printed, badCursor(strings.TrimSpace(s))
		}
		return printed, fmt.Errorf("journalctl: %v", err)
	}
	return printed, nil
}

// readLine reads one line into buf, without its newline; an entry over maxEntry is skipped whole.
func readLine(r *bufio.Reader, buf []byte) ([]byte, error) {
	for {
		part, err := r.ReadSlice('\n')
		if len(buf)+len(part) <= maxEntry {
			buf = append(buf, part...)
		} else {
			buf = buf[:0:0] // too long: dropped, with the rest of it
		}
		if err != bufio.ErrBufferFull {
			return bytes.TrimRight(buf, "\r\n"), err
		}
	}
}

// entry is one journal entry as it prints it, the fields it passes on with their text readable, and its cursor.
func entry(line []byte) ([]byte, string, bool) {
	var e map[string]json.RawMessage
	if json.Unmarshal(line, &e) != nil {
		return nil, "", false
	}
	out := map[string]string{}
	for _, k := range fields {
		if s, ok := text(e[k]); ok {
			out[k] = s
		}
	}
	if m, ok := out["MESSAGE"]; ok {
		out["MESSAGE"] = clean(m)
	}
	var cursor string
	json.Unmarshal(e["__CURSOR"], &cursor)
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(out) != nil {
		return nil, "", false
	}
	return b.Bytes(), cursor, true
}

// text reads a field: a string; a list of bytes, as journald sends text that isn't printable UTF-8; or a list of
// either, for a field an entry has several times, of which the first counts.
func text(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, raw != nil && string(raw) != "null"
	}
	var bs []byte
	var nums []int
	if json.Unmarshal(raw, &nums) == nil {
		for _, n := range nums {
			bs = append(bs, byte(n))
		}
		return strings.ToValidUTF8(string(bs), "�"), true
	}
	var many []json.RawMessage
	if json.Unmarshal(raw, &many) == nil && len(many) > 0 {
		return text(many[0])
	}
	return "", false
}

// escapes are terminal escape sequences: colours and cursor moves (CSI), titles and links (OSC), and the short ones.
var escapes = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|\x1b[@-Z\\\\-_]")

// clean takes terminal escapes and other control characters out of a message, but for tabs and line breaks.
func clean(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' && r != '\t' && r != '\n' || r == 0x7f }) {
		return s
	}
	s = escapes.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' && r != '\n' || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func (c config) loadCursor() string {
	if c.state == "" {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join(c.state, "cursor"))
	return strings.TrimSpace(string(b))
}

// saveCursor writes the cursor where journalctl's --cursor-file kept it before, replacing the file whole.
func (c config) saveCursor(cursor string) error {
	if c.state == "" || cursor == "" {
		return nil
	}
	tmp := filepath.Join(c.state, ".cursor.tmp")
	if err := os.WriteFile(tmp, []byte(cursor+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(c.state, "cursor"))
}

// tailBuffer keeps the last 4 KB written to it.
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = t.b[len(t.b)-4096:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
