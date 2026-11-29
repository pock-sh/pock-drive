package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// parseByteRate parses human rates like "10MB", "500KB", "2M", "1.5GB" into bytes/sec.
func parseByteRate(s string) int64 {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" || s == "0" {
		return 0
	}
	s = strings.TrimSuffix(s, "/S")
	s = strings.TrimSuffix(s, "PS")
	mult := float64(1)
	switch {
	case strings.HasSuffix(s, "GB") || strings.HasSuffix(s, "G"):
		mult = 1 << 30
		s = strings.TrimRight(s, "GB")
	case strings.HasSuffix(s, "MB") || strings.HasSuffix(s, "M"):
		mult = 1 << 20
		s = strings.TrimRight(s, "MB")
	case strings.HasSuffix(s, "KB") || strings.HasSuffix(s, "K"):
		mult = 1 << 10
		s = strings.TrimRight(s, "KB")
	case strings.HasSuffix(s, "B"):
		s = strings.TrimSuffix(s, "B")
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v <= 0 {
		return 0
	}
	return int64(v * mult)
}

// rateLimiter is a smooth shared token-bucket limiter across concurrent workers.
type rateLimiter struct {
	mu       sync.Mutex
	rate     int64 // bytes/sec
	tokens   float64
	lastTick time.Time
}

func newRateLimiter(bytesPerSec int64) *rateLimiter {
	if bytesPerSec <= 0 {
		return nil
	}
	return &rateLimiter{
		rate:     bytesPerSec,
		tokens:   float64(bytesPerSec) / 4,
		lastTick: time.Now(),
	}
}

func (rl *rateLimiter) Wait(ctx context.Context, n int) error {
	if rl == nil || n <= 0 {
		return nil
	}
	for {
		rl.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(rl.lastTick).Seconds()
		rl.lastTick = now
		rl.tokens += elapsed * float64(rl.rate)
		maxBurst := float64(rl.rate)
		if maxBurst < 65536 {
			maxBurst = 65536
		}
		if rl.tokens > maxBurst {
			rl.tokens = maxBurst
		}
		if rl.tokens >= float64(n) {
			rl.tokens -= float64(n)
			rl.mu.Unlock()
			return nil
		}
		deficit := float64(n) - rl.tokens
		sleepDur := time.Duration(deficit/float64(rl.rate)*float64(time.Second)) + 5*time.Millisecond
		rl.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sleepDur):
		}
	}
}

type meteredReader struct {
	ctx  context.Context
	r    io.Reader
	rl   *rateLimiter
	onRx func(int64)
}

func (m *meteredReader) Read(p []byte) (int, error) {
	if m.rl != nil && len(p) > 32768 {
		p = p[:32768]
	}
	n, err := m.r.Read(p)
	if n > 0 {
		if m.rl != nil {
			if werr := m.rl.Wait(m.ctx, n); werr != nil {
				return n, werr
			}
		}
		if m.onRx != nil {
			m.onRx(int64(n))
		}
	}
	return n, err
}

// ── Live Multi-Stream Transfer Dashboard ─────────────────────────────────────

type StreamItem struct {
	ID      int
	Label   string
	Total   int64
	Current int64
	Status  string // "active", "resumed", "done", "error"
	Note    string
}

type TransferBoard struct {
	mu           sync.Mutex
	title        string
	badge        string
	totalBytes   int64
	doneBytes    int64
	resumedBytes int64
	totalFiles   int
	doneFiles    int
	started      time.Time
	lastSampleAt time.Time
	lastSampleB  int64
	speedHistory []float64
	curSpeed     float64
	streams      []*StreamItem
	rendered     int
	quiet        bool
	stopCh       chan struct{}
	doneCh       chan struct{}
}

