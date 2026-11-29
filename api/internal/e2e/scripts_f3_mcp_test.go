package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Scripting v2, workstream F3 (docs/scripts-v2-spec.md S-17): the MCP tools
// script_actions and run_script_action. Absent while scripts are off; with
// them on, an assistant gets exactly what the same person gets over HTTP,
// within its token's limits.

type scriptsMCP struct {
	t    *testing.T
	e    *env
	sess *mcp.ClientSession
}

func (e *env) scriptsMCPAs(t *testing.T, token string) *scriptsMCP {
	t.Helper()
	cl := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil)
	httpc := &http.Client{Transport: &bearer{tok: token, rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := cl.Connect(e.ctx, &mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	t.Cleanup(func() { sess.Close() })
	return &scriptsMCP{t: t, e: e, sess: sess}
}

func (m *scriptsMCP) tools() map[string]bool {
	m.t.Helper()
	l, err := m.sess.ListTools(m.e.ctx, nil)
	if err != nil {
		m.t.Fatal(err)
	}
	out := map[string]bool{}
	for _, tl := range l.Tools {
		out[tl.Name] = true
	}
	return out
}

// call returns the tool's text, whether it is an error result, and the
// protocol error (an unknown tool).
func (m *scriptsMCP) call(name string, args map[string]any) (string, bool, error) {
	res, err := m.sess.CallTool(m.e.ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, err
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError, nil
}

func (m *scriptsMCP) json(name string, args map[string]any) map[string]any {
	m.t.Helper()
	out, isErr, err := m.call(name, args)
	if err != nil || isErr {
		m.t.Fatalf("%s: %v %s", name, err, out)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		m.t.Fatalf("%s: %v %s", name, err, out)
	}
	return v
}

func TestScriptsMCP(t *testing.T) {
	e := setup(t, "")
	adm, viewer := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Tower")
	adm.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
	models := adm.mkdir(tower, "Models")
	shareWith(adm, tower, viewer, "editor")
	full := viewer.tokenFor("assistant", nil)
	readOnly := viewer.tokenFor("reader", map[string]any{"read_only": true})
	inModels := viewer.tokenFor("models", map[string]any{"root_node_id": models})
	inTower := viewer.tokenFor("tower", map[string]any{"root_node_id": tower})

	// Off: the tools don't exist.
	m := e.scriptsMCPAs(t, full)
	if tl := m.tools(); tl["script_actions"] || tl["run_script_action"] || len(tl) != 19 {
		t.Fatalf("scripts off: %v", tl)
	}
	if _, _, err := m.call("script_actions", map[string]any{"folder_id": tower}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("a scripts tool with scripts off: %v", err)
	}

	// On.
	e.scriptsOn(t)
	if tl := m.tools(); !tl["script_actions"] || !tl["run_script_action"] || len(tl) != 21 {
		t.Fatalf("scripts on: %v", tl)
	}
	_, bs := bindScript(t, adm, "wizard", wizardSrc, tower)
	acts := list(m.json("script_actions", map[string]any{"folder_id": "/Tower"})["actions"])
	if len(acts) != 1 || acts[0]["binding_id"] != bs[0] || acts[0]["action"] != "create" || acts[0]["can_run"] != true ||
		acts[0]["preview"] != "available" || acts[0]["script"] != "wizard:scripts/wizard.lua" || len(list(acts[0]["steps"])) != 3 {
		t.Fatalf("script_actions: %v", acts)
	}
	schema := acts[0]["input_schema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	if schema["type"] != "object" || props["floors"] == nil || !strings.Contains(props["floors"].(map[string]any)["description"].(string), "only when") {
		t.Fatalf("input_schema: %v", schema)
	}

	// Preview, then run: the same as the same person over HTTP.
	input := map[string]any{"name": "Stark", "kind": "tower", "floors": 93, "home": models}
	args := map[string]any{"folder_id": tower, "binding_id": bs[0], "action": "create", "input": input}
	pre := m.json("run_script_action", map[string]any{"folder_id": tower, "binding_id": bs[0], "action": "create", "input": input, "preview": true})
	if pre["state"] != "succeeded" || pre["plan"] == nil || pre["withheld"] != false {
		t.Fatalf("preview: %v", pre)
	}
	run := m.json("run_script_action", args)
	httpRun := viewer.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+bs[0]+"/create/runs", map[string]any{"input": input})
	mres, _ := json.Marshal(run["result"].(map[string]any)["input"])
	hres, _ := json.Marshal(httpRun["result"].(map[string]any)["input"])
	if run["state"] != "succeeded" || string(mres) != string(hres) {
		t.Fatalf("mcp and http differ:\n%s\n%s", mres, hres)
	}
	var channel string
	if err := e.pool.QueryRow(e.ctx, `SELECT channel FROM events WHERE type = 'script.run_started' AND data->>'run' = $1`, run["run_id"]).Scan(&channel); err != nil || channel != "mcp" {
		t.Fatalf("the run's event: %q %v", channel, err)
	}
	// The input is checked on the server, as over HTTP.
	out, isErr, _ := m.call("run_script_action", map[string]any{"folder_id": tower, "binding_id": bs[0], "action": "create",
		"input": map[string]any{"name": "Stark", "kind": "tower"}})
	if !isErr || !strings.HasPrefix(out, "invalid") || !strings.Contains(out, "floors") {
		t.Fatalf("an incomplete input: %s", out)
	}

	// Token limits, as over HTTP: a read-only token runs nothing; a token
	// limited to a folder runs only actions whose binding is inside it.
	ro := e.scriptsMCPAs(t, readOnly)
	if out, isErr, _ := ro.call("run_script_action", args); !isErr || !strings.HasPrefix(out, "forbidden") {
		t.Fatalf("read-only token: %s", out)
	}
	viewer.withToken(readOnly).expect(403, "POST", "/api/v1/nodes/"+tower+"/actions/"+bs[0]+"/create/runs", map[string]any{"input": input})
	lim := e.scriptsMCPAs(t, inModels)
	limArgs := map[string]any{"folder_id": models, "binding_id": bs[0], "action": "create", "input": map[string]any{"name": "Stark Three"}}
	// (The binding is above the token's folder, so to this token the
	// action is not there: 404 over HTTP, not_found over MCP.)
	if out, isErr, _ := lim.call("run_script_action", limArgs); !isErr || !strings.HasPrefix(out, "not_found") {
		t.Fatalf("a token limited below the binding: %s", out)
	}
	viewer.withToken(inModels).expect(404, "POST", "/api/v1/nodes/"+models+"/actions/"+bs[0]+"/create/runs", map[string]any{"input": map[string]any{"name": "Stark Three"}})
	httpActs := list(viewer.withToken(inModels).ok("GET", "/api/v1/nodes/"+models+"/actions", nil)["actions"])
	if acts := list(lim.json("script_actions", map[string]any{"folder_id": models})["actions"]); len(acts) != len(httpActs) {
		t.Fatalf("script_actions with a token below the binding: %v, over HTTP %v", acts, httpActs)
	}
	tw := e.scriptsMCPAs(t, inTower)
	if r := tw.json("run_script_action", limArgs); r["state"] != "succeeded" {
		t.Fatalf("a token covering the binding: %v", r)
	}
	// Someone with no access: missing, as over HTTP.
	stranger := e.scriptsMCPAs(t, e.as(member2).tokenFor("stranger", nil))
	if out, isErr, _ := stranger.call("run_script_action", args); !isErr || !strings.HasPrefix(out, "not_found") {
		t.Fatalf("a stranger: %s", out)
	}
}
