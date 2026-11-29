//go:build !windows

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	macosLaunchdLabel = "sh.pock.drive.server"
	linuxSystemdUnit  = "pock-drive.service"
)

// runAsServiceIfNeeded is a no-op on Unix; launchd/systemd run the process directly in foreground.
func runAsServiceIfNeeded(_ *slog.Logger, _ func(context.Context) error) (bool, error) {
	return false, nil
}

func runServiceCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pock-drive service <install|uninstall|status|restart> [--env-file PATH] [--system]")
	}
	sub := args[0]
	var envFile string
	systemMode := os.Geteuid() == 0
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--env-file" && i+1 < len(args):
			i++
			envFile = args[i]
		case strings.HasPrefix(args[i], "--env-file="):
			envFile = strings.TrimPrefix(args[i], "--env-file=")
		case args[i] == "--system":
			systemMode = true
		case args[i] == "--user":
			systemMode = false
		}
	}
	if envFile == "" {
		if home, err := os.UserHomeDir(); err == nil {
			envFile = filepath.Join(home, ".pock-drive", ".env")
		}
	}

	switch sub {
	case "install":
		return installUnixService(envFile, systemMode)
	case "uninstall", "remove":
		return uninstallUnixService(systemMode)
	case "status":
		return statusUnixService(systemMode)
	case "restart":
		return restartUnixService()
	default:
		return fmt.Errorf("unknown service action %q (install | uninstall | status | restart)", sub)
	}
}

func currentExePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real, nil
	}
	return exe, nil
}

func macosPlistPath(systemMode bool) (string, error) {
	if systemMode {
		return "/Library/LaunchDaemons/" + macosLaunchdLabel + ".plist", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", macosLaunchdLabel+".plist"), nil
}

func linuxUnitPath(systemMode bool) (string, error) {
	if systemMode {
		return "/etc/systemd/system/" + linuxSystemdUnit, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "systemd", "user", linuxSystemdUnit), nil
}

func installUnixService(envFile string, systemMode bool) error {
	exe, err := currentExePath()
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	logDir := filepath.Join(home, ".pock-drive", "logs")
	if systemMode {
		logDir = "/var/log/pock-drive"
	}
	_ = os.MkdirAll(logDir, 0o755)

	switch runtime.GOOS {
	case "darwin":
		plistPath, err := macosPlistPath(systemMode)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
			return err
		}
		// Load .env cleanly before exec so config changes take effect on restart.
		shellCmd := fmt.Sprintf("set -a; [ -f %q ] && . %q; set +a; exec %q serve", envFile, envFile, exe)
		plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/sh</string>
    <string>-c</string>
    <string>%s</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ThrottleInterval</key>
  <integer>5</integer>
  <key>WorkingDirectory</key>
  <string>%s</string>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, macosLaunchdLabel, xmlEscape(shellCmd), filepath.Dir(envFile),
			filepath.Join(logDir, "server.log"), filepath.Join(logDir, "server.err.log"))

		if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
			return fmt.Errorf("write launchd plist: %w", err)
		}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		if systemMode {
			domain = "system"
		}
		_ = exec.Command("launchctl", "bootout", domain, plistPath).Run()
		if err := exec.Command("launchctl", "bootstrap", domain, plistPath).Run(); err != nil {
			if err2 := exec.Command("launchctl", "load", "-w", plistPath).Run(); err2 != nil {
				return fmt.Errorf("launchctl bootstrap failed: %v (fallback: %v)", err, err2)
			}
		}
		fmt.Printf("Installed & started macOS launchd service (%s)\n  plist: %s\n  logs:  %s\n", macosLaunchdLabel, plistPath, logDir)
		return nil

	case "linux":
		unitPath, err := linuxUnitPath(systemMode)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
			return err
		}
		wantedBy := "default.target"
		if systemMode {
			wantedBy = "multi-user.target"
		}
		unit := fmt.Sprintf(`[Unit]
Description=Pock Drive Server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=%s
EnvironmentFile=-%s
ExecStart=%s serve
Restart=on-failure
RestartSec=3
LimitNOFILE=65536

[Install]
WantedBy=%s
`, filepath.Dir(envFile), envFile, exe, wantedBy)

		if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
			return fmt.Errorf("write systemd unit: %w", err)
		}
		base := []string{"--user"}
		if systemMode {
			base = nil
		}
		if err := exec.Command("systemctl", append(base, "daemon-reload")...).Run(); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %w", err)
		}
		if err := exec.Command("systemctl", append(base, "enable", "--now", linuxSystemdUnit)...).Run(); err != nil {
			return fmt.Errorf("systemctl enable --now: %w", err)
		}
		fmt.Printf("Installed & started systemd service (%s)\n  unit: %s\n", linuxSystemdUnit, unitPath)
		return nil

	default:
		return fmt.Errorf("service install is not supported on %s", runtime.GOOS)
	}
}