func NewTransferBoard(title, badge string, totalFiles int, totalBytes int64) *TransferBoard {
	b := &TransferBoard{
		title:        title,
		badge:        badge,
		totalFiles:   totalFiles,
		totalBytes:   totalBytes,
		started:      time.Now(),
		lastSampleAt: time.Now(),
		quiet:        globalQuiet || globalJSON || !isTTY(os.Stderr),
		stopCh:       make(chan struct{}),
		doneCh:       make(chan struct{}),
	}
	if !b.quiet {
		go b.loop()
	} else {
		close(b.doneCh)
	}
	return b
}

func (b *TransferBoard) AddStream(label string, total int64) *StreamItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	it := &StreamItem{
		ID:     len(b.streams) + 1,
		Label:  label,
		Total:  total,
		Status: "active",
	}
	b.streams = append(b.streams, it)
	return it
}

func (b *TransferBoard) SetTotal(files int, totalBytes int64) {
	b.mu.Lock()
	b.totalFiles = files
	b.totalBytes = totalBytes
	b.mu.Unlock()
}

func (b *TransferBoard) SetBadge(badge string) {
	b.mu.Lock()
	b.badge = badge
	b.mu.Unlock()
}

func (b *TransferBoard) AddProgress(it *StreamItem, delta int64) {
	if delta <= 0 {
		return
	}
	b.mu.Lock()
	if it != nil {
		it.Current += delta
		if it.Total > 0 && it.Current > it.Total {
			it.Current = it.Total
		}
	}
	b.doneBytes += delta
	b.mu.Unlock()
}

func (b *TransferBoard) MarkResumed(it *StreamItem, offset int64) {
	b.mu.Lock()
	if it != nil {
		it.Current = offset
		it.Note = "↻ resumed"
	}
	b.doneBytes += offset
	b.resumedBytes += offset
	b.mu.Unlock()
}

func (b *TransferBoard) FinishStream(it *StreamItem, err error) {
	b.mu.Lock()
	if it != nil {
		if err != nil {
			it.Status = "error"
			it.Note = err.Error()
		} else {
			it.Status = "done"
			if it.Total > 0 && it.Current < it.Total {
				b.doneBytes += (it.Total - it.Current)
				it.Current = it.Total
			}
			b.doneFiles++
		}
	}
	b.mu.Unlock()
}

func (b *TransferBoard) Close() {
	if !b.quiet {
		close(b.stopCh)
		<-b.doneCh
		emitOSC94Progress(0, 0)
		if time.Since(b.started) >= 3*time.Second {
			emitDesktopNotify("Pock Drive", fmt.Sprintf("%s finished (%s)", b.title, humanSize(b.doneBytes)))
		}
	}
}

func (b *TransferBoard) loop() {
	defer close(b.doneCh)
	tk := time.NewTicker(90 * time.Millisecond)
	defer tk.Stop()
	for {
		select {
		case <-b.stopCh:
			b.render(true)
			return
		case <-tk.C:
			b.render(false)
		}
	}
}

var sparkBlocks = []rune{'\u2581', '\u2582', '\u2583', '\u2584', '\u2585', '\u2586', '\u2587', '\u2588'}

func renderSparkline(hist []float64, width int) string {
	if len(hist) == 0 {
		return strings.Repeat("▁", width)
	}
	if len(hist) > width {
		hist = hist[len(hist)-width:]
	}
	maxV := 1.0
	for _, v := range hist {
		if v > maxV {
			maxV = v
		}
	}
	var sb strings.Builder
	for i := 0; i < width-len(hist); i++ {
		sb.WriteRune('\u2581')
	}
	for _, v := range hist {
		idx := int((v / maxV) * float64(len(sparkBlocks)-1))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sparkBlocks) {
			idx = len(sparkBlocks) - 1
		}
		sb.WriteRune(sparkBlocks[idx])
	}
	return sb.String()
}

