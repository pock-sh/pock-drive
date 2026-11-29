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
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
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

// deriveP256SessionKey derives an AES-256-GCM key for Browser <-> Terminal WebCrypto interop.
func deriveP256SessionKey(ssP256 []byte, code string) ([]byte, error) {
	salt := sha256.Sum256([]byte("pock-p256-salt:" + strings.ToLower(strings.TrimSpace(code))))
	r := hkdf.New(sha256.New, ssP256, salt[:], []byte("pock-drop-p256-aes256gcm-v1"))
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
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
	Type       string   `json:"type"`
	FileName   string   `json:"file_name"`
	FileSize   int64    `json:"file_size"` // -1 for streaming (folder tar.gz or stdin)
	FileSHA256 string   `json:"file_sha256,omitempty"`
	IsArchive  bool     `json:"is_archive,omitempty"` // true when streaming a folder as tar.gz
	Streaming  bool     `json:"streaming,omitempty"`
	MLKEMEncap string   `json:"mlkem_ek,omitempty"`   // base64 ML-KEM-768 pubkey (CLI)
	X25519Pub  string   `json:"x25519_pub,omitempty"` // base64 X25519 pubkey (CLI)
	P256Pub    string   `json:"p256_pub,omitempty"`   // base64 uncompressed P-256 pubkey (Browser interop)
	LANAddrs   []string `json:"lan_addrs,omitempty"`
	AuthMAC    string   `json:"auth_mac"`
}

type p2pAcceptMsg struct {
	Type         string `json:"type"`
	Cipher       string `json:"cipher,omitempty"` // "xwing-xchacha20" (default) or "p256-aesgcm" (browser)
	MLKEMCT      string `json:"mlkem_ct,omitempty"`
	X25519Pub    string `json:"x25519_pub,omitempty"`
	P256Pub      string `json:"p256_pub,omitempty"`
	ResumeOffset int64  `json:"resume_offset"`
	UseDirectLAN bool   `json:"use_direct_lan"`
	AuthMAC      string `json:"auth_mac"`
}

