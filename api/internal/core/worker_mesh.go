package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// WorkerNode describes a registered compute worker (native M4, remote RTX,
// browser Web Worker, AWS Lambda push endpoint, or Firecracker microVM pool).
type WorkerNode struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"` // native | remote | browser | lambda | firecracker
	Capabilities  []string `json:"capabilities"`
	LocalMounts   []string `json:"local_mounts,omitempty"`
	Slots         int      `json:"slots"`
	ActiveJobs    int      `json:"active_jobs"`
	Status        string   `json:"status"` // online | paused | offline
	CPUPct        float64  `json:"cpu_pct"`
	MemMB         int64    `json:"mem_mb"`
	JobsCompleted int64    `json:"jobs_completed"`
	JobsFailed    int64    `json:"jobs_failed"`
	AvgRunMs      int64    `json:"avg_run_ms"`
	EndpointURL   string   `json:"endpoint_url,omitempty"`
	Platform      string   `json:"platform,omitempty"`
	StartedAt     string   `json:"started_at"`
	SeenAt        string   `json:"seen_at"`
}

// WorkerJob is one unit of compute (extension thumbnail, Psychoscript run,
// hardware video transcode, or metadata extraction).
type WorkerJob struct {
	ID            string         `json:"id"`
	DedupeKey     string         `json:"dedupe_key,omitempty"`
	Kind          string         `json:"kind"` // thumbnail | script | transform | extract
	ExtensionID   string         `json:"extension_id"`
	Op            string         `json:"op"`
	NodeID        string         `json:"node_id,omitempty"`
	FileName      string         `json:"file_name,omitempty"`
	RequiredCaps  []string       `json:"required_caps"`
	PreferredCaps []string       `json:"preferred_caps,omitempty"`
	Priority      int            `json:"priority"`
	Status        string         `json:"status"` // queued | running | suspended | done | failed | cancelled
	WorkerID      string         `json:"worker_id,omitempty"`
	WorkerName    string         `json:"worker_name,omitempty"`
	Progress      int            `json:"progress"`
	Params        map[string]any `json:"params,omitempty"`
	Script        string         `json:"script,omitempty"`
	SnapshotB64   string         `json:"snapshot_b64,omitempty"`
	Result        map[string]any `json:"result,omitempty"`
	Error         string         `json:"error,omitempty"`
	Logs          []string       `json:"logs,omitempty"`
	Attempts      int            `json:"attempts"`
	MaxAttempts   int            `json:"max_attempts"`
	RunMs         int64          `json:"run_ms"`
	CreatedAt     string         `json:"created_at"`
	StartedAt     string         `json:"started_at,omitempty"`
	FinishedAt    string         `json:"finished_at,omitempty"`
}

// JobEnvelope is the self-contained payload handed to Pull workers (/claim)
// and Push workers (AWS Lambda / Firecracker HTTP supervisor). Workers never
// need database credentials or direct filesystem access.
type JobEnvelope struct {
	JobID        string         `json:"job_id"`
	Kind         string         `json:"kind"`
	ExtensionID  string         `json:"extension_id"`
	Op           string         `json:"op"`
	FileName     string         `json:"file_name,omitempty"`
	Mime         string         `json:"mime,omitempty"`
	Size         int64          `json:"size,omitempty"`
	InputURL     string         `json:"input_url,omitempty"`
	OutputURL    string         `json:"output_url,omitempty"`
	OutputKey    string         `json:"output_key,omitempty"`
	OutputMime   string         `json:"output_mime,omitempty"`
	Script       string         `json:"script"`
	Params       map[string]any `json:"params,omitempty"`
	SnapshotB64  string         `json:"snapshot_b64,omitempty"`
	LeaseSeconds int            `json:"lease_seconds"`
	// LeaseToken is the secret of this claim: progress, complete, suspend
	// and fail are accepted only with it (and the claiming worker_id), so
	// no other holder of the worker token can answer for the job.
	LeaseToken   string `json:"lease_token,omitempty"`
	CallbackBase string `json:"callback_base,omitempty"`
}

// WorkerMeshSummary holds aggregate telemetry for the Admin -> Workers dashboard.
type WorkerMeshSummary struct {
	OnlineWorkers int   `json:"online_workers"`
	TotalWorkers  int   `json:"total_workers"`
	TotalSlots    int   `json:"total_slots"`
	ActiveJobs    int   `json:"active_jobs"`
	QueuedJobs    int   `json:"queued_jobs"`
	RunningJobs   int   `json:"running_jobs"`
	DoneJobs      int64 `json:"done_jobs"`
	FailedJobs    int64 `json:"failed_jobs"`
	AvgRunMs      int64 `json:"avg_run_ms"`
}

// WorkerMeshOverview is returned by GET /api/v1/admin/workers.
type WorkerMeshOverview struct {
	Summary WorkerMeshSummary `json:"summary"`
	Workers []WorkerNode      `json:"workers"`
	Jobs    []WorkerJob       `json:"jobs"`
}

// ThumbnailRecipe maps a file to its owning PockExtension and Psychoscript generator.
type ThumbnailRecipe struct {
	ExtensionID   string
	Op            string
	RequiredCaps  []string
	PreferredCaps []string
	Script        string
}

type workerMeshState struct {
	mu        sync.Mutex
	ready     bool // the tables exist (EnsureWorkerMesh ran once)
	notifyCh  chan struct{}
	thumbWait map[string][]chan struct{} // output_key -> waiting HTTP callers
	pushAuth  map[string]string          // worker_id -> optional auth header
}

func newWorkerMeshState() *workerMeshState {
	return &workerMeshState{
		notifyCh:  make(chan struct{}),
		thumbWait: map[string][]chan struct{}{},
		pushAuth:  map[string]string{},
	}
}

func (w *workerMeshState) broadcastJob() {
	w.mu.Lock()
	close(w.notifyCh)
	w.notifyCh = make(chan struct{})
	w.mu.Unlock()
}

func (w *workerMeshState) waitCh() <-chan struct{} {
	w.mu.Lock()
	ch := w.notifyCh
	w.mu.Unlock()
	return ch
}

func (w *workerMeshState) addThumbWaiter(key string) chan struct{} {
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	w.thumbWait[key] = append(w.thumbWait[key], ch)
	w.mu.Unlock()
	return ch
}

