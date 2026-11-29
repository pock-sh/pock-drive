package geocode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSearch(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/search" || r.URL.Query().Get("q") != "100 Harris St Pyrmont" || r.URL.Query().Get("format") != "jsonv2" || r.URL.Query().Get("addressdetails") != "1" {
			t.Errorf("unexpected request %s", r.URL)
		}
		if r.Header.Get("User-Agent") != "pock-drive-test" || r.Header.Get("Accept-Language") != "en-AU" {
			t.Errorf("headers %v", r.Header)
		}
		w.Write([]byte(`[{"display_name":"100 Harris Street, Pyrmont","lat":"-33.8688","lon":"151.1956","boundingbox":["-33.87","-33.86","151.19","151.20"]},
			{"display_name":"bad","lat":"x","lon":"1"}]`))
	}))
	defer srv.Close()
	c := New(srv.URL+"/", "pock-drive-test")
	c.Wait = 0
	out, err := c.Search(context.Background(), "u1", "  100 Harris   St Pyrmont ", "en-AU")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Label != "100 Harris Street, Pyrmont" || out[0].Lat != -33.8688 || out[0].Lon != 151.1956 {
		t.Fatalf("got %+v", out)
	}
	if b := out[0].BBox; len(b) != 4 || b[0] != -33.87 || b[1] != 151.19 || b[2] != -33.86 || b[3] != 151.20 {
		t.Fatalf("bbox %v", b)
	}
	// Cached: the same address (any case) doesn't ask again.
	if _, err := c.Search(context.Background(), "u1", "100 harris st pyrmont", "en-AU"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestOffAndLimits(t *testing.T) {
	if New("off", "x") != nil || New("", "x") != nil {
		t.Fatal("off should be nil")
	}
	var c *Client
	if _, err := c.Search(context.Background(), "u", "x", ""); err != ErrOff {
		t.Fatalf("err = %v", err)
	}
	c = New("http://127.0.0.1:1", "x")
	long := make([]byte, MaxQuery+1)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := c.Search(context.Background(), "u", string(long), ""); err == nil {
		t.Fatal("long query accepted")
	}
	if _, err := c.Search(context.Background(), "u", "   ", ""); err == nil {
		t.Fatal("empty query accepted")
	}
}

func TestOneASecond(t *testing.T) {
	c := New("http://unused", "x")
	c.Wait = 50 * time.Millisecond
	start := time.Now()
	for range 3 {
		if err := c.turn(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Fatalf("three turns took %v", d)
	}
	// A queue longer than maxQueue is refused rather than held.
	c.next = time.Now().Add(maxQueue + time.Second)
	if err := c.turn(context.Background()); err != ErrBusy {
		t.Fatalf("err = %v", err)
	}
}

// F3 (docs/scripts-v2-spec.md S-20): the cache is per person (a shared one
// would answer faster for what someone else looked up), one person searches
// at most once a second, results are bounded, and addressdetails fills an
// address field's parts. A fake Nominatim only; never a real service.
func TestPerPersonAndAddress(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var b strings.Builder
		b.WriteString(`[{"display_name":"Avengers Tower, 200 Park Avenue\u0007, New York","lat":"40.7536","lon":"-73.9764",
			"address":{"house_number":"200","road":"Park Avenue","city":"New York","state":"New York","postcode":"10166","country_code":"us"}},
			{"display_name":"nan","lat":"NaN","lon":"1"},
			{"display_name":"far","lat":"91","lon":"1"}`)
		for i := range 20 {
			b.WriteString(`,{"display_name":"` + strings.Repeat("x", 400) + `","lat":"1","lon":"` + strconv.Itoa(i) + `","address":{"country_code":"zzz","road":"` + strings.Repeat("r", 300) + `"}}`)
		}
		b.WriteString("]")
		w.Write([]byte(b.String()))
	}))
	defer srv.Close()
	c := New(srv.URL, "pock-drive-test")
	c.Wait = 0
	out, err := c.Search(context.Background(), "alice", "Avengers Tower", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != maxResults {
		t.Fatalf("%d results", len(out))
	}
	a := out[0].Address
	if a == nil || *a != (Address{Line1: "200 Park Avenue", Locality: "New York", Region: "New York", Postcode: "10166", Country: "US"}) {
		t.Fatalf("address %+v", a)
	}
	if strings.ContainsRune(out[0].Label, 7) {
		t.Fatalf("label kept a control character: %q", out[0].Label)
	}
	for _, r := range out[1:] {
		if utf8.RuneCountInString(r.Label) > maxLabel || r.Address == nil || r.Address.Country != "" || utf8.RuneCountInString(r.Address.Line1) > maxPart {
			t.Fatalf("unbounded: %+v", r)
		}
	}
	// Alice again at once: her own cache, no request.
	if _, err := c.Search(context.Background(), "alice", "avengers tower", ""); err != nil || calls.Load() != 1 {
		t.Fatalf("alice's cache: %v %d", err, calls.Load())
	}
	// Bob asks the same: his own request, not Alice's answer.
	if _, err := c.Search(context.Background(), "bob", "Avengers Tower", ""); err != nil || calls.Load() != 2 {
		t.Fatalf("bob shares alice's cache: %v %d", err, calls.Load())
	}
	// Bob again within a second, something new: refused as busy, nothing sent.
	if _, err := c.Search(context.Background(), "bob", "Stark Industries", ""); err != ErrBusy || calls.Load() != 2 {
		t.Fatalf("bob's second search: %v %d", err, calls.Load())
	}
}

// A geocoder that fails or answers garbage degrades to an error the route
// maps to "unavailable"; it never panics or returns partial junk.
func TestUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "down" {
			w.WriteHeader(502)
			return
		}
		w.Write([]byte(`{not json`))
	}))
	defer srv.Close()
	c := New(srv.URL, "x")
	c.Wait = 0
	for i, q := range []string{"down", "garbage"} {
		if out, err := c.Search(context.Background(), "u"+strconv.Itoa(i), q, ""); err == nil || out != nil || err == ErrBusy || err == ErrOff {
			t.Fatalf("%s: %v %v", q, out, err)
		}
	}
}
