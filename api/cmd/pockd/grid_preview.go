package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
)

type gridTile struct {
	Label string
	Path  string
	Img   image.Image
}

// isSupportedImageExt reports whether a filename has a decodable image extension.
func isSupportedImageExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	}
	return false
}

// collectLocalImages resolves one or more file paths or directories into sorted image paths.
func collectLocalImages(targets []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	for _, t := range targets {
		st, err := os.Stat(t)
		if err != nil {
			return nil, err
		}
		if st.IsDir() {
			entries, err := os.ReadDir(t)
			if err != nil {
				return nil, err
			}
			var files []string
			for _, e := range entries {
				if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				if isSupportedImageExt(e.Name()) {
					files = append(files, filepath.Join(t, e.Name()))
				}
			}
			sortNatural(files)
			for _, f := range files {
				add(f)
			}
		} else {
			add(t)
		}
	}
	return out, nil
}

// sortNatural orders client paths like 0_screenshot.png, 2_screenshot.png, 10_screenshot.png numerically.
func sortNatural(paths []string) {
	leadingNum := func(p string) (int, bool) {
		base := filepath.Base(p)
		i := 0
		for i < len(base) && base[i] >= '0' && base[i] <= '9' {
			i++
		}
		if i == 0 {
			return 0, false
		}
		v, err := strconv.Atoi(base[:i])
		return v, err == nil
	}
	sort.Slice(paths, func(i, j int) bool {
		ni, oki := leadingNum(paths[i])
		nj, okj := leadingNum(paths[j])
		if oki && okj && ni != nj {
			return ni < nj
		}
		return paths[i] < paths[j]
	})
}

func tileLabelFromPath(p string) string {
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	// "0_screenshot" or "0_live" -> "#0"
	if idx := strings.IndexByte(base, '_'); idx > 0 {
		if _, err := strconv.Atoi(base[:idx]); err == nil {
			rest := base[idx+1:]
			if rest == "screenshot" || rest == "live" || rest == "frame" {
				return "#" + base[:idx]
			}
			return "#" + base[:idx] + " " + rest
		}
	}
	if _, err := strconv.Atoi(base); err == nil {
		return "#" + base
	}
	if len(base) > 18 {
		return base[:17] + "…"
	}
	return base
}

func autoGridCols(n, override int) int {
	if override > 0 {
		if override > n && n > 0 {
			return n
		}
		return override
	}
	switch {
	case n <= 1:
		return 1
	case n == 2:
		return 2
	case n <= 4:
		return 2
	case n <= 6:
		return 3
	case n <= 9:
		return 3
	case n <= 12:
		return 4
	default:
		return int(math.Ceil(math.Sqrt(float64(n))))
	}
}

