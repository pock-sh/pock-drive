// Package mcpserver exposes the drive to agents over MCP (streamable HTTP).
// Every tool acts as the bearer token's owner, narrowed by the token scope,
// through the same core service the web app uses.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Verify turns a bearer token into the acting person. It must check
// central access as well as the token itself.
type Verify func(ctx context.Context, token string, r *http.Request) (core.Actor, error)

type Options struct {
	Name  string
	Title string
}

func Handler(s *core.Service, verify Verify, opts ...Options) http.Handler {
	name, title := "pock-drive", "Pock Drive"
	if len(opts) > 0 {
		if opts[0].Name != "" {
			name = opts[0].Name
		}
		if opts[0].Title != "" {
			title = opts[0].Title
		}
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: name, Title: title, Version: "1"}, &mcp.ServerOptions{
		Instructions: title + " shared drive. Items are folders and files with stable ids and URIs " +
			"(https://drive…/n/<id>). Use search to find things by meaning or keyword, list_folder to browse " +
			"(no folder_id = the top level), read_text to read a file's extracted text, find_passages to answer questions " +
			"about documents (cite the file and page it gives you). Writes are recorded under your name. " +
			"Files carry namespaced tags like model.category.furniture.chair or model.constructor:vitra. " +
			"Reuse existing tags (list_tags) before creating new ones. If your token is read-only, every write tool fails with forbidden.",
	})
	t := &tools{s: s}
	t.register(srv)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true})
	// The token is checked once, below; the SDK's bearer check reads the outcome.
	verifier := func(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
		v, ok := ctx.Value(verifiedKey{}).(verified)
		if !ok || v.err != nil {
			return nil, auth.ErrInvalidToken
		}
		a := v.actor
		return &auth.TokenInfo{UserID: a.User.ID.String(), Expiration: time.Now().Add(time.Hour), Extra: map[string]any{"actor": a}}, nil
	}
	// Database tool calls are answered by directDB (databases_direct.go).
	inner := auth.RequireBearerToken(verifier, nil)(t.directDB(h))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f := strings.Fields(r.Header.Get("Authorization")); len(f) == 2 && strings.EqualFold(f[0], "bearer") {
			a, err := verify(r.Context(), f[1], r)
			if errors.Is(err, core.ErrAccessDown) {
				// Not a bad token: a 401 would make clients drop or re-ask for it.
				msg := "access control is unreachable; try again shortly"
				var ce *core.Error
				if errors.As(err, &ce) && ce.Msg != "" {
					msg = ce.Msg
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": core.ErrAccessDown.Error(), "message": msg})
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), verifiedKey{}, verified{a, err}))
		}
		inner.ServeHTTP(w, r)
	})
}

type verifiedKey struct{}

// verified is the outcome of checking the request's bearer token.
type verified struct {
	actor core.Actor
	err   error
}

type tools struct {
	s *core.Service
	// direct: the database tools, by name (databases.go).
	direct map[string]dbTool
	// dbRights: each database tool's right on its node, checked before its
	// arguments take a slot (addDBTool).
	dbRights map[string]core.DBRight
}

func actor(req *mcp.CallToolRequest) (core.Actor, error) {
	if req.Extra == nil || req.Extra.TokenInfo == nil {
		return core.Actor{}, core.ErrUnauthorized
	}
	a, ok := req.Extra.TokenInfo.Extra["actor"].(core.Actor)
	if !ok {
		return core.Actor{}, core.ErrUnauthorized
	}
	return a, nil
}

// result returns v as JSON text, or the error as a tool error the model can read.
func result(v any, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: errorText(err)}}}, nil, nil
	}
	b, _ := json.MarshalIndent(v, "", " ")
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
}

// errorText is err as the model reads it.
func errorText(err error) string {
	msg := err.Error()
	var e *core.Error
	if errors.As(err, &e) {
		msg = e.Code.Error() + ": " + e.Msg
		// Details the model needs to act (say the did_you_mean hints of a
		// strict tagging refusal) go in the text as JSON.
		if len(e.Extra) > 0 {
			if b, jerr := json.Marshal(e.Extra); jerr == nil {
				msg += "\n" + string(b)
			}
		}
	} else if !isDomain(err) {
		msg = "internal error"
	}
	return msg
}