func progressBar(cur, total int64, width int) string {
	pct := 0.0
	if total > 0 {
		pct = float64(cur) / float64(total)
		if pct > 1 {
			pct = 1
		}
	}
	filled := int(pct * float64(width))
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func formatETA(remBytes int64, bps float64) string {
	if bps <= 1 || remBytes <= 0 {
		return "0s"
	}
	sec := int(float64(remBytes) / bps)
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm%02ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%dh%02dm", sec/3600, (sec%3600)/60)
}

func truncLabel(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

func (b *TransferBoard) render(final bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	dt := now.Sub(b.lastSampleAt).Seconds()
	if dt >= 0.25 || final {
		delta := b.doneBytes - b.lastSampleB
		if delta < 0 {
			delta = 0
		}
		if dt > 0 {
			inst := float64(delta) / dt
			if b.curSpeed == 0 {
				b.curSpeed = inst
			} else {
				b.curSpeed = b.curSpeed*0.6 + inst*0.4
			}
			b.speedHistory = append(b.speedHistory, b.curSpeed)
			if len(b.speedHistory) > 20 {
				b.speedHistory = b.speedHistory[len(b.speedHistory)-20:]
			}
		}
		b.lastSampleAt = now
		b.lastSampleB = b.doneBytes
	}

	avgElapsed := now.Sub(b.started).Seconds()
	if avgElapsed < 0.05 {
		avgElapsed = 0.05
	}
	netBytes := b.doneBytes - b.resumedBytes
	if netBytes < 0 {
		netBytes = 0
	}
	avgSpeed := float64(netBytes) / avgElapsed
	dispSpeed := b.curSpeed
	if final || dispSpeed == 0 {
		dispSpeed = avgSpeed
	}

	var lines []string
	// Header
	header := fmt.Sprintf("  %s  %s", cBold(cCyan("⚡ "+b.title)), cDim(b.badge))
	if b.resumedBytes > 0 {
		header += "  " + cYellow("↻ resumed "+humanSize(b.resumedBytes))
	}
	lines = append(lines, header)

	// Overall progress bar
	pct := 0.0
	if b.totalBytes > 0 {
		pct = float64(b.doneBytes) * 100 / float64(b.totalBytes)
		if pct > 100 {
			pct = 100
		}
	} else if final {
		pct = 100
	}
	spark := renderSparkline(b.speedHistory, 12)
	eta := formatETA(b.totalBytes-b.doneBytes, dispSpeed)
	if final {
		eta = fmt.Sprintf("done in %s", now.Sub(b.started).Round(10*time.Millisecond))
	}
	fileStat := ""
	if b.totalFiles > 1 {
		fileStat = fmt.Sprintf(" %d/%d files ·", b.doneFiles, b.totalFiles)
	}
	overall := fmt.Sprintf("  [%s] %5.1f%%  %s / %s ·%s %s/s %s · %s",
		cGreen(progressBar(b.doneBytes, b.totalBytes, 24)),
		pct,
		humanSize(b.doneBytes),
		humanSize(b.totalBytes),
		fileStat,
		humanSize(int64(dispSpeed)),
		cCyan(spark),
		cDim(eta),
	)
	lines = append(lines, overall)

	// Show up to 5 active (or recently completed) streams
	if !final && len(b.streams) > 1 {
		shown := 0
		for i := len(b.streams) - 1; i >= 0 && shown < 5; i-- {
			st := b.streams[i]
			if st.Status != "active" {
				continue
			}
			sp := 0.0
			if st.Total > 0 {
				sp = float64(st.Current) * 100 / float64(st.Total)
			}
			note := ""
			if st.Note != "" {
				note = " " + cYellow(st.Note)
			}
			lines = append(lines, fmt.Sprintf("    %-28s [%s] %5.1f%%  %s%s",
				truncLabel(st.Label, 28),
				cCyan(progressBar(st.Current, st.Total, 14)),
				sp,
				cDim(humanSize(st.Total)),
				note,
			))
			shown++
		}
	}

	var frame strings.Builder
	frame.WriteString(syncUpdateBegin)
	if b.rendered > 0 {
		fmt.Fprintf(&frame, "\033[%dA", b.rendered)
	}
	for _, ln := range lines {
		fmt.Fprintf(&frame, "\r\033[2K%s\n", ln)
	}
	for i := len(lines); i < b.rendered; i++ {
		frame.WriteString("\r\033[2K\n")
	}
	if b.rendered > len(lines) {
		fmt.Fprintf(&frame, "\033[%dA", b.rendered-len(lines))
	}
	frame.WriteString(syncUpdateEnd)
	fmt.Fprint(os.Stderr, frame.String())
	if !final {
		emitOSC94Progress(1, int(pct))
	}
	b.rendered = len(lines)
}

// ── Public Share Link Helpers (Zero-Auth Download & Upload) ──────────────────

var publicShareRe = regexp.MustCompile(`^(https?://[^/]+)/s/([^/?#]+)`)

func parsePublicShareURL(raw string) (origin, token string, ok bool) {
	m := publicShareRe.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 3 {
		return "", "", false
	}
	return m[1], m[2], true
}

func newPublicHTTPClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 0}
}

