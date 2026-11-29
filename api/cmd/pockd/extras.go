package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func cmdSearch(ctx context.Context, c *Client, args []string) error {
	limit := 20
	mode := "all"
	var terms []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--limit", "-n":
			if i+1 < len(args) {
				i++
				fmt.Sscanf(args[i], "%d", &limit)
			}
		case "--mode", "-m":
			if i+1 < len(args) {
				i++
				mode = args[i]
			}
		default:
			terms = append(terms, args[i])
		}
	}
	q := strings.TrimSpace(strings.Join(terms, " "))
	if q == "" {
		return fmt.Errorf("usage: pockd search [--limit N] [--mode all|exact|ai] <query>")
	}
	qs := url.Values{}
	qs.Set("q", q)
	qs.Set("limit", fmt.Sprintf("%d", limit))
	if mode != "" && mode != "all" {
		qs.Set("mode", mode)
	}
	var out struct {
		Semantic bool `json:"semantic"`
		Items    []struct {
			Node         Node   `json:"node"`
			DisplayTitle string `json:"display_title"`
			Match        string `json:"match"`
			Path         []struct {
				Name string `json:"name"`
			} `json:"path"`
			Snippets []struct {
				Text     string `json:"text"`
				Modality string `json:"modality"`
			} `json:"snippets"`
		} `json:"items"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/search?"+qs.Encode(), nil, &out); err != nil {
		return err
	}
	if globalJSON {
		return printJSON(out)
	}
	if len(out.Items) == 0 {
		fmt.Printf("  No matches for %q\n", q)
		return nil
	}
	for _, hit := range out.Items {
		var parts []string
		for _, seg := range hit.Path {
			if seg.Name != "" {
				parts = append(parts, seg.Name)
			}
		}
		loc := strings.Join(parts, "/")
		if loc == "" {
			loc = hit.Node.Path
		}
		title := hit.Node.Name
		if hit.DisplayTitle != "" && hit.DisplayTitle != title {
			title = hit.DisplayTitle + " (" + title + ")"
		}
		badge := ""
		if hit.Match != "" {
			badge = "  " + cGreen("["+hit.Match+"]")
		}
		fmt.Printf("  %s  %s  %s%s\n",
			nodeIcon(hit.Node),
			osc8Link(c.BaseURL+"/f/"+url.PathEscape(hit.Node.ID), cBold(title)),
			cDim(loc),
			badge)
		if len(hit.Snippets) > 0 {
			s := strings.ReplaceAll(strings.TrimSpace(hit.Snippets[0].Text), "\n", " ")
			if s != "" {
				if len(s) > 110 {
					s = s[:110] + "…"
				}
				fmt.Printf("      %s\n", cDim(s))
			}
		}
	}
	return nil
}

func cmdShare(ctx context.Context, c *Client, args []string) error {
	mode := "download"
	var target, password, slug, label string
	var expiresIn string
	copyClip := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--mode", "-m":
			if i+1 < len(args) {
				i++
				mode = args[i]
			}
		case "--password", "-p":
			if i+1 < len(args) {
				i++
				password = args[i]
			}
		case "--slug", "-s":
			if i+1 < len(args) {
				i++
				slug = args[i]
			}
		case "--label":
			if i+1 < len(args) {
				i++
				label = args[i]
			}
		case "--expires", "-e":
			if i+1 < len(args) {
				i++
				expiresIn = args[i]
			}
		case "--copy", "-c":
			copyClip = true
		default:
			if !strings.HasPrefix(args[i], "-") && target == "" {
				target = args[i]
			}
		}
	}
	if target == "" {
		return fmt.Errorf("usage: pockd share [--mode view|download|upload] [--slug name] [--password pw] [--expires 7d] [--copy] <path|id>")
	}
	n, err := c.ResolveNode(ctx, target)
	if err != nil {
		return err
	}
	body := map[string]any{
		"mode": mode,
	}
	if password != "" {
		body["password"] = password
	}
	if slug != "" {
		body["slug"] = slug
	}
	if label != "" {
		body["label"] = label
	}
	if expiresIn != "" {
		if d, err := parseHumanDuration(expiresIn); err == nil {
			body["expires_at"] = time.Now().UTC().Add(d).Format(time.RFC3339)
		}
	}
	var link map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(n.ID)+"/links", body, &link); err != nil {
		return err
	}
	if globalJSON {
		return printJSON(link)
	}
	shareURL := fmt.Sprintf("%v", link["url"])
	if shareURL == "" || shareURL == "<nil>" {
		tok := fmt.Sprintf("%v", link["token"])
		if slug != "" {
			shareURL = c.BaseURL + "/s/" + slug
		} else {
			shareURL = c.BaseURL + "/s/" + tok
		}
	}
	if copyClip {
		copyToClipboard(shareURL)
	}
	fmt.Printf("  %s Share link for %s:\n  %s\n", cGreen("✓"), cBold(n.Name), osc8Link(shareURL, cCyan(shareURL)))
	return nil
}

func cmdShares(ctx context.Context, c *Client, args []string) error {
	if len(args) >= 2 && (args[0] == "revoke" || args[0] == "rm") {
		if err := c.doJSON(ctx, http.MethodDelete, "/api/v1/links/"+url.PathEscape(args[1]), nil, nil); err != nil {
			return err
		}
		fmt.Printf("  %s Revoked share link %s\n", cGreen("✓"), args[1])
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: pockd shares <path|id>  |  pockd shares revoke <link-id>")
	}
	n, err := c.ResolveNode(ctx, args[0])
	if err != nil {
		return err
	}
	var out struct {
		Items []map[string]any `json:"items"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/nodes/"+url.PathEscape(n.ID)+"/links", nil, &out); err != nil {
		return err
	}
	if globalJSON {
		return printJSON(out.Items)
	}
	if len(out.Items) == 0 {
		fmt.Println(cDim("  No share links on this item."))
		return nil
	}
	for _, l := range out.Items {
		fmt.Printf("  %s  %-10v  %s\n", cDim(fmt.Sprintf("%v", l["id"])), l["mode"], cCyan(fmt.Sprintf("%v", l["url"])))
	}
	return nil
}

