package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"
)

func cmdLogin(ctx context.Context, args []string) error {
	var srvURL, username, password, token, profileName string
	useBrowser := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--user", "-u":
			if i+1 < len(args) {
				i++
				username = args[i]
			}
		case "--password", "-p":
			if i+1 < len(args) {
				i++
				password = args[i]
			}
		case "--token", "-t":
			if i+1 < len(args) {
				i++
				token = args[i]
			}
		case "--name", "-n":
			if i+1 < len(args) {
				i++
				profileName = args[i]
			}
		case "--browser", "--passkey":
			useBrowser = true
		default:
			if !strings.HasPrefix(args[i], "-") && srvURL == "" {
				srvURL = args[i]
			}
		}
	}

	reader := bufio.NewReader(os.Stdin)
	if srvURL == "" {
		fmt.Print("  Server URL (e.g. https://drive.yourdomain.com): ")
		line, _ := reader.ReadString('\n')
		srvURL = strings.TrimSpace(line)
	}
	srvURL = normalizeURL(srvURL)
	if srvURL == "" {
		return fmt.Errorf("server URL is required")
	}

	parsed, err := url.Parse(srvURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid server URL: %s", srvURL)
	}
	if profileName == "" {
		profileName = strings.Split(parsed.Hostname(), ".")[0]
		if profileName == "" || profileName == "drive" {
			profileName = parsed.Hostname()
		}
	}

	// Verify server reachable
	c := newClient(ServerProfile{URL: srvURL})
	var srvCfg map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/config", nil, &srvCfg); err != nil {
		return fmt.Errorf("cannot reach %s: %w", srvURL, err)
	}

	if token != "" {
		c.Token = token
		me, err := c.Me(ctx)
		if err != nil {
			return fmt.Errorf("token rejected: %w", err)
		}
		return saveLogin(profileName, srvURL, token, me.User.Username)
	}

	// Default interactive mode: offer Browser Passkey/Touch ID handoff if no --user given
	if username == "" && !useBrowser {
		fmt.Printf("  Auth method for %s:\n", cCyan(parsed.Host))
		fmt.Println("    [1] Browser Passkey / Touch ID (recommended)")
		fmt.Println("    [2] Username & password")
		fmt.Println("    [3] Existing API token (odt_...)")
		fmt.Print("  Choose [1]: ")
		pick, _ := reader.ReadString('\n')
		pick = strings.TrimSpace(pick)
		switch pick {
		case "", "1":
			useBrowser = true
		case "3":
			fmt.Print("  API token: ")
			tok, _ := reader.ReadString('\n')
			token = strings.TrimSpace(tok)
			c.Token = token
			me, err := c.Me(ctx)
			if err != nil {
				return fmt.Errorf("token rejected: %w", err)
			}
			return saveLogin(profileName, srvURL, token, me.User.Username)
		}
	}

	if useBrowser {
		tok, user, err := browserPasskeyLogin(ctx, srvURL)
		if err != nil {
			return err
		}
		return saveLogin(profileName, srvURL, tok, user)
	}

	if username == "" {
		fmt.Print("  Username or email: ")
		u, _ := reader.ReadString('\n')
		username = strings.TrimSpace(u)
	}
	if password == "" {
		password = promptPassword("  Password: ")
	}
	var out struct {
		Token string `json:"token"`
		User  struct {
			Username string `json:"username"`
			Email    string `json:"email"`
		} `json:"user"`
	}
	err = c.doJSON(ctx, http.MethodPost, "/auth/login", map[string]any{
		"identifier":  username,
		"password":    password,
		"issue_token": true,
	}, &out)
	if err != nil {
		return fmt.Errorf("login failed: %w", err)
	}
	if out.Token == "" {
		return fmt.Errorf("server did not issue a bearer token")
	}
	handle := out.User.Username
	if handle == "" {
		handle = out.User.Email
	}
	return saveLogin(profileName, srvURL, out.Token, handle)
}

