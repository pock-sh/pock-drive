package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// registerScripts adds the scripts tools (docs/scripts-v2-spec.md S-17;
// workstream F3): script_actions lists a folder's actions with the input
// each takes; run_script_action previews or runs one. They are the HTTP
// routes' own calls (NodeActions, RunScriptAction), so an assistant gets
// exactly what the same person gets over HTTP: the same gate, token limits,
// input checks, records, events and forCaller view. While scripts are off
// (s.Scripts nil) the tools don't exist (scriptsSwitch).
func (t *tools) registerScripts(srv *mcp.Server) {
	srv.AddReceivingMiddleware(t.scriptsSwitch)
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	mcp.AddTool(srv, &mcp.Tool{Name: "script_actions", Description: "Actions that scripts add to a folder and that you may run there, " +
		"with the input each takes (input_schema, a JSON Schema of the whole input; steps say how the web app splits it into screens). " +
		"preview says whether run_script_action with preview=true will show its planned changes. Scripts only.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in scriptActionsIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := t.scriptFolder(ctx, a, in.FolderID)
			if err != nil {
				return result(nil, err)
			}
			acts, err := t.s.NodeActions(ctx, a, id)
			if err != nil {
				return result(nil, err)
			}
			out := []mcpScriptAction{}
			for _, x := range acts.Actions {
				act := scriptdecl.Action{Form: x.Form, Steps: x.Steps}
				steps := []mcpStep{}
				for _, st := range act.Wizard() {
					names := []string{}
					for _, f := range st.Fields {
						names = append(names, f.Name)
					}
					steps = append(steps, mcpStep{Title: st.Title, Fields: names, When: st.When})
				}
				out = append(out, mcpScriptAction{BindingID: x.BindingID, Action: x.Action, Label: x.Label,
					Script: x.Script.Source + ":" + x.Script.Path, Title: x.Title, CanRun: x.CanRun, Preview: x.Preview,
					Steps: steps, InputSchema: scriptdecl.InputSchema(act)})
			}
			return result(map[string]any{"actions": out}, nil)
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "run_script_action", Description: "Run one of a folder's script actions (from script_actions) with its input, " +
		"as you. Use preview=true first: it plans every change and makes none; show the plan before running for real. " +
		"request_id makes a retry return the first run instead of running again. Scripts only."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runScriptActionIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := t.scriptFolder(ctx, a, in.FolderID)
			if err != nil {
				return result(nil, err)
			}
			binding, err := parseID(in.BindingID)
			if err != nil {
				return result(nil, err)
			}
			input := json.RawMessage(`{}`)
			if in.Input != nil {
				if input, err = json.Marshal(in.Input); err != nil {
					return result(nil, &core.Error{Code: core.ErrInvalid, Msg: "input must be an object"})
				}
			}
			run, err := t.s.RunScriptAction(ctx, a, id, binding, in.Action, core.ScriptRunIn{Input: input, Preview: in.Preview, RequestID: in.RequestID})
			if err != nil {
				return result(nil, err)
			}
			return result(compactRun(run), nil)
		})
}

// scriptTools: the tools scriptsSwitch hides.
var scriptTools = map[string]bool{"script_actions": true, "run_script_action": true}

// scriptsSwitch hides the scripts tools while scripts are off: not listed,
// and a call is an unknown tool, as if they didn't exist.
func (t *tools) scriptsSwitch(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if t.s.Scripts != nil {
			return next(ctx, method, req)
		}
		if method == "tools/call" {
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil && scriptTools[r.Params.Name] {
				return nil, &jsonrpcError{"unknown tool " + r.Params.Name}
			}
		}
		res, err := next(ctx, method, req)
		if method == "tools/list" && err == nil {
			if l, ok := res.(*mcp.ListToolsResult); ok {
				kept := l.Tools[:0:0]
				for _, tl := range l.Tools {
					if !scriptTools[tl.Name] {
						kept = append(kept, tl)
					}
				}
				l.Tools = kept
			}
		}
		return res, err
	}
}

// scriptFolder is a folder by id, drive URI or /path.
func (t *tools) scriptFolder(ctx context.Context, a core.Actor, s string) (uuid.UUID, error) {
	if strings.HasPrefix(strings.TrimSpace(s), "/") {
		n, rest, err := t.s.Resolve(ctx, a, "", strings.TrimSpace(s))
		if err != nil {
			return uuid.Nil, err
		}
		if len(rest) > 0 {
			return uuid.Nil, core.ErrNotFound
		}
		return n.ID, nil
	}
	return parseID(s)
}

type scriptActionsIn struct {
	FolderID string `json:"folder_id" jsonschema:"folder id, drive URI or /path"`
}

type runScriptActionIn struct {
	FolderID  string         `json:"folder_id" jsonschema:"folder id, drive URI or /path where the action runs"`
	BindingID string         `json:"binding_id" jsonschema:"the action's binding_id from script_actions"`
	Action    string         `json:"action" jsonschema:"the action's name from script_actions"`
	Input     map[string]any `json:"input,omitempty" jsonschema:"the input, as the action's input_schema describes"`
	Preview   bool           `json:"preview,omitempty" jsonschema:"plan the changes and make none"`
	RequestID string         `json:"request_id,omitempty" jsonschema:"retry key (at most 100 characters): the same key returns the first run"`
}

type mcpStep struct {
	Title  string           `json:"title"`
	Fields []string         `json:"fields"`
	When   *scriptdecl.When `json:"when"`
}

type mcpScriptAction struct {
	BindingID   uuid.UUID      `json:"binding_id"`
	Action      string         `json:"action"`
	Label       string         `json:"label"`
	Script      string         `json:"script"`
	Title       string         `json:"title"`
	CanRun      bool           `json:"can_run"`
	Preview     string         `json:"preview"`
	Steps       []mcpStep      `json:"steps"`
	InputSchema map[string]any `json:"input_schema"`
}

// compactRun is the run as the person reads it (forCaller), compacted.
func compactRun(r *core.ScriptRun) map[string]any {
	var res, plan any
	if len(r.Result) > 0 {
		res = r.Result
	}
	if len(r.Plan) > 0 {
		plan = r.Plan
	}
	var errOut any
	if r.Error != nil {
		errOut = map[string]any{"code": r.Error.Code, "message": r.Error.Message}
	}
	return map[string]any{"run_id": r.ID, "state": r.State, "result": res, "withheld": r.ResultWithheld,
		"plan_withheld": r.PlanWithheld, "error": errOut, "plan": plan, "revealed": r.Revealed}
}
