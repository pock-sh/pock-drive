package e2e

import (
	"fmt"
	"testing"
)

// Review A, Low: a run's record kept only a call's first argument, so a
// tags.add on several items named none of them and a move did not say
// where it went. It now keeps every id a call names (at most 50, then a
// count) and a move's destination.
func TestScriptsRecordKeepsTargetsAndDestination(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin := e.as("harrison@pock.example")
	box := admin.mkdir(admin.root(), "Avengers Tower")
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, admin.upload(box, fmt.Sprintf("floor-%d.txt", i), "text/plain", []byte("plan"))["id"].(string))
	}
	dest := admin.mkdir(box, "Archive")
	_, bs := bindScript(t, admin, "record", fmt.Sprintf(`
return drive.script {
  api = 1, title = "Record",
  rights = { { "drive.read", "binding" }, { "tags.write", "binding" }, { "drive.move", "binding" } },
  actions = { go = { label = "Go", run = function(ctx)
    drive.tags.add({ %q, %q, %q }, { "doc.kind.plan" })
    drive.nodes.move(%q, %q)
  end } },
}`, ids[0], ids[1], ids[2], ids[0], dest), box)
	run := admin.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/go/runs", map[string]any{})
	full := admin.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil)
	w := list(full["writes"])
	if full["state"] != "succeeded" || len(w) != 2 {
		t.Fatalf("run: %s", mustJSON(full))
	}
	if fmt.Sprint(w[0]["targets"]) != fmt.Sprint([]any{ids[0], ids[1], ids[2]}) {
		t.Errorf("tags.add's record: %s", mustJSON(w[0]))
	}
	if w[1]["target"] != ids[0] || w[1]["dest"] != dest {
		t.Errorf("move's record: %s", mustJSON(w[1]))
	}
}
