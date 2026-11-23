package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// followRecords follows the source's own feed for changes to its records made by others (the map's editor, another
// viewer) and has the map merged again a moment after, so a link made by hand replaces the scan's guess at once
// rather than at the next scan. Changes within a few seconds of its own writes are its own. A UniDash whose stream
// refuses the source's own feed is left alone.
func (s *srv) followRecords(ctx context.Context, merge func()) {
	delay := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		if s.followOnce(ctx, merge) {
			return
		}
		if time.Since(start) > time.Minute {
			delay = time.Second
		}
		if !sleep(ctx, delay) {
			return
		}
		delay = min(2*delay, 30*time.Second)
	}
}

// followOnce reads the stream until it ends; true when asking again won't help.
func (s *srv) followOnce(ctx context.Context, merge func()) (stop bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", s.api.base+"/api/stream?feeds=self/netmap", nil)
	if err != nil {
		return true
	}
	req.Header.Set("Authorization", "Bearer "+s.api.token)
	resp, err := (&http.Client{}).Do(req) // no timeout: a stream stays open
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 4 {
		return true
	}
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var due *time.Timer
	defer func() {
		if due != nil {
			due.Stop()
		}
	}()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 80<<20)
	for sc.Scan() {
		var f struct {
			Records string `json:"records"`
		}
		if json.Unmarshal(sc.Bytes(), &f) != nil || f.Records == "" || f.Records == "views" {
			continue // its messages, heartbeats, and views, which the map doesn't read
		}
		s.mu.Lock()
		mine := time.Since(s.wrote) < 3*time.Second
		s.mu.Unlock()
		if mine {
			continue
		}
		if due == nil { // a few changes in a row (a batch per table) make one merge
			due = time.AfterFunc(2*time.Second, merge)
		} else {
			due.Reset(2 * time.Second)
		}
	}
	return false
}
