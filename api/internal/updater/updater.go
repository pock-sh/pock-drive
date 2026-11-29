package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Stamped at build time via -ldflags="-X github.com/pock-sh/pock-drive/api/internal/updater.Version=... -X ...Commit=..."
var (
	Version = "0.4.0"
	Commit  = "dev"
)

const DefaultRepo = "pock-sh/pock-drive"

// RestartHook can be set by cmd/drive-api to restart the OS service after atomic binary replacement.
var RestartHook func() error

// RuntimeConfig controls background auto-update behavior (persisted in SQLite workspace_settings).
type RuntimeConfig struct {
	Enabled              bool   `json:"auto_update"`
	Channel              string `json:"channel"`                // "stable" | "nightly"
	WaitForIdle          bool   `json:"wait_for_idle"`          // wait for zero active requests/jobs/downloads before swap
	CheckIntervalMinutes int    `json:"check_interval_minutes"` // poll interval (ETag 304 uses 0 GitHub quota)
	Repo                 string `json:"repo,omitempty"`
}

func (c RuntimeConfig) Normalized() RuntimeConfig {
	out := c
	out.Channel = strings.ToLower(strings.TrimSpace(out.Channel))
	if out.Channel != "nightly" {
		out.Channel = "stable"
	}
	if out.CheckIntervalMinutes <= 0 {
		if out.Channel == "nightly" {
			out.CheckIntervalMinutes = 5
		} else {
			out.CheckIntervalMinutes = 15
		}
	}
	if out.CheckIntervalMinutes < 1 {
		out.CheckIntervalMinutes = 1
	}
	if out.CheckIntervalMinutes > 1440 {
		out.CheckIntervalMinutes = 1440
	}
	if strings.TrimSpace(out.Repo) == "" {
		out.Repo = DefaultRepo
	}
	return out
}

// ActivityFunc inspects live server work (active HTTP uploads/downloads, jobs, plugin runs).
type ActivityFunc func(ctx context.Context) (busy int, reason string)

// Status describes both the release state and live Smart Auto-Update phase.
type Status struct {
	CurrentVersion       string `json:"current_version"`
	CurrentCommit        string `json:"current_commit,omitempty"`
	LatestVersion        string `json:"latest_version"`
	LatestCommit         string `json:"latest_commit,omitempty"`
	UpdateAvailable      bool   `json:"update_available"`
	ReleaseURL           string `json:"release_url,omitempty"`
	AssetName            string `json:"asset_name,omitempty"`
	AssetURL             string `json:"asset_url,omitempty"`
	ChecksumURL          string `json:"checksum_url,omitempty"`
	Notes                string `json:"notes,omitempty"`
	CheckedAt            string `json:"checked_at"`
	AutoUpdate           bool   `json:"auto_update"`
	Channel              string `json:"channel"`
	WaitForIdle          bool   `json:"wait_for_idle"`
	CheckIntervalMinutes int    `json:"check_interval_minutes"`
	Phase                string `json:"phase"` // idle | checking | downloading | verifying | staged_waiting_idle | applying | restarting | error
	StagedVersion        string `json:"staged_version,omitempty"`
	BusyCount            int    `json:"busy_count"`
	BusyReason           string `json:"busy_reason,omitempty"`
	LastError            string `json:"last_error,omitempty"`
	Platform             string `json:"platform"`
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"html_url"`
	Body        string    `json:"body"`
	PublishedAt string    `json:"published_at"`
	Assets      []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

var commitRe = regexp.MustCompile(`(?i)(?:commit|sha)[:\s` + "`" + `]+([0-9a-f]{7,40})`)

var (
	etagMu         sync.Mutex
	lastETag       = map[string]string{}
	lastRel        = map[string]*ghRelease{}
	lastRelChecked = map[string]time.Time{}
)

// ExpectedAssetName returns the GitHub Release filename for this OS/arch.
func ExpectedAssetName() string {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	return fmt.Sprintf("pock-drive-%s-%s%s", runtime.GOOS, runtime.GOARCH, ext)
}

// CleanupOldBinary removes leftover .old / .prev / .staged files once the new binary is running cleanly.
func CleanupOldBinary() {
	if exe, err := executablePath(); err == nil {
		_ = os.Remove(exe + ".old")
		_ = os.Remove(exe + ".prev")
	}
}

func executablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return exe, nil
}

func extractCommit(rel ghRelease) string {
	for _, src := range []string{rel.Name, rel.Body, rel.TagName} {
		if m := commitRe.FindStringSubmatch(src); len(m) >= 2 {
			c := strings.ToLower(m[1])
			if len(c) > 7 {
				c = c[:7]
			}
			return c
		}
	}
	return ""
}

func fetchRelease(ctx context.Context, repo, channel string, force bool) (*ghRelease, bool, error) {
	if strings.TrimSpace(repo) == "" {
		repo = DefaultRepo
	}
	endpoint := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
	if channel == "nightly" {
		endpoint = fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/nightly", repo)
	}
	cacheKey := repo + "|" + channel

	etagMu.Lock()
	cached := lastRel[cacheKey]
	cachedETag := lastETag[cacheKey]
	checkedAt := lastRelChecked[cacheKey]
	etagMu.Unlock()

	if !force && cached != nil && time.Since(checkedAt) < 2*time.Minute {
		return cached, false, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "pock-drive/"+Version)
	if cachedETag != "" && cached != nil {
		req.Header.Set("If-None-Match", cachedETag)
	}

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && cached != nil {
		etagMu.Lock()
		lastRelChecked[cacheKey] = time.Now()
		etagMu.Unlock()
		return cached, false, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, true, nil
	}
	if resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("github releases API returned %d", resp.StatusCode)
	}

	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return nil, false, err
	}
	etagMu.Lock()
	if et := strings.TrimSpace(resp.Header.Get("ETag")); et != "" {
		lastETag[cacheKey] = et
	}
	lastRel[cacheKey] = &rel
	lastRelChecked[cacheKey] = time.Now()
	etagMu.Unlock()
	return &rel, false, nil
}

