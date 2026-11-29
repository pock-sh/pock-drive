package mcpserver

import (
	"context"
	"encoding/json"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

type listPluginsIn struct{}

type runPluginActionIn struct {
	BindingID string         `json:"binding_id" jsonschema:"Plugin binding ID (e.g. memes-downloader)"`
	ActionID  string         `json:"action_id" jsonschema:"Action ID defined by the plugin (e.g. download)"`
	Input     map[string]any `json:"input,omitempty" jsonschema:"JSON object of action inputs"`
	Wait      *bool          `json:"wait,omitempty" jsonschema:"Wait for completion (default true)"`
}

// registerPlugins registers the generic plugin discovery/execution MCP tools
// AND installs a receiving middleware that dynamically injects every enabled
// plugin binding's declared MCP tools (e.g. memes_downloader_download) into
// tools/list and routes tools/call directly to core.InvokePluginAction.
func (t *tools) registerPlugins(srv *mcp.Server) {
	srv.AddReceivingMiddleware(t.pluginsMiddleware)
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_plugins",
		Description: "List all installed Pock Drive plugins, their active folder-scoped bindings, REST/Web endpoints, and dynamically registered MCP tools.",
		Annotations: ro,
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ listPluginsIn) (*mcp.CallToolResult, any, error) {
		a, err := actor(req)
		if err != nil {
			return result(nil, err)
		}
		ov, err := t.s.PluginsOverview(ctx, a)
		if err != nil {
			return result(nil, err)
		}
		return result(ov, nil)
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "run_plugin_action",
		Description: "Invoke any folder-scoped Pock Drive plugin action by binding_id and action_id.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in runPluginActionIn) (*mcp.CallToolResult, any, error) {
		a, err := actor(req)
		if err != nil {
			return result(nil, err)
		}
		waitDur := 90 * time.Second
		if in.Wait != nil && !*in.Wait {
			waitDur = 0
		}
		run, err := t.s.InvokePluginAction(ctx, a, in.BindingID, in.ActionID, "mcp", in.Input, waitDur)
		if err != nil {
			return result(nil, err)
		}
		return result(run, nil)
	})
}

func actorFromMCPRequest(req mcp.Request) (core.Actor, bool) {
	if r, ok := req.(*mcp.CallToolRequest); ok {
		a, err := actor(r)
		return a, err == nil
	}
	if r, ok := req.(*mcp.ListToolsRequest); ok && r.Extra != nil && r.Extra.TokenInfo != nil {
		if a, ok := r.Extra.TokenInfo.Extra["actor"].(core.Actor); ok {
			return a, true
		}
	}
	return core.Actor{}, false
}

func (t *tools) pluginsMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method == "tools/call" {
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil {
				a, err := actor(r)
				if err == nil {
					if dynTools, lerr := t.s.ListPluginMCPTools(ctx, a); lerr == nil {
						for _, dt := range dynTools {
							if dt.Name == r.Params.Name {
								input := map[string]any{}
								if len(r.Params.Arguments) > 0 {
									_ = json.Unmarshal(r.Params.Arguments, &input)
								}
								run, ierr := t.s.InvokePluginAction(ctx, a, dt.BindingID, dt.ActionID, "mcp", input, 90*time.Second)
								res, _, _ := result(run, ierr)
								return res, nil
							}
						}
					}
				}
			}
		}

		res, err := next(ctx, method, req)
		if method == "tools/list" && err == nil {
			if l, ok := res.(*mcp.ListToolsResult); ok {
				a, ok := actorFromMCPRequest(req)
				if !ok {
					a = core.Actor{Channel: "mcp"}
				}
				if dynTools, lerr := t.s.ListPluginMCPTools(ctx, a); lerr == nil {
					existing := map[string]bool{}
					for _, tl := range l.Tools {
						existing[tl.Name] = true
					}
					for _, dt := range dynTools {
						if existing[dt.Name] {
							continue
						}
						l.Tools = append(l.Tools, &mcp.Tool{
							Name:        dt.Name,
							Description: dt.Description,
							InputSchema: dt.InputSchema,
						})
					}
				}
			}
		}
		return res, err
	}
}
