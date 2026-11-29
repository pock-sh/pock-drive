package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// WorkspaceBranding stores self-hosted instance customization persisted in DB
// so admins can personalize their Drive name, tagline, custom logo URL, and
// default visitor theme without touching environment variables or restarting.
type WorkspaceBranding struct {
	Name         string          `json:"name,omitempty"`
	Tagline      string          `json:"tagline,omitempty"`
	LogoURL      string          `json:"logo_url,omitempty"`
	DefaultTheme json.RawMessage `json:"default_theme,omitempty"`
	UpdatedAt    string          `json:"updated_at,omitempty"`
}

type brandingState struct {
	initOnce sync.Once
	initErr  error
	mu       sync.RWMutex
	cached   *WorkspaceBranding
}

func (s *Service) branding() *brandingState {
	if s.brandingState == nil {
		s.brandingState = &brandingState{}
	}
	return s.brandingState
}

func (s *Service) ensureBranding(ctx context.Context) error {
	bs := s.branding()
	bs.initOnce.Do(func() {
		_, bs.initErr = s.DB.Exec(ctx, `CREATE TABLE IF NOT EXISTS workspace_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`)
	})
	return bs.initErr
}

// GetWorkspaceBranding loads the instance branding & default theme (cached in memory).
func (s *Service) GetWorkspaceBranding(ctx context.Context) (*WorkspaceBranding, error) {
	if s.DB == nil {
		return &WorkspaceBranding{}, nil
	}
	bs := s.branding()
	bs.mu.RLock()
	if bs.cached != nil {
		cp := *bs.cached
		bs.mu.RUnlock()
		return &cp, nil
	}
	bs.mu.RUnlock()

	if err := s.ensureBranding(ctx); err != nil {
		return &WorkspaceBranding{}, nil
	}
	var raw string
	err := s.DB.QueryRow(ctx, `SELECT value FROM workspace_settings WHERE key = 'branding'`).Scan(&raw)
	out := &WorkspaceBranding{}
	if err == nil && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), out)
	}
	bs.mu.Lock()
	bs.cached = out
	bs.mu.Unlock()
	cp := *out
	return &cp, nil
}

