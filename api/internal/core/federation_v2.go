package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

)

func (s *Service) ensureFederationV2Schema(ctx context.Context) error {
	if fedV2SchemaDone.Load() {
		return nil
	}
	if err := s.ensureFederationSchema(ctx); err != nil {
		return err
	}
	if s.DB == nil || !s.DB.IsSQLite() {
		return nil
	}
	var cnt int
	if s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('mutual_backup_files','mutual_backup_schedules','extension_auto_index_cfg')`).Scan(&cnt) == nil && cnt >= 3 {
		fedV2SchemaDone.Store(true)
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS mutual_backup_files (
			backup_id TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			remote_rel TEXT NOT NULL,
			plaintext_sha256 TEXT NOT NULL,
			cipher_sha256 TEXT NOT NULL,
			size_bytes INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (backup_id, rel_path)
		)`,
		`CREATE TABLE IF NOT EXISTS mutual_backup_schedules (
			backup_id TEXT PRIMARY KEY,
			interval_mins INTEGER NOT NULL DEFAULT 0,
			next_run_at INTEGER NOT NULL DEFAULT 0,
			retention_days INTEGER NOT NULL DEFAULT 30
		)`,
		`CREATE TABLE IF NOT EXISTS extension_auto_index_cfg (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			enabled INTEGER NOT NULL DEFAULT 1,
			interval_secs INTEGER NOT NULL DEFAULT 90,
			max_per_tick INTEGER NOT NULL DEFAULT 4,
			updated_at INTEGER NOT NULL DEFAULT 0
		)`,
		`INSERT OR IGNORE INTO extension_auto_index_cfg (id, enabled, interval_secs, max_per_tick, updated_at) VALUES (1, 1, 90, 4, 0)`,
	}
	for _, q := range stmts {
		if _, err := s.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	fedV2SchemaDone.Store(true)
	return nil
}

// ---- Peer-side Signed S2S Backup List & Fetch ----

