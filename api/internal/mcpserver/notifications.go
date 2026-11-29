package mcpserver

import (
	"context"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

type notificationsIn struct {
	View   string `json:"view,omitempty" jsonschema:"inbox (default: not done), unread, or done"`
	Kind   string `json:"kind,omitempty" jsonschema:"only this kind: link.upload, share.received or link.added"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from the previous page"`
	Limit  int    `json:"limit,omitempty" jsonschema:"rows per page, at most 50 (default 30)"`
}

type markReadIn struct {
	IDs []string `json:"ids,omitempty" jsonschema:"notification ids to mark read (up to 100)"`
	All bool     `json:"all,omitempty" jsonschema:"mark every unread notification in the inbox read"`
}

// notifyTools are the tools DRIVE_NOTIFICATIONS switches on.
var notifyTools = map[string]bool{"my_notifications": true, "mark_notifications_read": true}

// notifySwitch hides the notification tools while the feature is off, as
// dbSwitch does the database tools: not listed, and a call is an unknown
// tool. The switch is read per request (it is set after the server is built).
func (t *tools) notifySwitch(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if t.s.Notifications {
			return next(ctx, method, req)
		}
		if method == "tools/call" {
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil && notifyTools[r.Params.Name] {
				return nil, &jsonrpcError{"unknown tool " + r.Params.Name}
			}
		}
		res, err := next(ctx, method, req)
		if method == "tools/list" && err == nil {
			if l, ok := res.(*mcp.ListToolsResult); ok {
				kept := l.Tools[:0:0]
				for _, tl := range l.Tools {
					if !notifyTools[tl.Name] {
						kept = append(kept, tl)
					}
				}
				l.Tools = kept
			}
		}
		return res, err
	}
}

// registerNotifications adds the bell's two tools (docs/guide-mcp.md),
// listed only while DRIVE_NOTIFICATIONS is on (notifySwitch).
func (t *tools) registerNotifications(srv *mcp.Server) {
	srv.AddReceivingMiddleware(t.notifySwitch)
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	mcp.AddTool(srv, &mcp.Tool{Name: "my_notifications", Description: "Your notifications (the bell in the drive), newest activity first: " +
		"uploads clients sent through upload links you're told about, things shared with you directly, and links you were added to. " +
		"Each row has a sentence (text), a secondary line (body), the item it's about and up to 5 of its files. " +
		"Rows about something you can no longer open are left out.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in notificationsIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			if !t.s.Notifications {
				return result(nil, core.ErrNotFound)
			}
			p, err := t.s.ListNotifications(ctx, a, core.NotifyQuery{View: in.View, Kind: in.Kind, Cursor: in.Cursor, Limit: in.Limit})
			return result(p, err)
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "mark_notifications_read", Description: "Mark some of your notifications read (ids), or all unread ones in " +
		"your inbox (all: true). It changes nothing anyone else sees. Returns how many unread are left.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: ptr(false), OpenWorldHint: ptr(false)}},
		func(ctx context.Context, req *mcp.CallToolRequest, in markReadIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			if !t.s.Notifications {
				return result(nil, core.ErrNotFound)
			}
			ids := make([]uuid.UUID, 0, len(in.IDs))
			for _, s := range in.IDs {
				id, err := parseID(s)
				if err != nil {
					return result(nil, err)
				}
				ids = append(ids, id)
			}
			unread, err := t.s.MarkNotificationsRead(ctx, a, ids, in.All)
			return result(map[string]int{"unread": unread}, err)
		})
}
