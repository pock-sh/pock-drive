package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/term"
)

// ── Native OS Disk Mount (`pockd mount`) ─────────────────────────────────────

func cmdMount(ctx context.Context, c *Client, prof ServerProfile, args []string) error {
	infoOnly := false
	var mountPoint string
	if len(args) > 0 && (args[0] == "unmount" || args[0] == "umount") {
		if len(args) < 2 {
			return fmt.Errorf("usage: pockd mount unmount <mount-path>")
		}
		return unmountPath(args[1])
	}
	for _, a := range args {
		switch a {
		case "--info", "--url", "info":
			infoOnly = true
		default:
			if !strings.HasPrefix(a, "-") && mountPoint == "" {
				mountPoint = a
			}
		}
	}

	var resp struct {
		Token    string `json:"token"`
		DavURL   string `json:"dav_url"`
		SFTPPort int    `json:"sftp_port"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/mount/token", map[string]any{"label": "pockd-cli"}, &resp); err != nil {
		return err
	}
	davURL := resp.DavURL
	if davURL == "" {
		davURL = strings.TrimRight(c.BaseURL, "/") + "/dav"
	}
	user := prof.User
	if user == "" {
		if me, err := c.Me(ctx); err == nil && me.User.Username != "" {
			user = me.User.Username
		} else {
			user = "pock"
		}
	}

	u, err := url.Parse(davURL)
	if err != nil {
		return err
	}
	u.User = url.UserPassword(user, resp.Token)
	authDavURL := u.String()

	if globalJSON {
		return printJSON(map[string]any{
			"dav_url":   davURL,
			"username":  user,
			"token":     resp.Token,
			"sftp_port": resp.SFTPPort,
		})
	}
	if infoOnly {
		fmt.Printf("  %s WebDAV URL:  %s\n", cGreen("●"), cCyan(davURL))
		fmt.Printf("  %s Username:    %s\n", cDim("│"), user)
		fmt.Printf("  %s Mount Token: %s\n", cDim("│"), resp.Token)
		if resp.SFTPPort > 0 {
			fmt.Printf("  %s SFTP:        sftp -P %d %s@%s\n", cDim("│"), resp.SFTPPort, user, u.Hostname())
		}
		return nil
	}

	switch runtime.GOOS {
	case "darwin":
		if mountPoint != "" {
			if err := os.MkdirAll(mountPoint, 0o755); err != nil {
				return err
			}
			cmd := exec.CommandContext(ctx, "mount_webdav", "-i", authDavURL, mountPoint)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("mount_webdav failed: %v (%s)", err, strings.TrimSpace(string(out)))
			}
			fmt.Printf("  %s Mounted %s -> %s\n", cGreen("✓"), cBold(davURL), cCyan(mountPoint))
			return nil
		}
		// Mount natively in Finder via AppleScript!
		script := fmt.Sprintf(`mount volume %q`, authDavURL)
		cmd := exec.CommandContext(ctx, "osascript", "-e", script)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("Finder mount failed: %v (%s)\n  Tip: run 'pockd mount --info' to mount manually via Cmd+K in Finder", err, strings.TrimSpace(string(out)))
		}
		fmt.Printf("  %s Mounted %s natively in macOS Finder!\n", cGreen("✓"), cBold(davURL))
		return nil
	case "linux":
		gioURL := strings.Replace(authDavURL, "https://", "davs://", 1)
		gioURL = strings.Replace(gioURL, "http://", "dav://", 1)
		if _, err := exec.LookPath("gio"); err == nil {
			cmd := exec.CommandContext(ctx, "gio", "mount", gioURL)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("gio mount failed: %v (%s)", err, strings.TrimSpace(string(out)))
			}
			fmt.Printf("  %s Mounted %s via gio\n", cGreen("✓"), cBold(davURL))
			return nil
		}
		fmt.Printf("  %s WebDAV ready (install gvfs/gio or rclone to auto-mount):\n  %s\n", cCyan("◆"), davURL)
		return nil
	case "windows":
		cmd := exec.CommandContext(ctx, "net", "use", "*", davURL, "/user:"+user, resp.Token)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("net use failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		fmt.Printf("  %s Mounted %s as a Windows network drive\n", cGreen("✓"), cBold(davURL))
		return nil
	default:
		return fmt.Errorf("unsupported OS %s — use 'pockd mount --info'", runtime.GOOS)
	}
}

func unmountPath(target string) error {
	switch runtime.GOOS {
	case "darwin":
		if out, err := exec.Command("diskutil", "unmount", target).CombinedOutput(); err != nil {
			return fmt.Errorf("unmount failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	case "windows":
		if out, err := exec.Command("net", "use", target, "/delete", "/y").CombinedOutput(); err != nil {
			return fmt.Errorf("unmount failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	default:
		if out, err := exec.Command("umount", target).CombinedOutput(); err != nil {
			return fmt.Errorf("unmount failed: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	}
	fmt.Printf("  %s Unmounted %s\n", cGreen("✓"), cBold(target))
	return nil
}

// ── Client-Side Zero-Knowledge Personal Vaults (`POCKVLT\x01`) ───────────────
// 100% byte-compatible with ui/crates/pock-app/src/vault_crypto.rs & pock-crypto-core!

var pockVaultMagic = []byte("POCKVLT\x01")

func hkdfSHA256One(ikm, salt, info []byte) ([]byte, error) {
	r := hkdf.New(sha256.New, ikm, salt, info)
	out := make([]byte, 32)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

func deriveVaultKey(passphrase, saltB64 string) ([]byte, error) {
	salt, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(saltB64, "="))
	if err != nil {
		return nil, fmt.Errorf("invalid vault salt: %w", err)
	}
	if len(salt) < 8 {
		return nil, fmt.Errorf("invalid vault salt length")
	}
	state, err := hkdfSHA256One([]byte(passphrase), salt, []byte("pock/vault-kdf-init/v1"))
	if err != nil {
		return nil, err
	}
	for round := 0; round < 4096; round++ {
		info := []byte("pock/vault-kdf/v1/" + strconv.Itoa(round))
		state, err = hkdfSHA256One(state, salt, info)
		if err != nil {
			return nil, err
		}
	}
	return state, nil
}

func vaultSealAAD(key, plaintext, aad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := aead.Seal(nil, nonce, plaintext, aad)
	out := make([]byte, len(nonce)+len(ct))
	copy(out, nonce)
	copy(out[len(nonce):], ct)
	return out, nil
}

func vaultOpenAAD(key, blob, aad []byte) ([]byte, error) {
	if len(blob) < chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead {
		return nil, fmt.Errorf("ciphertext too short")
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, blob[:chacha20poly1305.NonceSizeX], blob[chacha20poly1305.NonceSizeX:], aad)
}

func makeVaultVerifyToken(key []byte, folderID string) (string, error) {
	aad := []byte("pock-vault-verify-v1\n" + folderID)
	ct, err := vaultSealAAD(key, []byte("pock-vault-unlocked-ok"), aad)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(ct), nil
}

func verifyVaultKey(key []byte, folderID, verifyTokenB64 string) bool {
	ct, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(verifyTokenB64, "="))
	if err != nil {
		return false
	}
	aad := []byte("pock-vault-verify-v1\n" + folderID)
	pt, err := vaultOpenAAD(key, ct, aad)
	return err == nil && bytes.Equal(pt, []byte("pock-vault-unlocked-ok"))
}

func sealVaultFile(key []byte, folderID, filename string, plaintext []byte) ([]byte, error) {
	aad := []byte("pock-vault-file-v1\n" + folderID + "\n" + filename)
	ct, err := vaultSealAAD(key, plaintext, aad)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(pockVaultMagic)+len(ct))
	copy(out, pockVaultMagic)
	copy(out[len(pockVaultMagic):], ct)
	return out, nil
}

func openVaultFile(key []byte, folderID, filename string, blob []byte) ([]byte, error) {
	if len(blob) < len(pockVaultMagic)+chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead ||
		!bytes.Equal(blob[:8], pockVaultMagic) {
		return nil, fmt.Errorf("not a valid POCKVLT v1 encrypted file")
	}
	aad := []byte("pock-vault-file-v1\n" + folderID + "\n" + filename)
	return vaultOpenAAD(key, blob[8:], aad)
}

func promptVaultPassphrase(flagVal string, confirm bool) (string, error) {
	if flagVal != "" {
		return flagVal, nil
	}
	if env := os.Getenv("POCKD_VAULT_PASSPHRASE"); env != "" {
		return env, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("vault passphrase required — pass --passphrase or set POCKD_VAULT_PASSPHRASE")
	}
	fmt.Fprint(os.Stderr, "  Vault passphrase: ")
	p1, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if confirm {
		fmt.Fprint(os.Stderr, "  Confirm passphrase: ")
		p2, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		if !bytes.Equal(p1, p2) {
			return "", fmt.Errorf("passphrases do not match")
		}
	}
	return string(p1), nil
}

type vaultMetaResp struct {
	FolderID       string `json:"folder_id"`
	SaltB64        string `json:"salt_b64"`
	VerifyTokenB64 string `json:"verify_token_b64"`
}

func cmdVault(ctx context.Context, c *Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: pockd vault <list|init|put|get|cat|disable> [args...] [--passphrase pw]")
	}
	sub := args[0]
	var passphrase string
	var pos []string
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "-p", "--passphrase":
			if i+1 < len(args) {
				i++
				passphrase = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	switch sub {
	case "list", "ls":
		var out struct {
			Items []vaultMetaResp `json:"items"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/vaults", nil, &out); err != nil {
			return err
		}
		if globalJSON {
			return printJSON(out.Items)
		}
		if len(out.Items) == 0 {
			fmt.Println(cDim("  No zero-knowledge vault folders configured."))
			return nil
		}
		for _, v := range out.Items {
			fmt.Printf("  %s %s  %s\n", cGreen("🔒"), cBold(v.FolderID), cDim("POCKVLT v1"))
		}
		return nil

	case "init", "enable":
		if len(pos) < 1 {
			return fmt.Errorf("usage: pockd vault init <folder-path|id> [--passphrase pw]")
		}
		folder, err := c.ResolveNode(ctx, pos[0])
		if err != nil {
			if !isUUIDLike(pos[0]) {
				if mkErr := cmdMkdir(ctx, c, []string{pos[0]}); mkErr != nil {
					return err
				}
				folder, err = c.ResolveNode(ctx, pos[0])
				if err != nil {
					return err
				}
			} else {
				return err
			}
		}
		pw, err := promptVaultPassphrase(passphrase, true)
		if err != nil {
			return err
		}
		salt := make([]byte, 16)
		_, _ = rand.Read(salt)
		saltB64 := base64.RawURLEncoding.EncodeToString(salt)
		key, err := deriveVaultKey(pw, saltB64)
		if err != nil {
			return err
		}
		verifyTok, err := makeVaultVerifyToken(key, folder.ID)
		if err != nil {
			return err
		}
		var saved vaultMetaResp
		if err := c.doJSON(ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(folder.ID)+"/vault", map[string]any{
			"salt_b64":         saltB64,
			"verify_token_b64": verifyTok,
		}, &saved); err != nil {
			return err
		}
		if globalJSON {
			return printJSON(saved)
		}
		fmt.Printf("  %s Enabled POCKVLT v1 zero-knowledge vault on %s (%s)\n", cGreen("🔒"), cBold(folder.Name), cDim(folder.ID))
		return nil

	case "put", "encrypt":
		if len(pos) < 2 {
			return fmt.Errorf("usage: pockd vault put <local-file> <vault-folder> [--passphrase pw]")
		}
		localPath, remoteDir := pos[0], pos[1]
		folder, err := c.ResolveNode(ctx, remoteDir)
		if err != nil {
			return err
		}
		var vm vaultMetaResp
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/nodes/"+url.PathEscape(folder.ID)+"/vault", nil, &vm); err != nil {
			return fmt.Errorf("folder %s is not a vault (run: pockd vault init %s): %w", folder.Name, remoteDir, err)
		}
		pw, err := promptVaultPassphrase(passphrase, false)
		if err != nil {
			return err
		}
		key, err := deriveVaultKey(pw, vm.SaltB64)
		if err != nil {
			return err
		}
		if !verifyVaultKey(key, folder.ID, vm.VerifyTokenB64) {
			return fmt.Errorf("wrong vault passphrase")
		}
		plain, err := os.ReadFile(localPath)
		if err != nil {
			return err
		}
		name := filepath.Base(localPath)
		sealed, err := sealVaultFile(key, folder.ID, name, plain)
		if err != nil {
			return err
		}
		tmpDir, err := os.MkdirTemp("", "pockd-vault-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmpDir)
		encPath := filepath.Join(tmpDir, name)
		if err := os.WriteFile(encPath, sealed, 0o600); err != nil {
			return err
		}
		board := NewTransferBoard("Vault Upload → "+folder.Name, "🔒 POCKVLT v1 · XChaCha20-Poly1305", 1, int64(len(sealed)))
		stream := board.AddStream(name, int64(len(sealed)))
		node, err := uploadFileCore(ctx, c, encPath, folder.ID, "new_version", nil, "", 2, nil, board, stream)
		board.FinishStream(stream, err)
		board.Close()
		if err != nil {
			return err
		}
		if globalJSON {
			return printJSON(node)
		}
		fmt.Printf("  %s Encrypted & uploaded %s (%s ciphertext) -> %s\n", cGreen("🔒"), cBold(node.Name), humanSize(node.Size), cCyan(folder.Name))
		return nil

	case "get", "cat", "decrypt":
		if len(pos) < 1 {
			return fmt.Errorf("usage: pockd vault %s <vault-folder/file> [local-dest] [--passphrase pw]", sub)
		}
		remoteFile := pos[0]
		fileNode, err := c.ResolveNode(ctx, remoteFile)
		if err != nil {
			return err
		}
		folderID := fileNode.ParentID
		if folderID == "" && strings.Contains(remoteFile, "/") {
			if pNode, perr := c.ResolveNode(ctx, path.Dir(remoteFile)); perr == nil {
				folderID = pNode.ID
			}
		}
		var vm vaultMetaResp
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/nodes/"+url.PathEscape(folderID)+"/vault", nil, &vm); err != nil {
			return fmt.Errorf("parent folder is not a POCKVLT v1 vault: %w", err)
		}
		pw, err := promptVaultPassphrase(passphrase, false)
		if err != nil {
			return err
		}
		key, err := deriveVaultKey(pw, vm.SaltB64)
		if err != nil {
			return err
		}
		if !verifyVaultKey(key, folderID, vm.VerifyTokenB64) {
			return fmt.Errorf("wrong vault passphrase")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/v1/nodes/"+url.PathEscape(fileNode.ID)+"/content", nil)
		if err != nil {
			return err
		}
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		resp, err := (&http.Client{Timeout: 0}).Do(req)
		if err != nil {
			return err
		}
		blob, rerr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if rerr != nil {
			return rerr
		}
		if resp.StatusCode >= 300 {
			return fmt.Errorf("HTTP %d fetching vault file", resp.StatusCode)
		}
		plain, err := openVaultFile(key, folderID, fileNode.Name, blob)
		if err != nil {
			return err
		}
		if sub == "cat" {
			_, err = os.Stdout.Write(plain)
			return err
		}
		dest := fileNode.Name
		if len(pos) > 1 {
			dest = pos[1]
			if st, err := os.Stat(dest); err == nil && st.IsDir() {
				dest = filepath.Join(dest, fileNode.Name)
			}
		}
		if err := os.WriteFile(dest, plain, 0o600); err != nil {
			return err
		}
		if globalJSON {
			return printJSON(map[string]any{"ok": true, "file": dest, "bytes": len(plain)})
		}
		fmt.Printf("  %s Decrypted %s (%s) · POCKVLT v1 verified\n", cGreen("🔓"), cBold(dest), humanSize(int64(len(plain))))
		return nil

	case "disable", "rm":
		if len(pos) < 1 {
			return fmt.Errorf("usage: pockd vault disable <folder-path|id>")
		}
		folder, err := c.ResolveNode(ctx, pos[0])
		if err != nil {
			return err
		}
		if err := c.doJSON(ctx, http.MethodDelete, "/api/v1/nodes/"+url.PathEscape(folder.ID)+"/vault", nil, nil); err != nil {
			return err
		}
		fmt.Printf("  %s Disabled vault metadata on %s\n", cGreen("✓"), cBold(folder.Name))
		return nil

	default:
		return fmt.Errorf("unknown vault subcommand %q (use list, init, put, get, cat, disable)", sub)
	}
}
