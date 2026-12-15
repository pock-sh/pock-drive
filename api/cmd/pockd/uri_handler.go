package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type pockdURI struct {
	Raw        string
	Kind       string // "drop", "rex", "drive"
	Code       string // drop
	Relay      string // drop
	LANOnly    bool   // drop
	Host       string // rex
	RemotePath string // rex or drive
	Profile    string // drive
	NodeID     string // drive (pockd://f/<id>)
}

// parsePockdURI parses:
//   - pockd://drop/<code>[?relay=...&lan=1]
//   - pockd://rex/<host>/<abs-path>
//   - pockd://file/<profile>/<remote-path>  (or pockd://file/_/<remote-path>)
//   - pockd://f/<node-id>[?server=...]
func parsePockdURI(raw string) (*pockdURI, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid URI %q: %w", raw, err)
	}
	if !strings.EqualFold(u.Scheme, "pockd") {
		return nil, fmt.Errorf("unsupported URI scheme %q (expected pockd://)", u.Scheme)
	}
	q := u.Query()
	res := &pockdURI{Raw: raw}
	switch strings.ToLower(u.Host) {
	case "secret", "sec":
		code := strings.Trim(u.Path, "/")
		if code == "" {
			return nil, fmt.Errorf("missing secret code in %q", raw)
		}
		res.Kind = "secret"
		res.Code = code
		res.Relay = strings.TrimSpace(q.Get("relay"))
		return res, nil

	case "drop", "receive", "recv":
		code := strings.Trim(u.Path, "/")
		if code == "" {
			return nil, fmt.Errorf("missing drop code in %q", raw)
		}
		res.Kind = "drop"
		res.Code = code
		res.Relay = strings.TrimSpace(q.Get("relay"))
		lanVal := strings.ToLower(strings.TrimSpace(q.Get("lan")))
		res.LANOnly = lanVal == "1" || lanVal == "true" || lanVal == "yes"
		return res, nil

	case "local":
		remotePath := "/" + strings.TrimPrefix(u.Path, "/")
		if remotePath == "/" {
			return nil, fmt.Errorf("expected pockd://local/<abs-path>, got %q", raw)
		}
		res.Kind = "rex"
		res.Host = "local"
		res.RemotePath = remotePath
		return res, nil

	case "rex", "ssh":
		trimmed := strings.TrimPrefix(u.Path, "/")
		slash := strings.IndexByte(trimmed, '/')
		if slash <= 0 || slash == len(trimmed)-1 {
			return nil, fmt.Errorf("expected pockd://rex/<host>/<abs-path>, got %q", raw)
		}
		host := trimmed[:slash]
		remotePath := "/" + trimmed[slash+1:]
		if strings.Contains(host, "..") || strings.ContainsAny(host, " \t\r\n") {
			return nil, fmt.Errorf("invalid host %q in %q", host, raw)
		}
		res.Kind = "rex"
		res.Host = host
		res.RemotePath = remotePath
		return res, nil

	case "f", "node":
		id := strings.Trim(u.Path, "/")
		if id == "" {
			return nil, fmt.Errorf("missing node ID in %q", raw)
		}
		res.Kind = "drive"
		res.NodeID = id
		res.Profile = strings.TrimSpace(q.Get("server"))
		return res, nil

	case "file", "drive":
		trimmed := strings.TrimPrefix(u.Path, "/")
		if trimmed == "" {
			return nil, fmt.Errorf("missing path in %q", raw)
		}
		res.Kind = "drive"
		if slash := strings.IndexByte(trimmed, '/'); slash > 0 {
			prof := trimmed[:slash]
			if prof != "_" && prof != "default" {
				res.Profile = prof
			}
			res.RemotePath = "/" + trimmed[slash+1:]
		} else {
			res.RemotePath = "/" + trimmed
		}
		if srv := strings.TrimSpace(q.Get("server")); srv != "" {
			res.Profile = srv
		}
		return res, nil

	default:
		return nil, fmt.Errorf("unknown pockd:// target %q (expected drop, rex, file, or f)", u.Host)
	}
}

func previewCacheRoot() string {
	return filepath.Join(os.TempDir(), "pock-preview")
}

func sanitizePathSegment(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	out := strings.Trim(sb.String(), "._")
	if out == "" {
		return "item"
	}
	return out
}