func relayWSURL(relayBase, roomID, role string) string {
	u := strings.TrimRight(strings.TrimSpace(relayBase), "/")
	if strings.HasPrefix(u, "https://") {
		u = "wss://" + strings.TrimPrefix(u, "https://")
	} else if strings.HasPrefix(u, "http://") {
		u = "ws://" + strings.TrimPrefix(u, "http://")
	} else if !strings.HasPrefix(u, "ws://") && !strings.HasPrefix(u, "wss://") {
		u = "wss://" + u
	}
	if strings.Contains(u, "drive.pock.sh") {
		return fmt.Sprintf("%s/p2p/ws/%s?role=%s", u, roomID, role)
	}
	return fmt.Sprintf("%s/api/public/p2p/ws/%s?role=%s", u, roomID, role)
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

// Encrypted frame format:
// Data: [0x01][8B chunkIdx][8B offset][nonce (24B for XChaCha20 or 12B for AES-GCM)][ciphertext+tag]
// EOF:  [0x02][optional 32B final SHA-256]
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

// ── cmdSend: Zero-Auth File, Folder, Stdin Pipe, Browser Interop & Offline LAN ─

func cmdSend(ctx context.Context, args []string) error {
	code := ""
	relay := os.Getenv("POCKD_RELAY")
	if relay == "" {
		relay = defaultDropRelay
	}
	var bwLimit int64
	var filePath, customName string
	noLAN := false
	lanOnly := false
	showQR := true
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--code", "-c":
			if i+1 < len(args) {
				i++
				code = args[i]
			}
		case "--relay", "-r":
			if i+1 < len(args) {
				i++
				relay = args[i]
			}
		case "--name", "-n":
			if i+1 < len(args) {
				i++
				customName = args[i]
			}
		case "--bwlimit":
			if i+1 < len(args) {
				i++
				bwLimit = parseByteRate(args[i])
			}
		case "--no-lan":
			noLAN = true
		case "--lan":
			lanOnly = true
		case "--qr":
			showQR = true
		case "--no-qr":
			showQR = false
		default:
			if (!strings.HasPrefix(args[i], "-") || args[i] == "-") && filePath == "" {
				filePath = args[i]
			}
		}
	}
	if filePath == "" {
		return fmt.Errorf("usage: pockd send [--code word] [--lan|--no-lan] [--relay url] [--name file] [--bwlimit 20MB] <file|dir|->")
	}
	if code == "" {
		code = generateDropCode()
	}

	isStdin := filePath == "-"
	isDir := false
	var fileSize int64 = -1
	var fileName string
	var sumHex string

	if isStdin {
		fileName = customName
		if fileName == "" {
			fileName = "stdin.bin"
		}
	} else {
		st, err := os.Stat(filePath)
		if err != nil {
			return err
		}
		if st.IsDir() {
			isDir = true
			fileName = filepath.Base(filepath.Clean(filePath)) + ".tar.gz"
		} else {
			fileName = filepath.Base(filePath)
			if customName != "" {
				fileName = customName
			}
			fileSize = st.Size()
			if !globalQuiet && !globalJSON {
				fmt.Printf("  %s Preparing %s (%s)...\n", cCyan("◆"), cBold(fileName), humanSize(fileSize))
			}
			sumHex, err = fileSHA256(filePath)
			if err != nil {
				return err
			}
		}
	}

	// Generate Post-Quantum X-Wing (ML-KEM-768 + X25519) AND Browser-compatible ECDH P-256 keys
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

	// Start direct LAN TCP listener
	var ln net.Listener
	var lanAddrs []string
	if !noLAN || lanOnly {
		if l, err := net.Listen("tcp", "0.0.0.0:0"); err == nil {
			ln = l
			defer ln.Close()
			port := ln.Addr().(*net.TCPAddr).Port
			lanAddrs = collectLANAddrs(port)
			if len(lanAddrs) == 0 {
				lanAddrs = []string{fmt.Sprintf("127.0.0.1:%d", port)}
			}
		}
	}
	if lanOnly && ln == nil {
		return fmt.Errorf("failed to bind local TCP listener for --lan mode")
	}

	roomID := deriveDropRoomID(code)
	authKey := deriveDropAuthKey(code)
	ekB64 := base64.StdEncoding.EncodeToString(ekPQBytes)
	pkB64 := base64.StdEncoding.EncodeToString(pkXBytes)
	p256B64 := base64.StdEncoding.EncodeToString(pkP256Bytes)

	hello := p2pHelloMsg{
		Type:       "hello",
		FileName:   fileName,
		FileSize:   fileSize,
		FileSHA256: sumHex,
		IsArchive:  isDir,
		Streaming:  isDir || isStdin,
		MLKEMEncap: ekB64,
		X25519Pub:  pkB64,
		P256Pub:    p256B64,
		LANAddrs:   lanAddrs,
		AuthMAC:    computeAuthMAC(authKey, "sender", ekB64+":"+pkB64+":"+p256B64+":"+sumHex),
	}
	helloBytes, _ := json.Marshal(hello)

	// Broadcast LAN discovery beacon whenever LAN listener is active
	beaconCtx, stopBeacon := context.WithCancel(ctx)
	defer stopBeacon()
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
		return ws.WriteMessage(msgType, data)
	}
	if !lanOnly {
		wsURL := relayWSURL(relay, roomID, "sender")
		dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
		cws, resp, err := dialer.DialContext(ctx, wsURL, http.Header{"User-Agent": []string{"pockd/" + Version}})
		if err != nil {
			status := ""
			if resp != nil {
				status = fmt.Sprintf(" (HTTP %d)", resp.StatusCode)
			}
			return fmt.Errorf("connect relay %s%s: %w (tip: use --lan for offline local transfer)", relay, status, err)
		}
		ws = cws
		defer ws.Close()
		_ = sendWS(websocket.TextMessage, helloBytes)
	}

	dropBrowserURL := strings.TrimRight(relay, "/") + "/drop/" + code
	sizeLabel := "streaming"
	if fileSize >= 0 {
		sizeLabel = humanSize(fileSize)
	}
	if globalJSON {
		_ = printJSON(map[string]any{"event": "waiting", "code": code, "file": fileName, "size": fileSize, "browser_url": dropBrowserURL, "lan_only": lanOnly})
	} else {
		fmt.Printf("\n  %s Ready to send %s (%s)\n", cGreen("●"), cBold(fileName), sizeLabel)
		fmt.Printf("  %s Encryption: %s\n", cDim("│"), cCyan("X-Wing PQ-E2EE (CLI) · P-256 AES-256-GCM (Browser)"))
		if lanOnly {
			fmt.Printf("  %s Offline LAN mode (zero internet): run on receiver:\n\n", cDim("│"))
			fmt.Printf("      %s\n\n", cBold(cGreen("pockd receive --lan "+code)))
		} else {
			relayHint := ""
			if relay != defaultDropRelay {
				relayHint = " --relay " + relay
			}
			fmt.Printf("  %s Terminal (zero login):  %s\n", cDim("│"), cBold(cGreen("pockd receive "+code+relayHint)))
			if strings.Contains(relay, "drive.pock.sh") {
				fmt.Printf("  %s Browser  (zero login):  %s\n", cDim("│"), osc8Link(dropBrowserURL, cCyan(dropBrowserURL)))
				if showQR && !globalQuiet && isTTY(os.Stdout) {
					if qrStr := renderCompactQR(dropBrowserURL); qrStr != "" {
						fmt.Printf("  %s Scan with phone camera:\n%s\n", cDim("│"), qrStr)
					}
				} else {
					fmt.Println()
				}
			}
		}
		fmt.Printf("  %s Waiting for receiver (Ctrl+C to cancel)...\n", cDim("⏳"))
	}

	var directConn net.Conn
	var accept p2pAcceptMsg

	if lanOnly {
		// Pure offline LAN: receiver connects directly over TCP and exchanges hello/accept framed!
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		stopBeacon()
		directConn = conn
		defer directConn.Close()
		if err := writeTCPFrame(directConn, helloBytes); err != nil {
			return err
		}
		accRaw, err := readTCPFrame(directConn)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(accRaw, &accept); err != nil {
			return err
		}
	} else {
		lanConnCh := make(chan net.Conn, 1)
		if ln != nil {
			go func() {
				conn, err := ln.Accept()
				if err == nil {
					lanConnCh <- conn
				}
			}()
		}
		for {
			mt, msg, err := ws.ReadMessage()
			if err != nil {
				return fmt.Errorf("relay closed while waiting: %w", err)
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
			if probe.Type == "peer_joined" || probe.Type == "hello_req" {
				_ = sendWS(websocket.TextMessage, helloBytes)
				continue
			}
			if probe.Type == "accept" {
				if err := json.Unmarshal(msg, &accept); err != nil {
					return err
				}
				break
			}
		}
		stopBeacon()
		if accept.UseDirectLAN {
			select {
			case directConn = <-lanConnCh:
				defer directConn.Close()
			case <-time.After(3 * time.Second):
			}
		}
	}

	// Negotiate AEAD cipher: X-Wing PQ-E2EE (CLI) or ECDH P-256 AES-256-GCM (Browser)
	var aead cipher.AEAD
	var cryptoLabel string
	if accept.Cipher == "p256-aesgcm" {
		wantMAC := computeAuthMAC(authKey, "receiver", accept.P256Pub)
		if !hmac.Equal([]byte(accept.AuthMAC), []byte(wantMAC)) {
			return fmt.Errorf("security error: browser handshake MAC mismatch")
		}
		peerBytes, err := base64.StdEncoding.DecodeString(accept.P256Pub)
		if err != nil {
			return err
		}
		peerPub, err := ecdh.P256().NewPublicKey(peerBytes)
		if err != nil {
			return err
		}
		ss, err := skP256.ECDH(peerPub)
		if err != nil {
			return err
		}
		key, err := deriveP256SessionKey(ss, code)
		if err != nil {
			return err
		}
		blk, err := aes.NewCipher(key)
		if err != nil {
			return err
		}
		aead, err = cipher.NewGCM(blk)
		if err != nil {
			return err
		}
		cryptoLabel = "Browser P-256 AES-256-GCM E2EE"
	} else {
		wantMAC := computeAuthMAC(authKey, "receiver", accept.MLKEMCT+":"+accept.X25519Pub)
		if !hmac.Equal([]byte(accept.AuthMAC), []byte(wantMAC)) {
			return fmt.Errorf("security error: receiver handshake MAC mismatch")
		}
		ctPQ, err := base64.StdEncoding.DecodeString(accept.MLKEMCT)
		if err != nil {
			return err
		}
		ssPQ, err := dkPQ.Decapsulate(ctPQ)
		if err != nil {
			return fmt.Errorf("ML-KEM-768 decapsulate failed: %w", err)
		}
		peerXBytes, err := base64.StdEncoding.DecodeString(accept.X25519Pub)
		if err != nil {
			return err
		}
		peerX, err := ecdh.X25519().NewPublicKey(peerXBytes)
		if err != nil {
			return err
		}
		ssCl, err := skX.ECDH(peerX)
		if err != nil {
			return err
		}
		sessionKey, err := deriveXWingSessionKey(ssPQ, ssCl, code)
		if err != nil {
			return err
		}
		aead, err = chacha20poly1305.NewX(sessionKey)
		if err != nil {
			return err
		}
		cryptoLabel = "X-Wing PQ-E2EE"
	}

	transportBadge := "🔒 Blind Relay · " + cryptoLabel
	if directConn != nil {
		if lanOnly {
			transportBadge = "⚡ Offline LAN TCP · " + cryptoLabel
		} else {
			transportBadge = "⚡ Direct LAN TCP · " + cryptoLabel
		}
	}

	// Open data source (file, streaming tar.gz directory, or stdin pipe)
	var src io.Reader
	var srcCloser io.Closer
	var tarErrCh <-chan error
	var offset int64
	var streamHash hash.Hash

	if isStdin {
		src = os.Stdin
		streamHash = sha256.New()
	} else if isDir {
		rc, ech := streamDirAsTarGz(ctx, filePath)
		src = rc
		srcCloser = rc
		tarErrCh = ech
		streamHash = sha256.New()
	} else {
		f, err := os.Open(filePath)
		if err != nil {
			return err
		}
		srcCloser = f
		offset = accept.ResumeOffset
		if offset < 0 || offset > fileSize {
			offset = 0
		}
		if offset > 0 {
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				_ = f.Close()
				return err
			}
		}
		src = f
	}
	if srcCloser != nil {
		defer srcCloser.Close()
	}

	totalForBar := fileSize
	if totalForBar < 0 {
		totalForBar = 0
	}
	board := NewTransferBoard("P2P Send → "+fileName, transportBadge, 1, totalForBar)
	stream := board.AddStream(fileName, totalForBar)
	if offset > 0 {
		board.MarkResumed(stream, offset)
	}
	rl := newRateLimiter(bwLimit)

	var bw *bufio.Writer
	if directConn != nil {
		bw = bufio.NewWriterSize(directConn, 512*1024)
	}

	buf := make([]byte, p2pChunkSize)
	var chunkIdx uint64
	var sentBytes int64 = offset
	for {
		if ctx.Err() != nil {
			board.FinishStream(stream, ctx.Err())
			board.Close()
			return ctx.Err()
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if streamHash != nil {
				_, _ = streamHash.Write(buf[:n])
			}
			if rl != nil {
				if werr := rl.Wait(ctx, n); werr != nil {
					board.FinishStream(stream, werr)
					board.Close()
					return werr
				}
			}
			frame, err := makeEncryptedChunkFrame(aead, chunkIdx, sentBytes, buf[:n])
			if err != nil {
				board.FinishStream(stream, err)
				board.Close()
				return err
			}
			if directConn != nil {
				if err := writeTCPFrame(bw, frame); err != nil {
					board.FinishStream(stream, err)
					board.Close()
					return err
				}
			} else {
				if err := sendWS(websocket.BinaryMessage, frame); err != nil {
					board.FinishStream(stream, err)
					board.Close()
					return err
				}
			}
			chunkIdx++
			sentBytes += int64(n)
			board.AddProgress(stream, int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			board.FinishStream(stream, rerr)
			board.Close()
			return rerr
		}
	}
	if tarErrCh != nil {
		if terr := <-tarErrCh; terr != nil {
			board.FinishStream(stream, terr)
			board.Close()
			return terr
		}
	}

	// Send EOF frame (embed computed SHA-256 for streaming/folder/stdin sources)
	eofFrame := []byte{0x02}
	if streamHash != nil {
		eofFrame = append(eofFrame, streamHash.Sum(nil)...)
	} else if sumHex != "" {
		if rawSum, err := hex.DecodeString(sumHex); err == nil {
			eofFrame = append(eofFrame, rawSum...)
		}
	}
	if directConn != nil {
		_ = writeTCPFrame(bw, eofFrame)
		_ = bw.Flush()
		// Wait briefly for receiver done ACK over TCP (in --lan mode) or WS
		if lanOnly {
			_ = directConn.SetReadDeadline(time.Now().Add(15 * time.Second))
			_, _ = readTCPFrame(directConn)
		}
	} else {
		_ = sendWS(websocket.BinaryMessage, eofFrame)
	}

	if ws != nil {
		_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
		for {
			mt, msg, err := ws.ReadMessage()
			if err != nil {
				break
			}
			if mt == websocket.TextMessage && strings.Contains(string(msg), `"done"`) {
				break
			}
		}
	}

	board.FinishStream(stream, nil)
	board.Close()
	if globalJSON {
		return printJSON(map[string]any{"ok": true, "file": fileName, "bytes": sentBytes, "transport": transportBadge})
	}
	fmt.Printf("  %s Delivered %s (%s) · %s\n", cGreen("✓"), cBold(fileName), humanSize(sentBytes), cDim(transportBadge))
	return nil
}