// Check queries GitHub Releases for the requested channel using ETag caching.
func Check(ctx context.Context, repo string, autoUpdate, force bool) (*Status, error) {
	return CheckChannel(ctx, RuntimeConfig{Enabled: autoUpdate, Channel: "stable", WaitForIdle: true, Repo: repo}.Normalized(), force)
}

func CheckChannel(ctx context.Context, cfg RuntimeConfig, force bool) (*Status, error) {
	cfg = cfg.Normalized()
	rel, notFound, err := fetchRelease(ctx, cfg.Repo, cfg.Channel, force)
	if err != nil {
		return nil, err
	}

	curVer := NormalizeVersion(Version)
	curCommit := strings.ToLower(strings.TrimSpace(Commit))
	if len(curCommit) > 7 {
		curCommit = curCommit[:7]
	}

	base := &Status{
		CurrentVersion:       curVer,
		CurrentCommit:        curCommit,
		LatestVersion:        curVer,
		LatestCommit:         curCommit,
		UpdateAvailable:      false,
		ReleaseURL:           fmt.Sprintf("https://github.com/%s/releases", cfg.Repo),
		CheckedAt:            time.Now().UTC().Format(time.RFC3339),
		AutoUpdate:           cfg.Enabled,
		Channel:              cfg.Channel,
		WaitForIdle:          cfg.WaitForIdle,
		CheckIntervalMinutes: cfg.CheckIntervalMinutes,
		Phase:                "idle",
		Platform:             runtime.GOOS + "/" + runtime.GOARCH,
	}
	if notFound || rel == nil {
		return base, nil
	}

	want := ExpectedAssetName()
	wantSHA := want + ".sha256"
	var assetURL, checksumURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case want:
			assetURL = a.BrowserDownloadURL
		case wantSHA:
			checksumURL = a.BrowserDownloadURL
		}
	}

	latestVer := NormalizeVersion(rel.TagName)
	latestCommit := extractCommit(*rel)
	updateAvail := false
	if cfg.Channel == "nightly" {
		if latestCommit != "" && curCommit != "" && curCommit != "dev" {
			updateAvail = latestCommit != curCommit
		} else if latestCommit != "" && curCommit == "dev" {
			updateAvail = true
		} else if CompareSemver(latestVer, curVer) > 0 {
			updateAvail = true
		}
	} else {
		updateAvail = CompareSemver(latestVer, curVer) > 0
	}

	notes := strings.TrimSpace(rel.Body)
	if len(notes) > 1200 {
		notes = notes[:1200] + "…"
	}

	base.LatestVersion = latestVer
	base.LatestCommit = latestCommit
	base.UpdateAvailable = updateAvail
	base.ReleaseURL = rel.HTMLURL
	base.AssetName = want
	base.AssetURL = assetURL
	base.ChecksumURL = checksumURL
	base.Notes = notes
	return base, nil
}

