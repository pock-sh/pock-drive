package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/updater"
)

// GetAutoUpdateConfig loads persisted Smart Auto-Update settings from SQLite,
// falling back to environment defaults if never edited in the UI.
func (s *Service) GetAutoUpdateConfig(ctx context.Context, fallback updater.RuntimeConfig) updater.RuntimeConfig {
	fallback = fallback.Normalized()
	if s.DB == nil {
		return fallback
	}
	if err := s.ensureBranding(ctx); err != nil {
		return fallback
	}
	var raw string
	if err := s.DB.QueryRow(ctx, `SELECT value FROM workspace_settings WHERE key = 'auto_update'`).Scan(&raw); err == nil && strings.TrimSpace(raw) != "" {
		var saved updater.RuntimeConfig
		if json.Unmarshal([]byte(raw), &saved) == nil {
			if saved.Repo == "" {
				saved.Repo = fallback.Repo
			}
			return saved.Normalized()
		}
	}
	return fallback
}

// SaveAutoUpdateConfig persists Smart Auto-Update settings (admin only).
func (s *Service) SaveAutoUpdateConfig(ctx context.Context, a Actor, in updater.RuntimeConfig) (updater.RuntimeConfig, error) {
	if err := requireAdmin(a); err != nil {
		return updater.RuntimeConfig{}, err
	}
	if err := s.ensureBranding(ctx); err != nil {
		return updater.RuntimeConfig{}, err
	}
	norm := in.Normalized()
	b, err := json.Marshal(norm)
	if err != nil {
		return updater.RuntimeConfig{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.DB.Exec(ctx, `INSERT INTO workspace_settings (key, value, updated_at) VALUES ('auto_update', $1, $2)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		string(b), now); err != nil {
		return updater.RuntimeConfig{}, err
	}
	return norm, nil
}

// ActiveWorkCount reports in-progress background jobs, downloads/plugin runs, and worker jobs
// so Smart Auto-Update waits cleanly until nothing is processing before swapping binaries.
func (s *Service) ActiveWorkCount(ctx context.Context) (int, string) {
	if s.DB == nil {
		return 0, ""
	}
	var reasons []string
	total := 0

	var jobN int
	if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM jobs WHERE state = 'running'`).Scan(&jobN); err == nil && jobN > 0 {
		total += jobN
		reasons = append(reasons, fmt.Sprintf("%d background job(s)", jobN))
	}

	var runN int
	if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM plugin_runs WHERE status IN ('queued', 'running')`).Scan(&runN); err == nil && runN > 0 {
		total += runN
		reasons = append(reasons, fmt.Sprintf("%d active plugin/download run(s)", runN))
	}

	var wjN int
	if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM worker_jobs WHERE status IN ('queued', 'claimed', 'running')`).Scan(&wjN); err == nil && wjN > 0 {
		total += wjN
		reasons = append(reasons, fmt.Sprintf("%d worker job(s)", wjN))
	}

	return total, strings.Join(reasons, ", ")
}