func isDomain(err error) bool {
	for _, c := range []error{core.ErrNotFound, core.ErrForbidden, core.ErrConflict, core.ErrInvalid, core.ErrUnauthorized, core.ErrArchived} {
		if errors.Is(err, c) {
			return true
		}
	}
	return false
}

func parseID(s string) (uuid.UUID, error) {
	if i := strings.LastIndex(s, "/n/"); i >= 0 {
		s = s[i+3:]
	}
	id, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return uuid.Nil, &core.Error{Code: core.ErrInvalid, Msg: "not a drive id or URI: " + s}
	}
	return id, nil
}

// folderOr resolves an optional folder to the token's root or the drive root.
func (t *tools) folderOr(ctx context.Context, a core.Actor, s string) (uuid.UUID, error) {
	if s != "" {
		return parseID(s)
	}
	if a.Scope != nil && a.Scope.Root != nil {
		return *a.Scope.Root, nil
	}
	return t.s.RootID(ctx)
}

// item is the compact node shape agents get.
type item struct {
	Sealed   bool       `json:"sealed,omitempty"`
	ID       uuid.UUID  `json:"id"`
	Kind     string     `json:"kind"`
	Name     string     `json:"name"`
	URI      string     `json:"uri"`
	Size     int64      `json:"size,omitempty"`
	Mime     string     `json:"mime,omitempty"`
	Updated  time.Time  `json:"updated_at"`
	Role     string     `json:"your_role"`
	Indexed  string     `json:"indexed,omitempty"`
	Index    string     `json:"index_state,omitempty"`
	ParentID *uuid.UUID `json:"parent_id,omitempty"`
	TargetID *uuid.UUID `json:"target_id,omitempty"` // shortcuts: what they point at
	// Where it is, when known (set by hand, or read from the file).
	Geo *core.Geo `json:"location,omitempty"`
	// Managed: an integration keeps this file up to date, and only it may
	// replace, rename, move or trash it.
	Managed *core.ManagedBy `json:"managed,omitempty"`
	// Tags as canonical strings (name or name:value), inherited ones included.
	Tags []string `json:"tags,omitempty"`
	// Archive: the file's storage tier and state, when it is archived.
	Archive *core.ArchiveInfo `json:"archive,omitempty"`
}

func compact(n *core.Node) item {
	it := item{Sealed: n.Sealed, ID: n.ID, Kind: n.Kind, Name: n.Name, URI: n.URI, Size: n.Size, Mime: n.Mime, Updated: n.UpdatedAt, Role: n.Role, ParentID: n.ParentID}
	if n.Kind == "file" {
		it.Indexed, it.Index = n.Indexed, n.IndexState
	}
	if n.Target != nil {
		it.TargetID = &n.Target.ID
	}
	it.Geo, it.Managed, it.Archive = n.Geo, n.Managed, n.Archive
	for _, t := range n.Tags {
		it.Tags = append(it.Tags, t.Tag)
	}
	return it
}

func compactAll(ns []*core.Node) []item {
	out := make([]item, 0, len(ns))
	for _, n := range ns {
		out = append(out, compact(n))
	}
	return out
}

type searchIn struct {
	Query    string   `json:"query,omitempty" jsonschema:"what to look for: words, a phrase, or a description of the content; may be empty when tags are given"`
	FolderID string   `json:"folder_id,omitempty" jsonschema:"only search inside this folder (id or URI)"`
	Limit    int      `json:"limit,omitempty" jsonschema:"max results (default 20; a value above 50 is ignored and 20 is used)"`
	Tags     []string `json:"tags,omitempty" jsonschema:"tag filters, all must hold: model.category.furniture (that tag or anything below it), model.constructor:vitra, model.constructor:*, model.width:>100, model.width:50..120, or -model.status:draft to exclude. Several filters on the same name are alternatives"`
	Cursor   string   `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call; only for tag-only searches (no query)"`
	Types    []string `json:"types,omitempty" jsonschema:"only these kinds, any of: folder, image, pdf, document, spreadsheet, presentation, drawing, model, video, audio, archive (e.g. [\"folder\"] to find a project folder)"`
}

