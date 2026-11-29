package e2e

import (
	"slices"
	"testing"
)

func activityTypes(c *client, id string) []string {
	c.e.t.Helper()
	var out []string
	for _, ev := range list(c.ok("GET", "/api/v1/nodes/"+id+"/activity", nil)["items"]) {
		out = append(out, ev["type"].(string))
	}
	return out
}

func countOf(xs []string, s string) int {
	n := 0
	for _, x := range xs {
		if x == s {
			n++
		}
	}
	return n
}

// Re-pointing a shortcut keeps its id, name and place; it needs what
// creating it there needs plus edit rights on the shortcut, and refuses
// trashed targets, itself, the root and seals.
func TestShortcutRetarget(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	pub := ch.mkdir(root, "Chair")
	v1, v2 := ch.mkdir(pub, "v1"), ch.mkdir(pub, "v2")
	ch.upload(v1, "a.txt", "text/plain", []byte("one"))
	a2 := ch.upload(v2, "a.txt", "text/plain", []byte("two"))["id"].(string)
	cur := ch.expect(201, "POST", nodes+pub+"/shortcuts", map[string]any{"target_id": v1, "name": "current"})
	sc := cur["id"].(string)
	target := nodes + sc + "/target"

	// The publication moves to v2 in place.
	got := ch.ok("PUT", target, map[string]any{"target_id": v2})
	if got["id"] != sc || got["name"] != "current" || got["parent_id"] != pub || targetID(got) != v2 {
		t.Fatalf("retargeted: %v", got)
	}
	if n := ch.ok("GET", "/api/v1/resolve?path=/Chair/current/a.txt", nil); n["id"] != a2 {
		t.Fatalf("path through current: %v", n)
	}
	if got := names(ch.ok("GET", nodes+pub+"/children", nil)); !slices.Equal(got, []string{"current", "v1", "v2"}) {
		t.Fatalf("children: %v", got)
	}
	// The same target again changes nothing and logs nothing.
	ch.ok("PUT", target, map[string]any{"target_id": v2})
	if acts := activityTypes(ch, sc); countOf(acts, "shortcut.retargeted") != 1 {
		t.Fatalf("activity: %v", acts)
	}
	var data map[string]any
	if err := e.pool.QueryRow(e.ctx, `SELECT data FROM events WHERE type = 'shortcut.retargeted' AND node_id = $1`, sc).Scan(&data); err != nil {
		t.Fatal(err)
	}
	// Stored with ids only; the names are added for each viewer.
	if data["from_target_id"] != v1 || data["to_target_id"] != v2 || data["from_name"] != nil || data["to_name"] != nil || data["parent_id"] != pub {
		t.Fatalf("event data: %v", data)
	}
	for _, ev := range list(ch.ok("GET", nodes+sc+"/activity", nil)["items"]) {
		if d := ev["data"].(map[string]any); ev["type"] == "shortcut.retargeted" && (d["from_name"] != "v1" || d["to_name"] != "v2") {
			t.Fatalf("activity names: %v", d)
		}
	}

	// A shortcut to a shortcut means its final target.
	other := ch.mkdir(root, "Other")
	toV1 := ch.expect(201, "POST", nodes+other+"/shortcuts", map[string]any{"target_id": v1, "name": "to v1"})["id"].(string)
	if got := ch.ok("PUT", target, map[string]any{"target_id": toV1}); targetID(got) != v1 {
		t.Fatalf("via a shortcut: %v", got)
	}

	// Refusals.
	ch.expect(422, "PUT", target, map[string]any{})                            // no target
	ch.expect(422, "PUT", nodes+v1+"/target", map[string]any{"target_id": v2}) // not a shortcut
	ch.expect(422, "PUT", target, map[string]any{"target_id": sc})             // itself
	ch.expect(422, "PUT", target, map[string]any{"target_id": root})           // the drive
	gone := ch.mkdir(pub, "v0")
	ch.expect(204, "DELETE", nodes+gone, nil)
	ch.expect(422, "PUT", target, map[string]any{"target_id": gone}) // in the trash
	ch.expect(404, "PUT", target, map[string]any{"target_id": "00000000-0000-0000-0000-000000000001"})
	if got := ch.ok("GET", nodes+sc, nil)["node"].(map[string]any); targetID(got) != v1 {
		t.Fatalf("a refusal changed the target: %v", got)
	}

	// Permission: a contributor in the folder may make shortcuts there but
	// not re-point someone else's.
	if n := br.ok("GET", nodes+pub, nil)["node"].(map[string]any); n["can"].(map[string]any)["upload"] != true {
		t.Fatalf("member2 should contribute here: %v", n)
	}
	br.expect(403, "PUT", target, map[string]any{"target_id": v2})
	// Their own shortcut, yes; to something they can't read, no.
	mine := br.expect(201, "POST", nodes+pub+"/shortcuts", map[string]any{"target_id": v1, "name": "ben"})["id"].(string)
	br.ok("PUT", nodes+mine+"/target", map[string]any{"target_id": v2})
	secret := ch.mkdir(root, "Secret")
	ch.ok("PATCH", nodes+secret, map[string]any{"restricted": true})
	br.expect(404, "PUT", nodes+mine+"/target", map[string]any{"target_id": secret})
	// Nor can an admin point one into a restricted area they hold no grant in.
	h.expect(404, "PUT", target, map[string]any{"target_id": secret})
	ch.ok("PUT", target, map[string]any{"target_id": secret}) // ch manages Secret
	// Viewer on the folder: can't edit what's in it.
	ch.ok("PATCH", nodes+pub, map[string]any{"restricted": true})
	ch.ok("POST", nodes+pub+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	br.expect(403, "PUT", nodes+mine+"/target", map[string]any{"target_id": v1})
	br.expect(403, "PUT", target, map[string]any{"target_id": v1})

	// A seal over the shortcut fixes its target; a shortcut outside may
	// point into a sealed folder.
	ch.ok("PUT", target, map[string]any{"target_id": v1})
	h.ok("POST", nodes+pub+"/seal", nil)
	ch.expect(403, "PUT", target, map[string]any{"target_id": v2})
	if got := ch.ok("PUT", nodes+toV1+"/target", map[string]any{"target_id": v2}); targetID(got) != v2 {
		t.Fatalf("outside the seal: %v", got)
	}
}