func (w *workerMeshState) removeThumbWaiter(key string, ch chan struct{}) {
	w.mu.Lock()
	list := w.thumbWait[key]
	for i, c := range list {
		if c == ch {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(w.thumbWait, key)
	} else {
		w.thumbWait[key] = list
	}
	w.mu.Unlock()
}

func (w *workerMeshState) wakeThumbWaiters(key string) {
	if key == "" {
		return
	}
	w.mu.Lock()
	list := w.thumbWait[key]
	delete(w.thumbWait, key)
	w.mu.Unlock()
	for _, ch := range list {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// EnsureWorkerMesh creates the worker_nodes and worker_jobs tables (SQLite & Postgres).
func (s *Service) EnsureWorkerMesh(ctx context.Context) error {
	if s.workerMesh == nil {
		s.workerMesh = newWorkerMeshState()
	}
	m := s.workerMesh
	m.mu.Lock()
	ready := m.ready
	m.mu.Unlock()
	if ready {
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS worker_nodes (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT 'native',
			capabilities_json TEXT NOT NULL DEFAULT '[]',
			local_mounts_json TEXT NOT NULL DEFAULT '[]',
			slots INTEGER NOT NULL DEFAULT 2,
			active_jobs INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'online',
			cpu_pct REAL NOT NULL DEFAULT 0,
			mem_mb INTEGER NOT NULL DEFAULT 0,
			jobs_completed INTEGER NOT NULL DEFAULT 0,
			jobs_failed INTEGER NOT NULL DEFAULT 0,
			avg_run_ms INTEGER NOT NULL DEFAULT 0,
			endpoint_url TEXT NOT NULL DEFAULT '',
			endpoint_trusted INTEGER NOT NULL DEFAULT 0,
			platform TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL,
			seen_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS worker_jobs (
			id TEXT PRIMARY KEY,
			dedupe_key TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			extension_id TEXT NOT NULL DEFAULT '',
			op TEXT NOT NULL DEFAULT '',
			node_id TEXT NOT NULL DEFAULT '',
			file_name TEXT NOT NULL DEFAULT '',
			object_key TEXT NOT NULL DEFAULT '',
			output_key TEXT NOT NULL DEFAULT '',
			mime TEXT NOT NULL DEFAULT '',
			file_size INTEGER NOT NULL DEFAULT 0,
			required_caps_json TEXT NOT NULL DEFAULT '[]',
			preferred_caps_json TEXT NOT NULL DEFAULT '[]',
			priority INTEGER NOT NULL DEFAULT 50,
			params_json TEXT NOT NULL DEFAULT '{}',
			script_source TEXT NOT NULL DEFAULT '',
			snapshot_b64 TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'queued',
			worker_id TEXT NOT NULL DEFAULT '',
			progress INTEGER NOT NULL DEFAULT 0,
			result_json TEXT NOT NULL DEFAULT '{}',
			error_msg TEXT NOT NULL DEFAULT '',
			logs_json TEXT NOT NULL DEFAULT '[]',
			attempts INTEGER NOT NULL DEFAULT 0,
			max_attempts INTEGER NOT NULL DEFAULT 3,
			run_ms INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			started_at TEXT NOT NULL DEFAULT '',
			finished_at TEXT NOT NULL DEFAULT '',
			lease_until TEXT NOT NULL DEFAULT '',
			lease_token TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_worker_jobs_status_prio ON worker_jobs(status, priority DESC, created_at ASC)`,
		`CREATE INDEX IF NOT EXISTS idx_worker_jobs_dedupe ON worker_jobs(dedupe_key)`,
	}
	for _, q := range stmts {
		if _, err := s.DB.Exec(ctx, q); err != nil {
			return fmt.Errorf("ensure worker mesh: %w", err)
		}
	}
	// Columns added after the tables first shipped: an error means the
	// column is there already (neither dialect has ADD COLUMN IF NOT EXISTS
	// in common), as for plugin_runs.
	_, _ = s.DB.Exec(ctx, `ALTER TABLE worker_nodes ADD COLUMN endpoint_trusted INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.DB.Exec(ctx, `ALTER TABLE worker_jobs ADD COLUMN lease_token TEXT NOT NULL DEFAULT ''`)
	m.mu.Lock()
	m.ready = true
	m.mu.Unlock()
	return nil
}

func (s *Service) mesh() *workerMeshState {
	if s.workerMesh == nil {
		s.workerMesh = newWorkerMeshState()
	}
	return s.workerMesh
}

// ExtensionThumbnailRecipe returns the Psychoscript thumbnail generator owned by
// the matching PockExtension, or ok=false when the file type has no thumbnailer.
func ExtensionThumbnailRecipe(name, mimeType string) (ThumbnailRecipe, bool) {
	ext := strings.ToLower(filepath.Ext(name))
	lm := strings.ToLower(strings.TrimSpace(mimeType))

	// 1. Video extension (pock.video) -> VideoToolbox / NVENC / ffmpeg HTTP Range seek
	if strings.HasPrefix(lm, "video/") || slices.Contains([]string{".mp4", ".m4v", ".mkv", ".mov", ".webm", ".avi"}, ext) {
		return ThumbnailRecipe{
			ExtensionID:   "pock.video",
			Op:            "thumbnail",
			RequiredCaps:  []string{"psychoscript.v1", "media.frame"},
			PreferredCaps: []string{"media.hw.videotoolbox", "media.hw.nvenc"},
			Script: `
const info = await media.probe(input.url);
const atSec = info.duration > 6 ? Math.min(info.duration * 0.15, 30) : Math.max(info.duration * 0.1, 0);
const out = await media.frame(input.url, { at: atSec, width: params.width || 512, format: "webp" });
await artifact.put(out.handle, "image/webp");
return { width: out.width, height: out.height, duration: info.duration, codec: info.codec, hw: out.hw };
`,
		}, true
	}

	// 2. Image extension (pock.image) -> Apple sips / libvips / ffmpeg
	if (strings.HasPrefix(lm, "image/") && lm != "image/svg+xml") || slices.Contains([]string{".jpg", ".jpeg", ".png", ".webp", ".gif", ".heic", ".heif", ".avif", ".bmp", ".tiff", ".tif"}, ext) {
		return ThumbnailRecipe{
			ExtensionID:   "pock.image",
			Op:            "thumbnail",
			RequiredCaps:  []string{"psychoscript.v1", "image.thumb"},
			PreferredCaps: []string{"image.hw.sips", "image.vips"},
			Script: `
const out = await image.thumb(input.url, { width: params.width || 512, format: "webp", name: input.name });
await artifact.put(out.handle, "image/webp");
return { width: out.width, height: out.height, engine: out.engine };
`,
		}, true
	}

	// 3. PDF extension (pock.pdf) -> pdftoppm page 1
	if lm == "application/pdf" || ext == ".pdf" {
		return ThumbnailRecipe{
			ExtensionID:   "pock.pdf",
			Op:            "thumbnail",
			RequiredCaps:  []string{"psychoscript.v1", "pdf.render"},
			PreferredCaps: []string{"pdf.poppler"},
			Script: `
const out = await pdf.renderPage(input.url, { page: 1, width: params.width || 512, format: "webp" });
await artifact.put(out.handle, "image/webp");
return { width: out.width, height: out.height, page: 1 };
`,
		}, true
	}

	// 4. Audio extension (pock.audio) -> embedded cover art (audiobooks / albums)
	if strings.HasPrefix(lm, "audio/") || slices.Contains([]string{".mp3", ".m4a", ".m4b", ".flac", ".ogg", ".opus"}, ext) {
		return ThumbnailRecipe{
			ExtensionID:   "pock.audio",
			Op:            "thumbnail",
			RequiredCaps:  []string{"psychoscript.v1", "media.frame"},
			PreferredCaps: []string{"media.hw.videotoolbox"},
			Script: `
const out = await media.coverArt(input.url, { width: params.width || 512, format: "webp" });
await artifact.put(out.handle, "image/webp");
return { width: out.width, height: out.height, has_cover: true };
`,
		}, true
	}

	// 5. 3D / CAD extension (pock.3d) -> macOS QuickLook Metal renderer
	if slices.Contains([]string{".usdz", ".usda", ".usdc", ".obj", ".stl", ".dae"}, ext) {
		return ThumbnailRecipe{
			ExtensionID:   "pock.3d",
			Op:            "thumbnail",
			RequiredCaps:  []string{"psychoscript.v1", "quicklook.thumb"},
			PreferredCaps: []string{"macos.quicklook"},
			Script: `
const out = await quicklook.thumb(input.url, { width: params.width || 512, name: input.name });
await artifact.put(out.handle, "image/webp");
return { width: out.width, height: out.height, engine: "quicklook" };
`,
		}, true
	}

	return ThumbnailRecipe{}, false
}

func thumbObjectKey(c *Content) string {
	h := sha256.Sum256([]byte(c.Key + "|" + c.ETag()))
	return "thumbs/" + hex.EncodeToString(h[:16]) + ".webp"
}

// EnsureThumbnail checks the thumbnail blob cache for a file (managed OR host-mounted).
// On cache miss, it enqueues a deduplicated extension thumbnail job and waits up to
// waitMax for an online worker (M4 / remote / Lambda) to complete it.
func (s *Service) EnsureThumbnail(ctx context.Context, nodeID uuid.UUID, c *Content, waitMax time.Duration) (thumbKey string, ready bool, err error) {
	if c == nil || c.Key == "" {
		return "", false, ErrNotFound
	}
	tkey := thumbObjectKey(c)
	if sz, serr := s.Blob.Size(ctx, tkey); serr == nil && sz > 0 {
		return tkey, true, nil
	}
	recipe, ok := ExtensionThumbnailRecipe(c.Name, c.Mime)
	if !ok {
		return "", false, ErrNotFound
	}
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return "", false, err
	}
	// With no worker able to run the recipe the job would sit queued for
	// ever: say there is no extension thumbnail, so the caller falls back to
	// the built-in one.
	if !s.meshWorkerOnline(ctx, recipe.RequiredCaps) {
		return "", false, ErrNotFound
	}

	waiter := s.mesh().addThumbWaiter(tkey)
	defer s.mesh().removeThumbWaiter(tkey, waiter)

	_, err = s.enqueueWorkerJob(ctx, enqueueJobIn{
		DedupeKey:     "thumb:" + tkey,
		Kind:          "thumbnail",
		ExtensionID:   recipe.ExtensionID,
		Op:            recipe.Op,
		NodeID:        nodeID.String(),
		FileName:      c.Name,
		ObjectKey:     c.Key,
		OutputKey:     tkey,
		Mime:          c.Mime,
		FileSize:      c.Size,
		RequiredCaps:  recipe.RequiredCaps,
		PreferredCaps: recipe.PreferredCaps,
		Priority:      90,
		Params:        map[string]any{"width": 512, "format": "webp"},
		Script:        strings.TrimSpace(recipe.Script),
	})
	if err != nil {
		return "", false, err
	}

	// Re-check cache in case worker finished between enqueue and wait
	if sz, serr := s.Blob.Size(ctx, tkey); serr == nil && sz > 0 {
		return tkey, true, nil
	}
	if waitMax <= 0 {
		return tkey, false, nil
	}
	timer := time.NewTimer(waitMax)
	defer timer.Stop()
	select {
	case <-waiter:
		if sz, serr := s.Blob.Size(ctx, tkey); serr == nil && sz > 0 {
			return tkey, true, nil
		}
		return tkey, false, nil
	case <-timer.C:
		if sz, serr := s.Blob.Size(ctx, tkey); serr == nil && sz > 0 {
			return tkey, true, nil
		}
		return tkey, false, nil
	case <-ctx.Done():
		return tkey, false, ctx.Err()
	}
}

// ThumbnailSource is the content an extension thumbnail is made from: a
// host-mount file or a stored version of a drive file. A generated file is
// ErrNotFound (the caller falls back to the built-in thumbnail): opening
// its content builds it, which asking for a thumbnail must never do.
func (s *Service) ThumbnailSource(ctx context.Context, a Actor, id uuid.UUID) (*Content, error) {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok {
		return s.hostDownload(ctx, a, m, rel)
	}
	if _, found, err := s.loadGenerated(ctx, s.DB, a, id); found || err != nil {
		if err != nil {
			return nil, err
		}
		return nil, ErrNotFound
	}
	return s.Download(ctx, a, id, "")
}

type enqueueJobIn struct {
	DedupeKey     string
	Kind          string
	ExtensionID   string
	Op            string
	NodeID        string
	FileName      string
	ObjectKey     string
	OutputKey     string
	Mime          string
	FileSize      int64
	RequiredCaps  []string
	PreferredCaps []string
	Priority      int
	Params        map[string]any
	Script        string
}

func (s *Service) enqueueWorkerJob(ctx context.Context, in enqueueJobIn) (string, error) {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return "", err
	}
	if in.DedupeKey != "" {
		var existingID string
		err := s.DB.QueryRow(ctx, `SELECT id FROM worker_jobs WHERE dedupe_key = $1 AND status IN ('queued', 'running', 'suspended') LIMIT 1`, in.DedupeKey).Scan(&existingID)
		if err == nil && existingID != "" {
			return existingID, nil
		}
	}
	id := newID().String()
	reqB, _ := json.Marshal(in.RequiredCaps)
	prefB, _ := json.Marshal(in.PreferredCaps)
	paramsB, _ := json.Marshal(in.Params)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if in.Priority == 0 {
		in.Priority = 50
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO worker_jobs (
		id, dedupe_key, kind, extension_id, op, node_id, file_name, object_key, output_key, mime, file_size,
		required_caps_json, preferred_caps_json, priority, params_json, script_source, status, max_attempts, created_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,'queued',3,$17)`,
		id, in.DedupeKey, in.Kind, in.ExtensionID, in.Op, in.NodeID, in.FileName, in.ObjectKey, in.OutputKey, in.Mime, in.FileSize,
		string(reqB), string(prefB), in.Priority, string(paramsB), in.Script, now)
	if err != nil {
		return "", err
	}
	s.mesh().broadcastJob()
	// If no pull worker is online for these caps, try registered Push workers (Lambda / Firecracker) asynchronously.
	go s.tryPushDispatch(id)
	return id, nil
}

// RunAdhocPsychoscript enqueues a user/admin Psychoscript job on the worker mesh.
func (s *Service) RunAdhocPsychoscript(ctx context.Context, name, script string, requiredCaps []string) (string, error) {
	script = strings.TrimSpace(script)
	if script == "" {
		return "", errf(ErrInvalid, "script source is required")
	}
	if len(requiredCaps) == 0 {
		requiredCaps = []string{"psychoscript.v1"}
	} else if !slices.Contains(requiredCaps, "psychoscript.v1") {
		requiredCaps = append([]string{"psychoscript.v1"}, requiredCaps...)
	}
	if strings.TrimSpace(name) == "" {
		name = "adhoc-script"
	}
	return s.enqueueWorkerJob(ctx, enqueueJobIn{
		Kind:         "script",
		ExtensionID:  "pock.script",
		Op:           name,
		FileName:     name,
		RequiredCaps: requiredCaps,
		Priority:     80,
		Params:       map[string]any{"name": name},
		Script:       script,
	})
}

type WorkerRegisterIn struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"` // native | remote | browser | lambda | firecracker
	Capabilities []string `json:"capabilities"`
	LocalMounts  []string `json:"local_mounts"`
	Slots        int      `json:"slots"`
	Platform     string   `json:"platform"`
	EndpointURL  string   `json:"endpoint_url"`
	AuthHeader   string   `json:"auth_header"`
	// ByAdmin marks a push endpoint an admin registered (POST
	// /api/v1/admin/workers/push): only such an endpoint may be on this
	// machine, on a link-local or cloud-metadata address, or be the
	// server itself. Never decoded from a request body.
	ByAdmin bool `json:"-"`
}

// checkPushEndpoint refuses a push endpoint that isn't a plain http(s) URL,
// and (unless an admin registered it) one whose host is literally an
// address a worker may not make the server call. A name is checked again,
// on the address actually dialled, every time a job is pushed.
func (s *Service) checkPushEndpoint(raw string, byAdmin bool) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return errf(ErrInvalid, "endpoint_url must be an http:// or https:// URL with a host")
	}
	if byAdmin {
		return nil
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if err := s.pushAddrAllowed(ip); err != nil {
			return errf(ErrInvalid, err.Error()+"; an admin can register it as a push worker")
		}
	}
	return nil
}

// pushBlocked are addresses a push endpoint a worker registered may never
// reach, besides loopback, link-local (169.254.169.254 among them),
// unspecified and multicast: the cloud metadata services that live
// elsewhere. Private LAN ranges are allowed: workers on the LAN are the
// usual case for a self-hosted drive.
var pushBlocked = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{"0.0.0.0/8", "100.100.100.200/32", "fd00:ec2::254/128", "::/128"} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// pushAddrAllowed says whether the server may connect to ip for a push
// endpoint a worker (not an admin) registered.
func (s *Service) pushAddrAllowed(ip netip.Addr) error {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return fmt.Errorf("push endpoint address %s is not allowed", ip)
	}
	for _, p := range pushBlocked {
		if p.Contains(ip) {
			return fmt.Errorf("push endpoint address %s is not allowed", ip)
		}
	}
	if s.isOwnAddr(ip) {
		return fmt.Errorf("push endpoint address %s is this server", ip)
	}
	return nil
}

// isOwnAddr reports whether ip is one of this machine's addresses or one
// the server's public URL resolves to.
func (s *Service) isOwnAddr(ip netip.Addr) bool {
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == ip {
				return true
			}
		}
	}
	if u, err := url.Parse(s.PublicURL); err == nil && u.Hostname() != "" {
		if own, err := netip.ParseAddr(u.Hostname()); err == nil {
			return own.Unmap() == ip
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname()); err == nil {
			for _, own := range ips {
				if own.Unmap() == ip {
					return true
				}
			}
		}
	}
	return false
}