func browserPasskeyLogin(ctx context.Context, srvURL string) (string, string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	cb := fmt.Sprintf("http://127.0.0.1:%d/cb", port)
	handoff := fmt.Sprintf("%s/auth/desktop-handoff?callback=%s&action=passkey_login", srvURL, url.QueryEscape(cb))

	type res struct {
		tok  string
		user string
		err  error
	}
	ch := make(chan res, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/cb", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		tok := strings.TrimSpace(q.Get("token"))
		user := strings.TrimSpace(q.Get("user"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if tok != "" {
			_, _ = w.Write([]byte(`<!doctype html><body style="background:#0a0b0d;color:#f3f5f7;font-family:system-ui;display:flex;align-items:center;justify-content:center;height:100vh;margin:0"><div style="text-align:center"><h2>Authenticated with pockd</h2><p style="color:#9ba3b0">You can close this tab and return to your terminal.</p></div></body>`))
			ch <- res{tok: tok, user: user}
		} else {
			_, _ = w.Write([]byte(`<!doctype html><body style="background:#0a0b0d;color:#fca5a5;font-family:system-ui;display:flex;align-items:center;justify-content:center;height:100vh;margin:0"><h2>Authentication cancelled</h2></body>`))
			ch <- res{err: fmt.Errorf("authentication cancelled")}
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	fmt.Printf("  Opening browser for Passkey / Touch ID sign-in...\n  %s\n", cDim(handoff))
	openBrowser(handoff)

	select {
	case <-ctx.Done():
		return "", "", ctx.Err()
	case <-time.After(3 * time.Minute):
		return "", "", fmt.Errorf("browser login timed out")
	case r := <-ch:
		return r.tok, r.user, r.err
	}
}

func saveLogin(name, srvURL, token, user string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	cfg.Profiles[name] = ServerProfile{
		Name:  name,
		URL:   srvURL,
		Token: token,
		User:  user,
	}
	cfg.Current = name
	if err := saveConfig(cfg); err != nil {
		return err
	}
	if globalJSON {
		return printJSON(map[string]any{"ok": true, "profile": name, "server": srvURL, "user": user})
	}
	fmt.Printf("  %s Logged in to %s as %s (profile %q)\n", cGreen("✓"), cBold(srvURL), cCyan(user), name)
	return nil
}

func cmdLogout(args []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	target := cfg.Current
	if len(args) > 0 {
		target = args[0]
	}
	if target == "" {
		return fmt.Errorf("no active profile")
	}
	delete(cfg.Profiles, target)
	if cfg.Current == target {
		cfg.Current = ""
		for k := range cfg.Profiles {
			cfg.Current = k
			break
		}
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Printf("  %s Logged out profile %q\n", cGreen("✓"), target)
	return nil
}

func cmdWhoami(ctx context.Context, c *Client, prof ServerProfile) error {
	me, err := c.Me(ctx)
	if err != nil {
		return err
	}
	if globalJSON {
		return printJSON(map[string]any{"profile": prof.Name, "server": prof.URL, "me": me})
	}
	fmt.Printf("  %s %s (%s)\n", cBold(me.User.Name), cCyan("@"+me.User.Username), me.User.BaseRole)
	fmt.Printf("  Email:   %s\n", me.User.Email)
	fmt.Printf("  Server:  %s  %s\n", prof.URL, cDim("profile: "+prof.Name))
	return nil
}

func cmdServers(args []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "list", "ls":
		if globalJSON {
			return printJSON(cfg)
		}
		if len(cfg.Profiles) == 0 {
			fmt.Println("  No servers configured. Run: pockd login https://drive.yourdomain.com")
			return nil
		}
		names := make([]string, 0, len(cfg.Profiles))
		for k := range cfg.Profiles {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			p := cfg.Profiles[k]
			mark := " "
			if k == cfg.Current {
				mark = cGreen("●")
			}
			fmt.Printf("  %s %-14s %-34s %s\n", mark, cBold(k), p.URL, cDim("@"+p.User))
		}
		return nil
	case "use", "switch":
		if len(args) < 2 {
			return fmt.Errorf("usage: pockd servers use <profile>")
		}
		name := args[1]
		if _, ok := cfg.Profiles[name]; !ok {
			return fmt.Errorf("unknown profile %q", name)
		}
		cfg.Current = name
		if err := saveConfig(cfg); err != nil {
			return err
		}
		fmt.Printf("  %s Switched active server to %s (%s)\n", cGreen("✓"), cBold(name), cfg.Profiles[name].URL)
		return nil
	case "rm", "remove", "delete":
		if len(args) < 2 {
			return fmt.Errorf("usage: pockd servers rm <profile>")
		}
		return cmdLogout(args[1:])
	default:
		return fmt.Errorf("usage: pockd servers <list|use|rm>")
	}
}

func openBrowser(u string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", u).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	default:
		_ = exec.Command("xdg-open", u).Start()
	}
}

func promptPassword(prompt string) string {
	fmt.Print(prompt)
	// Disable terminal echo on Unix when interactive
	if runtime.GOOS != "windows" {
		_ = exec.Command("stty", "-echo").Run()
		defer func() {
			_ = exec.Command("stty", "echo").Run()
			fmt.Println()
		}()
	}
	r := bufio.NewReader(os.Stdin)
	line, _ := r.ReadString('\n')
	return strings.TrimRight(line, "\r\n")
}
