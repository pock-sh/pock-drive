package e2e

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// refuserSrc ends every run with a declared refusal (or, with input
// "nope", an undeclared one); extra rights are added per case.
func refuserSrc(extra string) string {
	return `
return drive.script {
  api = 1, title = "Refuser",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }` + extra + ` },
  actions = { go = { label = "Go", who = { run = { min_role = "editor" } },
    form = { { name = "site", type = "text", label = "Site", max_length = 100 } },
    refusals = { needs_postcode = { field = "site", message = "Add the postcode." }, closed = { message = "Projects are closed this week." } },
    run = function(ctx, input)
      if input.site == "nope" then run.refuse("nope") end
      if input.site == "closed" then run.refuse("closed") end
      run.refuse("needs_postcode")
    end } },
}`
}

// Coordinator S1: an action's declared refusals (static text, shown at
// approval) reach the person who ran it even when the run is withheld,
// unless the script reads beyond them; a name not declared is a plain
// failure; the drive's own mark can't be forged by the script.
func TestScriptsDeclaredRefusals(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, ed := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, ed, "editor")
	run := func(binding, site string, preview bool) (map[string]any, map[string]any) {
		t.Helper()
		r := ed.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+binding+"/go/runs", map[string]any{"input": map[string]any{"site": site}, "preview": preview})
		full := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
		return ed.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil), full
	}
	for _, c := range []struct {
		name, extra string
		delivered   bool
	}{
		{"no beyond right", "", true},
		{"write-beyond only (withheld)", `, { "drive.write_beyond_caller", "binding" }`, true},
		{"read-beyond", `, { "drive.read_beyond_caller", "binding" }`, false},
	} {
		sid, b := bindScript(t, adm, "refuser"+fmt.Sprint(len(c.extra)), refuserSrc(c.extra), tower)
		// Approval says what the person is told.
		v := adm.ok("GET", "/api/v1/admin/scripts/"+sid, nil)
		ver := adm.ok("GET", "/api/v1/admin/script-versions/"+v["approved_version"].(map[string]any)["id"].(string), nil)
		want := scriptdecl.RefusalsTrust + " “Projects are closed this week.” and “Add the postcode.”."
		if !c.delivered {
			want = scriptdecl.RefusalsWithheldTrust
		}
		if !strings.Contains(fmt.Sprint(ver["trust"]), want) {
			t.Errorf("%s: approval's trust lacks %q: %v", c.name, want, ver["trust"])
		}
		for _, preview := range []bool{false, true} {
			mine, full := run(b[0], "", preview)
			er, _ := mine["error"].(map[string]any)
			fields, _ := er["fields"].(map[string]any)
			if c.delivered {
				if mine["state"] != "failed" || er["code"] != "script_failed" || er["message"] != "Add the postcode." ||
					fields["field:site"] != "Add the postcode." || fields["refusal"] != "needs_postcode" || fields["delivered"] != nil {
					t.Errorf("%s (preview %v): the person's view: %s", c.name, preview, mustJSON(mine))
				}
			} else if er["code"] != "failed" || strings.Contains(string(mustJSON(mine)), "postcode") {
				t.Errorf("%s (preview %v): a read-beyond run's refusal reached the person: %s", c.name, preview, mustJSON(mine))
			}
			// The admin reads the declared refusal either way.
			if fe, _ := full["error"].(map[string]any); fe["message"] != "Add the postcode." {
				t.Errorf("%s: the admin's view: %s", c.name, mustJSON(full))
			}
		}
		if !c.delivered {
			continue
		}
		// A refusal with no field.
		if mine, _ := run(b[0], "closed", false); mine["error"].(map[string]any)["message"] != "Projects are closed this week." {
			t.Errorf("%s: closed: %s", c.name, mustJSON(mine))
		}
		// A name the action doesn't declare: a plain failure, never
		// marked delivered (from a withheld run, the generic one).
		mine, full := run(b[0], "nope", false)
		if fe := full["error"].(map[string]any); !strings.Contains(fmt.Sprint(fe["message"]), "no refusal named") || fe["fields"].(map[string]any)["delivered"] != nil {
			t.Errorf("%s: undeclared, admin: %s", c.name, mustJSON(full))
		}
		if c.extra != "" && mine["error"].(map[string]any)["code"] != "failed" {
			t.Errorf("%s: an undeclared refusal from a withheld run reached the person: %s", c.name, mustJSON(mine))
		}
	}
}

// A declaration's refusals are checked: named like events, at most
// MaxRefusals, a message, and a field of the action's own.
func TestScriptDeclaredRefusalsAreChecked(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm := e.as(admin)
	for _, c := range []struct{ refusals, want string }{
		{`{ ["Bad name"] = { message = "x" } }`, "a refusal's name"},
		{`{ r = { field = "elsewhere", message = "x" } }`, "names no field of this action"},
		{`{ r = { field = "site" } }`, "message"},
		{`{ r = { message = "` + strings.Repeat("x", scriptdecl.MaxRefusalMessage+1) + `" } }`, "message"},
	} {
		src := `return drive.script { api = 1, title = "Bad", rights = { { "drive.read", "binding" } },
  actions = { go = { label = "Go", form = { { name = "site", type = "text", label = "Site", max_length = 100 } },
    refusals = ` + c.refusals + `, run = function(ctx) end } } }`
		b, err := scriptdecl.BuildBundle(map[string][]byte{"scripts/bad.lua": []byte(src)})
		if err != nil {
			t.Fatal(err)
		}
		_, up := adm.gzipPost("POST", "/api/v1/admin/scripts/bundles?source=bad", b)
		ver := adm.ok("GET", "/api/v1/admin/script-versions/"+list(up["versions"])[0]["id"].(string), nil)
		if !strings.Contains(string(mustJSON(ver["problems"])), c.want) {
			t.Errorf("%s: %s", c.refusals, mustJSON(ver["problems"]))
		}
	}
}
