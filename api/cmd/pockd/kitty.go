package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// ── Terminal Protocol Detection ──────────────────────────────────────────────

type ImageProtocol string

const (
	ProtoNone   ImageProtocol = "none"
	ProtoBlocks ImageProtocol = "blocks"
	ProtoKitty  ImageProtocol = "kitty"
	ProtoITerm2 ImageProtocol = "iterm2"
)

func detectImageProtocol() ImageProtocol {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("POCKD_IMAGE_PROTOCOL"))) {
	case "kitty":
		return ProtoKitty
	case "iterm2", "iterm":
		return ProtoITerm2
	case "blocks", "halfblock", "ansi":
		return ProtoBlocks
	case "none", "off":
		return ProtoNone
	}
	if globalNoColor {
		return ProtoNone
	}
	termEnv := strings.ToLower(os.Getenv("TERM"))
	prog := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	inTmux := os.Getenv("TMUX") != ""

	_ = inTmux
	if os.Getenv("KITTY_WINDOW_ID") != "" ||
		os.Getenv("REX_BLOCK") != "" ||
		strings.Contains(termEnv, "kitty") ||
		strings.Contains(termEnv, "ghostty") ||
		strings.Contains(termEnv, "rex") ||
		strings.Contains(prog, "rex") ||
		prog == "ghostty" ||
		prog == "wezterm" ||
		prog == "kitty" ||
		os.Getenv("KONSOLE_VERSION") != "" {
		return ProtoKitty
	}
	if prog == "iterm.app" || os.Getenv("ITERM_SESSION_ID") != "" || prog == "mintty" || prog == "hyper" {
		return ProtoITerm2
	}
	return ProtoBlocks
}

func supportsKittyKeyboard() bool {
	if strings.EqualFold(os.Getenv("POCKD_KITTY_KEYBOARD"), "0") || strings.EqualFold(os.Getenv("POCKD_KITTY_KEYBOARD"), "off") {
		return false
	}
	if os.Getenv("TMUX") != "" {
		return false
	}
	termEnv := strings.ToLower(os.Getenv("TERM"))
	prog := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	return os.Getenv("KITTY_WINDOW_ID") != "" ||
		os.Getenv("REX_BLOCK") != "" ||
		strings.Contains(termEnv, "kitty") ||
		strings.Contains(termEnv, "ghostty") ||
		strings.Contains(termEnv, "rex") ||
		strings.Contains(termEnv, "foot") ||
		strings.Contains(prog, "rex") ||
		prog == "ghostty" ||
		prog == "wezterm" ||
		prog == "kitty"
}

// Push/Pop Kitty Keyboard Protocol (disambiguate escape codes = flag 1).
const (
	kittyKbdPush = "\033[>1u"
	kittyKbdPop  = "\033[<u"
)

// ── Unified Key Event Parser (Legacy ANSI + Kitty CSI-u Keyboard Protocol) ───

type termKey struct {
	Kind string // "char", "up", "down", "left", "right", "enter", "esc", "backspace", "tab", "pgup", "pgdn", "home", "end"
	Rune rune
	Ctrl bool
	Alt  bool
	Shift  bool
	MouseB int
	MouseX int
	MouseY int
	Text   string
}

