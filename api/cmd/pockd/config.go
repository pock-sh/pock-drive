package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type ServerProfile struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Token  string `json:"token"`
	User   string `json:"user,omitempty"`
	Active bool   `json:"-"`
}

type CLIConfig struct {
	Current  string                   `json:"current"`
	Profiles map[string]ServerProfile `json:"profiles"`
}

func configPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "pockd", "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".pockd-config.json"
	}
	return filepath.Join(home, ".config", "pockd", "config.json")
}

func loadConfig() (*CLIConfig, error) {
	cfg := &CLIConfig{Profiles: map[string]ServerProfile{}}
	raw, err := os.ReadFile(configPath())
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return &CLIConfig{Profiles: map[string]ServerProfile{}}, nil
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]ServerProfile{}
	}
	return cfg, nil
}

func saveConfig(cfg *CLIConfig) error {
	p := configPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

func normalizeURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "https://" + s
	}
	return strings.TrimRight(s, "/")
}

func resolveProfile(cfg *CLIConfig, serverFlag, tokenFlag string) (ServerProfile, error) {
	envURL := strings.TrimSpace(os.Getenv("POCKD_SERVER"))
	envTok := strings.TrimSpace(os.Getenv("POCKD_TOKEN"))

	var prof ServerProfile
	if serverFlag != "" {
		if p, ok := cfg.Profiles[serverFlag]; ok {
			prof = p
		} else {
			prof = ServerProfile{Name: serverFlag, URL: normalizeURL(serverFlag)}
		}
	} else if envURL != "" {
		prof = ServerProfile{Name: "env", URL: normalizeURL(envURL)}
	} else if cfg.Current != "" {
		if p, ok := cfg.Profiles[cfg.Current]; ok {
			prof = p
		}
	} else if len(cfg.Profiles) == 1 {
		for _, p := range cfg.Profiles {
			prof = p
		}
	}

	if tokenFlag != "" {
		prof.Token = tokenFlag
	} else if envTok != "" && prof.Token == "" {
		prof.Token = envTok
	}

	if prof.URL == "" {
		return prof, fmt.Errorf("not logged in — run `pockd login https://drive.yourdomain.com` first")
	}
	return prof, nil
}
