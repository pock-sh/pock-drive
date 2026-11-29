package e2e

// Review of #140, smaller items: a retried delivery skipped its chain's
// run cap. A delivery's first run is counted (when it is queued, or, for
// one that starts a chain, when it starts); every later run of it (an
// automatic retry after a timeout, or an admin's retry of a dead one) is a
// run of the same chain like any other, and is refused (chain_limit) once
// the chain has had its runs. Before, a retry of a delivery in a chain was
// never counted, and a retry of one that starts a chain (an event no
// script caused) started a new chain with a fresh budget.

import (
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

const retryCapSrc = `
return drive.script {
  api = 1, title = "Retry cap",
  rights = { { "drive.read", "binding" } },
  actions = {},
  on = { ["folder.created"] = { run = function(ctx)
    local kind = string.sub(ctx.event.node.name, 1, 4)
    if kind == "Drop" then error("this hook fails") end
    if kind == "Spin" then while true do end end
    return {}
  end } },
}`

// The other script's clicks: their events are in the click's chain (a
// binding's own events don't reach its hooks).
const retryCapEmitterSrc = `
return drive.script {
  api = 1, title = "Emitter",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    drop = { label = "Drop", run = function(ctx) drive.folders.ensure(ctx.binding.folder_id, "Drop by a script") return {} end },
    spin = { label = "Spin", run = function(ctx) drive.folders.ensure(ctx.binding.folder_id, "Spin by a script") return {} end },
  },
}`

func TestScriptsRetriedDeliveryCountsAgainstTheChain(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	e.svc.Scripts.Limits.Timeout = 2 * time.Second
	adm := e.as(admin)
	box := adm.mkdir(adm.root(), "Box")
	bindScript(t, adm, "retry-cap", retryCapSrc, box)
	_, em := bindScript(t, adm, "emitter", retryCapEmitterSrc, box)
	runAutomation(t, e, false)
	ran := func(name string) (code string, n int) {
		_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE coalesce(r.error->>'code', '') <> 'chain_limit'),
			coalesce(max(r.error->>'code') FILTER (WHERE r.error->>'code' = 'chain_limit'), '')
			FROM script_runs r JOIN script_deliveries d ON d.id = r.delivery_id JOIN events ev ON ev.seq = d.event_seq
			JOIN nodes n ON n.id = ev.node_id WHERE n.name = $1`, name).Scan(&n, &code)
		return code, n
	}
	capChain := func(name string) {
		t.Helper()
		if countRows(t, e, `SELECT count(*) FROM script_deliveries d JOIN events ev ON ev.seq = d.event_seq
			JOIN nodes n ON n.id = ev.node_id WHERE n.name = '`+name+`' AND d.chain_id IS NOT NULL`) != 1 {
			t.Fatalf("%s: the delivery is in no chain", name)
		}
		e.exec(`UPDATE script_chains SET runs = $1 WHERE id IN (SELECT d.chain_id FROM script_deliveries d JOIN events ev ON ev.seq = d.event_seq
			JOIN nodes n ON n.id = ev.node_id WHERE n.name = $2)`, scriptapi.ChainMaxRuns, name)
	}
	for _, by := range []struct{ suffix, action string }{{"by a person", ""}, {"by a script", "x"}} {
		cause := func(kind string) {
			if by.action == "" {
				adm.mkdir(box, kind+" "+by.suffix)
			} else {
				adm.ok("POST", "/api/v1/nodes/"+box+"/actions/"+em[0]+"/"+map[string]string{"Drop": "drop", "Spin": "spin"}[kind]+"/runs", map[string]any{})
			}
		}

		// An admin's retry of a dead delivery.
		cause("Drop")
		runAutomation(t, e, false)
		var dead string
		if err := e.pool.QueryRow(e.ctx, `SELECT d.id::text FROM script_deliveries d JOIN events ev ON ev.seq = d.event_seq
			JOIN nodes n ON n.id = ev.node_id WHERE d.state = 'dead' AND n.name = $1`, "Drop "+by.suffix).Scan(&dead); err != nil {
			t.Fatal(by.suffix, ": no dead delivery: ", err)
		}
		capChain("Drop " + by.suffix)
		adm.ok("POST", "/api/v1/admin/script-deliveries/"+dead+"/retry", map[string]any{})
		runAutomation(t, e, true)
		if code, n := ran("Drop " + by.suffix); n != 1 || code != "chain_limit" {
			t.Errorf("%s: admin retry past the chain's runs: %d runs, ended %q", by.suffix, n, code)
		}

		// Automatic retries after a timeout.
		cause("Spin")
		if _, err := e.svc.DispatchScripts(e.ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.RunDueDeliveries(e.ctx); err != nil { // the first attempt times out
			t.Fatal(err)
		}
		capChain("Spin " + by.suffix)
		runAutomation(t, e, true)
		if code, n := ran("Spin " + by.suffix); n != 1 || code != "chain_limit" {
			t.Errorf("%s: automatic retry past the chain's runs: %d runs, ended %q", by.suffix, n, code)
		}
	}
}