func findExecutable(name string, extraPaths ...string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	candidates := append([]string{
		filepath.Join(home, ".local", "bin", name),
		"/opt/homebrew/bin/" + name,
		"/usr/local/bin/" + name,
		"/usr/bin/" + name,
	}, extraPaths...)
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func isLocalHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "local" || h == "localhost" || h == "127.0.0.1" {
		return true
	}
	if myHost, err := os.Hostname(); err == nil && myHost != "" {
		myFull := strings.ToLower(strings.TrimSpace(myHost))
		myShort := strings.Split(myFull, ".")[0]
		hShort := strings.Split(h, ".")[0]
		if h == myFull || h == myShort || hShort == myShort {
			return true
		}
	}
	return false
}

func openLocalFile(path string, quickLook bool) error {
	switch runtime.GOOS {
	case "darwin":
		if quickLook {
			cmd := exec.Command("qlmanage", "-p", path)
			cmd.Stdout = io.Discard
			cmd.Stderr = io.Discard
			return cmd.Start()
		}
		return exec.Command("open", path).Run()
	case "linux":
		return exec.Command("xdg-open", path).Start()
	case "windows":
		return exec.Command("cmd", "/c", "start", "", path).Start()
	default:
		return fmt.Errorf("opening files is not supported on %s", runtime.GOOS)
	}
}

func cmdOpenURI(ctx context.Context, args []string) error {
	var rawURI string
	noOpen := false
	quickLook := false
	inlinePreview := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-open":
			noOpen = true
		case "--quicklook", "--ql":
			quickLook = true
		case "--inline":
			inlinePreview = true
		default:
			if !strings.HasPrefix(args[i], "-") && rawURI == "" {
				rawURI = args[i]
			}
		}
	}
	if rawURI == "" {
		return fmt.Errorf("usage: pockd open-uri [--no-open] [--quicklook] [--inline] <pockd://...>")
	}

	parsed, err := parsePockdURI(rawURI)
	if err != nil {
		return err
	}

	var localPath string
	var via string

	switch parsed.Kind {
	case "secret":
		relay := parsed.Relay
		if relay == "" {
			relay = defaultDropRelay
		}
		targetURL := strings.TrimRight(relay, "/") + "/drop/" + parsed.Code + "?secret=1"
		if !noOpen {
			if err := openLocalFile(targetURL, false); err != nil {
				return err
			}
		}
		if globalJSON {
			return printJSON(map[string]any{"ok": true, "kind": "secret", "url": targetURL, "opened": !noOpen})
		}
		fmt.Printf("  %s Opened secret vault %s\n", cGreen("✓"), cCyan(targetURL))
		return nil

	case "drop":
		destDir := filepath.Join(previewCacheRoot(), "drop-"+sanitizePathSegment(parsed.Code))
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return err
		}
		var savedPath string
		err = runReceive(ctx, p2pReceiveOpts{
			Code:    parsed.Code,
			Relay:   parsed.Relay,
			LANOnly: parsed.LANOnly,
			OutPath: destDir,
			Resume:  true,
			AutoYes: true,
			OnSaved: func(p string) { savedPath = p },
		})
		if err != nil {
			return err
		}
		localPath = savedPath
		if localPath == "" {
			localPath = destDir
		}
		via = "pockd-p2p"

	case "rex":
		if isLocalHostname(parsed.Host) {
			if _, err := os.Stat(parsed.RemotePath); err == nil {
				localPath = parsed.RemotePath
				via = "local"
				break
			}
		}
		destDir := filepath.Join(previewCacheRoot(), "rex-"+sanitizePathSegment(parsed.Host))
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return err
		}
		baseName := filepath.Base(parsed.RemotePath)
		if baseName == "" || baseName == "/" || baseName == "." {
			return fmt.Errorf("remote path must point to a file: %s", parsed.RemotePath)
		}
		localPath = filepath.Join(destDir, baseName)
		remoteSpec := parsed.Host + ":" + parsed.RemotePath

		var copyErr error
		homeDir, _ := os.UserHomeDir()
		rexExtra := []string{
			filepath.Join(homeDir, "Library", "Application Support", "com.superlogical.rex", "RexServer", "Versions", "Current", "Rex Server.app", "Contents", "MacOS", "rex"),
			"/Applications/Rex.app/Contents/MacOS/rex",
		}
		if rexBin := findExecutable("rex", rexExtra...); rexBin != "" {
			if !globalQuiet && !globalJSON {
				fmt.Printf("  %s Pulling %s via rex cp...\n", cCyan("↓"), cBold(remoteSpec))
			}
			cmd := exec.CommandContext(ctx, rexBin, "cp", remoteSpec, localPath)
			out, err := cmd.CombinedOutput()
			if err == nil {
				via = "rex-cp"
			} else {
				copyErr = fmt.Errorf("rex cp failed: %s (%w)", strings.TrimSpace(string(out)), err)
			}
		} else {
			copyErr = fmt.Errorf("rex CLI not found")
		}
		if via == "" {
			if scpBin := findExecutable("scp"); scpBin != "" {
				if !globalQuiet && !globalJSON {
					fmt.Printf("  %s Falling back to scp for %s...\n", cDim("↻"), cBold(remoteSpec))
				}
				cmd := exec.CommandContext(ctx, scpBin, "-q", remoteSpec, localPath)
				if out, err := cmd.CombinedOutput(); err != nil {
					return fmt.Errorf("%v; scp fallback failed: %s (%w)", copyErr, strings.TrimSpace(string(out)), err)
				}
				via = "scp"
			} else {
				return copyErr
			}
		}

	case "drive":
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		prof, err := resolveProfile(cfg, parsed.Profile, "")
		if err != nil {
			return err
		}
		c := newClient(prof)
		target := parsed.RemotePath
		if parsed.NodeID != "" {
			target = parsed.NodeID
		}
		node, err := c.ResolveNode(ctx, target)
		if err != nil {
			return err
		}
		destDir := filepath.Join(previewCacheRoot(), "drive")
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return err
		}
		localPath = filepath.Join(destDir, filepath.Base(node.Name))
		if err := cmdGet(ctx, c, []string{target, localPath}); err != nil {
			return err
		}
		via = "drive"
	}

	if inlinePreview {
		return cmdPreview(ctx, nil, []string{localPath})
	}
	if !noOpen {
		if err := openLocalFile(localPath, quickLook); err != nil {
			return fmt.Errorf("fetched %s (%s), failed to open: %w", localPath, via, err)
		}
	}
	if globalJSON {
		return printJSON(map[string]any{
			"ok":     true,
			"uri":    parsed.Raw,
			"kind":   parsed.Kind,
			"via":    via,
			"path":   localPath,
			"opened": !noOpen,
		})
	}
	action := "Opened"
	if noOpen {
		action = "Ready"
	}
	fmt.Printf("  %s %s %s %s\n", cGreen("✓"), action, cBold(localPath), cDim("["+via+"]"))
	return nil
}