// pushClient is the client a job is pushed with. Redirects are never
// followed. For an endpoint a worker registered, every address is checked
// where it is dialled (after DNS), so a name that resolves, or re-resolves,
// to a refused address is refused when it connects; no proxy is used, as
// one would dial for it.
func (s *Service) pushClient(trusted bool) *http.Client {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if trusted {
		return &http.Client{Timeout: 45 * time.Second, CheckRedirect: noRedirect}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return fmt.Errorf("unresolved address %q", host)
		}
		return s.pushAddrAllowed(ip)
	}}
	return &http.Client{
		Timeout:       45 * time.Second,
		Transport:     &http.Transport{DialContext: dialer.DialContext, Proxy: nil, MaxIdleConns: 10, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: noRedirect,
	}
}

func newLeaseToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) RegisterWorker(ctx context.Context, in WorkerRegisterIn) (*WorkerNode, error) {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return nil, err
	}
	in.EndpointURL = strings.TrimSpace(in.EndpointURL)
	if err := s.checkPushEndpoint(in.EndpointURL, in.ByAdmin); err != nil {
		return nil, err
	}
	trusted := 0
	if in.ByAdmin && in.EndpointURL != "" {
		trusted = 1
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID().String()
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "worker-" + id[:min(8, len(id))]
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = "native"
	}
	slots := in.Slots
	if slots <= 0 {
		slots = 2
	}
	capsB, _ := json.Marshal(in.Capabilities)
	mountsB, _ := json.Marshal(in.LocalMounts)
	now := time.Now().UTC().Format(time.RFC3339Nano)

	_, err := s.DB.Exec(ctx, `INSERT INTO worker_nodes (
		id, name, kind, capabilities_json, local_mounts_json, slots, active_jobs, status, endpoint_url, endpoint_trusted, platform, started_at, seen_at
	) VALUES ($1,$2,$3,$4,$5,$6,0,'online',$7,$10,$8,$9,$9)
	ON CONFLICT(id) DO UPDATE SET
		name=excluded.name, kind=excluded.kind, capabilities_json=excluded.capabilities_json,
		local_mounts_json=excluded.local_mounts_json, slots=excluded.slots,
		status=CASE WHEN worker_nodes.status='paused' THEN 'paused' ELSE 'online' END,
		endpoint_url=excluded.endpoint_url, endpoint_trusted=excluded.endpoint_trusted,
		platform=excluded.platform, seen_at=excluded.seen_at`,
		id, name, kind, string(capsB), string(mountsB), slots, in.EndpointURL, strings.TrimSpace(in.Platform), now, trusted)
	if err != nil {
		return nil, err
	}
	s.mesh().mu.Lock()
	if strings.TrimSpace(in.AuthHeader) != "" {
		s.mesh().pushAuth[id] = strings.TrimSpace(in.AuthHeader)
	} else {
		// A worker re-registering an id without one must not inherit
		// the header an admin gave that id.
		delete(s.mesh().pushAuth, id)
	}
	s.mesh().mu.Unlock()
	return &WorkerNode{
		ID: id, Name: name, Kind: kind, Capabilities: in.Capabilities, LocalMounts: in.LocalMounts,
		Slots: slots, Status: "online", EndpointURL: in.EndpointURL, Platform: in.Platform,
		StartedAt: now, SeenAt: now,
	}, nil
}