// composeContactSheet composites N images into a crisp dark contact-sheet grid with
// borders and labeled top-left badges (ideal for parallel Minecraft / multi-agent previews).
func composeContactSheet(tiles []gridTile, gridCols int) image.Image {
	n := len(tiles)
	if n == 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	if n == 1 {
		return tiles[0].Img
	}
	cols := autoGridCols(n, gridCols)
	rows := (n + cols - 1) / cols

	// Target total canvas width ~1440px (fast PNG encode, crystal-clear on Retina Kitty)
	const (
		pad        = 8
		gap        = 8
		border     = 2
		maxCanvasW = 1440
	)
	cellW := (maxCanvasW - 2*pad - (cols-1)*gap) / cols
	if cellW < 200 {
		cellW = 200
	}
	if cellW > 640 {
		cellW = 640
	}
	// Preserve first image's aspect ratio (default 16:9)
	b0 := tiles[0].Img.Bounds()
	aspect := 16.0 / 9.0
	if b0.Dx() > 0 && b0.Dy() > 0 {
		aspect = float64(b0.Dx()) / float64(b0.Dy())
		if aspect < 0.75 {
			aspect = 0.75
		} else if aspect > 2.4 {
			aspect = 2.4
		}
	}
	cellH := int(float64(cellW)/aspect + 0.5)
	if cellH < 120 {
		cellH = 120
	}

	totalW := 2*pad + cols*cellW + (cols-1)*gap
	totalH := 2*pad + rows*cellH + (rows-1)*gap
	canvas := image.NewRGBA(image.Rect(0, 0, totalW, totalH))

	bgCol := color.RGBA{R: 15, G: 17, B: 23, A: 255}
	tileBG := color.RGBA{R: 22, G: 26, B: 35, A: 255}
	borderCol := color.RGBA{R: 48, G: 58, B: 78, A: 255}
	badgeBG := color.RGBA{R: 12, G: 15, B: 22, A: 220}
	badgeFG := color.RGBA{R: 230, G: 244, B: 255, A: 255}
	accentCol := color.RGBA{R: 62, G: 214, B: 148, A: 255}

	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: bgCol}, image.Point{}, draw.Src)

	for i, tile := range tiles {
		r := i / cols
		c := i % cols
		x0 := pad + c*(cellW+gap)
		y0 := pad + r*(cellH+gap)
		outerRect := image.Rect(x0, y0, x0+cellW, y0+cellH)
		innerRect := image.Rect(x0+border, y0+border, x0+cellW-border, y0+cellH-border)

		draw.Draw(canvas, outerRect, &image.Uniform{C: borderCol}, image.Point{}, draw.Src)
		draw.Draw(canvas, innerRect, &image.Uniform{C: tileBG}, image.Point{}, draw.Src)

		// Aspect-fit image inside innerRect
		sb := tile.Img.Bounds()
		iw, ih := innerRect.Dx(), innerRect.Dy()
		if sb.Dx() > 0 && sb.Dy() > 0 && iw > 0 && ih > 0 {
			scale := math.Min(float64(iw)/float64(sb.Dx()), float64(ih)/float64(sb.Dy()))
			dw := maxInt(1, int(float64(sb.Dx())*scale+0.5))
			dh := maxInt(1, int(float64(sb.Dy())*scale+0.5))
			ox := innerRect.Min.X + (iw-dw)/2
			oy := innerRect.Min.Y + (ih-dh)/2
			dstRect := image.Rect(ox, oy, ox+dw, oy+dh)
			xdraw.BiLinear.Scale(canvas, dstRect, tile.Img, sb, xdraw.Over, nil)
		}

		// Draw compact label pill at top-left of tile
		if tile.Label != "" {
			drawBadgePill(canvas, innerRect.Min.X+6, innerRect.Min.Y+6, tile.Label, badgeBG, badgeFG, accentCol)
		}
	}
	return canvas
}

// 5x7 uppercase/ASCII bitmap glyphs for crisp zero-dependency overlay badges.
var tinyFont5x7 = map[rune][7]uint8{
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	'#': {0x0A, 0x0A, 0x1F, 0x0A, 0x1F, 0x0A, 0x0A},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x06, 0x06},
	':': {0x00, 0x06, 0x06, 0x00, 0x06, 0x06, 0x00},
	'/': {0x01, 0x02, 0x02, 0x04, 0x08, 0x08, 0x10},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1C, 0x12, 0x11, 0x11, 0x11, 0x12, 0x1C},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
}

func drawBadgePill(dst *image.RGBA, x, y int, text string, bg, fg, accent color.RGBA) {
	up := strings.ToUpper(text)
	runes := []rune(up)
	const scale = 2
	const charW = 6 * scale
	const charH = 7 * scale
	const padX = 8
	const padY = 5
	w := padX*2 + 8 + len(runes)*charW
	h := padY*2 + charH
	pillRect := image.Rect(x, y, x+w, y+h).Intersect(dst.Bounds())
	draw.Draw(dst, pillRect, &image.Uniform{C: bg}, image.Point{}, draw.Over)
	// Green status dot
	dotRect := image.Rect(x+padX, y+h/2-3, x+padX+6, y+h/2+3).Intersect(dst.Bounds())
	draw.Draw(dst, dotRect, &image.Uniform{C: accent}, image.Point{}, draw.Src)

	cx := x + padX + 10
	cy := y + padY
	for _, r := range runes {
		glyph, ok := tinyFont5x7[r]
		if !ok {
			glyph = tinyFont5x7[' ']
		}
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for col := 0; col < 5; col++ {
				if (bits & (1 << (4 - col))) != 0 {
					px := cx + col*scale
					py := cy + row*scale
					for dy := 0; dy < scale; dy++ {
						for dx := 0; dx < scale; dx++ {
							if image.Pt(px+dx, py+dy).In(dst.Bounds()) {
								dst.SetRGBA(px+dx, py+dy, fg)
							}
						}
					}
				}
			}
		}
		cx += charW
	}
}

