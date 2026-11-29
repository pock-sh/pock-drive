package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var fedV3SchemaDone schemaFlag

// ensureFederationV3Schema creates the federated inbox on SQLite and libSQL
// drives (federation runs only there). Vault folders and passkeys are in the
// migrations (0114 on PostgreSQL, sqlite/schema.sql) on both.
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

// vaultFolder loads the folder a vault route names with the caller's access:
// not found when they can't read it, forbidden when manage is asked for and
// they can't manage it (the role that changes how everyone's files in it are
// stored).
func (s *Service) vaultFolder(ctx context.Context, a Actor, folderID string, manage bool) (*Node, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	id, err := uuid.Parse(strings.TrimSpace(folderID))
	if err != nil {
		return nil, ErrNotFound
	}
	var n *Node
	if manage {
		n, err = s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Manage })
	} else {
		n, err = s.loadNode(ctx, s.DB, a, id, false)
	}
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "only a folder can be a vault")
	}
	return n, nil
}

func (s *Service) EnableVaultFolder(ctx context.Context, a Actor, folderID, saltB64, verifyTokenB64 string) (*VaultFolderConfig, error) {
	saltB64, verifyTokenB64 = strings.TrimSpace(saltB64), strings.TrimSpace(verifyTokenB64)
	if saltB64 == "" || verifyTokenB64 == "" {
		return nil, &Error{Code: ErrInvalid, Msg: "folder_id, salt_b64, and verify_token_b64 are required"}
	}
	n, err := s.vaultFolder(ctx, a, folderID, true)
	if err != nil {
		return nil, err
	}
	_, err = s.DB.Exec(ctx, `
		INSERT INTO vault_folders (folder_id, salt_b64, verify_token_b64, kdf, cipher, created_by, created_at)
		VALUES ($1,$2,$3,'argon2id','xchacha20poly1305',$4,$5)
		ON CONFLICT(folder_id) DO UPDATE SET salt_b64=excluded.salt_b64, verify_token_b64=excluded.verify_token_b64
	`, n.ID, saltB64, verifyTokenB64, a.User.ID.String(), time.Now().Unix())
	if err != nil {
		return nil, err
	}
	return s.vaultConfig(ctx, n.ID)
}

