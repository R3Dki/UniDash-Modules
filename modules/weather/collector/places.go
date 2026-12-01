package main

// The places: rows of the module's records table "places", edited with its form, read through UniDash's API with
// the source's own token (UNIDASH_URL and UNIDASH_TOKEN, from the environment, never a command line). The city, or
// latitude and longitude, of the settings before them move into a first place, "p0".

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const self = "/api/feeds/self/weather"

// place is where a forecast is for. A place found by name has its time zone, for a source without one.
type place struct {
	ID   string  `json:"id,omitempty"`
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	TZ   string  `json:"tz,omitempty"`
}

// placeOf reads a row: {"id", "name", "place": {"name", "lat", "lon", "tz"}}. Without a name of its own, it's
// called by the place found, or its coordinates. One that can't be asked for keeps its name, with why.
func placeOf(row map[string]any) (place, error) {
	at, _ := row["place"].(map[string]any)
	str := func(v any) string { s, _ := v.(string); return strings.TrimSpace(s) }
	p := place{ID: str(row["id"]), Name: cmp.Or(str(row["name"]), str(at["name"])), TZ: str(at["tz"])}
	lat, ok1 := jsonNum(at["lat"])
	lon, ok2 := jsonNum(at["lon"])
	var bad string
	switch {
	case strings.ContainsAny(p.ID, ".{}"): // the widgets find it as at.<id>
		bad = "a place's key can't have . { or } in it"
	case !ok1 || !ok2:
		bad = "it needs a position: edit it to search for it, or give its latitude and longitude"
	case !(lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180):
		bad = "latitude goes from -90 to 90, and longitude from -180 to 180"
	default:
		p.Lat, p.Lon, p.Name = lat, lon, cmp.Or(p.Name, coords(lat, lon))
		return p, nil
	}
	p.Name = cmp.Or(p.Name, p.ID)
	return p, permanent{errors.New(bad)}
}

// jsonNum is a JSON number, as the API's answer has it.
func jsonNum(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil && !math.IsNaN(f)
	case float64:
		return x, !math.IsNaN(x)
	}
	return 0, false
}

// coords writes a place without a name: 52.52°N, 13.41°E.
func coords(lat, lon float64) string {
	ns, ew := "N", "E"
	if lat < 0 {
		ns = "S"
	}
	if lon < 0 {
		ew = "W"
	}
	return fmt.Sprintf("%s°%s, %s°%s", ftoa(math.Abs(lat)), ns, ftoa(math.Abs(lon)), ew)
}

// oldPlace is the place of the settings before places: a city, or a latitude and longitude.
type oldPlace struct{ city, lat, lon string }

func (o oldPlace) set() bool { return o.city != "" || o.lat != "" || o.lon != "" }

// row is the old place as the first place's row, finding the city.
func (o oldPlace) row(ctx context.Context, a api) (map[string]any, error) {
	var p place
	if o.city != "" {
		var err error
		if p, err = a.locate(ctx, o.city); err != nil {
			return nil, err
		}
	} else {
		lat, err1 := strconv.ParseFloat(strings.ReplaceAll(o.lat, ",", "."), 64) // 52,52 as many write it
		lon, err2 := strconv.ParseFloat(strings.ReplaceAll(o.lon, ",", "."), 64)
		if err1 != nil || err2 != nil {
			return nil, errors.New("give both a latitude and a longitude, like 52.52 and 13.41")
		}
		if !(lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180) {
			return nil, errors.New("latitude goes from -90 to 90, and longitude from -180 to 180")
		}
		p = place{Name: coords(lat, lon), Lat: lat, Lon: lon}
	}
	at := map[string]any{"name": p.Name, "lat": p.Lat, "lon": p.Lon}
	if p.TZ != "" {
		at["tz"] = p.TZ
	}
	return map[string]any{"id": "p0", "name": p.Name, "place": at}, nil
}

// keys are the old settings that have a value.
func (o oldPlace) keys() []string {
	var out []string
	for i, x := range []string{o.city, o.lat, o.lon} {
		if x != "" {
			out = append(out, []string{"city", "lat", "lon"}[i])
		}
	}
	return out
}

// ownAPI is the source's own feed in UniDash, self/weather.
type ownAPI struct {
	base, token string
	client      *http.Client
}

// newOwnAPI is the source's way to UniDash, or nil when it runs without one (by hand).
func newOwnAPI(env func(string) string) *ownAPI {
	base, token := strings.TrimRight(env("UNIDASH_URL"), "/"), env("UNIDASH_TOKEN")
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
		return fmt.Errorf("%s %s: %s: %.300s", method, path, resp.Status, strings.TrimSpace(string(b)))
	}
	if out != nil && len(b) > 0 {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		return dec.Decode(out)
	}
	return nil
}

// rows reads every place, in key order.
func (a *ownAPI) rows(ctx context.Context) ([]map[string]any, error) {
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
		if err := a.do(ctx, "GET", self+"/records/places?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Rows...)
		if page.Next == nil || *page.Next == after || len(page.Rows) == 0 {
			return out, nil
		}
		after = *page.Next
	}
}

// move puts the old place into the places, unless its row is there already (a provisioning file gives the old
// settings again at each start), then takes the old settings away.
func (a *ownAPI) move(ctx context.Context, api api, old oldPlace, rows []map[string]any) error {
	there := false
	for _, r := range rows {
		there = there || r["id"] == "p0"
	}
	if !there {
		row, err := old.row(ctx, api)
		if err != nil {
			return err
		}
		if err := a.do(ctx, "POST", self+"/records/places", map[string]any{"upsert": []any{row}}, nil); err != nil {
			return err
		}
	}
	for _, k := range old.keys() {
		if err := a.do(ctx, "DELETE", self+"/settings/"+k, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// follow calls changed whenever the places change, and each time it connects (a change may have come while it
// wasn't), until ctx ends; it connects again as the stream drops, waiting longer each time.
func (a *ownAPI) follow(ctx context.Context, changed func()) {
	delay := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		a.stream(ctx, changed)
		if time.Since(start) > time.Minute {
			delay = time.Second
		}
		if !sleep(ctx, delay) {
			return
		}
		delay = min(2*delay, 30*time.Second)
	}
}

func (a *ownAPI) stream(ctx context.Context, changed func()) {
	req, err := http.NewRequestWithContext(ctx, "GET", a.base+"/api/stream?feeds=self/weather", nil)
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
	for sc.Scan() {
		if !bytes.Contains(sc.Bytes(), []byte(`"records"`)) { // its own messages, mostly: no need to read them
			continue
		}
		var ev struct {
			Records string `json:"records"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Records == "places" {
			changed()
		}
	}
}