func uninstallUnixService(systemMode bool) error {
	switch runtime.GOOS {
	case "darwin":
		plistPath, err := macosPlistPath(systemMode)
		if err != nil {
			return err
		}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		if systemMode {
			domain = "system"
		}
		_ = exec.Command("launchctl", "bootout", domain, plistPath).Run()
		_ = exec.Command("launchctl", "unload", "-w", plistPath).Run()
		_ = os.Remove(plistPath)
		fmt.Printf("Removed macOS launchd service (%s)\n", macosLaunchdLabel)
		return nil
	case "linux":
		unitPath, err := linuxUnitPath(systemMode)
		if err != nil {
			return err
		}
		base := []string{"--user"}
		if systemMode {
			base = nil
		}
		_ = exec.Command("systemctl", append(base, "disable", "--now", linuxSystemdUnit)...).Run()
		_ = os.Remove(unitPath)
		_ = exec.Command("systemctl", append(base, "daemon-reload")...).Run()
		fmt.Printf("Removed systemd service (%s)\n", linuxSystemdUnit)
		return nil
	default:
		return fmt.Errorf("service uninstall is not supported on %s", runtime.GOOS)
	}
}

func statusUnixService(systemMode bool) error {
	switch runtime.GOOS {
	case "darwin":
		target := fmt.Sprintf("gui/%d/%s", os.Getuid(), macosLaunchdLabel)
		if systemMode {
			target = "system/" + macosLaunchdLabel
		}
		cmd := exec.Command("launchctl", "print", target)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Printf("Service %s is not loaded.\n", macosLaunchdLabel)
			return nil
		}
		return nil
	case "linux":
		base := []string{"--user"}
		if systemMode {
			base = nil
		}
		cmd := exec.Command("systemctl", append(base, "status", "--no-pager", linuxSystemdUnit)...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	default:
		return fmt.Errorf("service status is not supported on %s", runtime.GOOS)
	}
}

func restartUnixService() error {
	switch runtime.GOOS {
	case "darwin":
		userTarget := fmt.Sprintf("gui/%d/%s", os.Getuid(), macosLaunchdLabel)
		if exec.Command("launchctl", "kickstart", "-k", userTarget).Run() == nil {
			return nil
		}
		if exec.Command("launchctl", "kickstart", "-k", "system/"+macosLaunchdLabel).Run() == nil {
			return nil
		}
		return fmt.Errorf("launchd service %s not loaded", macosLaunchdLabel)
	case "linux":
		if exec.Command("systemctl", "--user", "restart", linuxSystemdUnit).Run() == nil {
			return nil
		}
		if exec.Command("systemctl", "restart", linuxSystemdUnit).Run() == nil {
			return nil
		}
		return fmt.Errorf("systemd service %s not active", linuxSystemdUnit)
	default:
		return fmt.Errorf("service restart is not supported on %s", runtime.GOOS)
	}
}

func restartInstalledService() error {
	return restartUnixService()
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}