type WorkerHeartbeatIn struct {
	WorkerID     string   `json:"worker_id"`
	ActiveJobs   int      `json:"active_jobs"`
	CPUPct       float64  `json:"cpu_pct"`
	MemMB        int64    `json:"mem_mb"`
	Capabilities []string `json:"capabilities,omitempty"`
}

func (s *Service) HeartbeatWorker(ctx context.Context, in WorkerHeartbeatIn) (string, error) {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return "", err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if len(in.Capabilities) > 0 {
		capsB, _ := json.Marshal(in.Capabilities)
		_, _ = s.DB.Exec(ctx, `UPDATE worker_nodes SET active_jobs=$1, cpu_pct=$2, mem_mb=$3, capabilities_json=$4, seen_at=$5 WHERE id=$6`,
			in.ActiveJobs, in.CPUPct, in.MemMB, string(capsB), now, in.WorkerID)
	} else {
		_, _ = s.DB.Exec(ctx, `UPDATE worker_nodes SET active_jobs=$1, cpu_pct=$2, mem_mb=$3, seen_at=$4 WHERE id=$5`,
			in.ActiveJobs, in.CPUPct, in.MemMB, now, in.WorkerID)
	}
	var status string
	if err := s.DB.QueryRow(ctx, `SELECT status FROM worker_nodes WHERE id=$1`, in.WorkerID).Scan(&status); err != nil {
		return "offline", ErrNotFound
	}
	return status, nil
}

