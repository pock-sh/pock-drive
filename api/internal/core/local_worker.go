//go:build !js

package core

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
)

// LocalWorkerConfig configures the built-in supervised pock-worker child process
// that runs by default alongside drive-api ("install-and-forget" single-service mode).
type LocalWorkerConfig struct {
	APIURL      string
	Token       string
	WorkerDir   string
	WorkerName  string
	Concurrency int
}

func findExecutable(name string, extraDirs []string) string {
	if p, err := exec.LookPath(name); err == nil && p != "" {
		return p
	}
	for _, d := range extraDirs {
		cand := filepath.Join(d, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func resolveWorkerDir(explicit string) string {
	var cands []string
	if explicit != "" {
		cands = append(cands, explicit)
	}
	if wd, err := os.Getwd(); err == nil {
		cands = append(cands,
			filepath.Join(wd, "pock-worker"),
			filepath.Join(wd, "..", "pock-worker"),
		)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		cands = append(cands,
			filepath.Join(dir, "pock-worker"),
			filepath.Join(dir, "..", "pock-worker"),
			filepath.Join(dir, "..", "..", "pock-worker"),
		)
	}
	for _, c := range cands {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if st, err := os.Stat(filepath.Join(abs, "src", "cli.ts")); err == nil && !st.IsDir() {
			return abs
		}
	}
	return ""
}

// RunLocalWorker supervises an embedded local pock-worker child process until ctx
// is cancelled. It restarts automatically with capped backoff if the worker exits,
// and cleanly terminates its process group on shutdown.
func RunLocalWorker(ctx context.Context, cfg LocalWorkerConfig, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	extraBins := []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}
	nodeBin := findExecutable("node", extraBins)
	if nodeBin == "" {
		log.Warn("local-worker disabled: node binary not found in PATH (attach remote workers or install Node 22+)")
		return
	}
	workerDir := resolveWorkerDir(cfg.WorkerDir)
	if workerDir == "" {
		log.Warn("local-worker disabled: pock-worker/src/cli.ts not found (set DRIVE_WORKER_DIR or attach remote workers)")
		return
	}
	if cfg.Token == "" {
		log.Warn("local-worker disabled: empty worker token")
		return
	}
	concurrency := cfg.Concurrency
	if concurrency <= 0 {
		concurrency = 4
	}
	name := cfg.WorkerName
	if name == "" {
		if h, err := os.Hostname(); err == nil && h != "" {
			name = strings.TrimSuffix(h, ".local") + "-local"
		} else {
			name = "local-worker"
		}
	}

	// Give the HTTP listener a brief moment to start accepting connections.
	select {
	case <-ctx.Done():
		return
	case <-time.After(450 * time.Millisecond):
	}

	// Ensure ffmpeg/sips/pdftoppm are discoverable even under launchd's minimal PATH.
	curPath := os.Getenv("PATH")
	pathParts := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if curPath != "" {
		pathParts = append(pathParts, curPath)
	}
	pathParts = append(pathParts, "/usr/bin", "/bin")
	envPath := strings.Join(pathParts, ":")

	backoffs := []time.Duration{1 * time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second}
	attempt := 0

	log.Info("local-worker supervisor starting",
		"node", nodeBin,
		"dir", workerDir,
		"name", name,
		"concurrency", concurrency,
		"api", cfg.APIURL,
	)

	for {
		if ctx.Err() != nil {
			return
		}
		startedAt := time.Now()
		cmd := exec.Command(nodeBin, "src/cli.ts", "daemon")
		cmd.Dir = workerDir
		cmd.SysProcAttr = workerProcAttr()
		cmd.Env = append(os.Environ(),
			"PATH="+envPath,
			"POCK_API_URL="+cfg.APIURL,
			"POCK_WORKER_TOKEN="+cfg.Token,
			"POCK_WORKER_NAME="+name,
			fmt.Sprintf("POCK_WORKER_CONCURRENCY=%d", concurrency),
			"POCK_REWRITE_LOCAL=1",
		)

		stdout, _ := cmd.StdoutPipe()
		stderr, _ := cmd.StderrPipe()

		if err := cmd.Start(); err != nil {
			log.Warn("local-worker failed to start", "err", err)
		} else {
			log.Info("local-worker spawned", "pid", cmd.Process.Pid, "name", name)

			go func() {
				if stdout == nil {
					return
				}
				sc := bufio.NewScanner(stdout)
				sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
				for sc.Scan() {
					line := strings.TrimSpace(sc.Text())
					if line != "" {
						log.Info("local-worker", "out", line)
					}
				}
			}()
			go func() {
				if stderr == nil {
					return
				}
				sc := bufio.NewScanner(stderr)
				sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
				for sc.Scan() {
					line := strings.TrimSpace(sc.Text())
					if line != "" {
						log.Warn("local-worker", "stderr", line)
					}
				}
			}()

			doneCh := make(chan error, 1)
			go func() { doneCh <- cmd.Wait() }()

			select {
			case <-ctx.Done():
				// Gracefully terminate the whole worker process group.
				stopWorkerGroup(cmd.Process)
				select {
				case <-doneCh:
				case <-time.After(3 * time.Second):
					killWorkerGroup(cmd.Process)
					<-doneCh
				}
				log.Info("local-worker stopped cleanly")
				return
			case err := <-doneCh:
				if ctx.Err() != nil {
					return
				}
				if time.Since(startedAt) > 30*time.Second {
					attempt = 0
				}
				log.Warn("local-worker exited unexpectedly; restarting", "err", err)
			}
		}

		delay := backoffs[min(attempt, len(backoffs)-1)]
		attempt++
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