type passagesIn struct {
	Question string `json:"question" jsonschema:"the question to answer, in plain words"`
	FolderID string `json:"folder_id,omitempty" jsonschema:"folder (and its subfolders) or a single file to look in, by id or URI; omit for the top level"`
	K        int    `json:"k,omitempty" jsonschema:"how many passages (default 8, max 30)"`
}

type similarIn struct {
	ID string `json:"id" jsonschema:"file id or URI"`
	K  int    `json:"k,omitempty" jsonschema:"how many files (default 8, max 30)"`
}

type listIn struct {
	FolderID string `json:"folder_id,omitempty" jsonschema:"folder id or URI; omit for the top level"`
	Cursor   string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call"`
	// With tags the folder is searched all the way down, newest first.
	Tags []string `json:"tags,omitempty" jsonschema:"only items (anywhere below the folder) that match these tag filters, e.g. model.category.furniture or model.constructor:vitra"`
}

type listTagsIn struct {
	Prefix   string `json:"prefix,omitempty" jsonschema:"a tag name; lists the names directly below it (omit for the top level)"`
	Q        string `json:"q,omitempty" jsonschema:"find tags and values matching these words instead (fuzzy), e.g. vitra or chair"`
	FolderID string `json:"folder_id,omitempty" jsonschema:"only count items inside this folder (id or URI)"`
}

type tagItemsIn struct {
	IDs    []string `json:"ids" jsonschema:"items to tag (ids or URIs), up to 500"`
	Add    []string `json:"add,omitempty" jsonschema:"tags to add, keeping the others"`
	Remove []string `json:"remove,omitempty" jsonschema:"tags to remove"`
	Set    []string `json:"set,omitempty" jsonschema:"properties to replace: each name:value drops the item's other values of that name"`
	Strict bool     `json:"strict,omitempty" jsonschema:"refuse instead of creating a tag that looks like an existing one"`
}

type getIn struct {
	ID   string `json:"id,omitempty" jsonschema:"item id or drive URI"`
	Path string `json:"path,omitempty" jsonschema:"or a /folder/sub/file path from the top level"`
}

type readIn struct {
	ID     string `json:"id" jsonschema:"file id or URI"`
	Offset int    `json:"offset,omitempty" jsonschema:"where to continue: the next_offset of the previous page"`
}

type createFolderIn struct {
	ParentID string `json:"parent_id,omitempty" jsonschema:"folder to create it in; omit for the top level"`
	Name     string `json:"name"`
}

type writeIn struct {
	ParentID string `json:"parent_id,omitempty" jsonschema:"folder to write into; omit for the top level"`
	Name     string `json:"name" jsonschema:"file name including extension, e.g. notes.md"`
	Content  string `json:"content" jsonschema:"the full text content"`
	Mime     string `json:"mime,omitempty" jsonschema:"default text/plain (text/markdown for .md)"`
	Conflict string `json:"conflict,omitempty" jsonschema:"if the name exists: new_version (default), rename or fail"`
}

type moveIn struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id" jsonschema:"destination folder id or URI"`
}

type locationIn struct {
	ID    string   `json:"id" jsonschema:"file or folder id or URI"`
	Lat   *float64 `json:"lat,omitempty" jsonschema:"latitude in degrees (WGS 84), -90 to 90"`
	Lon   *float64 `json:"lon,omitempty" jsonschema:"longitude in degrees (WGS 84), -180 to 180"`
	Label string   `json:"label,omitempty" jsonschema:"a short place name or address, e.g. 100 Harris St, Pyrmont"`
	// Placing a 3D model: left out, what was set before stays.
	Heading *float64 `json:"heading,omitempty" jsonschema:"3D models: degrees clockwise from north the model's front turns to"`
	Scale   *float64 `json:"scale,omitempty" jsonschema:"3D models: multiplies the model's size when its units are wrong (default 1)"`
	Height  *float64 `json:"height,omitempty" jsonschema:"3D models: metres above the ground"`
	Clear   bool     `json:"clear,omitempty" jsonschema:"remove the location set by hand instead (one read from the file stays)"`
}