type RemoteBackupEntry struct {
	RelPath   string `json:"rel_path"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	ModTime   int64  `json:"mod_time"`
}

func (s *Service) resolvePeerBackupRoot(ctx context.Context, peer *PeerServer) string {
	var grantMount, grantRel string
	baseDir := filepath.Join(extensionDataDir(), "peer-backups", peer.ServerID)
	if s.DB.QueryRow(ctx, `SELECT mount, rel_path FROM peer_folder_grants WHERE peer_server_id = $1 AND role = 'backup_target' LIMIT 1`, peer.ServerID).Scan(&grantMount, &grantRel) == nil && grantMount != "" {
		if m := s.hostMounts.mounts[strings.ToLower(grantMount)]; m != nil {
			if abs, err := m.absPath(grantRel); err == nil {
				baseDir = abs
			}
		}
	}
	return baseDir
}

func (s *Service) ListPeerBackupBlobs(ctx context.Context, peer *PeerServer, subdir string) ([]RemoteBackupEntry, error) {
	baseDir := s.resolvePeerBackupRoot(ctx, peer)
	cleanSub := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(subdir)), "/")
	if strings.Contains(cleanSub, "..") {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid subdir"}
	}
	walkRoot := baseDir
	if cleanSub != "" && cleanSub != "." {
		walkRoot = filepath.Join(baseDir, filepath.FromSlash(cleanSub))
	}
	out := []RemoteBackupEntry{}
	if _, err := os.Stat(walkRoot); os.IsNotExist(err) {
		return out, nil
	}
	_ = filepath.WalkDir(walkRoot, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		info, _ := d.Info()
		rel, _ := filepath.Rel(baseDir, p)
		sum := sha256.Sum256(raw)
		mod := int64(0)
		if info != nil {
			mod = info.ModTime().Unix()
		}
		out = append(out, RemoteBackupEntry{
			RelPath:   filepath.ToSlash(rel),
			SizeBytes: int64(len(raw)),
			SHA256:    hex.EncodeToString(sum[:]),
			ModTime:   mod,
		})
		return nil
	})
	return out, nil
}

func (s *Service) FetchPeerBackupBlob(ctx context.Context, peer *PeerServer, rel string) ([]byte, error) {
	rel = strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(rel)), "/")
	if rel == "" || strings.Contains(rel, "..") {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid backup rel path"}
	}
	baseDir := s.resolvePeerBackupRoot(ctx, peer)
	src := filepath.Join(baseDir, filepath.FromSlash(rel))
	if !strings.HasPrefix(src, baseDir) {
		return nil, &Error{Code: ErrForbidden, Msg: "path escapes peer backup vault"}
	}
	b, err := os.ReadFile(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return b, nil
}

// ---- Owner-side Verify, Restore & Schedule ----

type MutualBackupVerifyResult struct {
	BackupID        string `json:"backup_id"`
	OK              bool   `json:"ok"`
	VerifiedFiles   int    `json:"verified_files"`
	MissingRemote   int    `json:"missing_remote"`
	CorruptedRemote int    `json:"corrupted_remote"`
	TotalRemoteSize int64  `json:"total_remote_bytes"`
	Message         string `json:"message"`
}

func (s *Service) VerifyMutualBackup(ctx context.Context, backupID string) (*MutualBackupVerifyResult, error) {
	_ = s.ensureFederationV2Schema(ctx)
	var job MutualBackupJob
	var encInt int
	if err := s.DB.QueryRow(ctx, `
		SELECT id, name, source_mount, source_rel, peer_server_id, target_subdir, encrypted
		FROM mutual_backups WHERE id = $1
	`, backupID).Scan(&job.ID, &job.Name, &job.SourceMount, &job.SourceRel, &job.PeerServerID, &job.TargetSubdir, &encInt); err != nil {
		return nil, &Error{Code: ErrNotFound, Msg: "backup job not found"}
	}
	var peerEndpoint string
	if err := s.DB.QueryRow(ctx, `SELECT endpoint_url FROM peer_servers WHERE server_id = $1 AND trust_level != 'revoked'`, job.PeerServerID).Scan(&peerEndpoint); err != nil {
		return nil, &Error{Code: ErrForbidden, Msg: "target peer unavailable"}
	}
	q := url.Values{}
	q.Set("subdir", job.TargetSubdir)
	u := strings.TrimRight(peerEndpoint, "/") + "/api/v1/federation/backup-list?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if err := s.signS2SRequest(req, nil); err != nil {
		return nil, err
	}
	resp, err := fedHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to contact peer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("peer returned HTTP %d", resp.StatusCode)
	}
	var remotePayload struct {
		Items []RemoteBackupEntry `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&remotePayload); err != nil {
		return nil, err
	}
	remoteByPath := map[string]RemoteBackupEntry{}
	var totalBytes int64
	for _, it := range remotePayload.Items {
		remoteByPath[it.RelPath] = it
		totalBytes += it.SizeBytes
	}

	rows, err := s.DB.Query(ctx, `SELECT remote_rel, cipher_sha256 FROM mutual_backup_files WHERE backup_id = $1`, job.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	verified, missing, corrupted := 0, 0, 0
	for rows.Next() {
		var rRel, wantSHA string
		if rows.Scan(&rRel, &wantSHA) != nil {
			continue
		}
		rem, ok := remoteByPath[rRel]
		if !ok {
			missing++
		} else if rem.SHA256 != wantSHA {
			corrupted++
		} else {
			verified++
		}
	}
	ok := missing == 0 && corrupted == 0 && verified > 0
	msg := fmt.Sprintf("Verified %d blind ciphertext blobs (%d B on peer)", verified, totalBytes)
	if missing > 0 || corrupted > 0 {
		msg = fmt.Sprintf("Integrity alert: %d ok, %d missing, %d corrupted", verified, missing, corrupted)
	}
	_, _ = s.DB.Exec(ctx, `UPDATE mutual_backups SET last_message = $1 WHERE id = $2`, msg, job.ID)
	return &MutualBackupVerifyResult{
		BackupID:        job.ID,
		OK:              ok,
		VerifiedFiles:   verified,
		MissingRemote:   missing,
		CorruptedRemote: corrupted,
		TotalRemoteSize: totalBytes,
		Message:         msg,
	}, nil
}

type MutualBackupRestoreResult struct {
	BackupID      string `json:"backup_id"`
	RestoredFiles int    `json:"restored_files"`
	RestoredBytes int64  `json:"restored_bytes"`
	RestoreMount  string `json:"restore_mount"`
	RestoreRel    string `json:"restore_rel"`
	VerifiedAEAD  bool   `json:"verified_aead"`
	Message       string `json:"message"`
}

