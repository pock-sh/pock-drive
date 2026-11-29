package main

import (
	"context"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"
)

type tuiState struct {
	ctx            context.Context
	cfg            *CLIConfig
	profile        ServerProfile
	client         *Client
	stack          []Node
	items          []Node
	cursor         int
	offset         int
	statusMsg      string
	previewID      string
	previewText    string
	previewImg     image.Image
	previewPNG     []byte
	previewImgDims string
	imgProto       ImageProtocol
	kittyKbd       bool
	kittyHasImage  bool
	selectedIDs    map[string]bool
	lastClickRow   int
	lastClickAt    time.Time
	searchMode     bool
	searchQuery    string
	promptMode     string // "", "search", "upload", "tag", "grab", "mkdir"
	promptInput    string
	width          int
	height         int
}

func cmdUI(ctx context.Context, c *Client, cfg *CLIConfig, prof ServerProfile, args []string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return fmt.Errorf("pockd ui requires an interactive terminal")
	}
	startPath := "/"
	if len(args) > 0 {
		startPath = args[0]
	}
	rootNode, err := c.ResolveNode(ctx, startPath)
	if err != nil {
		return err
	}

	proto := detectImageProtocol()
	useKittyKbd := supportsKittyKeyboard()
	st := &tuiState{
		ctx:       ctx,
		cfg:       cfg,
		profile:   prof,
		client:    c,
		stack:     []Node{*rootNode},
		imgProto:    proto,
		selectedIDs: make(map[string]bool),
		kittyKbd:  useKittyKbd,
		statusMsg: "Ready · ↑↓/jk move · Enter open · / or Ctrl+F search · d download · c share · Shift+Tab server · q quit",
	}
	if err := st.reload(); err != nil {
		return err
	}

	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return err
	}
	defer func() {
		if st.imgProto == ProtoKitty {
			fmt.Print(kittyDeleteAllSeq())
		}
		if st.kittyKbd {
			fmt.Print(kittyKbdPop)
		}
		fmt.Print(mouseDisableSeq + bracketPasteDisable)
		_ = term.Restore(int(os.Stdin.Fd()), oldState)
		fmt.Print("\033[?25h\033[?1049l")
	}()

	fmt.Print("\033[?1049h\033[?25l" + mouseEnableSeq + bracketPasteEnable)
	if st.kittyKbd {
		fmt.Print(kittyKbdPush)
	}
	st.refreshSize()
	st.loadPreview()
	st.draw()

	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil || n == 0 {
			return nil
		}
		st.refreshSize()
		rawIn := buf[:n]
		// Handle Bracketed Paste (Finder drag-and-drop onto terminal!)
		if strings.Contains(string(rawIn), "\033[200~") {
			pasted := string(rawIn)
			for !strings.Contains(pasted, "\033[201~") && len(pasted) < 65536 {
				m, rerr := os.Stdin.Read(buf)
				if rerr != nil || m == 0 {
					break
				}
				pasted += string(buf[:m])
			}
			start := strings.Index(pasted, "\033[200~")
			end := strings.Index(pasted, "\033[201~")
			if start >= 0 {
				content := pasted[start+6:]
				if end > start+6 {
					content = pasted[start+6 : end]
				}
				st.handleDroppedPaths(content)
				st.draw()
				continue
			}
		}
		ev := parseTermKey(rawIn)
		if ev.Kind == "" {
			continue
		}
		if st.promptMode != "" {
			if st.handlePromptKey(ev) {
				st.draw()
			}
			continue
		}

		switch {
		case (ev.Kind == "char" && ev.Rune == 'q' && !ev.Ctrl) || (ev.Kind == "char" && ev.Rune == 'c' && ev.Ctrl):
			return nil
		case ev.Kind == "down" || (ev.Kind == "char" && ev.Rune == 'j' && !ev.Ctrl):
			if st.cursor < len(st.items)-1 {
				st.cursor++
				st.loadPreview()
			}
		case ev.Kind == "up" || (ev.Kind == "char" && ev.Rune == 'k' && !ev.Ctrl):
			if st.cursor > 0 {
				st.cursor--
				st.loadPreview()
			}
		case ev.Kind == "pgdn":
			step := maxInt(1, st.height-6)
			st.cursor = minInt(maxInt(0, len(st.items)-1), st.cursor+step)
			st.loadPreview()
		case ev.Kind == "pgup":
			step := maxInt(1, st.height-6)
			st.cursor = maxInt(0, st.cursor-step)
			st.loadPreview()
		case ev.Kind == "home":
			st.cursor = 0
			st.loadPreview()
		case ev.Kind == "end" || (ev.Kind == "char" && ev.Rune == 'G' && !ev.Ctrl):
			if len(st.items) > 0 {
				st.cursor = len(st.items) - 1
				st.loadPreview()
			}
		case ev.Kind == "enter" && ev.Ctrl:
			// Kitty Ctrl+Enter shortcut -> instant download
			st.downloadSelected()
		case ev.Kind == "enter" || ev.Kind == "right" || (ev.Kind == "char" && ev.Rune == 'l' && !ev.Ctrl):
			st.openSelected()
		case ev.Kind == "backspace" || ev.Kind == "left" || (ev.Kind == "char" && ev.Rune == 'h' && !ev.Ctrl):
			st.goUp()
		case (ev.Kind == "char" && ev.Rune == '/' && !ev.Ctrl) || (ev.Kind == "char" && ev.Rune == 'f' && ev.Ctrl):
			st.promptMode = "search"
			st.promptInput = ""
			st.statusMsg = "Hybrid search across Drive (Enter to search, Esc to cancel):"
		case (ev.Kind == "char" && ev.Rune == 'r' && !ev.Ctrl) || (ev.Kind == "char" && ev.Rune == 'r' && ev.Ctrl):
			st.searchMode = false
			st.previewID = ""
			st.statusMsg = "Refreshing..."
			st.draw()
			if err := st.reload(); err != nil {
				st.statusMsg = "Error: " + err.Error()
			} else {
				st.statusMsg = "Refreshed"
			}
			st.loadPreview()
		case (ev.Kind == "char" && ev.Rune == 'd' && !ev.Ctrl) || (ev.Kind == "char" && ev.Rune == 'd' && ev.Ctrl):
			st.downloadSelected()
		case ev.Kind == "char" && ev.Rune == 'c' && !ev.Ctrl:
			st.shareSelected()
		case ev.Kind == "char" && ev.Rune == 'o' && !ev.Ctrl:
			st.openInBrowser()
		case ev.Kind == "char" && ev.Rune == 'u' && !ev.Ctrl:
			st.promptMode = "upload"
			st.promptInput = ""
			st.statusMsg = "Local file path to upload into current folder:"
		case ev.Kind == "char" && ev.Rune == 't' && !ev.Ctrl:
			st.promptMode = "tag"
			st.promptInput = ""
			st.statusMsg = "Tags to apply (space-separated, prefix with - to remove):"
		case ev.Kind == "char" && ev.Rune == 'g' && !ev.Ctrl:
			st.promptMode = "grab"
			st.promptInput = ""
			st.statusMsg = "Enter media URL (YouTube / Reddit / X / TikTok) to download into this folder:"
		case ev.Kind == "char" && ev.Rune == 'n' && !ev.Ctrl:
			st.promptMode = "mkdir"
			st.promptInput = ""
			st.statusMsg = "New folder name:"
		case (ev.Kind == "char" && ev.Rune == 's' && !ev.Ctrl) || (ev.Kind == "char" && ev.Rune == 's' && ev.Ctrl) || (ev.Kind == "tab" && ev.Shift):
			st.cycleServer()
		case ev.Kind == "mouse":
			st.handleMouse(ev)
		case ev.Kind == "char" && ev.Rune == ' ' && !ev.Ctrl:
			st.toggleSelect()
		case ev.Kind == "char" && ev.Rune == 'x' && !ev.Ctrl:
			st.trashSelected()
		case ev.Kind == "esc":
			if len(st.selectedIDs) > 0 {
				st.selectedIDs = make(map[string]bool)
				st.statusMsg = "Cleared selection"
				break
			}
			if st.searchMode {
				st.searchMode = false
				_ = st.reload()
				st.statusMsg = "Returned to folder"
				st.loadPreview()
			}
		}
		st.draw()
	}
}

