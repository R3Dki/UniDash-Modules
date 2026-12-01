package main

// The same in the prometheus, influxdb and jsonapi modules: the source's own feed in UniDash, self/<module>, through
// its API with the source's token (UNIDASH_URL and UNIDASH_TOKEN, from the environment, never a command line).

import (
	"bufio"
	"bytes"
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

type ownAPI struct {
	base, token string
	client      *http.Client
}

// newAPI is the source's way to UniDash, or nil when it runs without one (by hand).
func newAPI() *ownAPI {
	base, token := strings.TrimRight(os.Getenv("UNIDASH_URL"), "/"), os.Getenv("UNIDASH_TOKEN")
	if base == "" || token == "" {
		return nil
	}
	return &ownAPI{base: base, token: token, client: &http.Client{Timeout: time.Minute}}
}

func (a *ownAPI) do(ctx context.Context, method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		text := strings.TrimSpace(string(b))
		if len(text) > 300 {
			text = text[:300]
		}
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, text)
	}
	if out != nil && len(b) > 0 {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		return dec.Decode(out)
	}
	return nil
}

func (a *ownAPI) table(t string) string { return "/api/feeds/self/" + module + "/records/" + t }

// rows reads every row of one of its tables, in key order.
func (a *ownAPI) rows(ctx context.Context, t string) ([]map[string]any, error) {
	var out []map[string]any
	for after := ""; ; {
		q := url.Values{"limit": {"5000"}}
		if after != "" {
			q.Set("after", after)
		}
		var page struct {
			Rows []map[string]any `json:"rows"`
			Next *string          `json:"next"`
		}
		if err := a.do(ctx, "GET", a.table(t)+"?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Rows...)
		if page.Next == nil || *page.Next == after || len(page.Rows) == 0 {
			return out, nil
		}
		after = *page.Next
	}
}

// upsert writes rows into one of its tables, all or none.
func (a *ownAPI) upsert(ctx context.Context, t string, rows []map[string]any) error {
	return a.do(ctx, "POST", a.table(t), map[string]any{"upsert": rows}, nil)
}

// dropSetting takes away its setting that moved into its records, once what it held is there.
func (a *ownAPI) dropSetting(ctx context.Context, key string) error {
	return a.do(ctx, "DELETE", "/api/feeds/self/"+module+"/settings/"+key, nil, nil)
}

// follow calls changed whenever its table t changes, and each time it connects (a change may have come while it
// wasn't), until ctx ends; it connects again as the stream drops, waiting longer each time.
func (a *ownAPI) follow(ctx context.Context, t string, changed func()) {
	delay := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		a.stream(ctx, t, changed)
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

func (a *ownAPI) stream(ctx context.Context, t string, changed func()) {
	req, err := http.NewRequestWithContext(ctx, "GET", a.base+"/api/stream?feeds=self/"+module, nil)
	if err != nil {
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
	want := []byte(`"records"`)
	for sc.Scan() {
		if !bytes.Contains(sc.Bytes(), want) { // its own lines, mostly: no need to read them
			continue
		}
		var ev struct {
			Records string `json:"records"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Records == t {
			changed()
		}
	}
}