func unlockPublicLink(ctx context.Context, hc *http.Client, origin, token, password string) error {
	if password == "" {
		return nil
	}
	b, _ := json.Marshal(map[string]string{"password": password})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/public/links/"+url.PathEscape(token)+"/unlock", strings.NewReader(string(b)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Drive-Request", "1")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("unlock failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func downloadPublicShareURL(ctx context.Context, rawURL, destArg, password string, asZip, resume bool, bwLimit int64) error {
	origin, token, _ := parsePublicShareURL(rawURL)
	hc := newPublicHTTPClient()
	if password != "" {
		if err := unlockPublicLink(ctx, hc, origin, token, password); err != nil {
			return err
		}
	}
	infoReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/public/links/"+url.PathEscape(token), nil)
	infoReq.Header.Set("Accept", "application/json")
	infoResp, err := hc.Do(infoReq)
	if err != nil {
		return err
	}
	rawInfo, _ := io.ReadAll(infoResp.Body)
	infoResp.Body.Close()
	if infoResp.StatusCode >= 300 {
		return fmt.Errorf("public link error (HTTP %d): %s", infoResp.StatusCode, strings.TrimSpace(string(rawInfo)))
	}
	var info struct {
		HasPassword bool `json:"has_password"`
		Unlocked    bool `json:"unlocked"`
		Node        struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
			Size int64  `json:"size"`
		} `json:"node"`
	}
	_ = json.Unmarshal(rawInfo, &info)
	if info.HasPassword && password == "" && info.Node.Name == "" {
		return fmt.Errorf("this share link is password-protected — pass --password <pw>")
	}
	name := info.Node.Name
	if name == "" {
		name = token
	}
	endpoint := origin + "/api/public/links/" + url.PathEscape(token) + "/download"
	if info.Node.Kind == "folder" || asZip {
		endpoint = origin + "/api/public/links/" + url.PathEscape(token) + "/zip"
		if !strings.HasSuffix(name, ".zip") {
			name += ".zip"
		}
	}
	dest := name
	if destArg != "" {
		dest = destArg
		if st, err := os.Stat(dest); err == nil && st.IsDir() {
			dest = filepath.Join(dest, name)
		}
	}
	board := NewTransferBoard("Public Download", "🔓 No-Auth Share · Resumable", 1, info.Node.Size)
	st := board.AddStream(filepath.Base(dest), info.Node.Size)
	rl := newRateLimiter(bwLimit)
	nBytes, resumed, err := downloadURLResumable(ctx, hc, endpoint, "", dest, info.Node.Size, resume, rl, board, st)
	board.FinishStream(st, err)
	board.Close()
	if err != nil {
		return err
	}
	if globalJSON {
		return printJSON(map[string]any{"ok": true, "file": dest, "bytes": nBytes, "resumed": resumed})
	}
	fmt.Printf("  %s Saved %s (%s)\n", cGreen("✓"), cBold(dest), humanSize(nBytes))
	return nil
}