// Stage downloads, SHA-256 verifies, and pre-flight self-tests the update binary into `<exe>.staged`
// without interrupting the running server.
func Stage(ctx context.Context, st *Status) (string, error) {
	if st == nil || !st.UpdateAvailable {
		return "", nil
	}
	if st.AssetURL == "" {
		return "", fmt.Errorf("release %s does not include asset %s", st.LatestVersion, st.AssetName)
	}
	exe, err := executablePath()
	if err != nil {
		return "", fmt.Errorf("locate executable: %w", err)
	}

	client := &http.Client{Timeout: 5 * time.Minute}

	// Optional SHA-256 sidecar verification
	var expectedHash string
	if st.ChecksumURL != "" {
		if req, err := http.NewRequestWithContext(ctx, http.MethodGet, st.ChecksumURL, nil); err == nil {
			req.Header.Set("User-Agent", "pock-drive/"+Version)
			if resp, err := client.Do(req); err == nil {
				if resp.StatusCode == http.StatusOK {
					raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
					fields := strings.Fields(string(raw))
					if len(fields) > 0 && len(fields[0]) == 64 {
						expectedHash = strings.ToLower(fields[0])
					}
				}
				resp.Body.Close()
			}
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, st.AssetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "pock-drive/"+Version)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download update: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download update failed: HTTP %d", resp.StatusCode)
	}

	dir := filepath.Dir(exe)
	stagedPath := exe + ".staged"
	_ = os.Remove(stagedPath)
	f, err := os.OpenFile(stagedPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", fmt.Errorf("create staged binary in %s (check permissions): %w", dir, err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(stagedPath)
		}
	}()

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		f.Close()
		return "", fmt.Errorf("write staged update: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	gotHash := hex.EncodeToString(h.Sum(nil))
	if expectedHash != "" && gotHash != expectedHash {
		return "", fmt.Errorf("checksum mismatch: expected %s, got %s", expectedHash, gotHash)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(stagedPath, 0o755); err != nil {
			return "", err
		}
	}

	// Pre-flight self-test: execute `<staged> version` to guarantee valid binary & CPU arch before swapping!
	testCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(testCtx, stagedPath, "version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("staged binary failed self-test (%v): %s", err, strings.TrimSpace(string(out)))
	}

	cleanup = false
	return stagedPath, nil
}

// CommitStaged atomically swaps `<exe>.staged` over the running binary while keeping `<exe>.prev` for rollback safety.
func CommitStaged(stagedPath string) error {
	exe, err := executablePath()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	prevPath := exe + ".prev"
	_ = os.Remove(prevPath)

	if runtime.GOOS != "windows" {
		// Copy hardlink or backup reference to .prev, then atomic rename staged -> exe.
		_ = os.Link(exe, prevPath)
		if err := os.Rename(stagedPath, exe); err != nil {
			_ = os.Remove(prevPath)
			return fmt.Errorf("atomic swap binary: %w", err)
		}
		return nil
	}

	// Windows: rename running exe aside (.old), move staged into place.
	oldPath := exe + ".old"
	_ = os.Remove(oldPath)
	if err := os.Rename(exe, oldPath); err != nil {
		return fmt.Errorf("move running binary aside: %w", err)
	}
	if err := os.Rename(stagedPath, exe); err != nil {
		_ = os.Rename(oldPath, exe)
		return fmt.Errorf("install staged binary: %w", err)
	}
	return nil
}

// Apply is the immediate one-shot CLI helper (stage + verify + atomic swap).
func Apply(ctx context.Context, repo string) (*Status, error) {
	st, err := Check(ctx, repo, false, true)
	if err != nil {
		return nil, err
	}
	if !st.UpdateAvailable {
		return st, nil
	}
	staged, err := Stage(ctx, st)
	if err != nil {
		return nil, err
	}
	if err := CommitStaged(staged); err != nil {
		return nil, err
	}
	return st, nil
}

// Manager runs the smart idle-aware background auto-update engine.
type Manager struct {
	mu         sync.RWMutex
	cfg        RuntimeConfig
	status     Status
	stagedPath string
	stagedTag  string
	applying   bool
	activityFn ActivityFunc
	shutdownFn func() // graceful fast-cutover shutdown when managed by pm2/Docker/systemd
	log        *slog.Logger
	wakeCh     chan struct{}
	manualCh   chan bool // true = force immediate even if busy, false = wait for idle
}

