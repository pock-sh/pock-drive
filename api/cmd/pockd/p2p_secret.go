package main

import (
	"bufio"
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
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/term"
)

// ── Zero-Knowledge P2P Secret & Key Sharing (One-Shot + Live Sync) ───────────
//
// Frame 0x05 (Encrypted Secret Payload):
//   [0x05][8B big-endian rev][nonce][AEAD ciphertext+tag]
//   AAD = frame[0:9] (1B tag + 8B rev)
//   Plaintext = JSON(p2pSecretPayload)
//
// Uses X-Wing (ML-KEM-768 + X25519) + XChaCha20-Poly1305 for CLI<->CLI,
// and P-256 ECDH + HKDF-SHA256 + AES-256-GCM for CLI<->Browser (/drop/<code>?secret=1).

type p2pSecretPayload struct {
	Rev       uint64 `json:"rev"`
	Name      string `json:"name"`
	Text      string `json:"text"`
	SHA256    string `json:"sha256"`
	UpdatedAt string `json:"updated_at"`
	Sender    string `json:"sender,omitempty"`
	Burn      bool   `json:"burn,omitempty"`
}

func makeSecretFrame(aead cipher.AEAD, payload p2pSecretPayload) ([]byte, error) {
	if payload.SHA256 == "" {
		sum := sha256.Sum256([]byte(payload.Text))
		payload.SHA256 = hex.EncodeToString(sum[:])
	}
	if payload.UpdatedAt == "" {
		payload.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	defer clear(plain)

	ns := aead.NonceSize()
	nonce := make([]byte, ns)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	var aad [9]byte
	aad[0] = 0x05
	binary.BigEndian.PutUint64(aad[1:9], payload.Rev)
	ct := aead.Seal(nil, nonce, plain, aad[:])

	frame := make([]byte, 9+ns+len(ct))
	copy(frame[0:9], aad[:])
	copy(frame[9:9+ns], nonce)
	copy(frame[9+ns:], ct)
	return frame, nil
}

func openSecretFrame(aead cipher.AEAD, frame []byte) (p2pSecretPayload, error) {
	ns := aead.NonceSize()
	if len(frame) < 9+ns || frame[0] != 0x05 {
		return p2pSecretPayload{}, fmt.Errorf("invalid secret frame")
	}
	aad := frame[0:9]
	rev := binary.BigEndian.Uint64(aad[1:9])
	nonce := frame[9 : 9+ns]
	ct := frame[9+ns:]
	plain, err := aead.Open(nil, nonce, ct, aad)
	if err != nil {
		return p2pSecretPayload{}, err
	}
	defer clear(plain)

	var p p2pSecretPayload
	if err := json.Unmarshal(plain, &p); err != nil {
		return p2pSecretPayload{}, err
	}
	if p.Rev == 0 {
		p.Rev = rev
	}
	if p.SHA256 != "" {
		sum := sha256.Sum256([]byte(p.Text))
		if hex.EncodeToString(sum[:]) != p.SHA256 {
			return p2pSecretPayload{}, fmt.Errorf("secret payload SHA-256 verification failed")
		}
	}
	return p, nil
}

// parseEnvEntries extracts KEY=VALUE pairs from a .env-style secret for masked summaries & --env export.
type envEntry struct {
	Key   string
	Value string
}

func parseEnvEntries(text string) []envEntry {
	var out []envEntry
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		validKey := true
		for i, r := range k {
			if !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9' && i > 0) || r == '_') {
				validKey = false
				break
			}
		}
		if !validKey {
			continue
		}
		v := strings.TrimSpace(line[eq+1:])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		out = append(out, envEntry{Key: k, Value: v})
	}
	return out
}

func formatShellExports(text string) (string, int) {
	entries := parseEnvEntries(text)
	if len(entries) == 0 {
		return "", 0
	}
	var sb strings.Builder
	for _, e := range entries {
		quoted := "'" + strings.ReplaceAll(e.Value, "'", `'\''`) + "'"
		fmt.Fprintf(&sb, "export %s=%s\n", e.Key, quoted)
	}
	return sb.String(), len(entries)
}

