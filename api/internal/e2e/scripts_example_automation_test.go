package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// examples/avengers-tower-automation, end to end with automation on: the
// bundle as it is in the repository (two scripts) is uploaded, reviewed,
// approved and bound; a file put into the tower's Inbox sets off intake's
// hook, which announces "delivered" on it; front desk's hook on that
// custom event tags the file. Both runs are one chain started by the
// event, with no person; the tag is the front desk's, on the person's file.
func TestScriptsExampleAutomation(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, editor := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, editor, "editor")
	inbox := adm.mkdir(tower, "Inbox")

	dir := filepath.Join("..", "..", "..", "examples", "avengers-tower-automation")
	files := map[string][]byte{}
	for _, f := range []string{"release.json", "scripts/intake.lua", "scripts/frontdesk.lua"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		files[f] = b
	}
	bundle, err := scriptdecl.BuildBundle(files)
	if err != nil {
		t.Fatal(err)
	}
	code, up := adm.gzipPost("POST", "/api/v1/admin/scripts/bundles", bundle)
	if code != 201 || up["repo"] != "avengers-tower-automation" || len(list(up["versions"])) != 2 {
		t.Fatalf("upload: %d %v", code, up)
	}
	ids := map[string]string{}
	for _, v := range list(up["versions"]) {
		if v["state"] != "fetched" {
			t.Fatalf("%v: %v", v["path"], adm.ok("GET", "/api/v1/admin/script-versions/"+v["id"].(string), nil)["problems"])
		}
		approve(t, adm, v["id"].(string))
		ids[v["path"].(string)] = v["script_id"].(string)
	}
	// Front desk first: nothing announces "delivered" until intake is bound.
	for _, p := range []string{"scripts/frontdesk.lua", "scripts/intake.lua"} {
		adm.expect(201, "POST", "/api/v1/admin/scripts/"+ids[p]+"/bindings", map[string]any{"folder_id": tower})
	}
	runAutomation(t, e, false)

	file := editor.upload(inbox, "stark-plans.pdf", "application/pdf", []byte("%PDF-1.4 plans"))["id"].(string)
	outside := editor.upload(tower, "lobby.pdf", "application/pdf", []byte("%PDF-1.4 lobby"))["id"].(string)
	runAutomation(t, e, false)

	tags := func(id string) string {
		var out []string
		for _, tg := range list(editor.ok("GET", "/api/v1/nodes/"+id+"/tags", nil)["tags"]) {
			out = append(out, tg["tag"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := tags(file); got != "doc.kind:delivery" {
		t.Fatalf("the delivered file's tags: %q", got)
	}
	if got := tags(outside); got != "" {
		t.Fatalf("a file outside the Inbox was tagged: %q", got)
	}
	// One chain from the upload: intake at depth 0, front desk at 1, no person.
	var chain string
	if err := e.pool.QueryRow(e.ctx, `SELECT chain_id::text FROM script_runs WHERE script_id = $1`, ids["scripts/intake.lua"]).Scan(&chain); err != nil {
		t.Fatal(err)
	}
	c := adm.ok("GET", "/api/v1/admin/script-chains/"+chain, nil)
	var got []string
	for _, r := range list(c["runs"]) {
		got = append(got, fmt.Sprintf("%v:%v@%v", r["entry"], r["state"], r["depth"]))
	}
	if strings.Join(got, " ") != "file.created:succeeded@0 script.intake.delivered:succeeded@1" {
		t.Fatalf("chain: %v", got)
	}
	if ch := c["chain"].(map[string]any); ch["root_kind"] != "event" || ch["person"] != nil {
		t.Fatalf("chain: %v", ch)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_runs WHERE chain_id = $1 AND caller_id IS NOT NULL`, chain); n != 0 {
		t.Fatalf("%d runs with a person", n)
	}
}