func (s *Service) vaultConfig(ctx context.Context, id uuid.UUID) (*VaultFolderConfig, error) {
	out := &VaultFolderConfig{Enabled: false, FolderID: id.String()}
	err := s.DB.QueryRow(ctx, `
		SELECT salt_b64, verify_token_b64, kdf, cipher, created_by, created_at
		FROM vault_folders WHERE folder_id = $1
	`, id).Scan(&out.SaltB64, &out.VerifyTokenB64, &out.KDF, &out.Cipher, &out.CreatedBy, &out.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.Enabled = true
	return out, nil
}

// GetVaultFolder needs read access to the folder.
func (s *Service) GetVaultFolder(ctx context.Context, a Actor, folderID string) (*VaultFolderConfig, error) {
	n, err := s.vaultFolder(ctx, a, folderID, false)
	if err != nil {
		return nil, err
	}
	return s.vaultConfig(ctx, n.ID)
}

// ListVaultFolders lists the vault folders the caller can read.
func (s *Service) ListVaultFolders(ctx context.Context, a Actor) ([]VaultFolderConfig, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	out := []VaultFolderConfig{}
	rows, err := s.DB.Query(ctx, `SELECT folder_id, salt_b64, verify_token_b64, kdf, cipher, created_by, created_at FROM vault_folders ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	var all []VaultFolderConfig
	var ids []uuid.UUID
	for rows.Next() {
		var v VaultFolderConfig
		var id uuid.UUID
		if err := rows.Scan(&id, &v.SaltB64, &v.VerifyTokenB64, &v.KDF, &v.Cipher, &v.CreatedBy, &v.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		v.Enabled, v.FolderID = true, id.String()
		all = append(all, v)
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return out, nil
	}
	readable, err := s.readableIDs(ctx, s.DB, a, ids)
	if err != nil {
		return nil, err
	}
	for i, v := range all {
		if readable[ids[i]] {
			out = append(out, v)
		}
	}
	return out, nil
}

// DeleteVaultFolder needs manage access to the folder.
func (s *Service) DeleteVaultFolder(ctx context.Context, a Actor, folderID string) error {
	n, err := s.vaultFolder(ctx, a, folderID, true)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `DELETE FROM vault_folders WHERE folder_id = $1`, n.ID)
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

// BeginPasskeyRegister starts registering a passkey for the caller, who must
// hold a full sign-in (not a narrowed or personal API token).
func (s *Service) BeginPasskeyRegister(ctx context.Context, a Actor) (map[string]any, error) {
	if err := RequireSignInCredential(a); err != nil {
		return nil, err
	}
	rpID := s.webauthnRPID()
	ch, err := s.newWebauthnChallenge(ctx, a.User.ID.String(), "register", rpID)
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
			{"type": "public-key", "alg": coseAlgES256},
			{"type": "public-key", "alg": coseAlgEdDSA},
		},
		"timeout":     120000,
		"attestation": "none",
		"authenticatorSelection": map[string]any{
			"residentKey":      "preferred",
			"userVerification": "preferred",
		},
	}, nil
}

// PasskeyRegisterFinishIn is the browser's PublicKeyCredential from
// navigator.credentials.create: the public key is read from the attested
// credential in the attestation object, never taken from the client.
type PasskeyRegisterFinishIn struct {
	Label                string `json:"label"`
	CredIDB64            string `json:"cred_id_b64"`
	ClientDataB64        string `json:"client_data_b64"`
	AttestationObjectB64 string `json:"attestation_object_b64"`
}

func (s *Service) FinishPasskeyRegister(ctx context.Context, a Actor, in PasskeyRegisterFinishIn) (*PasskeyRecord, error) {
	if err := RequireSignInCredential(a); err != nil {
		return nil, err
	}
	cdBytes, err := b64urlDec(in.ClientDataB64)
	if err != nil {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid client_data_b64"}
	}
	attObj, err := b64urlDec(in.AttestationObjectB64)
	if err != nil || len(attObj) == 0 {
		return nil, &Error{Code: ErrInvalid, Msg: "attestation_object_b64 is required (the credential's response.attestationObject)"}
	}
	cd, err := s.parseClientData(cdBytes, "webauthn.create")
	if err != nil {
		return nil, err
	}
	chUserID, rpID, err := s.takeWebauthnChallenge(ctx, cd.Challenge, "register")
	if err != nil {
		return nil, errf(ErrForbidden, "unknown or expired passkey challenge; start again")
	}
	if chUserID != a.User.ID.String() {
		return nil, errf(ErrForbidden, "this passkey challenge was issued to someone else")
	}
	rawAuth, err := parseAttestationObject(attObj)
	if err != nil {
		return nil, err
	}
	ad, err := parseAuthenticatorData(rawAuth, rpID)
	if err != nil {
		return nil, err
	}
	if ad.flags&authDataAT == 0 || ad.coseKey == nil {
		return nil, errf(ErrInvalid, "the attestation carries no credential")
	}
	credID := b64urlEnc(ad.credID)
	if c := strings.TrimSpace(in.CredIDB64); c != "" && c != credID {
		return nil, errf(ErrInvalid, "cred_id_b64 does not match the attested credential")
	}
	alg, spki, err := coseToSPKI(ad.coseKey)
	if err != nil {
		return nil, err
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = "Passkey (" + time.Now().Format("Jan 2") + ")"
	}
	if len(label) > 200 {
		label = label[:200]
	}
	id := newID()
	now := time.Now().Unix()
	_, err = s.DB.Exec(ctx, `
		INSERT INTO webauthn_credentials (id, user_id, label, cred_id_b64, pubkey_alg, pubkey_spki_b64, sign_count, created_at, last_used_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,0)
	`, id, a.User.ID, label, credID, alg, b64urlEnc(spki), int64(ad.signCount), now)
	if isUnique(err) {
		return nil, errf(ErrConflict, "this passkey is already registered")
	}
	if err != nil {
		return nil, err
	}
	return &PasskeyRecord{
		ID:        id.String(),
		Label:     label,
		CredIDB64: credID,
		PubKeyAlg: alg,
		SignCount: int64(ad.signCount),
		CreatedAt: now,
	}, nil
}

func (s *Service) BeginPasskeyLogin(ctx context.Context) (map[string]any, error) {
	rpID := s.webauthnRPID()
	ch, err := s.newWebauthnChallenge(ctx, "", "login", rpID)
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

// FinishPasskeyLogin verifies a WebAuthn assertion and returns the person it
// signs in. The caller issues the session (and sign-in token) itself, the
// same way a password sign-in does.
func (s *Service) FinishPasskeyLogin(ctx context.Context, in PasskeyLoginFinishIn) (*User, error) {
	cdBytes, err := b64urlDec(in.ClientDataB64)
	if err != nil {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid client_data_b64"}
	}
	authData, err := b64urlDec(in.AuthDataB64)
	if err != nil {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid auth_data_b64"}
	}
	sig, err := b64urlDec(in.SignatureB64)
	if err != nil || len(sig) == 0 {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid signature"}
	}
	cd, err := s.parseClientData(cdBytes, "webauthn.get")
	if err != nil {
		return nil, err
	}
	_, rpID, err := s.takeWebauthnChallenge(ctx, cd.Challenge, "login")
	if err != nil {
		return nil, err
	}
	ad, err := parseAuthenticatorData(authData, rpID)
	if err != nil {
		return nil, err
	}

	var credRecID, userID uuid.UUID
	var spkiB64 string
	var prevCount int64
	err = s.DB.QueryRow(ctx, `
		SELECT id, user_id, pubkey_spki_b64, sign_count
		FROM webauthn_credentials WHERE cred_id_b64 = $1
	`, strings.TrimSpace(in.CredIDB64)).Scan(&credRecID, &userID, &spkiB64, &prevCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errPasskeyFailed
	}
	if err != nil {
		return nil, err
	}
	spki, err := b64urlDec(spkiB64)
	if err != nil || !verifyAssertionSignature(spki, authData, cdBytes, sig) {
		return nil, errPasskeyFailed
	}

	// The signature counter must go up (WebAuthn §7.2 step 21) unless the
	// authenticator keeps none (zero both times). The update is conditional,
	// so two sign-ins replaying one counter value can't both pass.
	newCount := int64(ad.signCount)
	if (newCount != 0 || prevCount != 0) && newCount <= prevCount {
		return nil, errf(ErrUnauthorized, "passkey sign counter went backwards; the key may have been cloned")
	}
	tag, err := s.DB.Exec(ctx, `UPDATE webauthn_credentials SET sign_count = $1, last_used_at = $2
		WHERE id = $3 AND sign_count = $4`, newCount, time.Now().Unix(), credRecID, prevCount)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errPasskeyFailed
	}

	u, err := s.UserByID(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return nil, errPasskeyFailed
	}
	if err != nil {
		return nil, err
	}
	if u.IsService() {
		return nil, errPasskeyFailed
	}
	if u.DisabledAt != nil {
		return nil, errf(ErrForbidden, "this account has been disabled")
	}
	return u, nil
}

func (s *Service) ListPasskeys(ctx context.Context, a Actor) ([]PasskeyRecord, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	out := []PasskeyRecord{}
	rows, err := s.DB.Query(ctx, `SELECT id, label, cred_id_b64, pubkey_alg, sign_count, created_at, last_used_at FROM webauthn_credentials WHERE user_id = $1 ORDER BY created_at DESC`, a.User.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r PasskeyRecord
		var id uuid.UUID
		if err := rows.Scan(&id, &r.Label, &r.CredIDB64, &r.PubKeyAlg, &r.SignCount, &r.CreatedAt, &r.LastUsedAt); err != nil {
			return nil, err
		}
		r.ID = id.String()
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) DeletePasskey(ctx context.Context, a Actor, id string) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	pid, err := uuid.Parse(strings.TrimSpace(id))
	if err != nil {
		return nil // not one of the caller's: nothing to delete (204, as for any other id)
	}
	_, err = s.DB.Exec(ctx, `DELETE FROM webauthn_credentials WHERE id = $1 AND user_id = $2`, pid, a.User.ID)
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

// IssueDesktopMountToken mints the bearer token the desktop app mounts /dav
// with. It is never more than the credential asking for it: the person must
// be allowed to mount the drive; a token caller's read-only flag, folder
// limit and kind carry over, and it expires with the caller's token or after
// lifetime (the session lifetime), whichever is sooner.
func (s *Service) IssueDesktopMountToken(ctx context.Context, a Actor, label string, lifetime time.Duration) (string, string, time.Time, error) {
	if a.User == nil {
		return "", "", time.Time{}, ErrUnauthorized
	}
	if !a.User.Capabilities.Mount {
		return "", "", time.Time{}, errf(ErrForbidden, "mounting the drive isn't enabled for you; ask an admin")
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = "Desktop Disk Mount"
	}
	if len(label) > 200 {
		label = label[:200]
	}
	if lifetime <= 0 {
		lifetime = DefaultSignInLifetime
	}
	exp := time.Now().Add(lifetime)
	kind, readOnly := "session", false
	var root *uuid.UUID
	if a.Scope != nil {
		readOnly, root = a.Scope.ReadOnly, a.Scope.Root
		if a.Scope.Kind == "api" || a.Scope.Kind == "mount" {
			kind = a.Scope.Kind
		}
		callerExp, err := s.tokenExpiry(ctx, a)
		if err != nil {
			return "", "", time.Time{}, err
		}
		if callerExp != nil && callerExp.Before(exp) {
			exp = *callerExp
		}
	}
	tok, err := s.insertBearerToken(ctx, a.User.ID, label, kind, readOnly, root, exp)
	if err != nil {
		return "", "", time.Time{}, err
	}
	return tok, strings.TrimRight(s.publicBase(), "/") + "/dav", exp, nil
}

func (s *Service) serverPublicURL() string {
	u := strings.TrimRight(strings.TrimSpace(os.Getenv("DRIVE_PUBLIC_URL")), "/")
	if u == "" {
		return "http://127.0.0.1:11446"
	}
	return u
}

// ---- Admin User Management Extensions ----

// AdminSetUserDisabled disables or enables an account. Disabling ends its
// browser sessions at once; its tokens and every sign-in path (password,
// passkey, single sign-on, the drive app) refuse a disabled account.
func (s *Service) AdminSetUserDisabled(ctx context.Context, a Actor, targetID uuid.UUID, disabled bool) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	if err := requireAdmin(a); err != nil {
		return err
	}
	if targetID == a.User.ID {
		return &Error{Code: ErrInvalid, Msg: "cannot disable your own admin account"}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var q string
		if disabled {
			q = `UPDATE users SET disabled_at = coalesce(disabled_at, now()) WHERE id = $1`
		} else {
			q = `UPDATE users SET disabled_at = NULL WHERE id = $1`
		}
		tag, err := tx.Exec(ctx, q, targetID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if disabled {
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, targetID); err != nil {
				return err
			}
		}
		return s.emit(ctx, tx, a, EventIn{Type: "user.updated", Data: map[string]any{"user_id": targetID, "disabled": disabled}})
	})
}

// AdminDeleteUser hard-deletes an account, in one transaction: either the
// account and its tokens, sessions and passkeys all go, or nothing changes.
// An account that files, links or the audit log still refer to can't be
// deleted (409); disable it or remove its access instead.
func (s *Service) AdminDeleteUser(ctx context.Context, a Actor, targetID uuid.UUID) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	if err := requireAdmin(a); err != nil {
		return err
	}
	if targetID == a.User.ID {
		return &Error{Code: ErrInvalid, Msg: "cannot delete your own admin account"}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var email string
		err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, targetID).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		for _, q := range []string{
			`DELETE FROM api_tokens WHERE user_id = $1`,
			`DELETE FROM sessions WHERE user_id = $1`,
			`DELETE FROM webauthn_credentials WHERE user_id = $1`,
			`DELETE FROM users WHERE id = $1`,
		} {
			if _, err := tx.Exec(ctx, q, targetID); err != nil {
				if isForeignKey(err) {
					return errf(ErrConflict, "this account still has files, links or recorded activity on the drive; disable it or remove its access instead")
				}
				return err
			}
		}
		return s.emit(ctx, tx, a, EventIn{Type: "user.removed", Data: map[string]any{"user_id": targetID, "email": email, "reason": "account deleted"}})
	})
}