func writeSecretAtomic0600(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.pocksec.%d.tmp", dest, time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

func copySecretToClipboard(text string) error {
	emitOSC52Clipboard(text)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "linux":
		if p, err := exec.LookPath("wl-copy"); err == nil {
			cmd = exec.Command(p)
		} else if p, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.Command(p, "-selection", "clipboard")
		} else if p, err := exec.LookPath("xsel"); err == nil {
			cmd = exec.Command(p, "--clipboard", "--input")
		}
	case "windows":
		cmd = exec.Command("clip")
	}
	if cmd == nil {
		return nil // OSC 52 already emitted
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func maskedSummary(name, text string) string {
	entries := parseEnvEntries(text)
	lines := strings.Count(text, "\n") + 1
	if len(entries) > 0 {
		names := make([]string, 0, minInt(4, len(entries)))
		for i := 0; i < len(entries) && i < 4; i++ {
			names = append(names, entries[i].Key)
		}
		more := ""
		if len(entries) > 4 {
			more = fmt.Sprintf(" +%d more", len(entries)-4)
		}
		return fmt.Sprintf("%d keys (%s%s) · %s", len(entries), strings.Join(names, ", "), more, humanSize(int64(len(text))))
	}
	if strings.Contains(text, "PRIVATE KEY") {
		return fmt.Sprintf("private key (%d lines · %s)", lines, humanSize(int64(len(text))))
	}
	return fmt.Sprintf("%d lines · %s", lines, humanSize(int64(len(text))))
}

// ── CLI Dispatch: `pockd secret <send|recv|live>` ────────────────────────────

func cmdSecret(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return cmdSecretSend(ctx, nil)
	}
	sub := strings.ToLower(args[0])
	switch sub {
	case "send", "share", "push":
		return cmdSecretSend(ctx, args[1:])
	case "live", "watch":
		return cmdSecretSend(ctx, append([]string{"--live"}, args[1:]...))
	case "recv", "receive", "get", "pull":
		return cmdSecretRecv(ctx, args[1:])
	case "help", "-h", "--help":
		printCommandHelp("secret")
		return nil
	default:
		// Shorthand: `pockd secret .env` or `pockd secret --live .env`
		return cmdSecretSend(ctx, args)
	}
}

type p2pSecretSendOpts struct {
	FilePath     string
	InlineText   string
	Name         string
	Code         string
	Relay        string
	Live         bool
	KeepOpen     bool
	ShowQR       bool
	TTL          time.Duration
	RetryBase    time.Duration
	Dialer       *websocket.Dialer
	OnPeerUpdate func(p2pSecretPayload) // hook for bidirectional live updates & tests
	OnDelivered  func(rev uint64)
}

type p2pSecretRecvOpts struct {
	Code         string
	Relay        string
	OutPath      string
	EnvExport    bool
	CopyClip     bool
	RawPrint     bool
	Reveal       bool
	Live         bool // force staying attached if server supports live
	RetryBase    time.Duration
	Dialer       *websocket.Dialer
	OnPayload    func(p2pSecretPayload) // hook for tests
	SendUpdates  <-chan string          // optional outbound live edits (bidirectional)
}

func cmdSecretSend(ctx context.Context, args []string) error {
	opts := p2pSecretSendOpts{
		Relay:  os.Getenv("POCKD_RELAY"),
		ShowQR: true,
	}
	if opts.Relay == "" {
		opts.Relay = defaultDropRelay
	}
	forceText := false
	var positional string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--live", "-l", "--watch":
			opts.Live = true
			opts.KeepOpen = true
		case "--keep-open", "-k":
			opts.KeepOpen = true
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
				opts.Name = args[i]
			}
		case "--text", "-t":
			if i+1 < len(args) {
				i++
				opts.InlineText = args[i]
				forceText = true
			}
		case "--ttl":
			if i+1 < len(args) {
				i++
				if d, err := time.ParseDuration(args[i]); err == nil && d > 0 {
					opts.TTL = d
				}
			}
		case "--no-qr":
			opts.ShowQR = false
		case "--qr":
			opts.ShowQR = true
		default:
			if (!strings.HasPrefix(args[i], "-") || args[i] == "-") && positional == "" {
				positional = args[i]
			}
		}
	}

	if !forceText {
		if positional == "-" {
			raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
			if err != nil {
				return err
			}
			opts.InlineText = string(raw)
			clear(raw)
			if opts.Name == "" {
				opts.Name = "secret.txt"
			}
		} else if positional != "" {
			if st, err := os.Stat(positional); err == nil && !st.IsDir() {
				opts.FilePath = positional
				if opts.Name == "" {
					opts.Name = filepath.Base(positional)
				}
			} else {
				// Treat as inline secret string (e.g. `pockd secret send "sk-live-..."`)
				opts.InlineText = positional
				if opts.Name == "" {
					opts.Name = "secret.txt"
				}
			}
		} else if !isTTY(os.Stdin) {
			raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
			if err != nil {
				return err
			}
			opts.InlineText = string(raw)
			clear(raw)
			if opts.Name == "" {
				opts.Name = "secret.txt"
			}
		} else if !opts.Live {
			// Interactive masked prompt (never hits shell history!)
			fmt.Fprintf(os.Stderr, "  %s Enter secret (input hidden, Enter to submit): ", cCyan("🔒"))
			raw, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return err
			}
			opts.InlineText = string(raw)
			clear(raw)
			if strings.TrimSpace(opts.InlineText) == "" {
				return fmt.Errorf("empty secret aborted")
			}
			if opts.Name == "" {
				opts.Name = "secret.txt"
			}
		} else {
			if opts.Name == "" {
				opts.Name = "live-secret.env"
			}
		}
	}
	if opts.Name == "" {
		opts.Name = "secret.txt"
	}
	return runSecretSend(ctx, opts)
}