func parseTermKey(b []byte) termKey {
	n := len(b)
	if n == 0 {
		return termKey{}
	}
	// Single-byte control & printable chars
	if n == 1 {
		switch b[0] {
		case 3:
			return termKey{Kind: "char", Rune: 'c', Ctrl: true}
		case 4:
			return termKey{Kind: "char", Rune: 'd', Ctrl: true}
		case 6:
			return termKey{Kind: "char", Rune: 'f', Ctrl: true}
		case 18:
			return termKey{Kind: "char", Rune: 'r', Ctrl: true}
		case 19:
			return termKey{Kind: "char", Rune: 's', Ctrl: true}
		case 9:
			return termKey{Kind: "tab"}
		case 13, 10:
			return termKey{Kind: "enter"}
		case 27:
			return termKey{Kind: "esc"}
		case 127, 8:
			return termKey{Kind: "backspace"}
		default:
			if b[0] >= 32 {
				return termKey{Kind: "char", Rune: rune(b[0])}
			}
			return termKey{}
		}
	}

	// CSI sequences: \x1b[...
	if n >= 3 && b[0] == 27 && b[1] == '[' {
		if len(b) > 5 && b[2] == '<' {
			seq := string(b[3:])
			last := seq[len(seq)-1]
			if last == 'M' || last == 'm' {
				parts := strings.Split(seq[:len(seq)-1], ";")
				if len(parts) == 3 {
					btn, e1 := strconv.Atoi(parts[0])
					x, e2 := strconv.Atoi(parts[1])
					y, e3 := strconv.Atoi(parts[2])
					if e1 == nil && e2 == nil && e3 == nil {
						if last == 'm' {
							return termKey{}
						}
						return termKey{Kind: "mouse", MouseB: btn, MouseX: x, MouseY: y}
					}
				}
			}
		}
		seq := string(b[2:])
		// Kitty Keyboard Protocol CSI-u: <codepoint>[;<modifiers>[:event]]u
		if strings.HasSuffix(seq, "u") {
			return parseKittyCSIu(strings.TrimSuffix(seq, "u"))
		}
		// Legacy / Kitty arrow & nav sequences (with optional 1;<mod> prefix)
		last := seq[len(seq)-1]
		mod := 1
		if semi := strings.IndexByte(seq[:len(seq)-1], ';'); semi >= 0 {
			mPart := seq[semi+1 : len(seq)-1]
			if colon := strings.IndexByte(mPart, ':'); colon >= 0 {
				mPart = mPart[:colon]
			}
			if v, err := strconv.Atoi(mPart); err == nil {
				mod = v
			}
		}
		shift, alt, ctrl := decodeCSIModifiers(mod)
		switch last {
		case 'A':
			return termKey{Kind: "up", Shift: shift, Alt: alt, Ctrl: ctrl}
		case 'B':
			return termKey{Kind: "down", Shift: shift, Alt: alt, Ctrl: ctrl}
		case 'C':
			return termKey{Kind: "right", Shift: shift, Alt: alt, Ctrl: ctrl}
		case 'D':
			return termKey{Kind: "left", Shift: shift, Alt: alt, Ctrl: ctrl}
		case 'H':
			return termKey{Kind: "home", Shift: shift, Alt: alt, Ctrl: ctrl}
		case 'F':
			return termKey{Kind: "end", Shift: shift, Alt: alt, Ctrl: ctrl}
		case 'Z':
			return termKey{Kind: "tab", Shift: true}
		case '~':
			num := seq[:len(seq)-1]
			if semi := strings.IndexByte(num, ';'); semi >= 0 {
				num = num[:semi]
			}
			switch num {
			case "5":
				return termKey{Kind: "pgup", Shift: shift, Alt: alt, Ctrl: ctrl}
			case "6":
				return termKey{Kind: "pgdn", Shift: shift, Alt: alt, Ctrl: ctrl}
			}
		}
	}

	// Multi-byte UTF-8 printable character
	r := []rune(string(b))
	if len(r) == 1 && r[0] >= 32 {
		return termKey{Kind: "char", Rune: r[0]}
	}
	return termKey{}
}

func decodeCSIModifiers(mod int) (shift, alt, ctrl bool) {
	if mod <= 1 {
		return false, false, false
	}
	bits := mod - 1
	return (bits & 1) != 0, (bits & 2) != 0, (bits & 4) != 0
}

func parseKittyCSIu(body string) termKey {
	parts := strings.Split(body, ";")
	cpStr := parts[0]
	if colon := strings.IndexByte(cpStr, ':'); colon >= 0 {
		cpStr = cpStr[:colon]
	}
	cp, err := strconv.Atoi(cpStr)
	if err != nil {
		return termKey{}
	}
	mod := 1
	if len(parts) > 1 {
		mStr := parts[1]
		if colon := strings.IndexByte(mStr, ':'); colon >= 0 {
			// Ignore key-release events (event type 3) if ever enabled
			if strings.HasSuffix(mStr, ":3") {
				return termKey{}
			}
			mStr = mStr[:colon]
		}
		if v, err := strconv.Atoi(mStr); err == nil {
			mod = v
		}
	}
	shift, alt, ctrl := decodeCSIModifiers(mod)
	switch cp {
	case 27:
		return termKey{Kind: "esc", Shift: shift, Alt: alt, Ctrl: ctrl}
	case 13:
		return termKey{Kind: "enter", Shift: shift, Alt: alt, Ctrl: ctrl}
	case 9:
		return termKey{Kind: "tab", Shift: shift, Alt: alt, Ctrl: ctrl}
	case 127, 8:
		return termKey{Kind: "backspace", Shift: shift, Alt: alt, Ctrl: ctrl}
	default:
		r := rune(cp)
		if shift && r >= 'a' && r <= 'z' {
			r = r - 'a' + 'A'
		}
		return termKey{Kind: "char", Rune: r, Shift: shift, Alt: alt, Ctrl: ctrl}
	}
}