// ── cmdReceive: Zero-Auth CLI/Browser Receiver, Auto-Extract & Offline LAN ───

func cmdReceive(ctx context.Context, args []string) error {
	relay := os.Getenv("POCKD_RELAY")
	if relay == "" {
		relay = defaultDropRelay
	}
	outPath := ""
	resume := true
	noLAN := false
	lanOnly := false
	keepRawArchive := false
	var code string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--relay", "-r":
			if i+1 < len(args) {
				i++
				relay = args[i]
			}
		case "-o", "--output":
			if i+1 < len(args) {
				i++
				outPath = args[i]
			}
		case "--no-resume":
			resume = false
		case "--no-lan":
			noLAN = true
		case "--lan":
			lanOnly = true
		case "--raw":
			keepRawArchive = true
		default:
			if !strings.HasPrefix(args[i], "-") && code == "" {
				code = args[i]
			}
		}
	}
	if code == "" {
		return fmt.Errorf("usage: pockd receive [--lan|--no-lan] [--relay url] [-o path] [--raw] [--no-resume] <code>")
	}

	roomID := deriveDropRoomID(code)
	authKey := deriveDropAuthKey(code)

	var ws *websocket.Conn
	var directConn net.Conn
	var hello p2pHelloMsg

	if lanOnly {
		if !globalQuiet && !globalJSON {
			fmt.Printf("  %s Listening on LAN for code %s (zero internet)...\n", cCyan("◌"), cBold(code))
		}
		addrs, err := discoverLANPeer(ctx, roomID)
		if err != nil {
			return fmt.Errorf("LAN discovery failed: %w", err)
		}
		for _, a := range addrs {
			if c, err := net.DialTimeout("tcp", a, 2*time.Second); err == nil {
				directConn = c
				defer directConn.Close()
				break
			}
		}
		if directConn == nil {
			return fmt.Errorf("found LAN peer %v but could not connect via TCP", addrs)
		}
		hRaw, err := readTCPFrame(directConn)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(hRaw, &hello); err != nil {
			return err
		}
	} else {
		wsURL := relayWSURL(relay, roomID, "receiver")
		dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
		cws, resp, err := dialer.DialContext(ctx, wsURL, http.Header{"User-Agent": []string{"pockd/" + Version}})
		if err != nil {
			status := ""
			if resp != nil {
				status = fmt.Sprintf(" (HTTP %d)", resp.StatusCode)
			}
			return fmt.Errorf("connect relay %s%s: %w", relay, status, err)
		}
		ws = cws
		defer ws.Close()
		if !globalQuiet && !globalJSON {
			fmt.Printf("  %s Looking for sender with code %s...\n", cCyan("◌"), cBold(code))
		}
		_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello_req"}`))
		for {
			mt, msg, err := ws.ReadMessage()
			if err != nil {
				return fmt.Errorf("failed waiting for sender: %w", err)
			}
			if mt != websocket.TextMessage {
				continue
			}
			var probe struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(msg, &probe) != nil || probe.Type != "hello" {
				continue
			}
			if err := json.Unmarshal(msg, &hello); err != nil {
				return err
			}
			break
		}
	}

	// Verify sender HMAC (supports both CLI multi-key hello and Browser P-256 hello)
	wantMACv2 := computeAuthMAC(authKey, "sender", hello.MLKEMEncap+":"+hello.X25519Pub+":"+hello.P256Pub+":"+hello.FileSHA256)
	wantMACv1 := computeAuthMAC(authKey, "sender", hello.MLKEMEncap+":"+hello.X25519Pub+":"+hello.FileSHA256)
	wantMACBrowser := computeAuthMAC(authKey, "sender", hello.P256Pub+":"+hello.FileSHA256)
	if !hmac.Equal([]byte(hello.AuthMAC), []byte(wantMACv2)) &&
		!hmac.Equal([]byte(hello.AuthMAC), []byte(wantMACv1)) &&
		!hmac.Equal([]byte(hello.AuthMAC), []byte(wantMACBrowser)) {
		return fmt.Errorf("security error: sender code verification failed")
	}

	// Choose X-Wing PQ-E2EE when sender provides ML-KEM-768, else P-256 AES-256-GCM (Browser sender)
	var aead cipher.AEAD
	var accept p2pAcceptMsg
	var cryptoLabel string
	accept.Type = "accept"

	if hello.MLKEMEncap != "" && hello.X25519Pub != "" {
		ekBytes, err := base64.StdEncoding.DecodeString(hello.MLKEMEncap)
		if err != nil {
			return err
		}
		ek, err := mlkem.NewEncapsulationKey768(ekBytes)
		if err != nil {
			return fmt.Errorf("invalid ML-KEM-768 key: %w", err)
		}
		ssPQ, ctPQ := ek.Encapsulate()
		skX, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		peerXBytes, err := base64.StdEncoding.DecodeString(hello.X25519Pub)
		if err != nil {
			return err
		}
		peerX, err := ecdh.X25519().NewPublicKey(peerXBytes)
		if err != nil {
			return err
		}
		ssCl, err := skX.ECDH(peerX)
		if err != nil {
			return err
		}
		sessionKey, err := deriveXWingSessionKey(ssPQ, ssCl, code)
		if err != nil {
			return err
		}
		aead, err = chacha20poly1305.NewX(sessionKey)
		if err != nil {
			return err
		}
		ctB64 := base64.StdEncoding.EncodeToString(ctPQ)
		pkB64 := base64.StdEncoding.EncodeToString(skX.PublicKey().Bytes())
		accept.Cipher = "xwing-xchacha20"
		accept.MLKEMCT = ctB64
		accept.X25519Pub = pkB64
		accept.AuthMAC = computeAuthMAC(authKey, "receiver", ctB64+":"+pkB64)
		cryptoLabel = "X-Wing PQ-E2EE"
	} else if hello.P256Pub != "" {
		skP, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		peerBytes, err := base64.StdEncoding.DecodeString(hello.P256Pub)
		if err != nil {
			return err
		}
		peerPub, err := ecdh.P256().NewPublicKey(peerBytes)
		if err != nil {
			return err
		}
		ss, err := skP.ECDH(peerPub)
		if err != nil {
			return err
		}
		key, err := deriveP256SessionKey(ss, code)
		if err != nil {
			return err
		}
		blk, err := aes.NewCipher(key)
		if err != nil {
			return err
		}
		aead, err = cipher.NewGCM(blk)
		if err != nil {
			return err
		}
		pB64 := base64.StdEncoding.EncodeToString(skP.PublicKey().Bytes())
		accept.Cipher = "p256-aesgcm"
		accept.P256Pub = pB64
		accept.AuthMAC = computeAuthMAC(authKey, "receiver", pB64)
		cryptoLabel = "Browser P-256 AES-256-GCM E2EE"
	} else {
		return fmt.Errorf("sender did not advertise a supported key exchange")
	}

	dest := filepath.Base(hello.FileName)
	if outPath != "" {
		dest = outPath
		if st, err := os.Stat(dest); err == nil && st.IsDir() {
			dest = filepath.Join(dest, filepath.Base(hello.FileName))
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	partPath := dest + ".pockpart"
	var resumeOffset int64
	if resume && !hello.Streaming && hello.FileSize > 0 {
		if st, err := os.Stat(partPath); err == nil && st.Size() > 0 && st.Size() < hello.FileSize {
			resumeOffset = st.Size()
		}
	}
	accept.ResumeOffset = resumeOffset

	if !lanOnly && !noLAN && directConn == nil {
		for _, addr := range hello.LANAddrs {
			if c, err := net.DialTimeout("tcp", addr, 450*time.Millisecond); err == nil {
				directConn = c
				defer directConn.Close()
				break
			}
		}
	}
	accept.UseDirectLAN = directConn != nil

	transportBadge := "🔒 Blind Relay · " + cryptoLabel
	if directConn != nil {
		if lanOnly {
			transportBadge = "⚡ Offline LAN TCP · " + cryptoLabel
		} else {
			transportBadge = "⚡ Direct LAN TCP · " + cryptoLabel
		}
	}

	accBytes, _ := json.Marshal(accept)
	if lanOnly {
		if err := writeTCPFrame(directConn, accBytes); err != nil {
			return err
		}
	} else {
		if err := ws.WriteMessage(websocket.TextMessage, accBytes); err != nil {
			return err
		}
	}

	var f *os.File
	var err error
	if resumeOffset > 0 {
		f, err = os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND, 0o644)
	} else {
		f, err = os.Create(partPath)
	}
	if err != nil {
		return err
	}

	totalBar := hello.FileSize
	if totalBar < 0 {
		totalBar = 0
	}
	board := NewTransferBoard("P2P Receive ← "+hello.FileName, transportBadge, 1, totalBar)
	stream := board.AddStream(hello.FileName, totalBar)
	if resumeOffset > 0 {
		board.MarkResumed(stream, resumeOffset)
	}

	var br *bufio.Reader
	if directConn != nil {
		br = bufio.NewReaderSize(directConn, 512*1024)
	}

	var received int64 = resumeOffset
	var recvErr error
	var eofSHA []byte
	for {
		var frame []byte
		if directConn != nil {
			frame, recvErr = readTCPFrame(br)
		} else {
			var mt int
			mt, frame, recvErr = ws.ReadMessage()
			if recvErr == nil && mt != websocket.BinaryMessage {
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
		if kind == 0x02 {
			eofSHA = payload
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
	_ = f.Close()

	if recvErr != nil {
		board.FinishStream(stream, recvErr)
		board.Close()
		return recvErr
	}

	gotSHA, err := fileSHA256(partPath)
	if err != nil {
		board.FinishStream(stream, err)
		board.Close()
		return err
	}
	wantSHA := hello.FileSHA256
	if wantSHA == "" && len(eofSHA) == 32 {
		wantSHA = hex.EncodeToString(eofSHA)
	}
	if wantSHA != "" && gotSHA != wantSHA {
		board.FinishStream(stream, fmt.Errorf("SHA-256 mismatch"))
		board.Close()
		return fmt.Errorf("SHA-256 verification failed (expected %s, got %s)", wantSHA[:12], gotSHA[:12])
	}

	finalDest := dest
	extractedCount := 0
	if hello.IsArchive && !keepRawArchive {
		extractDir := filepath.Dir(dest)
		if outPath != "" {
			if st, err := os.Stat(outPath); err == nil && st.IsDir() {
				extractDir = outPath
			}
		}
		cnt, xerr := extractTarGzSafe(partPath, extractDir)
		_ = os.Remove(partPath)
		if xerr != nil {
			board.FinishStream(stream, xerr)
			board.Close()
			return xerr
		}
		extractedCount = cnt
		finalDest = filepath.Join(extractDir, strings.TrimSuffix(filepath.Base(hello.FileName), ".tar.gz"))
	} else {
		if err := os.Rename(partPath, dest); err != nil {
			board.FinishStream(stream, err)
			board.Close()
			return err
		}
	}

	if lanOnly && directConn != nil {
		_ = writeTCPFrame(directConn, []byte(`{"type":"done"}`))
	} else if ws != nil {
		_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"done"}`))
	}
	board.FinishStream(stream, nil)
	board.Close()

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
	// Inverted high-contrast black-on-white block for dark terminals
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
