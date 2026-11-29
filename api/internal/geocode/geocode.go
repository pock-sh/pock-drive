// Package geocode turns an address someone typed into places to pick from,
// through a Nominatim server (OpenStreetMap's by default). Used only when a
// person searches for an address while setting a location, so it keeps to
// Nominatim's usage policy: one request a second at most, an identifying
// User-Agent, and answers cached. Answers are cached per person: a shared
// cache would answer faster for an address someone else looked up, which
// tells the next person that someone did.
package geocode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// MaxQuery is the longest address accepted (characters).
const MaxQuery = 200

type Result struct {
	Label string  `json:"label"`
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	// BBox, when known: south, west, north, east.
	BBox []float64 `json:"bbox,omitempty"`
	// Address: the parts of the address, when Nominatim knows them (a
	// script's address field fills its form from them).
	Address *Address `json:"address,omitempty"`
}

// Address is a result's address in the parts an address field takes
// (docs/scripts-v2-spec.md S-20): each at most maxPart characters.
type Address struct {
	Line1    string `json:"line1,omitempty"`
	Locality string `json:"locality,omitempty"`
	Region   string `json:"region,omitempty"`
	Postcode string `json:"postcode,omitempty"`
	Country  string `json:"country,omitempty"` // ISO 3166-1 alpha-2, capitals
}

const (
	// maxResults: the most results one search answers.
	maxResults = 6
	// maxPart, maxLabel: the longest address part and label kept.
	maxPart  = 200
	maxLabel = 300
	// perPerson: the shortest gap between one person's searches (a search
	// is on Enter, never as someone types).
	perPerson = time.Second
)

var (
	ErrOff  = errors.New("address search is off")
	ErrBusy = errors.New("address search is busy: try again in a moment")
	// ErrQuery: the address is empty or longer than MaxQuery.
	ErrQuery = fmt.Errorf("an address of 1 to %d characters", MaxQuery)
)

type Client struct {
	base  string
	agent string
	http  *http.Client
	// Wait is the gap kept between requests (1 s: Nominatim's limit).
	Wait time.Duration

	mu    sync.Mutex
	next  time.Time
	cache map[string]cached
	// last: each person's last search (perPerson).
	last map[string]time.Time
}

type cached struct {
	at  time.Time
	out []Result
}

const (
	cacheFor  = 24 * time.Hour
	cacheSize = 500
	// A request waits this long at most for its turn before giving up.
	maxQueue = 3 * time.Second
)

// New returns nil (address search off) when base is empty or "off".
func New(base, agent string) *Client {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" || base == "off" {
		return nil
	}
	return &Client{base: base, agent: agent, http: &http.Client{Timeout: 8 * time.Second}, Wait: time.Second, cache: map[string]cached{}, last: map[string]time.Time{}}
}

func (c *Client) Enabled() bool { return c != nil }

// Search looks an address up for who (the person asking: their answers
// are cached for them alone). lang is the person's Accept-Language.
func (c *Client) Search(ctx context.Context, who, q, lang string) ([]Result, error) {
	if c == nil {
		return nil, ErrOff
	}
	q = strings.Join(strings.Fields(q), " ")
	if q == "" || utf8.RuneCountInString(q) > MaxQuery {
		return nil, ErrQuery
	}
	if len(lang) > 64 {
		lang = lang[:64]
	}
	key := who + "\x00" + strings.ToLower(q) + "\x00" + lang
	if out, ok := c.fromCache(key); ok {
		return out, nil
	}
	if !c.mayAsk(who) {
		return nil, ErrBusy
	}
	if err := c.turn(ctx); err != nil {
		return nil, err
	}
	u := c.base + "/search?" + url.Values{"q": {q}, "format": {"jsonv2"}, "limit": {strconv.Itoa(maxResults)}, "addressdetails": {"1"}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.agent)
	if lang != "" {
		req.Header.Set("Accept-Language", lang)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("address search: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		return nil, ErrBusy
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("address search: %s", res.Status)
	}
	var raw []struct {
		Name string            `json:"display_name"`
		Lat  string            `json:"lat"`
		Lon  string            `json:"lon"`
		BBox []string          `json:"boundingbox"` // south, north, west, east
		Addr map[string]string `json:"address"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 1<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("address search: %w", err)
	}
	out := make([]Result, 0, len(raw))
	for _, r := range raw {
		lat, err1 := strconv.ParseFloat(r.Lat, 64)
		lon, err2 := strconv.ParseFloat(r.Lon, 64)
		// Written so NaN fails too.
		if err1 != nil || err2 != nil || !(lat >= -90 && lat <= 90) || !(lon >= -180 && lon <= 180) {
			continue
		}
		if len(out) == maxResults {
			break
		}
		res := Result{Label: clip(r.Name, maxLabel), Lat: lat, Lon: lon, Address: address(r.Addr)}
		if b := floats(r.BBox); len(b) == 4 {
			res.BBox = []float64{b[0], b[2], b[1], b[3]}
		}
		out = append(out, res)
	}
	c.toCache(key, out)
	return out, nil
}

// turn waits for this request's slot, one a second across the process.
func (c *Client) turn(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	at := c.next
	if at.Before(now) {
		at = now
	}
	if at.Sub(now) > maxQueue {
		c.mu.Unlock()
		return ErrBusy
	}
	c.next = at.Add(c.Wait)
	c.mu.Unlock()
	if d := time.Until(at); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

func (c *Client) fromCache(key string) ([]Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[key]
	if !ok || time.Since(e.at) > cacheFor {
		return nil, false
	}
	return e.out, true
}

func (c *Client) toCache(key string, out []Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) >= cacheSize {
		var oldK string
		var oldT time.Time
		for k, e := range c.cache {
			if oldK == "" || e.at.Before(oldT) {
				oldK, oldT = k, e.at
			}
		}
		delete(c.cache, oldK)
	}
	c.cache[key] = cached{at: time.Now(), out: out}
}

// mayAsk: who has not searched within perPerson (and remembers this one).
func (c *Client) mayAsk(who string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if t, ok := c.last[who]; ok && now.Sub(t) < perPerson {
		return false
	}
	if len(c.last) >= 10000 {
		for k, t := range c.last {
			if now.Sub(t) >= perPerson {
				delete(c.last, k)
			}
		}
	}
	c.last[who] = now
	return true
}

// address maps Nominatim's addressdetails to an address field's parts:
// house number and road; the suburb, else the city, town or village; the
// state; the postcode; the country code.
func address(a map[string]string) *Address {
	if len(a) == 0 {
		return nil
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(a[k]); v != "" {
				return clip(v, maxPart)
			}
		}
		return ""
	}
	out := &Address{
		Line1:    clip(strings.TrimSpace(strings.TrimSpace(a["house_number"])+" "+first("road", "pedestrian", "footway", "street")), maxPart),
		Locality: first("suburb", "city", "town", "village", "hamlet", "municipality"),
		Region:   first("state", "region", "province", "county"),
		Postcode: first("postcode"),
	}
	if cc := strings.ToUpper(strings.TrimSpace(a["country_code"])); len(cc) == 2 && cc[0] >= 'A' && cc[0] <= 'Z' && cc[1] >= 'A' && cc[1] <= 'Z' {
		out.Country = cc
	}
	if *out == (Address{}) {
		return nil
	}
	return out
}

// clip is s cut to at most n characters, without control characters.
func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n])
	}
	return s
}

func floats(ss []string) []float64 {
	out := make([]float64, 0, len(ss))
	for _, s := range ss {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil
		}
		out = append(out, f)
	}
	return out
}