func uploadPublicShareURL(ctx context.Context, localPath, rawURL, password string, concurrency int, bwLimit int64) error {
	origin, token, _ := parsePublicShareURL(rawURL)
	hc := newPublicHTTPClient()
	if password != "" {
		if err := unlockPublicLink(ctx, hc, origin, token, password); err != nil {
			return err
		}
	}
	st, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return fmt.Errorf("uploading a directory to a public share link is not supported directly — zip it or upload files individually")
	}
	board := NewTransferBoard("Public Upload", fmt.Sprintf("🔓 No-Auth Drop · ×%d", concurrency), 1, st.Size())
	stream := board.AddStream(filepath.Base(localPath), st.Size())
	rl := newRateLimiter(bwLimit)
	c := &Client{BaseURL: origin, HTTP: hc}
	_, err = uploadFileCore(ctx, c, localPath, "", "rename", nil, origin+"/api/public/links/"+url.PathEscape(token)+"/uploads", concurrency, rl, board, stream)
	board.FinishStream(stream, err)
	board.Close()
	if err != nil {
		return err
	}
	if globalJSON {
		return printJSON(map[string]any{"ok": true, "file": filepath.Base(localPath), "bytes": st.Size()})
	}
	fmt.Printf("  %s Uploaded %s (%s) to public drop\n", cGreen("✓"), cBold(filepath.Base(localPath)), humanSize(st.Size()))
	return nil
}

// ── Resumable Download Engine (.pockpart + HTTP Range) ───────────────────────

func downloadURLResumable(
	ctx context.Context,
	hc *http.Client,
	fullURL, bearerToken, dest string,
	knownSize int64,
	resume bool,
	rl *rateLimiter,
	board *TransferBoard,
	stream *StreamItem,
) (int64, bool, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, false, err
	}
	partPath := dest + ".pockpart"
	var offset int64
	if resume {
		if st, err := os.Stat(partPath); err == nil && st.Size() > 0 {
			offset = st.Size()
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("User-Agent", "pockd/"+Version)
	req.Header.Set("X-Drive-Request", "1")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()

	// If server returns 416 (already complete or size changed), retry without Range
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		resp.Body.Close()
		offset = 0
		_ = os.Remove(partPath)
		req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		req2.Header.Set("User-Agent", "pockd/"+Version)
		if bearerToken != "" {
			req2.Header.Set("Authorization", "Bearer "+bearerToken)
		}
		resp, err = hc.Do(req2)
		if err != nil {
			return 0, false, err
		}
		defer resp.Body.Close()
	}

	if resp.StatusCode >= 300 {
		return 0, false, fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, filepath.Base(dest))
	}

	resumed := false
	var f *os.File
	if resp.StatusCode == http.StatusPartialContent && offset > 0 {
		resumed = true
		f, err = os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND, 0o644)
	} else {
		offset = 0
		f, err = os.Create(partPath)
	}
	if err != nil {
		return 0, false, err
	}

	total := knownSize
	if resp.ContentLength > 0 {
		total = offset + resp.ContentLength
	}
	if stream != nil && total > 0 {
		stream.Total = total
	}
	if board != nil && total > 0 && board.totalFiles == 1 {
		board.SetTotal(1, total)
	}
	if resumed && board != nil {
		board.MarkResumed(stream, offset)
	}

	mr := &meteredReader{
		ctx: ctx,
		r:   resp.Body,
		rl:  rl,
		onRx: func(n int64) {
			if board != nil {
				board.AddProgress(stream, n)
			}
		},
	}
	written, copyErr := io.Copy(f, mr)
	closeErr := f.Close()
	if copyErr != nil {
		// Keep .pockpart so next run resumes cleanly!
		return offset + written, resumed, copyErr
	}
	if closeErr != nil {
		return offset + written, resumed, closeErr
	}
	if err := os.Rename(partPath, dest); err != nil {
		return offset + written, resumed, err
	}
	return offset + written, resumed, nil
}

// ── Resumable + Parallel Multipart Upload Engine ─────────────────────────────