// ── Image Fetching & Encoding ────────────────────────────────────────────────

func nodeSupportsVisualPreview(n Node) bool {
	if n.Kind == "folder" {
		return false
	}
	if n.HasThumb {
		return true
	}
	m := strings.ToLower(n.Mime)
	if strings.HasPrefix(m, "image/") || strings.HasPrefix(m, "video/") || strings.Contains(m, "pdf") {
		return true
	}
	switch strings.ToLower(filepath.Ext(n.Name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".heic", ".avif", ".mp4", ".mov", ".mkv", ".webm", ".pdf":
		return true
	}
	return false
}

func fetchNodePreviewImage(ctx context.Context, c *Client, n Node) (image.Image, error) {
	hc := &http.Client{Timeout: 6 * time.Second}
	tryFetch := func(path string, maxBytes int64) (image.Image, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-Drive-Request", "1")
		req.Header.Set("User-Agent", "pockd/"+Version)
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		if err != nil {
			return nil, err
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		return img, err
	}

	// 1. Prefer server-generated thumbnail (fast for photos, videos & PDFs!)
	if img, err := tryFetch("/api/v1/nodes/"+url.PathEscape(n.ID)+"/thumbnail?size=large", 4<<20); err == nil {
		return img, nil
	}
	// 2. Fallback to raw /content for direct images under 12 MB
	if strings.HasPrefix(strings.ToLower(n.Mime), "image/") && n.Size <= 12<<20 {
		return tryFetch("/api/v1/nodes/"+url.PathEscape(n.ID)+"/content", 12<<20)
	}
	return nil, fmt.Errorf("no preview available for %s", n.Name)
}

func resizeImageFit(src image.Image, maxW, maxH int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return src
	}
	if sw <= maxW && sh <= maxH {
		return src
	}
	scaleW := float64(maxW) / float64(sw)
	scaleH := float64(maxH) / float64(sh)
	scale := scaleW
	if scaleH < scale {
		scale = scaleH
	}
	dw := maxInt(1, int(float64(sw)*scale))
	dh := maxInt(1, int(float64(sh)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)
	return dst
}

// fitCellBox calculates terminal (cols, rows) preserving image aspect ratio (~2:1 cell aspect).
func fitCellBox(img image.Image, maxCols, maxRows int) (cols, rows int) {
	b := img.Bounds()
	sw, sh := float64(b.Dx()), float64(b.Dy())
	if sw <= 0 || sh <= 0 || maxCols <= 0 || maxRows <= 0 {
		return maxInt(1, maxCols), maxInt(1, maxRows)
	}
	// Terminal cells are roughly 2x taller than wide (aspect ~0.5)
	aspect := sw / sh
	c := maxCols
	r := int(float64(c) / (aspect * 2.0) + 0.5)
	if r > maxRows {
		r = maxRows
		c = int(float64(r) * aspect * 2.0 + 0.5)
	}
	if c < 1 {
		c = 1
	}
	if r < 1 {
		r = 1
	}
	if c > maxCols {
		c = maxCols
	}
	if r > maxRows {
		r = maxRows
	}
	return c, r
}

func encodePNGBytes(img image.Image, maxDim int) ([]byte, error) {
	scaled := resizeImageFit(img, maxDim, maxDim)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, scaled); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ── Kitty Graphics Protocol Emitter (APC G, f=100, chunked 4096B) ────────────

func kittyDeleteAllSeq() string {
	return wrapTmuxPassthrough("\033_Ga=d,d=A,q=2\033\\")
}

func kittyDeleteIDSeq(id uint32) string {
	return wrapTmuxPassthrough(fmt.Sprintf("\033_Ga=d,d=i,i=%d,q=2\033\\", id))
}

func kittyTransmitSeq(pngBytes []byte, cols, rows int, imageID uint32, keepCursor bool) string {
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	const chunkLen = 4096
	var sb strings.Builder
	sb.Grow(len(b64) + 256)
	for off := 0; off < len(b64); off += chunkLen {
		end := off + chunkLen
		more := 1
		if end >= len(b64) {
			end = len(b64)
			more = 0
		}
		if off == 0 {
			cFlag := ""
			if keepCursor {
				cFlag = ",C=1"
			}
			idFlag := ""
			if imageID > 0 {
				idFlag = fmt.Sprintf(",i=%d", imageID)
			}
			fmt.Fprintf(&sb, "\033_Ga=T,f=100%s,c=%d,r=%d%s,q=2,m=%d;%s\033\\",
				idFlag, cols, rows, cFlag, more, b64[off:end])
		} else {
			fmt.Fprintf(&sb, "\033_Gm=%d,q=2;%s\033\\", more, b64[off:end])
		}
	}
	if inTmux() {
		return wrapTmuxPassthrough(sb.String())
	}
	return sb.String()
}

// iterm2TransmitSeq emits an iTerm2 Inline Images Protocol (OSC 1337) PNG sequence.
func iterm2TransmitSeq(pngBytes []byte, cols, rows int) string {
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	seq := fmt.Sprintf("\033]1337;File=inline=1;size=%d;width=%d;height=%d;preserveAspectRatio=1:%s\a",
		len(pngBytes), cols, rows, b64)
	return wrapTmuxPassthrough(seq)
}

// ── Truecolor Half-Block Fallback (▀) for Non-Kitty Terminals ────────────────

func renderHalfBlockLines(img image.Image, maxCols, maxRows int) []string {
	cols, rows := fitCellBox(img, maxCols, maxRows)
	pixW := cols
	pixH := rows * 2
	dst := image.NewRGBA(image.Rect(0, 0, pixW, pixH))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), xdraw.Over, nil)

	lines := make([]string, 0, rows)
	for y := 0; y < pixH; y += 2 {
		var sb strings.Builder
		for x := 0; x < pixW; x++ {
			t := dst.RGBAAt(x, y)
			b := dst.RGBAAt(x, minInt(y+1, pixH-1))
			fmt.Fprintf(&sb, "\033[38;2;%d;%d;%d;48;2;%d;%d;%dm\u2580",
				t.R, t.G, t.B, b.R, b.G, b.B)
		}
		sb.WriteString("\033[0m")
		lines = append(lines, sb.String())
	}
	return lines
}