func runSecretSend(ctx context.Context, opts p2pSecretSendOpts) error {
	if opts.Code == "" {
		opts.Code = generateDropCode()
	}
	if opts.Relay == "" {
		opts.Relay = defaultDropRelay
	}
	if opts.TTL <= 0 {
		if opts.Live {
			opts.TTL = time.Hour
		} else {
			opts.TTL = 10 * time.Minute
		}
	}
	if opts.Live {
		opts.KeepOpen = true
	}
	dialer := opts.Dialer
	if dialer == nil {
		dialer = &websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	}

	ctx, cancelTTL := context.WithTimeout(ctx, opts.TTL)
	defer cancelTTL()

	var curMu sync.Mutex
	curText := opts.InlineText
	var curRev uint64 = 1
	var curSHA string

	readSource := func() (string, string, error) {
		if opts.FilePath != "" {
			b, err := os.ReadFile(opts.FilePath)
			if err != nil {
				return "", "", err
			}
			sum := sha256.Sum256(b)
			s := string(b)
			clear(b)
			return s, hex.EncodeToString(sum[:]), nil
		}
		curMu.Lock()
		t := curText
		curMu.Unlock()
		sum := sha256.Sum256([]byte(t))
		return t, hex.EncodeToString(sum[:]), nil
	}

	if opts.FilePath != "" || curText != "" {
		txt, shaHex, err := readSource()
		if err != nil {
			return err
		}
		curText = txt
		curSHA = shaHex
	} else {
		sum := sha256.Sum256(nil)
		curSHA = hex.EncodeToString(sum[:])
	}

	roomID := deriveDropRoomID(opts.Code)
	authKey := deriveDropAuthKey(opts.Code)
	browserURL := strings.TrimRight(opts.Relay, "/") + "/drop/" + opts.Code + "?secret=1"
	pockdURI := "pockd://secret/" + opts.Code
	if opts.Relay != defaultDropRelay {
		pockdURI += "?relay=" + url.QueryEscape(opts.Relay)
	}

	if globalJSON {
		_ = printJSON(map[string]any{
			"event": "waiting", "mode": "secret", "live": opts.Live,
			"code": opts.Code, "name": opts.Name, "ttl_seconds": int64(opts.TTL.Seconds()),
			"burn": !opts.KeepOpen && !opts.Live, "browser_url": browserURL, "uri": pockdURI,
		})
	} else {
		modeTag := cYellow("[burn-after-read]")
		if opts.Live {
			modeTag = cCyan("[LIVE E2EE sync]")
		} else if opts.KeepOpen {
			modeTag = cGreen("[keep-open]")
		}
		fmt.Printf("\n  %s Ready to share secret %s %s  %s\n", cGreen("🔒"), cBold(opts.Name), modeTag, cDim("TTL "+opts.TTL.String()))
		if curText != "" {
			fmt.Printf("  %s Payload:    %s (zero-disk RAM only)\n", cDim("│"), cDim(maskedSummary(opts.Name, curText)))
		}
		fmt.Printf("  %s Encryption: %s\n", cDim("│"), cCyan("X-Wing PQ-E2EE (CLI) · P-256 AES-256-GCM (Browser)"))
		relayHint := ""
		if opts.Relay != defaultDropRelay {
			relayHint = " --relay " + opts.Relay
		}
		fmt.Printf("  %s Terminal:   %s\n", cDim("│"), cBold(cGreen("pockd secret recv "+opts.Code+relayHint)))
		fmt.Printf("  %s Env eval:   %s\n", cDim("│"), cDim(`eval "$(pockd secret recv `+opts.Code+relayHint+` --env)"`))
		if strings.Contains(opts.Relay, "drive.pock.sh") {
			fmt.Printf("  %s Browser:    %s\n", cDim("│"), osc8Link(browserURL, cCyan(browserURL)))
			if opts.ShowQR && !globalQuiet && isTTY(os.Stdout) {
				if qrStr := renderCompactQR(browserURL); qrStr != "" {
					fmt.Printf("  %s Scan with phone:\n%s\n", cDim("│"), qrStr)
				}
			} else {
				fmt.Println()
			}
		}
		if opts.Live && opts.FilePath != "" {
			fmt.Printf("  %s Watching %s for live edits (Ctrl+C to wipe & close)...\n", cCyan("●"), cBold(opts.FilePath))
		} else if opts.Live {
			fmt.Printf("  %s Live scratchpad active — type lines & press Enter to push updates (Ctrl+C to wipe & close)...\n", cCyan("●"))
		} else {
			fmt.Printf("  %s Waiting for receiver (auto-expires in %s · Ctrl+C to wipe & cancel)...\n", cDim("⏳"), opts.TTL)
		}
	}

	// Optional interactive stdin live scratchpad (when --live without a file)
	liveInputCh := make(chan string, 16)
	if opts.Live && opts.FilePath == "" && isTTY(os.Stdin) {
		go func() {
			sc := bufio.NewScanner(os.Stdin)
			sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
			for sc.Scan() {
				line := sc.Text()
				select {
				case liveInputCh <- line:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	attempts := 0
	for {
		if ctx.Err() != nil {
			if ctx.Err() == context.DeadlineExceeded && !globalQuiet && !globalJSON {
				fmt.Printf("  %s Secret expired after %s — RAM wiped.\n", cYellow("⏱"), opts.TTL)
			}
			return ctx.Err()
		}
		if attempts > 60 {
			return fmt.Errorf("exceeded max reconnect attempts")
		}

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

		ekB64 := base64.StdEncoding.EncodeToString(ekPQBytes)
		pkB64 := base64.StdEncoding.EncodeToString(pkXBytes)
		p256B64 := base64.StdEncoding.EncodeToString(pkP256Bytes)

		curMu.Lock()
		snapLen := int64(len(curText))
		snapSHA := curSHA
		curMu.Unlock()

		hello := p2pHelloMsg{
			Type:          "hello",
			FileName:      opts.Name,
			FileSize:      snapLen,
			FileSHA256:    snapSHA,
			MimeType:      "text/plain; charset=utf-8",
			Secret:        true,
			LiveSecret:    opts.Live,
			BurnAfterRead: !opts.KeepOpen && !opts.Live,
			TTLSeconds:    int64(opts.TTL.Seconds()),
			KeepOpen:      opts.KeepOpen,
			MLKEMEncap:    ekB64,
			X25519Pub:     pkB64,
			P256Pub:       p256B64,
			AuthMAC:       computeAuthMAC(authKey, "sender", ekB64+":"+pkB64+":"+p256B64+":"+snapSHA),
		}
		helloBytes, _ := json.Marshal(hello)

		wsURL := relayWSURLWithOpts(opts.Relay, roomID, "sender", opts.KeepOpen)
		attemptStart := time.Now()
		ws, _, err := dialer.DialContext(ctx, wsURL, http.Header{"User-Agent": []string{"pockd/" + Version}})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			attempts++
			if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
				return berr
			}
			continue
		}
		stopWatcher := closeOnCancel(ctx, ws)
		var wsMu sync.Mutex
		sendWS := func(mt int, data []byte) error {
			wsMu.Lock()
			defer wsMu.Unlock()
			_ = ws.SetWriteDeadline(time.Now().Add(20 * time.Second))
			return ws.WriteMessage(mt, data)
		}
		cleanup := func() {
			stopWatcher()
			_ = ws.Close()
		}

		_ = sendWS(websocket.TextMessage, helloBytes)

		// Wait for receiver accept
		var accept p2pAcceptMsg
		var waitErr error
		rejected := false
		for {
			mt, raw, rerr := ws.ReadMessage()
			if rerr != nil {
				waitErr = rerr
				break
			}
			if mt != websocket.TextMessage {
				continue
			}
			var probe struct{ Type string `json:"type"` }
			if json.Unmarshal(raw, &probe) != nil {
				continue
			}
			switch probe.Type {
			case "peer_joined", "hello_req":
				_ = sendWS(websocket.TextMessage, helloBytes)
			case "reject":
				rejected = true
			case "accept":
				if jerr := json.Unmarshal(raw, &accept); jerr != nil {
					waitErr = jerr
				}
				goto gotSecretAccept
			}
			if rejected {
				break
			}
		}
	gotSecretAccept:
		if rejected {
			cleanup()
			if opts.KeepOpen {
				continue
			}
			return errTransferDeclined
		}
		if waitErr != nil {
			cleanup()
			if ctx.Err() != nil {
				return ctx.Err()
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

		// Negotiate AEAD cipher (X-Wing PQ-E2EE for CLI, P-256 AES-256-GCM for Browser)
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
				hsErr = err
			} else if peerXBytes, err := base64.StdEncoding.DecodeString(accept.X25519Pub); err != nil {
				hsErr = err
			} else if peerX, err := ecdh.X25519().NewPublicKey(peerXBytes); err != nil {
				hsErr = err
			} else if ssCl, err := skX.ECDH(peerX); err != nil {
				hsErr = err
			} else if key, err := deriveXWingSessionKey(ssPQ, ssCl, opts.Code); err != nil {
				hsErr = err
			} else {
				aead, hsErr = chacha20poly1305.NewX(key)
				cryptoLabel = "X-Wing PQ-E2EE"
			}
		}
		if hsErr != nil {
			cleanup()
			return hsErr
		}

		// Push initial encrypted secret snapshot
		pushSnapshot := func(txt, shaHex string, rev uint64) error {
			frame, ferr := makeSecretFrame(aead, p2pSecretPayload{
				Rev:    rev,
				Name:   opts.Name,
				Text:   txt,
				SHA256: shaHex,
				Sender: "cli",
				Burn:   !opts.KeepOpen && !opts.Live,
			})
			if ferr != nil {
				return ferr
			}
			return sendWS(websocket.BinaryMessage, frame)
		}

		if opts.FilePath != "" {
			if txt, shaHex, err := readSource(); err == nil {
				curMu.Lock()
				if shaHex != curSHA {
					curRev++
					curText = txt
					curSHA = shaHex
				}
				curMu.Unlock()
			}
		}

		curMu.Lock()
		initText, initSHA, initRev := curText, curSHA, curRev
		curMu.Unlock()

		if err := pushSnapshot(initText, initSHA, initRev); err != nil {
			cleanup()
			continue
		}
		if opts.OnDelivered != nil {
			opts.OnDelivered(initRev)
		}

		if !opts.Live {
			// One-shot burn-after-read: wait for receiver "done" ACK
			gotDone := false
			_ = ws.SetReadDeadline(time.Now().Add(30 * time.Second))
			for {
				mt, raw, rerr := ws.ReadMessage()
				if rerr != nil {
					break
				}
				if mt == websocket.TextMessage && strings.Contains(string(raw), `"done"`) {
					gotDone = true
					break
				}
			}
			if ctx.Err() != nil {
				cleanup()
				return ctx.Err()
			}
			if !opts.KeepOpen {
				_ = sendWS(websocket.TextMessage, []byte(`{"type":"close_room"}`))
				cleanup()
				if globalJSON {
					return printJSON(map[string]any{"ok": gotDone, "burned": true, "rev": initRev, "crypto": cryptoLabel})
				}
				if gotDone {
					fmt.Printf("  %s Delivered %s (%s) · burned room & wiped RAM · %s\n", cGreen("✓"), cBold(opts.Name), maskedSummary(opts.Name, initText), cDim(cryptoLabel))
				} else {
					fmt.Printf("  %s Peer closed before ACK (%s) · burned room & wiped RAM\n", cYellow("!"), cBold(opts.Name))
				}
				return nil
			}
			cleanup()
			if !globalQuiet && !globalJSON {
				if gotDone {
					fmt.Printf("  %s Delivered %s · room staying open (--keep-open) · %s\n", cGreen("✓"), cBold(opts.Name), cDim(cryptoLabel))
				} else {
					fmt.Printf("  %s Peer disconnected — room staying open (--keep-open)\n", cDim("↻"))
				}
			}
			attempts = 0
			continue
		}

		// ── LIVE E2EE SECRET SESSION ────────────────────────────────────────
		if !globalQuiet && !globalJSON {
			fmt.Printf("  %s Peer connected (%s) · pushed rev #%d (%s)\n", cGreen("●"), cCyan(cryptoLabel), initRev, maskedSummary(opts.Name, initText))
		}

		sessCtx, cancelSess := context.WithCancel(ctx)
		// Keepalive ping every 25s
		go func() {
			tk := time.NewTicker(25 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-sessCtx.Done():
					return
				case <-tk.C:
					_ = sendWS(websocket.PingMessage, nil)
				}
			}
		}()

		// File watcher or interactive stdin pusher
		go func() {
			if opts.FilePath != "" {
				tk := time.NewTicker(300 * time.Millisecond)
				defer tk.Stop()
				for {
					select {
					case <-sessCtx.Done():
						return
					case <-tk.C:
						txt, shaHex, err := readSource()
						if err != nil {
							continue
						}
						curMu.Lock()
						changed := shaHex != curSHA
						var nextRev uint64
						if changed {
							curRev++
							curText = txt
							curSHA = shaHex
							nextRev = curRev
						}
						curMu.Unlock()
						if changed {
							if err := pushSnapshot(txt, shaHex, nextRev); err != nil {
								cancelSess()
								return
							}
							if opts.OnDelivered != nil {
								opts.OnDelivered(nextRev)
							}
							if !globalQuiet && !globalJSON {
								fmt.Printf("  %s Pushed live rev #%d (%s · %s)\n", cCyan("↑"), nextRev, maskedSummary(opts.Name, txt), time.Now().Format("15:04:05"))
							}
						}
					}
				}
			} else {
				for {
					select {
					case <-sessCtx.Done():
						return
					case line := <-liveInputCh:
						curMu.Lock()
						if curText == "" {
							curText = line
						} else {
							curText = curText + "\n" + line
						}
						sum := sha256.Sum256([]byte(curText))
						curSHA = hex.EncodeToString(sum[:])
						curRev++
						txt, shaHex, nextRev := curText, curSHA, curRev
						curMu.Unlock()
						if err := pushSnapshot(txt, shaHex, nextRev); err != nil {
							cancelSess()
							return
						}
						if opts.OnDelivered != nil {
							opts.OnDelivered(nextRev)
						}
						if !globalQuiet && !globalJSON {
							fmt.Printf("  %s Pushed live rev #%d (%s)\n", cCyan("↑"), nextRev, maskedSummary(opts.Name, txt))
						}
					}
				}
			}
		}()

		// Read loop: handle peer disconnect, fresh hello_req, OR bidirectional live updates from browser/peer!
		for {
			_ = ws.SetReadDeadline(time.Now().Add(5 * time.Minute))
			mt, raw, rerr := ws.ReadMessage()
			if rerr != nil {
				break
			}
			if mt == websocket.BinaryMessage && len(raw) > 0 && raw[0] == 0x05 {
				incoming, oerr := openSecretFrame(aead, raw)
				if oerr != nil {
					continue
				}
				curMu.Lock()
				if incoming.Rev > curRev {
					curRev = incoming.Rev
				} else {
					curRev++
					incoming.Rev = curRev
				}
				curText = incoming.Text
				curSHA = incoming.SHA256
				curMu.Unlock()
				if opts.FilePath != "" {
					_ = writeSecretAtomic0600(opts.FilePath, []byte(incoming.Text))
				}
				if opts.OnPeerUpdate != nil {
					opts.OnPeerUpdate(incoming)
				}
				if !globalQuiet && !globalJSON {
					fmt.Printf("  %s Received live peer update rev #%d (%s)\n", cGreen("↓"), incoming.Rev, maskedSummary(opts.Name, incoming.Text))
				}
				continue
			}
			if mt == websocket.TextMessage {
				var probe struct{ Type string `json:"type"` }
				if json.Unmarshal(raw, &probe) == nil {
					if probe.Type == "done" || probe.Type == "peer_disconnected" || probe.Type == "hello_req" || probe.Type == "peer_joined" {
						break
					}
				}
			}
		}

		cancelSess()
		cleanup()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !globalQuiet && !globalJSON {
			fmt.Printf("  %s Peer detached — room staying open (%s), waiting for next viewer...\n", cDim("↻"), opts.Code)
		}
		attempts = 0
	}
}

func cmdSecretRecv(ctx context.Context, args []string) error {
	opts := p2pSecretRecvOpts{
		Relay: os.Getenv("POCKD_RELAY"),
	}
	if opts.Relay == "" {
		opts.Relay = defaultDropRelay
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-o", "--out":
			if i+1 < len(args) {
				i++
				opts.OutPath = args[i]
			}
		case "--env":
			opts.EnvExport = true
		case "--clip", "-c":
			opts.CopyClip = true
		case "--raw", "--print":
			opts.RawPrint = true
		case "--reveal":
			opts.Reveal = true
		case "--live", "-l":
			opts.Live = true
		case "--relay", "-r":
			if i+1 < len(args) {
				i++
				opts.Relay = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") && opts.Code == "" {
				opts.Code = args[i]
			}
		}
	}
	if opts.Code == "" {
		return fmt.Errorf("usage: pockd secret recv [-o file] [--env] [--clip] [--raw] [--reveal] [--relay url] <code>")
	}
	return runSecretRecv(ctx, opts)
}

