package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// api is the module's way to UniDash: $UNIDASH_URL with its own $UNIDASH_TOKEN. Its feed is self/notify.
type api struct {
	base, token string
	client      *http.Client
}

const self = "/api/feeds/self/notify"

func newAPI() *api {
	return &api{base: strings.TrimRight(os.Getenv("UNIDASH_URL"), "/"), token: os.Getenv("UNIDASH_TOKEN"), client: &http.Client{Timeout: 20 * time.Second}}
}

func (a *api) do(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	if a.base == "" {
		return nil, fmt.Errorf("there's no $UNIDASH_URL to reach UniDash at")
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return a.client.Do(req)
}

// answer reads a response, failing unless it has the status wanted.
func answer(resp *http.Response, err error, want int, what string) ([]byte, error) {
	if err != nil {
		return nil, fmt.Errorf("%s: %v", what, plainErr(err))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode != want {
		return nil, fmt.Errorf("%s: %s: %s", what, resp.Status, clip(strings.TrimSpace(string(b)), 300))
	}
	return b, nil
}

// channels reads every row of the channels table.
func (a *api) channels(ctx context.Context) ([]map[string]any, error) {
	var rows []map[string]any
	for after := ""; ; {
		q := self + "/records/channels?limit=5000"
		if after != "" {
			q += "&after=" + url.QueryEscape(after)
		}
		resp, err := a.do(ctx, "GET", q, nil)
		b, err := answer(resp, err, http.StatusOK, "reading the channels")
		if err != nil {
			return nil, err
		}
		var page struct {
			Rows []map[string]any `json:"rows"`
			Next *string          `json:"next"`
		}
		if err := json.Unmarshal(b, &page); err != nil {
			return nil, fmt.Errorf("reading the channels: %v", err)
		}
		rows = append(rows, page.Rows...)
		if page.Next == nil || *page.Next == after {
			return rows, nil
		}
		after = *page.Next
	}
}

// upsert writes rows into the channels table, all or none.
func (a *api) upsert(ctx context.Context, rows []map[string]any) error {
	body, _ := json.Marshal(map[string]any{"upsert": rows})
	resp, err := a.do(ctx, "POST", self+"/records/channels", strings.NewReader(string(body)))
	_, err = answer(resp, err, http.StatusOK, "writing the channels")
	return err
}

// put sets columns of one row of the channels table.
func (a *api) put(ctx context.Context, key string, cols map[string]any) error {
	body, _ := json.Marshal(cols)
	resp, err := a.do(ctx, "PUT", self+"/records/channels/"+url.PathEscape(key), strings.NewReader(string(body)))
	_, err = answer(resp, err, http.StatusOK, "writing channel "+key)
	return err
}

// dropSetting takes away one of its moved settings, once what it held is in its records.
func (a *api) dropSetting(ctx context.Context, key string) error {
	resp, err := a.do(ctx, "DELETE", self+"/settings/"+key, nil)
	_, err = answer(resp, err, http.StatusNoContent, "taking away its "+key+" setting")
	return err
}

// follow calls changed whenever the channels change, and each time it connects (a change may have come while it
// wasn't), until ctx ends; it connects again as the stream drops, waiting longer each time.
func (a *api) follow(ctx context.Context, changed func()) {
	delay := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		a.stream(ctx, changed)
		if time.Since(start) > time.Minute {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, 30*time.Second)
	}
}

func (a *api) stream(ctx context.Context, changed func()) {
	req, err := http.NewRequestWithContext(ctx, "GET", a.base+"/api/stream?feeds=self/notify", nil)
	if err != nil || a.base == "" {
		return
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := (&http.Client{}).Do(req) // no timeout: the stream stays open
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	changed()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 80<<20)
	for sc.Scan() {
		var ev struct {
			Records string `json:"records"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Records == "channels" {
			changed()
		}
	}
}
