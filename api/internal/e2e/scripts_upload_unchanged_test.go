package e2e

import (
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// Coordinator S9: uploading a bundle again made a new "to review" version
// of every script in it, changed or not. A script whose newest version
// already has the same source gets no new version and asks for no review;
// the upload names it as unchanged, with the version it already has.
func TestScriptsUploadSkipsUnchangedScripts(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	a := e.as(admin)
	src := func(title string) []byte {
		return []byte(`return drive.script { api = 1, title = "` + title + `", rights = { { "drive.read", "binding" } },
  actions = { go = { label = "Go", run = function(ctx) return {} end } } }`)
	}
	upload := func(files map[string][]byte) map[string]any {
		b, err := scriptdecl.BuildBundle(files)
		if err != nil {
			t.Fatal(err)
		}
		code, up := a.gzipPost("POST", "/api/v1/admin/scripts/bundles?source=tower", b)
		if code != 201 {
			t.Fatalf("upload: %d %v", code, up)
		}
		return up
	}
	first := upload(map[string][]byte{"scripts/stamp.lua": src("Stamp"), "scripts/tidy.lua": src("Tidy")})
	var stamp string
	for _, v := range list(first["versions"]) {
		if strings.HasSuffix(v["path"].(string), "stamp.lua") {
			stamp = v["id"].(string)
			rev := a.ok("GET", "/api/v1/admin/script-versions/"+stamp, nil)
			a.ok("POST", "/api/v1/admin/script-versions/"+stamp+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
		}
	}
	second := upload(map[string][]byte{"scripts/stamp.lua": src("Stamp"), "scripts/tidy.lua": src("Tidy, again")})
	if u := second["unchanged"].([]any); len(u) != 1 || u[0] != stamp {
		t.Fatalf("unchanged: %v", second["unchanged"])
	}
	states := map[string]string{}
	for _, v := range list(second["versions"]) {
		states[v["path"].(string)] = v["state"].(string)
	}
	if states["scripts/stamp.lua"] != "approved" || states["scripts/tidy.lua"] != "fetched" {
		t.Fatalf("versions after the second upload: %v", states)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_versions v JOIN scripts sc ON sc.id = v.script_id WHERE sc.path = 'scripts/stamp.lua'`); n != 1 {
		t.Fatalf("stamp has %d versions, want 1", n)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_versions WHERE state = 'fetched'`); n != 2 {
		t.Fatalf("%d versions wait for review, want both of tidy's", n)
	}
}
