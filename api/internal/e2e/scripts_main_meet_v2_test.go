package e2e

import (
	"testing"

	"github.com/google/uuid"
)

// Where v2's operations meet what main added beside them (merge of
// 2026-11-24): the client's modified time, the sealed and invalid-name
// refusal codes, and notifications on upload links.

// A script's moves and renames leave an item's modified time alone: it is
// the client's claim about the file, never the server's.
func TestScriptsMeetModifiedAt(t *testing.T) {
	w := newF1Tower(t, "")
	const t1 = "2020-01-02T03:04:05.678Z"
	w.admin.ok("PATCH", "/api/v1/nodes/"+w.src, map[string]any{"modified_at": t1})
	w.admin.ok("PATCH", "/api/v1/nodes/"+w.file, map[string]any{"modified_at": t1})
	for _, id := range []string{w.src, w.file} {
		if got := f1Node(w.admin, id)["modified_at"]; got != t1 {
			t.Fatalf("set by hand: %v", got)
		}
	}
	if r := w.run(t, w.editor, "rename", w.src, "Src renamed"); r["ok"] != true {
		t.Fatalf("rename: %v", r)
	}
	if r := w.run(t, w.editor, "move", w.file, w.dest); r["ok"] != true {
		t.Fatalf("move: %v", r)
	}
	for name, id := range map[string]string{"renamed folder": w.src, "moved file": w.file} {
		if got := f1Node(w.admin, id)["modified_at"]; got != t1 {
			t.Errorf("%s: modified_at %v after the script's write, want %s", name, got, t1)
		}
	}
	// A rename to a name that can't live in a path: the script's invalid,
	// whatever the drive's own code (invalid_name) and words.
	f1Refused(t, "bad name", w.run(t, w.editor, "rename", w.file, "a/b"), "invalid", "")
}

// A sealed folder refuses a script's write as it refuses the person (the
// drive's code is now "sealed", still a forbidden), in words that name
// nothing; a sealed folder the person can't see reads as missing, as any
// hidden item does.
func TestScriptsMeetSealed(t *testing.T) {
	w := newF1Tower(t, "")
	sealed := w.admin.mkdir(w.box, "Sealed")
	inside := w.admin.mkdir(sealed, "Inside")
	w.admin.ok("POST", "/api/v1/nodes/"+sealed+"/seal", nil)
	f1Refused(t, "rename in a sealed folder", w.run(t, w.editor, "rename", inside, "Other"), "conflict", "it, a folder it is in, or a folder in it is sealed")
	// Into one: a sealed folder takes no uploads, so the person couldn't
	// put it there themselves (the check before the drive's own).
	f1Refused(t, "move into a sealed folder", w.run(t, w.editor, "move", w.file, sealed), "forbidden", "the person running this action can't move that there")
	// Out of one: the drive's sealed refusal, by its code.
	f1Refused(t, "move out of a sealed folder", w.run(t, w.editor, "move", inside, w.dest), "conflict", "it, a folder it is in, or a folder in it is sealed")
	// Hidden and sealed against missing: one answer. (Not w.hidden: it is
	// bound, and sealing a bound folder pauses the binding.)
	hs := w.admin.mkdir(w.box, "Hidden sealed")
	w.admin.ok("PATCH", "/api/v1/nodes/"+hs, map[string]any{"restricted": true})
	w.admin.ok("POST", "/api/v1/nodes/"+hs+"/seal", nil)
	missing := w.run(t, w.editor, "move", w.file, uuid.NewString())
	got := w.run(t, w.editor, "move", w.file, hs)
	if got["code"] != missing["code"] || got["message"] != missing["message"] {
		t.Fatalf("into a hidden sealed folder: %v, missing: %v", got, missing)
	}
}

// With notifications on, an upload link a script makes subscribes no one:
// the script's identity has no bell, and the person who clicked did not
// ask (they can turn it on for themselves). No subscription row, no
// notification.subscribed event.
func TestScriptsMeetUploadLinkNotifications(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	e.svc.Notifications = true
	adm, editor := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Box")
	shareWith(adm, box, editor, "manager")
	_, bs := bindScript(t, adm, "linker", f1Header+`
return drive.script {
  api = 1, title = "Linker",
  rights = { { "drive.read", "binding" }, { "links.create", "binding", { "upload" } } },
  actions = {
    make = { label = "Make", who = who, form = form, run = function(ctx) return try(drive.links.create, ctx.input.x, { mode = "upload" }) end },
  },
}`, box)
	res := f1Result(t, f1Run(t, adm, editor, box, bs[0], "make", box, "", false))
	if res["ok"] != true {
		t.Fatalf("make: %v", res)
	}
	var subs, evs int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM notification_subscriptions`).Scan(&subs)
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'notification.subscribed'`).Scan(&evs)
	if subs != 0 || evs != 0 {
		t.Fatalf("a script's upload link subscribed someone: %d subscriptions, %d events", subs, evs)
	}
}