func (s *Service) SetWorkerStatus(ctx context.Context, workerID, status string) error {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return err
	}
	if status != "online" && status != "paused" {
		return errf(ErrInvalid, "status must be online or paused")
	}
	_, err := s.DB.Exec(ctx, `UPDATE worker_nodes SET status=$1 WHERE id=$2`, status, workerID)
	return err
}

// meshWorkerSeenWithin is how recently a worker must have checked in to
// count as able to take a job.
const meshWorkerSeenWithin = 5 * time.Minute

// meshWorkerOnline reports whether a worker that is online, was seen
// recently and has every required capability is registered.
func (s *Service) meshWorkerOnline(ctx context.Context, required []string) bool {
	rows, err := s.DB.Query(ctx, `SELECT capabilities_json, seen_at FROM worker_nodes WHERE status='online'`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var capsJSON, seen string
		if err := rows.Scan(&capsJSON, &seen); err != nil {
			return false
		}
		at, err := time.Parse(time.RFC3339Nano, seen)
		if err != nil || time.Since(at) > meshWorkerSeenWithin {
			continue
		}
		var caps []string
		if json.Unmarshal([]byte(capsJSON), &caps) == nil && capsSatisfied(caps, required) {
			return true
		}
	}
	return false
}

// MeshOnline reports whether any worker is registered, online and seen
// recently: without one, nothing the mesh is asked for will be made.
func (s *Service) MeshOnline(ctx context.Context) bool {
	return s.meshWorkerOnline(ctx, nil)
}

func capsSatisfied(workerCaps, required []string) bool {
	if len(required) == 0 {
		return true
	}
	set := make(map[string]bool, len(workerCaps))
	for _, c := range workerCaps {
		set[strings.ToLower(c)] = true
	}
	for _, r := range required {
		if !set[strings.ToLower(r)] {
			return false
		}
	}
	return true
}

func (s *Service) requeueExpiredLeases(ctx context.Context) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = s.DB.Exec(ctx, `UPDATE worker_jobs SET status='queued', worker_id='', lease_until='', lease_token=''
		WHERE status='running' AND lease_until <> '' AND lease_until < $1 AND attempts < max_attempts`, now)
	_, _ = s.DB.Exec(ctx, `UPDATE worker_jobs SET status='failed', error_msg='worker lease expired', finished_at=$1, lease_token=''
		WHERE status='running' AND lease_until <> '' AND lease_until < $1 AND attempts >= max_attempts`, now)
}

func (s *Service) buildJobEnvelope(ctx context.Context, jobID, kind, extID, op, fileName, objKey, outKey, mimeType string, fileSize int64, paramsJSON, script, snap string, leaseSec int, leaseToken string) (*JobEnvelope, error) {
	env := &JobEnvelope{
		JobID:        jobID,
		Kind:         kind,
		ExtensionID:  extID,
		Op:           op,
		FileName:     fileName,
		Mime:         mimeType,
		Size:         fileSize,
		OutputKey:    outKey,
		OutputMime:   "image/webp",
		Script:       script,
		SnapshotB64:  snap,
		LeaseSeconds: leaseSec,
		LeaseToken:   leaseToken,
		CallbackBase: strings.TrimRight(s.PublicURL, "/"),
	}
	if paramsJSON != "" {
		_ = json.Unmarshal([]byte(paramsJSON), &env.Params)
	}
	if objKey != "" {
		u, err := s.Blob.PresignGet(ctx, objKey, fileName, mimeType, "inline", 15*time.Minute)
		if err != nil {
			return nil, err
		}
		env.InputURL = u
	}
	if outKey != "" {
		if kind == "plugin" && strings.HasPrefix(outKey, "plugin-run:") {
			runID := strings.TrimPrefix(outKey, "plugin-run:")
			u, err := s.pluginUploadURL(ctx, runID)
			if err != nil {
				return nil, err
			}
			env.OutputURL = u
			env.OutputMime = "application/octet-stream"
			if env.LeaseSeconds < 600 {
				env.LeaseSeconds = 600
			}
		} else {
			u, err := s.Blob.PresignPut(ctx, outKey, "image/webp", 0, 15*time.Minute)
			if err != nil {
				return nil, err
			}
			env.OutputURL = u
		}
	}
	return env, nil
}