// UpdateWorkspaceBranding persists instance branding & default theme (admin only).
func (s *Service) UpdateWorkspaceBranding(ctx context.Context, a Actor, in WorkspaceBranding) (*WorkspaceBranding, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if err := s.ensureBranding(ctx); err != nil {
		return nil, err
	}
	cur, _ := s.GetWorkspaceBranding(ctx)
	if cur == nil {
		cur = &WorkspaceBranding{}
	}

	name := strings.TrimSpace(in.Name)
	if len(name) > 80 {
		return nil, errf(ErrInvalid, "brand name must be 80 characters or fewer")
	}
	tagline := strings.TrimSpace(in.Tagline)
	if len(tagline) > 160 {
		return nil, errf(ErrInvalid, "brand tagline must be 160 characters or fewer")
	}
	logoURL := strings.TrimSpace(in.LogoURL)
	if logoURL != "" && !strings.HasPrefix(logoURL, "https://") && !strings.HasPrefix(logoURL, "http://") && !strings.HasPrefix(logoURL, "/") {
		return nil, errf(ErrInvalid, "logo_url must be an http(s) URL or site-relative path")
	}
	if len(in.DefaultTheme) > 0 {
		if !json.Valid(in.DefaultTheme) {
			return nil, errf(ErrInvalid, "default_theme must be valid JSON")
		}
		if len(in.DefaultTheme) > 8192 {
			return nil, errf(ErrInvalid, "default_theme JSON is too large")
		}
	}

	next := WorkspaceBranding{
		Name:         name,
		Tagline:      tagline,
		LogoURL:      logoURL,
		DefaultTheme: in.DefaultTheme,
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	}
	// Preserve existing default_theme when caller didn't send one
	if len(next.DefaultTheme) == 0 && len(cur.DefaultTheme) > 0 {
		next.DefaultTheme = cur.DefaultTheme
	}
	// Allow explicit null to clear default_theme
	if strings.TrimSpace(string(in.DefaultTheme)) == "null" {
		next.DefaultTheme = nil
	}

	b, _ := json.Marshal(next)
	if _, err := s.DB.Exec(ctx, `INSERT INTO workspace_settings (key, value, updated_at) VALUES ('branding', $1, $2)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		string(b), next.UpdatedAt); err != nil {
		return nil, err
	}
	bs := s.branding()
	bs.mu.Lock()
	cp := next
	bs.cached = &cp
	bs.mu.Unlock()
	return &next, nil
}


// SeedWizardDefaults applies first-boot branding, starter theme preset, and
// plugin/extension preferences from installer wizard env vars without ever
// overwriting settings an admin already customized in the database.
func (s *Service) SeedWizardDefaults(ctx context.Context, name, logoURL, themePreset string, enableDownloader bool, autoIndex *bool) {
	if s.DB == nil {
		return
	}
	if err := s.ensureBranding(ctx); err != nil {
		return
	}

	var existing string
	err := s.DB.QueryRow(ctx, `SELECT value FROM workspace_settings WHERE key = 'branding'`).Scan(&existing)
	if err != nil || strings.TrimSpace(existing) == "" {
		customName := strings.TrimSpace(name)
		if customName == "Pock Drive" {
			customName = ""
		}
		customLogo := strings.TrimSpace(logoURL)
		themeJSON := presetThemeJSON(customName, customLogo, themePreset)
		if customName != "" || customLogo != "" || len(themeJSON) > 0 {
			wb := WorkspaceBranding{
				Name:         customName,
				LogoURL:      customLogo,
				DefaultTheme: themeJSON,
				UpdatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
			}
			if b, err := json.Marshal(wb); err == nil {
				_, _ = s.DB.Exec(ctx, `INSERT INTO workspace_settings (key, value, updated_at) VALUES ('branding', $1, $2)
					ON CONFLICT (key) DO NOTHING`, string(b), wb.UpdatedAt)
				bs := s.branding()
				bs.mu.Lock()
				cp := wb
				bs.cached = &cp
				bs.mu.Unlock()
			}
		}
	}

	var seeded string
	if s.DB.QueryRow(ctx, `SELECT value FROM workspace_settings WHERE key = 'wizard_seeded'`).Scan(&seeded) != nil {
		if !enableDownloader {
			_, _ = s.DB.Exec(ctx, `UPDATE plugins SET enabled = 0 WHERE id = 'media-downloader'`)
		}
		if autoIndex != nil {
			cfg := s.GetAutoIndexConfig(ctx)
			cfg.Enabled = *autoIndex
			_, _ = s.SetAutoIndexConfig(ctx, cfg)
		}
		_, _ = s.DB.Exec(ctx, `INSERT INTO workspace_settings (key, value, updated_at) VALUES ('wizard_seeded', '1', $1)
			ON CONFLICT (key) DO NOTHING`, time.Now().UTC().Format(time.RFC3339Nano))
	}
}

func presetThemeJSON(brandName, logoURL, preset string) json.RawMessage {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" && logoURL == "" {
		return nil
	}
	themePreset := "EvlogNoir"
	accent := "CobaltSignal"
	shell := "Classic"
	backdrop := "Solid"
	switch p {
	case "midnight", "noir", "default", "":
		themePreset, accent, shell, backdrop = "EvlogNoir", "CobaltSignal", "Classic", "AmbientGlow"
	case "carbon", "emerald":
		themePreset, accent, shell, backdrop = "PockCarbon", "Emerald", "Classic", "Solid"
	case "aurora", "tokyo":
		themePreset, accent, shell, backdrop = "TokyoDusk", "Cyan", "ArcFrame", "Shader"
	case "daylight", "light", "paper":
		themePreset, accent, shell, backdrop = "PaperWarm", "Amber", "TopDock", "EditorialPaper"
	case "mono", "obsidian":
		themePreset, accent, shell, backdrop = "ObsidianVoid", "Titanium", "MinimalRail", "Solid"
	}
	doc := map[string]any{
		"preset":       themePreset,
		"accent":       accent,
		"shell_layout": shell,
		"backdrop":     backdrop,
	}
	if brandName != "" {
		doc["brand_name"] = brandName
	}
	if logoURL != "" {
		doc["custom_logo_url"] = logoURL
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil
	}
	return json.RawMessage(b)
}
