package e2e

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// External review (2026-11), finding D: the approval review compared two
// declarations, not what each approval grants. An earlier approver who
// withheld part of a right (links.create: upload, not view) saw that
// reduction silently undone by a later default approval of a version with
// the same declaration, which the review called unchanged. And an approval
// was not conditional on the approval it was compared against.

const xrNarrowSrc = `
-- VERSION
return drive.script {
  api = 1, title = "Links",
  rights = { { "drive.read", "binding" }, { "links.create", "binding", { "view", "upload" } } },
  actions = { give = { label = "Give", who = { run = { min_role = "viewer" } }, run = function(ctx) return {} end } },
}`

// uploadVersion uploads src as a new version of the script at name and
// returns the version's id (not approved).
func xrUpload(t *testing.T, admin *client, name, src string) string {
	t.Helper()
	b, err := scriptdecl.BuildBundle(map[string][]byte{"scripts/" + name + ".lua": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	code, up := admin.gzipPost("POST", "/api/v1/admin/scripts/bundles?source="+name, b)
	if code != 201 {
		t.Fatalf("upload %s: %d %v", name, code, up)
	}
	v := list(up["versions"])[0]
	if v["state"] != "fetched" {
		t.Fatalf("%s: %v", name, admin.ok("GET", "/api/v1/admin/script-versions/"+v["id"].(string), nil)["problems"])
	}
	return v["id"].(string)
}

func rightKeys(v any) string {
	var out []string
	for _, r := range list(v) {
		b, _ := json.Marshal(r["only"])
		out = append(out, r["right"].(string)+" "+r["scope"].(string)+" "+string(b))
	}
	return strings.Join(out, "; ")
}

func TestScriptsXReviewDReviewIsOfEffectiveGrants(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm := e.as(admin)
	v1 := xrUpload(t, adm, "links", strings.Replace(xrNarrowSrc, "VERSION", "v1", 1))
	approveOver(t, adm, v1, map[string]any{
		"rights": []any{
			map[string]any{"right": "drive.read", "scope": "binding"},
			map[string]any{"right": "links.create", "scope": "binding", "only": []string{"upload"}},
		}})

	// v2: the same declaration, other code.
	v2 := xrUpload(t, adm, "links", strings.Replace(xrNarrowSrc, "VERSION", "v2", 1))
	rev2 := adm.ok("GET", "/api/v1/admin/script-versions/"+v2, nil)
	ch := rev2["change"].(map[string]any)
	// What approving by default grants: the earlier reduction carried forward.
	if got := rightKeys(rev2["proposed"]); got != `drive.read binding null; links.create binding ["upload"]` {
		t.Errorf("the default grant should carry the earlier reduction forward: %s", got)
	}
	if got := rightKeys(ch["unchanged_rights"]); !strings.Contains(got, `links.create binding ["upload"]`) {
		t.Errorf("the review should say links.create stays upload only: %v", ch)
	}
	if len(list(ch["widened_rights"])) != 0 {
		t.Errorf("nothing widens by default: %v", ch["widened_rights"])
	}
	if got := rightKeys(rev2["withheld"]); got != `links.create binding ["view"]` {
		t.Errorf("the review should list what the earlier approval withheld: %s", got)
	}

	// Approve by default: upload only, still.
	out := approveOver(t, adm, v2, nil)
	if got := rightKeys(out["granted"]); got != `drive.read binding null; links.create binding ["upload"]` {
		t.Fatalf("a default approval restored a withheld mode: %s", got)
	}

	// Restoring view is an explicit selection, and the review of that
	// selection shows it as a widening.
	v3 := xrUpload(t, adm, "links", strings.Replace(xrNarrowSrc, "VERSION", "v3", 1))
	pick := []any{
		map[string]any{"right": "drive.read", "scope": "binding"},
		map[string]any{"right": "links.create", "scope": "binding", "only": []string{"view", "upload"}},
	}
	b, _ := json.Marshal(pick)
	rev3 := adm.ok("GET", "/api/v1/admin/script-versions/"+v3+"?rights="+url.QueryEscape(string(b)), nil)
	if w := list(rev3["change"].(map[string]any)["widened_rights"]); len(w) != 1 || w[0]["right"] != "links.create" {
		t.Errorf("restoring view should show as a widening: %v", rev3["change"])
	}
	out = approveOver(t, adm, v3, map[string]any{"rights": pick})
	if got := rightKeys(out["granted"]); got != `drive.read binding null; links.create binding ["upload","view"]` && got != `drive.read binding null; links.create binding ["view","upload"]` {
		t.Fatalf("an explicit selection: %s", got)
	}
}

// Approval is conditional on the approval the reviewer compared against:
// a concurrent approval in between makes it stale (409, with a fresh
// review).
func TestScriptsXReviewDApprovalIsConditionalOnBaseline(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm := e.as(admin)
	v1 := xrUpload(t, adm, "links", strings.Replace(xrNarrowSrc, "VERSION", "v1", 1))
	approveOver(t, adm, v1, nil)

	v2 := xrUpload(t, adm, "links", strings.Replace(xrNarrowSrc, "VERSION", "v2", 1))
	v3 := xrUpload(t, adm, "links", strings.Replace(xrNarrowSrc, "VERSION", "v3", 1))
	rev2 := adm.ok("GET", "/api/v1/admin/script-versions/"+v2, nil) // compared against v1
	rev3 := adm.ok("GET", "/api/v1/admin/script-versions/"+v3, nil)
	// Someone approves v3 (narrowed) meanwhile.
	body3 := map[string]any{"version_sha256": rev3["sha256"], "rights": []any{map[string]any{"right": "drive.read", "scope": "binding"}}}
	if rev3["baseline"] != nil {
		body3["baseline"] = rev3["baseline"]
	}
	adm.ok("POST", "/api/v1/admin/script-versions/"+v3+"/approve", body3)
	body2 := map[string]any{"version_sha256": rev2["sha256"]}
	if rev2["baseline"] != nil {
		body2["baseline"] = rev2["baseline"]
	}
	code, body, _ := adm.do("POST", "/api/v1/admin/script-versions/"+v2+"/approve", body2)
	if code != 409 {
		t.Fatalf("an approval compared against a superseded baseline: %d %s", code, body)
	}
	var fresh map[string]any
	_ = json.Unmarshal(body, &fresh)
	if r, _ := fresh["review"].(map[string]any); r == nil || r["baseline"] == rev2["baseline"] {
		t.Fatalf("the refusal should carry a fresh review: %s", body)
	}
	// Leaving the baseline out is stale too, once a version is approved.
	if code, body, _ := adm.do("POST", "/api/v1/admin/script-versions/"+v2+"/approve", map[string]any{"version_sha256": rev2["sha256"]}); code != 409 {
		t.Fatalf("an approval with no baseline over an approved version: %d %s", code, body)
	}
}