// ClaimWorkerJob lets a Pull worker claim the next capability-compatible job.
// Long-polls up to waitMax if the queue is currently empty.
func (s *Service) ClaimWorkerJob(ctx context.Context, workerID string, workerCaps []string, waitMax time.Duration) (*JobEnvelope, error) {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(waitMax)
	for {
		// Check worker isn't paused
		var wStatus, dbCapsJSON string
		if err := s.DB.QueryRow(ctx, `SELECT status, capabilities_json FROM worker_nodes WHERE id=$1`, workerID).Scan(&wStatus, &dbCapsJSON); err == nil {
			if wStatus == "paused" {
				return nil, nil
			}
			if len(workerCaps) == 0 {
				_ = json.Unmarshal([]byte(dbCapsJSON), &workerCaps)
			}
			now := time.Now().UTC().Format(time.RFC3339Nano)
			_, _ = s.DB.Exec(ctx, `UPDATE worker_nodes SET seen_at=$1 WHERE id=$2`, now, workerID)
		}

		s.requeueExpiredLeases(ctx)
		waitCh := s.mesh().waitCh()

		env, err := s.tryClaimOnce(ctx, workerID, workerCaps)
		if err != nil || env != nil {
			return env, err
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, nil
		}
		timer := time.NewTimer(rem)
		select {
		case <-waitCh:
			timer.Stop()
		case <-timer.C:
			return nil, nil
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
}

func (s *Service) tryClaimOnce(ctx context.Context, workerID string, workerCaps []string) (*JobEnvelope, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, kind, extension_id, op, file_name, object_key, output_key, mime, file_size,
		required_caps_json, params_json, script_source, snapshot_b64
		FROM worker_jobs WHERE status='queued' ORDER BY priority DESC, created_at ASC LIMIT 25`)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id, kind, extID, op, fileName, objKey, outKey, mime, reqJSON, paramsJSON, script, snap string
		size                                                                                   int64
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.kind, &c.extID, &c.op, &c.fileName, &c.objKey, &c.outKey, &c.mime, &c.size, &c.reqJSON, &c.paramsJSON, &c.script, &c.snap); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	rows.Close()

	const leaseSec = 120
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	leaseStr := now.Add(leaseSec * time.Second).Format(time.RFC3339Nano)

	for _, c := range cands {
		var reqCaps []string
		_ = json.Unmarshal([]byte(c.reqJSON), &reqCaps)
		if !capsSatisfied(workerCaps, reqCaps) {
			continue
		}
		lease := newLeaseToken()
		tag, err := s.DB.Exec(ctx, `UPDATE worker_jobs SET status='running', worker_id=$1, attempts=attempts+1, started_at=$2, lease_until=$3, lease_token=$5
			WHERE id=$4 AND status='queued'`, workerID, nowStr, leaseStr, c.id, lease)
		if err != nil || tag.RowsAffected() == 0 {
			continue
		}
		return s.buildJobEnvelope(ctx, c.id, c.kind, c.extID, c.op, c.fileName, c.objKey, c.outKey, c.mime, c.size, c.paramsJSON, c.script, c.snap, leaseSec, lease)
	}
	return nil, nil
}

// tryPushDispatch dispatches a queued job to a registered Push worker (AWS Lambda / Firecracker)
// if no Pull worker claimed it within a brief grace window.
func (s *Service) tryPushDispatch(jobID string) {
	time.Sleep(150 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	var kind, extID, op, fileName, objKey, outKey, mimeType, reqJSON, paramsJSON, script, snap, status string
	var fileSize int64
	err := s.DB.QueryRow(ctx, `SELECT kind, extension_id, op, file_name, object_key, output_key, mime, file_size,
		required_caps_json, params_json, script_source, snapshot_b64, status FROM worker_jobs WHERE id=$1`, jobID).
		Scan(&kind, &extID, &op, &fileName, &objKey, &outKey, &mimeType, &fileSize, &reqJSON, &paramsJSON, &script, &snap, &status)
	if err != nil || status != "queued" {
		return
	}
	var reqCaps []string
	_ = json.Unmarshal([]byte(reqJSON), &reqCaps)

	rows, err := s.DB.Query(ctx, `SELECT id, capabilities_json, endpoint_url, endpoint_trusted FROM worker_nodes
		WHERE status='online' AND endpoint_url <> '' AND kind IN ('lambda', 'firecracker', 'webhook')`)
	if err != nil {
		return
	}
	type pw struct {
		id, capsJSON, url string
		trusted           int
	}
	var pushWorkers []pw
	for rows.Next() {
		var w pw
		if rows.Scan(&w.id, &w.capsJSON, &w.url, &w.trusted) == nil {
			pushWorkers = append(pushWorkers, w)
		}
	}
	rows.Close()

	for _, w := range pushWorkers {
		var wCaps []string
		_ = json.Unmarshal([]byte(w.capsJSON), &wCaps)
		if !capsSatisfied(wCaps, reqCaps) {
			continue
		}
		now := time.Now().UTC()
		lease := newLeaseToken()
		tag, err := s.DB.Exec(ctx, `UPDATE worker_jobs SET status='running', worker_id=$1, attempts=attempts+1, started_at=$2, lease_until=$3, lease_token=$5
			WHERE id=$4 AND status='queued'`, w.id, now.Format(time.RFC3339Nano), now.Add(120*time.Second).Format(time.RFC3339Nano), jobID, lease)
		if err != nil || tag.RowsAffected() == 0 {
			return
		}
		// What a push worker answers is shown to whoever started the job
		// (a plugin run's error) only as the push protocol's fields from a
		// 2xx answer; transport errors and other answers are described in
		// full to admins (the job) and only generically on the run.
		fail := func(adminMsg, publicMsg string, logs []string) {
			_ = s.failWorkerJob(ctx, jobID, w.id, lease, adminMsg, publicMsg, logs)
		}
		env, err := s.buildJobEnvelope(ctx, jobID, kind, extID, op, fileName, objKey, outKey, mimeType, fileSize, paramsJSON, script, snap, 120, lease)
		if err != nil {
			fail(err.Error(), "the job could not be prepared", nil)
			return
		}
		body, _ := json.Marshal(env)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(body))
		if err != nil {
			fail(err.Error(), "the push worker could not be reached", nil)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		s.mesh().mu.Lock()
		auth := s.mesh().pushAuth[w.id]
		s.mesh().mu.Unlock()
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		t0 := time.Now()
		resp, err := s.pushClient(w.trusted == 1).Do(req)
		if err != nil {
			fail("push dispatch error: "+err.Error(), "the push worker could not be reached", nil)
			return
		}
		var out struct {
			Status      string         `json:"status"`
			Result      map[string]any `json:"result"`
			Error       string         `json:"error"`
			Logs        []string       `json:"logs"`
			SnapshotB64 string         `json:"snapshot_b64"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := fmt.Sprintf("push worker HTTP %d", resp.StatusCode)
			if decodeErr == nil && out.Error != "" {
				msg += ": " + out.Error
			}
			fail(msg, fmt.Sprintf("the push worker answered HTTP %d", resp.StatusCode), nil)
			return
		}
		if decodeErr != nil {
			fail("push worker answer is not JSON: "+decodeErr.Error(), "the push worker's answer could not be read", nil)
			return
		}
		if out.Status == "error" {
			msg := out.Error
			if msg == "" {
				msg = "push worker reported an error"
			}
			_ = s.FailWorkerJob(ctx, jobID, w.id, lease, msg, out.Logs)
			return
		}
		if out.Status == "suspend" {
			_ = s.SuspendWorkerJob(ctx, jobID, w.id, lease, out.SnapshotB64, out.Logs)
			return
		}
		_ = s.CompleteWorkerJob(ctx, jobID, w.id, lease, out.Result, out.Logs, time.Since(t0).Milliseconds())
		return
	}
}

// errNotLeased answers a worker that reports on a job it does not hold:
// not running, claimed by another worker, or claimed again since.
func errNotLeased() error {
	return errf(ErrNotFound, "no running job with that id is leased to this worker")
}

