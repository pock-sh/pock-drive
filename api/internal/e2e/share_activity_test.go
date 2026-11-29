package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// fakeGeo places one documentation address in Austin.
type fakeGeo struct{}

func (fakeGeo) Locate(ip string) *core.GeoPlace {
	if ip == "203.0.113.7" {
		return &core.GeoPlace{Country: "US", CountryName: "United States", Region: "Texas", City: "Austin", Lat: 30.27, Lon: -97.74}
	}
	return nil
}

// visitorRT makes an anonymous client look like an outside visitor: a
// public address and a desktop Chrome.
type visitorRT struct{ rt http.RoundTripper }

func (v visitorRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	r.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	return v.rt.RoundTrip(r)
}

func TestShareLinkSlugsEditsAndActivity(t *testing.T) {
	e := setup(t, "")
	e.svc.Geo = fakeGeo{}
	ch := e.as(member)
	root := ch.root()
	dir := ch.mkdir(root, "SOC 2")
	f := ch.upload(dir, "policy.txt", "text/plain", []byte("security policy"))
	fid := f["id"].(string)

	// A readable address, next to the token one.
	l := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "download", "password": "hunter22", "slug": "SOC2-Audit"})
	if !strings.HasSuffix(l["url"].(string), "/s/soc2-audit") || !strings.Contains(l["token_url"].(string), "/s/") || l["slug"] != "soc2-audit" {
		t.Fatalf("slug link: %v", l)
	}
	ch.expect(409, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "view", "slug": "soc2-audit"})
	ch.expect(422, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "view", "slug": "-no"})
	id := l["id"].(string)

	anon := e.anon()
	anon.http.Transport = visitorRT{anon.http.Transport}
	base := "/api/public/links/soc2-audit"
	if r := anon.ok("GET", base, nil); r["requires_password"] != true {
		t.Fatalf("slug link opened without its password: %v", r)
	}
	anon.expect(403, "POST", base+"/unlock", map[string]any{"password": "wrong-one"})
	anon.expect(204, "POST", base+"/unlock", map[string]any{"password": "hunter22"})
	if r := anon.ok("GET", base, nil); r["node"] == nil || r["member"] != nil {
		t.Fatalf("unlocked link: %v", r)
	}
	anon.ok("GET", base+"/children", nil)
	// Two looks at the same file are one preview; then a download.
	for range 2 {
		anon.expect(302, "GET", base+"/content?node_id="+fid, nil)
	}
	anon.fetch(base + "/content?node_id=" + fid + "&disposition=attachment")

	// A signed-in member who can open the folder skips the password and is
	// told they manage its links.
	r := ch.ok("GET", base, nil)
	m, _ := r["member"].(map[string]any)
	if r["node"] == nil || m == nil || m["can_manage"] != true || m["link_id"] != id {
		t.Fatalf("member open: %v", r)
	}
	ch.ok("GET", base+"/children", nil)

	// Activity: the outsider counted once, the member listed but not counted.
	act := ch.ok("GET", "/api/v1/nodes/"+dir+"/share-activity?days=7", nil)
	tot := act["totals"].(map[string]any)
	if tot["visitors"] != 1.0 || tot["opens"] != 1.0 || tot["previews"] != 1.0 || tot["downloads"] != 1.0 || tot["failed_passwords"] != 1.0 {
		t.Fatalf("totals: %v", tot)
	}
	places := list(act["places"])
	if len(places) != 1 || places[0]["city"] != "Austin" || places[0]["visitors"] != 1.0 {
		t.Fatalf("places: %v", places)
	}
	if b := list(act["browsers"]); len(b) != 1 || b[0]["key"] != "Chrome" {
		t.Fatalf("browsers: %v", b)
	}
	if fs := list(act["files"]); len(fs) != 1 || fs[0]["name"] != "policy.txt" || fs[0]["downloads"] != 1.0 {
		t.Fatalf("files: %v", fs)
	}
	sawMember := false
	for _, ev := range list(act["events"]) {
		if ev["member"] != nil {
			sawMember = true
		}
	}
	if !sawMember {
		t.Fatalf("member visit not listed: %v", act["events"])
	}
	ls := list(act["links"])
	if len(ls) != 1 || ls[0]["opens"] != 1.0 || ls[0]["node_path"] != "/SOC 2" {
		t.Fatalf("links: %v", ls)
	}
	// The same on the file alone filters to its links (none of its own).
	if fl := list(ch.ok("GET", "/api/v1/nodes/"+fid+"/share-activity", nil)["links"]); len(fl) != 0 {
		t.Fatalf("file links: %v", fl)
	}
	// Only those who can share the folder see it; admins see every link.
	e.as(contractor).expect(404, "GET", "/api/v1/nodes/"+dir+"/share-activity", nil)
	if all := list(e.as(admin).ok("GET", "/api/v1/admin/share-activity", nil)["links"]); len(all) != 1 {
		t.Fatalf("admin links: %v", all)
	}

	// A new password locks out everyone who unlocked the old one.
	ch.ok("PATCH", "/api/v1/links/"+id, map[string]any{"password": "correct horse"})
	anon.expect(401, "GET", base+"/children", nil)
	anon.expect(204, "POST", base+"/unlock", map[string]any{"password": "correct horse"})
	anon.ok("GET", base+"/children", nil)
	// No password at all, a new address, and the old one stops.
	u := ch.ok("PATCH", "/api/v1/links/"+id, map[string]any{"password": "", "slug": "soc2-2026"})
	if u["has_password"] != false || !strings.HasSuffix(u["url"].(string), "/s/soc2-2026") {
		t.Fatalf("patched: %v", u)
	}
	anon.expect(404, "GET", base, nil)
	e.anon().ok("GET", "/api/public/links/soc2-2026/children", nil)
	// The token address keeps working.
	tok := u["token_url"].(string)[strings.LastIndex(u["token_url"].(string), "/s/")+3:]
	e.anon().ok("GET", "/api/public/links/"+tok, nil)
	// Expiry in the past is refused; revoking frees the address.
	ch.expect(422, "PATCH", "/api/v1/links/"+id, map[string]any{"expires_at": "2001-01-01T00:00:00Z"})
	ch.expect(204, "DELETE", "/api/v1/links/"+id, nil)
	ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "view", "slug": "soc2-2026"})
}