func cmdTag(ctx context.Context, c *Client, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: pockd tag <path|id> <tag1> [-removeTag] [--rm tag]")
	}
	var target string
	var addTags, remTags []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--rm" || a == "--remove":
			if i+1 < len(args) {
				i++
				remTags = append(remTags, strings.TrimPrefix(args[i], "#"))
			}
		case target == "" && !strings.HasPrefix(a, "-"):
			target = a
		case strings.HasPrefix(a, "-") && len(a) > 1:
			remTags = append(remTags, strings.TrimPrefix(a[1:], "#"))
		default:
			addTags = append(addTags, strings.TrimPrefix(a, "#"))
		}
	}
	if target == "" || (len(addTags) == 0 && len(remTags) == 0) {
		return fmt.Errorf("usage: pockd tag <path|id> <tag1> [-removeTag]")
	}
	n, err := c.ResolveNode(ctx, target)
	if err != nil {
		return err
	}
	var out struct {
		Tags []TagItem `json:"tags"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(n.ID)+"/tags", map[string]any{
		"add":    addTags,
		"remove": remTags,
	}, &out); err != nil {
		return err
	}
	if globalJSON {
		return printJSON(out)
	}
	var names []string
	for _, t := range out.Tags {
		names = append(names, "#"+t.String())
	}
	fmt.Printf("  %s %s tags: %s\n", cGreen("✓"), cBold(n.Name), cCyan(strings.Join(names, " ")))
	return nil
}

// cmdGrab triggers the server's built-in Media Downloader plugin (yt-dlp) and streams live progress!
func cmdGrab(ctx context.Context, c *Client, args []string) error {
	var mediaURL, folderPath, customName string
	audioOnly := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--audio", "-a":
			audioOnly = true
		case "--name", "-o":
			if i+1 < len(args) {
				i++
				customName = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") {
				if mediaURL == "" {
					mediaURL = args[i]
				} else if folderPath == "" {
					folderPath = args[i]
				}
			}
		}
	}
	if mediaURL == "" {
		return fmt.Errorf("usage: pockd grab [--audio] [--name file] <media-url> [remote-folder]")
	}
	if folderPath == "" {
		folderPath = "/"
	}
	folder, err := c.ResolveNode(ctx, folderPath)
	if err != nil {
		return err
	}
	var bindingsResp struct {
		Items []struct {
			ID            string `json:"id"`
			PluginID      string `json:"plugin_id"`
			ScopeFolderID string `json:"scope_folder_id"`
			Enabled       bool   `json:"enabled"`
		} `json:"items"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/plugins/bindings", nil, &bindingsResp); err != nil {
		return err
	}
	var bindingID string
	for _, b := range bindingsResp.Items {
		if b.PluginID == "pock.media-downloader" && b.Enabled {
			if b.ScopeFolderID == folder.ID {
				bindingID = b.ID
				break
			}
			if bindingID == "" && folderPath == "/" {
				bindingID = b.ID
			}
		}
	}
	if bindingID == "" {
		var created struct {
			ID string `json:"id"`
		}
		if err := c.doJSON(ctx, http.MethodPost, "/api/v1/plugins/bindings", map[string]any{
			"plugin_id":       "pock.media-downloader",
			"scope_folder_id": folder.ID,
			"enabled":         true,
		}, &created); err != nil {
			return fmt.Errorf("bind media-downloader to %s: %w", folder.Name, err)
		}
		bindingID = created.ID
	}

	payload := map[string]any{
		"url":        mediaURL,
		"audio_only": audioOnly,
	}
	if customName != "" {
		payload["filename"] = customName
	}
	var run struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/plugins/"+url.PathEscape(bindingID)+"/actions/download", payload, &run); err != nil {
		return err
	}
	if globalJSON {
		return printJSON(run)
	}
	fmt.Printf("  %s Queued media download into %s (run %s)\n", cCyan("↓"), cBold(folder.Name), cDim(run.ID))
	for {
		var st struct {
			ID          string  `json:"id"`
			Status      string  `json:"status"`
			Progress    float64 `json:"progress"`
			Stage       string  `json:"stage"`
			DisplayName string  `json:"display_name"`
			Error       string  `json:"error"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/plugins/runs/"+url.PathEscape(run.ID), nil, &st); err != nil {
			return err
		}
		label := st.DisplayName
		if label == "" {
			label = st.Stage
		}
		if label == "" {
			label = st.Status
		}
		pct := int(st.Progress * 100)
		if st.Progress > 1 {
			pct = int(st.Progress)
		}
		if pct > 100 {
			pct = 100
		}
		if isTTY(os.Stdout) {
			fmt.Printf("\r  %s %3d%%  %-45s", cCyan("↓"), pct, label)
		}
		switch st.Status {
		case "done", "completed", "succeeded":
			fmt.Printf("\r  %s Downloaded %s\n", cGreen("✓"), cBold(label))
			return nil
		case "failed", "error", "cancelled":
			fmt.Println()
			return fmt.Errorf("download failed: %s", st.Error)
		}
		time.Sleep(800 * time.Millisecond)
	}
}

func cmdStatus(ctx context.Context, c *Client, prof ServerProfile) error {
	var cfg map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/config", nil, &cfg); err != nil {
		return err
	}
	var upd map[string]any
	_ = c.doJSON(ctx, http.MethodGet, "/api/v1/system/update", nil, &upd)
	if globalJSON {
		return printJSON(map[string]any{"server": prof.URL, "config": cfg, "update": upd})
	}
	fmt.Printf("  %s  %s\n", cGreen("●"), cBold(prof.URL))
	fmt.Printf("  Version:      %v\n", cfg["version"])
	fmt.Printf("  Web UI:       %v  (share links ready: %v)\n", cfg["web_enabled"], cfg["web_domain_available"])
	if len(upd) > 0 {
		fmt.Printf("  Auto-Update:  %v  (channel: %v, phase: %v, wait_idle: %v)\n",
			upd["auto_update"], upd["channel"], upd["phase"], upd["wait_for_idle"])
		if upd["update_available"] == true {
			fmt.Printf("  Latest:       %s  (%s)\n", cYellow(fmt.Sprintf("%v", upd["latest_version"])), upd["release_url"])
		}
	}
	return nil
}

func cmdUpdate(ctx context.Context, prof *ServerProfile, args []string) error {
	serverMode := false
	checkOnly := false
	var autoFlag, channelFlag, idleFlag string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--server":
			serverMode = true
		case "--check":
			checkOnly = true
		case "--auto":
			if i+1 < len(args) {
				i++
				autoFlag = args[i]
				serverMode = true
			}
		case "--channel":
			if i+1 < len(args) {
				i++
				channelFlag = args[i]
				serverMode = true
			}
		case "--idle":
			if i+1 < len(args) {
				i++
				idleFlag = args[i]
				serverMode = true
			}
		}
	}

	if serverMode {
		if prof == nil {
			return fmt.Errorf("not logged in to a server")
		}
		c := newClient(*prof)
		if autoFlag != "" || channelFlag != "" || idleFlag != "" {
			var cur struct {
				AutoUpdate  bool   `json:"auto_update"`
				Channel     string `json:"channel"`
				WaitForIdle bool   `json:"wait_for_idle"`
			}
			_ = c.doJSON(ctx, http.MethodGet, "/api/v1/system/update", nil, &cur)
			if autoFlag != "" {
				cur.AutoUpdate = autoFlag == "on" || autoFlag == "true" || autoFlag == "1"
			}
			if channelFlag != "" {
				cur.Channel = channelFlag
			}
			if idleFlag != "" {
				cur.WaitForIdle = idleFlag == "on" || idleFlag == "true" || idleFlag == "1"
			}
			var saved map[string]any
			if err := c.doJSON(ctx, http.MethodPut, "/api/v1/system/update/config", map[string]any{
				"auto_update":   cur.AutoUpdate,
				"channel":       cur.Channel,
				"wait_for_idle": cur.WaitForIdle,
			}, &saved); err != nil {
				return err
			}
			if globalJSON {
				return printJSON(saved)
			}
			fmt.Printf("  %s Updated server Smart Auto-Update (auto=%v, channel=%v, wait_idle=%v)\n",
				cGreen("✓"), saved["auto_update"], saved["channel"], saved["wait_for_idle"])
			return nil
		}
		if checkOnly {
			var st map[string]any
			if err := c.doJSON(ctx, http.MethodGet, "/api/v1/system/update?force=1", nil, &st); err != nil {
				return err
			}
			if globalJSON {
				return printJSON(st)
			}
			fmt.Printf("  Server %v -> latest %v (available: %v, phase: %v)\n",
				st["current_version"], st["latest_version"], st["update_available"], st["phase"])
			return nil
		}
		var out map[string]any
		if err := c.doJSON(ctx, http.MethodPost, "/api/v1/system/update", map[string]any{}, &out); err != nil {
			return err
		}
		if globalJSON {
			return printJSON(out)
		}
		fmt.Printf("  %s Server update triggered (phase: %v, latest: %v)\n", cGreen("✓"), out["phase"], out["latest_version"])
		return nil
	}

	// Self-update pockd CLI binary from GitHub Releases
	return selfUpdateCLI(ctx, checkOnly)
}

func selfUpdateCLI(ctx context.Context, checkOnly bool) error {
	url := "https://api.github.com/repos/pock-sh/pock-drive/releases/latest"
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "pockd/"+Version)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		fmt.Printf("  pockd %s (%s) — no stable GitHub release published yet.\n", Version, Commit)
		return nil
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return err
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	want := fmt.Sprintf("pockd-%s-%s%s", runtime.GOOS, runtime.GOARCH, ext)
	var dlURL, shaURL string
	for _, a := range rel.Assets {
		if a.Name == want {
			dlURL = a.BrowserDownloadURL
		}
		if a.Name == want+".sha256" {
			shaURL = a.BrowserDownloadURL
		}
	}
	latest := strings.TrimPrefix(rel.TagName, "v")
	if latest == strings.TrimPrefix(Version, "v") {
		fmt.Printf("  %s pockd %s is already up to date.\n", cGreen("✓"), Version)
		return nil
	}
	fmt.Printf("  Update available: %s -> %s\n", Version, latest)
	if checkOnly || dlURL == "" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	r2, err := (&http.Client{Timeout: 3 * time.Minute}).Get(dlURL)
	if err != nil {
		return err
	}
	defer r2.Body.Close()
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".pockd-upd-*")
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), r2.Body)
	tmp.Close()
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if shaURL != "" {
		if sr, err := (&http.Client{Timeout: 10 * time.Second}).Get(shaURL); err == nil {
			raw, _ := io.ReadAll(sr.Body)
			sr.Body.Close()
			if fields := strings.Fields(string(raw)); len(fields) > 0 && len(fields[0]) == 64 {
				if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(fields[0]) {
					_ = os.Remove(tmp.Name())
					return fmt.Errorf("SHA-256 mismatch for %s", want)
				}
			}
		}
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmp.Name(), 0o755)
		if err := os.Rename(tmp.Name(), exe); err != nil {
			return err
		}
	} else {
		_ = os.Remove(exe + ".old")
		_ = os.Rename(exe, exe+".old")
		if err := os.Rename(tmp.Name(), exe); err != nil {
			_ = os.Rename(exe+".old", exe)
			return err
		}
	}
	fmt.Printf("  %s Updated pockd -> %s\n", cGreen("✓"), latest)
	return nil
}

func parseHumanDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if strings.HasSuffix(s, "d") {
		var days int
		if _, err := fmt.Sscanf(s, "%dd", &days); err == nil {
			return time.Duration(days) * 24 * time.Hour, nil
		}
	}
	return time.ParseDuration(s)
}

func copyToClipboard(text string) {
	emitOSC52Clipboard(text)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "windows":
		cmd = exec.Command("clip")
	default:
		cmd = exec.Command("xclip", "-selection", "clipboard")
	}
	cmd.Stdin = strings.NewReader(text)
	_ = cmd.Run()
}

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}