// ProgressWorkerJob renews the lease of a running job held by workerID
// under leaseToken; it is ErrNotFound for any other caller.
func (s *Service) ProgressWorkerJob(ctx context.Context, jobID, workerID, leaseToken string, progress int, stage, displayName string) error {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return err
	}
	if workerID == "" || leaseToken == "" {
		return errNotLeased()
	}
	if progress < 0 {
		progress = 0
	}
	if progress > 100 {
		progress = 100
	}
	lease := time.Now().UTC().Add(120 * time.Second).Format(time.RFC3339Nano)
	tag, err := s.DB.Exec(ctx, `UPDATE worker_jobs SET progress=$1, lease_until=$2 WHERE id=$3 AND worker_id=$4 AND lease_token=$5 AND status='running'`,
		progress, lease, jobID, workerID, leaseToken)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotLeased()
	}
	s.onPluginWorkerJobProgress(ctx, jobID, progress, strings.TrimSpace(stage), strings.TrimSpace(displayName))
	return nil
}

// CompleteWorkerJob finishes a running job held by workerID under
// leaseToken; it is ErrNotFound for any other caller.
func (s *Service) CompleteWorkerJob(ctx context.Context, jobID, workerID, leaseToken string, result map[string]any, logs []string, runMs int64) error {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return err
	}
	if workerID == "" || leaseToken == "" {
		return errNotLeased()
	}
	var outKey, startedStr string
	_ = s.DB.QueryRow(ctx, `SELECT output_key, started_at FROM worker_jobs WHERE id=$1`, jobID).Scan(&outKey, &startedStr)
	if runMs <= 0 && startedStr != "" {
		if t, err := time.Parse(time.RFC3339Nano, startedStr); err == nil {
			runMs = max(time.Since(t).Milliseconds(), 1)
		}
	}
	resB, _ := json.Marshal(result)
	logsB, _ := json.Marshal(logs)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tag, err := s.DB.Exec(ctx, `UPDATE worker_jobs SET status='done', progress=100, result_json=$1, logs_json=$2, run_ms=$3, finished_at=$4, lease_until='', lease_token=''
		WHERE id=$5 AND worker_id=$6 AND lease_token=$7 AND status='running'`,
		string(resB), string(logsB), runMs, now, jobID, workerID, leaseToken)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotLeased()
	}
	_, _ = s.DB.Exec(ctx, `UPDATE worker_nodes SET
		jobs_completed = jobs_completed + 1,
		avg_run_ms = CASE WHEN jobs_completed = 0 THEN $1 ELSE ((avg_run_ms * jobs_completed) + $1) / (jobs_completed + 1) END,
		seen_at = $2
		WHERE id = $3`, runMs, now, workerID)
	s.mesh().wakeThumbWaiters(outKey)
	if strings.HasPrefix(outKey, "plugin-run:") {
		s.onPluginWorkerJobDone(ctx, jobID, result, logs, runMs)
	}
	return nil
}

// SuspendWorkerJob parks a running job held by workerID under leaseToken
// with its snapshot; it is ErrNotFound for any other caller.
func (s *Service) SuspendWorkerJob(ctx context.Context, jobID, workerID, leaseToken, snapshotB64 string, logs []string) error {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return err
	}
	if workerID == "" || leaseToken == "" {
		return errNotLeased()
	}
	logsB, _ := json.Marshal(logs)
	tag, err := s.DB.Exec(ctx, `UPDATE worker_jobs SET status='suspended', snapshot_b64=$1, logs_json=$2, lease_until='', lease_token=''
		WHERE id=$3 AND worker_id=$4 AND lease_token=$5 AND status='running'`,
		snapshotB64, string(logsB), jobID, workerID, leaseToken)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotLeased()
	}
	return nil
}

// FailWorkerJob fails (or requeues) a running job held by workerID under
// leaseToken; it is ErrNotFound for any other caller.
func (s *Service) FailWorkerJob(ctx context.Context, jobID, workerID, leaseToken, errMsg string, logs []string) error {
	return s.failWorkerJob(ctx, jobID, workerID, leaseToken, errMsg, errMsg, logs)
}

// failWorkerJob records errMsg on the job (admins see it) and publicMsg on
// a plugin run the job belongs to (whoever started the run sees it).
func (s *Service) failWorkerJob(ctx context.Context, jobID, workerID, leaseToken, errMsg, publicMsg string, logs []string) error {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return err
	}
	if workerID == "" || leaseToken == "" {
		return errNotLeased()
	}
	var attempts, maxAttempts int
	var outKey string
	if err := s.DB.QueryRow(ctx, `SELECT attempts, max_attempts, output_key FROM worker_jobs WHERE id=$1 AND worker_id=$2 AND lease_token=$3 AND status='running'`,
		jobID, workerID, leaseToken).Scan(&attempts, &maxAttempts, &outKey); err != nil {
		return errNotLeased()
	}
	logsB, _ := json.Marshal(logs)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	nextStatus := "failed"
	nonRetryable := strings.HasPrefix(outKey, "plugin-run:") || strings.Contains(errMsg, "QuickLook produced no thumbnail") || strings.Contains(errMsg, "unsupported")
	if attempts < maxAttempts && !nonRetryable {
		nextStatus = "queued"
	}
	tag, err := s.DB.Exec(ctx, `UPDATE worker_jobs SET status=$1, error_msg=$2, logs_json=$3, worker_id=CASE WHEN $1='queued' THEN '' ELSE worker_id END,
		finished_at=CASE WHEN $1='failed' THEN $4 ELSE '' END, lease_until='', lease_token=''
		WHERE id=$5 AND worker_id=$6 AND lease_token=$7 AND status='running'`,
		nextStatus, errMsg, string(logsB), now, jobID, workerID, leaseToken)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotLeased()
	}
	_, _ = s.DB.Exec(ctx, `UPDATE worker_nodes SET jobs_failed = jobs_failed + 1, seen_at = $1 WHERE id = $2`, now, workerID)
	if nextStatus == "queued" {
		s.mesh().broadcastJob()
	} else {
		s.mesh().wakeThumbWaiters(outKey)
		if strings.HasPrefix(outKey, "plugin-run:") {
			var runLogs []string
			if publicMsg == errMsg {
				runLogs = logs
			}
			s.onPluginWorkerJobFailed(ctx, jobID, publicMsg, runLogs)
		}
	}
	return nil
}

func (s *Service) RetryWorkerJob(ctx context.Context, jobID string) error {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, `UPDATE worker_jobs SET status='queued', worker_id='', error_msg='', attempts=0, progress=0, finished_at='', lease_until='', lease_token='' WHERE id=$1`, jobID)
	if err == nil {
		s.mesh().broadcastJob()
		go s.tryPushDispatch(jobID)
	}
	return err
}

func (s *Service) CancelWorkerJob(ctx context.Context, jobID string) error {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.DB.Exec(ctx, `UPDATE worker_jobs SET status='cancelled', finished_at=$1, lease_until='', lease_token='' WHERE id=$2 AND status IN ('queued','running','suspended')`, now, jobID)
	return err
}

