package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// PluginField defines one declarative UI input field rendered by GPUI modals
// and exposed in REST/MCP schemas.
type PluginField struct {
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	Type        string   `json:"type"` // url | text | textarea | boolean | select | number
	Placeholder string   `json:"placeholder,omitempty"`
	Default     any      `json:"default,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Options     []string `json:"options,omitempty"`
}

// PluginUIAction defines a UI button / Cmd+K quick action registered by a plugin.
type PluginUIAction struct {
	ID            string        `json:"id"`
	Label         string        `json:"label"`
	Description   string        `json:"description,omitempty"`
	Icon          string        `json:"icon,omitempty"`      // download | sparkles | globe | terminal | play | upload | zap
	Placement     string        `json:"placement,omitempty"` // toolbar | context_menu | both
	CmdKTemplate  string        `json:"cmd_k_template,omitempty"`
	SubmitLabel   string        `json:"submit_label,omitempty"`
	Fields        []PluginField `json:"fields,omitempty"`
	ConfirmBefore bool          `json:"confirm_before,omitempty"`
}

// PluginRoute defines a custom HTTP REST API or Web route registered by a plugin.
type PluginRoute struct {
	Method      string `json:"method"` // GET | POST | PUT | DELETE
	Path        string `json:"path"`   // relative to /api/v1/p/{binding_id} or /p/{binding_id}
	Kind        string `json:"kind"`   // api | web
	ActionID    string `json:"action_id"`
	Description string `json:"description,omitempty"`
}

// PluginMCPTool defines an MCP tool template dynamically registered per binding.
type PluginMCPTool struct {
	NameTemplate        string         `json:"name_template"`
	DescriptionTemplate string         `json:"description_template"`
	ActionID            string         `json:"action_id"`
	InputSchema         map[string]any `json:"input_schema,omitempty"`
}

// PluginEventSub defines a main Event Bus subscription for a plugin.
type PluginEventSub struct {
	Event    string `json:"event"` // e.g. "file.created", "node.*", "plugin.action.completed"
	ActionID string `json:"action_id,omitempty"`
	Script   string `json:"script,omitempty"`
}

// PluginDef is a reusable plugin manifest installed in Drive.
type PluginDef struct {
	ID                 string           `json:"id"`
	Name               string           `json:"name"`
	Description        string           `json:"description"`
	Icon               string           `json:"icon"`
	Version            string           `json:"version"`
	Author             string           `json:"author"`
	Builtin            bool             `json:"builtin"`
	Runtime            string           `json:"runtime"` // worker | webhook
	RequiredCaps       []string         `json:"required_caps"`
	Script             string           `json:"script,omitempty"`
	WebhookURL         string           `json:"webhook_url,omitempty"`
	UIActions          []PluginUIAction `json:"ui_actions"`
	Routes             []PluginRoute    `json:"routes"`
	MCPTools           []PluginMCPTool  `json:"mcp_tools"`
	EventSubscriptions []PluginEventSub `json:"event_subscriptions"`
	Enabled            bool             `json:"enabled"`
	CreatedAt          string           `json:"created_at"`
	UpdatedAt          string           `json:"updated_at"`
}

// PluginBinding attaches a PluginDef to a specific Drive folder scope path.
type PluginBinding struct {
	ID           string         `json:"id"`
	PluginID     string         `json:"plugin_id"`
	PluginName   string         `json:"plugin_name,omitempty"`
	PluginIcon   string         `json:"plugin_icon,omitempty"`
	ScopePath    string         `json:"scope_path"`
	FolderName   string         `json:"folder_name,omitempty"`
	TargetNodeID string         `json:"target_node_id,omitempty"`
	ScopeValid   bool           `json:"scope_valid"`
	Recursive    bool           `json:"recursive"`
	Label        string         `json:"label,omitempty"`
	Config       map[string]any `json:"config,omitempty"`
	Enabled      bool           `json:"enabled"`
	RESTBase     string         `json:"rest_base,omitempty"`
	WebBase      string         `json:"web_base,omitempty"`
	MCPToolNames []string       `json:"mcp_tool_names,omitempty"`
	CreatedBy    string         `json:"created_by,omitempty"`
	CreatedAt    string         `json:"created_at"`
	UpdatedAt    string         `json:"updated_at"`
}

// ScopedPluginAction is a concrete UI / Cmd+K / REST action resolved for a binding.
type ScopedPluginAction struct {
	BindingID    string        `json:"binding_id"`
	PluginID     string        `json:"plugin_id"`
	PluginName   string        `json:"plugin_name"`
	ActionID     string        `json:"action_id"`
	Label        string        `json:"label"`
	CmdKTitle    string        `json:"cmd_k_title"`
	Description  string        `json:"description,omitempty"`
	Icon         string        `json:"icon"`
	Placement    string        `json:"placement"`
	SubmitLabel  string        `json:"submit_label"`
	ScopePath    string        `json:"scope_path"`
	FolderName   string        `json:"folder_name"`
	TargetNodeID string        `json:"target_node_id,omitempty"`
	Fields       []PluginField `json:"fields"`
	RESTEndpoint string        `json:"rest_endpoint"`
	MCPToolName  string        `json:"mcp_tool_name,omitempty"`
}

// PluginRun records one execution of a bound plugin action.
type PluginRun struct {
	ID              string         `json:"id"`
	BindingID       string         `json:"binding_id"`
	PluginID        string         `json:"plugin_id"`
	ActionID        string         `json:"action_id"`
	Trigger         string         `json:"trigger"`
	ScopePath       string         `json:"scope_path"`
	TargetNodeID    string         `json:"target_node_id,omitempty"`
	WorkerJobID     string         `json:"worker_job_id,omitempty"`
	ActorID         string         `json:"actor_id,omitempty"`
	Status          string         `json:"status"` // queued | running | done | failed
	Progress        int            `json:"progress"`
	Stage           string         `json:"stage,omitempty"`
	DisplayName     string         `json:"display_name,omitempty"`
	Input           map[string]any `json:"input,omitempty"`
	Result          map[string]any `json:"result,omitempty"`
	Logs            []string       `json:"logs,omitempty"`
	Error           string         `json:"error,omitempty"`
	CreatedNodeID   string         `json:"created_node_id,omitempty"`
	CreatedFilename string         `json:"created_filename,omitempty"`
	RunMs           int64          `json:"run_ms"`
	CreatedAt       string         `json:"created_at"`
	FinishedAt      string         `json:"finished_at,omitempty"`
}

// PluginEventRecord is an observable recent dispatch on the main Event Bus.
type PluginEventRecord struct {
	Event     string `json:"event"`
	BindingID string `json:"binding_id"`
	PluginID  string `json:"plugin_id"`
	ScopePath string `json:"scope_path"`
	NodeID    string `json:"node_id,omitempty"`
	Status    string `json:"status"`
	At        string `json:"at"`
}

// ResolvedMCPPluginTool is one concrete MCP tool exposed by an enabled binding.
type ResolvedMCPPluginTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	BindingID   string         `json:"binding_id"`
	PluginID    string         `json:"plugin_id"`
	ActionID    string         `json:"action_id"`
	ScopePath   string         `json:"scope_path"`
	InputSchema map[string]any `json:"input_schema"`
}

// PluginsOverview is the full snapshot for GET /api/v1/plugins.
type PluginsOverview struct {
	Plugins      []PluginDef          `json:"plugins"`
	Bindings     []PluginBinding      `json:"bindings"`
	QuickActions []ScopedPluginAction `json:"quick_actions"`
	Runs         []PluginRun          `json:"runs"`
	RecentEvents []PluginEventRecord  `json:"recent_events"`
}

// ScopeTarget is the resolved Drive folder (managed or host-mounted) for a binding.
type ScopeTarget struct {
	NodeID      uuid.UUID
	Name        string
	ScopePath   string
	IsHostMount bool
	Mount       *hostMount
	RelPath     string
	AbsPath     string
}

type pluginState struct {
	initOnce     sync.Once
	initErr      error
	mu           sync.Mutex
	runWaiters   map[string][]chan *PluginRun
	recentEvents []PluginEventRecord
}

func (s *Service) plugins() *pluginState {
	if s.pluginState == nil {
		s.pluginState = &pluginState{
			runWaiters: map[string][]chan *PluginRun{},
		}
	}
	return s.pluginState
}

func (p *pluginState) addWaiter(runID string) chan *PluginRun {
	ch := make(chan *PluginRun, 1)
	p.mu.Lock()
	p.runWaiters[runID] = append(p.runWaiters[runID], ch)
	p.mu.Unlock()
	return ch
}

func (p *pluginState) removeWaiter(runID string, ch chan *PluginRun) {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.runWaiters[runID]
	for i, c := range list {
		if c == ch {
			p.runWaiters[runID] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(p.runWaiters[runID]) == 0 {
		delete(p.runWaiters, runID)
	}
}

func (p *pluginState) notifyRun(run *PluginRun) {
	if run == nil {
		return
	}
	p.mu.Lock()
	list := p.runWaiters[run.ID]
	delete(p.runWaiters, run.ID)
	p.mu.Unlock()
	for _, ch := range list {
		select {
		case ch <- run:
		default:
		}
	}
}

func (p *pluginState) recordEvent(rec PluginEventRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recentEvents = append([]PluginEventRecord{rec}, p.recentEvents...)
	if len(p.recentEvents) > 40 {
		p.recentEvents = p.recentEvents[:40]
	}
}

func (p *pluginState) listRecentEvents() []PluginEventRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]PluginEventRecord, len(p.recentEvents))
	copy(out, p.recentEvents)
	return out
}

// EnsurePlugins initializes the portable plugin tables and seeds built-in plugins.
func (s *Service) EnsurePlugins(ctx context.Context) error {
	if s.DB == nil {
		return errf(ErrInvalid, "plugins need a database")
	}
	ps := s.plugins()
	ps.initOnce.Do(func() {
		ddls := []string{
			`CREATE TABLE IF NOT EXISTS plugins (
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				description TEXT NOT NULL DEFAULT '',
				icon TEXT NOT NULL DEFAULT 'sparkles',
				version TEXT NOT NULL DEFAULT '1.0.0',
				author TEXT NOT NULL DEFAULT 'Pock Drive',
				builtin INTEGER NOT NULL DEFAULT 0,
				runtime TEXT NOT NULL DEFAULT 'worker',
				required_caps_json TEXT NOT NULL DEFAULT '[]',
				script TEXT NOT NULL DEFAULT '',
				webhook_url TEXT NOT NULL DEFAULT '',
				ui_actions_json TEXT NOT NULL DEFAULT '[]',
				routes_json TEXT NOT NULL DEFAULT '[]',
				mcp_tools_json TEXT NOT NULL DEFAULT '[]',
				event_subs_json TEXT NOT NULL DEFAULT '[]',
				enabled INTEGER NOT NULL DEFAULT 1,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS plugin_bindings (
				id TEXT PRIMARY KEY,
				plugin_id TEXT NOT NULL,
				scope_path TEXT NOT NULL,
				recursive INTEGER NOT NULL DEFAULT 0,
				label TEXT NOT NULL DEFAULT '',
				config_json TEXT NOT NULL DEFAULT '{}',
				enabled INTEGER NOT NULL DEFAULT 1,
				created_by TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_plugin_bindings_plugin ON plugin_bindings(plugin_id)`,
			`CREATE INDEX IF NOT EXISTS idx_plugin_bindings_scope ON plugin_bindings(scope_path)`,
			`CREATE TABLE IF NOT EXISTS plugin_runs (
				id TEXT PRIMARY KEY,
				binding_id TEXT NOT NULL,
				plugin_id TEXT NOT NULL,
				action_id TEXT NOT NULL,
				trigger TEXT NOT NULL DEFAULT 'ui',
				scope_path TEXT NOT NULL DEFAULT '',
				target_node_id TEXT NOT NULL DEFAULT '',
				worker_job_id TEXT NOT NULL DEFAULT '',
				actor_id TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL DEFAULT 'queued',
				input_json TEXT NOT NULL DEFAULT '{}',
				result_json TEXT NOT NULL DEFAULT '{}',
				logs_json TEXT NOT NULL DEFAULT '[]',
				error TEXT NOT NULL DEFAULT '',
				created_node_id TEXT NOT NULL DEFAULT '',
				created_filename TEXT NOT NULL DEFAULT '',
				run_ms INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL,
				finished_at TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE INDEX IF NOT EXISTS idx_plugin_runs_created ON plugin_runs(created_at DESC)`,
			`CREATE INDEX IF NOT EXISTS idx_plugin_runs_worker_job ON plugin_runs(worker_job_id)`,
			`CREATE TABLE IF NOT EXISTS plugin_meta (
				key TEXT PRIMARY KEY,
				value TEXT NOT NULL
			)`,
		}
		for _, q := range ddls {
			if _, err := s.DB.Exec(ctx, q); err != nil {
				ps.initErr = err
				return
			}
		}
		_, _ = s.DB.Exec(ctx, `ALTER TABLE plugin_runs ADD COLUMN progress INTEGER NOT NULL DEFAULT 0`)
		_, _ = s.DB.Exec(ctx, `ALTER TABLE plugin_runs ADD COLUMN stage TEXT NOT NULL DEFAULT ''`)
		_, _ = s.DB.Exec(ctx, `ALTER TABLE plugin_runs ADD COLUMN display_name TEXT NOT NULL DEFAULT ''`)
		// upload_used: the run's upload URL has written its file (single use).
		_, _ = s.DB.Exec(ctx, `ALTER TABLE plugin_runs ADD COLUMN upload_used INTEGER NOT NULL DEFAULT 0`)
		if err := s.seedBuiltinPlugins(ctx); err != nil {
			ps.initErr = err
			return
		}
	})
	return ps.initErr
}

const mediaDownloaderScript = `// Pock Drive Built-in Plugin: Media Downloader (yt-dlp + ffmpeg on Unified Worker Mesh)
const url = String(params.url || "").trim();
if (!url) { throw new Error("url is required"); }
const cfg = params._config || {};
job.progress(5);
const dl = await media.download(url, {
  filename: params.filename || "",
  audio_only: Boolean(params.audio_only),
  max_height: Number(params.max_height || cfg.max_height || 1080),
  cookies_file: cfg.cookies_file || "",
  reject_audio_only: cfg.reject_audio_only !== false
});
job.progress(92);
const saved = await artifact.put(dl.handle, dl.mime || "video/mp4", dl.filename);
job.progress(100);
return {
  filename: saved.filename || dl.filename,
  node_id: saved.node_id || "",
  bytes: saved.bytes || dl.size || 0,
  mime: dl.mime || "video/mp4",
  title: dl.title || "",
  uploader: dl.uploader || "",
  platform: dl.platform || "",
  duration: dl.duration || 0,
  webpage_url: dl.webpage_url || url
};`

func (s *Service) seedBuiltinPlugins(ctx context.Context) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	mediaPlugin := PluginDef{
		ID:          "pock.media-downloader",
		Name:        "Media Downloader",
		Description: "Download videos & media from YouTube, Reddit, X, TikTok, Instagram, Twitch, or direct links straight into a scoped folder via yt-dlp on the Worker Mesh.",
		Icon:        "download",
		Version:     "1.0.0",
		Author:      "Pock Drive",
		Builtin:     true,
		Runtime:     "worker",
		RequiredCaps: []string{
			"psychoscript.v1",
			"media.download",
		},
		Script: mediaDownloaderScript,
		UIActions: []PluginUIAction{
			{
				ID:           "download",
				Label:        "Download",
				Description:  "Download a video or media URL directly into {{scope_path}}",
				Icon:         "download",
				Placement:    "toolbar",
				CmdKTemplate: "Download to {{folder_name}}",
				SubmitLabel:  "Download",
				Fields: []PluginField{
					{
						Name:        "url",
						Label:       "Media URL",
						Type:        "url",
						Placeholder: "https://youtube.com/shorts/... · Reddit · X · TikTok · Instagram",
						Required:    true,
					},
					{
						Name:        "filename",
						Label:       "Custom filename",
						Type:        "text",
						Placeholder: "Leave blank to use video ID",
						Required:    false,
					},
					{
						Name:     "audio_only",
						Label:    "Audio only (M4A/MP3)",
						Type:     "boolean",
						Default:  false,
						Required: false,
					},
				},
			},
		},
		Routes: []PluginRoute{
			{
				Method:      "POST",
				Path:        "/download",
				Kind:        "api",
				ActionID:    "download",
				Description: "Trigger a media download directly into this scoped folder (JSON body: {url, filename?, audio_only?, wait?})",
			},
			{
				Method:      "GET",
				Path:        "/status",
				Kind:        "api",
				ActionID:    "_status",
				Description: "Inspect binding metadata and recent downloads",
			},
			{
				Method:      "GET",
				Path:        "/",
				Kind:        "web",
				ActionID:    "_web_form",
				Description: "Quick web form & bookmarklet target for downloading URLs into this folder",
			},
			{
				Method:      "POST",
				Path:        "/submit",
				Kind:        "web",
				ActionID:    "download",
				Description: "Web form submission endpoint",
			},
		},
		MCPTools: []PluginMCPTool{
			{
				NameTemplate:        "{{binding_slug}}_download",
				DescriptionTemplate: "Download a video or media URL (YouTube, Reddit, X, TikTok, Instagram, Twitch, etc.) directly into {{scope_path}}.",
				ActionID:            "download",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url": map[string]any{
							"type":        "string",
							"description": "HTTP(S) URL of the video or media to download",
						},
						"filename": map[string]any{
							"type":        "string",
							"description": "Optional custom filename (extension appended automatically)",
						},
						"audio_only": map[string]any{
							"type":        "boolean",
							"description": "Download audio stream only",
						},
					},
					"required": []string{"url"},
				},
			},
		},
		EventSubscriptions: []PluginEventSub{
			{Event: "plugin.action.completed"},
		},
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}

	if err := s.upsertPluginRow(ctx, mediaPlugin); err != nil {
		return err
	}

	// Auto-bind pock.media-downloader -> /public/memes once if /public/memes exists.
	var seeded string
	_ = s.DB.QueryRow(ctx, `SELECT value FROM plugin_meta WHERE key = 'seeded_memes_v1'`).Scan(&seeded)
	if seeded == "" {
		if m, rel, ok := s.resolveScopeHostDirect("/public/memes"); ok {
			if abs, err := m.absPath(rel); err == nil {
				if st, err := os.Stat(abs); err == nil && st.IsDir() {
					_, _ = s.DB.Exec(ctx, `INSERT INTO plugin_bindings (
						id, plugin_id, scope_path, recursive, label, config_json, enabled, created_by, created_at, updated_at
					) VALUES ($1,$2,$3,0,$4,$5,1,'system',$6,$7) ON CONFLICT (id) DO NOTHING`,
						"memes-downloader",
						"pock.media-downloader",
						"/public/memes",
						"Download to memes",
						`{"max_height":1080,"reject_audio_only":true}`,
						now,
						now,
					)
				}
			}
		}
		_, _ = s.DB.Exec(ctx, `INSERT INTO plugin_meta (key, value) VALUES ('seeded_memes_v1', '1') ON CONFLICT (key) DO NOTHING`)
	}
	return nil
}

func (s *Service) upsertPluginRow(ctx context.Context, p PluginDef) error {
	reqB, _ := json.Marshal(pluginNonNil(p.RequiredCaps))
	uiB, _ := json.Marshal(pluginNonNil(p.UIActions))
	rtB, _ := json.Marshal(pluginNonNil(p.Routes))
	mcpB, _ := json.Marshal(pluginNonNil(p.MCPTools))
	evB, _ := json.Marshal(pluginNonNil(p.EventSubscriptions))
	builtinInt, enabledInt := 0, 0
	if p.Builtin {
		builtinInt = 1
	}
	if p.Enabled {
		enabledInt = 1
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if p.CreatedAt == "" {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	_, err := s.DB.Exec(ctx, `INSERT INTO plugins (
		id, name, description, icon, version, author, builtin, runtime,
		required_caps_json, script, webhook_url, ui_actions_json, routes_json,
		mcp_tools_json, event_subs_json, enabled, created_at, updated_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
	ON CONFLICT (id) DO UPDATE SET
		name=excluded.name, description=excluded.description, icon=excluded.icon,
		version=excluded.version, author=excluded.author, runtime=excluded.runtime,
		required_caps_json=excluded.required_caps_json, script=excluded.script,
		webhook_url=excluded.webhook_url, ui_actions_json=excluded.ui_actions_json,
		routes_json=excluded.routes_json, mcp_tools_json=excluded.mcp_tools_json,
		event_subs_json=excluded.event_subs_json, enabled=excluded.enabled,
		updated_at=excluded.updated_at`,
		p.ID, p.Name, p.Description, p.Icon, p.Version, p.Author, builtinInt, p.Runtime,
		string(reqB), p.Script, p.WebhookURL, string(uiB), string(rtB),
		string(mcpB), string(evB), enabledInt, p.CreatedAt, p.UpdatedAt,
	)
	return err
}

func pluginNonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func normalizeScopePath(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if s == "" || s == "/" {
		return "/"
	}
	cleaned := path.Clean("/" + s)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func folderNameFromPath(scopePath string) string {
	p := normalizeScopePath(scopePath)
	if p == "/" {
		return "Drive"
	}
	return path.Base(p)
}

var pluginSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	out := strings.Trim(pluginSlugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if out == "" {
		return "plugin"
	}
	return out
}

func mcpSafeIdent(s string) string {
	out := strings.Trim(pluginSlugRe.ReplaceAllString(strings.ToLower(s), "_"), "_")
	if out == "" {
		return "plugin"
	}
	return out
}

func expandPluginTemplate(tpl string, b PluginBinding) string {
	fn := b.FolderName
	if fn == "" {
		fn = folderNameFromPath(b.ScopePath)
	}
	r := strings.NewReplacer(
		"{{folder_name}}", fn,
		"{{scope_path}}", b.ScopePath,
		"{{binding_id}}", b.ID,
		"{{binding_slug}}", mcpSafeIdent(b.ID),
		"{{plugin_name}}", b.PluginName,
	)
	return r.Replace(tpl)
}

func ScopeMatches(bindingScope, folderPath string, recursive bool) bool {
	bs := normalizeScopePath(bindingScope)
	fp := normalizeScopePath(folderPath)
	if bs == "/" {
		return recursive || fp == "/"
	}
	if fp == bs {
		return true
	}
	if recursive && strings.HasPrefix(fp, bs+"/") {
		return true
	}
	return false
}

// resolveScopeHostDirect resolves a scope path like "/public/memes" directly
// against configured host mounts without requiring a user session (for system seeding/uploads).
func (s *Service) resolveScopeHostDirect(scopePath string) (*hostMount, string, bool) {
	if s.hostMounts == nil {
		return nil, "", false
	}
	p := strings.TrimPrefix(normalizeScopePath(scopePath), "/")
	if p == "" {
		return nil, "", false
	}
	parts := strings.SplitN(p, "/", 2)
	mountName := strings.ToLower(parts[0])
	rel := ""
	if len(parts) == 2 {
		rel = strings.Trim(parts[1], "/")
	}
	s.hostMounts.mu.RLock()
	m := s.hostMounts.mounts[mountName]
	s.hostMounts.mu.RUnlock()
	if m == nil {
		return nil, "", false
	}
	return m, rel, true
}

// ResolveScopePath resolves a canonical Drive folder path (managed OR host-mounted)
// into a live ScopeTarget for actor a.
func (s *Service) ResolveScopePath(ctx context.Context, a Actor, scopePath string) (*ScopeTarget, error) {
	norm := normalizeScopePath(scopePath)
	if norm == "/" {
		rid, err := s.RootID(ctx)
		if err != nil {
			return nil, err
		}
		return &ScopeTarget{NodeID: rid, Name: "Drive", ScopePath: "/"}, nil
	}
	// Try host mounts first for fast, reliable resolution of nested host paths
	if m, rel, ok := s.resolveScopeHostDirect(norm); ok {
		abs, err := m.absPath(rel)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(abs)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, ErrNotFound
			}
			return nil, err
		}
		if !st.IsDir() {
			return nil, errf(ErrInvalid, "scope path must be a folder")
		}
		if a.User != nil {
			if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
				return nil, err
			}
		}
		var nid uuid.UUID
		if rel == "" {
			nid = m.AnchorID
		} else {
			nid = hostEntryID(m.Name, rel)
			s.registerHostEntries(ctx, m.Name, []string{rel})
		}
		return &ScopeTarget{
			NodeID:      nid,
			Name:        folderNameFromPath(norm),
			ScopePath:   norm,
			IsHostMount: true,
			Mount:       m,
			RelPath:     rel,
			AbsPath:     abs,
		}, nil
	}
	// Fallback to managed Drive nodes via Resolve
	n, rest, err := s.Resolve(ctx, a, "", norm)
	if err != nil {
		return nil, err
	}
	if len(rest) > 0 || n == nil {
		return nil, ErrNotFound
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "scope path must be a folder")
	}
	return &ScopeTarget{
		NodeID:    n.ID,
		Name:      n.Name,
		ScopePath: norm,
	}, nil
}

// NodeScopePath computes the canonical Drive path (e.g. "/public/memes") for any folder or file nodeID.
func (s *Service) NodeScopePath(ctx context.Context, a Actor, nodeID uuid.UUID) (string, error) {
	if rid, err := s.RootID(ctx); err == nil && nodeID == rid {
		return "/", nil
	}
	if m, rel, ok := s.resolveHostNode(ctx, nodeID); ok {
		if rel == "" {
			return "/" + m.Name, nil
		}
		return "/" + m.Name + "/" + rel, nil
	}
	n, err := s.loadNode(ctx, s.DB, a, nodeID, false)
	if err != nil {
		return "", err
	}
	crumbs, err := s.path(ctx, a, nodeID)
	if err != nil {
		return "/" + n.Name, nil
	}
	segs := make([]string, 0, len(crumbs)+1)
	for _, seg := range crumbs {
		if seg.Name != "" && seg.Name != "Drive" && seg.Name != "…" {
			segs = append(segs, seg.Name)
		}
	}
	if n.ParentID != nil && n.Name != "" {
		segs = append(segs, n.Name)
	}
	return "/" + strings.Join(segs, "/"), nil
}

// ListPlugins returns all installed plugins.
func (s *Service) ListPlugins(ctx context.Context) ([]PluginDef, error) {
	if err := s.EnsurePlugins(ctx); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT
		id, name, description, icon, version, author, builtin, runtime,
		required_caps_json, script, webhook_url, ui_actions_json, routes_json,
		mcp_tools_json, event_subs_json, enabled, created_at, updated_at
		FROM plugins ORDER BY builtin DESC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PluginDef{}
	for rows.Next() {
		var p PluginDef
		var builtinInt, enabledInt int
		var reqJ, uiJ, rtJ, mcpJ, evJ string
		if err := rows.Scan(
			&p.ID, &p.Name, &p.Description, &p.Icon, &p.Version, &p.Author, &builtinInt, &p.Runtime,
			&reqJ, &p.Script, &p.WebhookURL, &uiJ, &rtJ, &mcpJ, &evJ, &enabledInt, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Builtin = builtinInt != 0
		p.Enabled = enabledInt != 0
		_ = json.Unmarshal([]byte(reqJ), &p.RequiredCaps)
		_ = json.Unmarshal([]byte(uiJ), &p.UIActions)
		_ = json.Unmarshal([]byte(rtJ), &p.Routes)
		_ = json.Unmarshal([]byte(mcpJ), &p.MCPTools)
		_ = json.Unmarshal([]byte(evJ), &p.EventSubscriptions)
		p.RequiredCaps = pluginNonNil(p.RequiredCaps)
		p.UIActions = pluginNonNil(p.UIActions)
		p.Routes = pluginNonNil(p.Routes)
		p.MCPTools = pluginNonNil(p.MCPTools)
		p.EventSubscriptions = pluginNonNil(p.EventSubscriptions)
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpsertPlugin registers or updates a custom plugin manifest (admin only).
func (s *Service) UpsertPlugin(ctx context.Context, a Actor, p PluginDef) (*PluginDef, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if err := s.EnsurePlugins(ctx); err != nil {
		return nil, err
	}
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	if p.ID == "" {
		p.ID = "custom." + slugify(p.Name)
	}
	if p.Name == "" {
		return nil, errf(ErrInvalid, "plugin name is required")
	}
	if p.Icon == "" {
		p.Icon = "sparkles"
	}
	if p.Version == "" {
		p.Version = "1.0.0"
	}
	if p.Author == "" && a.User != nil {
		p.Author = a.User.Name
	}
	if p.Runtime == "" {
		p.Runtime = "worker"
	}
	if p.Runtime != "worker" && p.Runtime != "webhook" {
		return nil, errf(ErrInvalid, "runtime must be 'worker' or 'webhook'")
	}
	if p.Runtime == "worker" && len(p.RequiredCaps) == 0 {
		p.RequiredCaps = []string{"psychoscript.v1"}
	}
	for i := range p.Routes {
		rt := &p.Routes[i]
		rt.Kind = strings.ToLower(strings.TrimSpace(rt.Kind))
		if rt.Kind != "api" && rt.Kind != "web" {
			return nil, errf(ErrInvalid, "a route's kind must be 'api' or 'web'")
		}
		// A route that runs an action changes the drive, so it is a POST
		// (which the CSRF check covers); only the read-only built-ins
		// answer GET.
		want := http.MethodPost
		if PluginRouteReads(rt.ActionID) {
			want = http.MethodGet
		}
		rt.Method = strings.ToUpper(strings.TrimSpace(rt.Method))
		if rt.Method == "" {
			rt.Method = want
		}
		if rt.Method != want {
			return nil, errf(ErrInvalid, fmt.Sprintf("route %q must use %s: %s", rt.Path, want, pluginRouteMethodWhy(rt.ActionID)))
		}
	}
	p.Enabled = true
	if err := s.upsertPluginRow(ctx, p); err != nil {
		return nil, err
	}
	return &p, nil
}

// DeletePlugin removes a non-builtin plugin and its bindings.
func (s *Service) DeletePlugin(ctx context.Context, a Actor, id string) error {
	if err := requireAdmin(a); err != nil {
		return err
	}
	if err := s.EnsurePlugins(ctx); err != nil {
		return err
	}
	var builtinInt int
	if err := s.DB.QueryRow(ctx, `SELECT builtin FROM plugins WHERE id = $1`, id).Scan(&builtinInt); err != nil {
		return ErrNotFound
	}
	if builtinInt != 0 {
		return errf(ErrInvalid, "built-in plugins cannot be deleted")
	}
	_, _ = s.DB.Exec(ctx, `DELETE FROM plugin_bindings WHERE plugin_id = $1`, id)
	_, err := s.DB.Exec(ctx, `DELETE FROM plugins WHERE id = $1`, id)
	return err
}

// PluginRouteReads says whether a plugin route's action only reads (the
// status document, the web form): such a route answers GET, every other
// route runs an action and must be a POST.
func PluginRouteReads(actionID string) bool {
	return actionID == "_status" || actionID == "_web_form"
}

func pluginRouteMethodWhy(actionID string) string {
	if PluginRouteReads(actionID) {
		return "it only reads"
	}
	return "it runs an action, which changes the drive"
}

// pluginSeesAll: admins, and the drive itself (no user, as for events),
// see every binding with its config as stored and every run.
func pluginSeesAll(a Actor) bool {
	return a.User == nil || a.User.IsAdmin()
}

// pluginSecretKey matches config keys whose values are kept from anyone but
// admins (cookie files, tokens, passwords, keys).
var pluginSecretKey = regexp.MustCompile(`(?i)secret|token|passw|key|cookie|auth|credential|private|session`)

// PluginConfigHidden replaces a hidden config value for non-admins.
const PluginConfigHidden = "[hidden]"

func redactPluginConfig(cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		if pluginSecretKey.MatchString(k) {
			v = PluginConfigHidden
		}
		out[k] = v
	}
	return out
}

// ListPluginBindings lists the plugin bindings with resolved scope
// metadata. Admins see every binding with its config; anyone else sees only
// the bindings whose scope folder they can open, with secret-looking config
// values hidden.
func (s *Service) ListPluginBindings(ctx context.Context, a Actor) ([]PluginBinding, error) {
	all, err := s.listPluginBindings(ctx, a)
	if err != nil || pluginSeesAll(a) {
		return all, err
	}
	out := []PluginBinding{}
	for _, b := range all {
		if !b.ScopeValid {
			continue
		}
		b.Config = redactPluginConfig(b.Config)
		out = append(out, b)
	}
	return out, nil
}

// listPluginBindings is every binding, config as stored; ScopeValid says
// whether a can open the scope folder.
func (s *Service) listPluginBindings(ctx context.Context, a Actor) ([]PluginBinding, error) {
	if err := s.EnsurePlugins(ctx); err != nil {
		return nil, err
	}
	plugins, err := s.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]PluginDef, len(plugins))
	for _, p := range plugins {
		byID[p.ID] = p
	}
	rows, err := s.DB.Query(ctx, `SELECT
		id, plugin_id, scope_path, recursive, label, config_json, enabled, created_by, created_at, updated_at
		FROM plugin_bindings ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PluginBinding{}
	for rows.Next() {
		var b PluginBinding
		var recInt, enInt int
		var cfgJ string
		if err := rows.Scan(
			&b.ID, &b.PluginID, &b.ScopePath, &recInt, &b.Label, &cfgJ, &enInt, &b.CreatedBy, &b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			return nil, err
		}
		b.Recursive = recInt != 0
		b.Enabled = enInt != 0
		b.ScopePath = normalizeScopePath(b.ScopePath)
		b.FolderName = folderNameFromPath(b.ScopePath)
		_ = json.Unmarshal([]byte(cfgJ), &b.Config)
		if b.Config == nil {
			b.Config = map[string]any{}
		}
		if p, ok := byID[b.PluginID]; ok {
			b.PluginName = p.Name
			b.PluginIcon = p.Icon
			for _, mt := range p.MCPTools {
				b.MCPToolNames = append(b.MCPToolNames, expandPluginTemplate(mt.NameTemplate, b))
			}
		}
		b.RESTBase = "/api/v1/p/" + b.ID
		b.WebBase = "/p/" + b.ID
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// Resolve scope paths AFTER closing rows so SQLite single-connection pools never deadlock.
	for i := range out {
		if target, err := s.ResolveScopePath(ctx, a, out[i].ScopePath); err == nil && target != nil {
			out[i].TargetNodeID = target.NodeID.String()
			out[i].ScopeValid = true
		}
	}
	return out, nil
}

type CreateBindingIn struct {
	ID        string         `json:"id"`
	PluginID  string         `json:"plugin_id"`
	ScopePath string         `json:"scope_path"`
	Recursive bool           `json:"recursive"`
	Label     string         `json:"label"`
	Config    map[string]any `json:"config"`
	Enabled   *bool          `json:"enabled"`
}

// CreatePluginBinding binds a plugin to a folder scope path.
func (s *Service) CreatePluginBinding(ctx context.Context, a Actor, in CreateBindingIn) (*PluginBinding, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if err := s.EnsurePlugins(ctx); err != nil {
		return nil, err
	}
	in.PluginID = strings.TrimSpace(in.PluginID)
	if in.PluginID == "" {
		return nil, errf(ErrInvalid, "plugin_id is required")
	}
	var pName string
	if err := s.DB.QueryRow(ctx, `SELECT name FROM plugins WHERE id = $1`, in.PluginID).Scan(&pName); err != nil {
		return nil, errf(ErrNotFound, fmt.Sprintf("plugin not found: %s", in.PluginID))
	}
	scopePath := normalizeScopePath(in.ScopePath)
	target, err := s.ResolveScopePath(ctx, a, scopePath)
	if err != nil {
		return nil, errf(ErrInvalid, fmt.Sprintf("scope_path %q could not be resolved to an existing folder: %v", scopePath, err))
	}
	id := slugify(in.ID)
	if strings.TrimSpace(in.ID) == "" {
		shortPlugin := in.PluginID
		if idx := strings.LastIndex(shortPlugin, "."); idx >= 0 {
			shortPlugin = shortPlugin[idx+1:]
		}
		id = slugify(target.Name + "-" + shortPlugin)
	}
	baseID := id
	for n := 2; n <= 50; n++ {
		var exists string
		if err := s.DB.QueryRow(ctx, `SELECT id FROM plugin_bindings WHERE id = $1`, id).Scan(&exists); err != nil || exists == "" {
			break
		}
		id = fmt.Sprintf("%s-%d", baseID, n)
	}
	cfg := in.Config
	if cfg == nil {
		cfg = map[string]any{}
	}
	cfgB, _ := json.Marshal(cfg)
	recInt := 0
	if in.Recursive {
		recInt = 1
	}
	enInt := 1
	if in.Enabled != nil && !*in.Enabled {
		enInt = 0
	}
	createdBy := ""
	if a.User != nil {
		createdBy = a.User.ID.String()
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.DB.Exec(ctx, `INSERT INTO plugin_bindings (
		id, plugin_id, scope_path, recursive, label, config_json, enabled, created_by, created_at, updated_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		id, in.PluginID, scopePath, recInt, strings.TrimSpace(in.Label), string(cfgB), enInt, createdBy, now, now,
	)
	if err != nil {
		return nil, err
	}
	bindings, err := s.ListPluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	for i := range bindings {
		if bindings[i].ID == id {
			return &bindings[i], nil
		}
	}
	return nil, ErrNotFound
}

type UpdateBindingIn struct {
	ScopePath *string        `json:"scope_path"`
	Recursive *bool          `json:"recursive"`
	Label     *string        `json:"label"`
	Config    map[string]any `json:"config"`
	Enabled   *bool          `json:"enabled"`
}

// UpdatePluginBinding modifies a binding's scope, label, config, or enabled flag.
func (s *Service) UpdatePluginBinding(ctx context.Context, a Actor, id string, in UpdateBindingIn) (*PluginBinding, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if err := s.EnsurePlugins(ctx); err != nil {
		return nil, err
	}
	var curScope, curLabel, curCfg string
	var curRec, curEn int
	if err := s.DB.QueryRow(ctx, `SELECT scope_path, recursive, label, config_json, enabled FROM plugin_bindings WHERE id = $1`, id).
		Scan(&curScope, &curRec, &curLabel, &curCfg, &curEn); err != nil {
		return nil, ErrNotFound
	}
	if in.ScopePath != nil {
		ns := normalizeScopePath(*in.ScopePath)
		if _, err := s.ResolveScopePath(ctx, a, ns); err != nil {
			return nil, errf(ErrInvalid, fmt.Sprintf("scope_path %q could not be resolved: %v", ns, err))
		}
		curScope = ns
	}
	if in.Recursive != nil {
		if *in.Recursive {
			curRec = 1
		} else {
			curRec = 0
		}
	}
	if in.Label != nil {
		curLabel = strings.TrimSpace(*in.Label)
	}
	if in.Config != nil {
		b, _ := json.Marshal(in.Config)
		curCfg = string(b)
	}
	if in.Enabled != nil {
		if *in.Enabled {
			curEn = 1
		} else {
			curEn = 0
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.DB.Exec(ctx, `UPDATE plugin_bindings SET scope_path=$1, recursive=$2, label=$3, config_json=$4, enabled=$5, updated_at=$6 WHERE id=$7`,
		curScope, curRec, curLabel, curCfg, curEn, now, id); err != nil {
		return nil, err
	}
	bindings, err := s.ListPluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	for i := range bindings {
		if bindings[i].ID == id {
			return &bindings[i], nil
		}
	}
	return nil, ErrNotFound
}

// DeletePluginBinding removes a plugin binding.
func (s *Service) DeletePluginBinding(ctx context.Context, a Actor, id string) error {
	if err := requireAdmin(a); err != nil {
		return err
	}
	if err := s.EnsurePlugins(ctx); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, `DELETE FROM plugin_bindings WHERE id = $1`, id)
	return err
}

func buildScopedActions(p PluginDef, b PluginBinding) []ScopedPluginAction {
	out := make([]ScopedPluginAction, 0, len(p.UIActions))
	mcpByAction := map[string]string{}
	for _, mt := range p.MCPTools {
		mcpByAction[mt.ActionID] = expandPluginTemplate(mt.NameTemplate, b)
	}
	for _, act := range p.UIActions {
		cmdK := act.CmdKTemplate
		if cmdK == "" {
			cmdK = act.Label + " ({{folder_name}})"
		}
		cmdKTitle := expandPluginTemplate(cmdK, b)
		if b.Label != "" && len(p.UIActions) == 1 {
			cmdKTitle = b.Label
		}
		iconName := act.Icon
		if iconName == "" {
			iconName = p.Icon
		}
		submitLabel := act.SubmitLabel
		if submitLabel == "" {
			submitLabel = act.Label
		}
		placement := act.Placement
		if placement == "" {
			placement = "toolbar"
		}
		out = append(out, ScopedPluginAction{
			BindingID:    b.ID,
			PluginID:     p.ID,
			PluginName:   p.Name,
			ActionID:     act.ID,
			Label:        act.Label,
			CmdKTitle:    cmdKTitle,
			Description:  expandPluginTemplate(act.Description, b),
			Icon:         iconName,
			Placement:    placement,
			SubmitLabel:  submitLabel,
			ScopePath:    b.ScopePath,
			FolderName:   b.FolderName,
			TargetNodeID: b.TargetNodeID,
			Fields:       pluginNonNil(act.Fields),
			RESTEndpoint: fmt.Sprintf("/api/v1/plugins/%s/actions/%s", b.ID, act.ID),
			MCPToolName:  mcpByAction[act.ID],
		})
	}
	return out
}

// pluginRunnable says whether a may run b's actions: a person needs the
// right to add files to its scope folder (see InvokePluginAction).
func (s *Service) pluginRunnable(ctx context.Context, a Actor, b PluginBinding) bool {
	if a.User == nil {
		return true
	}
	t, err := s.ResolveScopePath(ctx, a, b.ScopePath)
	return err == nil && s.requirePluginWrite(ctx, a, t) == nil
}

// AllPluginQuickActions returns all enabled Cmd+K quick actions across all bindings
// whose target folder the actor may add files to.
func (s *Service) AllPluginQuickActions(ctx context.Context, a Actor) ([]ScopedPluginAction, error) {
	plugins, err := s.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := s.ListPluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	pMap := make(map[string]PluginDef, len(plugins))
	for _, p := range plugins {
		pMap[p.ID] = p
	}
	out := []ScopedPluginAction{}
	for _, b := range bindings {
		if !b.Enabled || !b.ScopeValid || !s.pluginRunnable(ctx, a, b) {
			continue
		}
		p, ok := pMap[b.PluginID]
		if !ok || !p.Enabled {
			continue
		}
		out = append(out, buildScopedActions(p, b)...)
	}
	return out, nil
}

// NodePluginActions returns ONLY the scoped UI actions that match the given folder nodeID.
func (s *Service) NodePluginActions(ctx context.Context, a Actor, nodeID uuid.UUID) ([]ScopedPluginAction, error) {
	folderPath, err := s.NodeScopePath(ctx, a, nodeID)
	if err != nil {
		return []ScopedPluginAction{}, nil
	}
	plugins, err := s.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := s.ListPluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	pMap := make(map[string]PluginDef, len(plugins))
	for _, p := range plugins {
		pMap[p.ID] = p
	}
	out := []ScopedPluginAction{}
	for _, b := range bindings {
		if !b.Enabled || !b.ScopeValid || !s.pluginRunnable(ctx, a, b) {
			continue
		}
		p, ok := pMap[b.PluginID]
		if !ok || !p.Enabled {
			continue
		}
		if ScopeMatches(b.ScopePath, folderPath, b.Recursive) {
			out = append(out, buildScopedActions(p, b)...)
		}
	}
	return out, nil
}

// ListPluginMCPTools returns all concrete MCP tools registered by enabled bindings.
func (s *Service) ListPluginMCPTools(ctx context.Context, a Actor) ([]ResolvedMCPPluginTool, error) {
	plugins, err := s.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := s.ListPluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	pMap := make(map[string]PluginDef, len(plugins))
	for _, p := range plugins {
		pMap[p.ID] = p
	}
	out := []ResolvedMCPPluginTool{}
	for _, b := range bindings {
		if !b.Enabled || !b.ScopeValid || !s.pluginRunnable(ctx, a, b) {
			continue
		}
		p, ok := pMap[b.PluginID]
		if !ok || !p.Enabled {
			continue
		}
		for _, mt := range p.MCPTools {
			schema := mt.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			out = append(out, ResolvedMCPPluginTool{
				Name:        expandPluginTemplate(mt.NameTemplate, b),
				Description: expandPluginTemplate(mt.DescriptionTemplate, b),
				BindingID:   b.ID,
				PluginID:    p.ID,
				ActionID:    mt.ActionID,
				ScopePath:   b.ScopePath,
				InputSchema: schema,
			})
		}
	}
	return out, nil
}

// PluginsOverview returns the complete plugin state for Settings -> Plugins & Cmd+K.
func (s *Service) PluginsOverview(ctx context.Context, a Actor) (*PluginsOverview, error) {
	plugins, err := s.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := s.ListPluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	quick, err := s.AllPluginQuickActions(ctx, a)
	if err != nil {
		return nil, err
	}
	runs, err := s.PluginRunsFor(ctx, a, "", 30)
	if err != nil {
		return nil, err
	}
	events := s.plugins().listRecentEvents()
	if !pluginSeesAll(a) {
		visible := map[string]bool{}
		for _, b := range bindings {
			visible[b.ID] = true
		}
		kept := []PluginEventRecord{}
		for _, ev := range events {
			if visible[ev.BindingID] {
				kept = append(kept, ev)
			}
		}
		events = kept
		// A webhook URL can carry its own credential.
		for i := range plugins {
			plugins[i].WebhookURL = ""
		}
	}
	return &PluginsOverview{
		Plugins:      plugins,
		Bindings:     bindings,
		QuickActions: quick,
		Runs:         runs,
		RecentEvents: events,
	}, nil
}

// GetPluginBindingAndDef resolves one binding a can see (as
// ListPluginBindings shows it) and its plugin definition.
func (s *Service) GetPluginBindingAndDef(ctx context.Context, a Actor, bindingID string) (*PluginBinding, *PluginDef, error) {
	return s.pluginBindingAndDef(ctx, a, bindingID, false)
}

// pluginBindingAndDef is GetPluginBindingAndDef; raw keeps the config as
// stored (for running the binding, never for showing it).
func (s *Service) pluginBindingAndDef(ctx context.Context, a Actor, bindingID string, raw bool) (*PluginBinding, *PluginDef, error) {
	var bindings []PluginBinding
	var err error
	if raw {
		bindings, err = s.listPluginBindings(ctx, a)
	} else {
		bindings, err = s.ListPluginBindings(ctx, a)
	}
	if err != nil {
		return nil, nil, err
	}
	var found *PluginBinding
	for i := range bindings {
		if bindings[i].ID == bindingID && (pluginSeesAll(a) || bindings[i].ScopeValid) {
			b := bindings[i]
			found = &b
			break
		}
	}
	if found == nil {
		return nil, nil, errf(ErrNotFound, fmt.Sprintf("plugin binding not found: %s", bindingID))
	}
	plugins, err := s.ListPlugins(ctx)
	if err != nil {
		return nil, nil, err
	}
	for i := range plugins {
		if plugins[i].ID == found.PluginID {
			p := plugins[i]
			return found, &p, nil
		}
	}
	return nil, nil, errf(ErrNotFound, fmt.Sprintf("plugin not found: %s", found.PluginID))
}

// InvokePluginAction executes an action on a bound plugin (via Worker Mesh or Webhook),
// optionally waiting up to waitMax for completion.
func (s *Service) InvokePluginAction(ctx context.Context, a Actor, bindingID, actionID, trigger string, input map[string]any, waitMax time.Duration) (*PluginRun, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	if a.Scope != nil && a.Scope.ReadOnly {
		return nil, errf(ErrForbidden, "this token is read-only")
	}
	if err := s.EnsurePlugins(ctx); err != nil {
		return nil, err
	}
	binding, plugin, err := s.pluginBindingAndDef(ctx, a, bindingID, true)
	if err != nil {
		return nil, err
	}
	if !binding.Enabled || !plugin.Enabled {
		return nil, errf(ErrInvalid, "plugin or binding is disabled")
	}
	target, err := s.ResolveScopePath(ctx, a, binding.ScopePath)
	if err != nil {
		return nil, errf(ErrInvalid, fmt.Sprintf("binding scope %q is unavailable: %v", binding.ScopePath, err))
	}
	// Every run may write into the scope folder (it is handed an upload
	// URL that saves as the caller), so it needs the right to add files
	// there, as an upload does.
	if err := s.requirePluginWrite(ctx, a, target); err != nil {
		return nil, err
	}
	if input == nil {
		input = map[string]any{}
	}
	if trigger == "" {
		trigger = "rest"
	}

	for _, act := range plugin.UIActions {
		if act.ID == actionID {
			for _, f := range act.Fields {
				if f.Required {
					v, ok := input[f.Name]
					if !ok || strings.TrimSpace(fmt.Sprint(v)) == "" {
						return nil, errf(ErrInvalid, fmt.Sprintf("field %q is required", f.Name))
					}
				}
			}
			break
		}
	}

	runID := newID().String()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	inB, _ := json.Marshal(input)
	actorID := ""
	if a.User != nil {
		actorID = a.User.ID.String()
	}

	initName := derivePluginRunDisplayName(actionID, input)
	_, err = s.DB.Exec(ctx, `INSERT INTO plugin_runs (
		id, binding_id, plugin_id, action_id, trigger, scope_path, target_node_id,
		actor_id, status, progress, stage, display_name, input_json, created_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'queued',3,'Starting…',$9,$10,$11)`,
		runID, binding.ID, plugin.ID, actionID, trigger, binding.ScopePath, target.NodeID.String(),
		actorID, initName, string(inB), now,
	)
	if err != nil {
		return nil, err
	}

	s.emitNow(ctx, a, EventIn{
		Type:   "plugin.action.started",
		NodeID: &target.NodeID,
		Data: map[string]any{
			"run_id":     runID,
			"binding_id": binding.ID,
			"plugin_id":  plugin.ID,
			"action_id":  actionID,
			"scope_path": binding.ScopePath,
			"trigger":    trigger,
		},
	})

	var waitCh chan *PluginRun
	if waitMax > 0 {
		waitCh = s.plugins().addWaiter(runID)
		defer s.plugins().removeWaiter(runID, waitCh)
	}

	switch plugin.Runtime {
	case "webhook":
		go s.executeWebhookPluginRun(runID, *binding, *plugin, actionID, target, input, a)
	default:
		params := map[string]any{}
		for k, v := range input {
			params[k] = v
		}
		params["_action"] = actionID
		params["_binding_id"] = binding.ID
		params["_scope_path"] = binding.ScopePath
		params["_folder_name"] = target.Name
		params["_config"] = binding.Config

		reqCaps := append([]string{}, plugin.RequiredCaps...)
		if len(reqCaps) == 0 {
			reqCaps = []string{"psychoscript.v1"}
		}
		jobID, err := s.enqueueWorkerJob(ctx, enqueueJobIn{
			Kind:         "plugin",
			ExtensionID:  plugin.ID,
			Op:           binding.ID + ":" + actionID,
			NodeID:       target.NodeID.String(),
			FileName:     fmt.Sprintf("%s (%s)", binding.ID, actionID),
			OutputKey:    "plugin-run:" + runID,
			RequiredCaps: reqCaps,
			Priority:     100,
			Params:       params,
			Script:       plugin.Script,
		})
		if err != nil {
			s.markPluginRunFailed(context.Background(), runID, err.Error(), nil)
			return nil, err
		}
		_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET worker_job_id = $1, status = 'running' WHERE id = $2`, jobID, runID)
	}

	if waitMax > 0 && waitCh != nil {
		t := time.NewTimer(waitMax)
		defer t.Stop()
		select {
		case done := <-waitCh:
			if done != nil {
				return done, nil
			}
		case <-t.C:
		case <-ctx.Done():
		}
	}
	return s.GetPluginRun(ctx, runID)
}

func (s *Service) executeWebhookPluginRun(runID string, b PluginBinding, p PluginDef, actionID string, target *ScopeTarget, input map[string]any, a Actor) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t0 := time.Now()
	_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET status = 'running' WHERE id = $1`, runID)
	if strings.TrimSpace(p.WebhookURL) == "" {
		s.markPluginRunFailed(ctx, runID, "webhook_url is not configured", nil)
		return
	}
	uploadURL, err := s.pluginUploadURL(ctx, runID)
	if err != nil {
		s.markPluginRunFailed(ctx, runID, err.Error(), nil)
		return
	}
	payload := map[string]any{
		"run_id":         runID,
		"binding_id":     b.ID,
		"plugin_id":      p.ID,
		"action_id":      actionID,
		"scope_path":     b.ScopePath,
		"target_node_id": target.NodeID.String(),
		"config":         b.Config,
		"input":          input,
		"upload_url":     uploadURL,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.WebhookURL, bytes.NewReader(body))
	if err != nil {
		s.markPluginRunFailed(ctx, runID, err.Error(), nil)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Pock-Plugin-Signature", s.pluginWebhookSignature(runID))
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		s.markPluginRunFailed(ctx, runID, err.Error(), nil)
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		s.markPluginRunFailed(ctx, runID, fmt.Sprintf("webhook HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw))), nil)
		return
	}
	res := map[string]any{"http_status": resp.StatusCode}
	_ = json.Unmarshal(raw, &res)
	s.markPluginRunDone(ctx, runID, res, []string{"webhook responded HTTP " + fmt.Sprint(resp.StatusCode)}, time.Since(t0).Milliseconds())
}

// pluginWebhookSignature is a webhook payload's X-Pock-Plugin-Signature:
// HMAC-SHA256 of "plugin-webhook:<run id>" under the drive's secret. It is
// not an upload credential.
func (s *Service) pluginWebhookSignature(runID string) string {
	mac := hmac.New(sha256.New, s.Secret)
	mac.Write([]byte("plugin-webhook:" + runID))
	return hex.EncodeToString(mac.Sum(nil))
}

// PluginUploadMax is the largest file one plugin upload may write. Quotas
// apply on top.
var PluginUploadMax int64 = 16 << 30

// pluginUploadTTL is how long a plugin upload URL lasts at most. It is dead
// sooner once its run has finished or once it has written its file.
const pluginUploadTTL = 6 * time.Hour

func pluginUploadMAC(secret []byte, runID, actorID string, exp int64) string {
	mac := hmac.New(sha256.New, secret)
	fmt.Fprintf(mac, "plugin-upload:v2\n%s\n%s\n%d", runID, actorID, exp)
	return hex.EncodeToString(mac.Sum(nil))
}

// pluginUploadURL is where a plugin run's worker job or webhook writes its
// file: the token names the run, the person who started it and when it
// expires, signed with the drive's secret.
func (s *Service) pluginUploadURL(ctx context.Context, runID string) (string, error) {
	var actorID string
	if err := s.DB.QueryRow(ctx, `SELECT actor_id FROM plugin_runs WHERE id = $1`, runID).Scan(&actorID); err != nil {
		return "", ErrNotFound
	}
	exp := time.Now().Add(pluginUploadTTL).Unix()
	tok := strconv.FormatInt(exp, 10) + "." + pluginUploadMAC(s.Secret, runID, actorID, exp)
	return strings.TrimRight(s.PublicURL, "/") + "/api/worker/v1/plugin-uploads/" + runID + "?token=" + tok, nil
}

func (s *Service) checkPluginUploadToken(run *PluginRun, tok string) error {
	expS, sig, ok := strings.Cut(tok, ".")
	exp, err := strconv.ParseInt(expS, 10, 64)
	if !ok || err != nil || run.ActorID == "" ||
		!hmac.Equal([]byte(sig), []byte(pluginUploadMAC(s.Secret, run.ID, run.ActorID, exp))) {
		return ErrUnauthorized
	}
	if time.Now().Unix() >= exp {
		return errf(ErrGone, "this plugin upload URL has expired")
	}
	return nil
}

func errPluginUploadTooLarge() error {
	return errf(ErrRequestTooLarge, fmt.Sprintf("a plugin upload can be at most %s", humanBytes(PluginUploadMax)))
}

// pluginUploadReader fails once more than left bytes come through.
type pluginUploadReader struct {
	r    io.Reader
	left int64
}

func (c *pluginUploadReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			return 0, errPluginUploadTooLarge()
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// requirePluginWrite refuses running a plugin into a folder a may not add
// files to, exactly as an upload there would be refused.
func (s *Service) requirePluginWrite(ctx context.Context, a Actor, t *ScopeTarget) error {
	if t.IsHostMount {
		anchor, err := s.hostAnchorAccess(ctx, a, t.Mount)
		if err != nil {
			return err
		}
		if !anchor.Can.Upload || t.Mount.ReadOnly {
			return Forbidden(a)
		}
		return nil
	}
	n, err := s.require(ctx, s.DB, a, t.NodeID, func(c Can) bool { return c.Upload })
	if err != nil {
		return err
	}
	if !n.OwnCan(a).Upload {
		return Forbidden(a)
	}
	return nil
}

// IngestPluginUpload receives the file a plugin run's worker job or webhook
// produced and saves it into the run's scope folder (host mount or managed
// folder) as the person who started the run: their permission, the seal,
// quotas and the size limit apply as to any upload of theirs, after allow
// (central access control) still lets them in. The token is the run's
// upload URL token; it works once, only while the run is unfinished, and
// expires. size is the body's length, or -1 when unknown.
func (s *Service) IngestPluginUpload(ctx context.Context, runID, token, rawFilename, mimeType string, size int64, r io.Reader, allow func(context.Context, *User) error) (map[string]any, error) {
	run, err := s.GetPluginRun(ctx, runID)
	if err != nil {
		return nil, ErrUnauthorized
	}
	if err := s.checkPluginUploadToken(run, token); err != nil {
		return nil, err
	}
	if run.Status != "queued" && run.Status != "running" {
		return nil, errf(ErrGone, "the plugin run has finished; its upload URL no longer works")
	}
	if size > PluginUploadMax {
		return nil, errPluginUploadTooLarge()
	}
	uid, err := uuid.Parse(run.ActorID)
	if err != nil {
		return nil, ErrUnauthorized
	}
	u, err := s.UserByID(ctx, uid)
	if err != nil || u.DisabledAt != nil {
		return nil, ErrUnauthorized
	}
	if allow != nil {
		if err := allow(ctx, u); err != nil {
			return nil, err
		}
	}
	a := Actor{User: u, Channel: "plugin"}
	tag, err := s.DB.Exec(ctx, `UPDATE plugin_runs SET upload_used = 1 WHERE id = $1 AND upload_used = 0 AND status IN ('queued', 'running')`, runID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errf(ErrGone, "this plugin upload URL has already been used")
	}
	out, err := s.ingestPluginUpload(ctx, a, run, rawFilename, mimeType, size, &pluginUploadReader{r: r, left: PluginUploadMax})
	if err != nil {
		// Nothing was saved: the worker may try again while the URL lasts.
		_, _ = s.DB.Exec(context.WithoutCancel(ctx), `UPDATE plugin_runs SET upload_used = 0 WHERE id = $1`, runID)
	}
	return out, err
}

func (s *Service) ingestPluginUpload(ctx context.Context, a Actor, run *PluginRun, rawFilename, mimeType string, size int64, r io.Reader) (map[string]any, error) {
	runID := run.ID
	filename := filepath.Base(strings.TrimSpace(rawFilename))
	if filename == "" || filename == "." || filename == "/" {
		filename = "download_" + runID[:8] + ".mp4"
	}
	filename = strings.Map(func(c rune) rune {
		if c == '/' || c == '\\' || c == 0 {
			return '_'
		}
		return c
	}, filename)
	if mimeType == "" {
		mimeType = detectHostMime(filename, false)
	}

	if m, rel, ok := s.resolveScopeHostDirect(run.ScopePath); ok {
		anchor, err := s.hostAnchorAccess(ctx, a, m)
		if err != nil {
			return nil, err
		}
		if !anchor.Can.Upload || m.ReadOnly {
			return nil, Forbidden(a)
		}
		if _, err := ValidateName(filename); err != nil {
			return nil, err
		}
		if hostHiddenName(filename) {
			return nil, errf(ErrName, "reserved filename")
		}
		dirAbs, err := m.absPath(rel)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dirAbs, 0o755); err != nil {
			return nil, err
		}
		tmpF, err := os.CreateTemp("", "pock-plugin-*")
		if err != nil {
			return nil, err
		}
		tmpPath := tmpF.Name()
		nBytes, copyErr := io.Copy(tmpF, r)
		closeErr := tmpF.Close()
		if copyErr != nil {
			_ = os.Remove(tmpPath)
			return nil, copyErr
		}
		if closeErr != nil {
			_ = os.Remove(tmpPath)
			return nil, closeErr
		}

		finalName := filename
		finalAbs := filepath.Join(dirAbs, finalName)
		alreadyExisted := false
		if st, err := os.Stat(finalAbs); err == nil {
			if st.Size() == nBytes {
				alreadyExisted = true
				_ = os.Remove(tmpPath)
			} else {
				ext := filepath.Ext(finalName)
				stem := strings.TrimSuffix(finalName, ext)
				for i := 1; i <= 99; i++ {
					cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
					if _, err := os.Stat(filepath.Join(dirAbs, cand)); os.IsNotExist(err) {
						finalName = cand
						finalAbs = filepath.Join(dirAbs, cand)
						break
					}
				}
			}
		}
		if !alreadyExisted {
			if err := moveOrCopyFile(tmpPath, finalAbs); err != nil {
				_ = os.Remove(tmpPath)
				return nil, err
			}
		}

		childRel := finalName
		if rel != "" {
			childRel = rel + "/" + finalName
		}
		nodeID := hostEntryID(m.Name, childRel)
		_, _ = s.DB.Exec(ctx, `INSERT INTO host_mount_entries (id, mount_name, rel_path) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`,
			nodeID.String(), m.Name, childRel)
		s.registerHostEntries(ctx, m.Name, []string{childRel})

		if st, err := os.Stat(finalAbs); err == nil {
			_, _ = s.DB.Exec(ctx, `INSERT INTO host_mount_index (node_id, mount_name, rel_path, name, kind, mime, size, mtime_ns)
				VALUES ($1,$2,$3,$4,'file',$5,$6,$7)
				ON CONFLICT (node_id) DO UPDATE SET name=excluded.name, mime=excluded.mime, size=excluded.size, mtime_ns=excluded.mtime_ns`,
				nodeID.String(), m.Name, childRel, finalName, mimeType, st.Size(), st.ModTime().UnixNano())
			go func() {
				tctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				c := &Content{
					Key:  m.objectKey(childRel),
					Name: finalName,
					Mime: mimeType,
					Size: st.Size(),
					Tag:  hostETag(st),
				}
				_, _, _ = s.EnsureThumbnail(tctx, nodeID, c, 0)
			}()
		}

		_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET created_node_id = $1, created_filename = $2 WHERE id = $3`,
			nodeID.String(), finalName, runID)

		parentID, _ := uuid.Parse(run.TargetNodeID)
		if parentID == uuid.Nil {
			parentID = hostEntryID(m.Name, rel)
		}
		s.emitNow(ctx, a, EventIn{
			Type:   "file.created",
			NodeID: &parentID,
			Data: map[string]any{
				"node_id":         nodeID.String(),
				"name":            finalName,
				"size":            nBytes,
				"mime":            mimeType,
				"scope_path":      run.ScopePath,
				"plugin_id":       run.PluginID,
				"binding_id":      run.BindingID,
				"already_existed": alreadyExisted,
			},
		})

		return map[string]any{
			"node_id":         nodeID.String(),
			"filename":        finalName,
			"bytes":           nBytes,
			"scope_path":      run.ScopePath,
			"already_existed": alreadyExisted,
		}, nil
	}

	targetID, err := uuid.Parse(run.TargetNodeID)
	if err != nil {
		return nil, errf(ErrInvalid, "invalid target folder node_id")
	}
	if size < 0 {
		size = -1
	}
	// The same save as a WebDAV PUT by this person: their permission to add
	// files, the seal and quotas are checked, a name in use gets a free one.
	n, _, err := s.SaveStream(ctx, a, UploadIn{ParentID: targetID, Name: filename, Size: size, Mime: mimeType, Conflict: "rename"}, r)
	if err != nil {
		return nil, err
	}
	_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET created_node_id = $1, created_filename = $2 WHERE id = $3`,
		n.ID.String(), n.Name, runID)
	return map[string]any{
		"node_id":    n.ID.String(),
		"filename":   n.Name,
		"bytes":      n.Size,
		"scope_path": run.ScopePath,
	}, nil
}

func moveOrCopyFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}

func derivePluginRunDisplayName(actionID string, input map[string]any) string {
	if fn, ok := input["filename"].(string); ok && strings.TrimSpace(fn) != "" {
		return strings.TrimSpace(fn)
	}
	if rawURL, ok := input["url"].(string); ok && strings.TrimSpace(rawURL) != "" {
		u := strings.TrimSpace(rawURL)
		uClean := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
		uClean = strings.TrimPrefix(uClean, "www.")
		if idx := strings.IndexByte(uClean, '?'); idx >= 0 {
			uClean = uClean[:idx]
		}
		parts := strings.Split(strings.Trim(uClean, "/"), "/")
		host := parts[0]
		tail := ""
		if len(parts) > 1 {
			tail = parts[len(parts)-1]
		}
		if tail != "" && len(tail) <= 36 {
			return host + " · " + tail
		}
		if len(uClean) > 42 {
			return uClean[:42] + "…"
		}
		return uClean
	}
	return actionID
}

func (s *Service) onPluginWorkerJobProgress(ctx context.Context, jobID string, progress int, stage, displayName string) {
	if s.DB == nil || jobID == "" {
		return
	}
	if displayName != "" && stage != "" {
		_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET status='running', progress=$1, stage=$2, display_name=$3 WHERE worker_job_id=$4 AND status IN ('queued','running')`,
			progress, stage, displayName, jobID)
	} else if stage != "" {
		_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET status='running', progress=$1, stage=$2 WHERE worker_job_id=$3 AND status IN ('queued','running')`,
			progress, stage, jobID)
	} else {
		_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET status='running', progress=$1 WHERE worker_job_id=$2 AND status IN ('queued','running')`,
			progress, jobID)
	}
}