// ── Standalone `pockd preview <path|id>` Command ─────────────────────────────

func cmdPreview(ctx context.Context, c *Client, args []string) error {
	maxCols := 56
	maxRows := 24
	proto := detectImageProtocol()
	rexPane := false
	rexRatio := 42
	rexAnchor := os.Getenv("REX_BLOCK")
	gridCols := 0
	watchMode := false
	watchInterval := time.Second
	inPlace := false
	openNative := false
	var imgID uint32
	var headerOverride string
	var targets []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--cols", "-w":
			if i+1 < len(args) {
				i++
				fmt.Sscanf(args[i], "%d", &maxCols)
			}
		case "--rows", "-H":
			if i+1 < len(args) {
				i++
				fmt.Sscanf(args[i], "%d", &maxRows)
			}
		case "--grid", "-g":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				if v, err := strconv.Atoi(args[i+1]); err == nil && v > 0 {
					i++
					gridCols = v
				}
			}
		case "--watch":
			watchMode = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				if d, err := time.ParseDuration(args[i+1]); err == nil && d > 0 {
					i++
					watchInterval = d
				}
			}
		case "--in-place":
			inPlace = true
			if imgID == 0 {
				imgID = 42
			}
		case "--id":
			if i+1 < len(args) {
				i++
				if v, err := strconv.Atoi(args[i]); err == nil && v > 0 {
					imgID = uint32(v)
				}
			}
		case "--title":
			if i+1 < len(args) {
				i++
				headerOverride = args[i]
			}
		case "--open", "-o", "--native":
			openNative = true
		case "--rex", "--rex-split":
			rexPane = true
		case "--ratio":
			if i+1 < len(args) {
				i++
				fmt.Sscanf(args[i], "%d", &rexRatio)
			}
		case "--block", "-b":
			if i+1 < len(args) {
				i++
				rexAnchor = args[i]
			}
		case "--kitty":
			proto = ProtoKitty
		case "--iterm2":
			proto = ProtoITerm2
		case "--blocks":
			proto = ProtoBlocks
		case "--protocol":
			if i+1 < len(args) {
				i++
				switch strings.ToLower(args[i]) {
				case "kitty":
					proto = ProtoKitty
				case "iterm2", "iterm":
					proto = ProtoITerm2
				case "blocks":
					proto = ProtoBlocks
				case "none":
					proto = ProtoNone
				}
			}
		default:
			if !strings.HasPrefix(args[i], "-") {
				targets = append(targets, args[i])
			}
		}
	}
	if len(targets) == 0 {
		return fmt.Errorf("usage: pockd preview [--open] [--grid N] [--watch [1s]] [--rex] [--cols N] [--rows N] [--kitty|--blocks] <file|dir|path|id>...")
	}
	if openNative {
		if len(targets) == 1 {
			if st, err := os.Stat(targets[0]); err == nil && !st.IsDir() {
				if err := openLocalFile(targets[0], false); err != nil {
					return err
				}
				fmt.Printf("  %s Opened %s in native viewer\n", cGreen("✓"), cBold(targets[0]))
				return nil
			}
		}
	}
	if rexPane {
		return previewInRexSplitPane(ctx, targets, rexAnchor, rexRatio, maxCols, maxRows, gridCols, watchMode, watchInterval)
	}
	if watchMode {
		return runWatchGridPreview(ctx, targets, gridCols, proto, maxCols, maxRows, watchInterval)
	}

	// Multi-file or directory local contact-sheet grid (zero login!)
	isMultiOrDir := len(targets) > 1
	if !isMultiOrDir {
		if st, err := os.Stat(targets[0]); err == nil && st.IsDir() {
			isMultiOrDir = true
		}
	}
	if isMultiOrDir {
		paths, err := collectLocalImages(targets)
		if err != nil {
			return err
		}
		if len(paths) == 0 {
			return fmt.Errorf("no images found in %s", strings.Join(targets, ", "))
		}
		tiles := decodeLocalTiles(paths)
		if len(tiles) == 0 {
			return fmt.Errorf("could not decode any images in %s", strings.Join(targets, ", "))
		}
		sheet := composeContactSheet(tiles, gridCols)
		gCols := autoGridCols(len(tiles), gridCols)
		gRows := (len(tiles) + gCols - 1) / gCols
		cols, rows := fitCellBox(sheet, maxCols, maxRows)
		b := sheet.Bounds()
		if globalJSON {
			return printJSON(map[string]any{
				"count":    len(tiles),
				"grid":     fmt.Sprintf("%dx%d", gCols, gRows),
				"width":    b.Dx(),
				"height":   b.Dy(),
				"cols":     cols,
				"rows":     rows,
				"protocol": string(proto),
			})
		}
		hdr := headerOverride
		if hdr == "" {
			hdr = fmt.Sprintf("  %s %s  %s  %s",
				cCyan("⊞"),
				cBold(fmt.Sprintf("%d views (%dx%d grid)", len(tiles), gCols, gRows)),
				cDim(fmt.Sprintf("%dx%d", b.Dx(), b.Dy())),
				cCyan("["+string(proto)+"]"))
		}
		return renderComposedPreview(sheet, hdr, proto, maxCols, maxRows, imgID, inPlace)
	}

	target := targets[0]
	var img image.Image
	var displayName string
	var displayIcon string
	var nodeID string
	var localAbsPath string

	if st, statErr := os.Stat(target); statErr == nil && !st.IsDir() {
		f, err := os.Open(target)
		if err != nil {
			return err
		}
		decoded, _, decErr := image.Decode(f)
		_ = f.Close()
		if decErr != nil {
			return fmt.Errorf("cannot decode local image %s: %w", target, decErr)
		}
		img = decoded
		displayName = filepath.Base(target)
		displayIcon = cCyan("🖼")
		if abs, aerr := filepath.Abs(target); aerr == nil {
			localAbsPath = abs
		}
	} else {
		if c == nil {
			return fmt.Errorf("local file %q not found (log in with `pockd login` to preview remote Drive files)", target)
		}
		n, err := c.ResolveNode(ctx, target)
		if err != nil {
			return err
		}
		fetched, err := fetchNodePreviewImage(ctx, c, *n)
		if err != nil {
			return err
		}
		img = fetched
		displayName = n.Name
		displayIcon = nodeIcon(*n)
		nodeID = n.ID
	}

	cols, rows := fitCellBox(img, maxCols, maxRows)
	b := img.Bounds()
	var rexURI string
	if localAbsPath != "" {
		if host, herr := os.Hostname(); herr == nil && host != "" {
			shortHost := strings.Split(host, ".")[0]
			rexURI = "pockd://rex/" + shortHost + filepath.ToSlash(localAbsPath)
		}
	}
	if globalJSON {
		out := map[string]any{
			"name":     displayName,
			"width":    b.Dx(),
			"height":   b.Dy(),
			"cols":     cols,
			"rows":     rows,
			"protocol": string(proto),
		}
		if nodeID != "" {
			out["id"] = nodeID
		}
		if localAbsPath != "" {
			out["path"] = localAbsPath
		}
		if rexURI != "" {
			out["uri"] = rexURI
		}
		return printJSON(out)
	}
	fmt.Printf("  %s %s  %s  %s\n", displayIcon, cBold(displayName), cDim(fmt.Sprintf("%dx%d", b.Dx(), b.Dy())), cCyan("["+string(proto)+"]"))
	if rexURI != "" && (os.Getenv("REX_BLOCK") != "" || os.Getenv("SSH_CONNECTION") != "") {
		fmt.Printf("  %s %s\n", cDim("↗"), osc8Link(rexURI, cDim(rexURI)))
	}
	switch proto {
	case ProtoKitty:
		pngBytes, err := encodePNGBytes(img, 960)
		if err != nil {
			return err
		}
		fmt.Print("  ")
		fmt.Print(kittyTransmitSeq(pngBytes, cols, rows, 0, false))
		fmt.Println()
	case ProtoITerm2:
		pngBytes, err := encodePNGBytes(img, 960)
		if err != nil {
			return err
		}
		fmt.Print("  ")
		fmt.Print(iterm2TransmitSeq(pngBytes, cols, rows))
		fmt.Println()
	case ProtoBlocks:
		for _, ln := range renderHalfBlockLines(img, cols, rows) {
			fmt.Println("  " + ln)
		}
	default:
		fmt.Printf("  (image preview disabled; %dx%d)\n", b.Dx(), b.Dy())
	}
	return nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// previewInRexSplitPane opens or reuses a dedicated right-hand Rex terminal split
