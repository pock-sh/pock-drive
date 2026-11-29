package e2e

import (
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/geocode"
)

func placeNames(p map[string]any) []string {
	var out []string
	for _, it := range list(p["items"]) {
		out = append(out, it["node"].(map[string]any)["name"].(string))
	}
	return out
}

func geoOf(n map[string]any) map[string]any {
	g, _ := n["geo"].(map[string]any)
	return g
}

func TestLocations(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	proj := ch.mkdir(root, "100 Harris")
	photo := ch.upload(proj, "site.jpg", "image/jpeg", pngBytes(t, color.White))
	pid := photo["id"].(string)
	other := ch.upload(proj, "notes.txt", "text/plain", []byte("notes"))
	secret := ch.mkdir(root, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	hidden := ch.upload(secret, "home.jpg", "image/jpeg", []byte("x"))

	// Set by hand on a folder and a file.
	f := ch.ok("PUT", "/api/v1/nodes/"+proj+"/geo", map[string]any{"lat": -33.8688, "lon": 151.1956, "label": "  100 Harris St, Pyrmont "})
	if g := geoOf(f); g == nil || g["lat"] != -33.8688 || g["lon"] != 151.1956 || g["source"] != "manual" || g["label"] != "100 Harris St, Pyrmont" {
		t.Fatalf("folder geo: %v", f["geo"])
	}
	ch.ok("PUT", "/api/v1/nodes/"+hidden["id"].(string)+"/geo", map[string]any{"lat": -33.9, "lon": 151.2})

	// Bad input.
	ch.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+pid+"/geo", map[string]any{"lat": 91, "lon": 0})
	ch.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+pid+"/geo", map[string]any{"lon": 0})
	ch.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+pid+"/geo", map[string]any{"lat": 1, "lon": 1, "label": strings.Repeat("x", 201)})
	sc := ch.expect(201, "POST", "/api/v1/nodes/"+root+"/shortcuts", map[string]any{"target_id": proj, "name": "Harris link"})
	ch.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+sc["id"].(string)+"/geo", map[string]any{"lat": 1, "lon": 1})

	// What the file says, as the worker records it.
	e.exec(`INSERT INTO node_locations (node_id, source, lat, lon, read_from, version_id)
		SELECT id, 'file', 51.5, -0.12, 'photo', current_version_id FROM nodes WHERE id = $1`, pid)
	got := ch.ok("GET", "/api/v1/nodes/"+pid, nil)["node"].(map[string]any)
	if g := geoOf(got); g == nil || g["source"] != "photo" || g["lat"] != 51.5 {
		t.Fatalf("file geo: %v", got["geo"])
	}
	// The hand-set one wins, and clearing it shows the file's again.
	ch.ok("PUT", "/api/v1/nodes/"+pid+"/geo", map[string]any{"lat": 10, "lon": 20})
	kids := byName(ch.ok("GET", "/api/v1/nodes/"+proj+"/children", nil))
	if g := geoOf(kids["site.jpg"]); g == nil || g["source"] != "manual" || g["lat"] != 10.0 {
		t.Fatalf("listing geo: %v", kids["site.jpg"]["geo"])
	}
	if kids["notes.txt"]["geo"] != nil {
		t.Fatalf("unlocated file has geo: %v", kids["notes.txt"]["geo"])
	}
	cleared := ch.ok("DELETE", "/api/v1/nodes/"+pid+"/geo", nil)
	if g := geoOf(cleared); g == nil || g["source"] != "photo" {
		t.Fatalf("after clear: %v", cleared["geo"])
	}
	ch.ok("DELETE", "/api/v1/nodes/"+other["id"].(string)+"/geo", nil) // nothing to clear: fine
	if n := len(adminEvents(h, "node.location_set")); n != 3 {
		t.Fatalf("location_set events: %d", n)
	}
	if n := len(adminEvents(h, "node.location_removed")); n != 1 {
		t.Fatalf("location_removed events: %d", n)
	}

	// The map: everything located under a folder, the folder included,
	// only what the viewer can read on their own account.
	if got := strings.Join(placeNames(ch.ok("GET", "/api/v1/nodes/"+root+"/places", nil)), ","); got != "site.jpg,home.jpg,100 Harris" {
		t.Fatalf("member places: %s", got)
	}
	if got := strings.Join(placeNames(br.ok("GET", "/api/v1/nodes/"+root+"/places", nil)), ","); got != "site.jpg,100 Harris" {
		t.Fatalf("other member places: %s", got)
	}
	// An admin sees no further than their own grants on the map.
	if got := strings.Join(placeNames(h.ok("GET", "/api/v1/nodes/"+root+"/places", nil)), ","); got != "site.jpg,100 Harris" {
		t.Fatalf("admin places: %s", got)
	}
	if got := strings.Join(placeNames(ch.ok("GET", "/api/v1/nodes/"+proj+"/places", nil)), ","); got != "site.jpg,100 Harris" {
		t.Fatalf("folder places: %s", got)
	}
	// In a map view: Sydney only, London only, and across the antimeridian.
	if got := strings.Join(placeNames(ch.ok("GET", "/api/v1/nodes/"+root+"/places?bbox=-34.2,150.5,-33.5,151.5", nil)), ","); got != "home.jpg,100 Harris" {
		t.Fatalf("sydney view: %s", got)
	}
	if got := strings.Join(placeNames(ch.ok("GET", "/api/v1/nodes/"+root+"/places?bbox=51,-1,52,1", nil)), ","); got != "site.jpg" {
		t.Fatalf("london view: %s", got)
	}
	if got := strings.Join(placeNames(ch.ok("GET", "/api/v1/nodes/"+root+"/places?bbox=-40,150,0,-170", nil)), ","); got != "home.jpg,100 Harris" {
		t.Fatalf("antimeridian view: %s", got)
	}
	ch.errOf(422, "invalid", "GET", "/api/v1/nodes/"+root+"/places?bbox=1,2,3", nil)
	ch.errOf(422, "invalid", "GET", "/api/v1/nodes/"+pid+"/places", nil)
	// Trashed things leave the map.
	ch.ok("DELETE", "/api/v1/nodes/"+pid, nil)
	if got := strings.Join(placeNames(ch.ok("GET", "/api/v1/nodes/"+proj+"/places", nil)), ","); got != "100 Harris" {
		t.Fatalf("after trash: %s", got)
	}

	// Never on public links.
	l := ch.expect(201, "POST", "/api/v1/nodes/"+proj+"/links", map[string]any{"mode": "view"})
	base := "/api/public/links/" + l["url"].(string)[strings.LastIndex(l["url"].(string), "/s/")+3:]
	code, b, _ := e.anon().do("GET", base, nil)
	if code != 200 || strings.Contains(string(b), "geo") || strings.Contains(string(b), "151.19") {
		t.Fatalf("public link: %d %s", code, b)
	}

	// Address search: off unless configured, then through the server.
	ch.errOf(501, "not_configured", "GET", "/api/v1/geocode?q=Pyrmont", nil)
	nom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"display_name":"Pyrmont NSW","lat":"-33.87","lon":"151.19"}]`))
	}))
	defer nom.Close()
	e.srv.Geocoder = geocode.New(nom.URL, "test")
	e.srv.Geocoder.Wait = 0
	res := list(ch.ok("GET", "/api/v1/geocode?q=Pyrmont", nil)["items"])
	if len(res) != 1 || res[0]["label"] != "Pyrmont NSW" {
		t.Fatalf("geocode: %v", res)
	}
	ch.errOf(422, "invalid", "GET", "/api/v1/geocode?q=", nil)
	e.anon().expect(401, "GET", "/api/v1/geocode?q=Pyrmont", nil)
}

func TestModelPlacement(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	m := ch.upload(root, "facade.usdz", "model/vnd.usdz+zip", []byte("usdz"))
	mid := m["id"].(string)
	// The worker's GLB copy: the map can draw it.
	e.exec(`INSERT INTO derivatives (version_id, kind, object_key, mime, size)
		SELECT current_version_id, 'model', 'k', 'model/gltf-binary', 5 FROM nodes WHERE id = $1`, mid)

	put := func(body map[string]any) map[string]any {
		return geoOf(ch.ok("PUT", "/api/v1/nodes/"+mid+"/geo", body))
	}
	g := put(map[string]any{"lat": -33.8, "lon": 151.2, "heading": -90, "scale": 0.001, "alt": 2.5, "anchor": "center"})
	if g["heading"] != 270.0 || g["scale"] != 0.001 || g["alt"] != 2.5 || g["anchor"] != "center" || g["model_size"] != 5.0 {
		t.Fatalf("placement: %v", g)
	}
	if g := put(map[string]any{"lat": -33.8, "lon": 151.2, "heading": 720}); g["heading"] != 0.0 || g["scale"] != nil || g["anchor"] != nil {
		t.Fatalf("replaced placement: %v", g)
	}
	for _, bad := range []map[string]any{
		{"lat": 1, "lon": 1, "scale": 0},
		{"lat": 1, "lon": 1, "scale": 1001},
		{"lat": 1, "lon": 1, "anchor": "top"},
		{"lat": 1, "lon": 1, "alt": 1e6},
	} {
		ch.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+mid+"/geo", bad)
	}
	// The map's places say which ones have a model to draw.
	p := ch.ok("GET", "/api/v1/nodes/"+root+"/places", nil)
	items := list(p["items"])
	if len(items) != 1 || items[0]["geo"].(map[string]any)["model_size"] != 5.0 || items[0]["geo"].(map[string]any)["model_file"] != nil {
		t.Fatalf("places: %v", p)
	}
	// A .glb is its own 3D copy; other files without one have none.
	glb := ch.upload(root, "tower.glb", "model/gltf-binary", []byte("glTF-ish"))
	gg := geoOf(ch.ok("PUT", "/api/v1/nodes/"+glb["id"].(string)+"/geo", map[string]any{"lat": 1, "lon": 2}))
	if gg["model_size"] != 8.0 || gg["model_file"] != true {
		t.Fatalf("glb geo: %v", gg)
	}
	// A georeferenced USD stands by its own origin.
	usd := ch.upload(root, "site.usdz", "model/vnd.usdz+zip", []byte("usdz"))
	e.exec(`INSERT INTO node_locations (node_id, source, lat, lon, read_from, version_id)
		SELECT id, 'file', -33.8688, 151.1956, 'usd', current_version_id FROM nodes WHERE id = $1`, usd["id"])
	ug := geoOf(ch.ok("GET", "/api/v1/nodes/"+usd["id"].(string), nil)["node"].(map[string]any))
	if ug["source"] != "usd" || ug["anchor"] != "origin" {
		t.Fatalf("usd geo: %v", ug)
	}
	txt := ch.upload(root, "notes.txt", "text/plain", []byte("x"))
	if gt := geoOf(ch.ok("PUT", "/api/v1/nodes/"+txt["id"].(string)+"/geo", map[string]any{"lat": 1, "lon": 2})); gt["model_size"] != nil || gt["model_file"] != nil {
		t.Fatalf("txt geo: %v", gt)
	}
}