func runSecretRecv(ctx context.Context, opts p2pSecretRecvOpts) error {
	if opts.Relay == "" {
		opts.Relay = defaultDropRelay
	}
	dialer := opts.Dialer
	if dialer == nil {
		dialer = &websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	}
	roomID := deriveDropRoomID(opts.Code)
	authKey := deriveDropAuthKey(opts.Code)
	quietStatus := globalQuiet || globalJSON || opts.RawPrint || opts.EnvExport

	attempts := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempts > 40 {
			return fmt.Errorf("exceeded max reconnect attempts waiting for secret")
		}

		wsURL := relayWSURL(opts.Relay, roomID, "receiver")
		ws, _, err := dialer.DialContext(ctx, wsURL, http.Header{"User-Agent": []string{"pockd/" + Version}})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			attempts++
			if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
				return berr
			}
			continue
		}
		stopWatcher := closeOnCancel(ctx, ws)
		cleanup := func() {
			stopWatcher()
			_ = ws.Close()
		}

		if attempts == 0 && !quietStatus {
			fmt.Fprintf(os.Stderr, "  %s Connecting to E2EE secret room %s...\n", cCyan("◌"), cBold(opts.Code))
		}
		_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello_req"}`))

		var hello p2pHelloMsg
		var waitErr error
		for {
			mt, raw, rerr := ws.ReadMessage()
			if rerr != nil {
				waitErr = rerr
				break
			}
			if mt != websocket.TextMessage {
				continue
			}
			var probe struct{ Type string `json:"type"` }
			if json.Unmarshal(raw, &probe) != nil {
				continue
			}
			if probe.Type == "peer_joined" {
				_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello_req"}`))
				continue
			}
			if probe.Type == "hello" {
				if jerr := json.Unmarshal(raw, &hello); jerr != nil {
					waitErr = jerr
				}
				break
			}
		}
		if waitErr != nil {
			cleanup()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			attempts++
			if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
				return berr
			}
			continue
		}

		// Verify sender MAC
		wantMACv2 := computeAuthMAC(authKey, "sender", hello.MLKEMEncap+":"+hello.X25519Pub+":"+hello.P256Pub+":"+hello.FileSHA256)
		wantMACBrowser := computeAuthMAC(authKey, "sender", hello.P256Pub+":"+hello.FileSHA256)
		if !hmac.Equal([]byte(hello.AuthMAC), []byte(wantMACv2)) && !hmac.Equal([]byte(hello.AuthMAC), []byte(wantMACBrowser)) {
			cleanup()
			return fmt.Errorf("security error: secret sender MAC mismatch (wrong code or tampered relay)")
		}

		// Perform handshake (prefer X-Wing PQ-E2EE when sender advertises ML-KEM, else P-256 AES-256-GCM for browser senders!)
		var aead cipher.AEAD
		var accMsg p2pAcceptMsg
		var cryptoLabel string

		if hello.MLKEMEncap != "" && hello.X25519Pub != "" {
			ekBytes, err := base64.StdEncoding.DecodeString(hello.MLKEMEncap)
			if err != nil {
				cleanup()
				return err
			}
			ekPQ, err := mlkem.NewEncapsulationKey768(ekBytes)
			if err != nil {
				cleanup()
				return err
			}
			ssPQ, ctPQ := ekPQ.Encapsulate()
			peerXBytes, err := base64.StdEncoding.DecodeString(hello.X25519Pub)
			if err != nil {
				cleanup()
				return err
			}
			peerX, err := ecdh.X25519().NewPublicKey(peerXBytes)
			if err != nil {
				cleanup()
				return err
			}
			myX, err := ecdh.X25519().GenerateKey(rand.Reader)
			if err != nil {
				cleanup()
				return err
			}
			ssCl, err := myX.ECDH(peerX)
			if err != nil {
				cleanup()
				return err
			}
			key, err := deriveXWingSessionKey(ssPQ, ssCl, opts.Code)
			if err != nil {
				cleanup()
				return err
			}
			aead, err = chacha20poly1305.NewX(key)
			if err != nil {
				cleanup()
				return err
			}
			ctB64 := base64.StdEncoding.EncodeToString(ctPQ)
			pubB64 := base64.StdEncoding.EncodeToString(myX.PublicKey().Bytes())
			accMsg = p2pAcceptMsg{
				Type:      "accept",
				Cipher:    "xwing-xchacha20",
				MLKEMCT:   ctB64,
				X25519Pub: pubB64,
				AuthMAC:   computeAuthMAC(authKey, "receiver", ctB64+":"+pubB64),
			}
			cryptoLabel = "X-Wing PQ-E2EE"
		} else {
			peerBytes, err := base64.StdEncoding.DecodeString(hello.P256Pub)
			if err != nil {
				cleanup()
				return err
			}
			peerPub, err := ecdh.P256().NewPublicKey(peerBytes)
			if err != nil {
				cleanup()
				return err
			}
			myKey, err := ecdh.P256().GenerateKey(rand.Reader)
			if err != nil {
				cleanup()
				return err
			}
			ss, err := myKey.ECDH(peerPub)
			if err != nil {
				cleanup()
				return err
			}
			key, err := deriveP256SessionKey(ss, opts.Code)
			if err != nil {
				cleanup()
				return err
			}
			blk, err := aes.NewCipher(key)
			if err != nil {
				cleanup()
				return err
			}
			aead, err = cipher.NewGCM(blk)
			if err != nil {
				cleanup()
				return err
			}
			pubB64 := base64.StdEncoding.EncodeToString(myKey.PublicKey().Bytes())
			accMsg = p2pAcceptMsg{
				Type:    "accept",
				Cipher:  "p256-aesgcm",
				P256Pub: pubB64,
				AuthMAC: computeAuthMAC(authKey, "receiver", pubB64),
			}
			cryptoLabel = "Browser P-256 AES-256-GCM E2EE"
		}

		accBytes, _ := json.Marshal(accMsg)
		if err := ws.WriteMessage(websocket.TextMessage, accBytes); err != nil {
			cleanup()
			continue
		}

		isLive := hello.LiveSecret || opts.Live
		var wsWriteMu sync.Mutex
		sendWS := func(mt int, data []byte) error {
			wsWriteMu.Lock()
			defer wsWriteMu.Unlock()
			_ = ws.SetWriteDeadline(time.Now().Add(20 * time.Second))
			return ws.WriteMessage(mt, data)
		}

		// Optional outbound live updates (used by tests / bidirectional callers)
		var outDone chan struct{}
		if isLive && opts.SendUpdates != nil {
			outDone = make(chan struct{})
			go func() {
				var outRev uint64 = 100
				for {
					select {
					case <-ctx.Done():
						return
					case <-outDone:
						return
					case txt, ok := <-opts.SendUpdates:
						if !ok {
							return
						}
						outRev++
						f, ferr := makeSecretFrame(aead, p2pSecretPayload{
							Rev:    outRev,
							Name:   hello.FileName,
							Text:   txt,
							Sender: "cli-peer",
						})
						if ferr == nil {
							_ = sendWS(websocket.BinaryMessage, f)
						}
					}
				}
			}()
		}

		handlePayload := func(p p2pSecretPayload) error {
			if opts.OutPath != "" {
				if err := writeSecretAtomic0600(opts.OutPath, []byte(p.Text)); err != nil {
					return err
				}
				if !quietStatus {
					fmt.Fprintf(os.Stderr, "  %s Saved rev #%d -> %s (0600 · %s · %s)\n",
						cGreen("✓"), p.Rev, cBold(opts.OutPath), maskedSummary(p.Name, p.Text), cDim(cryptoLabel))
				}
				if opts.OnPayload != nil {
					opts.OnPayload(p)
				}
				return nil
			}
			if opts.OnPayload != nil {
				opts.OnPayload(p)
			}
			if opts.EnvExport {
				exports, cnt := formatShellExports(p.Text)
				if cnt == 0 {
					return fmt.Errorf("secret %q does not contain KEY=VALUE pairs for --env", p.Name)
				}
				fmt.Print(exports)
				return nil
			}
			if opts.RawPrint {
				fmt.Print(p.Text)
				return nil
			}
			if opts.CopyClip {
				if err := copySecretToClipboard(p.Text); err != nil {
					return err
				}
				if !quietStatus {
					fmt.Fprintf(os.Stderr, "  %s Copied %s rev #%d to clipboard (%s · %s)\n",
						cGreen("✓"), cBold(p.Name), p.Rev, maskedSummary(p.Name, p.Text), cDim(cryptoLabel))
				}
				return nil
			}
			if globalJSON {
				return printJSON(map[string]any{
					"ok": true, "rev": p.Rev, "name": p.Name, "sha256": p.SHA256,
					"bytes": len(p.Text), "live": isLive, "crypto": cryptoLabel,
					"text": p.Text,
				})
			}
			if opts.Reveal || !isTTY(os.Stdin) {
				fmt.Printf("  %s %s rev #%d (%s · %s)\n", cGreen("🔒"), cBold(p.Name), p.Rev, maskedSummary(p.Name, p.Text), cDim(cryptoLabel))
				fmt.Println(p.Text)
				return nil
			}
			// Masked safe summary in terminal
			fmt.Printf("\n  %s %s %s  %s\n", cGreen("🔒"), cBold(p.Name), cCyan(fmt.Sprintf("rev #%d", p.Rev)), cDim(cryptoLabel))
			fmt.Printf("  %s %s (masked — zero disk)\n", cDim("│"), maskedSummary(p.Name, p.Text))
			return nil
		}

		// Receive one-shot OR live stream of encrypted 0x05 frames
		var lastPayload p2pSecretPayload
		gotAny := false
		for {
			_ = ws.SetReadDeadline(time.Now().Add(5 * time.Minute))
			mt, raw, rerr := ws.ReadMessage()
			if rerr != nil {
				break
			}
			if mt == websocket.TextMessage {
				if strings.Contains(string(raw), `"peer_disconnected"`) {
					if !isLive && gotAny {
						break
					}
					if !quietStatus {
						fmt.Fprintf(os.Stderr, "  %s Sender went offline — waiting for reconnect...\n", cYellow("↻"))
					}
					continue
				}
				continue
			}
			if mt != websocket.BinaryMessage || len(raw) == 0 || raw[0] != 0x05 {
				continue
			}
			p, oerr := openSecretFrame(aead, raw)
			if oerr != nil {
				if outDone != nil {
					close(outDone)
				}
				cleanup()
				return fmt.Errorf("secret decryption failed: %w", oerr)
			}
			lastPayload = p
			gotAny = true
			if err := handlePayload(p); err != nil {
				if outDone != nil {
					close(outDone)
				}
				cleanup()
				return err
			}

			if !isLive || opts.EnvExport || opts.RawPrint {
				_ = sendWS(websocket.TextMessage, []byte(`{"type":"done"}`))
				if outDone != nil {
					close(outDone)
				}
				cleanup()
				// Offer interactive one-shot actions if TTY and not already saved/copied/printed/revealed
				if opts.OutPath == "" && !opts.EnvExport && !opts.RawPrint && !opts.CopyClip && !opts.Reveal && !globalJSON && isTTY(os.Stdin) {
					interactiveSecretActions(lastPayload)
				}
				return nil
			}
		}

		if outDone != nil {
			close(outDone)
		}
		cleanup()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !isLive && gotAny {
			return nil
		}
		attempts++
		if berr := backoffSleep(ctx, attempts, opts.RetryBase); berr != nil {
			return berr
		}
	}
}