const macURLHandlerSwift = `import Cocoa

class AppDelegate: NSObject, NSApplicationDelegate {
    private var handled = false

    func applicationDidFinishLaunching(_ notification: Notification) {
        // Exit shortly if launched manually without a URL event.
        DispatchQueue.main.asyncAfter(deadline: .now() + 2.0) {
            if !self.handled {
                NSApp.terminate(nil)
            }
        }
    }

    func application(_ application: NSApplication, open urls: [URL]) {
        handled = true
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        let pockdPath = "__POCKD_PATH__"
        let logDir = NSTemporaryDirectory() + "pock-preview"
        try? FileManager.default.createDirectory(atPath: logDir, withIntermediateDirectories: true)
        let logPath = logDir + "/uri-handler.log"

        let group = DispatchGroup()
        for url in urls {
            group.enter()
            DispatchQueue.global(qos: .userInitiated).async {
                defer { group.leave() }
                let proc = Process()
                proc.executableURL = URL(fileURLWithPath: pockdPath)
                proc.arguments = ["open-uri", url.absoluteString]
                var env = ProcessInfo.processInfo.environment
                let rexServerBin = "\(home)/Library/Application Support/com.superlogical.rex/RexServer/Versions/Current/Rex Server.app/Contents/MacOS"
                let extraPath = "\(home)/.local/bin:\(rexServerBin):/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/Applications/Rex.app/Contents/MacOS"
                env["PATH"] = extraPath + (env["PATH"].map { ":" + $0 } ?? "")
                proc.environment = env

                let pipe = Pipe()
                proc.standardOutput = pipe
                proc.standardError = pipe
                do {
                    try proc.run()
                    proc.waitUntilExit()
                    let data = pipe.fileHandleForReading.readDataToEndOfFile()
                    let ts = ISO8601DateFormatter().string(from: Date())
                    let out = String(data: data, encoding: .utf8) ?? ""
                    let entry = "[\(ts)] \(url.absoluteString) (exit=\(proc.terminationStatus))\n\(out)\n"
                    if let d = entry.data(using: .utf8) {
                        if FileManager.default.fileExists(atPath: logPath),
                           let fh = try? FileHandle(forWritingTo: URL(fileURLWithPath: logPath)) {
                            fh.seekToEndOfFile()
                            fh.write(d)
                            try? fh.close()
                        } else {
                            try? d.write(to: URL(fileURLWithPath: logPath))
                        }
                    }
                } catch {
                    let msg = "failed to launch pockd: \(error)\n"
                    try? msg.write(toFile: logPath, atomically: true, encoding: .utf8)
                }
            }
        }
        group.notify(queue: .main) {
            NSApp.terminate(nil)
        }
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.run()
`

const macURLHandlerPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key>
  <string>Pockd URI Handler</string>
  <key>CFBundleDisplayName</key>
  <string>Pockd URI Handler</string>
  <key>CFBundleIdentifier</key>
  <string>sh.pock.pockd-uri-handler</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>CFBundleShortVersionString</key>
  <string>1.0</string>
  <key>CFBundleExecutable</key>
  <string>pockd-uri-handler</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>LSBackgroundOnly</key>
  <true/>
  <key>LSUIElement</key>
  <true/>
  <key>CFBundleURLTypes</key>
  <array>
    <dict>
      <key>CFBundleURLName</key>
      <string>Pock Drive URI</string>
      <key>CFBundleURLSchemes</key>
      <array>
        <string>pockd</string>
      </array>
    </dict>
  </array>
</dict>
</plist>
`

func cmdInstallURLHandler(ctx context.Context, args []string) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("install-url-handler is currently implemented for macOS (on Linux, create a .desktop file with MimeType=x-scheme-handler/pockd calling `pockd open-uri %%u`)")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	pockdBin, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, rerr := filepath.EvalSymlinks(pockdBin); rerr == nil {
		pockdBin = resolved
	}
	for i := 0; i < len(args); i++ {
		if (args[i] == "--pockd" || args[i] == "--bin") && i+1 < len(args) {
			i++
			pockdBin = args[i]
		}
	}

	appDir := filepath.Join(home, "Applications", "Pockd URI Handler.app")
	macOSDir := filepath.Join(appDir, "Contents", "MacOS")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		return err
	}
	plistPath := filepath.Join(appDir, "Contents", "Info.plist")
	if err := os.WriteFile(plistPath, []byte(macURLHandlerPlist), 0o644); err != nil {
		return err
	}

	srcFile, err := os.CreateTemp("", "pockd-uri-handler-*.swift")
	if err != nil {
		return err
	}
	srcPath := srcFile.Name()
	defer os.Remove(srcPath)
	swiftSrc := strings.ReplaceAll(macURLHandlerSwift, "__POCKD_PATH__", strings.ReplaceAll(pockdBin, `"`, `\"`))
	if _, err := srcFile.WriteString(swiftSrc); err != nil {
		_ = srcFile.Close()
		return err
	}
	_ = srcFile.Close()

	binPath := filepath.Join(macOSDir, "pockd-uri-handler")
	if !globalQuiet && !globalJSON {
		fmt.Printf("  %s Compiling %s...\n", cCyan("◆"), cBold(appDir))
	}
	swiftc := exec.CommandContext(ctx, "swiftc", "-O", "-framework", "Cocoa", srcPath, "-o", binPath)
	if out, err := swiftc.CombinedOutput(); err != nil {
		return fmt.Errorf("swiftc failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}

	lsregister := "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	if out, err := exec.CommandContext(ctx, lsregister, "-f", appDir).CombinedOutput(); err != nil {
		return fmt.Errorf("lsregister failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}

	if globalJSON {
		return printJSON(map[string]any{
			"ok":     true,
			"app":    appDir,
			"pockd":  pockdBin,
			"scheme": "pockd",
		})
	}
	fmt.Printf("  %s Registered %s handler -> %s\n", cGreen("✓"), cBold("pockd://"), cCyan(appDir))
	fmt.Printf("  %s Handler invokes: %s\n", cDim("│"), pockdBin+" open-uri <url>")
	fmt.Printf("  %s Test: %s\n", cDim("│"), cGreen(`open "pockd://rex/harrison-work/tmp/example.png"`))
	return nil
}