type renameIn struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type idIn struct {
	ID string `json:"id" jsonschema:"item id or URI"`
}

type linkIn struct {
	ID        string `json:"id" jsonschema:"item to share"`
	Mode      string `json:"mode,omitempty" jsonschema:"view, download (default) or upload (folders only)"`
	ExpiresIn int    `json:"expires_in_days,omitempty" jsonschema:"days until the link stops working (default 7)"`
	Password  string `json:"password,omitempty"`
	Message   string `json:"message,omitempty" jsonschema:"optional note shown at the top of the link's page; plain text, blank lines start a new paragraph"`
}

type activityIn struct {
	ID    string `json:"id,omitempty" jsonschema:"item to show history for; omit for recently changed items"`
	Limit int    `json:"limit,omitempty"`
}

func parseTagFilters(in []string) ([]core.TagFilter, error) {
	out := make([]core.TagFilter, 0, len(in))
	for _, s := range in {
		f, err := core.ParseTagFilter(s)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

func ptr[T any](v T) *T { return &v }

func (t *tools) register(srv *mcp.Server) {
	t.registerDatabases(srv)     // databases.go
	t.registerNotifications(srv) // notifications.go
	t.registerScripts(srv)       // scripts.go (scripting v2, F3)
	t.registerPlugins(srv)       // plugins.go (scoped folder plugins)
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	mcp.AddTool(srv, &mcp.Tool{Name: "search", Description: "Find files and folders by meaning and keywords, including text inside documents and what images show. " +
		"Folders and files whose name is, starts with, or has every word of the query come first (name_match says how; folders before files), then matches inside files. " +
		"Each result has its path from the top (folders you can't open read …) and an absolute relevance (0-1). Snippets say where each matched: an excerpt (modality text), or for video and audio (modality video / audio, empty text) " +
		"the time in seconds, locator.start to locator.end.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			var folder *uuid.UUID
			if in.FolderID != "" {
				id, err := parseID(in.FolderID)
				if err != nil {
					return result(nil, err)
				}
				folder = &id
			}
			if in.Limit <= 0 || in.Limit > 50 {
				in.Limit = 20
			}
			filters, err := parseTagFilters(in.Tags)
			if err != nil {
				return result(nil, err)
			}
			a.Channel = "mcp"
			res, err := t.s.Search(ctx, a, core.SearchIn{Q: in.Query, Folder: folder, Limit: in.Limit, Tags: filters, Cursor: in.Cursor, Types: in.Types})
			if err != nil {
				return result(nil, err)
			}
			ids := make([]uuid.UUID, len(res.Items))
			for i, h := range res.Items {
				ids[i] = h.Node.ID
			}
			paths, err := t.s.ItemPaths(ctx, a, ids)
			if err != nil {
				return result(nil, err)
			}
			type hit struct {
				item
				Path      string         `json:"path,omitempty"`
				Match     string         `json:"match"`
				Score     float64        `json:"score"`
				Relevance float64        `json:"relevance"`
				NameMatch string         `json:"name_match,omitempty"`
				Snippets  []core.Snippet `json:"snippets,omitempty"`
			}
			out := []hit{}
			for _, h := range res.Items {
				out = append(out, hit{item: compact(h.Node), Path: paths[h.Node.ID], Match: h.Match, Score: h.Score,
					Relevance: h.Relevance, NameMatch: h.NameMatch, Snippets: h.Snippets})
			}
			return result(map[string]any{"semantic": res.Semantic, "results": out, "next_cursor": res.NextCursor}, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "find_passages", Description: "Ask a folder: retrieve the passages from documents under a folder " +
		"(or in one file) that best answer a question, ranked by meaning (by keyword when the semantic index is unavailable). " +
		"Each passage has the file name, its path, version, page (PDF page or slide) or position, the text, and a link that " +
		"opens the file at that page. Answer only from these passages. Cite every claim with the file name and page, e.g. " +
		"(Spec.pdf, p. 12), and give the link; use the position when there is no page. If no passage answers it, say so " +
		"instead of guessing.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in passagesIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := t.folderOr(ctx, a, in.FolderID)
			if err != nil {
				return result(nil, err)
			}
			a.Channel = "mcp"
			res, err := t.s.Passages(ctx, a, id, in.Question, in.K)
			if err != nil {
				return result(nil, err)
			}
			out := map[string]any{"semantic": res.Semantic, "scope": res.Scope, "passages": res.Passages}
			if len(res.Passages) == 0 {
				out["note"] = "nothing under this folder matches; files may not be indexed yet, or you may not have access"
			}
			return result(out, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "find_similar", Description: "Find files whose contents are about the same thing as one file " +
		"(another spec for the same building, the next issue of a report), most similar first, with a similarity from 0 to 1 " +
		"and each file's path. Copies and near-identical revisions are not included.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in similarIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			res, err := t.s.Similar(ctx, a, id, in.K)
			if err != nil {
				return result(nil, err)
			}
			type match struct {
				item
				Path       string  `json:"path"`
				Similarity float64 `json:"similarity"`
			}
			out := []match{}
			for _, it := range res.Items {
				out = append(out, match{item: compact(it.Node), Path: it.Path, Similarity: it.Similarity})
			}
			m := map[string]any{"semantic": res.Semantic, "results": out}
			if !res.Semantic {
				m["note"] = "this file isn't indexed by its contents yet, so there is nothing to compare"
			}
			return result(m, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_folder", Description: "Browse one folder: its direct children, folders first, 200 a page (pass next_cursor back as cursor). " +
		"Omit folder_id for your starting folder (the token's folder, else the top level). With tags, lists every matching item " +
		"anywhere below the folder instead, newest first. To find things by what they contain, use search.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := t.folderOr(ctx, a, in.FolderID)
			if err != nil {
				return result(nil, err)
			}
			if len(in.Tags) > 0 {
				filters, err := parseTagFilters(in.Tags)
				if err != nil {
					return result(nil, err)
				}
				a.Channel = "mcp"
				res, err := t.s.Search(ctx, a, core.SearchIn{Folder: &id, Limit: 200, Tags: filters, Cursor: in.Cursor})
				if err != nil {
					return result(nil, err)
				}
				items := make([]item, 0, len(res.Items))
				for _, h := range res.Items {
					items = append(items, compact(h.Node))
				}
				return result(map[string]any{"folder_id": id, "items": items, "next_cursor": res.NextCursor}, nil)
			}
			p, err := t.s.Children(ctx, a, id, core.ListOpts{Cursor: in.Cursor, Limit: 200})
			if err != nil {
				return result(nil, err)
			}
			return result(map[string]any{"folder_id": id, "items": compactAll(p.Items), "next_cursor": p.NextCursor}, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_item", Description: "Details of one item by id, drive URI or /folder/file path: its folder path (location), version count and creator. " +
		"item.location, when present, is its place on the map. not_found means it doesn't exist or you can't see it.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			var id uuid.UUID
			if in.Path != "" {
				n, rest, err := t.s.Resolve(ctx, a, "", in.Path)
				if err != nil {
					return result(nil, err)
				}
				if len(rest) > 0 { // past the end of a host mount path
					return result(nil, core.ErrNotFound)
				}
				id = n.ID
			} else if id, err = parseID(in.ID); err != nil {
				return result(nil, err)
			}
			n, path, err := t.s.Get(ctx, a, id)
			if err != nil {
				return result(nil, err)
			}
			names := []string{}
			for _, p := range path {
				names = append(names, p.Name)
			}
			return result(map[string]any{"item": compact(n), "location": "/" + strings.Join(names, "/"), "versions": n.CurrentVersion,
				"created_by": n.CreatedBy}, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "read_text", Description: "Read the text the drive extracted from a file (documents, spreadsheets, slides, transcripts, image descriptions), " +
		"not its raw bytes. Pages are up to 60,000 bytes: when next_offset is present, call again with offset set to it. " +
		"A note means nothing has been extracted yet; try find_passages, or come back later.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in readIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			chunks, err := t.s.Text(ctx, a, id, "")
			if err != nil {
				return result(nil, err)
			}
			var b strings.Builder
			for _, c := range chunks {
				if c.Content == "" {
					continue
				}
				if loc, _ := json.Marshal(c.Locator); len(loc) > 2 {
					b.WriteString("[" + string(loc) + "]\n")
				}
				b.WriteString(c.Content)
				b.WriteString("\n\n")
			}
			text := b.String()
			const page = 60000
			start, end := textPage(text, in.Offset, page)
			out := map[string]any{"text": text[start:end], "total_chars": len(text)}
			if end < len(text) {
				out["next_offset"] = end
			}
			if len(chunks) == 0 {
				out["note"] = "no text has been extracted from this file (yet)"
			}
			return result(out, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "create_folder", Description: "Create a folder in parent_id (omit it for your starting folder). Needs upload rights there. " +
		"A conflict error means that name is already taken in the folder."},
		func(ctx context.Context, req *mcp.CallToolRequest, in createFolderIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			parent, err := t.folderOr(ctx, a, in.ParentID)
			if err != nil {
				return result(nil, err)
			}
			n, err := t.s.CreateFolder(ctx, a, parent, in.Name, "fail")
			if err != nil {
				return result(nil, err)
			}
			return result(compact(n), nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "write_text_file", Description: "Create a text file of up to 32 MiB, or, by default, save a new version of a file with the same name in that folder " +
		"(conflict: rename keeps both, fail refuses). Text only, not binary content. A forbidden error usually means a read-only token " +
		"or no edit rights on the folder."},
		func(ctx context.Context, req *mcp.CallToolRequest, in writeIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			parent, err := t.folderOr(ctx, a, in.ParentID)
			if err != nil {
				return result(nil, err)
			}
			if in.Mime == "" {
				in.Mime = "text/plain; charset=utf-8"
				if strings.HasSuffix(strings.ToLower(in.Name), ".md") {
					in.Mime = "text/markdown; charset=utf-8"
				}
			}
			if in.Conflict == "" {
				in.Conflict = "new_version"
			}
			id, err := t.s.WriteSmallFile(ctx, a, parent, in.Name, in.Mime, []byte(in.Content), in.Conflict)
			if err != nil {
				return result(nil, err)
			}
			n, _, err := t.s.Get(ctx, a, id)
			if err != nil {
				return result(nil, err)
			}
			return result(compact(n), nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "move_item", Description: "Move an item into another folder. Refused (forbidden or locked) for files an integration manages, inside sealed or held folders, " +
		"or without edit rights; a conflict means the name is already taken there."},
		func(ctx context.Context, req *mcp.CallToolRequest, in moveIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			to, err := parseID(in.ParentID)
			if err != nil {
				return result(nil, err)
			}
			n, err := t.s.Update(ctx, a, id, core.UpdateIn{ParentID: &to})
			if err != nil {
				return result(nil, err)
			}
			return result(compact(n), nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "rename_item", Description: "Rename a file or folder in place. Refused (forbidden or locked) for files an integration manages, inside sealed folders, " +
		"or without edit rights; a conflict means the name is already taken in that folder."},
		func(ctx context.Context, req *mcp.CallToolRequest, in renameIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			n, err := t.s.Update(ctx, a, id, core.UpdateIn{Name: &in.Name})
			if err != nil {
				return result(nil, err)
			}
			return result(compact(n), nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "set_location", Description: "Set where a file or folder is (latitude/longitude, with an optional place name), or clear it. It shows on the drive's map; a 3D model can also be turned (heading), scaled and raised. Give both lat and lon unless clear is true. Needs edit access."},
		func(ctx context.Context, req *mcp.CallToolRequest, in locationIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			var n *core.Node
			if in.Clear {
				n, err = t.s.ClearGeo(ctx, a, id)
			} else {
				g := core.GeoIn{Lat: in.Lat, Lon: in.Lon, Label: in.Label, Heading: in.Heading, Scale: in.Scale, Alt: in.Height}
				if cur, _, gerr := t.s.Get(ctx, a, id); gerr == nil && cur.Geo != nil && cur.Geo.Source == "manual" {
					g.Anchor = cur.Geo.Anchor
					if g.Heading == nil {
						g.Heading = cur.Geo.Heading
					}
					if g.Scale == nil {
						g.Scale = cur.Geo.Scale
					}
					if g.Alt == nil {
						g.Alt = cur.Geo.Alt
					}
				}
				n, err = t.s.SetGeo(ctx, a, id, g)
			}
			if err != nil {
				return result(nil, err)
			}
			return result(compact(n), nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "trash_item", Description: "Move an item (and everything inside it) to the trash. It can be restored from the web app.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)}},
		func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			if err := t.s.Trash(ctx, a, id); err != nil {
				return result(nil, err)
			}
			return result(map[string]any{"trashed": id}, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "share_link_create", Description: "Create a public share link to an item: anyone with the URL can open it, so only do this when the user asks for a link. " +
		"Expires in 7 days unless told otherwise. mode upload works only on folders. forbidden means you can't manage the item or " +
		"your account may not make links.",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: ptr(true)}},
		func(ctx context.Context, req *mcp.CallToolRequest, in linkIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			if in.Mode == "" {
				in.Mode = "download"
			}
			if in.ExpiresIn <= 0 {
				in.ExpiresIn = 7
			}
			exp := time.Now().Add(time.Duration(in.ExpiresIn) * 24 * time.Hour)
			l, err := t.s.CreateLink(ctx, a, id, core.LinkIn{Mode: in.Mode, Password: in.Password, ExpiresAt: &exp, Message: paragraphs(in.Message)})
			if err != nil {
				return result(nil, err)
			}
			return result(l, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "recent_activity", Description: "With id: that item's history (who did what, through which channel), up to limit events. " +
		"Without id: the items changed most recently that you can read (limit doesn't apply).", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in activityIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			if in.ID == "" {
				p, err := t.s.Recent(ctx, a)
				if err != nil {
					return result(nil, err)
				}
				return result(map[string]any{"recent": compactAll(p.Items)}, nil)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			p, err := t.s.NodeActivity(ctx, a, id, core.EventQuery{Limit: in.Limit})
			if err != nil {
				return result(nil, err)
			}
			type ev struct {
				Type string         `json:"type"`
				By   *string        `json:"by"`
				Via  string         `json:"via"`
				At   time.Time      `json:"at"`
				Item *string        `json:"item,omitempty"`
				Data map[string]any `json:"data,omitempty"`
			}
			out := []ev{}
			for _, e := range p.Items {
				out = append(out, ev{Type: e.Type, By: e.Actor.Name, Via: e.Channel, At: e.At, Item: e.NodeName, Data: e.Data})
			}
			return result(map[string]any{"events": out}, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_tags", Description: "The tags in use, with how many items carry each. Call this before adding tags and reuse what exists. " +
		"With prefix, the names directly below it (has_children / has_values say whether to go deeper; a property such as model.constructor " +
		"also lists its most used values). With q, tags and values matching the words. Counts cover only what you can read.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in listTagsIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			var folder *uuid.UUID
			if in.FolderID != "" {
				id, err := parseID(in.FolderID)
				if err != nil {
					return result(nil, err)
				}
				folder = &id
			}
			if in.Q != "" {
				m, err := t.s.TagSearch(ctx, a, in.Q, folder, 0)
				if err != nil {
					return result(nil, err)
				}
				return result(map[string]any{"matches": m}, nil)
			}
			nodes, err := t.s.TagTree(ctx, a, in.Prefix, folder, 0)
			if err != nil {
				return result(nil, err)
			}
			type entry struct {
				core.TagNode
				TopValues []core.TagValue `json:"top_values,omitempty"`
			}
			out := make([]entry, 0, len(nodes))
			// One values query per property: only the first few get their
			// top values, the rest can be asked for with prefix. Values
			// are a convenience, so a failure leaves them out (logged).
			// All of them share one time budget; past it the rest go without.
			const valuesFor = 20
			fetched := 0
			vctx, cancel := t.s.Budget(ctx)
			defer cancel()
			for _, n := range nodes {
				e := entry{TagNode: n}
				if n.HasValues && fetched < valuesFor && vctx.Err() == nil {
					fetched++
					v, err := t.s.TagValuesOf(vctx, a, n.Name, "", folder, 5)
					if err == nil {
						e.TopValues = v.Values
					} else if t.s.Log != nil {
						t.s.Log.Warn("list_tags: top values", "name", n.Name, "err", err)
					}
				}
				out = append(out, e)
			}
			return result(map[string]any{"items": out}, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "tag_items", Description: "Add, remove or set tags on items (needs edit access). A tag is a dotted name, " +
		"optionally with a value after a colon (model.category.furniture.chair, model.constructor:vitra); lower case, " +
		"a property may hold several values unless you use set. Hints in the answer mean a near-duplicate of a tag you " +
		"created already exists: use that one instead (strict refuses to create them). All items are tagged or none."},
		func(ctx context.Context, req *mcp.CallToolRequest, in tagItemsIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			ids := make([]uuid.UUID, 0, len(in.IDs))
			for _, s := range in.IDs {
				id, err := parseID(s)
				if err != nil {
					return result(nil, err)
				}
				ids = append(ids, id)
			}
			a.Channel = "mcp"
			tags, hints, err := t.s.ApplyTags(ctx, a, ids, core.TagsIn{Add: in.Add, Remove: in.Remove, Set: in.Set, Strict: in.Strict})
			if err != nil {
				return result(nil, err)
			}
			items := map[string][]string{}
			for id, ts := range tags {
				l := make([]string, 0, len(ts))
				for _, tg := range ts {
					l = append(l, tg.Tag)
				}
				items[id.String()] = l
			}
			if hints == nil {
				hints = []core.TagHint{}
			}
			return result(map[string]any{"items": items, "hints": hints}, nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "suggest_tags", Description: "Tags a file probably wants, taken from the files most like it and its neighbours " +
		"(support of: how many of those carry it). Nothing is applied; pass the ones that fit to tag_items.", Annotations: ro},
		func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
			a, err := actor(req)
			if err != nil {
				return result(nil, err)
			}
			id, err := parseID(in.ID)
			if err != nil {
				return result(nil, err)
			}
			sug, err := t.s.SuggestTags(ctx, a, id)
			if err != nil {
				return result(nil, err)
			}
			if sug == nil {
				sug = []core.TagSuggestion{}
			}
			return result(map[string]any{"suggestions": sug}, nil)
		})
}

// paragraphs turns plain text into the HTML a link's message is kept as: a
// paragraph per blank-line-separated block, line breaks kept.
func paragraphs(text string) string {
	var b strings.Builder
	for _, block := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		if block = strings.TrimSpace(block); block != "" {
			b.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(block), "\n", "<br>") + "</p>")
		}
	}
	return b.String()
}

// textPage is the byte range of read_text's page at offset, at most size
// bytes, on character boundaries: an offset inside a character moves on
// to the next one, and a page ends before a character it would split
// (holding one whole character when size is smaller).
func textPage(text string, offset, size int) (start, end int) {
	start = min(max(offset, 0), len(text))
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	end = min(start+size, len(text))
	for end > start && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	if end == start && start < len(text) {
		_, n := utf8.DecodeRuneInString(text[start:])
		end = start + n
	}
	return start, end
}