// TestShareActivityRestrictedChild: a manager of a folder sees nothing of the
// links inside a restricted folder below it that they can't open: no link,
// URL, visit or count. The inner folder's own manager and an admin do.
func TestShareActivityRestrictedChild(t *testing.T) {
	e := setup(t, "")
	e.svc.Geo = fakeGeo{}
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	parent := ch.mkdir(ch.root(), "Client share")
	ch.ok("POST", "/api/v1/nodes/"+parent+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "manager"})
	inner := ch.mkdir(parent, "Board only")
	ch.ok("PATCH", "/api/v1/nodes/"+inner, map[string]any{"restricted": true})
	secretFile := ch.upload(inner, "acquisition.txt", "text/plain", []byte("terms"))["id"].(string)
	outerFile := ch.upload(parent, "brochure.txt", "text/plain", []byte("hello"))["id"].(string)
	br.expect(404, "GET", "/api/v1/nodes/"+inner, nil)

	ch.expect(201, "POST", "/api/v1/nodes/"+secretFile+"/links", map[string]any{"mode": "download", "slug": "board-deal"})
	ch.expect(201, "POST", "/api/v1/nodes/"+outerFile+"/links", map[string]any{"mode": "download", "slug": "brochure"})
	anon := e.anon()
	anon.http.Transport = visitorRT{anon.http.Transport}
	anon.ok("GET", "/api/public/links/board-deal", nil)
	anon.ok("GET", "/api/public/links/board-deal", nil)
	anon.ok("GET", "/api/public/links/brochure", nil)

	links := func(c *client, node string) []string {
		var out []string
		for _, l := range list(c.ok("GET", "/api/v1/nodes/"+node+"/share-activity?days=7", nil)["links"]) {
			out = append(out, l["node_name"].(string))
		}
		return out
	}
	act := br.ok("GET", "/api/v1/nodes/"+parent+"/share-activity?days=7", nil)
	if got := links(br, parent); len(got) != 1 || got[0] != "brochure.txt" {
		t.Fatalf("parent manager's links: %v", got)
	}
	if tot := act["totals"].(map[string]any); tot["opens"] != 1.0 {
		t.Fatalf("parent manager's totals count the hidden link: %v", tot)
	}
	for _, ev := range list(act["events"]) {
		if ev["node_id"] == secretFile {
			t.Fatalf("hidden link's visit listed: %v", ev)
		}
	}
	if b, _ := json.Marshal(act); strings.Contains(string(b), "board-deal") || strings.Contains(string(b), "acquisition") || strings.Contains(string(b), "Board only") {
		t.Fatalf("hidden link leaks: %s", b)
	}
	// The inner folder's own manager and an admin see both.
	if got := links(ch, parent); len(got) != 2 {
		t.Fatalf("owner: %v", got)
	}
	if got := links(ch, inner); len(got) != 1 || got[0] != "acquisition.txt" {
		t.Fatalf("inner manager: %v", got)
	}
	if got := links(h, parent); len(got) != 2 {
		t.Fatalf("admin on the folder: %v", got)
	}
	if all := list(h.ok("GET", "/api/v1/admin/share-activity?days=7", nil)["links"]); len(all) != 2 {
		t.Fatalf("admin view: %v", all)
	}
}

func TestParseUserAgent(t *testing.T) {
	for ua, want := range map[string]core.Client{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36":                   {Browser: "Chrome", Version: "131", OS: "macOS", Device: "desktop"},
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0":           {Browser: "Edge", Version: "131", OS: "Windows", Device: "desktop"},
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1": {Browser: "Safari", Version: "18", OS: "iOS", Device: "mobile"},
		"curl/8.4.0": {Browser: "curl", Version: "8", OS: "Other", Device: "bot"},
		"Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)": {Browser: "Slackbot-LinkExpanding", OS: "Other", Device: "bot"},
	} {
		if got := core.ParseUserAgent(ua); got != want {
			t.Errorf("%s: got %+v want %+v", ua, got, want)
		}
	}
}
