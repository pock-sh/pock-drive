package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/term"
)

const (
	defaultDropRelay = "https://drive.pock.sh"
	p2pChunkSize     = 256 * 1024 // 256 KB encrypted chunks
	lanDiscoveryPort = 45871
)

var dropWords = []string{
	"amber", "atlas", "aurora", "basalt", "birch", "breeze", "cedar", "cipher",
	"cloud", "cobalt", "comet", "coral", "crest", "delta", "drift", "echo",
	"ember", "falcon", "fjord", "flint", "frost", "glacier", "granite", "harbor",
	"horizon", "indigo", "ivory", "jasper", "kelp", "kestrel", "lagoon", "larch",
	"lotus", "lunar", "maple", "marble", "meadow", "meteor", "mist", "nebula",
	"nordic", "oak", "obsidian", "onyx", "opal", "orbit", "osprey", "otter",
	"pebble", "pine", "plume", "polar", "prism", "pulse", "quartz", "raven",
	"reef", "ridge", "river", "saffron", "sierra", "silver", "slate", "solar",
	"spark", "spruce", "summit", "swift", "terra", "timber", "topaz", "tundra",
	"umbra", "vapor", "velvet", "vertex", "violet", "wave", "willow", "zephyr",
}

func generateDropCode() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	num := (int(b[0])<<8|int(b[1]))%900 + 100
	w1 := dropWords[int(b[2])%len(dropWords)]
	w2 := dropWords[int(b[3])%len(dropWords)]
	return fmt.Sprintf("%d-%s-%s", num, w1, w2)
}

func deriveDropRoomID(code string) string {
	h := sha256.Sum256([]byte("pock-drop-room-v1:" + strings.ToLower(strings.TrimSpace(code))))
	return hex.EncodeToString(h[:16])
}

func deriveDropAuthKey(code string) []byte {
	h := sha256.Sum256([]byte("pock-drop-auth-v1:" + strings.ToLower(strings.TrimSpace(code))))
	return h[:]
}

func computeAuthMAC(authKey []byte, role, material string) string {
	mac := hmac.New(sha256.New, authKey)
	mac.Write([]byte(role + ":" + material))
	return hex.EncodeToString(mac.Sum(nil))
}

func deriveXWingSessionKey(ssPQ, ssClassical []byte, code string) ([]byte, error) {
	ikm := make([]byte, 0, len(ssPQ)+len(ssClassical))
	ikm = append(ikm, ssPQ...)
	ikm = append(ikm, ssClassical...)
	salt := sha256.Sum256([]byte("pock-xwing-salt:" + strings.ToLower(strings.TrimSpace(code))))
	r := hkdf.New(sha256.New, ikm, salt[:], []byte("pock-drop-xwing-xchacha20poly1305-v1"))
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

func deriveP256SessionKey(ssP256 []byte, code string) ([]byte, error) {
	salt := sha256.Sum256([]byte("pock-p256-salt:" + strings.ToLower(strings.TrimSpace(code))))
	r := hkdf.New(sha256.New, ssP256, salt[:], []byte("pock-drop-p256-aes256gcm-v1"))
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

func filePrefixSHA256(path string, n int64) (string, error) {
	if n <= 0 {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyN(h, f, n); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func collectLANAddrs(port int) []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				out = append(out, fmt.Sprintf("%s:%d", ip4.String(), port))
			}
		}
	}
	return out
}

type p2pHelloMsg struct {
	Type          string   `json:"type"`
	FileName      string   `json:"file_name"`
	FileSize      int64    `json:"file_size"` // -1 for streaming (folder tar.gz or stdin)
	FileSHA256    string   `json:"file_sha256,omitempty"`
	MimeType      string   `json:"mime_type,omitempty"`
	IsArchive     bool     `json:"is_archive,omitempty"`
	Streaming     bool     `json:"streaming,omitempty"`
	Preview       bool     `json:"preview,omitempty"`
	SupportsRange bool     `json:"supports_range,omitempty"`
	Secret        bool     `json:"secret,omitempty"`
	LiveSecret    bool     `json:"live_secret,omitempty"`
	BurnAfterRead bool     `json:"burn_after_read,omitempty"`
	TTLSeconds    int64    `json:"ttl_seconds,omitempty"`
	KeepOpen      bool     `json:"keep_open,omitempty"`
	MLKEMEncap    string   `json:"mlkem_ek,omitempty"`
	X25519Pub     string   `json:"x25519_pub,omitempty"`
	P256Pub       string   `json:"p256_pub,omitempty"`
	LANAddrs      []string `json:"lan_addrs,omitempty"`
	AuthMAC       string   `json:"auth_mac"`
}

type p2pAcceptMsg struct {
	Type               string `json:"type"`
	Mode               string `json:"mode,omitempty"`   // "" (download) or "stream" (on-demand E2EE byte-range streaming)
	Cipher             string `json:"cipher,omitempty"` // "xwing-xchacha20" (CLI) or "p256-aesgcm" (browser)
	MLKEMCT            string `json:"mlkem_ct,omitempty"`
	X25519Pub          string `json:"x25519_pub,omitempty"`
	P256Pub            string `json:"p256_pub,omitempty"`
	ResumeOffset       int64  `json:"resume_offset"`
	ResumePrefixSHA256 string `json:"resume_prefix_sha256,omitempty"`
	UseDirectLAN       bool   `json:"use_direct_lan"`
	AuthMAC            string `json:"auth_mac"`
}

// Frame wire format over TCP or WebSocket binary:
// 0x01 Data:       [0x01][8B chunkIdx][8B offset][nonce][ciphertext+tag]
// 0x02 EOF:        [0x02][optional 32B final SHA-256]
// 0x03 ResumeAck:  [0x03][8B acceptedOffset] (sent when receiver requested resume_offset > 0; 0 means prefix diff reset!)
// 0x04 RangeEOF:   [0x04][8B reqID] (end of an on-demand encrypted byte range in mode=="stream")

func makeRangeEOFFrame(reqID uint64) []byte {
	var f [9]byte
	f[0] = 0x04
	binary.BigEndian.PutUint64(f[1:9], reqID)
	return f[:]
}

func makeResumeAckFrame(acceptedOffset int64) []byte {
	var f [9]byte
	f[0] = 0x03
	binary.BigEndian.PutUint64(f[1:9], uint64(acceptedOffset))
	return f[:]
}

func relayWSURLWithOpts(relayBase, roomID, role string, keepOpen bool) string {
	u := strings.TrimRight(strings.TrimSpace(relayBase), "/")
	if strings.HasPrefix(u, "https://") {
		u = "wss://" + strings.TrimPrefix(u, "https://")
	} else if strings.HasPrefix(u, "http://") {
		u = "ws://" + strings.TrimPrefix(u, "http://")
	} else if !strings.HasPrefix(u, "ws://") && !strings.HasPrefix(u, "wss://") {
		u = "wss://" + u
	}
	suffix := fmt.Sprintf("?role=%s", role)
	if keepOpen {
		suffix += "&keep_open=1"
	}
	if strings.Contains(u, "drive.pock.sh") {
		return fmt.Sprintf("%s/p2p/ws/%s%s", u, roomID, suffix)
	}
	return fmt.Sprintf("%s/api/public/p2p/ws/%s%s", u, roomID, suffix)
}

func relayWSURL(relayBase, roomID, role string) string {
	return relayWSURLWithOpts(relayBase, roomID, role, false)
}