func NewManager(initial RuntimeConfig, activity ActivityFunc, shutdown func(), log *slog.Logger) *Manager {
	cfg := initial.Normalized()
	curVer := NormalizeVersion(Version)
	curCommit := strings.ToLower(strings.TrimSpace(Commit))
	if len(curCommit) > 7 {
		curCommit = curCommit[:7]
	}
	return &Manager{
		cfg: cfg,
		status: Status{
			CurrentVersion:       curVer,
			CurrentCommit:        curCommit,
			LatestVersion:        curVer,
			LatestCommit:         curCommit,
			AutoUpdate:           cfg.Enabled,
			Channel:              cfg.Channel,
			WaitForIdle:          cfg.WaitForIdle,
			CheckIntervalMinutes: cfg.CheckIntervalMinutes,
			Phase:                "idle",
			Platform:             runtime.GOOS + "/" + runtime.GOARCH,
		},
		activityFn: activity,
		shutdownFn: shutdown,
		log:        log,
		wakeCh:     make(chan struct{}, 1),
		manualCh:   make(chan bool, 1),
	}
}

func (m *Manager) UpdateConfig(cfg RuntimeConfig) {
	cfg = cfg.Normalized()
	m.mu.Lock()
	m.cfg = cfg
	m.status.AutoUpdate = cfg.Enabled
	m.status.Channel = cfg.Channel
	m.status.WaitForIdle = cfg.WaitForIdle
	m.status.CheckIntervalMinutes = cfg.CheckIntervalMinutes
	m.mu.Unlock()
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

func (m *Manager) Config() RuntimeConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *Manager) Snapshot(ctx context.Context) Status {
	m.mu.RLock()
	st := m.status
	m.mu.RUnlock()
	if m.activityFn != nil {
		busy, reason := m.activityFn(ctx)
		st.BusyCount = busy
		st.BusyReason = reason
	}
	return st
}

// CheckNow checks for a release now. While an update is under way (a
// download, the wait for idle, the swap, the restart) it checks nothing and
// returns the state as it is: a check would reset what the update shows and
// race with it.
func (m *Manager) CheckNow(ctx context.Context, force bool) (*Status, error) {
	m.mu.RLock()
	// A staged binary left waiting for idle by an earlier cycle (applying
	// unset) may be checked past: the check keeps its phase.
	busy := m.applying || updateUnderWay(m.status.Phase) && m.status.Phase != "staged_waiting_idle"
	m.mu.RUnlock()
	if busy {
		st := m.Snapshot(ctx)
		return &st, nil
	}
	return m.check(ctx, force)
}

// updateUnderWay: the phases an update cycle (or a staged binary waiting
// for idle) is in; a check must leave them be.
func updateUnderWay(phase string) bool {
	switch phase {
	case "downloading", "staged_waiting_idle", "applying", "restarting":
		return true
	}
	return false
}

// check is CheckNow for the update cycle itself, which holds applying.
func (m *Manager) check(ctx context.Context, force bool) (*Status, error) {
	cfg := m.Config()
	m.mu.Lock()
	prevPhase := m.status.Phase
	m.status.Phase = "checking"
	m.status.LastError = ""
	m.mu.Unlock()
	st, err := CheckChannel(ctx, cfg, force)
	if err != nil {
		m.mu.Lock()
		m.status.Phase = "error"
		m.status.LastError = err.Error()
		cp := m.status
		m.mu.Unlock()
		return &cp, err
	}
	m.mu.Lock()
	stagedVer := m.status.StagedVersion
	m.status = *st
	m.status.StagedVersion = stagedVer
	if updateUnderWay(prevPhase) {
		m.status.Phase = prevPhase
	} else {
		m.status.Phase = "idle"
	}
	m.status.LastError = ""
	cp := m.status
	m.mu.Unlock()
	if m.activityFn != nil {
		cp.BusyCount, cp.BusyReason = m.activityFn(ctx)
	}
	return &cp, nil
}

// TriggerApply queues an immediate or idle-aware update from the UI/API.
func (m *Manager) TriggerApply(forceImmediate bool) {
	select {
	case m.manualCh <- forceImmediate:
	default:
	}
}

func (m *Manager) setPhase(phase, errMsg string) {
	m.mu.Lock()
	m.status.Phase = phase
	if errMsg != "" {
		m.status.LastError = errMsg
	} else if phase != "error" {
		m.status.LastError = ""
	}
	m.mu.Unlock()
}

