package e2e

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// changeStream opens GET /api/v1/stream as c and hands on each change's data.
func changeStream(t *testing.T, c *client) <-chan map[string]any {
	t.Helper()
	req, _ := http.NewRequestWithContext(c.e.ctx, "GET", c.e.ts.URL+"/api/v1/stream", nil)
	if c.bear != "" {
		req.Header.Set("Authorization", "Bearer "+c.bear)
	}
	resp, err := c.http.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", err, resp)
	}
	t.Cleanup(func() { resp.Body.Close() })
	out := make(chan map[string]any, 100)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		change := false
		for sc.Scan() {
			l := sc.Text()
			switch {
			case l == "event: change":
				change = true
			case change && strings.HasPrefix(l, "data: "):
				var m map[string]any
				if json.Unmarshal([]byte(l[6:]), &m) == nil {
					out <- m
				}
			case l == "":
				change = false
			}
		}
	}()
	return out
}

// changeFor waits for the change about node on s.
func changeFor(t *testing.T, who string, s <-chan map[string]any, node string) map[string]any {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case m := <-s:
			if m["node_id"] == node {
				return m
			}
		case <-timeout:
			t.Fatalf("%s: no change for %s", who, node)
		}
	}
}

// A change carries `origin` (the writing token's id) only in the copy
// delivered to that same token's stream, so a client can ignore its own
// echoes; another token of the same person and other people never see it,
// and no event read elsewhere carries it.
func TestStreamOrigin(t *testing.T) {
	e := setup(t, "")
	ch, br, h := e.as(member), e.as(member2), e.as(admin)
	dir := ch.mkdir(ch.root(), "Echoes")
	ch.ok("POST", "/api/v1/nodes/"+dir+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	laptop := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "laptop"})
	desktop := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "desktop"})
	viaLaptop, viaDesktop := e.anon().withToken(laptop["token"].(string)), e.anon().withToken(desktop["token"].(string))
	viaOther := e.anon().withToken(br.tokenFor("other person", nil))
	streams := map[string]<-chan map[string]any{
		"writing token":                 changeStream(t, viaLaptop),
		"same person, another token":    changeStream(t, viaDesktop),
		"same person, web session":      changeStream(t, ch),
		"another person, a token":       changeStream(t, viaOther),
		"another person, a web session": changeStream(t, br),
	}
	time.Sleep(300 * time.Millisecond)

	made := viaLaptop.mkdir(dir, "from the laptop")
	for who, s := range streams {
		m := changeFor(t, who, s, made)
		if who == "writing token" {
			if m["origin"] != laptop["id"] {
				t.Fatalf("%s: origin %v, want the token's id %v", who, m["origin"], laptop["id"])
			}
		} else if _, ok := m["origin"]; ok {
			t.Fatalf("%s sees origin: %v", who, m)
		}
	}
	// A write from the web session has no token: no stream gets an origin.
	web := ch.mkdir(dir, "from the browser")
	for who, s := range streams {
		if m := changeFor(t, who, s, web); m["origin"] != nil {
			t.Fatalf("%s: a session write has origin: %v", who, m)
		}
	}
	// The event itself, read anywhere else, says nothing of the token.
	id := laptop["id"].(string)
	for _, c := range []*client{ch, br, h} {
		for _, p := range []string{"/api/v1/nodes/" + made + "/activity", "/api/v1/nodes/" + dir + "/activity"} {
			if code, b, _ := c.do("GET", p, nil); code == 200 && strings.Contains(string(b), id) {
				t.Fatalf("%s names the token: %s", p, b)
			}
		}
	}
	if _, b, _ := h.do("GET", "/api/v1/admin/events?node_id="+made, nil); strings.Contains(string(b), id) || !strings.Contains(string(b), "folder.created") {
		t.Fatalf("admin events: %s", b)
	}
}