func interactiveSecretActions(p p2pSecretPayload) {
	sc := bufio.NewScanner(os.Stdin)
	for {
		fmt.Printf("  %s [c] copy  [r] reveal  [s] save (0600)  [q] wipe & quit: ", cCyan("▸"))
		if !sc.Scan() {
			return
		}
		choice := strings.ToLower(strings.TrimSpace(sc.Text()))
		switch choice {
		case "c", "copy":
			if err := copySecretToClipboard(p.Text); err != nil {
				fmt.Fprintf(os.Stderr, "  %s clipboard error: %v\n", cRed("!"), err)
			} else {
				fmt.Printf("  %s Copied to clipboard.\n", cGreen("✓"))
			}
		case "r", "reveal":
			fmt.Println()
			fmt.Println(p.Text)
			fmt.Println()
		case "s", "save":
			defName := filepath.Base(p.Name)
			if defName == "" || defName == "." || defName == "/" {
				defName = "secret.txt"
			}
			fmt.Printf("  Save path [%s]: ", defName)
			if !sc.Scan() {
				return
			}
			dest := strings.TrimSpace(sc.Text())
			if dest == "" {
				dest = defName
			}
			if err := writeSecretAtomic0600(dest, []byte(p.Text)); err != nil {
				fmt.Fprintf(os.Stderr, "  %s save error: %v\n", cRed("!"), err)
			} else {
				fmt.Printf("  %s Saved to %s (mode 0600).\n", cGreen("✓"), cBold(dest))
			}
		case "q", "quit", "":
			fmt.Printf("  %s Wiped from RAM.\n", cDim("✓"))
			return
		}
	}
}
