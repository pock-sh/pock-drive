package e2e

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// External review (2026-11), finding A: a share link's address returned
// as ordinary result data (not through run.reveal) was stored on the run
// and stayed readable after the starter lost the right to make that link.

const xrLinkSrc = `
return drive.script {
  api = 1, title = "Hand out",
  rights = { { "drive.read", "binding" }, { "links.create", "binding", { "view" } } },
  actions = { give = { label = "Give", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local l = drive.links.create(ctx.binding.folder_id, { mode = "view" })
    local listed = drive.links.list(ctx.binding.folder_id).links[1]
    print("made " .. tostring(l.url) .. " listed " .. tostring(listed.url))
    run.reveal(l.id)
    return { link = l.url, listed = listed.url, id = l.id, again = "see " .. tostring(l.url) }
  end } },
}`

var shareAddress = regexp.MustCompile(`/s/[A-Za-z0-9_-]{8,}`)

func TestScriptsXReviewALinkAddressNotInResult(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, mgr := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	g := adm.ok("POST", "/api/v1/nodes/"+box+"/grants", map[string]any{"principal_type": "user", "principal_id": mgr.user["id"], "role": "manager"})
	_, bs := bindScript(t, adm, "handout", xrLinkSrc, box)

	r := mgr.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/give/runs", map[string]any{})
	if r["state"] != "succeeded" {
		t.Fatalf("run: %v", r)
	}
	rev := list(r["revealed"])
	if len(rev) != 1 || !shareAddress.MatchString(str(rev[0]["url"])) {
		t.Fatalf("the starter, who may make the link, gets its address through the reveal: %v", r["revealed"])
	}
	res, _ := r["result"].(map[string]any)
	if res == nil || res["id"] == nil {
		t.Fatalf("the result keeps the link's opaque reference: %v", r["result"])
	}
	if b, _ := json.Marshal(r["result"]); shareAddress.Match(b) {
		t.Errorf("the run's result carries a share address: %s", b)
	}

	var stored string
	if err := e.pool.QueryRow(e.ctx, `SELECT coalesce(result::text, '') || log::text || calls::text || writes::text || revealed::text FROM script_runs WHERE id = $1`, r["id"]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if shareAddress.MatchString(stored) {
		t.Errorf("the run's record stores a share address: %s", stored)
	}
	whole := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	if b, _ := json.Marshal(whole); shareAddress.Match(b) {
		t.Errorf("an admin reading the run sees a share address: %s", b)
	}

	// The starter is no longer a manager: they could not make that link
	// now, so no view of the run gives them its address.
	adm.expect(204, "DELETE", "/api/v1/grants/"+g["id"].(string), nil)
	shareWith(adm, box, mgr, "editor")
	again := mgr.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	if b, _ := json.Marshal(again); shareAddress.Match(b) {
		t.Errorf("after losing Share, the starter's view of the run still holds the address: %s", b)
	}
	if len(list(again["revealed"])) != 1 {
		t.Errorf("the revealed link is still named (without its address): %v", again["revealed"])
	}
}

// The redaction at write time is defence in depth: a script that builds a
// share address itself (the drive's public URL and a token it got some
// other way) still has it scrubbed from the stored result and log.
func TestScriptsXReviewAAddressRedactedAtWrite(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, mgr := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, box, mgr, "manager")
	l := adm.ok("POST", "/api/v1/nodes/"+box+"/links", map[string]any{"mode": "view"})
	addr := str(l["url"])
	if !shareAddress.MatchString(addr) {
		t.Fatalf("link: %v", l)
	}
	src := strings.Replace(`
return drive.script {
  api = 1, title = "Echo",
  rights = { { "drive.read", "binding" } },
  actions = { echo = { label = "Echo", who = { run = { min_role = "viewer" } }, run = function(ctx)
    print("ADDR")
    return { a = "ADDR", nested = { "x ADDR y" } }
  end } },
}`, "ADDR", addr, -1)
	_, bs := bindScript(t, adm, "echo", src, box)
	r := mgr.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/echo/runs", map[string]any{})
	if r["state"] != "succeeded" {
		t.Fatalf("run: %v", r)
	}
	var stored string
	if err := e.pool.QueryRow(e.ctx, `SELECT coalesce(result::text, '') || log::text FROM script_runs WHERE id = $1`, r["id"]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, addr) || shareAddress.MatchString(stored) {
		t.Errorf("a share address in a result or log is stored: %s", stored)
	}
	if !strings.Contains(stored, "/s/") {
		t.Errorf("the redaction should leave a marker where the address was: %s", stored)
	}
}

func str(v any) string { s, _ := v.(string); return s }