func writeTCPFrame(w io.Writer, payload []byte) error {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readTCPFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > 8<<20 {
		return nil, fmt.Errorf("frame too large (%d bytes)", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func makeEncryptedChunkFrame(aead cipher.AEAD, chunkIdx uint64, offset int64, plain []byte) ([]byte, error) {
	ns := aead.NonceSize()
	nonce := make([]byte, ns)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	var aad [16]byte
	binary.BigEndian.PutUint64(aad[0:8], chunkIdx)
	binary.BigEndian.PutUint64(aad[8:16], uint64(offset))
	ct := aead.Seal(nil, nonce, plain, aad[:])
	frame := make([]byte, 1+16+ns+len(ct))
	frame[0] = 0x01
	copy(frame[1:17], aad[:])
	copy(frame[17:17+ns], nonce)
	copy(frame[17+ns:], ct)
	return frame, nil
}

func openEncryptedChunkFrame(aead cipher.AEAD, frame []byte) (kind byte, chunkIdx uint64, offset int64, payload []byte, err error) {
	if len(frame) == 0 {
		return 0, 0, 0, nil, fmt.Errorf("empty frame")
	}
	kind = frame[0]
	if kind == 0x02 {
		if len(frame) >= 33 {
			return kind, 0, 0, frame[1:33], nil
		}
		return kind, 0, 0, nil, nil
	}
	if kind == 0x03 {
		if len(frame) < 9 {
			return 0, 0, 0, nil, fmt.Errorf("invalid resume ack frame")
		}
		acc := int64(binary.BigEndian.Uint64(frame[1:9]))
		return kind, 0, acc, nil, nil
	}
	ns := aead.NonceSize()
	if kind != 0x01 || len(frame) < 1+16+ns {
		return 0, 0, 0, nil, fmt.Errorf("invalid encrypted frame")
	}
	aad := frame[1:17]
	chunkIdx = binary.BigEndian.Uint64(aad[0:8])
	offset = int64(binary.BigEndian.Uint64(aad[8:16]))
	nonce := frame[17 : 17+ns]
	ct := frame[17+ns:]
	plain, err := aead.Open(nil, nonce, ct, aad)
	return kind, chunkIdx, offset, plain, err
}

// ── Offline LAN UDP Discovery (--lan) ────────────────────────────────────────

type lanBeacon struct {
	Room  string   `json:"room"`
	Addrs []string `json:"addrs"`
}

func broadcastLANBeacon(ctx context.Context, roomID string, addrs []string) {
	if len(addrs) == 0 {
		return
	}
	payload, _ := json.Marshal(lanBeacon{Room: roomID, Addrs: addrs})
	dsts := []string{
		fmt.Sprintf("255.255.255.255:%d", lanDiscoveryPort),
		fmt.Sprintf("127.0.0.1:%d", lanDiscoveryPort),
	}
	var conns []*net.UDPConn
	for _, d := range dsts {
		if ua, err := net.ResolveUDPAddr("udp4", d); err == nil {
			if c, err := net.DialUDP("udp4", nil, ua); err == nil {
				conns = append(conns, c)
			}
		}
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	tk := time.NewTicker(350 * time.Millisecond)
	defer tk.Stop()
	for {
		for _, c := range conns {
			_, _ = c.Write(payload)
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

func discoverLANPeer(ctx context.Context, roomID string) ([]string, error) {
	addr, err := net.ResolveUDPAddr("udp4", fmt.Sprintf(":%d", lanDiscoveryPort))
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	buf := make([]byte, 2048)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return nil, err
		}
		var b lanBeacon
		if json.Unmarshal(buf[:n], &b) == nil && b.Room == roomID && len(b.Addrs) > 0 {
			return b.Addrs, nil
		}
	}
}

// ── On-the-fly Directory tar.gz Streaming & Safe Extraction ──────────────────

func streamDirAsTarGz(ctx context.Context, dir string) (io.ReadCloser, <-chan error) {
	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		gw, _ := gzip.NewWriterLevel(pw, gzip.BestSpeed)
		tw := tar.NewWriter(gw)
		base := filepath.Base(filepath.Clean(dir))
		walkErr := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.Name() == ".DS_Store" {
				return nil
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			hdr, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = filepath.ToSlash(filepath.Join(base, rel))
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if d.IsDir() || !info.Mode().IsRegular() {
				return nil
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(tw, f)
			_ = f.Close()
			return cerr
		})
		_ = tw.Close()
		_ = gw.Close()
		_ = pw.CloseWithError(walkErr)
		errCh <- walkErr
	}()
	return pr, errCh
}

func extractTarGzSafe(tarPath, destDir string) (int, error) {
	f, err := os.Open(tarPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return 0, err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	cleanDest := filepath.Clean(destDir)
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, err
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(hdr.Name))
		if !strings.HasPrefix(filepath.Clean(target), cleanDest+string(os.PathSeparator)) && filepath.Clean(target) != cleanDest {
			return count, fmt.Errorf("unsafe path in archive: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return count, err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return count, err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o755|0o600)
			if err != nil {
				return count, err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return count, err
			}
			_ = out.Close()
			count++
		}
	}
	return count, nil
}

// ── Testable P2P Options & Reconnect Engine ──────────────────────────────────

type p2pSendOpts struct {
	FilePath    string
	Code        string
	Relay       string
	CustomName  string
	BWLimit     int64
	NoLAN       bool
	LANOnly     bool
	ShowQR      bool
	KeepOpen    bool
	Preview     bool
	MaxRetries  int           // 0 => default (60 retries over ~5m)
	RetryBase   time.Duration // 0 => default 400ms
	ChunkSize   int           // 0 => default p2pChunkSize
	Dialer      *websocket.Dialer
	OnDelivered func(count int) // optional hook for tests
}

type p2pReceiveOpts struct {
	Code           string
	Relay          string
	OutPath        string
	Resume         bool
	NoLAN          bool
	LANOnly        bool
	KeepRawArchive bool
	AutoYes        bool
	MaxRetries     int           // 0 => default (60 retries)
	RetryBase      time.Duration // 0 => default 400ms
	Dialer         *websocket.Dialer
	// PromptDest optionally prompts the user before transfer starts.
	// Return ("", false, nil) to cancel.
	PromptDest func(hello p2pHelloMsg, defaultDest string, resumeOffset int64) (dest string, ok bool, err error)
	// OnSaved is invoked once the verified file or extracted folder is in place.
	OnSaved func(finalPath string)
}

var errTransferDeclined = errors.New("transfer declined by receiver")

func backoffSleep(ctx context.Context, attempt int, base time.Duration) error {
	if base <= 0 {
		base = 400 * time.Millisecond
	}
	d := base * time.Duration(1<<minInt(attempt, 4))
	if d > 5*time.Second {
		d = 5 * time.Second
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// cmdSend parses CLI flags and runs the resilient zero-auth P2P sender.
func cmdSend(ctx context.Context, args []string) error {
	opts := p2pSendOpts{
		Relay:  os.Getenv("POCKD_RELAY"),
		ShowQR: true,
	}
	if opts.Relay == "" {
		opts.Relay = defaultDropRelay
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--code", "-c":
			if i+1 < len(args) {
				i++
				opts.Code = args[i]
			}
		case "--relay", "-r":
			if i+1 < len(args) {
				i++
				opts.Relay = args[i]
			}
		case "--name", "-n":
			if i+1 < len(args) {
				i++
				opts.CustomName = args[i]
			}
		case "--bwlimit":
			if i+1 < len(args) {
				i++
				opts.BWLimit = parseByteRate(args[i])
			}
		case "--no-lan":
			opts.NoLAN = true
		case "--lan":
			opts.LANOnly = true
		case "--qr":
			opts.ShowQR = true
		case "--no-qr":
			opts.ShowQR = false
		case "--keep-open", "-k":
			opts.KeepOpen = true
		case "--preview", "-p":
			opts.Preview = true
			opts.KeepOpen = true
		default:
			if (!strings.HasPrefix(args[i], "-") || args[i] == "-") && opts.FilePath == "" {
				opts.FilePath = args[i]
			}
		}
	}
	if opts.FilePath == "" {
		return fmt.Errorf("usage: pockd send [--preview] [--code word] [--keep-open] [--lan|--no-lan] [--relay url] [--name file] [--bwlimit 20MB] [--no-qr] <file|dir|->")
	}
	return runSend(ctx, opts)
}

func runSend(ctx context.Context, opts p2pSendOpts) error {
	if opts.Code == "" {
		opts.Code = generateDropCode()
	}
	if opts.Relay == "" {
		opts.Relay = defaultDropRelay
	}
	chunkSize := opts.ChunkSize
	if chunkSize <= 0 {
		chunkSize = p2pChunkSize
	}
	maxRetries := opts.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 60
	}
	dialer := opts.Dialer
	if dialer == nil {
		dialer = &websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	}

	isStdin := opts.FilePath == "-"
	isDir := false
	var fileSize int64 = -1
	var fileName string
	var sumHex string

	if isStdin {
		fileName = opts.CustomName
		if fileName == "" {
			fileName = "stdin.bin"
		}
	} else {
		st, err := os.Stat(opts.FilePath)
		if err != nil {
			return err
		}
		if st.IsDir() {
			isDir = true
			fileName = filepath.Base(filepath.Clean(opts.FilePath)) + ".tar.gz"
		} else {
			fileName = filepath.Base(opts.FilePath)
			if opts.CustomName != "" {
				fileName = opts.CustomName
			}
			fileSize = st.Size()
			if !globalQuiet && !globalJSON {
				fmt.Printf("  %s Preparing %s (%s)...\n", cCyan("◆"), cBold(fileName), humanSize(fileSize))
			}
			sumHex, err = fileSHA256(opts.FilePath)
			if err != nil {
				return err
			}
		}
	}

	roomID := deriveDropRoomID(opts.Code)
	authKey := deriveDropAuthKey(opts.Code)
	dropBrowserURL := strings.TrimRight(opts.Relay, "/") + "/drop/" + opts.Code
	if opts.Preview {
		dropBrowserURL += "?preview=1"
	}
	dropPockdURI := "pockd://drop/" + opts.Code
	if opts.LANOnly {
		dropPockdURI += "?lan=1"
	} else if opts.Relay != defaultDropRelay {
		dropPockdURI += "?relay=" + url.QueryEscape(opts.Relay)
	}
	mimeType := detectDropMime(fileName)
	sizeLabel := "streaming"
	if fileSize >= 0 {
		sizeLabel = humanSize(fileSize)
	}

	if globalJSON {
		_ = printJSON(map[string]any{
			"event": "waiting", "code": opts.Code, "file": fileName, "mime_type": mimeType,
			"size": fileSize, "browser_url": dropBrowserURL, "uri": dropPockdURI,
			"lan_only": opts.LANOnly, "keep_open": opts.KeepOpen, "preview": opts.Preview,
		})
	} else {
		keepTag := ""
		if opts.Preview {
			keepTag = "  " + cCyan("[stream-preview]")
		} else if opts.KeepOpen {
			keepTag = "  " + cYellow("[keep-open]")
		}
		fmt.Printf("\n  %s Ready to send %s (%s)%s\n", cGreen("●"), cBold(fileName), sizeLabel, keepTag)
		fmt.Printf("  %s Encryption: %s\n", cDim("│"), cCyan("X-Wing PQ-E2EE (CLI) · P-256 AES-256-GCM (Browser)"))
		if opts.LANOnly {
			fmt.Printf("  %s Offline LAN mode (zero internet): run on receiver:\n\n", cDim("│"))
			fmt.Printf("      %s\n", cBold(cGreen("pockd receive --lan "+opts.Code)))
			fmt.Printf("  %s Quick open (Mac):       %s\n\n", cDim("│"), osc8Link(dropPockdURI, cCyan(dropPockdURI)))
		} else {
			relayHint := ""
			if opts.Relay != defaultDropRelay {
				relayHint = " --relay " + opts.Relay
			}
			fmt.Printf("  %s Terminal (zero login):  %s\n", cDim("│"), cBold(cGreen("pockd receive "+opts.Code+relayHint)))
			fmt.Printf("  %s Quick open (Mac/Rex):   %s\n", cDim("│"), osc8Link(dropPockdURI, cCyan(dropPockdURI)))
			if strings.Contains(opts.Relay, "drive.pock.sh") {
				fmt.Printf("  %s Browser  (zero login):  %s\n", cDim("│"), osc8Link(dropBrowserURL, cCyan(dropBrowserURL)))
				if opts.ShowQR && !globalQuiet && isTTY(os.Stdout) {
					if qrStr := renderCompactQR(dropBrowserURL); qrStr != "" {
						fmt.Printf("  %s Scan with phone camera:\n%s\n", cDim("│"), qrStr)
					}
				} else {
					fmt.Println()
				}
			}
		}
		fmt.Printf("  %s Waiting for receiver (resumable across network drops · Ctrl+C to stop)...\n", cDim("⏳"))
	}

	deliveredCount := 0
	var board *TransferBoard
	var stream *StreamItem
	defer func() {
		if board != nil {
			board.Close()
		}
	}()

	attempts := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempts > maxRetries {
			return fmt.Errorf("exceeded max reconnect attempts (%d)", maxRetries)
		}

		// Fresh ephemeral Post-Quantum X-Wing + P-256 keys per handshake (forward secrecy on every reconnect!)
		dkPQ, err := mlkem.GenerateKey768()
		if err != nil {
			return err
		}
		ekPQBytes := dkPQ.EncapsulationKey().Bytes()
		skX, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		pkXBytes := skX.PublicKey().Bytes()
		skP256, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		pkP256Bytes := skP256.PublicKey().Bytes()

		// Fresh local TCP listener (automatically picks up new LAN IP after Wi-Fi/5G switch!)
		var ln net.Listener
		var lanAddrs []string
		if !opts.NoLAN || opts.LANOnly {
			if l, err := net.Listen("tcp", "0.0.0.0:0"); err == nil {
				ln = l
				port := ln.Addr().(*net.TCPAddr).Port
				lanAddrs = collectLANAddrs(port)
				if len(lanAddrs) == 0 {
					lanAddrs = []string{fmt.Sprintf("127.0.0.1:%d", port)}
				}
			}
		}
		if opts.LANOnly && ln == nil {
			return fmt.Errorf("failed to bind local TCP listener for --lan mode")
		}

		ekB64 := base64.StdEncoding.EncodeToString(ekPQBytes)
		pkB64 := base64.StdEncoding.EncodeToString(pkXBytes)
		p256B64 := base64.StdEncoding.EncodeToString(pkP256Bytes)

		hello := p2pHelloMsg{
			Type:          "hello",
			FileName:      fileName,
			FileSize:      fileSize,
			FileSHA256:    sumHex,
			MimeType:      mimeType,
			IsArchive:     isDir,
			Streaming:     isDir || isStdin,
			Preview:       opts.Preview,
			SupportsRange: !isDir && !isStdin && fileSize > 0,
			KeepOpen:      opts.KeepOpen,
			MLKEMEncap:    ekB64,
			X25519Pub:     pkB64,
			P256Pub:       p256B64,
			LANAddrs:      lanAddrs,
			AuthMAC:       computeAuthMAC(authKey, "sender", ekB64+":"+pkB64+":"+p256B64+":"+sumHex),
		}
		helloBytes, _ := json.Marshal(hello)

		beaconCtx, stopBeacon := context.WithCancel(ctx)
		if ln != nil {
			go broadcastLANBeacon(beaconCtx, roomID, lanAddrs)
		}

		var ws *websocket.Conn
		var wsWriteMu sync.Mutex
		sendWS := func(msgType int, data []byte) error {
			if ws == nil {
				return fmt.Errorf("no relay websocket")
			}
			wsWriteMu.Lock()
			defer wsWriteMu.Unlock()
			_ = ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
			return ws.WriteMessage(msgType, data)
		}

		var stopWSWatcher func()
		cleanupAttempt := func() {
			stopBeacon()
			if stopWSWatcher != nil {
				stopWSWatcher()
				stopWSWatcher = nil
			}
			if ln != nil {
				_ = ln.Close()
			}
			if ws != nil {
				_ = ws.Close()
			}
		}

		attemptStart := time.Now()
		if !opts.LANOnly {
			wsURL := relayWSURLWithOpts(opts.Relay, roomID, "sender", opts.KeepOpen)
			cws, _, err := dialer.DialContext(ctx, wsURL, http.Header{"User-Agent": []string{"pockd/" + Version}})
			if err != nil {
				cleanupAttempt()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if board != nil {
					board.SetBadge("↻ Reconnecting to relay...")
				}
				attempts++
				if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
					return berr
				}
				continue
			}
			ws = cws
			stopWSWatcher = closeOnCancel(ctx, ws)
			_ = sendWS(websocket.TextMessage, helloBytes)
		}

		// Wait for receiver ACCEPT (or reject, or reconnect on relay drop)
		var directConn net.Conn
		var accept p2pAcceptMsg
		var waitErr error
		rejected := false

		if opts.LANOnly {
			connCh := make(chan net.Conn, 1)
			errCh := make(chan error, 1)
			go func() {
				c, e := ln.Accept()
				if e != nil {
					errCh <- e
				} else {
					connCh <- c
				}
			}()
			select {
			case <-ctx.Done():
				cleanupAttempt()
				return ctx.Err()
			case waitErr = <-errCh:
			case directConn = <-connCh:
				stopBeacon()
				if err := writeTCPFrame(directConn, helloBytes); err != nil {
					waitErr = err
				} else if accRaw, err := readTCPFrame(directConn); err != nil {
					waitErr = err
				} else if err := json.Unmarshal(accRaw, &accept); err != nil {
					waitErr = err
				} else if accept.Type == "reject" {
					rejected = true
				}
			}
		} else {
			lanConnCh := make(chan net.Conn, 1)
			if ln != nil {
				go func() {
					c, e := ln.Accept()
					if e == nil {
						lanConnCh <- c
					}
				}()
			}
			for {
				mt, msg, err := ws.ReadMessage()
				if err != nil {
					waitErr = err
					break
				}
				if mt != websocket.TextMessage {
					continue
				}
				var probe struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(msg, &probe) != nil {
					continue
				}
				switch probe.Type {
				case "peer_joined", "hello_req":
					_ = sendWS(websocket.TextMessage, helloBytes)
				case "peer_disconnected":
					if board != nil {
						board.SetBadge("↻ Peer offline — waiting to resume...")
					}
				case "reject":
					rejected = true
					break
				case "accept":
					if err := json.Unmarshal(msg, &accept); err != nil {
						waitErr = err
					}
					goto gotAccept
				}
				if rejected {
					break
				}
			}
		gotAccept:
			stopBeacon()
			if waitErr == nil && !rejected && accept.UseDirectLAN {
				select {
				case directConn = <-lanConnCh:
				case <-time.After(3 * time.Second):
				}
			}
		}

		if rejected {
			if directConn != nil {
				_ = directConn.Close()
			}
			cleanupAttempt()
			if opts.KeepOpen {
				if !globalQuiet && !globalJSON {
					fmt.Printf("  %s Receiver declined transfer — room staying open (--keep-open)\n", cYellow("!"))
				}
				continue
			}
			return errTransferDeclined
		}

		if waitErr != nil {
			if directConn != nil {
				_ = directConn.Close()
			}
			cleanupAttempt()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if board != nil {
				board.SetBadge("↻ Relay interrupted — reconnecting...")
			}
			if opts.KeepOpen && time.Since(attemptStart) > 10*time.Second {
				attempts = 0
			} else {
				attempts++
			}
			if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
				return berr
			}
			continue
		}

		// Negotiate AEAD cipher
		var aead cipher.AEAD
		var cryptoLabel string
		var hsErr error
		if accept.Cipher == "p256-aesgcm" {
			wantMAC := computeAuthMAC(authKey, "receiver", accept.P256Pub)
			if !hmac.Equal([]byte(accept.AuthMAC), []byte(wantMAC)) {
				hsErr = fmt.Errorf("security error: browser handshake MAC mismatch")
			} else if peerBytes, err := base64.StdEncoding.DecodeString(accept.P256Pub); err != nil {
				hsErr = err
			} else if peerPub, err := ecdh.P256().NewPublicKey(peerBytes); err != nil {
				hsErr = err
			} else if ss, err := skP256.ECDH(peerPub); err != nil {
				hsErr = err
			} else if key, err := deriveP256SessionKey(ss, opts.Code); err != nil {
				hsErr = err
			} else if blk, err := aes.NewCipher(key); err != nil {
				hsErr = err
			} else {
				aead, hsErr = cipher.NewGCM(blk)
				cryptoLabel = "Browser P-256 AES-256-GCM E2EE"
			}
		} else {
			wantMAC := computeAuthMAC(authKey, "receiver", accept.MLKEMCT+":"+accept.X25519Pub)
			if !hmac.Equal([]byte(accept.AuthMAC), []byte(wantMAC)) {
				hsErr = fmt.Errorf("security error: receiver handshake MAC mismatch")
			} else if ctPQ, err := base64.StdEncoding.DecodeString(accept.MLKEMCT); err != nil {
				hsErr = err
			} else if ssPQ, err := dkPQ.Decapsulate(ctPQ); err != nil {
				hsErr = fmt.Errorf("ML-KEM-768 decapsulate failed: %w", err)
			} else if peerXBytes, err := base64.StdEncoding.DecodeString(accept.X25519Pub); err != nil {
				hsErr = err
			} else if peerX, err := ecdh.X25519().NewPublicKey(peerXBytes); err != nil {
				hsErr = err
			} else if ssCl, err := skX.ECDH(peerX); err != nil {
				hsErr = err
			} else if sessionKey, err := deriveXWingSessionKey(ssPQ, ssCl, opts.Code); err != nil {
				hsErr = err
			} else {
				aead, hsErr = chacha20poly1305.NewX(sessionKey)
				cryptoLabel = "X-Wing PQ-E2EE"
			}
		}
		if hsErr != nil {
			if directConn != nil {
				_ = directConn.Close()
			}
			cleanupAttempt()
			return hsErr
		}

		transportBadge := "🔒 Blind Relay · " + cryptoLabel
		if directConn != nil {
			if opts.LANOnly {
				transportBadge = "⚡ Offline LAN TCP · " + cryptoLabel
			} else {
				transportBadge = "⚡ Direct LAN TCP · " + cryptoLabel
			}
		}

		// On-demand E2EE Byte-Range streaming mode (browser <video>/<audio>/PDF live preview!)
		if accept.Mode == "stream" && !isStdin && !isDir && fileSize > 0 && ws != nil {
			if !globalQuiet && !globalJSON {
				fmt.Printf("  %s Streaming encrypted byte-ranges for %s (%s) · %s\n", cCyan("▶"), cBold(fileName), humanSize(fileSize), cDim(transportBadge))
			}
			doneByPeer, streamErr := serveEncryptedRangeStream(ctx, ws, sendWS, aead, opts.FilePath, fileSize, chunkSize, opts.BWLimit)
			cleanupAttempt()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if doneByPeer && !opts.KeepOpen {
				return nil
			}
			if streamErr != nil && !globalQuiet && !globalJSON {
				fmt.Printf("  %s Stream session ended (%v) — waiting for next viewer...\n", cDim("↻"), streamErr)
			}
			attempts = 0
			continue
		}

		// Verify receiver's resume prefix hash so peers resolve any diff cleanly!
		offset := accept.ResumeOffset
		needResumeAck := offset > 0 && accept.Cipher != "p256-aesgcm"
		if isStdin || isDir || offset < 0 || (fileSize >= 0 && offset > fileSize) {
			offset = 0
		} else if offset > 0 && accept.ResumePrefixSHA256 != "" {
			localPrefix, perr := filePrefixSHA256(opts.FilePath, offset)
			if perr != nil || localPrefix != accept.ResumePrefixSHA256 {
				// Prefix diverged on either side -> cleanly reset to 0!
				offset = 0
			}
		}

		var src io.Reader
		var srcCloser io.Closer
		var tarErrCh <-chan error
		var streamHash hash.Hash
		var openErr error

		if isStdin {
			src = os.Stdin
			streamHash = sha256.New()
		} else if isDir {
			rc, ech := streamDirAsTarGz(ctx, opts.FilePath)
			src = rc
			srcCloser = rc
			tarErrCh = ech
			streamHash = sha256.New()
		} else {
			f, err := os.Open(opts.FilePath)
			if err != nil {
				openErr = err
			} else {
				srcCloser = f
				if offset > 0 {
					if _, err := f.Seek(offset, io.SeekStart); err != nil {
						_ = f.Close()
						openErr = err
					}
				}
				src = f
			}
		}
		if openErr != nil {
			if directConn != nil {
				_ = directConn.Close()
			}
			cleanupAttempt()
			return openErr
		}

		totalForBar := fileSize
		if totalForBar < 0 {
			totalForBar = 0
		}
		if board == nil {
			board = NewTransferBoard("P2P Send → "+fileName, transportBadge, 1, totalForBar)
			stream = board.AddStream(fileName, totalForBar)
		} else {
			board.SetBadge(transportBadge)
		}
		if offset > 0 && stream != nil && stream.Current < offset {
			board.MarkResumed(stream, offset-stream.Current)
		}
		rl := newRateLimiter(opts.BWLimit)

		var bw *bufio.Writer
		if directConn != nil {
			bw = bufio.NewWriterSize(directConn, 512*1024)
		}

		// Background WS watcher: detects peer_disconnected / done while streaming over TCP or WS
		peerGoneCh := make(chan struct{}, 1)
		ackDoneCh := make(chan struct{}, 1)
		if ws != nil {
			go func(curWS *websocket.Conn) {
				for {
					mt, msg, err := curWS.ReadMessage()
					if err != nil {
						select {
						case peerGoneCh <- struct{}{}:
						default:
						}
						return
					}
					if mt == websocket.TextMessage {
						txt := string(msg)
						if strings.Contains(txt, `"done"`) {
							select {
							case ackDoneCh <- struct{}{}:
							default:
							}
							return
						}
						if strings.Contains(txt, `"peer_disconnected"`) {
							select {
							case peerGoneCh <- struct{}{}:
							default:
							}
							return
						}
					}
				}
			}(ws)
		}

		sendFrame := func(frame []byte) error {
			if directConn != nil {
				_ = directConn.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if err := writeTCPFrame(bw, frame); err != nil {
					return err
				}
				return bw.Flush()
			}
			return sendWS(websocket.BinaryMessage, frame)
		}

		var sendErr error
		if needResumeAck {
			sendErr = sendFrame(makeResumeAckFrame(offset))
		}

		buf := make([]byte, chunkSize)
		var chunkIdx uint64
		sentBytes := offset
		var lastCheckpoint int64 = offset

		for sendErr == nil {
			if ctx.Err() != nil {
				sendErr = ctx.Err()
				break
			}
			// If receiver disconnected mid-transfer, break cleanly into reconnect loop!
			select {
			case <-peerGoneCh:
				sendErr = fmt.Errorf("peer disconnected mid-transfer")
				continue
			default:
			}
			n, rerr := src.Read(buf)
			if n > 0 {
				if rl != nil {
					if werr := rl.Wait(ctx, n); werr != nil {
						sendErr = werr
						break
					}
				}
				if streamHash != nil {
					_, _ = streamHash.Write(buf[:n])
				}
				frame, err := makeEncryptedChunkFrame(aead, chunkIdx, sentBytes, buf[:n])
				if err != nil {
					sendErr = err
					break
				}
				if err := sendFrame(frame); err != nil {
					sendErr = err
					break
				}
				chunkIdx++
				sentBytes += int64(n)
				board.AddProgress(stream, int64(n))
				// Periodically checkpoint opaque byte offset to durable relay room
				if ws != nil && sentBytes-lastCheckpoint >= 1<<20 {
					lastCheckpoint = sentBytes
					_ = sendWS(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"progress","offset":%d}`, sentBytes)))
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				sendErr = rerr
				break
			}
		}
		if srcCloser != nil {
			_ = srcCloser.Close()
		}
		if sendErr == nil && tarErrCh != nil {
			sendErr = <-tarErrCh
		}

		// Send EOF frame & await receiver SHA-256 verification ACK
		if sendErr == nil {
			eofFrame := []byte{0x02}
			if streamHash != nil {
				eofFrame = append(eofFrame, streamHash.Sum(nil)...)
			} else if sumHex != "" {
				if rawSum, err := hex.DecodeString(sumHex); err == nil {
					eofFrame = append(eofFrame, rawSum...)
				}
			}
			sendErr = sendFrame(eofFrame)
		}

		ackReceived := false
		if sendErr == nil {
			if opts.LANOnly && directConn != nil {
				_ = directConn.SetReadDeadline(time.Now().Add(15 * time.Second))
				if _, err := readTCPFrame(directConn); err == nil {
					ackReceived = true
				}
			} else if ws != nil {
				select {
				case <-ackDoneCh:
					ackReceived = true
				case <-peerGoneCh:
					// If we already sent EOF over TCP, brief grace for done
					select {
					case <-ackDoneCh:
						ackReceived = true
					case <-time.After(150 * time.Millisecond):
					}
				case <-time.After(15 * time.Second):
				case <-ctx.Done():
				}
			}
		}

		if directConn != nil {
			_ = directConn.Close()
		}

		if sendErr != nil || (!ackReceived && !isStdin && !isDir && fileSize > 0) {
			cleanupAttempt()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if isStdin {
				// Stdin pipes cannot be rewound
				if sendErr != nil {
					return sendErr
				}
				return fmt.Errorf("stdin stream interrupted before receiver ACK")
			}
			board.SetBadge(fmt.Sprintf("↻ Connection dropped at %s — waiting for peer to resume...", humanSize(sentBytes)))
			if opts.KeepOpen && time.Since(attemptStart) > 10*time.Second {
				attempts = 0
			} else {
				attempts++
			}
			if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
				return berr
			}
			continue
		}

		// Success!
		attempts = 0
		deliveredCount++
		if opts.OnDelivered != nil {
			opts.OnDelivered(deliveredCount)
		}

		if opts.KeepOpen && !isStdin {
			cleanupAttempt()
			board.FinishStream(stream, nil)
			board.Close()
			board = nil
			stream = nil
			if !globalJSON {
				fmt.Printf("  %s Delivered #%d %s (%s) · %s\n", cGreen("✓"), deliveredCount, cBold(fileName), humanSize(sentBytes), cDim(transportBadge))
				fmt.Printf("  %s Room staying open (--keep-open) for next receiver (Ctrl+C to close)...\n", cCyan("◉"))
			}
			continue
		}

		// Close durable room cleanly when done
		if ws != nil {
			_ = sendWS(websocket.TextMessage, []byte(`{"type":"close_room"}`))
		}
		cleanupAttempt()
		board.FinishStream(stream, nil)
		board.Close()
		board = nil
		if globalJSON {
			return printJSON(map[string]any{"ok": true, "file": fileName, "bytes": sentBytes, "transport": transportBadge})
		}
		fmt.Printf("  %s Delivered %s (%s) · %s\n", cGreen("✓"), cBold(fileName), humanSize(sentBytes), cDim(transportBadge))
		return nil
	}
}

// ── Pre-Transfer Interactive Destination Prompt ──────────────────────────────

func promptReceiveDestination(hello p2pHelloMsg, defaultDest string, resumeOffset int64) (string, bool, error) {
	sizeStr := "streaming"
	if hello.FileSize >= 0 {
		sizeStr = humanSize(hello.FileSize)
	}
	kindLabel := "file"
	if hello.IsArchive {
		kindLabel = "folder archive"
	}
	fmt.Printf("\n  %s Incoming %s: %s (%s)\n", cCyan("↓"), kindLabel, cBold(hello.FileName), sizeStr)
	if resumeOffset > 0 {
		fmt.Printf("  %s Found partial download (%s) — will verify prefix & resume\n", cYellow("↻"), humanSize(resumeOffset))
	}
	fmt.Printf("  %s Save to [%s] (Enter=accept, path/dir=change, n=decline): ", cDim("│"), cGreen(defaultDest))
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", false, err
	}
	ans := strings.TrimSpace(line)
	if ans == "" || strings.EqualFold(ans, "y") || strings.EqualFold(ans, "yes") {
		return defaultDest, true, nil
	}
	if strings.EqualFold(ans, "n") || strings.EqualFold(ans, "no") || strings.EqualFold(ans, "q") {
		return "", false, nil
	}
	if strings.HasPrefix(ans, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			ans = filepath.Join(home, ans[2:])
		}
	}
	if st, err := os.Stat(ans); err == nil && st.IsDir() {
		return filepath.Join(ans, filepath.Base(hello.FileName)), true, nil
	}
	if strings.HasSuffix(ans, string(os.PathSeparator)) || strings.HasSuffix(ans, "/") {
		return filepath.Join(ans, filepath.Base(hello.FileName)), true, nil
	}
	return ans, true, nil
}

// cmdReceive parses CLI flags and runs the resilient zero-auth P2P receiver.
func cmdReceive(ctx context.Context, args []string) error {
	opts := p2pReceiveOpts{
		Relay:  os.Getenv("POCKD_RELAY"),
		Resume: true,
	}
	if opts.Relay == "" {
		opts.Relay = defaultDropRelay
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--relay", "-r":
			if i+1 < len(args) {
				i++
				opts.Relay = args[i]
			}
		case "-o", "--output":
			if i+1 < len(args) {
				i++
				opts.OutPath = args[i]
			}
		case "--no-resume":
			opts.Resume = false
		case "--no-lan":
			opts.NoLAN = true
		case "--lan":
			opts.LANOnly = true
		case "--raw":
			opts.KeepRawArchive = true
		case "-y", "--yes":
			opts.AutoYes = true
		default:
			if !strings.HasPrefix(args[i], "-") && opts.Code == "" {
				opts.Code = args[i]
			}
		}
	}
	if opts.Code == "" {
		return fmt.Errorf("usage: pockd receive [-o path] [-y|--yes] [--lan|--no-lan] [--relay url] [--raw] [--no-resume] <code>")
	}
	return runReceive(ctx, opts)
}

func runReceive(ctx context.Context, opts p2pReceiveOpts) error {
	if opts.Relay == "" {
		opts.Relay = defaultDropRelay
	}
	maxRetries := opts.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 60
	}
	dialer := opts.Dialer
	if dialer == nil {
		dialer = &websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	}

	roomID := deriveDropRoomID(opts.Code)
	authKey := deriveDropAuthKey(opts.Code)

	var chosenDest string
	var destConfirmed bool
	var board *TransferBoard
	var stream *StreamItem
	defer func() {
		if board != nil {
			board.Close()
		}
	}()

	attempts := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempts > maxRetries {
			return fmt.Errorf("exceeded max reconnect attempts (%d)", maxRetries)
		}

		var ws *websocket.Conn
		var directConn net.Conn
		var hello p2pHelloMsg
		var waitErr error

		var stopWSWatcher func()
		cleanupAttempt := func() {
			if stopWSWatcher != nil {
				stopWSWatcher()
				stopWSWatcher = nil
			}
			if directConn != nil {
				_ = directConn.Close()
			}
			if ws != nil {
				_ = ws.Close()
			}
		}

		if opts.LANOnly {
			if attempts == 0 && !globalQuiet && !globalJSON {
				fmt.Printf("  %s Listening on LAN for code %s (zero internet)...\n", cCyan("◌"), cBold(opts.Code))
			}
			addrs, err := discoverLANPeer(ctx, roomID)
			if err != nil {
				return fmt.Errorf("LAN discovery failed: %w", err)
			}
			for _, a := range addrs {
				if c, err := net.DialTimeout("tcp", a, 2*time.Second); err == nil {
					directConn = c
					break
				}
			}
			if directConn == nil {
				waitErr = fmt.Errorf("found LAN peer %v but could not connect via TCP", addrs)
			} else if hRaw, err := readTCPFrame(directConn); err != nil {
				waitErr = err
			} else if err := json.Unmarshal(hRaw, &hello); err != nil {
				waitErr = err
			}
		} else {
			wsURL := relayWSURL(opts.Relay, roomID, "receiver")
			cws, resp, err := dialer.DialContext(ctx, wsURL, http.Header{"User-Agent": []string{"pockd/" + Version}})
			if err != nil {
				// If room isn't open yet (404) or transient error, retry cleanly!
				if attempts == 0 && !globalQuiet && !globalJSON && resp != nil && resp.StatusCode == http.StatusNotFound {
					fmt.Printf("  %s Waiting for sender with code %s to open room...\n", cCyan("◌"), cBold(opts.Code))
				}
				if board != nil {
					board.SetBadge("↻ Reconnecting to relay...")
				}
				attempts++
				if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
					return berr
				}
				continue
			}
			ws = cws
			stopWSWatcher = closeOnCancel(ctx, ws)
			if attempts == 0 && !globalQuiet && !globalJSON {
				fmt.Printf("  %s Looking for sender with code %s...\n", cCyan("◌"), cBold(opts.Code))
			}
			_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello_req"}`))
			for {
				mt, msg, err := ws.ReadMessage()
				if err != nil {
					waitErr = err
					break
				}
				if mt != websocket.TextMessage {
					continue
				}
				var probe struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(msg, &probe) != nil {
					continue
				}
				if probe.Type == "peer_joined" {
					_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello_req"}`))
					continue
				}
				if probe.Type == "room_waiting" {
					if board != nil {
						board.SetBadge("↻ Room open — waiting for sender to rejoin...")
					}
					continue
				}
				if probe.Type == "hello" {
					if err := json.Unmarshal(msg, &hello); err != nil {
						waitErr = err
					}
					break
				}
			}
		}

		if waitErr != nil {
			cleanupAttempt()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if board != nil {
				board.SetBadge("↻ Reconnecting to sender...")
			}
			attempts++
			if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
				return berr
			}
			continue
		}

		// Verify sender HMAC
		wantMACv2 := computeAuthMAC(authKey, "sender", hello.MLKEMEncap+":"+hello.X25519Pub+":"+hello.P256Pub+":"+hello.FileSHA256)
		wantMACv1 := computeAuthMAC(authKey, "sender", hello.MLKEMEncap+":"+hello.X25519Pub+":"+hello.FileSHA256)
		wantMACBrowser := computeAuthMAC(authKey, "sender", hello.P256Pub+":"+hello.FileSHA256)
		if !hmac.Equal([]byte(hello.AuthMAC), []byte(wantMACv2)) &&
			!hmac.Equal([]byte(hello.AuthMAC), []byte(wantMACv1)) &&
			!hmac.Equal([]byte(hello.AuthMAC), []byte(wantMACBrowser)) {
			cleanupAttempt()
			return fmt.Errorf("security error: sender code verification failed")
		}

		// Resolve destination & prompt user BEFORE starting transfer (first attempt only!)
		if !destConfirmed {
			defaultDest := filepath.Base(hello.FileName)
			if opts.OutPath != "" {
				defaultDest = opts.OutPath
				if st, err := os.Stat(defaultDest); err == nil && st.IsDir() {
					defaultDest = filepath.Join(defaultDest, filepath.Base(hello.FileName))
				}
			}
			var existingOff int64
			if opts.Resume && !hello.Streaming && hello.FileSize > 0 {
				if st, err := os.Stat(defaultDest + ".pockpart"); err == nil && st.Size() > 0 && st.Size() < hello.FileSize {
					existingOff = st.Size()
				}
			}

			shouldPrompt := opts.OutPath == "" && !opts.AutoYes && !globalJSON && !globalQuiet &&
				(opts.PromptDest != nil || term.IsTerminal(int(os.Stdin.Fd())))
			if shouldPrompt {
				promptFn := opts.PromptDest
				if promptFn == nil {
					promptFn = promptReceiveDestination
				}
				picked, ok, perr := promptFn(hello, defaultDest, existingOff)
				if perr != nil {
					cleanupAttempt()
					return perr
				}
				if !ok {
					if opts.LANOnly && directConn != nil {
						_ = writeTCPFrame(directConn, []byte(`{"type":"reject"}`))
					} else if ws != nil {
						_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"reject"}`))
					}
					cleanupAttempt()
					if !globalQuiet {
						fmt.Printf("  %s Declined %s\n", cDim("·"), hello.FileName)
					}
					return errTransferDeclined
				}
				chosenDest = picked
			} else {
				chosenDest = defaultDest
			}
			destConfirmed = true
		}

		if err := os.MkdirAll(filepath.Dir(chosenDest), 0o755); err != nil {
			cleanupAttempt()
			return err
		}
		partPath := chosenDest + ".pockpart"
		var resumeOffset int64
		var resumePrefixSHA string
		if opts.Resume && !hello.Streaming && hello.FileSize > 0 {
			if st, err := os.Stat(partPath); err == nil && st.Size() > 0 && st.Size() < hello.FileSize {
				resumeOffset = st.Size()
				if psha, err := filePrefixSHA256(partPath, resumeOffset); err == nil {
					resumePrefixSHA = psha
				}
			}
		}

		// Negotiate fresh X-Wing (or Browser P-256) keys
		var aead cipher.AEAD
		var accept p2pAcceptMsg
		var cryptoLabel string
		accept.Type = "accept"
		accept.ResumeOffset = resumeOffset
		accept.ResumePrefixSHA256 = resumePrefixSHA

		var hsErr error
		if hello.MLKEMEncap != "" && hello.X25519Pub != "" {
			if ekBytes, err := base64.StdEncoding.DecodeString(hello.MLKEMEncap); err != nil {
				hsErr = err
			} else if ek, err := mlkem.NewEncapsulationKey768(ekBytes); err != nil {
				hsErr = fmt.Errorf("invalid ML-KEM-768 key: %w", err)
			} else if skX, err := ecdh.X25519().GenerateKey(rand.Reader); err != nil {
				hsErr = err
			} else if peerXBytes, err := base64.StdEncoding.DecodeString(hello.X25519Pub); err != nil {
				hsErr = err
			} else if peerX, err := ecdh.X25519().NewPublicKey(peerXBytes); err != nil {
				hsErr = err
			} else if ssCl, err := skX.ECDH(peerX); err != nil {
				hsErr = err
			} else {
				ssPQ, ctPQ := ek.Encapsulate()
				if sessionKey, err := deriveXWingSessionKey(ssPQ, ssCl, opts.Code); err != nil {
					hsErr = err
				} else if a, err := chacha20poly1305.NewX(sessionKey); err != nil {
					hsErr = err
				} else {
					aead = a
					ctB64 := base64.StdEncoding.EncodeToString(ctPQ)
					pkB64 := base64.StdEncoding.EncodeToString(skX.PublicKey().Bytes())
					accept.Cipher = "xwing-xchacha20"
					accept.MLKEMCT = ctB64
					accept.X25519Pub = pkB64
					accept.AuthMAC = computeAuthMAC(authKey, "receiver", ctB64+":"+pkB64)
					cryptoLabel = "X-Wing PQ-E2EE"
				}
			}
		} else if hello.P256Pub != "" {
			if skP, err := ecdh.P256().GenerateKey(rand.Reader); err != nil {
				hsErr = err
			} else if peerBytes, err := base64.StdEncoding.DecodeString(hello.P256Pub); err != nil {
				hsErr = err
			} else if peerPub, err := ecdh.P256().NewPublicKey(peerBytes); err != nil {
				hsErr = err
			} else if ss, err := skP.ECDH(peerPub); err != nil {
				hsErr = err
			} else if key, err := deriveP256SessionKey(ss, opts.Code); err != nil {
				hsErr = err
			} else if blk, err := aes.NewCipher(key); err != nil {
				hsErr = err
			} else if a, err := cipher.NewGCM(blk); err != nil {
				hsErr = err
			} else {
				aead = a
				pB64 := base64.StdEncoding.EncodeToString(skP.PublicKey().Bytes())
				accept.Cipher = "p256-aesgcm"
				accept.P256Pub = pB64
				accept.AuthMAC = computeAuthMAC(authKey, "receiver", pB64)
				cryptoLabel = "Browser P-256 AES-256-GCM E2EE"
			}
		} else {
			hsErr = fmt.Errorf("sender did not advertise a supported key exchange")
		}
		if hsErr != nil {
			cleanupAttempt()
			return hsErr
		}

		if !opts.LANOnly && !opts.NoLAN && directConn == nil {
			for _, addr := range hello.LANAddrs {
				if c, err := net.DialTimeout("tcp", addr, 450*time.Millisecond); err == nil {
					directConn = c
					break
				}
			}
		}
		accept.UseDirectLAN = directConn != nil

		transportBadge := "🔒 Blind Relay · " + cryptoLabel
		if directConn != nil {
			if opts.LANOnly {
				transportBadge = "⚡ Offline LAN TCP · " + cryptoLabel
			} else {
				transportBadge = "⚡ Direct LAN TCP · " + cryptoLabel
			}
		}

		accBytes, _ := json.Marshal(accept)
		var accErr error
		if opts.LANOnly {
			accErr = writeTCPFrame(directConn, accBytes)
		} else {
			accErr = ws.WriteMessage(websocket.TextMessage, accBytes)
		}
		if accErr != nil {
			cleanupAttempt()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			attempts++
			if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
				return berr
			}
			continue
		}

		var f *os.File
		var ferr error
		if resumeOffset > 0 {
			f, ferr = os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND, 0o644)
		} else {
			f, ferr = os.Create(partPath)
		}
		if ferr != nil {
			cleanupAttempt()
			return ferr
		}

		totalBar := hello.FileSize
		if totalBar < 0 {
			totalBar = 0
		}
		if board == nil {
			board = NewTransferBoard("P2P Receive ← "+hello.FileName, transportBadge, 1, totalBar)
			stream = board.AddStream(hello.FileName, totalBar)
		} else {
			board.SetBadge(transportBadge)
		}
		if resumeOffset > 0 && stream != nil && stream.Current < resumeOffset {
			board.MarkResumed(stream, resumeOffset-stream.Current)
		}

		var br *bufio.Reader
		if directConn != nil {
			br = bufio.NewReaderSize(directConn, 512*1024)
		}

		received := resumeOffset
		var recvErr error
		var eofSHA []byte
		gotEOF := false

		for {
			var frame []byte
			if directConn != nil {
				_ = directConn.SetReadDeadline(time.Now().Add(45 * time.Second))
				frame, recvErr = readTCPFrame(br)
			} else {
				_ = ws.SetReadDeadline(time.Now().Add(45 * time.Second))
				var mt int
				mt, frame, recvErr = ws.ReadMessage()
				if recvErr == nil && mt != websocket.BinaryMessage {
					if strings.Contains(string(frame), `"peer_disconnected"`) {
						recvErr = fmt.Errorf("sender disconnected mid-transfer")
						break
					}
					continue
				}
			}
			if recvErr != nil {
				break
			}
			kind, _, off, payload, oerr := openEncryptedChunkFrame(aead, frame)
			if oerr != nil {
				recvErr = fmt.Errorf("decryption/integrity failure: %w", oerr)
				break
			}
			if kind == 0x03 {
				// Sender's verified resume_ack: if acceptedOffset == 0, local prefix diverged -> cleanly reset!
				if off == 0 && received > 0 {
					_ = f.Close()
					f, ferr = os.Create(partPath)
					if ferr != nil {
						recvErr = ferr
						break
					}
					received = 0
					if board != nil {
						board.SetBadge("↻ Prefix changed — restarting cleanly · " + transportBadge)
					}
				}
				continue
			}
			if kind == 0x02 {
				eofSHA = payload
				gotEOF = true
				break
			}
			if off != received {
				recvErr = fmt.Errorf("chunk offset mismatch (got %d, want %d)", off, received)
				break
			}
			if _, werr := f.Write(payload); werr != nil {
				recvErr = werr
				break
			}
			received += int64(len(payload))
			board.AddProgress(stream, int64(len(payload)))
		}
		_ = f.Sync()
		_ = f.Close()

		if !gotEOF {
			cleanupAttempt()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if hello.Streaming {
				return fmt.Errorf("streaming transfer interrupted: %w", recvErr)
			}
			board.SetBadge(fmt.Sprintf("↻ Connection dropped at %s — reconnecting to resume...", humanSize(received)))
			attempts++
			if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
				return berr
			}
			continue
		}

		// Verify end-to-end SHA-256 across the complete file!
		gotSHA, err := fileSHA256(partPath)
		if err != nil {
			cleanupAttempt()
			return err
		}
		wantSHA := hello.FileSHA256
		if wantSHA == "" && len(eofSHA) == 32 {
			wantSHA = hex.EncodeToString(eofSHA)
		}
		if wantSHA != "" && gotSHA != wantSHA {
			cleanupAttempt()
			return fmt.Errorf("SHA-256 verification failed (expected %s, got %s)", wantSHA[:12], gotSHA[:12])
		}

		finalDest := chosenDest
		extractedCount := 0
		if hello.IsArchive && !opts.KeepRawArchive {
			extractDir := filepath.Dir(chosenDest)
			if opts.OutPath != "" {
				if st, err := os.Stat(opts.OutPath); err == nil && st.IsDir() {
					extractDir = opts.OutPath
				}
			}
			cnt, xerr := extractTarGzSafe(partPath, extractDir)
			_ = os.Remove(partPath)
			if xerr != nil {
				cleanupAttempt()
				return xerr
			}
			extractedCount = cnt
			finalDest = filepath.Join(extractDir, strings.TrimSuffix(filepath.Base(hello.FileName), ".tar.gz"))
		} else {
			if err := os.Rename(partPath, chosenDest); err != nil {
				cleanupAttempt()
				return err
			}
		}

		if opts.LANOnly && directConn != nil {
			_ = writeTCPFrame(directConn, []byte(`{"type":"done"}`))
		} else if ws != nil {
			_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"done"}`))
		}
		cleanupAttempt()
		board.FinishStream(stream, nil)
		board.Close()
		board = nil
		if opts.OnSaved != nil {
			opts.OnSaved(finalDest)
		}

		if globalJSON {
			return printJSON(map[string]any{"ok": true, "file": finalDest, "bytes": received, "sha256": gotSHA, "extracted_files": extractedCount, "transport": transportBadge})
		}
		if extractedCount > 0 {
			fmt.Printf("  %s Extracted %d files -> %s (%s) · SHA-256 verified · %s\n", cGreen("✓"), extractedCount, cBold(finalDest), humanSize(received), cDim(transportBadge))
		} else {
			fmt.Printf("  %s Saved %s (%s) · SHA-256 verified · %s\n", cGreen("✓"), cBold(finalDest), humanSize(received), cDim(transportBadge))
		}
		return nil
	}
}

