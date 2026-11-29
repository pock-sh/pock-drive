package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Second review L-e: what a script writes carries its cause on the event
// (overview §4.11: client.cause, ids only): the run, the binding, the
// version, and the person it acted for. A webhook's payload carries none of
// it: subscribers read the actor (the script) and the item, as before.
func TestScriptsWritesCarryTheirCause(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, editor, watcher := e.as("harrison@pock.example"), e.as("carl@pock.example"), e.as("ben@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	admin.ok("PATCH", "/api/v1/nodes/"+box, map[string]any{"restricted": true})
	shareWith(admin, box, editor, "editor")
	shareWith(admin, box, watcher, "manager")

	bodies := make(chan []byte, 10)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- b
	}))
	defer recv.Close()
	wh := watcher.expect(201, "POST", "/api/v1/nodes/"+box+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"folder.created"}})

	_, bs := bindScript(t, admin, "maker", `
return drive.script {
  api = 1, title = "Maker",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    make = { label = "Make", who = { run = { min_role = "editor" } },
      form = { { name = "secret", type = "text", label = "Secret", max_length = 40 } },
      run = function(ctx) local f = drive.folders.ensure(ctx.binding.folder_id, "Made") return { id = f.id } end },
  },
}`, box)
	run := editor.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{"input": map[string]any{"secret": "Falcon"}})
	made := run["result"].(map[string]any)["id"].(string)

	var raw []byte
	var seq int64
	if err := e.pool.QueryRow(e.ctx, `SELECT seq, client FROM events WHERE type = 'folder.created' AND node_id = $1`, made).Scan(&seq, &raw); err != nil {
		t.Fatal(err)
	}
	var cl struct {
		Cause map[string]any `json:"cause"`
	}
	_ = json.Unmarshal(raw, &cl)
	c := cl.Cause
	if c["kind"] != "script" || c["run_id"] != run["id"] || c["on_behalf_of"] != editor.user["id"] || c["binding_id"] != bs[0] ||
		c["version_id"] != run["version_id"] || c["depth"] != float64(0) || strings.Contains(string(raw), "Falcon") {
		t.Fatalf("client: %s", raw)
	}

	var did string
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
			t.Fatal(err)
		}
		err := e.pool.QueryRow(e.ctx, `SELECT d.id::text FROM webhook_deliveries d JOIN events e ON e.id = d.event_id
			WHERE d.webhook_id = $1 AND e.seq = $2`, wh["id"], seq).Scan(&did)
		if err == nil {
			break
		}
		if err != pgx.ErrNoRows || time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	if err := e.svc.DeliverWebhook(e.ctx, e.srv.Webhooks, uuid.MustParse(did)); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-bodies:
		if s := string(b); strings.Contains(s, editor.user["id"].(string)) || strings.Contains(s, run["id"].(string)) ||
			strings.Contains(s, "cause") || strings.Contains(s, "Falcon") || !strings.Contains(s, made) {
			t.Fatalf("webhook body: %s", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing delivered")
	}
}