// beside anchorBlock (default $REX_BLOCK) with --focus=false and renders the image(s)
// or live watch grid via Kitty Graphics inside that pane (so TUI agents keep focus).
func previewInRexSplitPane(ctx context.Context, targets []string, anchorBlock string, ratio, maxCols, maxRows, gridCols int, watchMode bool, watchInterval time.Duration) error {
	absTargets := make([]string, 0, len(targets))
	for _, t := range targets {
		if _, err := os.Stat(t); err != nil {
			return err
		}
		abs, err := filepath.Abs(t)
		if err != nil {
			abs = t
		}
		absTargets = append(absTargets, abs)
	}
	homeDir, _ := os.UserHomeDir()
	rexBin := findExecutable("rex",
		filepath.Join(homeDir, "Library", "Application Support", "com.superlogical.rex", "RexServer", "Versions", "Current", "Rex Server.app", "Contents", "MacOS", "rex"),
		"/Applications/Rex.app/Contents/MacOS/rex",
	)
	if rexBin == "" {
		return fmt.Errorf("rex CLI not found in PATH")
	}
	if anchorBlock == "" {
		return fmt.Errorf("REX_BLOCK is not set (pass --block <block-id> or run inside a Rex pane)")
	}
	if ratio < 15 || ratio > 80 {
		ratio = 42
	}

	pockdBin, err := os.Executable()
	if err != nil {
		pockdBin = "pockd"
	}
	if resolved, rerr := filepath.EvalSymlinks(pockdBin); rerr == nil {
		pockdBin = resolved
	}

	stateDir := previewCacheRoot()
	_ = os.MkdirAll(stateDir, 0o755)
	stateFile := filepath.Join(stateDir, "rex-pane-"+sanitizePathSegment(anchorBlock)+".id")

	var previewBlock string
	reused := false
	if raw, rerr := os.ReadFile(stateFile); rerr == nil {
		cand := strings.TrimSpace(string(raw))
		if cand != "" {
			// Check whether the previous preview pane is still alive
			chk := exec.CommandContext(ctx, rexBin, "capture", "-b", cand, "--trim")
			if chk.Run() == nil {
				previewBlock = cand
				reused = true
			}
		}
	}

	if previewBlock == "" {
		splitArgs := []string{
			"split",
			"-b", anchorBlock,
			"--split=right",
			"--ratio", strconv.Itoa(ratio),
			"--focus=false",
			"--label", "pock-preview",
			"--json",
		}
		out, serr := exec.CommandContext(ctx, rexBin, splitArgs...).CombinedOutput()
		if serr != nil {
			return fmt.Errorf("rex split failed: %s (%w)", strings.TrimSpace(string(out)), serr)
		}
		var parsed struct {
			BlockIDs []string `json:"block_ids"`
			BlockID  string   `json:"block_id"`
		}
		if jerr := json.Unmarshal(out, &parsed); jerr != nil {
			return fmt.Errorf("failed to parse rex split output: %w", jerr)
		}
		if len(parsed.BlockIDs) > 0 {
			previewBlock = parsed.BlockIDs[0]
		} else {
			previewBlock = parsed.BlockID
		}
		if previewBlock == "" {
			return fmt.Errorf("rex split did not return a block ID")
		}
		_ = os.WriteFile(stateFile, []byte(previewBlock+"\n"), 0o644)
		// Give the newly spawned shell a moment to initialize its prompt
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	} else {
		// Stop any prior --watch process cleanly before sending the next preview
		_ = exec.CommandContext(ctx, rexBin, "send-key", "-b", previewBlock, "ctrl+c").Run()
		time.Sleep(100 * time.Millisecond)
	}

	var cmdParts []string
	cmdParts = append(cmdParts, "clear &&", shellSingleQuote(pockdBin), "preview", "--kitty",
		"--cols", strconv.Itoa(maxCols), "--rows", strconv.Itoa(maxRows))
	if gridCols > 0 {
		cmdParts = append(cmdParts, "--grid", strconv.Itoa(gridCols))
	}
	if watchMode {
		cmdParts = append(cmdParts, "--watch", watchInterval.String())
	}
	for _, p := range absTargets {
		cmdParts = append(cmdParts, shellSingleQuote(p))
	}
	cmdLine := strings.Join(cmdParts, " ")
	if out, err := exec.CommandContext(ctx, rexBin, "send", "-b", previewBlock, cmdLine).CombinedOutput(); err != nil {
		return fmt.Errorf("rex send failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	if out, err := exec.CommandContext(ctx, rexBin, "send-key", "-b", previewBlock, "enter").CombinedOutput(); err != nil {
		return fmt.Errorf("rex send-key failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}

	var rexURI string
	if len(absTargets) == 1 {
		if st, serr := os.Stat(absTargets[0]); serr == nil && !st.IsDir() {
			if host, herr := os.Hostname(); herr == nil && host != "" {
				shortHost := strings.Split(host, ".")[0]
				rexURI = "pockd://rex/" + shortHost + filepath.ToSlash(absTargets[0])
			}
		}
	}

	if globalJSON {
		return printJSON(map[string]any{
			"ok":     true,
			"block":  previewBlock,
			"reused": reused,
			"paths":  absTargets,
			"watch":  watchMode,
			"uri":    rexURI,
		})
	}
	status := "opened"
	if reused {
		status = "updated"
	}
	fmt.Printf("  %s Preview %s in Rex pane %s\n", cGreen("✓"), status, cBold(previewBlock))
	if rexURI != "" {
		fmt.Printf("  %s %s\n", cDim("↗"), osc8Link(rexURI, cCyan(rexURI)))
	}
	return nil
}