func (st *tuiState) refreshSize() {
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w < 40 || h < 12 {
		w, h = 100, 30
	}
	st.width = w
	st.height = h
}

func (st *tuiState) curFolder() Node {
	return st.stack[len(st.stack)-1]
}

func (st *tuiState) breadcrumb() string {
	var parts []string
	for _, n := range st.stack {
		if n.Name != "" && n.Name != "Drive" {
			parts = append(parts, n.Name)
		}
	}
	if len(parts) == 0 {
		return "/"
	}
	return "/" + strings.Join(parts, "/")
}

func (st *tuiState) reload() error {
	items, err := st.client.ListChildren(st.ctx, st.curFolder().ID)
	if err != nil {
		return err
	}
	sort.Slice(items, func(i, j int) bool {
		if (items[i].Kind == "folder") != (items[j].Kind == "folder") {
			return items[i].Kind == "folder"
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	st.items = items
	if st.cursor >= len(st.items) {
		st.cursor = maxInt(0, len(st.items)-1)
	}
	st.offset = 0
	return nil
}

func (st *tuiState) openSelected() {
	if len(st.items) == 0 || st.cursor >= len(st.items) {
		return
	}
	sel := st.items[st.cursor]
	if sel.Kind == "folder" {
		st.searchMode = false
		st.stack = append(st.stack, sel)
		st.cursor = 0
		st.offset = 0
		if err := st.reload(); err != nil {
			st.statusMsg = "Error: " + err.Error()
		} else {
			st.statusMsg = fmt.Sprintf("Opened %s (%d items)", sel.Name, len(st.items))
		}
		st.loadPreview()
	} else {
		st.openInBrowser()
	}
}

func (st *tuiState) goUp() {
	if st.searchMode {
		st.searchMode = false
		_ = st.reload()
		st.statusMsg = "Back to " + st.breadcrumb()
		st.loadPreview()
		return
	}
	if len(st.stack) <= 1 {
		return
	}
	st.stack = st.stack[:len(st.stack)-1]
	st.cursor = 0
	st.offset = 0
	_ = st.reload()
	st.statusMsg = "Up to " + st.breadcrumb()
	st.loadPreview()
}

func (st *tuiState) loadPreview() {
	if len(st.items) == 0 || st.cursor >= len(st.items) {
		st.previewID = ""
		st.previewText = ""
		st.previewImg = nil
		st.previewPNG = nil
		st.previewImgDims = ""
		return
	}
	sel := st.items[st.cursor]
	if sel.ID == st.previewID {
		return
	}
	st.previewID = sel.ID
	st.previewText = ""
	st.previewImg = nil
	st.previewPNG = nil
	st.previewImgDims = ""

	if sel.Kind == "folder" {
		return
	}

	// Visual preview (Kitty Graphics Protocol or Truecolor Half-Block fallback)
	if st.imgProto != ProtoNone && nodeSupportsVisualPreview(sel) {
		if img, err := fetchNodePreviewImage(st.ctx, st.client, sel); err == nil && img != nil {
			st.previewImg = img
			b := img.Bounds()
			st.previewImgDims = fmt.Sprintf("%dx%d", b.Dx(), b.Dy())
			if st.imgProto == ProtoKitty || st.imgProto == ProtoITerm2 {
				if pngBytes, err := encodePNGBytes(img, 720); err == nil {
					st.previewPNG = pngBytes
				}
			}
			return
		}
	}

	// Text/code/markdown preview
	if sel.Size > 256*1024 {
		return
	}
	m := strings.ToLower(sel.Mime)
	ext := strings.ToLower(filepath.Ext(sel.Name))
	isText := strings.HasPrefix(m, "text/") || strings.Contains(m, "json") || strings.Contains(m, "yaml") ||
		ext == ".md" || ext == ".txt" || ext == ".go" || ext == ".rs" || ext == ".ts" || ext == ".js" || ext == ".py" || ext == ".sh" || ext == ".toml"
	if !isText {
		return
	}
	req, err := http.NewRequestWithContext(st.ctx, http.MethodGet, st.client.BaseURL+"/api/v1/nodes/"+url.PathEscape(sel.ID)+"/content", nil)
	if err != nil {
		return
	}
	if st.client.Token != "" {
		req.Header.Set("Authorization", "Bearer "+st.client.Token)
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	st.previewText = string(raw)
}

func (st *tuiState) downloadSelected() {
	targets := st.selectedTargets()
	if len(targets) == 0 {
		return
	}
	var totalBytes int64
	okCount := 0
	for _, sel := range targets {
		endpoint := st.client.BaseURL + "/api/v1/nodes/" + url.PathEscape(sel.ID) + "/download"
		dest := sel.Name
		if sel.Kind == "folder" {
			endpoint = st.client.BaseURL + "/api/v1/nodes/" + url.PathEscape(sel.ID) + "/zip"
			dest += ".zip"
		}
		st.statusMsg = fmt.Sprintf("Downloading %s (%d/%d)...", dest, okCount+1, len(targets))
		st.draw()
		n, _, err := downloadURLResumable(st.ctx, &http.Client{Timeout: 0}, endpoint, st.client.Token, dest, sel.Size, true, nil, nil, nil)
		if err != nil {
			st.statusMsg = "Download failed: " + err.Error()
			return
		}
		totalBytes += n
		okCount++
	}
	st.selectedIDs = make(map[string]bool)
	st.statusMsg = fmt.Sprintf("✓ Downloaded %d item(s) (%s) to current directory", okCount, humanSize(totalBytes))
}

func (st *tuiState) shareSelected() {
	if len(st.items) == 0 || st.cursor >= len(st.items) {
		return
	}
	sel := st.items[st.cursor]
	var link map[string]any
	err := st.client.doJSON(st.ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(sel.ID)+"/links", map[string]any{"mode": "download"}, &link)
	if err != nil {
		st.statusMsg = "Share failed: " + err.Error()
		return
	}
	u := fmt.Sprintf("%v", link["url"])
	copyToClipboard(u)
	st.statusMsg = "✓ Share link copied: " + u
}

func (st *tuiState) openInBrowser() {
	if len(st.items) == 0 || st.cursor >= len(st.items) {
		return
	}
	sel := st.items[st.cursor]
	u := st.client.BaseURL + "/f/" + url.PathEscape(sel.ID)
	openBrowser(u)
	st.statusMsg = "Opened " + u
}

func (st *tuiState) cycleServer() {
	if st.cfg == nil || len(st.cfg.Profiles) <= 1 {
		st.statusMsg = "Only 1 server configured — add more with: pockd login <url> --name <alias>"
		return
	}
	var names []string
	for k := range st.cfg.Profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	curIdx := 0
	for i, k := range names {
		if k == st.profile.Name {
			curIdx = i
			break
		}
	}
	nextName := names[(curIdx+1)%len(names)]
	nextProf := st.cfg.Profiles[nextName]
	nextClient := newClient(nextProf)
	root, err := nextClient.ResolveNode(st.ctx, "/")
	if err != nil {
		st.statusMsg = fmt.Sprintf("Failed switching to %s: %v", nextName, err)
		return
	}
	st.profile = nextProf
	st.client = nextClient
	st.stack = []Node{*root}
	st.searchMode = false
	st.cursor = 0
	st.offset = 0
	st.previewID = ""
	_ = st.reload()
	st.loadPreview()
	st.statusMsg = fmt.Sprintf("Switched to server %s (%s)", nextName, nextProf.URL)
}

func (st *tuiState) handlePromptKey(ev termKey) bool {
	switch ev.Kind {
	case "esc":
		st.promptMode = ""
		st.promptInput = ""
		st.statusMsg = "Cancelled"
		return true
	case "enter":
		mode := st.promptMode
		val := strings.TrimSpace(st.promptInput)
		st.promptMode = ""
		st.promptInput = ""
		if val == "" {
			st.statusMsg = "Cancelled"
			return true
		}
		st.executePrompt(mode, val)
		return true
	case "backspace":
		r := []rune(st.promptInput)
		if len(r) > 0 {
			st.promptInput = string(r[:len(r)-1])
		}
		return true
	case "char":
		if ev.Ctrl && ev.Rune == 'c' {
			st.promptMode = ""
			st.promptInput = ""
			st.statusMsg = "Cancelled"
			return true
		}
		if !ev.Ctrl && !ev.Alt && ev.Rune >= 32 {
			st.promptInput += string(ev.Rune)
			return true
		}
	}
	return false
}

func (st *tuiState) executePrompt(mode, val string) {
	switch mode {
	case "search":
		var out struct {
			Items []struct {
				Node Node `json:"node"`
			} `json:"items"`
		}
		qs := url.Values{}
		qs.Set("q", val)
		qs.Set("limit", "40")
		if err := st.client.doJSON(st.ctx, http.MethodGet, "/api/v1/search?"+qs.Encode(), nil, &out); err != nil {
			st.statusMsg = "Search error: " + err.Error()
			return
		}
		hits := make([]Node, 0, len(out.Items))
		for _, it := range out.Items {
			hits = append(hits, it.Node)
		}
		st.searchMode = true
		st.searchQuery = val
		st.items = hits
		st.cursor = 0
		st.offset = 0
		st.previewID = ""
		st.loadPreview()
		st.statusMsg = fmt.Sprintf("Search %q: %d matches (Esc to go back)", val, len(hits))
	case "upload":
		p := val
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		st.statusMsg = "Uploading " + filepath.Base(p) + "..."
		st.draw()
		n, err := uploadFileCore(st.ctx, st.client, p, st.curFolder().ID, "rename", nil, "", 4, nil, nil, nil)
		if err != nil {
			st.statusMsg = "Upload failed: " + err.Error()
			return
		}
		_ = st.reload()
		st.statusMsg = fmt.Sprintf("✓ Uploaded %s (%s)", n.Name, humanSize(n.Size))
	case "mkdir":
		var created Node
		if err := st.client.doJSON(st.ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(st.curFolder().ID)+"/folders", map[string]any{
			"name":     val,
			"conflict": "rename",
		}, &created); err != nil {
			st.statusMsg = "mkdir failed: " + err.Error()
			return
		}
		_ = st.reload()
		st.statusMsg = "✓ Created folder " + created.Name
	case "tag":
		targets := st.selectedTargets()
		if len(targets) == 0 {
			return
		}
		var addT, remT []string
		for _, tok := range strings.Fields(val) {
			if strings.HasPrefix(tok, "-") && len(tok) > 1 {
				remT = append(remT, strings.TrimPrefix(tok[1:], "#"))
			} else {
				addT = append(addT, strings.TrimPrefix(tok, "#"))
			}
		}
		for _, sel := range targets {
			if err := st.client.doJSON(st.ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(sel.ID)+"/tags", map[string]any{
				"add":    addT,
				"remove": remT,
			}, nil); err != nil {
				st.statusMsg = "Tag failed: " + err.Error()
				return
			}
		}
		st.selectedIDs = make(map[string]bool)
		_ = st.reload()
		st.statusMsg = fmt.Sprintf("✓ Updated tags on %d item(s)", len(targets))
	case "grab":
		st.statusMsg = "Queueing yt-dlp grab into " + st.curFolder().Name + "..."
		st.draw()
		var bindingsResp struct {
			Items []struct {
				ID            string `json:"id"`
				PluginID      string `json:"plugin_id"`
				ScopeFolderID string `json:"scope_folder_id"`
				Enabled       bool   `json:"enabled"`
			} `json:"items"`
		}
		_ = st.client.doJSON(st.ctx, http.MethodGet, "/api/v1/plugins/bindings", nil, &bindingsResp)
		var bID string
		for _, b := range bindingsResp.Items {
			if b.PluginID == "pock.media-downloader" && b.Enabled && b.ScopeFolderID == st.curFolder().ID {
				bID = b.ID
				break
			}
		}
		if bID == "" {
			var created struct {
				ID string `json:"id"`
			}
			if err := st.client.doJSON(st.ctx, http.MethodPost, "/api/v1/plugins/bindings", map[string]any{
				"plugin_id":       "pock.media-downloader",
				"scope_folder_id": st.curFolder().ID,
				"enabled":         true,
			}, &created); err != nil {
				st.statusMsg = "Grab failed: " + err.Error()
				return
			}
			bID = created.ID
		}
		if err := st.client.doJSON(st.ctx, http.MethodPost, "/api/v1/plugins/"+url.PathEscape(bID)+"/actions/download", map[string]any{"url": val}, nil); err != nil {
			st.statusMsg = "Grab failed: " + err.Error()
			return
		}
		st.statusMsg = "✓ Queued media download into " + st.curFolder().Name
	}
}

func (st *tuiState) draw() {
	var sb strings.Builder
	// Clear prior Kitty image before redrawing text cells so nothing ghosts
	if st.kittyHasImage {
		sb.WriteString(kittyDeleteIDSeq(1))
		st.kittyHasImage = false
	}
	sb.WriteString(syncUpdateBegin + "\033[H")

	w := st.width
	h := st.height
	leftW := w * 52 / 100
	if leftW < 34 {
		leftW = 34
	}
	rightW := w - leftW - 3
	if rightW < 20 {
		rightW = 20
	}

	// Top header bar
	profName := st.profile.Name
	if profName == "" {
		profName = "default"
	}
	protoBadge := ""
	if st.imgProto == ProtoKitty {
		protoBadge = " · kitty"
	} else if st.imgProto == ProtoITerm2 {
		protoBadge = " · iterm2"
	}
	title := fmt.Sprintf(" POCKD  ● %s (%s%s) ", profName, strings.TrimPrefix(strings.TrimPrefix(st.profile.URL, "https://"), "http://"), protoBadge)
	loc := st.breadcrumb()
	if st.searchMode {
		loc = "search: " + st.searchQuery
	}
	headerRight := fmt.Sprintf(" %s (%d items) ", loc, len(st.items))
	pad := w - len([]rune(title)) - len([]rune(headerRight))
	if pad < 1 {
		pad = 1
	}
	sb.WriteString("\033[1;30;46m")
	sb.WriteString(truncLabel(title+strings.Repeat(" ", pad)+headerRight, w))
	sb.WriteString("\033[0m\033[K\r\n")

	bodyH := h - 4
	if bodyH < 5 {
		bodyH = 5
	}
	if st.cursor < st.offset {
		st.offset = st.cursor
	}
	if st.cursor >= st.offset+bodyH {
		st.offset = st.cursor - bodyH + 1
	}

	rightLines, imgRowOffset := st.buildInspectorLines(rightW, bodyH)

	for row := 0; row < bodyH; row++ {
		idx := st.offset + row
		var leftStr string
		selected := idx == st.cursor && idx < len(st.items)
		if idx < len(st.items) {
			it := st.items[idx]
			icon := "📄"
			if it.Kind == "folder" {
				icon = "📁"
			} else {
				m := strings.ToLower(it.Mime)
				switch {
				case strings.HasPrefix(m, "video/"):
					icon = "🎬"
				case strings.HasPrefix(m, "image/"):
					icon = "🖼"
				case strings.HasPrefix(m, "audio/"):
					icon = "🎵"
				}
			}
			sz := "dir"
			if it.Kind != "folder" {
				sz = humanSize(it.Size)
			}
			nameW := leftW - 14
			if nameW < 10 {
				nameW = 10
			}
			name := it.Name
			if it.Kind == "folder" {
				name += "/"
			}
			mark := " "
			if st.selectedIDs[it.ID] {
				mark = "✓"
			}
			leftStr = fmt.Sprintf("%s%s %-*s %8s ", mark, icon, nameW, truncLabel(name, nameW), sz)
		} else if row == 0 && len(st.items) == 0 {
			leftStr = "   (empty folder)"
		}

		lr := []rune(leftStr)
		if len(lr) > leftW {
			leftStr = string(lr[:leftW])
		} else if len(lr) < leftW {
			leftStr += strings.Repeat(" ", leftW-len(lr))
		}

		if selected {
			sb.WriteString("\033[1;30;42m" + leftStr + "\033[0m")
		} else {
			sb.WriteString(leftStr)
		}

		sb.WriteString("\033[2m │ \033[0m")
		if row < len(rightLines) {
			sb.WriteString(rightLines[row])
		}
		sb.WriteString("\033[K\r\n")
	}

	hotkeys := " [↑↓/Mouse] Move  [Space] Mark  [Enter] Open  [/|Ctrl+F] Search  [d] Download  [x] Trash  [Drop file] Upload  [c] Share  [t] Tag  [s] Server  [q] Quit"
	sb.WriteString("\033[2m" + strings.Repeat("─", w) + "\033[0m\r\n")
	if st.promptMode != "" {
		sb.WriteString("\033[1;33m " + st.statusMsg + "\033[0m\033[K\r\n")
		sb.WriteString("\033[1;36m > " + st.promptInput + "█\033[0m\033[K")
	} else {
		sb.WriteString("\033[36m " + truncLabel(st.statusMsg, w-1) + "\033[0m\033[K\r\n")
		sb.WriteString("\033[2m" + truncLabel(hotkeys, w) + "\033[0m\033[K")
	}

	// Emit Kitty Graphics true-pixel preview directly into the right inspector box!
	if (st.imgProto == ProtoKitty || st.imgProto == ProtoITerm2) && len(st.previewPNG) > 0 && st.previewImg != nil && imgRowOffset > 0 {
		availRows := bodyH - imgRowOffset
		availCols := rightW - 1
		if availRows >= 4 && availCols >= 12 {
			cols, rows := fitCellBox(st.previewImg, availCols, availRows)
			termRow := 1 + imgRowOffset + 1 // 1-indexed: header(1) + offset + 1
			termCol := leftW + 4            // leftW + " │ "(3) + 1
			fmt.Fprintf(&sb, "\033[%d;%dH", termRow, termCol)
			if st.imgProto == ProtoKitty {
				sb.WriteString(kittyTransmitSeq(st.previewPNG, cols, rows, 1, true))
				st.kittyHasImage = true
			} else {
				sb.WriteString(iterm2TransmitSeq(st.previewPNG, cols, rows))
			}
		}
	}

	sb.WriteString(syncUpdateEnd)
	fmt.Print(sb.String())
}

func (st *tuiState) buildInspectorLines(w, h int) ([]string, int) {
	if len(st.items) == 0 || st.cursor >= len(st.items) {
		return []string{"\033[2mSelect a file or folder to inspect\033[0m"}, 0
	}
	sel := st.items[st.cursor]
	lines := []string{
		"\033[1;36m" + truncLabel(sel.Name, w) + "\033[0m",
		"\033[2m" + strings.Repeat("─", minInt(w, 38)) + "\033[0m",
		fmt.Sprintf("\033[2mKind:\033[0m    %s", sel.Kind),
	}
	if sel.Kind != "folder" {
		lines = append(lines, fmt.Sprintf("\033[2mSize:\033[0m    %s", humanSize(sel.Size)))
	}
	if sel.Mime != "" {
		lines = append(lines, fmt.Sprintf("\033[2mMIME:\033[0m    %s", truncLabel(sel.Mime, w-9)))
	}
	if st.previewImgDims != "" {
		lines = append(lines, fmt.Sprintf("\033[2mPreview:\033[0m %s \033[2m[%s]\033[0m", st.previewImgDims, st.imgProto))
	}
	if sel.UpdatedAt != "" {
		lines = append(lines, fmt.Sprintf("\033[2mUpdated:\033[0m %s", shortDate(sel.UpdatedAt)))
	}
	if tags := sel.TagStrings(); len(tags) > 0 {
		lines = append(lines, fmt.Sprintf("\033[2mTags:\033[0m    \033[36m#%s\033[0m", truncLabel(strings.Join(tags, " #"), w-10)))
	}

	imgRowOffset := 0
	if st.previewImg != nil {
		lines = append(lines, "")
		imgRowOffset = len(lines)
		if st.imgProto == ProtoBlocks {
			availRows := h - len(lines)
			if availRows >= 4 {
				lines = append(lines, renderHalfBlockLines(st.previewImg, w-1, availRows)...)
			}
		}
		return lines, imgRowOffset
	}

	if st.previewText != "" {
		lines = append(lines, "", "\033[1mPreview\033[0m", "\033[2m"+strings.Repeat("─", minInt(w, 38))+"\033[0m")
		for _, pl := range strings.Split(strings.ReplaceAll(st.previewText, "\r\n", "\n"), "\n") {
			if len(lines) >= h {
				break
			}
			lines = append(lines, truncLabel(strings.ReplaceAll(pl, "\t", "  "), w))
		}
	}
	return lines, 0
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (st *tuiState) selectedTargets() []Node {
	if len(st.selectedIDs) > 0 {
		var out []Node
		for _, it := range st.items {
			if st.selectedIDs[it.ID] {
				out = append(out, it)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if len(st.items) > 0 && st.cursor < len(st.items) {
		return []Node{st.items[st.cursor]}
	}
	return nil
}

func (st *tuiState) toggleSelect() {
	if len(st.items) == 0 || st.cursor >= len(st.items) {
		return
	}
	id := st.items[st.cursor].ID
	if st.selectedIDs[id] {
		delete(st.selectedIDs, id)
	} else {
		st.selectedIDs[id] = true
	}
	if st.cursor < len(st.items)-1 {
		st.cursor++
		st.loadPreview()
	}
	st.statusMsg = fmt.Sprintf("%d item(s) marked (d download · t tag · x trash · Esc clear)", len(st.selectedIDs))
}

func (st *tuiState) handleMouse(ev termKey) {
	switch ev.MouseB {
	case 64: // wheel up
		if st.cursor > 0 {
			st.cursor--
			st.loadPreview()
		}
	case 65: // wheel down
		if st.cursor < len(st.items)-1 {
			st.cursor++
			st.loadPreview()
		}
	case 0: // left click
		bodyRow := ev.MouseY - 2 // row 1 = header, row 2 = first item
		idx := st.offset + bodyRow
		if bodyRow >= 0 && idx >= 0 && idx < len(st.items) {
			now := time.Now()
			if idx == st.lastClickRow && now.Sub(st.lastClickAt) < 420*time.Millisecond {
				st.cursor = idx
				st.openSelected()
				st.lastClickRow = -1
			} else {
				st.cursor = idx
				st.lastClickRow = idx
				st.lastClickAt = now
				st.loadPreview()
			}
		}
	}
}

func (st *tuiState) trashSelected() {
	targets := st.selectedTargets()
	if len(targets) == 0 {
		return
	}
	okCount := 0
	for _, t := range targets {
		if err := st.client.doJSON(st.ctx, http.MethodDelete, "/api/v1/nodes/"+url.PathEscape(t.ID), nil, nil); err == nil {
			okCount++
		}
	}
	st.selectedIDs = make(map[string]bool)
	st.previewID = ""
	_ = st.reload()
	st.loadPreview()
	st.statusMsg = fmt.Sprintf("✓ Moved %d item(s) to trash", okCount)
}

func parseShellDroppedPaths(raw string) []string {
	var paths []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	flush := func() {
		p := strings.TrimSpace(cur.String())
		cur.Reset()
		if p == "" {
			return
		}
		p = strings.TrimPrefix(p, "file://")
		if unesc, err := url.PathUnescape(p); err == nil && strings.Contains(p, "%") {
			p = unesc
		}
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		paths = append(paths, p)
	}
	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && !inSingle {
			escaped = true
			continue
		}
		if r == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if r == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble && (r == ' ' || r == '\n' || r == '\r' || r == '\t') {
			flush()
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	return paths
}

func (st *tuiState) handleDroppedPaths(raw string) {
	if st.promptMode != "" {
		st.promptInput += strings.TrimSpace(raw)
		return
	}
	paths := parseShellDroppedPaths(raw)
	uploaded := 0
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		st.statusMsg = "Uploading dropped " + filepath.Base(p) + "..."
		st.draw()
		if fi.IsDir() {
			target := strings.TrimRight(st.breadcrumb(), "/") + "/" + filepath.Base(p)
			if err := executeSyncOnce(st.ctx, st.client, true, p, target, false, false, 4, 0, nil); err == nil {
				uploaded++
			}
		} else {
			if _, err := uploadFileCore(st.ctx, st.client, p, st.curFolder().ID, "rename", nil, "", 4, nil, nil, nil); err == nil {
				uploaded++
			}
		}
	}
	if uploaded > 0 {
		_ = st.reload()
		st.loadPreview()
		st.statusMsg = fmt.Sprintf("✓ Uploaded %d dropped item(s) into %s", uploaded, st.curFolder().Name)
	} else {
		st.statusMsg = "Drop ignored (no readable local file path detected)"
	}
}
