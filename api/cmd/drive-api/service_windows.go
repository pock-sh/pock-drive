//go:build windows

package main

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	winServiceName        = "PockDrive"
	winServiceDisplayName = "Pock Drive Server"
	winServiceDesc        = "Self-hosted Pock Drive file server, web UI, and worker supervisor."
	winTaskName           = "PockDriveServer"
)

type pockWindowsService struct {
	log   *slog.Logger
	runFn func(context.Context) error
}

func (s *pockWindowsService) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}

	if exe, err := os.Executable(); err == nil {
		_ = os.Chdir(filepath.Dir(exe))
	}
	loadDefaultWindowsEnv()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.runFn(ctx)
	}()

	changes <- svc.Status{State: svc.Running, Accepts: accepts}

	for {
		select {
		case err := <-errCh:
			if err != nil {
				s.log.Error("windows service exited with error", "err", err)
				changes <- svc.Status{State: svc.Stopped}
				return false, 1
			}
			changes <- svc.Status{State: svc.Stopped}
			return false, 0
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				cancel()
				select {
				case <-errCh:
				case <-time.After(20 * time.Second):
				}
				changes <- svc.Status{State: svc.Stopped}
				return false, 0
			}
		}
	}
}

// runAsServiceIfNeeded detects Windows SCM execution and hooks the Go server into Service Control Manager.
func runAsServiceIfNeeded(log *slog.Logger, runFn func(context.Context) error) (bool, error) {
	isWinSvc, err := svc.IsWindowsService()
	if err != nil || !isWinSvc {
		return false, nil
	}
	return true, svc.Run(winServiceName, &pockWindowsService{log: log, runFn: runFn})
}

func loadDefaultWindowsEnv() {
	candidates := []string{
		os.Getenv("DRIVE_ENV_FILE"),
	}
	if pd := os.Getenv("ProgramData"); pd != "" {
		candidates = append(candidates, filepath.Join(pd, "PockDrive", ".env"))
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		candidates = append(candidates, filepath.Join(la, "PockDrive", ".env"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".pock-drive", ".env"))
	}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if err := loadEnvFile(p); err == nil {
			return
		}
	}
}

func loadEnvFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return nil
}

func runServiceCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pock-drive service <install|uninstall|status|restart> [--env-file PATH] [--user|--system]")
	}
	sub := args[0]
	var envFile string
	forceUser := false
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--env-file" && i+1 < len(args):
			i++
			envFile = args[i]
		case strings.HasPrefix(args[i], "--env-file="):
			envFile = strings.TrimPrefix(args[i], "--env-file=")
		case args[i] == "--user":
			forceUser = true
		}
	}
	switch sub {
	case "install":
		return installWindowsService(envFile, forceUser)
	case "uninstall", "remove":
		return uninstallWindowsService()
	case "status":
		return statusWindowsService()
	case "restart":
		return restartInstalledService()
	default:
		return fmt.Errorf("unknown service action %q (install | uninstall | status | restart)", sub)
	}
}

func installWindowsService(envFile string, forceUser bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}

	// Tier 1: Elevated Admin -> Native Windows Service Control Manager (SCM) with crash recovery.
	if !forceUser {
		if m, err := mgr.Connect(); err == nil {
			defer m.Disconnect()
			if s, err := m.OpenService(winServiceName); err == nil {
				_, _ = s.Control(svc.Stop)
				_ = s.Delete()
				s.Close()
				time.Sleep(500 * time.Millisecond)
			}
			cfg := mgr.Config{
				DisplayName:      winServiceDisplayName,
				Description:      winServiceDesc,
				StartType:        mgr.StartAutomatic,
				DelayedAutoStart: false,
			}
			s, err := m.CreateService(winServiceName, exe, cfg, "serve")
			if err == nil {
				defer s.Close()
				_ = s.SetRecoveryActions([]mgr.RecoveryAction{
					{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
					{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
					{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
				}, 86400)
				if err := s.Start(); err != nil {
					return fmt.Errorf("service registered in Windows SCM, but start failed: %w", err)
				}
				fmt.Printf("Installed & started Windows SCM Service %q (auto-start + crash recovery)\n", winServiceName)
				return nil
			}
		}
	}

	// Tier 2: Standard user (non-admin) -> Windows Task Scheduler user-session login agent (LaunchAgent equivalent).
	if envFile == "" {
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			envFile = filepath.Join(la, "PockDrive", ".env")
		}
	}
	wrapperPath := filepath.Join(filepath.Dir(exe), "pock-drive-run.cmd")
	wrapper := fmt.Sprintf("@echo off\r\nif exist \"%s\" (\r\n  for /f \"usebackq eol=# tokens=1,* delims==\" %%%%A in (\"%s\") do set \"%%%%A=%%%%B\"\r\n)\r\n\"%s\" serve\r\n", envFile, envFile, exe)
	_ = os.WriteFile(wrapperPath, []byte(wrapper), 0o644)

	tr := fmt.Sprintf(`"%s"`, wrapperPath)
	out, err := exec.Command("schtasks", "/Create", "/TN", winTaskName, "/SC", "ONLOGON", "/RL", "LIMITED", "/F", "/TR", tr).CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to register Task Scheduler user agent (run as Administrator for Windows SCM service): %v (%s)", err, strings.TrimSpace(string(out)))
	}
	_ = exec.Command("schtasks", "/Run", "/TN", winTaskName).Run()
	fmt.Printf("Installed & started Windows Task Scheduler user agent %q (runs on logon; run elevated for headless Windows SCM Service)\n", winTaskName)
	return nil
}

func uninstallWindowsService() error {
	removed := false
	if m, err := mgr.Connect(); err == nil {
		defer m.Disconnect()
		if s, err := m.OpenService(winServiceName); err == nil {
			_, _ = s.Control(svc.Stop)
			_ = s.Delete()
			s.Close()
			removed = true
			fmt.Printf("Removed Windows SCM Service %q\n", winServiceName)
		}
	}
	if exec.Command("schtasks", "/Delete", "/TN", winTaskName, "/F").Run() == nil {
		removed = true
		fmt.Printf("Removed Windows Task Scheduler agent %q\n", winTaskName)
	}
	if !removed {
		fmt.Println("No Pock Drive Windows service or scheduled task found.")
	}
	return nil
}

func statusWindowsService() error {
	if m, err := mgr.Connect(); err == nil {
		defer m.Disconnect()
		if s, err := m.OpenService(winServiceName); err == nil {
			defer s.Close()
			st, err := s.Query()
			if err != nil {
				return err
			}
			fmt.Printf("Windows SCM Service %q: state=%d\n", winServiceName, st.State)
			return nil
		}
	}
	cmd := exec.Command("schtasks", "/Query", "/TN", winTaskName, "/FO", "LIST")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Println("Pock Drive is not registered as a Windows service or scheduled task.")
	}
	return nil
}

func restartInstalledService() error {
	if m, err := mgr.Connect(); err == nil {
		defer m.Disconnect()
		if s, err := m.OpenService(winServiceName); err == nil {
			defer s.Close()
			_, _ = s.Control(svc.Stop)
			time.Sleep(1500 * time.Millisecond)
			return s.Start()
		}
	}
	_ = exec.Command("schtasks", "/End", "/TN", winTaskName).Run()
	time.Sleep(800 * time.Millisecond)
	return exec.Command("schtasks", "/Run", "/TN", winTaskName).Run()
}