func detectDropMime(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".ogv":
		return "video/ogg"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".avif":
		return "image/avif"
	case ".pdf":
		return "application/pdf"
	case ".json":
		return "application/json"
	case ".md":
		return "text/markdown; charset=utf-8"
	case ".txt", ".log", ".csv":
		return "text/plain; charset=utf-8"
	case ".gz":
		if strings.HasSuffix(strings.ToLower(name), ".tar.gz") {
			return "application/gzip"
		}
	}
	if m := mime.TypeByExtension(ext); m != "" {
		return m
	}
	return "application/octet-stream"
}

// closeOnCancel closes c immediately when ctx is canceled so blocking reads/accepts
// unblock on Ctrl+C in <1ms instead of waiting for network read deadlines.
func closeOnCancel(ctx context.Context, c io.Closer) func() {
	if c == nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = c.Close()
		case <-done:
		}
	}()
	return func() { close(done) }
}

// serveEncryptedRangeStream answers on-demand encrypted byte-range requests over an
// established E2EE WebSocket so browsers can seek and stream large videos/audio/PDFs
// without downloading the entire file first.
func serveEncryptedRangeStream(
	ctx context.Context,
	ws *websocket.Conn,
	sendWS func(int, []byte) error,
	aead cipher.AEAD,
	filePath string,
	fileSize int64,
	chunkSize int,
	bwLimit int64,
) (doneByPeer bool, err error) {
	f, err := os.Open(filePath)
	if err != nil {
		return false, err
	}
	defer f.Close()

	// Keep the WebSocket alive across paused video playback (Cloudflare idle timeout)
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		tk := time.NewTicker(25 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-pingDone:
				return
			case <-tk.C:
				_ = sendWS(websocket.PingMessage, nil)
			}
		}
	}()

	readyMsg, _ := json.Marshal(map[string]any{
		"type":      "stream_ready",
		"file_size": fileSize,
	})
	if err := sendWS(websocket.TextMessage, readyMsg); err != nil {
		return false, err
	}

	rl := newRateLimiter(bwLimit)
	if chunkSize <= 0 {
		chunkSize = p2pChunkSize
	}
	buf := make([]byte, chunkSize)

	for {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Minute))
		mt, raw, rerr := ws.ReadMessage()
		if rerr != nil {
			return false, rerr
		}
		if mt != websocket.TextMessage {
			continue
		}
		var req struct {
			Type  string `json:"type"`
			ID    uint64 `json:"id"`
			Start int64  `json:"start"`
			End   int64  `json:"end"`
		}
		if json.Unmarshal(raw, &req) != nil {
			continue
		}
		switch req.Type {
		case "done":
			return true, nil
		case "peer_disconnected", "hello_req", "peer_joined":
			return false, nil
		case "range":
			start := req.Start
			end := req.End
			if start < 0 {
				start = 0
			}
			if start >= fileSize {
				_ = sendWS(websocket.BinaryMessage, makeRangeEOFFrame(req.ID))
				continue
			}
			if end < start || end >= fileSize {
				end = fileSize - 1
			}
			// Cap any single range burst to 8 MB so video seeks stay responsive
			if end-start+1 > 8<<20 {
				end = start + (8 << 20) - 1
			}
			cur := start
			for cur <= end {
				want := int64(chunkSize)
				if rem := end - cur + 1; rem < want {
					want = rem
				}
				n, nerr := f.ReadAt(buf[:want], cur)
				if n > 0 {
					if err := rl.Wait(ctx, n); err != nil {
						return false, err
					}
					frame, ferr := makeEncryptedChunkFrame(aead, req.ID, cur, buf[:n])
					if ferr != nil {
						return false, ferr
					}
					if err := sendWS(websocket.BinaryMessage, frame); err != nil {
						return false, err
					}
					cur += int64(n)
				}
				if nerr == io.EOF {
					break
				}
				if nerr != nil {
					return false, nerr
				}
			}
			if err := sendWS(websocket.BinaryMessage, makeRangeEOFFrame(req.ID)); err != nil {
				return false, err
			}
		}
	}
}

// renderCompactQR renders an ISO QR code using 2-row-per-cell Unicode half-blocks (instant phone scan!).
func renderCompactQR(content string) string {
	qr, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return ""
	}
	qr.DisableBorder = false
	bm := qr.Bitmap()
	if len(bm) == 0 {
		return ""
	}
	var sb strings.Builder
	const (
		fgBlackBgWhite = "\033[30;107m"
		reset          = "\033[0m"
	)
	for y := 0; y < len(bm); y += 2 {
		sb.WriteString("    ")
		if !globalNoColor {
			sb.WriteString(fgBlackBgWhite)
		}
		for x := 0; x < len(bm[y]); x++ {
			top := bm[y][x]
			bot := false
			if y+1 < len(bm) {
				bot = bm[y+1][x]
			}
			switch {
			case top && bot:
				sb.WriteRune('\u2588') // █
			case top && !bot:
				sb.WriteRune('\u2580') // ▀
			case !top && bot:
				sb.WriteRune('\u2584') // ▄
			default:
				sb.WriteRune(' ')
			}
		}
		if !globalNoColor {
			sb.WriteString(reset)
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}