// Run executes the continuous Smart Auto-Update loop until ctx is canceled.
func (m *Manager) Run(ctx context.Context) {
	// Initial quick settle grace period after boot
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case forceNow := <-m.manualCh:
			m.runCycle(ctx, true, forceNow)
			timer.Reset(time.Duration(m.Config().CheckIntervalMinutes) * time.Minute)
		case <-m.wakeCh:
			if m.Config().Enabled {
				m.runCycle(ctx, false, false)
			}
			timer.Reset(time.Duration(m.Config().CheckIntervalMinutes) * time.Minute)
		case <-timer.C:
			if m.Config().Enabled {
				m.runCycle(ctx, false, false)
			}
			timer.Reset(time.Duration(m.Config().CheckIntervalMinutes) * time.Minute)
		}
	}
}

func (m *Manager) runCycle(ctx context.Context, manual, forceImmediate bool) {
	m.mu.Lock()
	if m.applying {
		m.mu.Unlock()
		return
	}
	m.applying = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.applying = false
		m.mu.Unlock()
	}()

	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	st, err := m.check(checkCtx, manual)
	cancel()
	if err != nil {
		if m.log != nil {
			m.log.Warn("smart-updater check failed", "err", err)
		}
		return
	}
	if !st.UpdateAvailable {
		return
	}

	targetTag := st.LatestVersion
	if st.LatestCommit != "" {
		targetTag = st.LatestVersion + "@" + st.LatestCommit
	}

	// Stage binary in background while server stays 100% live (skip if already staged for this exact tag!)
	m.mu.RLock()
	alreadyStaged := m.stagedPath != "" && m.stagedTag == targetTag
	stagedPath := m.stagedPath
	m.mu.RUnlock()

	if !alreadyStaged {
		m.setPhase("downloading", "")
		if m.log != nil {
			m.log.Info("smart-updater staging new release", "target", targetTag, "asset", st.AssetName)
		}
		dlCtx, dlCancel := context.WithTimeout(ctx, 5*time.Minute)
		sp, err := Stage(dlCtx, st)
		dlCancel()
		if err != nil {
			m.setPhase("error", err.Error())
			if m.log != nil {
				m.log.Warn("smart-updater stage/verify failed", "err", err)
			}
			return
		}
		stagedPath = sp
		m.mu.Lock()
		m.stagedPath = sp
		m.stagedTag = targetTag
		m.status.StagedVersion = targetTag
		m.mu.Unlock()
	}

	// Smart Idle Gate: wait for zero active requests/uploads/downloads/jobs for 5 consecutive quiet seconds
	cfg := m.Config()
	if cfg.WaitForIdle && !forceImmediate && m.activityFn != nil {
		m.setPhase("staged_waiting_idle", "")
		quietStreak := 0
		maxDeadline := time.Now().Add(30 * time.Minute)
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()

		for quietStreak < 5 {
			select {
			case <-ctx.Done():
				return
			case force := <-m.manualCh:
				if force {
					quietStreak = 5
					continue
				}
			case <-ticker.C:
				busy, reason := m.activityFn(ctx)
				m.mu.Lock()
				m.status.BusyCount = busy
				m.status.BusyReason = reason
				m.mu.Unlock()
				if busy == 0 {
					quietStreak++
				} else {
					quietStreak = 0
				}
				if time.Now().After(maxDeadline) {
					if m.log != nil {
						m.log.Info("smart-updater deferred; server stayed busy", "busy", busy, "reason", reason)
					}
					return
				}
			}
		}
	}

	// Atomic sub-millisecond swap + clean restart!
	m.setPhase("applying", "")
	if err := CommitStaged(stagedPath); err != nil {
		m.setPhase("error", err.Error())
		if m.log != nil {
			m.log.Error("smart-updater atomic swap failed", "err", err)
		}
		return
	}

	m.setPhase("restarting", "")
	if m.log != nil {
		m.log.Info("smart-updater swapped binary cleanly; restarting", "target", targetTag)
	}

	// Give any status poll 350ms to read "restarting" cleanly
	time.Sleep(350 * time.Millisecond)

	if RestartHook != nil {
		if err := RestartHook(); err == nil {
			return
		}
	}
	if m.shutdownFn != nil {
		m.shutdownFn()
		return
	}
	os.Exit(0)
}

func NormalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return "0.0.0"
	}
	return v
}

func CompareSemver(a, b string) int {
	pa := parseSemver(a)
	pb := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] > pb[i] {
			return 1
		}
		if pa[i] < pb[i] {
			return -1
		}
	}
	return 0
}

func parseSemver(v string) [3]int {
	v = NormalizeVersion(v)
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, _ := strconv.Atoi(parts[i])
		out[i] = n
	}
	return out
}

var ErrRestartRequired = errors.New("restart required")
