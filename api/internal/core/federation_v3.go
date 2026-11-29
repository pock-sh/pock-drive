package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

var fedV3SchemaDone schemaFlag

func (s *Service) ensureFederationV3Schema(ctx context.Context) error {
	if fedV3SchemaDone.Load(s.DB) {
		return nil
	}
	if err := s.ensureFederationV2Schema(ctx); err != nil {
		return err
	}
	if s.DB == nil || !s.DB.IsSQLite() {
		fedV3SchemaDone.Store(s.DB)
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS vault_folders (
			folder_id TEXT PRIMARY KEY,
			salt_b64 TEXT NOT NULL,
			verify_token_b64 TEXT NOT NULL,
			kdf TEXT NOT NULL DEFAULT 'argon2id',
			cipher TEXT NOT NULL DEFAULT 'xchacha20poly1305',
			created_by TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS webauthn_credentials (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			label TEXT NOT NULL,
			cred_id_b64 TEXT NOT NULL UNIQUE,
			pubkey_alg INTEGER NOT NULL,
			pubkey_spki_b64 TEXT NOT NULL,
			sign_count INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0,
			last_used_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS webauthn_challenges (
			challenge TEXT PRIMARY KEY,
			user_id TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			rp_id TEXT NOT NULL,
			expires_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS federated_inbox (
			id TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			from_server_id TEXT NOT NULL,
			from_server_name TEXT NOT NULL,
			from_handle TEXT NOT NULL,
			target_handle TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL,
			detail TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}',
			read_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0
		)`,
	}
	for _, q := range stmts {
		if _, err := s.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	fedV3SchemaDone.Store(s.DB)
	return nil
}

// ---- Track 3: Client-Side Zero-Knowledge Personal Vault Folders (POCKVLT\x01) ----

type VaultFolderConfig struct {
	Enabled        bool   `json:"enabled"`
	FolderID       string `json:"folder_id"`
	SaltB64        string `json:"salt_b64"`
	VerifyTokenB64 string `json:"verify_token_b64"`
	KDF            string `json:"kdf"`
	Cipher         string `json:"cipher"`
	CreatedBy      string `json:"created_by,omitempty"`
	CreatedAt      int64  `json:"created_at,omitempty"`
}

func (s *Service) EnableVaultFolder(ctx context.Context, a Actor, folderID, saltB64, verifyTokenB64 string) (*VaultFolderConfig, error) {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	folderID = strings.TrimSpace(folderID)
	if folderID == "" || strings.TrimSpace(saltB64) == "" || strings.TrimSpace(verifyTokenB64) == "" {
		return nil, &Error{Code: ErrInvalid, Msg: "folder_id, salt_b64, and verify_token_b64 are required"}
	}
	now := time.Now().Unix()
	_, err := s.DB.Exec(ctx, `
		INSERT INTO vault_folders (folder_id, salt_b64, verify_token_b64, kdf, cipher, created_by, created_at)
		VALUES ($1,$2,$3,'argon2id','xchacha20poly1305',$4,$5)
		ON CONFLICT(folder_id) DO UPDATE SET salt_b64=excluded.salt_b64, verify_token_b64=excluded.verify_token_b64
	`, folderID, strings.TrimSpace(saltB64), strings.TrimSpace(verifyTokenB64), a.User.ID.String(), now)
	if err != nil {
		return nil, err
	}
	return &VaultFolderConfig{
		Enabled:        true,
		FolderID:       folderID,
		SaltB64:        strings.TrimSpace(saltB64),
		VerifyTokenB64: strings.TrimSpace(verifyTokenB64),
		KDF:            "argon2id",
		Cipher:         "xchacha20poly1305",
		CreatedBy:      a.User.ID.String(),
		CreatedAt:      now,
	}, nil
}

func (s *Service) GetVaultFolder(ctx context.Context, folderID string) (*VaultFolderConfig, error) {
	_ = s.ensureFederationV3Schema(ctx)
	out := &VaultFolderConfig{Enabled: false, FolderID: strings.TrimSpace(folderID)}
	if s.DB == nil || !s.DB.IsSQLite() {
		return out, nil
	}
	err := s.DB.QueryRow(ctx, `
		SELECT salt_b64, verify_token_b64, kdf, cipher, created_by, created_at
		FROM vault_folders WHERE folder_id = $1
	`, out.FolderID).Scan(&out.SaltB64, &out.VerifyTokenB64, &out.KDF, &out.Cipher, &out.CreatedBy, &out.CreatedAt)
	if err == nil {
		out.Enabled = true
	}
	return out, nil
}

func (s *Service) ListVaultFolders(ctx context.Context) ([]VaultFolderConfig, error) {
	_ = s.ensureFederationV3Schema(ctx)
	out := []VaultFolderConfig{}
	if s.DB == nil || !s.DB.IsSQLite() {
		return out, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT folder_id, salt_b64, verify_token_b64, kdf, cipher, created_by, created_at FROM vault_folders ORDER BY created_at DESC`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v VaultFolderConfig
		if rows.Scan(&v.FolderID, &v.SaltB64, &v.VerifyTokenB64, &v.KDF, &v.Cipher, &v.CreatedBy, &v.CreatedAt) == nil {
			v.Enabled = true
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *Service) DeleteVaultFolder(ctx context.Context, a Actor, folderID string) error {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return ErrUnauthorized
	}
	_, err := s.DB.Exec(ctx, `DELETE FROM vault_folders WHERE folder_id = $1`, strings.TrimSpace(folderID))
	return err
}

// ---- Track 4: WebAuthn Passkeys (Touch ID / YubiKey / Hardware Keys) ----

type PasskeyRecord struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	CredIDB64  string `json:"cred_id_b64"`
	PubKeyAlg  int    `json:"pubkey_alg"`
	SignCount  int64  `json:"sign_count"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt int64  `json:"last_used_at"`
}

func (s *Service) resolveRPID(hostHeader string) string {
	host := strings.TrimSpace(hostHeader)
	if host == "" {
		if u, err := url.Parse(s.serverPublicURL()); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
	}
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	if host == "" || host == "127.0.0.1" {
		return "localhost"
	}
	return host
}

func (s *Service) BeginPasskeyRegister(ctx context.Context, a Actor, hostHeader string) (map[string]any, error) {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	ch := fedRandomToken(32)
	rpID := s.resolveRPID(hostHeader)
	exp := time.Now().Unix() + 300
	_, err := s.DB.Exec(ctx, `
		INSERT INTO webauthn_challenges (challenge, user_id, kind, rp_id, expires_at)
		VALUES ($1,$2,'register',$3,$4)
	`, ch, a.User.ID.String(), rpID, exp)
	if err != nil {
		return nil, err
	}
	userHandle := base64.RawURLEncoding.EncodeToString([]byte(a.User.ID.String()))
	uname := a.User.Username
	if uname == "" {
		uname = a.User.Email
	}
	disp := a.User.Name
	if disp == "" {
		disp = uname
	}
	return map[string]any{
		"challenge": ch,
		"rp": map[string]any{
			"id":   rpID,
			"name": s.ServerDisplayName(ctx),
		},
		"user": map[string]any{
			"id":          userHandle,
			"name":        uname,
			"displayName": disp,
		},
		"pubKeyCredParams": []map[string]any{
			{"type": "public-key", "alg": -7},
			{"type": "public-key", "alg": -8},
		},
		"timeout": 120000,
		"authenticatorSelection": map[string]any{
			"residentKey":      "preferred",
			"userVerification": "preferred",
		},
	}, nil
}

type PasskeyRegisterFinishIn struct {
	Label         string `json:"label"`
	CredIDB64     string `json:"cred_id_b64"`
	ClientDataB64 string `json:"client_data_b64"`
	PubKeyAlg     int    `json:"pubkey_alg"`
	PubKeySPKIB64 string `json:"pubkey_spki_b64"`
}

func (s *Service) FinishPasskeyRegister(ctx context.Context, a Actor, in PasskeyRegisterFinishIn) (*PasskeyRecord, error) {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	cdBytes, err := b64urlDec(in.ClientDataB64)
	if err != nil {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid client_data_b64"}
	}
	var cd struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(cdBytes, &cd); err != nil || cd.Type != "webauthn.create" {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid webauthn clientDataJSON type"}
	}
	var chUserID string
	var exp int64
	if err := s.DB.QueryRow(ctx, `SELECT user_id, expires_at FROM webauthn_challenges WHERE challenge = $1 AND kind = 'register'`, cd.Challenge).Scan(&chUserID, &exp); err != nil {
		return nil, &Error{Code: ErrForbidden, Msg: "unknown or expired WebAuthn challenge"}
	}
	_, _ = s.DB.Exec(ctx, `DELETE FROM webauthn_challenges WHERE challenge = $1`, cd.Challenge)
	if exp < time.Now().Unix() || chUserID != a.User.ID.String() {
		return nil, &Error{Code: ErrForbidden, Msg: "challenge expired or user mismatch"}
	}
	spki, err := b64urlDec(in.PubKeySPKIB64)
	if err != nil || len(spki) < 32 {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid pubkey_spki_b64"}
	}
	if _, err := x509.ParsePKIXPublicKey(spki); err != nil {
		return nil, &Error{Code: ErrInvalid, Msg: "unsupported SPKI public key: " + err.Error()}
	}
	alg := in.PubKeyAlg
	if alg == 0 {
		alg = -7
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = "Passkey (" + time.Now().Format("Jan 2") + ")"
	}
	id := newID().String()
	now := time.Now().Unix()
	_, err = s.DB.Exec(ctx, `
		INSERT INTO webauthn_credentials (id, user_id, label, cred_id_b64, pubkey_alg, pubkey_spki_b64, sign_count, created_at, last_used_at)
		VALUES ($1,$2,$3,$4,$5,$6,0,$7,0)
	`, id, a.User.ID.String(), label, strings.TrimSpace(in.CredIDB64), alg, strings.TrimSpace(in.PubKeySPKIB64), now)
	if err != nil {
		return nil, err
	}
	return &PasskeyRecord{
		ID:        id,
		Label:     label,
		CredIDB64: strings.TrimSpace(in.CredIDB64),
		PubKeyAlg: alg,
		CreatedAt: now,
	}, nil
}

func (s *Service) BeginPasskeyLogin(ctx context.Context, hostHeader string) (map[string]any, error) {
	_ = s.ensureFederationV3Schema(ctx)
	ch := fedRandomToken(32)
	rpID := s.resolveRPID(hostHeader)
	exp := time.Now().Unix() + 300
	_, err := s.DB.Exec(ctx, `
		INSERT INTO webauthn_challenges (challenge, user_id, kind, rp_id, expires_at)
		VALUES ($1,'','login',$2,$3)
	`, ch, rpID, exp)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"challenge":        ch,
		"rpId":             rpID,
		"timeout":          120000,
		"userVerification": "preferred",
	}, nil
}

type PasskeyLoginFinishIn struct {
	CredIDB64     string `json:"cred_id_b64"`
	ClientDataB64 string `json:"client_data_b64"`
	AuthDataB64   string `json:"auth_data_b64"`
	SignatureB64  string `json:"signature_b64"`
}

func (s *Service) FinishPasskeyLogin(ctx context.Context, in PasskeyLoginFinishIn) (*User, string, error) {
	_ = s.ensureFederationV3Schema(ctx)
	cdBytes, err := b64urlDec(in.ClientDataB64)
	if err != nil {
		return nil, "", &Error{Code: ErrInvalid, Msg: "invalid client_data_b64"}
	}
	var cd struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(cdBytes, &cd); err != nil || cd.Type != "webauthn.get" {
		return nil, "", &Error{Code: ErrInvalid, Msg: "invalid webauthn assertion type"}
	}
	var rpID string
	var exp int64
	if err := s.DB.QueryRow(ctx, `SELECT rp_id, expires_at FROM webauthn_challenges WHERE challenge = $1 AND kind = 'login'`, cd.Challenge).Scan(&rpID, &exp); err != nil {
		return nil, "", &Error{Code: ErrUnauthorized, Msg: "unknown or expired passkey challenge"}
	}
	_, _ = s.DB.Exec(ctx, `DELETE FROM webauthn_challenges WHERE challenge = $1`, cd.Challenge)
	if exp < time.Now().Unix() {
		return nil, "", &Error{Code: ErrUnauthorized, Msg: "passkey challenge expired"}
	}

	var credRecID, userIDStr, spkiB64 string
	var alg int
	var prevCount int64
	if err := s.DB.QueryRow(ctx, `
		SELECT id, user_id, pubkey_alg, pubkey_spki_b64, sign_count
		FROM webauthn_credentials WHERE cred_id_b64 = $1
	`, strings.TrimSpace(in.CredIDB64)).Scan(&credRecID, &userIDStr, &alg, &spkiB64, &prevCount); err != nil {
		return nil, "", &Error{Code: ErrUnauthorized, Msg: "passkey credential not registered"}
	}

	authData, err := b64urlDec(in.AuthDataB64)
	if err != nil || len(authData) < 37 {
		return nil, "", &Error{Code: ErrInvalid, Msg: "invalid authenticatorData"}
	}
	sig, err := b64urlDec(in.SignatureB64)
	if err != nil || len(sig) == 0 {
		return nil, "", &Error{Code: ErrInvalid, Msg: "invalid signature"}
	}
	spki, err := b64urlDec(spkiB64)
	if err != nil {
		return nil, "", err
	}
	pubAny, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return nil, "", err
	}

	cdHash := sha256.Sum256(cdBytes)
	signed := make([]byte, 0, len(authData)+len(cdHash))
	signed = append(signed, authData...)
	signed = append(signed, cdHash[:]...)

	switch pk := pubAny.(type) {
	case *ecdsa.PublicKey:
		dig := sha256.Sum256(signed)
		if !ecdsa.VerifyASN1(pk, dig[:], sig) {
			return nil, "", &Error{Code: ErrUnauthorized, Msg: "ES256 passkey signature invalid"}
		}
	case ed25519.PublicKey:
		if !ed25519.Verify(pk, signed, sig) {
			return nil, "", &Error{Code: ErrUnauthorized, Msg: "Ed25519 passkey signature invalid"}
		}
	default:
		return nil, "", errors.New("unsupported passkey public key type")
	}

	newCount := int64(binary.BigEndian.Uint32(authData[33:37]))
	if newCount > 0 && prevCount > 0 && newCount <= prevCount {
		return nil, "", &Error{Code: ErrUnauthorized, Msg: "passkey sign counter rollback detected"}
	}
	_, _ = s.DB.Exec(ctx, `UPDATE webauthn_credentials SET sign_count = $1, last_used_at = $2 WHERE id = $3`, newCount, time.Now().Unix(), credRecID)

	uid, err := uuid.Parse(userIDStr)
	if err != nil {
		return nil, "", err
	}
	u, err := s.UserByID(ctx, uid)
	if err != nil {
		return nil, "", err
	}
	tok, err := s.issueBearerToken(ctx, u.ID, "Passkey login")
	if err != nil {
		return u, "", err
	}
	return u, tok, nil
}

func (s *Service) ListPasskeys(ctx context.Context, a Actor) ([]PasskeyRecord, error) {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	out := []PasskeyRecord{}
	rows, err := s.DB.Query(ctx, `SELECT id, label, cred_id_b64, pubkey_alg, sign_count, created_at, last_used_at FROM webauthn_credentials WHERE user_id = $1 ORDER BY created_at DESC`, a.User.ID.String())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r PasskeyRecord
		if rows.Scan(&r.ID, &r.Label, &r.CredIDB64, &r.PubKeyAlg, &r.SignCount, &r.CreatedAt, &r.LastUsedAt) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *Service) DeletePasskey(ctx context.Context, a Actor, id string) error {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return ErrUnauthorized
	}
	_, err := s.DB.Exec(ctx, `DELETE FROM webauthn_credentials WHERE id = $1 AND user_id = $2`, strings.TrimSpace(id), a.User.ID.String())
	return err
}

// ---- Track 2: Federated Collaboration Inbox & Direct Friend P2P Drops ----

type FederatedInboxItem struct {
	ID             string         `json:"id"`
	Kind           string         `json:"kind"`
	FromServerID   string         `json:"from_server_id"`
	FromServerName string         `json:"from_server_name"`
	FromHandle     string         `json:"from_handle"`
	TargetHandle   string         `json:"target_handle,omitempty"`
	Title          string         `json:"title"`
	Detail         string         `json:"detail"`
	Payload        map[string]any `json:"payload"`
	ReadAt         int64          `json:"read_at"`
	CreatedAt      int64          `json:"created_at"`
}

func (s *Service) NotifyPeerP2PDrop(ctx context.Context, a Actor, peerServerID, targetHandle, sessionCode, fileName string, fileSize int64) error {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return ErrUnauthorized
	}
	// The notice hands the code to someone on another server, so it must be
	// one of the caller's own live sessions.
	sessionCode = strings.ToUpper(strings.TrimSpace(sessionCode))
	var owned int
	if sessionCode == "" || s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM p2p_sessions WHERE UPPER(code) = $1 AND sender_user_id = $2 AND expires_at > $3`,
		sessionCode, a.User.ID.String(), time.Now().Unix()).Scan(&owned) != nil || owned == 0 {
		return errP2PNotFound
	}
	var peerEndpoint string
	if err := s.DB.QueryRow(ctx, `SELECT endpoint_url FROM peer_servers WHERE server_id = $1 AND trust_level != 'revoked'`, strings.TrimSpace(peerServerID)).Scan(&peerEndpoint); err != nil {
		return &Error{Code: ErrNotFound, Msg: "peered server not found or revoked"}
	}
	fromHandle := a.User.Username
	if fromHandle == "" {
		fromHandle = a.User.Name
	}
	body, _ := json.Marshal(map[string]any{
		"from_handle":     fromHandle,
		"target_handle":   strings.TrimSpace(targetHandle),
		"code":            sessionCode,
		"file_name":       fileName,
		"file_size":       fileSize,
		"source_endpoint": s.serverPublicURL(),
	})
	u := strings.TrimRight(peerEndpoint, "/") + "/api/v1/federation/p2p-notify"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := s.signS2SRequest(req, body); err != nil {
		return err
	}
	resp, err := fedHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("failed to notify peer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("peer returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (s *Service) ReceivePeerP2PNotify(ctx context.Context, peer *PeerServer, fromHandle, targetHandle, code, fileName string, fileSize int64, sourceEndpoint string) (*FederatedInboxItem, error) {
	_ = s.ensureFederationV3Schema(ctx)
	fromHandle, targetHandle, code = strings.TrimSpace(fromHandle), strings.TrimSpace(targetHandle), strings.TrimSpace(code)
	if len(fromHandle) > 128 || len(targetHandle) > 128 || code == "" || len(code) > 64 || len(fileName) > 1024 || len(sourceEndpoint) > 2048 || fileSize < 0 {
		return nil, &Error{Code: ErrInvalid, Msg: "notice field out of range"}
	}
	if sourceEndpoint == "" {
		sourceEndpoint = peer.EndpointURL
	}
	if u, err := url.Parse(sourceEndpoint); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, &Error{Code: ErrInvalid, Msg: "source_endpoint must be an http(s) URL"}
	}
	id := newID().String()
	now := time.Now().Unix()
	payload := map[string]any{
		"code":            code,
		"file_name":       fileName,
		"file_size":       fileSize,
		"source_endpoint": sourceEndpoint,
	}
	pBytes, _ := json.Marshal(payload)
	title := fmt.Sprintf("Incoming PQ P2P Drop from %s@%s", fromHandle, peer.DisplayName)
	detail := fmt.Sprintf("%s (%d bytes) · Code %s", fileName, fileSize, code)
	_, err := s.DB.Exec(ctx, `
		INSERT INTO federated_inbox (id, kind, from_server_id, from_server_name, from_handle, target_handle, title, detail, payload_json, read_at, created_at)
		VALUES ($1,'p2p_drop',$2,$3,$4,$5,$6,$7,$8,0,$9)
	`, id, peer.ServerID, peer.DisplayName, fromHandle, targetHandle, title, detail, string(pBytes), now)
	if err != nil {
		return nil, err
	}
	return &FederatedInboxItem{
		ID:             id,
		Kind:           "p2p_drop",
		FromServerID:   peer.ServerID,
		FromServerName: peer.DisplayName,
		FromHandle:     fromHandle,
		TargetHandle:   targetHandle,
		Title:          title,
		Detail:         detail,
		Payload:        payload,
		CreatedAt:      now,
	}, nil
}

// inboxFilter is the SQL condition (with its arguments from $1) for the
// federated inbox items a person may see: those addressed to their username,
// and those addressed to no one in particular (not for guests).
func inboxFilter(a Actor) (string, []any) {
	// The handle a notice names is the one its sender's drive puts in
	// from_handle: the username, or the name when there is none.
	handle := strings.TrimSpace(a.User.Username)
	if handle == "" {
		handle = strings.TrimSpace(a.User.Name)
	}
	handle = strings.ToLower(handle)
	if a.User.BaseRole == "guest" {
		return `(target_handle <> '' AND LOWER(target_handle) = $1)`, []any{handle}
	}
	return `(target_handle = '' OR LOWER(target_handle) = $1)`, []any{handle}
}

func (s *Service) ListFederatedInbox(ctx context.Context, a Actor) ([]FederatedInboxItem, error) {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	out := []FederatedInboxItem{}
	cond, args := inboxFilter(a)
	rows, err := s.DB.Query(ctx, `
		SELECT id, kind, from_server_id, from_server_name, from_handle, target_handle, title, detail, payload_json, read_at, created_at
		FROM federated_inbox WHERE `+cond+` ORDER BY created_at DESC LIMIT 25
	`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var it FederatedInboxItem
		var pj string
		if rows.Scan(&it.ID, &it.Kind, &it.FromServerID, &it.FromServerName, &it.FromHandle, &it.TargetHandle, &it.Title, &it.Detail, &pj, &it.ReadAt, &it.CreatedAt) == nil {
			_ = json.Unmarshal([]byte(pj), &it.Payload)
			if it.Payload == nil {
				it.Payload = map[string]any{}
			}
			out = append(out, it)
		}
	}
	return out, nil
}

// MarkFederatedInboxRead marks one of the caller's inbox items read (404
// for an item they can't see).
func (s *Service) MarkFederatedInboxRead(ctx context.Context, a Actor, id string) error {
	_ = s.ensureFederationV3Schema(ctx)
	if a.User == nil {
		return ErrUnauthorized
	}
	cond, args := inboxFilter(a)
	args = append(args, time.Now().Unix(), strings.TrimSpace(id))
	tag, err := s.DB.Exec(ctx, `UPDATE federated_inbox SET read_at = $2 WHERE id = $3 AND `+cond, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return &Error{Code: ErrNotFound, Msg: "inbox item not found"}
	}
	return nil
}

// IssueDesktopMountToken mints a scoped odt_ Bearer token for integrated native Disk Mount (/dav).
func (s *Service) IssueDesktopMountToken(ctx context.Context, a Actor, label string) (string, string, error) {
	if a.User == nil {
		return "", "", ErrUnauthorized
	}
	if strings.TrimSpace(label) == "" {
		label = "Desktop Disk Mount"
	}
	tok, err := s.issueBearerToken(ctx, a.User.ID, label)
	if err != nil {
		return "", "", err
	}
	return tok, strings.TrimRight(s.serverPublicURL(), "/") + "/dav", nil
}

func (s *Service) serverPublicURL() string {
	u := strings.TrimRight(strings.TrimSpace(os.Getenv("DRIVE_PUBLIC_URL")), "/")
	if u == "" {
		return "http://127.0.0.1:11446"
	}
	return u
}

// ---- Admin User Management Extensions ----

func (s *Service) AdminSetUserDisabled(ctx context.Context, a Actor, targetID uuid.UUID, disabled bool) error {
	if a.User == nil || !a.User.IsAdmin() {
		return ErrForbidden
	}
	if targetID == a.User.ID {
		return &Error{Code: ErrInvalid, Msg: "cannot disable your own admin account"}
	}
	if disabled {
		_, err := s.DB.Exec(ctx, `UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id = $1`, targetID.String())
		return err
	}
	_, err := s.DB.Exec(ctx, `UPDATE users SET disabled_at = NULL WHERE id = $1`, targetID.String())
	return err
}

func (s *Service) AdminDeleteUser(ctx context.Context, a Actor, targetID uuid.UUID) error {
	if a.User == nil || !a.User.IsAdmin() {
		return ErrForbidden
	}
	if targetID == a.User.ID {
		return &Error{Code: ErrInvalid, Msg: "cannot delete your own admin account"}
	}
	_, _ = s.DB.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = $1`, targetID.String())
	_, _ = s.DB.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, targetID.String())
	_, _ = s.DB.Exec(ctx, `DELETE FROM webauthn_credentials WHERE user_id = $1`, targetID.String())
	_, err := s.DB.Exec(ctx, `DELETE FROM users WHERE id = $1`, targetID.String())
	return err
}