type uploadTicketResp struct {
	UploadID  string            `json:"upload_id"`
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	PartSize  int64             `json:"part_size"`
	PartCount int               `json:"part_count"`
	Resumed   bool              `json:"resumed"`
	Parts     []struct {
		Number  int               `json:"number"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	} `json:"parts"`
	Uploaded []struct {
		Number int    `json:"number"`
		ETag   string `json:"etag"`
		Size   int64  `json:"size"`
	} `json:"uploaded"`
}

func uploadFileCore(
	ctx context.Context,
	c *Client,
	localPath, parentID, conflict string,
	tags []string,
	uploadsBaseURL string, // "" => "/api/v1/uploads"
	concurrency int,
	rl *rateLimiter,
	board *TransferBoard,
	stream *StreamItem,
) (*Node, error) {
	if concurrency < 1 {
		concurrency = 4
	}
	if uploadsBaseURL == "" {
		uploadsBaseURL = "/api/v1/uploads"
	}

	f, err := os.Open(localPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	name := filepath.Base(localPath)
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	// Deterministic fingerprint lets the server resume interrupted multipart uploads!
	fp := fmt.Sprintf("pockd:%s:%d:%d", name, st.Size(), st.ModTime().Unix())

	reqBody := map[string]any{
		"name":        name,
		"size":        st.Size(),
		"mime":        mimeType,
		"conflict":    conflict,
		"fingerprint": fp,
	}
	if parentID != "" {
		reqBody["parent_id"] = parentID
	}
	if len(tags) > 0 {
		reqBody["tags"] = tags
	}

	var ticket uploadTicketResp
	if err := c.doJSON(ctx, http.MethodPost, uploadsBaseURL, reqBody, &ticket); err != nil {
		return nil, err
	}

	httpUpload := &http.Client{Timeout: 0}
	type donePart struct {
		Number int    `json:"number"`
		ETag   string `json:"etag"`
	}
	var completedParts []donePart

	if ticket.URL != "" {
		putURL := ticket.URL
		if strings.HasPrefix(putURL, "/") {
			putURL = c.BaseURL + putURL
		}
		mr := &meteredReader{
			ctx: ctx,
			r:   f,
			rl:  rl,
			onRx: func(n int64) {
				if board != nil {
					board.AddProgress(stream, n)
				}
			},
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, mr)
		if err != nil {
			return nil, err
		}
		req.ContentLength = st.Size()
		for k, v := range ticket.Headers {
			req.Header.Set(k, v)
		}
		if req.Header.Get("Content-Type") == "" {
			req.Header.Set("Content-Type", mimeType)
		}
		resp, err := httpUpload.Do(req)
		if err != nil {
			return nil, err
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("upload PUT failed: HTTP %d", resp.StatusCode)
		}
	} else {
		partSize := ticket.PartSize
		if partSize <= 0 {
			partSize = 16 << 20
		}
		// Skip already-uploaded parts when resuming!
		uploadedMap := make(map[int]string, len(ticket.Uploaded))
		var resumedBytes int64
		for _, up := range ticket.Uploaded {
			uploadedMap[up.Number] = up.ETag
			completedParts = append(completedParts, donePart{Number: up.Number, ETag: up.ETag})
			sz := up.Size
			if sz <= 0 {
				off := int64(up.Number-1) * partSize
				rem := st.Size() - off
				if rem > partSize {
					rem = partSize
				}
				sz = rem
			}
			resumedBytes += sz
		}
		if resumedBytes > 0 && board != nil {
			board.MarkResumed(stream, resumedBytes)
		}

		// Determine missing part numbers
		var missingNums []int
		existingParts := make(map[int]struct {
			URL     string
			Headers map[string]string
		})
		for _, p := range ticket.Parts {
			existingParts[p.Number] = struct {
				URL     string
				Headers map[string]string
			}{URL: p.URL, Headers: p.Headers}
		}
		totalParts := ticket.PartCount
		if totalParts == 0 {
			totalParts = len(ticket.Parts)
		}
		for n := 1; n <= totalParts; n++ {
			if _, ok := uploadedMap[n]; ok {
				continue
			}
			if _, ok := existingParts[n]; !ok {
				missingNums = append(missingNums, n)
			}
		}
		if len(missingNums) > 0 {
			var pOut struct {
				Parts []struct {
					Number  int               `json:"number"`
					URL     string            `json:"url"`
					Headers map[string]string `json:"headers"`
				} `json:"parts"`
			}
			partsEndpoint := uploadsBaseURL + "/" + url.PathEscape(ticket.UploadID) + "/parts"
			if err := c.doJSON(ctx, http.MethodPost, partsEndpoint, map[string]any{"numbers": missingNums}, &pOut); err != nil {
				return nil, err
			}
			for _, p := range pOut.Parts {
				existingParts[p.Number] = struct {
					URL     string
					Headers map[string]string
				}{URL: p.URL, Headers: p.Headers}
			}
		}

		type partJob struct {
			number  int
			url     string
			headers map[string]string
		}
		var jobs []partJob
		for n := 1; n <= totalParts; n++ {
			if _, ok := uploadedMap[n]; ok {
				continue
			}
			ep, ok := existingParts[n]
			if !ok {
				return nil, fmt.Errorf("missing upload URL for part %d", n)
			}
			jobs = append(jobs, partJob{number: n, url: ep.URL, headers: ep.Headers})
		}

		// Concurrent worker pool using io.NewSectionReader (thread-safe ReadAt!)
		workers := concurrency
		if workers > len(jobs) {
			workers = len(jobs)
		}
		if workers < 1 {
			workers = 1
		}
		jobCh := make(chan partJob, len(jobs))
		for _, j := range jobs {
			jobCh <- j
		}
		close(jobCh)

		var partsMu sync.Mutex
		var firstErr error
		var errOnce sync.Once
		var wg sync.WaitGroup
		var aborted atomic.Bool

		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for jb := range jobCh {
					if aborted.Load() || ctx.Err() != nil {
						return
					}
					offset := int64(jb.number-1) * partSize
					rem := st.Size() - offset
					if rem > partSize {
						rem = partSize
					}
					putURL := jb.url
					if strings.HasPrefix(putURL, "/") {
						putURL = c.BaseURL + putURL
					}
					sr := io.NewSectionReader(f, offset, rem)
					mr := &meteredReader{
						ctx: ctx,
						r:   sr,
						rl:  rl,
						onRx: func(n int64) {
							if board != nil {
								board.AddProgress(stream, n)
							}
						},
					}
					req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, mr)
					if err != nil {
						errOnce.Do(func() { firstErr = err; aborted.Store(true) })
						return
					}
					req.ContentLength = rem
					for k, v := range jb.headers {
						req.Header.Set(k, v)
					}
					resp, err := httpUpload.Do(req)
					if err != nil {
						errOnce.Do(func() { firstErr = err; aborted.Store(true) })
						return
					}
					resp.Body.Close()
					if resp.StatusCode >= 300 {
						errOnce.Do(func() {
							firstErr = fmt.Errorf("multipart part %d failed: HTTP %d", jb.number, resp.StatusCode)
							aborted.Store(true)
						})
						return
					}
					etag := strings.Trim(resp.Header.Get("ETag"), `"`)
					partsMu.Lock()
					completedParts = append(completedParts, donePart{Number: jb.number, ETag: etag})
					partsMu.Unlock()
				}
			}()
		}
		wg.Wait()
		if firstErr != nil {
			return nil, firstErr
		}
	}

	completeBody := map[string]any{}
	if len(completedParts) > 0 {
		completeBody["parts"] = completedParts
	}
	var out Node
	completeURL := uploadsBaseURL + "/" + url.PathEscape(ticket.UploadID) + "/complete"
	if err := c.doJSON(ctx, http.MethodPost, completeURL, completeBody, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
