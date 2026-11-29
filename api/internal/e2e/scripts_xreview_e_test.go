package e2e

import (
	"testing"
)

// External review (2026-11), finding E: "trash only empty folders" in a
// script counted the children visible to the person and the script,
// while the trash takes the whole subtree, hidden children included; and
// the count and the trash were two calls, so a child added between them
// went to the trash too. drive.nodes.trash(id, { if_empty = true }) is
// the drive's own precondition, in the trash's transaction: it counts
// every child and refuses in the same words whatever it found.

const xrTrashSrc = `
return drive.script {
  api = 1, title = "Tidy",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "drive.trash", "binding" } },
  actions = { tidy = { label = "Tidy", who = { run = { min_role = "editor" } },
    form = { { name = "how", type = "text", label = "How", max_length = 20 } },
    run = function(ctx, input)
      local req = drive.nodes.find(ctx.binding.folder_id, "Request")
      local seen = #drive.nodes.list(req.id).items
      if input.how == "late" then
        drive.folders.ensure(req.id, "Arrived meanwhile")
      end
      local ok, r
      if input.how == "plain" then
        ok, r = pcall(drive.nodes.trash, req.id)
      else
        ok, r = pcall(drive.nodes.trash, req.id, { if_empty = true })
      end
      return { seen = seen, ok = ok, code = (not ok) and r.code or nil, message = (not ok) and r.message or nil }
    end } },
}`

type xrTrashWorld struct {
	e                *env
	adm, ed          *client
	box, req, hidden string
	binding          string
}

func xrTrashSetup(t *testing.T, hiddenChild, visibleChild bool) *xrTrashWorld {
	e := setup(t, "")
	e.scriptsOn(t)
	w := &xrTrashWorld{e: e, adm: e.as(admin), ed: e.as(member)}
	w.box = w.adm.mkdir(w.adm.root(), "Avengers Tower")
	shareWith(w.adm, w.box, w.ed, "editor")
	w.req = w.adm.mkdir(w.box, "Request")
	if hiddenChild {
		w.hidden = w.adm.mkdir(w.req, "Private upload")
		w.adm.ok("PATCH", "/api/v1/nodes/"+w.hidden, map[string]any{"restricted": true})
	}
	if visibleChild {
		w.adm.mkdir(w.req, "Visible upload")
	}
	_, bs := bindScript(t, w.adm, "tidy", xrTrashSrc, w.box)
	w.binding = bs[0]
	return w
}

func (w *xrTrashWorld) run(t *testing.T, how string) map[string]any {
	t.Helper()
	r := w.ed.ok("POST", "/api/v1/nodes/"+w.box+"/actions/"+w.binding+"/tidy/runs", map[string]any{"input": map[string]any{"how": how}})
	if r["state"] != "succeeded" {
		t.Fatalf("%s: %v", how, r)
	}
	return r["result"].(map[string]any)
}

func (w *xrTrashWorld) trashed(t *testing.T, id string) bool {
	t.Helper()
	return countRows(t, w.e, `SELECT count(*) FROM nodes WHERE id = $1 AND trashed_at IS NOT NULL`, id) == 1
}

// The defect, as the plain trash behaves (by design, spec S-22): the
// folder looks empty to the person, and goes with its hidden child.
func TestScriptsXReviewEPlainTrashTakesHiddenChildren(t *testing.T) {
	w := xrTrashSetup(t, true, false)
	res := w.run(t, "plain")
	if res["seen"] != float64(0) || res["ok"] != true {
		t.Fatalf("plain: %v", res)
	}
	if !w.trashed(t, w.hidden) {
		t.Fatalf("the hidden child stayed")
	}
	t.Logf("E confirmed: a folder that looked empty to the person and the script went to the trash with a child neither could see")
}

func TestScriptsXReviewETrashIfEmpty(t *testing.T) {
	refusals := map[string]map[string]any{}
	for _, c := range []struct {
		name            string
		hidden, visible bool
		how             string
		wantTrashed     bool
	}{
		{"empty", false, false, "if_empty", true},
		{"hidden child", true, false, "if_empty", false},
		{"visible child", false, true, "if_empty", false},
		{"child added after the count", false, false, "late", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := xrTrashSetup(t, c.hidden, c.visible)
			res := w.run(t, c.how)
			if got := w.trashed(t, w.req); got != c.wantTrashed {
				t.Fatalf("trashed %v, want %v: %v", got, c.wantTrashed, res)
			}
			if c.wantTrashed {
				if res["ok"] != true {
					t.Fatalf("%v", res)
				}
				return
			}
			if res["ok"] != false || res["code"] != "conflict" {
				t.Fatalf("refusal: %v", res)
			}
			if c.hidden && w.trashed(t, w.hidden) {
				t.Fatalf("the hidden child went to the trash")
			}
			refusals[c.name] = map[string]any{"code": res["code"], "message": res["message"]}
		})
	}
	// The same refusal whatever the folder held: nothing says the child
	// was hidden.
	var first map[string]any
	for name, r := range refusals {
		if first == nil {
			first = r
			continue
		}
		if r["code"] != first["code"] || r["message"] != first["message"] {
			t.Errorf("%s refused differently: %v vs %v", name, r, first)
		}
	}
}