func decodeLocalTiles(paths []string) []gridTile {
	tiles := make([]gridTile, 0, len(paths))
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		img, _, err := image.Decode(f)
		_ = f.Close()
		if err != nil {
			continue
		}
		tiles = append(tiles, gridTile{
			Label: tileLabelFromPath(p),
			Path:  p,
			Img:   img,
		})
	}
	return tiles
}

func fingerprintPaths(paths []string) string {
	var sb strings.Builder
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			fmt.Fprintf(&sb, "%s:%d:%d|", p, st.Size(), st.ModTime().UnixNano())
		}
	}
	return sb.String()
}

func renderComposedPreview(img image.Image, headerLine string, proto ImageProtocol, maxCols, maxRows int, imageID uint32, inPlace bool) error {
	cols, rows := fitCellBox(img, maxCols, maxRows)
	var out strings.Builder
	if inPlace {
		out.WriteString("\033[?2026h\033[H")
		out.WriteString(headerLine + "\033[K\n")
	} else {
		out.WriteString(headerLine + "\n")
	}
	switch proto {
	case ProtoKitty:
		pngBytes, err := encodePNGBytes(img, 1440)
		if err != nil {
			return err
		}
		out.WriteString("  ")
		out.WriteString(kittyTransmitSeq(pngBytes, cols, rows, imageID, false))
		out.WriteString("\n")
	case ProtoITerm2:
		pngBytes, err := encodePNGBytes(img, 1440)
		if err != nil {
			return err
		}
		out.WriteString("  ")
		out.WriteString(iterm2TransmitSeq(pngBytes, cols, rows))
		out.WriteString("\n")
	case ProtoBlocks:
		for _, ln := range renderHalfBlockLines(img, cols, rows) {
			out.WriteString("  " + ln + "\033[K\n")
		}
	default:
		b := img.Bounds()
		fmt.Fprintf(&out, "  (image preview disabled; %dx%d)\n", b.Dx(), b.Dy())
	}
	if inPlace {
		out.WriteString("\033[J\033[?2026l")
	}
	fmt.Print(out.String())
	return nil
}

func runWatchGridPreview(ctx context.Context, targets []string, gridCols int, proto ImageProtocol, maxCols, maxRows int, interval time.Duration) error {
	if interval <= 0 {
		interval = time.Second
	}
	fmt.Print("\033[?1049h\033[?25l")
	defer fmt.Print(kittyDeleteAllSeq() + "\033[?25h\033[?1049l")

	lastFP := ""
	const liveImgID uint32 = 42
	renderOnce := func() {
		paths, err := collectLocalImages(targets)
		if err != nil || len(paths) == 0 {
			if lastFP != "__empty__" {
				lastFP = "__empty__"
				fmt.Printf("\033[?2026h\033[H  %s Waiting for images in %s...  %s\033[K\033[J\033[?2026l",
					cCyan("◌"), cBold(strings.Join(targets, ", ")), cDim("(Ctrl+C to quit)"))
			}
			return
		}
		fp := fingerprintPaths(paths)
		if fp == lastFP {
			return
		}
		tiles := decodeLocalTiles(paths)
		if len(tiles) == 0 {
			return
		}
		lastFP = fp
		sheet := composeContactSheet(tiles, gridCols)
		gCols := autoGridCols(len(tiles), gridCols)
		gRows := (len(tiles) + gCols - 1) / gCols
		hdr := fmt.Sprintf("  %s %s  %s  %s  %s",
			cGreen("● LIVE"),
			cBold(fmt.Sprintf("%d views (%dx%d)", len(tiles), gCols, gRows)),
			cDim(time.Now().Format("15:04:05")),
			cCyan("["+string(proto)+"]"),
			cDim("Ctrl+C to quit"))
		_ = renderComposedPreview(sheet, hdr, proto, maxCols, maxRows, liveImgID, true)
	}

	renderOnce()
	tk := time.NewTicker(interval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tk.C:
			renderOnce()
		}
	}
}
