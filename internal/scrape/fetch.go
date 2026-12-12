// Package scrape collects job postings from public job-board APIs and careers pages.
package scrape

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
)

const (
	userAgent    = "Mozilla/5.0 (compatible; jobhunt/0.1; personal job search, low volume)"
	maxBodyBytes = 64 << 20
)

// Client fetches postings over plain HTTP. The zero value is ready to use.
type Client struct {
	HTTP *http.Client
	// Pause waits between requests; tests replace it to run without delays.
	Pause func(ctx context.Context, min, max time.Duration) error
}

func (c *Client) pause(ctx context.Context, min, max time.Duration) error {
	if c.Pause != nil {
		return c.Pause(ctx, min, max)
	}
	return jitter(ctx, min, max)
}

// jitter sleeps for a random duration between min and max, or until ctx is done.
func jitter(ctx context.Context, min, max time.Duration) error {
	d := min
	if max > min {
		d += rand.N(max - min)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// FetchText returns the body of an HTML page.
func (c *Client) FetchText(ctx context.Context, url string) (string, error) {
	b, err := c.get(ctx, url, "text/html,*/*")
	return string(b), err
}

func (c *Client) fetchJSON(ctx context.Context, url string) (any, error) {
	b, err := c.get(ctx, url, "application/json")
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("decode %s: %w", url, err)
	}
	return v, nil
}

func (c *Client) get(ctx context.Context, url, accept string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("%s for %s", res.Status, url)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBodyBytes {
		return nil, fmt.Errorf("response from %s is larger than %d MiB", url, maxBodyBytes>>20)
	}
	return b, nil
}

// object is a decoded JSON object. Job boards are loose about types, so a field of an
// unexpected type reads as absent rather than failing the whole board.
type object map[string]any

func asObject(v any) object {
	m, _ := v.(map[string]any)
	return m
}

func (o object) obj(key string) object { return asObject(o[key]) }

func (o object) objects(key string) []object {
	list, _ := o[key].([]any)
	out := make([]object, 0, len(list))
	for _, v := range list {
		if m := asObject(v); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// list returns an array that a job board always sends. Its absence means the response
// is an error or the API changed, not that the board is empty.
func (o object) list(key string) ([]object, error) {
	if _, ok := o[key].([]any); !ok {
		return nil, fmt.Errorf("unexpected response: no %q list", key)
	}
	return o.objects(key), nil
}

// str returns a string or number field as text.
func (o object) str(key string) string {
	switch v := o[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	}
	return ""
}

func (o object) bool(key string) bool {
	b, _ := o[key].(bool)
	return b
}

// num returns a numeric field, given as a number or a numeric string. Zero reads as absent.
func (o object) num(key string) *float64 {
	f, err := json.Number(o.str(key)).Float64()
	if err != nil || f == 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

// date returns an ISO timestamp from a date string or a Unix time in milliseconds.
func (o object) date(keys ...string) string {
	for _, key := range keys {
		s := o.str(key)
		if s == "" {
			continue
		}
		if n, ok := o[key].(json.Number); ok {
			if ms, err := n.Int64(); err == nil {
				return isoTime(time.UnixMilli(ms))
			}
		}
		for _, layout := range []string{
			time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05",
			"2006-01-02 15:04:05 MST", "2006-01-02 15:04:05", time.DateOnly,
		} {
			if t, err := time.Parse(layout, s); err == nil {
				return isoTime(t)
			}
		}
	}
	return ""
}

func isoTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func firstOf(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func joinNonEmpty(sep string, vals ...string) string {
	var out []string
	for _, v := range vals {
		if v != "" {
			out = append(out, v)
		}
	}
	return strings.Join(out, sep)
}