func (s *Service) onPluginWorkerJobDone(ctx context.Context, jobID string, result map[string]any, logs []string, runMs int64) {
	if s.DB == nil {
		return
	}
	var runID string
	if err := s.DB.QueryRow(ctx, `SELECT id FROM plugin_runs WHERE worker_job_id = $1 LIMIT 1`, jobID).Scan(&runID); err != nil || runID == "" {
		return
	}
	s.markPluginRunDone(ctx, runID, result, logs, runMs)
}

func (s *Service) onPluginWorkerJobFailed(ctx context.Context, jobID, errMsg string, logs []string) {
	if s.DB == nil {
		return
	}
	var runID string
	if err := s.DB.QueryRow(ctx, `SELECT id FROM plugin_runs WHERE worker_job_id = $1 LIMIT 1`, jobID).Scan(&runID); err != nil || runID == "" {
		return
	}
	s.markPluginRunFailed(ctx, runID, errMsg, logs)
}

func (s *Service) markPluginRunDone(ctx context.Context, runID string, result map[string]any, logs []string, runMs int64) {
	resB, _ := json.Marshal(nonNil(result))
	logsB, _ := json.Marshal(pluginNonNil(logs))
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET status='done', progress=100, stage='Saved', display_name=CASE WHEN created_filename != '' THEN created_filename ELSE display_name END, result_json=$1, logs_json=$2, run_ms=$3, finished_at=$4 WHERE id=$5`,
		string(resB), string(logsB), runMs, now, runID)
	if run, err := s.GetPluginRun(ctx, runID); err == nil && run != nil {
		s.plugins().notifyRun(run)
		var nid *uuid.UUID
		if u, err := uuid.Parse(run.TargetNodeID); err == nil && u != uuid.Nil {
			nid = &u
		}
		s.emitNow(ctx, Actor{Channel: "plugin"}, EventIn{
			Type:   "plugin.action.completed",
			NodeID: nid,
			Data: map[string]any{
				"run_id":           run.ID,
				"binding_id":       run.BindingID,
				"plugin_id":        run.PluginID,
				"action_id":        run.ActionID,
				"scope_path":       run.ScopePath,
				"created_node_id":  run.CreatedNodeID,
				"created_filename": run.CreatedFilename,
				"run_ms":           runMs,
			},
		})
	}
}

func (s *Service) markPluginRunFailed(ctx context.Context, runID, errMsg string, logs []string) {
	logsB, _ := json.Marshal(pluginNonNil(logs))
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = s.DB.Exec(ctx, `UPDATE plugin_runs SET status='failed', error=$1, logs_json=$2, finished_at=$3 WHERE id=$4`,
		errMsg, string(logsB), now, runID)
	if run, err := s.GetPluginRun(ctx, runID); err == nil && run != nil {
		s.plugins().notifyRun(run)
		var nid *uuid.UUID
		if u, err := uuid.Parse(run.TargetNodeID); err == nil && u != uuid.Nil {
			nid = &u
		}
		s.emitNow(ctx, Actor{Channel: "plugin"}, EventIn{
			Type:   "plugin.action.failed",
			NodeID: nid,
			Data: map[string]any{
				"run_id":     run.ID,
				"binding_id": run.BindingID,
				"plugin_id":  run.PluginID,
				"action_id":  run.ActionID,
				"scope_path": run.ScopePath,
				"error":      errMsg,
			},
		})
	}
}

// GetPluginRun returns one plugin execution record by ID.
func (s *Service) GetPluginRun(ctx context.Context, runID string) (*PluginRun, error) {
	if err := s.EnsurePlugins(ctx); err != nil {
		return nil, err
	}
	var r PluginRun
	var inJ, resJ, logsJ string
	err := s.DB.QueryRow(ctx, `SELECT
		id, binding_id, plugin_id, action_id, trigger, scope_path, target_node_id,
		worker_job_id, actor_id, status, COALESCE(progress,0), COALESCE(stage,''), COALESCE(display_name,''),
		input_json, result_json, logs_json, error,
		created_node_id, created_filename, run_ms, created_at, finished_at
		FROM plugin_runs WHERE id = $1`, runID).Scan(
		&r.ID, &r.BindingID, &r.PluginID, &r.ActionID, &r.Trigger, &r.ScopePath, &r.TargetNodeID,
		&r.WorkerJobID, &r.ActorID, &r.Status, &r.Progress, &r.Stage, &r.DisplayName,
		&inJ, &resJ, &logsJ, &r.Error,
		&r.CreatedNodeID, &r.CreatedFilename, &r.RunMs, &r.CreatedAt, &r.FinishedAt,
	)
	if err != nil {
		return nil, ErrNotFound
	}
	_ = json.Unmarshal([]byte(inJ), &r.Input)
	_ = json.Unmarshal([]byte(resJ), &r.Result)
	_ = json.Unmarshal([]byte(logsJ), &r.Logs)
	r.Logs = pluginNonNil(r.Logs)
	return &r, nil
}

// PluginRunFor is one run, for someone who can see its binding (admins
// see every run); ErrNotFound otherwise.
func (s *Service) PluginRunFor(ctx context.Context, a Actor, runID string) (*PluginRun, error) {
	run, err := s.GetPluginRun(ctx, runID)
	if err != nil || pluginSeesAll(a) {
		return run, err
	}
	visible, err := s.visiblePluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	if !visible[run.BindingID] {
		return nil, ErrNotFound
	}
	return run, nil
}

// PluginRunsFor lists recent runs (of bindingID when set) of the bindings a
// can see: every binding for admins, those whose scope folder they can open
// for anyone else.
func (s *Service) PluginRunsFor(ctx context.Context, a Actor, bindingID string, limit int) ([]PluginRun, error) {
	if pluginSeesAll(a) {
		return s.ListPluginRuns(ctx, bindingID, limit)
	}
	visible, err := s.visiblePluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	var ids []string
	for id := range visible {
		if bindingID == "" || id == bindingID {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return []PluginRun{}, nil
	}
	return s.listPluginRuns(ctx, ids, limit)
}

func (s *Service) visiblePluginBindings(ctx context.Context, a Actor) (map[string]bool, error) {
	bindings, err := s.ListPluginBindings(ctx, a)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(bindings))
	for _, b := range bindings {
		out[b.ID] = true
	}
	return out, nil
}

// ListPluginRuns returns recent plugin runs, optionally filtered by
// bindingID, whoever is asking (callers showing them to a person use
// PluginRunsFor).
func (s *Service) ListPluginRuns(ctx context.Context, bindingID string, limit int) ([]PluginRun, error) {
	if bindingID != "" {
		return s.listPluginRuns(ctx, []string{bindingID}, limit)
	}
	return s.listPluginRuns(ctx, nil, limit)
}

// listPluginRuns lists the newest runs of the given bindings (all runs for
// none).
func (s *Service) listPluginRuns(ctx context.Context, bindingIDs []string, limit int) ([]PluginRun, error) {
	if err := s.EnsurePlugins(ctx); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var (
		rows pgx.Rows
		err  error
	)
	if len(bindingIDs) > 0 {
		args := []any{limit}
		marks := make([]string, len(bindingIDs))
		for i, id := range bindingIDs {
			args = append(args, id)
			marks[i] = fmt.Sprintf("$%d", i+2)
		}
		rows, err = s.DB.Query(ctx, `SELECT
			id, binding_id, plugin_id, action_id, trigger, scope_path, target_node_id,
			worker_job_id, actor_id, status, COALESCE(progress,0), COALESCE(stage,''), COALESCE(display_name,''),
			input_json, result_json, logs_json, error,
			created_node_id, created_filename, run_ms, created_at, finished_at
			FROM plugin_runs WHERE binding_id IN (`+strings.Join(marks, ",")+`) ORDER BY created_at DESC LIMIT $1`, args...)
	} else {
		rows, err = s.DB.Query(ctx, `SELECT
			id, binding_id, plugin_id, action_id, trigger, scope_path, target_node_id,
			worker_job_id, actor_id, status, COALESCE(progress,0), COALESCE(stage,''), COALESCE(display_name,''),
			input_json, result_json, logs_json, error,
			created_node_id, created_filename, run_ms, created_at, finished_at
			FROM plugin_runs ORDER BY created_at DESC LIMIT $1`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PluginRun{}
	for rows.Next() {
		var r PluginRun
		var inJ, resJ, logsJ string
		if err := rows.Scan(
			&r.ID, &r.BindingID, &r.PluginID, &r.ActionID, &r.Trigger, &r.ScopePath, &r.TargetNodeID,
			&r.WorkerJobID, &r.ActorID, &r.Status, &r.Progress, &r.Stage, &r.DisplayName,
			&inJ, &resJ, &logsJ, &r.Error,
			&r.CreatedNodeID, &r.CreatedFilename, &r.RunMs, &r.CreatedAt, &r.FinishedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(inJ), &r.Input)
		_ = json.Unmarshal([]byte(resJ), &r.Result)
		_ = json.Unmarshal([]byte(logsJ), &r.Logs)
		r.Logs = pluginNonNil(r.Logs)
		out = append(out, r)
	}
	return out, rows.Err()
}

func eventPatternMatches(pattern, eventType string) bool {
	if pattern == "*" || pattern == eventType {
		return true
	}
	if strings.HasSuffix(pattern, ".*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(eventType, prefix)
	}
	return false
}

// dispatchPluginEvent fans out committed Drive events from the main Event Bus
// to any enabled plugin bindings subscribed to that event type within scope.
func (s *Service) dispatchPluginEvent(eventType string, nodeID *uuid.UUID, data map[string]any) {
	if s.DB == nil || s.pluginState == nil {
		return
	}
	if eventType == "plugin.event.dispatched" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		plugins, err := s.ListPlugins(ctx)
		if err != nil {
			return
		}
		pMap := make(map[string]PluginDef, len(plugins))
		for _, p := range plugins {
			if p.Enabled && len(p.EventSubscriptions) > 0 {
				pMap[p.ID] = p
			}
		}
		if len(pMap) == 0 {
			return
		}
		bindings, err := s.ListPluginBindings(ctx, Actor{Channel: "system"})
		if err != nil {
			return
		}
		eventPath := ""
		if sp, ok := data["scope_path"].(string); ok && sp != "" {
			eventPath = normalizeScopePath(sp)
		} else if nodeID != nil && *nodeID != uuid.Nil {
			if m, rel, ok := s.resolveHostNode(ctx, *nodeID); ok {
				if rel == "" {
					eventPath = "/" + m.Name
				} else {
					eventPath = "/" + m.Name + "/" + rel
				}
			}
		}
		nidStr := ""
		if nodeID != nil {
			nidStr = nodeID.String()
		}
		for _, b := range bindings {
			if !b.Enabled {
				continue
			}
			p, ok := pMap[b.PluginID]
			if !ok {
				continue
			}
			for _, sub := range p.EventSubscriptions {
				if !eventPatternMatches(sub.Event, eventType) {
					continue
				}
				if eventPath != "" && !ScopeMatches(b.ScopePath, eventPath, true) {
					continue
				}
				rec := PluginEventRecord{
					Event:     eventType,
					BindingID: b.ID,
					PluginID:  p.ID,
					ScopePath: b.ScopePath,
					NodeID:    nidStr,
					Status:    "received",
					At:        time.Now().UTC().Format(time.RFC3339),
				}
				if p.Runtime == "webhook" && p.WebhookURL != "" {
					payload, _ := json.Marshal(map[string]any{
						"event":      eventType,
						"binding_id": b.ID,
						"plugin_id":  p.ID,
						"scope_path": b.ScopePath,
						"node_id":    nidStr,
						"data":       data,
					})
					if req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.WebhookURL, bytes.NewReader(payload)); err == nil {
						req.Header.Set("Content-Type", "application/json")
						if resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req); err == nil {
							_ = resp.Body.Close()
							rec.Status = fmt.Sprintf("webhook:%d", resp.StatusCode)
						} else {
							rec.Status = "webhook:error"
						}
					}
				} else if sub.Script != "" && p.Runtime == "worker" {
					if _, err := s.enqueueWorkerJob(ctx, enqueueJobIn{
						Kind:         "script",
						ExtensionID:  p.ID,
						Op:           "event:" + eventType,
						NodeID:       nidStr,
						FileName:     b.ID + ":" + eventType,
						RequiredCaps: p.RequiredCaps,
						Priority:     40,
						Params:       map[string]any{"event": eventType, "data": data, "_binding_id": b.ID, "_scope_path": b.ScopePath, "_config": b.Config},
						Script:       sub.Script,
					}); err == nil {
						rec.Status = "worker:enqueued"
					}
				}
				s.plugins().recordEvent(rec)
			}
		}
	}()
}