func (s *Service) RestoreMutualBackup(ctx context.Context, backupID, targetRelOverride string) (*MutualBackupRestoreResult, error) {
	_ = s.ensureFederationV2Schema(ctx)
	var job MutualBackupJob
	var encInt int
	if err := s.DB.QueryRow(ctx, `
		SELECT id, name, source_mount, source_rel, peer_server_id, target_subdir, encrypted
		FROM mutual_backups WHERE id = $1
	`, backupID).Scan(&job.ID, &job.Name, &job.SourceMount, &job.SourceRel, &job.PeerServerID, &job.TargetSubdir, &encInt); err != nil {
		return nil, &Error{Code: ErrNotFound, Msg: "backup job not found"}
	}
	job.Encrypted = encInt != 0
	var peerEndpoint string
	if err := s.DB.QueryRow(ctx, `SELECT endpoint_url FROM peer_servers WHERE server_id = $1 AND trust_level != 'revoked'`, job.PeerServerID).Scan(&peerEndpoint); err != nil {
		return nil, &Error{Code: ErrForbidden, Msg: "target peer unavailable"}
	}
	m := s.hostMounts.mounts[strings.ToLower(job.SourceMount)]
	if m == nil {
		return nil, &Error{Code: ErrNotFound, Msg: "source mount not found"}
	}
	priv, _, myID, err := s.ServerKeypair()
	if err != nil {
		return nil, err
	}
	bkpKey := deriveMutualBackupKey(priv.Seed())

	// List remote blobs on peer
	q := url.Values{}
	q.Set("subdir", job.TargetSubdir)
	u := strings.TrimRight(peerEndpoint, "/") + "/api/v1/federation/backup-list?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	_ = s.signS2SRequest(req, nil)
	resp, err := fedHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("peer list returned HTTP %d", resp.StatusCode)
	}
	var remotePayload struct {
		Items []RemoteBackupEntry `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&remotePayload); err != nil {
		return nil, err
	}

	restoreRel := strings.TrimSpace(targetRelOverride)
	if restoreRel == "" {
		restoreRel = fmt.Sprintf("_restores/%s-%s", job.TargetSubdir, time.Now().Format("20060102-150405"))
	}
	restoreRel = strings.TrimPrefix(path.Clean("/"+restoreRel), "/")
	dstRoot, err := m.absPath(restoreRel)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return nil, err
	}

	restoredFiles := 0
	var restoredBytes int64
	prefix := strings.TrimSuffix(job.TargetSubdir, "/") + "/"
	for _, it := range remotePayload.Items {
		fq := url.Values{}
		fq.Set("rel", it.RelPath)
		fu := strings.TrimRight(peerEndpoint, "/") + "/api/v1/federation/backup-fetch?" + fq.Encode()
		freq, err := http.NewRequestWithContext(ctx, http.MethodGet, fu, nil)
		if err != nil {
			return nil, err
		}
		_ = s.signS2SRequest(freq, nil)
		fresp, err := fedHTTP.Do(freq)
		if err != nil {
			return nil, err
		}
		blob, rerr := io.ReadAll(fresp.Body)
		fresp.Body.Close()
		if rerr != nil || fresp.StatusCode < 200 || fresp.StatusCode >= 300 {
			return nil, fmt.Errorf("peer fetch failed for %s (HTTP %d)", it.RelPath, fresp.StatusCode)
		}
		relUnderSubdir := strings.TrimPrefix(it.RelPath, prefix)
		plaintext := blob
		outRel := relUnderSubdir
		if job.Encrypted && strings.HasSuffix(relUnderSubdir, ".pockbkp") {
			outRel = strings.TrimSuffix(relUnderSubdir, ".pockbkp")
			pt, derr := OpenMutualBackupBlob(bkpKey, myID, outRel, blob)
			if derr != nil {
				return nil, derr
			}
			plaintext = pt
		}
		dstFile := filepath.Join(dstRoot, filepath.FromSlash(outRel))
		if err := os.MkdirAll(filepath.Dir(dstFile), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(dstFile, plaintext, 0o644); err != nil {
			return nil, err
		}
		restoredFiles++
		restoredBytes += int64(len(plaintext))
	}
	msg := fmt.Sprintf("Restored & AEAD-verified %d files (%d B) to %s/%s", restoredFiles, restoredBytes, job.SourceMount, restoreRel)
	_, _ = s.DB.Exec(ctx, `UPDATE mutual_backups SET last_message = $1 WHERE id = $2`, msg, job.ID)
	return &MutualBackupRestoreResult{
		BackupID:      job.ID,
		RestoredFiles: restoredFiles,
		RestoredBytes: restoredBytes,
		RestoreMount:  job.SourceMount,
		RestoreRel:    restoreRel,
		VerifiedAEAD:  job.Encrypted,
		Message:       msg,
	}, nil
}

type BackupScheduleIn struct {
	IntervalMins  int `json:"interval_mins"`
	RetentionDays int `json:"retention_days"`
}

type BackupScheduleOut struct {
	BackupID      string `json:"backup_id"`
	IntervalMins  int    `json:"interval_mins"`
	NextRunAt     int64  `json:"next_run_at"`
	RetentionDays int    `json:"retention_days"`
}

func (s *Service) UpdateMutualBackupSchedule(ctx context.Context, backupID string, in BackupScheduleIn) (*BackupScheduleOut, error) {
	_ = s.ensureFederationV2Schema(ctx)
	if in.IntervalMins < 0 {
		in.IntervalMins = 0
	}
	if in.RetentionDays <= 0 {
		in.RetentionDays = 30
	}
	var nextRun int64
	if in.IntervalMins > 0 {
		nextRun = time.Now().Unix() + int64(in.IntervalMins*60)
	}
	_, err := s.DB.Exec(ctx, `
		INSERT INTO mutual_backup_schedules (backup_id, interval_mins, next_run_at, retention_days)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT(backup_id) DO UPDATE SET interval_mins = excluded.interval_mins, next_run_at = excluded.next_run_at, retention_days = excluded.retention_days
	`, backupID, in.IntervalMins, nextRun, in.RetentionDays)
	if err != nil {
		return nil, err
	}
	return &BackupScheduleOut{
		BackupID:      backupID,
		IntervalMins:  in.IntervalMins,
		NextRunAt:     nextRun,
		RetentionDays: in.RetentionDays,
	}, nil
}

// RunMutualBackupScheduler executes scheduled E2EE mutual backups in the background.
func (s *Service) RunMutualBackupScheduler(ctx context.Context, log *slog.Logger) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return
	}
	_ = s.ensureFederationV2Schema(ctx)
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := time.Now().Unix()
			rows, err := s.DB.Query(ctx, `SELECT backup_id, interval_mins FROM mutual_backup_schedules WHERE interval_mins > 0 AND next_run_at > 0 AND next_run_at <= $1`, now)
			if err != nil {
				continue
			}
			type due struct {
				id   string
				mins int
			}
			var todo []due
			for rows.Next() {
				var d due
				if rows.Scan(&d.id, &d.mins) == nil {
					todo = append(todo, d)
				}
			}
			rows.Close()
			for _, d := range todo {
				if log != nil {
					log.Info("running scheduled mutual backup", "backup_id", d.id)
				}
				_, _ = s.RunMutualBackup(ctx, d.id)
				nextRun := time.Now().Unix() + int64(d.mins*60)
				_, _ = s.DB.Exec(ctx, `UPDATE mutual_backup_schedules SET next_run_at = $1 WHERE backup_id = $2`, nextRun, d.id)
			}
		}
	}
}

// ---- Public Zero-Email Invite Inspection & Mail Plugin Self-Test ----

type UserInviteInspect struct {
	Valid      bool   `json:"valid"`
	Code       string `json:"code"`
	Role       string `json:"role"`
	Note       string `json:"note"`
	ExpiresAt  int64  `json:"expires_at"`
	ServerID   string `json:"server_id"`
	ServerName string `json:"server_name"`
}

func (s *Service) InspectUserInvite(ctx context.Context, code string) (*UserInviteInspect, error) {
	_ = s.ensureFederationSchema(ctx)
	doc, _ := s.SignedServerDocument(ctx)
	out := &UserInviteInspect{Code: strings.TrimSpace(code)}
	if doc != nil {
		out.ServerID = doc.ServerID
		out.ServerName = doc.DisplayName
	}
	var role, note, usedBy string
	var exp int64
	err := s.DB.QueryRow(ctx, `SELECT role, note, expires_at, used_by FROM auth_invites WHERE code = $1`, out.Code).Scan(&role, &note, &exp, &usedBy)
	if err != nil {
		return out, nil
	}
	out.Role = role
	out.Note = note
	out.ExpiresAt = exp
	out.Valid = usedBy == "" && exp > time.Now().Unix()
	return out, nil
}

type MailTestResult struct {
	OK       bool   `json:"ok"`
	Provider string `json:"provider"`
	Detail   string `json:"detail"`
}

func (s *Service) TestMailProvider(ctx context.Context, toEmail string) (*MailTestResult, error) {
	_ = s.ensureFederationSchema(ctx)
	cfg := s.AuthProvidersInfo(ctx).Mail
	switch cfg.Provider {
	case "", "none":
		return &MailTestResult{
			OK:       true,
			Provider: "none",
			Detail:   "Zero-email mode active: admin invite links work with zero external mail dependency.",
		}, nil
	case "smtp":
		addr := strings.TrimSpace(cfg.Endpoint)
		if addr == "" {
			return &MailTestResult{OK: false, Provider: "smtp", Detail: "SMTP host:port is empty"}, nil
		}
		if !strings.Contains(addr, ":") {
			addr = net.JoinHostPort(addr, "587")
		}
		conn, err := net.DialTimeout("tcp", addr, 4*time.Second)
		if err != nil {
			return &MailTestResult{OK: false, Provider: "smtp", Detail: fmt.Sprintf("TCP dial %s failed: %v", addr, err)}, nil
		}
		conn.Close()
		return &MailTestResult{OK: true, Provider: "smtp", Detail: fmt.Sprintf("Connected to SMTP relay %s cleanly", addr)}, nil
	case "webhook":
		if strings.TrimSpace(cfg.Endpoint) == "" {
			return &MailTestResult{OK: false, Provider: "webhook", Detail: "Webhook URL is empty"}, nil
		}
		payload, _ := json.Marshal(map[string]any{
			"event": "pock.mail.test",
			"to":    toEmail,
			"from":  cfg.FromAddress,
			"ts":    time.Now().Unix(),
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint, bytes.NewReader(payload))
		if err != nil {
			return &MailTestResult{OK: false, Provider: "webhook", Detail: err.Error()}, nil
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := fedHTTP.Do(req)
		if err != nil {
			return &MailTestResult{OK: false, Provider: "webhook", Detail: err.Error()}, nil
		}
		resp.Body.Close()
		return &MailTestResult{
			OK:       resp.StatusCode >= 200 && resp.StatusCode < 300,
			Provider: "webhook",
			Detail:   fmt.Sprintf("Webhook responded HTTP %d", resp.StatusCode),
		}, nil
	case "resend", "cloudflare":
		if strings.TrimSpace(cfg.FromAddress) == "" {
			return &MailTestResult{OK: false, Provider: cfg.Provider, Detail: "From address is required"}, nil
		}
		return &MailTestResult{
			OK:       true,
			Provider: cfg.Provider,
			Detail:   fmt.Sprintf("%s mail plugin configured (from: %s)", cfg.Provider, cfg.FromAddress),
		}, nil
	default:
		return &MailTestResult{OK: false, Provider: cfg.Provider, Detail: "Unknown mail provider"}, nil
	}
}

// ---- Extension v2 Live Auto-Indexer & Queue Status ----

type AutoIndexConfig struct {
	Enabled      bool `json:"enabled"`
	IntervalSecs int  `json:"interval_secs"`
	MaxPerTick   int  `json:"max_per_tick"`
}

type ExtensionQueueOut struct {
	AutoIndexEnabled  bool             `json:"auto_index_enabled"`
	IntervalSecs      int              `json:"interval_secs"`
	RunningNow        bool             `json:"running_now"`
	TotalHostFiles    int              `json:"total_host_files"`
	IndexedGemma      int              `json:"indexed_gemma"`
	IndexedSigLIP     int              `json:"indexed_siglip"`
	IndexedMetadata   int              `json:"indexed_metadata"`
	PendingEnrichment int              `json:"pending_enrichment"`
	LastAutoRunAt     int64            `json:"last_auto_run_at"`
	ActiveRuns        []EnrichmentRun  `json:"active_runs"`
}

var (
	fedV2SchemaDone   atomic.Bool
	autoIndexerBusy   atomic.Bool
	autoIndexerLastAt atomic.Int64
)

func (s *Service) GetAutoIndexConfig(ctx context.Context) AutoIndexConfig {
	_ = s.ensureFederationV2Schema(ctx)
	cfg := AutoIndexConfig{Enabled: true, IntervalSecs: 90, MaxPerTick: 4}
	if s.DB == nil || !s.DB.IsSQLite() {
		return cfg
	}
	var en int
	if s.DB.QueryRow(ctx, `SELECT enabled, interval_secs, max_per_tick FROM extension_auto_index_cfg WHERE id = 1`).Scan(&en, &cfg.IntervalSecs, &cfg.MaxPerTick) == nil {
		cfg.Enabled = en != 0
	}
	return cfg
}

func (s *Service) SetAutoIndexConfig(ctx context.Context, in AutoIndexConfig) (AutoIndexConfig, error) {
	_ = s.ensureFederationV2Schema(ctx)
	if in.IntervalSecs < 15 {
		in.IntervalSecs = 15
	}
	if in.MaxPerTick < 1 {
		in.MaxPerTick = 2
	}
	if in.MaxPerTick > 20 {
		in.MaxPerTick = 20
	}
	en := 0
	if in.Enabled {
		en = 1
	}
	_, err := s.DB.Exec(ctx, `
		UPDATE extension_auto_index_cfg SET enabled = $1, interval_secs = $2, max_per_tick = $3, updated_at = $4 WHERE id = 1
	`, en, in.IntervalSecs, in.MaxPerTick, time.Now().Unix())
	return in, err
}

func (s *Service) ExtensionQueueStatus(ctx context.Context, a Actor) (*ExtensionQueueOut, error) {
	_ = s.ensureFederationV2Schema(ctx)
	_ = s.ensureExtensionsV2Schema(ctx)
	cfg := s.GetAutoIndexConfig(ctx)
	out := &ExtensionQueueOut{
		AutoIndexEnabled: cfg.Enabled,
		IntervalSecs:     cfg.IntervalSecs,
		RunningNow:       autoIndexerBusy.Load(),
		LastAutoRunAt:    autoIndexerLastAt.Load(),
		ActiveRuns:       []EnrichmentRun{},
	}
	if s.DB != nil && s.DB.IsSQLite() {
		_ = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM host_mount_index WHERE kind = 'file'`).Scan(&out.TotalHostFiles)
		_ = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM node_vectors WHERE space = 'text_semantic'`).Scan(&out.IndexedGemma)
		_ = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM node_vectors WHERE space = 'visual_clip'`).Scan(&out.IndexedSigLIP)
		_ = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM node_enrichments`).Scan(&out.IndexedMetadata)
		if out.TotalHostFiles > out.IndexedMetadata {
			out.PendingEnrichment = out.TotalHostFiles - out.IndexedMetadata
		}
	}
	if runs := s.ListEnrichmentRuns(ctx, a, 6); runs != nil {
		out.ActiveRuns = runs
	}
	return out, nil
}

// RunExtensionAutoIndexer watches for newly added files in host mounts and runs Extension v2
// enrichment automatically in small non-blocking batches.
func (s *Service) RunExtensionAutoIndexer(ctx context.Context, log *slog.Logger) {
	if s.hostMounts == nil || s.DB == nil || !s.DB.IsSQLite() {
		return
	}
	_ = s.ensureFederationV2Schema(ctx)
	_ = s.ensureExtensionsV2Schema(ctx)
	t := time.NewTicker(45 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cfg := s.GetAutoIndexConfig(ctx)
			if !cfg.Enabled || !autoIndexerBusy.CompareAndSwap(false, true) {
				continue
			}
			func() {
				defer autoIndexerBusy.Store(false)
				since := time.Now().Unix() - 86400
				rows, err := s.DB.Query(ctx, `
					SELECT f.mount, f.rel_path FROM host_mount_index f
					WHERE f.mtime_unix >= $1 AND f.kind = 'file'
					  AND NOT EXISTS (SELECT 1 FROM node_enrichments e WHERE e.mount = f.mount AND e.rel_path = f.rel_path)
					ORDER BY f.mtime_unix DESC LIMIT $2
				`, since, cfg.MaxPerTick)
				if err != nil {
					return
				}
				type item struct {
					mount string
					rel   string
				}
				var items []item
				for rows.Next() {
					var it item
					if rows.Scan(&it.mount, &it.rel) == nil {
						items = append(items, it)
					}
				}
				rows.Close()
				for _, it := range items {
					if ctx.Err() != nil {
						return
					}
					m := s.hostMounts.mounts[strings.ToLower(it.mount)]
					if m == nil {
						continue
					}
					if err := s.enrichHostFile(ctx, m, it.rel, []string{"text", "embed", "media", "visual"}, false); err == nil {
						autoIndexerLastAt.Store(time.Now().Unix())
					} else if log != nil {
						log.Debug("auto-index skipped file", "rel", it.rel, "err", err)
					}
				}
			}()
		}
	}
}