// WorkerMeshOverview returns live worker nodes, queue summary, and recent jobs for Admin -> Workers.
func (s *Service) WorkerMeshOverview(ctx context.Context) (*WorkerMeshOverview, error) {
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return nil, err
	}
	s.requeueExpiredLeases(ctx)

	out := &WorkerMeshOverview{
		Workers: []WorkerNode{},
		Jobs:    []WorkerJob{},
	}
	workerNames := map[string]string{}
	staleCutoff := time.Now().UTC().Add(-45 * time.Second)

	wrows, err := s.DB.Query(ctx, `SELECT id, name, kind, capabilities_json, local_mounts_json, slots, active_jobs,
		status, cpu_pct, mem_mb, jobs_completed, jobs_failed, avg_run_ms, endpoint_url, platform, started_at, seen_at
		FROM worker_nodes ORDER BY seen_at DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	for wrows.Next() {
		var w WorkerNode
		var capsJSON, mountsJSON string
		if err := wrows.Scan(&w.ID, &w.Name, &w.Kind, &capsJSON, &mountsJSON, &w.Slots, &w.ActiveJobs,
			&w.Status, &w.CPUPct, &w.MemMB, &w.JobsCompleted, &w.JobsFailed, &w.AvgRunMs,
			&w.EndpointURL, &w.Platform, &w.StartedAt, &w.SeenAt); err != nil {
			wrows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(capsJSON), &w.Capabilities)
		_ = json.Unmarshal([]byte(mountsJSON), &w.LocalMounts)
		// Push workers (lambda / firecracker) stay online until paused; pull workers go offline if heartbeat lapses.
		if w.EndpointURL == "" && w.Status != "paused" {
			if seen, err := time.Parse(time.RFC3339Nano, w.SeenAt); err != nil || seen.Before(staleCutoff) {
				w.Status = "offline"
				w.ActiveJobs = 0
			}
		}
		workerNames[w.ID] = w.Name
		out.Summary.TotalWorkers++
		if w.Status == "online" {
			out.Summary.OnlineWorkers++
			out.Summary.TotalSlots += w.Slots
			out.Summary.ActiveJobs += w.ActiveJobs
		}
		out.Workers = append(out.Workers, w)
	}
	wrows.Close()

	// Aggregate job stats
	_ = s.DB.QueryRow(ctx, `SELECT
		COALESCE(SUM(CASE WHEN status='queued' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status='running' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status='done' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END), 0),
		COALESCE(CAST(AVG(CASE WHEN status='done' AND run_ms > 0 THEN run_ms END) AS INTEGER), 0)
		FROM worker_jobs`).Scan(
		&out.Summary.QueuedJobs, &out.Summary.RunningJobs, &out.Summary.DoneJobs, &out.Summary.FailedJobs, &out.Summary.AvgRunMs,
	)

	jrows, err := s.DB.Query(ctx, `SELECT id, dedupe_key, kind, extension_id, op, node_id, file_name,
		required_caps_json, preferred_caps_json, priority, status, worker_id, progress,
		params_json, result_json, error_msg, logs_json, attempts, max_attempts, run_ms,
		created_at, started_at, finished_at
		FROM worker_jobs ORDER BY created_at DESC LIMIT 60`)
	if err != nil {
		return nil, err
	}
	for jrows.Next() {
		var j WorkerJob
		var reqJSON, prefJSON, paramsJSON, resJSON, logsJSON string
		if err := jrows.Scan(&j.ID, &j.DedupeKey, &j.Kind, &j.ExtensionID, &j.Op, &j.NodeID, &j.FileName,
			&reqJSON, &prefJSON, &j.Priority, &j.Status, &j.WorkerID, &j.Progress,
			&paramsJSON, &resJSON, &j.Error, &logsJSON, &j.Attempts, &j.MaxAttempts, &j.RunMs,
			&j.CreatedAt, &j.StartedAt, &j.FinishedAt); err != nil {
			jrows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(reqJSON), &j.RequiredCaps)
		_ = json.Unmarshal([]byte(prefJSON), &j.PreferredCaps)
		_ = json.Unmarshal([]byte(paramsJSON), &j.Params)
		_ = json.Unmarshal([]byte(resJSON), &j.Result)
		_ = json.Unmarshal([]byte(logsJSON), &j.Logs)
		j.WorkerName = workerNames[j.WorkerID]
		out.Jobs = append(out.Jobs, j)
	}
	jrows.Close()

	return out, nil
}

type WarmThumbnailsResult struct {
	Queued        int `json:"queued"`
	AlreadyCached int `json:"already_cached"`
	TotalMedia    int `json:"total_media"`
}

// WarmFolderThumbnails scans a folder (managed or host-mounted) and enqueues
// low-priority background thumbnail jobs for uncached media files so interactive
// viewport thumbnails (priority 90) always preempt bulk warming (priority 20).
func (s *Service) WarmFolderThumbnails(ctx context.Context, a Actor, folderID uuid.UUID, maxEnqueue int) (*WarmThumbnailsResult, error) {
	if maxEnqueue <= 0 || maxEnqueue > 1000 {
		maxEnqueue = 400
	}
	if err := s.EnsureWorkerMesh(ctx); err != nil {
		return nil, err
	}
	res := &WarmThumbnailsResult{}
	cursor := ""
	for {
		page, err := s.Children(ctx, a, folderID, ListOpts{Limit: 2000, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			if item.Kind == "folder" {
				continue
			}
			recipe, ok := ExtensionThumbnailRecipe(item.Name, item.Mime)
			if !ok {
				continue
			}
			res.TotalMedia++
			c, cerr := s.ThumbnailSource(ctx, a, item.ID)
			if cerr != nil || c == nil || c.Key == "" {
				continue
			}
			tkey := thumbObjectKey(c)
			if sz, serr := s.Blob.Size(ctx, tkey); serr == nil && sz > 0 {
				res.AlreadyCached++
				continue
			}
			if res.Queued >= maxEnqueue {
				break
			}
			_, qerr := s.enqueueWorkerJob(ctx, enqueueJobIn{
				DedupeKey:     "thumb:" + tkey,
				Kind:          "thumbnail",
				ExtensionID:   recipe.ExtensionID,
				Op:            recipe.Op,
				NodeID:        item.ID.String(),
				FileName:      c.Name,
				ObjectKey:     c.Key,
				OutputKey:     tkey,
				Mime:          c.Mime,
				FileSize:      c.Size,
				RequiredCaps:  recipe.RequiredCaps,
				PreferredCaps: recipe.PreferredCaps,
				Priority:      20,
				Params:        map[string]any{"width": 512, "format": "webp"},
				Script:        strings.TrimSpace(recipe.Script),
			})
			if qerr == nil {
				res.Queued++
			}
		}
		if res.Queued >= maxEnqueue || page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
	}
	return res, nil
}
