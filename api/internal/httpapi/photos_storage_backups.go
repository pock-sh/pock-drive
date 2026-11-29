package httpapi

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) photosTimeline(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res, err := h.S.Photos(r.Context(), ActorFrom(r.Context()), q.Get("kind"), queryInt(r, "limit"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (h *Server) storageInsights(w http.ResponseWriter, r *http.Request) {
	res, err := h.S.StorageInsights(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (h *Server) storageDedupe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeIDs []string `json:"node_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	ids := make([]uuid.UUID, 0, len(body.NodeIDs))
	for _, s := range body.NodeIDs {
		if id, err := uuid.Parse(strings.TrimSpace(s)); err == nil {
			ids = append(ids, id)
		}
	}
	n, err := h.S.TrashNodesBulk(r.Context(), ActorFrom(r.Context()), ids)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"trashed": n})
}

type BackupConfig struct {
	Enabled       bool   `json:"enabled"`
	IntervalHours int    `json:"interval_hours"`
	Retention     int    `json:"retention"`
	ExternalDir   string `json:"external_dir"`
	LastRunAt     string `json:"last_run_at"`
	LastError     string `json:"last_error"`
}

type BackupSnapshot struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CreatedAt string `json:"created_at"`
	Path      string `json:"path"`
}

func (h *Server) backupsDir() string {
	base := h.Cfg.DataDir
	if base == "" {
		base = "./data"
	}
	return filepath.Join(base, "backups")
}

func (h *Server) loadBackupConfig() BackupConfig {
	cfg := BackupConfig{
		Enabled:       false,
		IntervalHours: 24,
		Retention:     14,
	}
	b, err := os.ReadFile(filepath.Join(h.backupsDir(), "config.json"))
	if err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	if cfg.IntervalHours <= 0 {
		cfg.IntervalHours = 24
	}
	if cfg.Retention <= 0 {
		cfg.Retention = 14
	}
	return cfg
}

func (h *Server) saveBackupConfig(cfg BackupConfig) error {
	dir := h.backupsDir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600)
}

func (h *Server) listBackupSnapshots() []BackupSnapshot {
	dir := h.backupsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []BackupSnapshot{}
	}
	out := make([]BackupSnapshot, 0)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db.gz") {
			continue
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, BackupSnapshot{
				Name:      e.Name(),
				Size:      fi.Size(),
				CreatedAt: fi.ModTime().UTC().Format(time.RFC3339),
				Path:      filepath.Join(dir, e.Name()),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// backupSupport says whether snapshot backups work on this server's
// database: they are a SQLite file copy (VACUUM INTO), so PostgreSQL and a
// remote libSQL database are backed up with their own tools instead.
func (h *Server) backupSupport() (bool, string) {
	if h.S == nil || h.S.DB == nil {
		return false, "Backups need a database."
	}
	switch h.S.DB.Driver() {
	case "sqlite":
		return true, ""
	case "postgres":
		return false, "Snapshot backups are for SQLite databases. This server runs on PostgreSQL: back it up with pg_dump or your database host's backups."
	default:
		return false, "Snapshot backups are for local SQLite databases. This server's database is remote: back it up with its provider's tools."
	}
}

// backupRunMu keeps a manual run and the scheduler from snapshotting at once.
var backupRunMu sync.Mutex

func (h *Server) runSnapshotBackupNow() (*BackupSnapshot, error) {
	if ok, why := h.backupSupport(); !ok {
		return nil, &core.Error{Code: core.ErrNotConfigured, Msg: why}
	}
	backupRunMu.Lock()
	defer backupRunMu.Unlock()
	dir := h.backupsDir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}

	ts := time.Now().UTC().Format("20060102-150405.000")
	name := fmt.Sprintf("pock-snapshot-%s.db.gz", ts)
	dst := filepath.Join(dir, name)
	tmp := dst + ".tmp"

	// A consistent online snapshot (VACUUM INTO), never a copy of the live
	// file: that can be torn mid-write.
	snapDB := filepath.Join(dir, fmt.Sprintf(".snap-%s.db", ts))
	_ = os.Remove(snapDB)
	safeEsc := strings.ReplaceAll(snapDB, "'", "''")
	if _, err := h.S.DB.Exec(context.Background(), fmt.Sprintf("VACUUM INTO '%s'", safeEsc)); err != nil {
		_ = os.Remove(snapDB)
		return nil, fmt.Errorf("snapshot database: %w", err)
	}
	defer os.Remove(snapDB)

	srcF, err := os.Open(snapDB)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	defer srcF.Close()

	outF, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	gz := gzip.NewWriter(outF)
	_, cpErr := io.Copy(gz, srcF)
	cl1 := gz.Close()
	cl2 := outF.Close()
	if cpErr != nil || cl1 != nil || cl2 != nil {
		_ = os.Remove(tmp)
		if cpErr != nil {
			return nil, cpErr
		}
		if cl1 != nil {
			return nil, cl1
		}
		return nil, cl2
	}
	if err := os.Rename(tmp, dst); err != nil {
		return nil, err
	}

	cfg := h.loadBackupConfig()
	if ext := strings.TrimSpace(cfg.ExternalDir); ext != "" {
		if err := os.MkdirAll(ext, 0o750); err == nil {
			if src2, err := os.Open(dst); err == nil {
				if out2, err := os.OpenFile(filepath.Join(ext, name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
					_, _ = io.Copy(out2, src2)
					_ = out2.Close()
				}
				_ = src2.Close()
			}
		}
	}

	snaps := h.listBackupSnapshots()
	if cfg.Retention > 0 && len(snaps) > cfg.Retention {
		for _, old := range snaps[cfg.Retention:] {
			_ = os.Remove(old.Path)
		}
	}

	cfg.LastRunAt = time.Now().UTC().Format(time.RFC3339)
	cfg.LastError = ""
	_ = h.saveBackupConfig(cfg)

	fi, _ := os.Stat(dst)
	var sz int64
	if fi != nil {
		sz = fi.Size()
	}
	return &BackupSnapshot{
		Name:      name,
		Size:      sz,
		CreatedAt: cfg.LastRunAt,
		Path:      dst,
	}, nil
}

func (h *Server) adminListBackups(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || !a.User.IsAdmin() {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	supported, why := h.backupSupport()
	out := map[string]any{
		"config":    h.loadBackupConfig(),
		"snapshots": h.listBackupSnapshots(),
		"dir":       h.backupsDir(),
		"supported": supported,
	}
	if !supported {
		out["unsupported_reason"] = why
	}
	writeJSON(w, 200, out)
}

func (h *Server) adminUpdateBackupConfig(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || !a.User.IsAdmin() {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	var in BackupConfig
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, core.ErrInvalid)
		return
	}
	if ok, why := h.backupSupport(); !ok && in.Enabled {
		h.fail(w, r, &core.Error{Code: core.ErrNotConfigured, Msg: why})
		return
	}
	cur := h.loadBackupConfig()
	cur.Enabled = in.Enabled
	if in.IntervalHours > 0 {
		cur.IntervalHours = in.IntervalHours
	}
	if in.Retention > 0 {
		cur.Retention = in.Retention
	}
	extDir := strings.TrimSpace(in.ExternalDir)
	if extDir != "" {
		cleaned := filepath.Clean(extDir)
		if !filepath.IsAbs(cleaned) || strings.Contains(extDir, "..") {
			h.fail(w, r, core.ErrInvalid)
			return
		}
		for _, blocked := range []string{"/etc", "/System", "/usr", "/bin", "/sbin", "/private/etc", "/var/root"} {
			if cleaned == blocked || strings.HasPrefix(cleaned, blocked+"/") {
				h.fail(w, r, core.ErrForbidden)
				return
			}
		}
		extDir = cleaned
	}
	cur.ExternalDir = extDir
	if err := h.saveBackupConfig(cur); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"config": cur})
}

func (h *Server) adminRunBackup(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || !a.User.IsAdmin() {
		h.fail(w, r, core.ErrForbidden)
		return
	}
	snap, err := h.runSnapshotBackupNow()
	if err != nil {
		cfg := h.loadBackupConfig()
		cfg.LastError = err.Error()
		_ = h.saveBackupConfig(cfg)
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"snapshot":  snap,
		"config":    h.loadBackupConfig(),
		"snapshots": h.listBackupSnapshots(),
	})
}

// backupSchedulerTick is how often the scheduler looks whether a backup is due.
const backupSchedulerTick = 30 * time.Minute

// RunBackupScheduler takes the scheduled snapshot backups (config.json:
// enabled, every interval_hours) until ctx ends; main runs it with the
// server's other background loops. A failed run is kept as last_error, the
// way a manual run's is. On a database snapshots don't support it does
// nothing (the settings say so).
func (h *Server) RunBackupScheduler(ctx context.Context) {
	if ok, _ := h.backupSupport(); !ok {
		return
	}
	first := time.NewTimer(time.Minute)
	defer first.Stop()
	t := time.NewTicker(backupSchedulerTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
		case <-t.C:
		}
		h.runScheduledBackup()
	}
}

// runScheduledBackup takes a backup when one is enabled and due.
func (h *Server) runScheduledBackup() {
	cfg := h.loadBackupConfig()
	if !cfg.Enabled {
		return
	}
	if cfg.LastRunAt != "" {
		if last, err := time.Parse(time.RFC3339, cfg.LastRunAt); err == nil && time.Since(last) < time.Duration(cfg.IntervalHours)*time.Hour {
			return
		}
	}
	if _, err := h.runSnapshotBackupNow(); err != nil {
		cfg = h.loadBackupConfig()
		cfg.LastRunAt = time.Now().UTC().Format(time.RFC3339) // not again before the next interval
		cfg.LastError = err.Error()
		_ = h.saveBackupConfig(cfg)
		if h.Log != nil {
			h.Log.Warn("scheduled backup failed", "err", err)
		}
	}
}
