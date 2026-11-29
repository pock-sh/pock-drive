package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"

	"github.com/pock-sh/pock-drive/api/internal/db"
)

// ---- Byte-for-Byte Go Twin of pock-sh/pock-crypto-core (`src/federation.rs` + `src/p2p.rs`) ----

func b64urlEnc(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func b64urlDec(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
}

// ServerIDFromPubKey matches `pock_core::federation::server_id_from_pubkey` byte-for-byte.
func ServerIDFromPubKey(pub ed25519.PublicKey) string {
	h := sha256.New()
	h.Write([]byte("pock-server-id-v1\n"))
	h.Write(pub)
	enc := b64urlEnc(h.Sum(nil))
	return "pock_srv_" + enc[:22]
}

// ServerDocument is served publicly at `/.well-known/pock-server.json`.
type ServerDocument struct {
	V             int      `json:"v"`
	ServerID      string   `json:"server_id"`
	SignPubKey    string   `json:"sign_pubkey"`
	DisplayName   string   `json:"display_name"`
	EndpointURL   string   `json:"endpoint_url"`
	AuthProviders []string `json:"auth_providers"`
	IssuedAt      int64    `json:"issued_at"`
	Sig           string   `json:"sig"`
}

func canonicalServerDocBytes(doc *ServerDocument) []byte {
	provs := append([]string(nil), doc.AuthProviders...)
	sort.Strings(provs)
	return []byte(fmt.Sprintf("pock-server-doc-v1\n%d\n%s\n%s\n%s\n%s\n%s\n%d",
		doc.V, doc.ServerID, doc.SignPubKey, doc.DisplayName, doc.EndpointURL,
		strings.Join(provs, ","), doc.IssuedAt))
}

func VerifyServerDocument(doc *ServerDocument) (ed25519.PublicKey, error) {
	if doc == nil || doc.V != 1 {
		return nil, errors.New("unsupported server document version")
	}
	pk, err := b64urlDec(doc.SignPubKey)
	if err != nil || len(pk) != ed25519.PublicKeySize {
		return nil, errors.New("invalid server sign_pubkey")
	}
	pub := ed25519.PublicKey(pk)
	if ServerIDFromPubKey(pub) != doc.ServerID {
		return nil, errors.New("server_id does not match sign_pubkey")
	}
	sig, err := b64urlDec(doc.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, errors.New("invalid server doc signature")
	}
	if !ed25519.Verify(pub, canonicalServerDocBytes(doc), sig) {
		return nil, errors.New("server document signature verification failed")
	}
	return pub, nil
}

// IdentityAssertion matches `pock_core::federation::IdentityAssertion`.
type IdentityAssertion struct {
	V           int    `json:"v"`
	Iss         string `json:"iss"`
	Aud         string `json:"aud"`
	Sub         string `json:"sub"`
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name"`
	Nonce       string `json:"nonce"`
	Iat         int64  `json:"iat"`
	Exp         int64  `json:"exp"`
	Sig         string `json:"sig"`
}

func canonicalAssertionBytes(a *IdentityAssertion) []byte {
	return []byte(fmt.Sprintf("pock-fed-assert-v1\n%d\n%s\n%s\n%s\n%s\n%s\n%s\n%d\n%d",
		a.V, a.Iss, a.Aud, a.Sub, a.Handle, a.DisplayName, a.Nonce, a.Iat, a.Exp))
}

func VerifyIdentityAssertion(a *IdentityAssertion, issuerPub ed25519.PublicKey, expectedAud string, now int64) error {
	if a == nil || a.V != 1 {
		return errors.New("unsupported assertion version")
	}
	if a.Iss != ServerIDFromPubKey(issuerPub) || a.Aud != expectedAud {
		return errors.New("assertion issuer or audience mismatch")
	}
	if now > a.Exp+30 || now+60 < a.Iat {
		return errors.New("assertion expired or not yet valid")
	}
	sig, err := b64urlDec(a.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("invalid assertion signature")
	}
	if !ed25519.Verify(issuerPub, canonicalAssertionBytes(a), sig) {
		return errors.New("assertion signature verification failed")
	}
	return nil
}

// DeviceCertificate matches `pock_core::federation::DeviceCertificate`.
type DeviceCertificate struct {
	V                int    `json:"v"`
	Iss              string `json:"iss"`
	UserSub          string `json:"user_sub"`
	Handle           string `json:"handle"`
	DeviceID         string `json:"device_id"`
	DeviceSignPubKey string `json:"device_sign_pubkey"`
	DeviceKemPubKey  string `json:"device_kem_pubkey"`
	Iat              int64  `json:"iat"`
	Exp              int64  `json:"exp"`
	Sig              string `json:"sig"`
}

func canonicalDeviceCertBytes(c *DeviceCertificate) []byte {
	return []byte(fmt.Sprintf("pock-device-cert-v1\n%d\n%s\n%s\n%s\n%s\n%s\n%s\n%d\n%d",
		c.V, c.Iss, c.UserSub, c.Handle, c.DeviceID, c.DeviceSignPubKey, c.DeviceKemPubKey, c.Iat, c.Exp))
}

func canonicalS2SBytes(method, reqPath, bodySHA256Hex string, ts int64, nonce string) []byte {
	return []byte(fmt.Sprintf("pock-s2s-v1\n%s\n%s\n%s\n%d\n%s",
		strings.ToUpper(method), reqPath, bodySHA256Hex, ts, nonce))
}

// ---- Zero-Knowledge POCKBKP\x01 Mutual Backup Envelopes (matches pock-core/src/p2p.rs) ----

var backupBlobMagic = []byte("POCKBKP\x01")

func deriveMutualBackupKey(serverSeed []byte) []byte {
	r := hkdf.New(sha256.New, serverSeed, nil, []byte("pock/mutual-backup-master/v1"))
	key := make([]byte, chacha20poly1305.KeySize)
	_, _ = io.ReadFull(r, key)
	return key
}

func SealMutualBackupBlob(key []byte, ownerServerID, relPath string, plaintext []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	aad := []byte(fmt.Sprintf("pock-mutual-backup-v1\n%s\n%s", ownerServerID, relPath))
	ct := aead.Seal(nonce, nonce, plaintext, aad)
	out := make([]byte, 0, len(backupBlobMagic)+len(ct))
	out = append(out, backupBlobMagic...)
	out = append(out, ct...)
	return out, nil
}

func OpenMutualBackupBlob(key []byte, ownerServerID, relPath string, blob []byte) ([]byte, error) {
	if len(blob) < len(backupBlobMagic)+chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead || !bytes.Equal(blob[:8], backupBlobMagic) {
		return nil, errors.New("not a POCKBKP v1 blob")
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	body := blob[8:]
	nonce := body[:chacha20poly1305.NonceSizeX]
	ct := body[chacha20poly1305.NonceSizeX:]
	aad := []byte(fmt.Sprintf("pock-mutual-backup-v1\n%s\n%s", ownerServerID, relPath))
	return aead.Open(nil, nonce, ct, aad)
}

// ---- Persistent Server Identity Keypair ----

var serverKeyMu sync.Mutex
var serverPrivKey ed25519.PrivateKey
var serverDisplayNameCache string

func serverKeyPath() string {
	dir := strings.TrimSpace(os.Getenv("DRIVE_DATA_DIR"))
	if dir == "" {
		dir = "/Users/harrison/code/pock-drive/.local/live-data"
	}
	_ = os.MkdirAll(dir, 0o755)
	return filepath.Join(dir, "server.ed25519.key")
}

func (s *Service) ServerKeypair() (ed25519.PrivateKey, ed25519.PublicKey, string, error) {
	serverKeyMu.Lock()
	defer serverKeyMu.Unlock()
	if len(serverPrivKey) == ed25519.PrivateKeySize {
		pub := serverPrivKey.Public().(ed25519.PublicKey)
		return serverPrivKey, pub, ServerIDFromPubKey(pub), nil
	}
	kp := serverKeyPath()
	if raw, err := os.ReadFile(kp); err == nil {
		if seed, derr := hex.DecodeString(strings.TrimSpace(string(raw))); derr == nil && len(seed) == ed25519.SeedSize {
			serverPrivKey = ed25519.NewKeyFromSeed(seed)
			pub := serverPrivKey.Public().(ed25519.PublicKey)
			return serverPrivKey, pub, ServerIDFromPubKey(pub), nil
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, "", err
	}
	_ = os.WriteFile(kp, []byte(hex.EncodeToString(priv.Seed())+"\n"), 0o600)
	serverPrivKey = priv
	return priv, pub, ServerIDFromPubKey(pub), nil
}

// ---- Domain Types for API / UI ----

type MailProviderConfig struct {
	Provider    string `json:"provider"` // none | smtp | cloudflare | resend | webhook
	FromAddress string `json:"from_address,omitempty"`
	Endpoint    string `json:"endpoint,omitempty"`
	Configured  bool   `json:"configured"`
}

type AuthProvidersOut struct {
	Providers  []string           `json:"providers"` // local | oidc | federation | passkey
	Local      bool               `json:"local"`
	OIDC       bool               `json:"oidc"`
	Federation bool               `json:"federation"`
	Mail       MailProviderConfig `json:"mail"`
}

type UserInviteOut struct {
	Code      string `json:"code"`
	Role      string `json:"role"`
	Note      string `json:"note,omitempty"`
	InviteURL string `json:"invite_url"`
	ExpiresAt int64  `json:"expires_at"`
	UsedBy    string `json:"used_by,omitempty"`
}

type PeerServer struct {
	ServerID    string `json:"server_id"`
	SignPubKey  string `json:"sign_pubkey"`
	DisplayName string `json:"display_name"`
	EndpointURL string `json:"endpoint_url"`
	TrustLevel  string `json:"trust_level"` // trusted | restricted | revoked
	QuotaBytes  int64  `json:"quota_bytes"`
	UsedBytes   int64  `json:"used_bytes"`
	LastSeenAt  int64  `json:"last_seen_at"`
	CreatedAt   int64  `json:"created_at"`
	GrantsCount int    `json:"grants_count"`
}

type PeerInviteOut struct {
	Code      string `json:"code"`
	URI       string `json:"uri"`
	ExpiresAt int64  `json:"expires_at"`
}

type PeerFolderGrant struct {
	ID           string `json:"id"`
	PeerServerID string `json:"peer_server_id"`
	PeerName     string `json:"peer_name,omitempty"`
	ScopeType    string `json:"scope_type"` // peer_server | federated_user
	PrincipalSub string `json:"principal_sub,omitempty"`
	Mount        string `json:"mount"`
	RelPath      string `json:"rel_path"`
	FolderID     string `json:"folder_id"`
	FolderLabel  string `json:"folder_label"`
	Role         string `json:"role"` // viewer | contributor | backup_target
	QuotaBytes   int64  `json:"quota_bytes"`
	CreatedAt    int64  `json:"created_at"`
}

type MutualBackupJob struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	SourceMount          string `json:"source_mount"`
	SourceRel            string `json:"source_rel"`
	SourceFolderID       string `json:"source_folder_id"`
	PeerServerID         string `json:"peer_server_id"`
	PeerName             string `json:"peer_name,omitempty"`
	TargetSubdir         string `json:"target_subdir"`
	Encrypted            bool   `json:"encrypted"`
	Status               string `json:"status"` // idle | running | done | failed
	LastRunAt            int64  `json:"last_run_at"`
	FilesSynced          int    `json:"files_synced"`
	BytesSynced          int64  `json:"bytes_synced"`
	LastMessage          string `json:"last_message,omitempty"`
	ScheduleIntervalMins int    `json:"schedule_interval_mins"`
}

type P2PTransferSession struct {
	ID             string             `json:"id"`
	Code           string             `json:"code"`
	SenderHandle   string             `json:"sender_handle"`
	SenderServerID string             `json:"sender_server_id"`
	SenderCert     *DeviceCertificate `json:"sender_cert,omitempty"`
	ReceiverHandle string             `json:"receiver_handle,omitempty"`
	ReceiverCert   *DeviceCertificate `json:"receiver_cert,omitempty"`
	FileName       string             `json:"file_name"`
	FileSize       int64              `json:"file_size"`
	KemCiphertext  string             `json:"kem_ciphertext,omitempty"`
	OfferSDP       string             `json:"offer_sdp,omitempty"`
	AnswerSDP      string             `json:"answer_sdp,omitempty"`
	IceCandidates  []string           `json:"ice_candidates"`
	Status         string             `json:"status"` // waiting | answered | connected | completed | failed | cancelled
	CreatedAt      int64              `json:"created_at"`
	ExpiresAt      int64              `json:"expires_at"`
	// ClaimToken is set only in the answer to the signal that claimed the
	// session: the receiver's credential for later signals.
	ClaimToken string `json:"claim_token,omitempty"`

	senderUserID   string
	receiverUserID string
	claimHash      string
}

type FederationOverviewOut struct {
	Server      ServerDocument       `json:"server"`
	Auth        AuthProvidersOut     `json:"auth"`
	Peers       []PeerServer         `json:"peers"`
	Grants      []PeerFolderGrant    `json:"grants"`
	Backups     []MutualBackupJob    `json:"backups"`
	Invites     []UserInviteOut      `json:"invites"`
	P2PSessions []P2PTransferSession `json:"p2p_sessions"`
}

// ---- SQLite Schema ----

// schemaFlag records, per database, that a group of federation tables is in
// place. It is kept per pool rather than per process: one process can hold
// several databases (the tests do), and one being ready says nothing about
// another.
type schemaFlag struct{ m sync.Map }

func (f *schemaFlag) Load(p *db.Pool) bool { _, ok := f.m.Load(p); return ok }
func (f *schemaFlag) Store(p *db.Pool)     { f.m.Store(p, true) }

var fedSchemaReady schemaFlag

var fedSchemaMu sync.Mutex

func (s *Service) ensureFederationSchema(ctx context.Context) error {
	if fedSchemaReady.Load(s.DB) {
		return nil
	}
	if s.DB == nil || !s.DB.IsSQLite() {
		return nil
	}
	// Fast read-only check: if every table (and the newest p2p_sessions
	// columns) already exists, never acquire a SQLite write lock.
	var cnt, cols int
	if s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('federation_settings','peer_servers','peer_invites','federation_nonces','federation_s2s_nonces','peer_folder_grants','mutual_backups','auth_invites','p2p_sessions')`).Scan(&cnt) == nil && cnt >= 9 &&
		s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM pragma_table_info('p2p_sessions') WHERE name IN ('sender_user_id','receiver_user_id','claim_hash')`).Scan(&cols) == nil && cols >= 3 {
		fedSchemaReady.Store(s.DB)
		return nil
	}
	fedSchemaMu.Lock()
	defer fedSchemaMu.Unlock()
	if fedSchemaReady.Load(s.DB) {
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS federation_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS peer_servers (
			server_id TEXT PRIMARY KEY,
			sign_pubkey TEXT NOT NULL,
			display_name TEXT NOT NULL,
			endpoint_url TEXT NOT NULL,
			trust_level TEXT NOT NULL DEFAULT 'trusted',
			quota_bytes INTEGER NOT NULL DEFAULT 0,
			used_bytes INTEGER NOT NULL DEFAULT 0,
			last_seen_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS peer_invites (
			code TEXT PRIMARY KEY,
			created_by TEXT NOT NULL DEFAULT '',
			expires_at INTEGER NOT NULL,
			used_by_server TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS federation_nonces (
			nonce TEXT PRIMARY KEY,
			expires_at INTEGER NOT NULL
		)`,
		// Nonces of signed server-to-server requests, kept for the signature's
		// validity window so a captured request can't be replayed.
		`CREATE TABLE IF NOT EXISTS federation_s2s_nonces (
			peer_id TEXT NOT NULL,
			nonce TEXT NOT NULL,
			expires_at INTEGER NOT NULL,
			PRIMARY KEY (peer_id, nonce)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_s2s_nonces_exp ON federation_s2s_nonces(expires_at)`,
		`CREATE TABLE IF NOT EXISTS peer_folder_grants (
			id TEXT PRIMARY KEY,
			peer_server_id TEXT NOT NULL,
			scope_type TEXT NOT NULL DEFAULT 'peer_server',
			principal_sub TEXT NOT NULL DEFAULT '',
			mount TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'viewer',
			quota_bytes INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_peer_grants_peer ON peer_folder_grants(peer_server_id)`,
		`CREATE TABLE IF NOT EXISTS mutual_backups (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			source_mount TEXT NOT NULL,
			source_rel TEXT NOT NULL,
			peer_server_id TEXT NOT NULL,
			target_subdir TEXT NOT NULL,
			encrypted INTEGER NOT NULL DEFAULT 1,
			status TEXT NOT NULL DEFAULT 'idle',
			last_run_at INTEGER NOT NULL DEFAULT 0,
			files_synced INTEGER NOT NULL DEFAULT 0,
			bytes_synced INTEGER NOT NULL DEFAULT 0,
			last_message TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS auth_invites (
			code TEXT PRIMARY KEY,
			role TEXT NOT NULL DEFAULT 'member',
			note TEXT NOT NULL DEFAULT '',
			created_by TEXT NOT NULL DEFAULT '',
			expires_at INTEGER NOT NULL,
			used_by TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS p2p_sessions (
			id TEXT PRIMARY KEY,
			code TEXT NOT NULL,
			sender_handle TEXT NOT NULL,
			sender_server_id TEXT NOT NULL,
			sender_cert_json TEXT NOT NULL DEFAULT '',
			receiver_handle TEXT NOT NULL DEFAULT '',
			receiver_cert_json TEXT NOT NULL DEFAULT '',
			file_name TEXT NOT NULL,
			file_size INTEGER NOT NULL DEFAULT 0,
			kem_ciphertext TEXT NOT NULL DEFAULT '',
			offer_sdp TEXT NOT NULL DEFAULT '',
			answer_sdp TEXT NOT NULL DEFAULT '',
			ice_json TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'waiting',
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			sender_user_id TEXT NOT NULL DEFAULT '',
			receiver_user_id TEXT NOT NULL DEFAULT '',
			claim_hash TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_p2p_code ON p2p_sessions(code)`,
	}
	for _, stmt := range stmts {
		if _, err := s.DB.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	// Columns added after the table first shipped: who sent the session, who
	// claimed it, and the hash of the receiver's claim token.
	for _, col := range []string{"sender_user_id", "receiver_user_id", "claim_hash"} {
		var n int
		if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM pragma_table_info('p2p_sessions') WHERE name = $1`, col).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := s.DB.Exec(ctx, `ALTER TABLE p2p_sessions ADD COLUMN `+col+` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	fedSchemaReady.Store(s.DB)
	return nil
}

// ---- Server Identity Document & Settings ----

func (s *Service) ServerDisplayName(ctx context.Context) string {
	if s.DB != nil && s.DB.IsSQLite() {
		_ = s.ensureFederationSchema(ctx)
		var v string
		if s.DB.QueryRow(ctx, `SELECT value FROM federation_settings WHERE key = 'display_name'`).Scan(&v) == nil && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if env := strings.TrimSpace(os.Getenv("DRIVE_SERVER_NAME")); env != "" {
		return env
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return "Pock Drive (" + strings.TrimSuffix(h, ".local") + ")"
	}
	return "Pock Drive"
}

func (s *Service) SetServerDisplayName(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return &Error{Code: ErrInvalid, Msg: "display name must be 1..80 chars"}
	}
	_ = s.ensureFederationSchema(ctx)
	_, err := s.DB.Exec(ctx, `
		INSERT INTO federation_settings (key, value, updated_at) VALUES ('display_name', $1, $2)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, name, time.Now().Unix())
	return err
}

func (s *Service) AuthProvidersInfo(ctx context.Context) AuthProvidersOut {
	_ = s.ensureFederationSchema(ctx)
	oidcOn := strings.TrimSpace(os.Getenv("DRIVE_OIDC_ISSUER")) != ""
	provs := []string{"local", "federation"}
	if oidcOn {
		provs = append(provs, "oidc")
	}
	mail := MailProviderConfig{Provider: "none"}
	if s.DB != nil && s.DB.IsSQLite() {
		var raw string
		if s.DB.QueryRow(ctx, `SELECT value FROM federation_settings WHERE key = 'mail_config'`).Scan(&raw) == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), &mail)
		}
	}
	if mail.Provider == "" {
		mail.Provider = "none"
	}
	mail.Configured = mail.Provider != "none" && mail.FromAddress != ""
	return AuthProvidersOut{
		Providers:  provs,
		Local:      true,
		OIDC:       oidcOn,
		Federation: true,
		Mail:       mail,
	}
}

func (s *Service) UpdateMailConfig(ctx context.Context, cfg MailProviderConfig) error {
	_ = s.ensureFederationSchema(ctx)
	if cfg.Provider == "" {
		cfg.Provider = "none"
	}
	cfg.Configured = cfg.Provider != "none" && strings.TrimSpace(cfg.FromAddress) != ""
	b, _ := json.Marshal(cfg)
	_, err := s.DB.Exec(ctx, `
		INSERT INTO federation_settings (key, value, updated_at) VALUES ('mail_config', $1, $2)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, string(b), time.Now().Unix())
	return err
}

func (s *Service) SignedServerDocument(ctx context.Context) (*ServerDocument, error) {
	priv, pub, sid, err := s.ServerKeypair()
	if err != nil {
		return nil, err
	}
	authInfo := s.AuthProvidersInfo(ctx)
	endpoint := strings.TrimRight(s.PublicURL, "/")
	if endpoint == "" {
		endpoint = "http://127.0.0.1:11446"
	}
	doc := &ServerDocument{
		V:             1,
		ServerID:      sid,
		SignPubKey:    b64urlEnc(pub),
		DisplayName:   s.ServerDisplayName(ctx),
		EndpointURL:   endpoint,
		AuthProviders: authInfo.Providers,
		IssuedAt:      time.Now().Unix(),
	}
	sig := ed25519.Sign(priv, canonicalServerDocBytes(doc))
	doc.Sig = b64urlEnc(sig)
	return doc, nil
}

// ---- Admin User Invite Links (Zero-Email Onboarding) ----

func fedRandomToken(n int) string {
	b := make([]byte, n)
	_, _ = io.ReadFull(rand.Reader, b)
	return b64urlEnc(b)
}

func (s *Service) CreateUserInvite(ctx context.Context, a Actor, role, note string, ttlHours int) (*UserInviteOut, error) {
	_ = s.ensureFederationSchema(ctx)
	if role != "admin" && role != "member" && role != "guest" {
		role = "member"
	}
	if ttlHours <= 0 || ttlHours > 720 {
		ttlHours = 72
	}
	code := fedRandomToken(18)
	exp := time.Now().Add(time.Duration(ttlHours) * time.Hour).Unix()
	by := ""
	if a.User != nil {
		by = a.User.ID.String()
	}
	_, err := s.DB.Exec(ctx, `
		INSERT INTO auth_invites (code, role, note, created_by, expires_at, used_by)
		VALUES ($1, $2, $3, $4, $5, '')
	`, code, role, strings.TrimSpace(note), by, exp)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(s.PublicURL, "/")
	return &UserInviteOut{
		Code:      code,
		Role:      role,
		Note:      strings.TrimSpace(note),
		InviteURL: base + "/invite/" + code,
		ExpiresAt: exp,
	}, nil
}

func (s *Service) AcceptUserInvite(ctx context.Context, code, username, name, passwordHash string) (*User, string, error) {
	_ = s.ensureFederationSchema(ctx)
	code = strings.TrimSpace(code)
	username = strings.ToLower(strings.TrimSpace(username))
	if code == "" || len(username) < 2 {
		return nil, "", &Error{Code: ErrInvalid, Msg: "invite code and username required"}
	}
	var role, usedBy string
	var exp int64
	if err := s.DB.QueryRow(ctx, `SELECT role, expires_at, used_by FROM auth_invites WHERE code = $1`, code).Scan(&role, &exp, &usedBy); err != nil {
		return nil, "", &Error{Code: ErrNotFound, Msg: "invite not found"}
	}
	if usedBy != "" || time.Now().Unix() > exp {
		return nil, "", &Error{Code: ErrInvalid, Msg: "invite expired or already used"}
	}
	email := username + "@local.drive"
	u, err := s.UpsertUser(ctx, Identity{
		Subject:  "local:" + username,
		Username: username,
		Email:    email,
		Name:     strings.TrimSpace(name),
		IsStaff:  role != "guest",
		BaseRole: role,
	})
	if err != nil {
		return nil, "", err
	}
	_, _ = s.DB.Exec(ctx, `UPDATE users SET password_hash = $1 WHERE id = $2`, passwordHash, u.ID)
	_, _ = s.DB.Exec(ctx, `UPDATE auth_invites SET used_by = $1 WHERE code = $2`, u.ID.String(), code)
	rawTok, err := s.issueBearerToken(ctx, u.ID, "Invite login ("+username+")")
	if err != nil {
		return u, "", err
	}
	return u, rawTok, nil
}

// ---- Server Peering (TOFU + Mutual Signed Handshake) ----

func (s *Service) CreatePeerInvite(ctx context.Context, a Actor, ttlHours int) (*PeerInviteOut, error) {
	_ = s.ensureFederationSchema(ctx)
	doc, err := s.SignedServerDocument(ctx)
	if err != nil {
		return nil, err
	}
	if ttlHours <= 0 || ttlHours > 720 {
		ttlHours = 48
	}
	code := fedRandomToken(20)
	exp := time.Now().Add(time.Duration(ttlHours) * time.Hour).Unix()
	by := ""
	if a.User != nil {
		by = a.User.ID.String()
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO peer_invites (code, created_by, expires_at, used_by_server) VALUES ($1,$2,$3,'')`, code, by, exp)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("url", doc.EndpointURL)
	q.Set("code", code)
	q.Set("pk", doc.SignPubKey)
	q.Set("name", doc.DisplayName)
	return &PeerInviteOut{
		Code:      code,
		URI:       "pock-peer://" + doc.ServerID + "?" + q.Encode(),
		ExpiresAt: exp,
	}, nil
}

func parsePeerURI(raw string) (endpoint, code, expectedPK string) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "pock-peer://") {
		if u, err := url.Parse(raw); err == nil {
			q := u.Query()
			return strings.TrimRight(q.Get("url"), "/"), q.Get("code"), q.Get("pk")
		}
	}
	return strings.TrimRight(raw, "/"), "", ""
}

var fedHTTP = &http.Client{Timeout: 15 * time.Second}

func fetchRemoteServerDoc(ctx context.Context, endpoint string) (*ServerDocument, ed25519.PublicKey, error) {
	u := strings.TrimRight(endpoint, "/") + "/.well-known/pock-server.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := fedHTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, nil, fmt.Errorf("remote discovery returned HTTP %d", resp.StatusCode)
	}
	var doc ServerDocument
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, nil, err
	}
	pub, err := VerifyServerDocument(&doc)
	if err != nil {
		return nil, nil, err
	}
	return &doc, pub, nil
}

// ConnectPeerServer verifies a remote server's signed .well-known document, pins its Ed25519 key,
// and optionally completes mutual registration via an invite code.
func (s *Service) ConnectPeerServer(ctx context.Context, uriOrURL, inviteCode string) (*PeerServer, error) {
	_ = s.ensureFederationSchema(ctx)
	ep, parsedCode, expectedPK := parsePeerURI(uriOrURL)
	if inviteCode == "" {
		inviteCode = parsedCode
	}
	if ep == "" {
		return nil, &Error{Code: ErrInvalid, Msg: "peer URL or pock-peer:// URI required"}
	}

	remoteDoc, _, err := fetchRemoteServerDoc(ctx, ep)
	if err != nil {
		return nil, &Error{Code: ErrInvalid, Msg: "could not verify remote server identity: " + err.Error()}
	}
	if expectedPK != "" && remoteDoc.SignPubKey != expectedPK {
		return nil, &Error{Code: ErrForbidden, Msg: "remote server public key does not match invite pin"}
	}
	_, _, myID, _ := s.ServerKeypair()
	if remoteDoc.ServerID == myID {
		return nil, &Error{Code: ErrInvalid, Msg: "cannot peer a server with itself"}
	}

	// If an invite code was provided, register our signed ServerDocument on the remote server too (mutual trust!)
	if inviteCode != "" {
		myDoc, err := s.SignedServerDocument(ctx)
		if err != nil {
			return nil, err
		}
		payload, _ := json.Marshal(map[string]any{
			"invite_code": inviteCode,
			"server_doc":  myDoc,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep+"/api/v1/federation/register-peer", bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := fedHTTP.Do(req)
		if err != nil {
			return nil, &Error{Code: ErrInvalid, Msg: "mutual registration failed: " + err.Error()}
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
			return nil, &Error{Code: ErrForbidden, Msg: "remote rejected peer invite: " + strings.TrimSpace(string(b))}
		}
	}

	now := time.Now().Unix()
	_, err = s.DB.Exec(ctx, `
		INSERT INTO peer_servers (server_id, sign_pubkey, display_name, endpoint_url, trust_level, quota_bytes, used_bytes, last_seen_at, created_at)
		VALUES ($1, $2, $3, $4, 'trusted', 0, 0, $5, $5)
		ON CONFLICT(server_id) DO UPDATE SET
			display_name = excluded.display_name,
			endpoint_url = excluded.endpoint_url,
			last_seen_at = excluded.last_seen_at
	`, remoteDoc.ServerID, remoteDoc.SignPubKey, remoteDoc.DisplayName, ep, now)
	if err != nil {
		return nil, err
	}
	return &PeerServer{
		ServerID:    remoteDoc.ServerID,
		SignPubKey:  remoteDoc.SignPubKey,
		DisplayName: remoteDoc.DisplayName,
		EndpointURL: ep,
		TrustLevel:  "trusted",
		LastSeenAt:  now,
		CreatedAt:   now,
	}, nil
}

// AcceptPeerRegistration handles POST /api/v1/federation/register-peer from a remote server with a valid invite code.
func (s *Service) AcceptPeerRegistration(ctx context.Context, inviteCode string, remoteDoc *ServerDocument) (*ServerDocument, error) {
	_ = s.ensureFederationSchema(ctx)
	inviteCode = strings.TrimSpace(inviteCode)
	if inviteCode == "" || remoteDoc == nil {
		return nil, &Error{Code: ErrInvalid, Msg: "invite_code and server_doc required"}
	}
	if _, err := VerifyServerDocument(remoteDoc); err != nil {
		return nil, &Error{Code: ErrForbidden, Msg: "invalid server_doc signature: " + err.Error()}
	}
	var exp int64
	var usedBy string
	if err := s.DB.QueryRow(ctx, `SELECT expires_at, used_by_server FROM peer_invites WHERE code = $1`, inviteCode).Scan(&exp, &usedBy); err != nil {
		return nil, &Error{Code: ErrNotFound, Msg: "peer invite not found"}
	}
	if usedBy != "" && usedBy != remoteDoc.ServerID {
		return nil, &Error{Code: ErrForbidden, Msg: "peer invite already redeemed"}
	}
	if time.Now().Unix() > exp {
		return nil, &Error{Code: ErrInvalid, Msg: "peer invite expired"}
	}
	now := time.Now().Unix()
	_, err := s.DB.Exec(ctx, `
		INSERT INTO peer_servers (server_id, sign_pubkey, display_name, endpoint_url, trust_level, quota_bytes, used_bytes, last_seen_at, created_at)
		VALUES ($1, $2, $3, $4, 'trusted', 0, 0, $5, $5)
		ON CONFLICT(server_id) DO UPDATE SET
			display_name = excluded.display_name,
			endpoint_url = excluded.endpoint_url,
			last_seen_at = excluded.last_seen_at
	`, remoteDoc.ServerID, remoteDoc.SignPubKey, remoteDoc.DisplayName, strings.TrimRight(remoteDoc.EndpointURL, "/"), now)
	if err != nil {
		return nil, err
	}
	_, _ = s.DB.Exec(ctx, `UPDATE peer_invites SET used_by_server = $1 WHERE code = $2`, remoteDoc.ServerID, inviteCode)
	return s.SignedServerDocument(ctx)
}

func (s *Service) UpdatePeerServer(ctx context.Context, serverID, trustLevel string, quotaBytes int64) error {
	_ = s.ensureFederationSchema(ctx)
	if trustLevel != "trusted" && trustLevel != "restricted" && trustLevel != "revoked" {
		return &Error{Code: ErrInvalid, Msg: "trust_level must be trusted, restricted, or revoked"}
	}
	_, err := s.DB.Exec(ctx, `UPDATE peer_servers SET trust_level = $1, quota_bytes = $2 WHERE server_id = $3`, trustLevel, quotaBytes, serverID)
	return err
}

func (s *Service) DeletePeerServer(ctx context.Context, serverID string) error {
	_ = s.ensureFederationSchema(ctx)
	_, _ = s.DB.Exec(ctx, `DELETE FROM peer_folder_grants WHERE peer_server_id = $1`, serverID)
	_, err := s.DB.Exec(ctx, `DELETE FROM peer_servers WHERE server_id = $1`, serverID)
	return err
}

// ---- Cross-Server User Authentication (Challenge -> Signed Assertion -> Exchange for Bearer Token) ----

func (s *Service) IssueFederationChallenge(ctx context.Context) (nonce, serverID, displayName string, expiresAt int64, err error) {
	_ = s.ensureFederationSchema(ctx)
	_, _, sid, err := s.ServerKeypair()
	if err != nil {
		return "", "", "", 0, err
	}
	nonce = fedRandomToken(24)
	expiresAt = time.Now().Add(90 * time.Second).Unix()
	_, _ = s.DB.Exec(ctx, `DELETE FROM federation_nonces WHERE expires_at < $1`, time.Now().Unix())
	_, err = s.DB.Exec(ctx, `INSERT INTO federation_nonces (nonce, expires_at) VALUES ($1, $2)`, nonce, expiresAt)
	return nonce, sid, s.ServerDisplayName(ctx), expiresAt, err
}

func (s *Service) MintIdentityAssertion(ctx context.Context, a Actor, targetServerID, nonce string) (*IdentityAssertion, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	targetServerID = strings.TrimSpace(targetServerID)
	nonce = strings.TrimSpace(nonce)
	if targetServerID == "" || nonce == "" {
		return nil, &Error{Code: ErrInvalid, Msg: "target_server_id and nonce required"}
	}
	priv, _, myID, err := s.ServerKeypair()
	if err != nil {
		return nil, err
	}
	handle := a.User.Username
	if handle == "" {
		handle = a.User.Email
	}
	if handle == "" {
		handle = a.User.ID.String()
	}
	disp := a.User.Name
	if disp == "" {
		disp = handle
	}
	now := time.Now().Unix()
	asrt := &IdentityAssertion{
		V:           1,
		Iss:         myID,
		Aud:         targetServerID,
		Sub:         a.User.ID.String(),
		Handle:      handle,
		DisplayName: disp,
		Nonce:       nonce,
		Iat:         now,
		Exp:         now + 60,
	}
	sig := ed25519.Sign(priv, canonicalAssertionBytes(asrt))
	asrt.Sig = b64urlEnc(sig)
	return asrt, nil
}

func (s *Service) issueBearerToken(ctx context.Context, userID uuid.UUID, name string) (string, error) {
	raw := "odt_" + fedRandomToken(30)
	tokID := newID()
	_, err := s.DB.Exec(ctx, `
		INSERT INTO api_tokens (id, user_id, name, token_hash, prefix, read_only, kind)
		VALUES ($1, $2, $3, $4, $5, 0, 'federated')
	`, tokID, userID, name, hashToken(raw), raw[:10])
	if err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Service) ExchangeFederationAssertion(ctx context.Context, asrt *IdentityAssertion) (token string, u *User, doc *ServerDocument, err error) {
	_ = s.ensureFederationSchema(ctx)
	if asrt == nil {
		return "", nil, nil, &Error{Code: ErrInvalid, Msg: "assertion required"}
	}
	_, _, myID, err := s.ServerKeypair()
	if err != nil {
		return "", nil, nil, err
	}
	// Verify peer is trusted and pinned
	var pubB64, peerName, trustLevel string
	if err := s.DB.QueryRow(ctx, `SELECT sign_pubkey, display_name, trust_level FROM peer_servers WHERE server_id = $1`, asrt.Iss).Scan(&pubB64, &peerName, &trustLevel); err != nil {
		return "", nil, nil, &Error{Code: ErrForbidden, Msg: "home server is not a trusted peer of this drive"}
	}
	if trustLevel == "revoked" {
		return "", nil, nil, &Error{Code: ErrForbidden, Msg: "peer trust has been revoked"}
	}
	pubRaw, derr := b64urlDec(pubB64)
	if derr != nil || len(pubRaw) != ed25519.PublicKeySize {
		return "", nil, nil, &Error{Code: ErrForbidden, Msg: "corrupted peer pubkey"}
	}
	now := time.Now().Unix()
	if err := VerifyIdentityAssertion(asrt, ed25519.PublicKey(pubRaw), myID, now); err != nil {
		return "", nil, nil, &Error{Code: ErrForbidden, Msg: "assertion verification failed: " + err.Error()}
	}
	// Consume single-use challenge nonce
	var nonceExp int64
	if err := s.DB.QueryRow(ctx, `SELECT expires_at FROM federation_nonces WHERE nonce = $1`, asrt.Nonce).Scan(&nonceExp); err != nil || now > nonceExp {
		return "", nil, nil, &Error{Code: ErrForbidden, Msg: "challenge nonce expired or already used"}
	}
	_, _ = s.DB.Exec(ctx, `DELETE FROM federation_nonces WHERE nonce = $1`, asrt.Nonce)
	_, _ = s.DB.Exec(ctx, `UPDATE peer_servers SET last_seen_at = $1 WHERE server_id = $2`, now, asrt.Iss)

	// Upsert federated shadow user
	subj := "pock:" + asrt.Iss + ":" + asrt.Sub
	email := strings.ToLower(strings.ReplaceAll(asrt.Handle, " ", "_")) + "@" + asrt.Iss + ".pock.peer"
	disp := asrt.DisplayName
	if peerName != "" {
		disp = fmt.Sprintf("%s (%s)", asrt.DisplayName, peerName)
	}
	baseRole := "member"
	if trustLevel == "restricted" {
		baseRole = "guest"
	}
	u, err = s.UpsertUser(ctx, Identity{
		Subject:  subj,
		Email:    email,
		Name:     disp,
		IsStaff:  false,
		BaseRole: baseRole,
	})
	if err != nil {
		return "", nil, nil, err
	}
	tok, err := s.issueBearerToken(ctx, u.ID, "Federated ("+peerName+")")
	if err != nil {
		return "", nil, nil, err
	}
	doc, _ = s.SignedServerDocument(ctx)
	return tok, u, doc, nil
}

// IssueDeviceCertificate signs a client's Ed25519 + X-Wing KEM device public keys for P2P transfers.
func (s *Service) IssueDeviceCertificate(ctx context.Context, a Actor, deviceID, deviceSignPK, deviceKemPK string) (*DeviceCertificate, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(deviceSignPK) == "" || strings.TrimSpace(deviceKemPK) == "" {
		return nil, &Error{Code: ErrInvalid, Msg: "device_id, device_sign_pubkey, device_kem_pubkey required"}
	}
	priv, _, myID, err := s.ServerKeypair()
	if err != nil {
		return nil, err
	}
	handle := a.User.Username
	if handle == "" {
		handle = a.User.Name
	}
	now := time.Now().Unix()
	cert := &DeviceCertificate{
		V:                1,
		Iss:              myID,
		UserSub:          a.User.Subject,
		Handle:           handle,
		DeviceID:         strings.TrimSpace(deviceID),
		DeviceSignPubKey: strings.TrimSpace(deviceSignPK),
		DeviceKemPubKey:  strings.TrimSpace(deviceKemPK),
		Iat:              now,
		Exp:              now + 7*86400,
	}
	sig := ed25519.Sign(priv, canonicalDeviceCertBytes(cert))
	cert.Sig = b64urlEnc(sig)
	return cert, nil
}

// ---- Domain & Federated Folder Grants ----

func (s *Service) CreatePeerFolderGrant(ctx context.Context, peerServerID, scopeType, principalSub, folderIDStr, role string, quotaBytes int64) (*PeerFolderGrant, error) {
	_ = s.ensureFederationSchema(ctx)
	if scopeType != "peer_server" && scopeType != "federated_user" {
		scopeType = "peer_server"
	}
	if role != "viewer" && role != "contributor" && role != "backup_target" {
		role = "viewer"
	}
	fid, err := uuid.Parse(folderIDStr)
	if err != nil {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid folder_id"}
	}
	m, rel, ok := s.resolveHostNode(ctx, fid)
	if !ok {
		return nil, &Error{Code: ErrNotFound, Msg: "folder must be a host-mounted folder"}
	}
	id := newID().String()
	now := time.Now().Unix()
	_, err = s.DB.Exec(ctx, `
		INSERT INTO peer_folder_grants (id, peer_server_id, scope_type, principal_sub, mount, rel_path, role, quota_bytes, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
	`, id, peerServerID, scopeType, strings.TrimSpace(principalSub), m.Name, rel, role, quotaBytes, now)
	if err != nil {
		return nil, err
	}
	lbl := m.Name
	if rel != "" {
		lbl = m.Name + "/" + rel
	}
	return &PeerFolderGrant{
		ID:           id,
		PeerServerID: peerServerID,
		ScopeType:    scopeType,
		PrincipalSub: principalSub,
		Mount:        m.Name,
		RelPath:      rel,
		FolderID:     fid.String(),
		FolderLabel:  lbl,
		Role:         role,
		QuotaBytes:   quotaBytes,
		CreatedAt:    now,
	}, nil
}

func (s *Service) DeletePeerFolderGrant(ctx context.Context, id string) error {
	_ = s.ensureFederationSchema(ctx)
	_, err := s.DB.Exec(ctx, `DELETE FROM peer_folder_grants WHERE id = $1`, id)
	return err
}

// ---- Phase 3A: Zero-Knowledge Encrypted Mutual Backups ----

func (s *Service) CreateMutualBackup(ctx context.Context, name, sourceFolderID, peerServerID, targetSubdir string, encrypted bool) (*MutualBackupJob, error) {
	_ = s.ensureFederationSchema(ctx)
	fid, err := uuid.Parse(sourceFolderID)
	if err != nil {
		return nil, &Error{Code: ErrInvalid, Msg: "invalid source_folder_id"}
	}
	m, rel, ok := s.resolveHostNode(ctx, fid)
	if !ok {
		return nil, &Error{Code: ErrNotFound, Msg: "source folder not found"}
	}
	if strings.TrimSpace(name) == "" {
		name = "Backup " + path.Base(rel)
		if rel == "" {
			name = "Backup " + m.Name
		}
	}
	targetSubdir = strings.Trim(strings.TrimSpace(targetSubdir), "/")
	if targetSubdir == "" {
		targetSubdir = "from-" + path.Base(rel)
	}
	id := newID().String()
	encInt := 0
	if encrypted {
		encInt = 1
	}
	now := time.Now().Unix()
	_, err = s.DB.Exec(ctx, `
		INSERT INTO mutual_backups (id, name, source_mount, source_rel, peer_server_id, target_subdir, encrypted, status, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,'idle',$8)
	`, id, strings.TrimSpace(name), m.Name, rel, peerServerID, targetSubdir, encInt, now)
	if err != nil {
		return nil, err
	}
	return &MutualBackupJob{
		ID:             id,
		Name:           strings.TrimSpace(name),
		SourceMount:    m.Name,
		SourceRel:      rel,
		SourceFolderID: fid.String(),
		PeerServerID:   peerServerID,
		TargetSubdir:   targetSubdir,
		Encrypted:      encrypted,
		Status:         "idle",
	}, nil
}

func (s *Service) signS2SRequest(req *http.Request, body []byte) error {
	priv, _, myID, err := s.ServerKeypair()
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	ts := time.Now().Unix()
	nonce := fedRandomToken(16)
	msg := canonicalS2SBytes(req.Method, req.URL.RequestURI(), hex.EncodeToString(sum[:]), ts, nonce)
	sig := ed25519.Sign(priv, msg)
	req.Header.Set("X-Pock-Peer-ID", myID)
	req.Header.Set("X-Pock-Peer-TS", strconv.FormatInt(ts, 10))
	req.Header.Set("X-Pock-Peer-Nonce", nonce)
	req.Header.Set("X-Pock-Peer-Sig", b64urlEnc(sig))
	return nil
}

func (s *Service) VerifyS2SRequest(ctx context.Context, r *http.Request, body []byte) (*PeerServer, error) {
	_ = s.ensureFederationSchema(ctx)
	peerID := strings.TrimSpace(r.Header.Get("X-Pock-Peer-ID"))
	tsStr := strings.TrimSpace(r.Header.Get("X-Pock-Peer-TS"))
	nonce := strings.TrimSpace(r.Header.Get("X-Pock-Peer-Nonce"))
	sigB64 := strings.TrimSpace(r.Header.Get("X-Pock-Peer-Sig"))
	if peerID == "" || tsStr == "" || nonce == "" || sigB64 == "" {
		return nil, &Error{Code: ErrUnauthorized, Msg: "missing peer signature headers"}
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || abs64(time.Now().Unix()-ts) > s2sWindow {
		return nil, &Error{Code: ErrForbidden, Msg: "peer request timestamp expired"}
	}
	var p PeerServer
	if err := s.DB.QueryRow(ctx, `SELECT server_id, sign_pubkey, display_name, endpoint_url, trust_level, quota_bytes, used_bytes FROM peer_servers WHERE server_id = $1`, peerID).Scan(
		&p.ServerID, &p.SignPubKey, &p.DisplayName, &p.EndpointURL, &p.TrustLevel, &p.QuotaBytes, &p.UsedBytes,
	); err != nil {
		return nil, &Error{Code: ErrForbidden, Msg: "unknown peer server"}
	}
	if p.TrustLevel == "revoked" {
		return nil, &Error{Code: ErrForbidden, Msg: "peer server revoked"}
	}
	pubRaw, err := b64urlDec(p.SignPubKey)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return nil, &Error{Code: ErrForbidden, Msg: "invalid peer pubkey"}
	}
	sig, err := b64urlDec(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, &Error{Code: ErrForbidden, Msg: "invalid peer signature"}
	}
	sum := sha256.Sum256(body)
	msg := canonicalS2SBytes(r.Method, r.URL.RequestURI(), hex.EncodeToString(sum[:]), ts, nonce)
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), msg, sig) {
		return nil, &Error{Code: ErrForbidden, Msg: "peer request signature verification failed"}
	}
	if err := s.consumeS2SNonce(ctx, p.ServerID, nonce, ts); err != nil {
		return nil, err
	}
	return &p, nil
}

// s2sWindow is how far, in seconds, a signed request's timestamp may be
// from this server's clock.
const s2sWindow = 120

// consumeS2SNonce records a signed request's nonce for as long as its
// signature could be accepted, and refuses one already seen from that peer:
// a captured request can't be replayed. It is checked only after the
// signature, so only a peer can fill the table, and it fails closed.
func (s *Service) consumeS2SNonce(ctx context.Context, peerID, nonce string, ts int64) error {
	if len(nonce) < 8 || len(nonce) > 128 {
		return &Error{Code: ErrForbidden, Msg: "invalid peer nonce"}
	}
	now := time.Now().Unix()
	_, _ = s.DB.Exec(ctx, `DELETE FROM federation_s2s_nonces WHERE expires_at < $1`, now)
	tag, err := s.DB.Exec(ctx, `INSERT INTO federation_s2s_nonces (peer_id, nonce, expires_at) VALUES ($1, $2, $3) ON CONFLICT (peer_id, nonce) DO NOTHING`,
		peerID, nonce, ts+s2sWindow+1)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return &Error{Code: ErrForbidden, Msg: "peer request replayed"}
	}
	return nil
}

func abs64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// RunMutualBackup pushes zero-knowledge encrypted `.pockbkp` envelopes from a local folder to a peered Drive.
func (s *Service) RunMutualBackup(ctx context.Context, backupID string) (*MutualBackupJob, error) {
	_ = s.ensureFederationV2Schema(ctx)
	var job MutualBackupJob
	var encInt int
	if err := s.DB.QueryRow(ctx, `
		SELECT id, name, source_mount, source_rel, peer_server_id, target_subdir, encrypted
		FROM mutual_backups WHERE id = $1
	`, backupID).Scan(&job.ID, &job.Name, &job.SourceMount, &job.SourceRel, &job.PeerServerID, &job.TargetSubdir, &encInt); err != nil {
		return nil, &Error{Code: ErrNotFound, Msg: "backup job not found"}
	}
	job.Encrypted = encInt != 0

	var peerEndpoint string
	if err := s.DB.QueryRow(ctx, `SELECT endpoint_url FROM peer_servers WHERE server_id = $1 AND trust_level != 'revoked'`, job.PeerServerID).Scan(&peerEndpoint); err != nil {
		return nil, &Error{Code: ErrForbidden, Msg: "target peer server unavailable or revoked"}
	}
	m := s.hostMounts.mounts[strings.ToLower(job.SourceMount)]
	if m == nil {
		return nil, &Error{Code: ErrNotFound, Msg: "source mount not found"}
	}
	srcAbs, err := m.absPath(job.SourceRel)
	if err != nil {
		return nil, err
	}
	priv, _, myID, err := s.ServerKeypair()
	if err != nil {
		return nil, err
	}
	bkpKey := deriveMutualBackupKey(priv.Seed())

	_, _ = s.DB.Exec(ctx, `UPDATE mutual_backups SET status = 'running', last_message = 'Syncing...' WHERE id = $1`, job.ID)

	filesSynced := 0
	filesSkipped := 0
	var bytesSynced int64
	var syncErr error

	_ = filepath.WalkDir(srcAbs, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if filesSynced+filesSkipped >= 2000 {
			return filepath.SkipAll
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() > 32*1024*1024 {
			return nil
		}
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		relFromSrc, _ := filepath.Rel(srcAbs, p)
		relSlash := filepath.ToSlash(relFromSrc)
		ptSum := sha256.Sum256(raw)
		ptHex := hex.EncodeToString(ptSum[:])
		var prevPtHex string
		if s.DB.QueryRow(ctx, `SELECT plaintext_sha256 FROM mutual_backup_files WHERE backup_id = $1 AND rel_path = $2`, job.ID, relSlash).Scan(&prevPtHex) == nil && prevPtHex == ptHex {
			filesSkipped++
			return nil
		}
		payload := raw
		remoteRel := path.Join(job.TargetSubdir, relSlash)
		if job.Encrypted {
			sealed, serr := SealMutualBackupBlob(bkpKey, myID, relSlash, raw)
			if serr != nil {
				syncErr = serr
				return nil
			}
			payload = sealed
			remoteRel += ".pockbkp"
		}
		q := url.Values{}
		q.Set("rel", remoteRel)
		u := strings.TrimRight(peerEndpoint, "/") + "/api/v1/federation/backup-receive?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(payload))
		if err != nil {
			syncErr = err
			return nil
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		_ = s.signS2SRequest(req, payload)
		resp, err := fedHTTP.Do(req)
		if err != nil {
			syncErr = err
			return nil
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			syncErr = fmt.Errorf("peer returned HTTP %d for %s", resp.StatusCode, remoteRel)
			return nil
		}
		ctSum := sha256.Sum256(payload)
		ctHex := hex.EncodeToString(ctSum[:])
		_, _ = s.DB.Exec(ctx, `
			INSERT INTO mutual_backup_files (backup_id, rel_path, remote_rel, plaintext_sha256, cipher_sha256, size_bytes, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT(backup_id, rel_path) DO UPDATE SET remote_rel=excluded.remote_rel, plaintext_sha256=excluded.plaintext_sha256, cipher_sha256=excluded.cipher_sha256, size_bytes=excluded.size_bytes, updated_at=excluded.updated_at
		`, job.ID, relSlash, remoteRel, ptHex, ctHex, int64(len(payload)), time.Now().Unix())
		filesSynced++
		bytesSynced += int64(len(payload))
		return nil
	})

	status := "done"
	skipNote := ""
	if filesSkipped > 0 {
		skipNote = fmt.Sprintf(", %d unchanged skipped", filesSkipped)
	}
	msg := fmt.Sprintf("Synced %d files (%d bytes%s%s)", filesSynced, bytesSynced, skipNote, func() string {
		if job.Encrypted {
			return ", POCKBKP E2EE"
		}
		return ""
	}())
	if syncErr != nil && filesSynced == 0 {
		status = "failed"
		msg = syncErr.Error()
	}
	now := time.Now().Unix()
	_, _ = s.DB.Exec(ctx, `
		UPDATE mutual_backups SET status = $1, last_run_at = $2, files_synced = $3, bytes_synced = $4, last_message = $5 WHERE id = $6
	`, status, now, filesSynced, bytesSynced, msg, job.ID)
	job.Status = status
	job.LastRunAt = now
	job.FilesSynced = filesSynced
	job.BytesSynced = bytesSynced
	job.LastMessage = msg
	return &job, nil
}

// ReceivePeerBackupBlob stores a signed incoming backup blob inside a peer's granted backup_target folder (or dedicated peer backup vault).
func (s *Service) ReceivePeerBackupBlob(ctx context.Context, peer *PeerServer, rel string, blob []byte) (string, error) {
	rel = path.Clean("/" + strings.TrimSpace(rel))
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || strings.Contains(rel, "..") {
		return "", &Error{Code: ErrInvalid, Msg: "invalid backup rel path"}
	}
	if peer.QuotaBytes > 0 && peer.UsedBytes+int64(len(blob)) > peer.QuotaBytes {
		return "", &Error{Code: ErrForbidden, Msg: "peer backup quota exceeded"}
	}
	// Resolve target root: explicit backup_target grant if configured, else DRIVE_DATA_DIR/peer-backups/<peer_id>
	var grantMount, grantRel string
	baseDir := filepath.Join(extensionDataDir(), "peer-backups", peer.ServerID)
	if s.DB.QueryRow(ctx, `SELECT mount, rel_path FROM peer_folder_grants WHERE peer_server_id = $1 AND role = 'backup_target' LIMIT 1`, peer.ServerID).Scan(&grantMount, &grantRel) == nil && grantMount != "" {
		if m := s.hostMounts.mounts[strings.ToLower(grantMount)]; m != nil {
			if abs, err := m.absPath(grantRel); err == nil {
				baseDir = abs
			}
		}
	}
	dst := filepath.Join(baseDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(dst, blob, 0o644); err != nil {
		return "", err
	}
	_, _ = s.DB.Exec(ctx, `UPDATE peer_servers SET used_bytes = used_bytes + $1, last_seen_at = $2 WHERE server_id = $3`, int64(len(blob)), time.Now().Unix(), peer.ServerID)
	return rel, nil
}

// ---- Phase 3B: Authenticated Post-Quantum P2P Transfer Signaling ----

// P2P sessions are joined by code: the sender's client shows or sends the
// code (a nearby offer, a federated inbox notice, or by hand) and whoever
// holds it may join, including a person on another server who has no
// account here. The code is therefore the credential, so it is long enough
// not to be guessed (50 bits), lives for p2pSessionTTL, is looked up only
// through rate-limited routes, and can be claimed once: the first answer
// binds the session to that receiver, who gets a claim token for any later
// signal. The sender is bound by account.
const (
	p2pSessionTTL     = 10 * 60 // seconds
	p2pCodeAlphabet   = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	p2pCodeLen        = 10
	p2pMaxSDP         = 64 << 10
	p2pMaxKem         = 8 << 10
	p2pMaxICE         = 4 << 10
	p2pMaxICECount    = 64
	p2pMaxFileNameLen = 1024
)

// p2pStatuses are the statuses a party may set by signalling.
var p2pStatuses = map[string]bool{"answered": true, "connected": true, "completed": true, "failed": true, "cancelled": true}

func newP2PCode() string {
	b := make([]byte, p2pCodeLen)
	_, _ = io.ReadFull(rand.Reader, b)
	for i := range b {
		b[i] = p2pCodeAlphabet[int(b[i])%len(p2pCodeAlphabet)] // 256 is a multiple of 32: unbiased
	}
	return string(b)
}

func p2pClaimHash(token string) string {
	sum := sha256.Sum256([]byte("pock-p2p-claim-v1:" + token))
	return hex.EncodeToString(sum[:])
}

func (s *Service) CreateP2PSession(ctx context.Context, a Actor, fileName string, fileSize int64, senderCert *DeviceCertificate, offerSDP string) (*P2PTransferSession, error) {
	_ = s.ensureFederationSchema(ctx)
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	fileName = strings.TrimSpace(fileName)
	if len(fileName) > p2pMaxFileNameLen || len(offerSDP) > p2pMaxSDP || fileSize < 0 {
		return nil, &Error{Code: ErrInvalid, Msg: "file_name, file_size or offer_sdp out of range"}
	}
	_, _, myID, err := s.ServerKeypair()
	if err != nil {
		return nil, err
	}
	handle := a.User.Username
	if handle == "" {
		handle = a.User.Name
	}
	id := newID().String()
	code := newP2PCode()
	now := time.Now().Unix()
	exp := now + p2pSessionTTL
	certJSON := ""
	if senderCert != nil {
		if b, err := json.Marshal(senderCert); err == nil {
			certJSON = string(b)
		}
	}
	_, err = s.DB.Exec(ctx, `
		INSERT INTO p2p_sessions (id, code, sender_handle, sender_server_id, sender_cert_json, file_name, file_size, offer_sdp, status, created_at, expires_at, sender_user_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'waiting',$9,$10,$11)
	`, id, code, handle, myID, certJSON, fileName, fileSize, offerSDP, now, exp, a.User.ID.String())
	if err != nil {
		return nil, err
	}
	return &P2PTransferSession{
		ID:             id,
		Code:           code,
		SenderHandle:   handle,
		SenderServerID: myID,
		SenderCert:     senderCert,
		FileName:       fileName,
		FileSize:       fileSize,
		OfferSDP:       offerSDP,
		IceCandidates:  []string{},
		Status:         "waiting",
		CreatedAt:      now,
		ExpiresAt:      exp,
	}, nil
}

var errP2PNotFound = &Error{Code: ErrNotFound, Msg: "P2P session not found"}

// loadP2PSession reads an unexpired session by its code or, when byID is
// set, also by its id.
func (s *Service) loadP2PSession(ctx context.Context, idOrCode string, byID bool) (*P2PTransferSession, error) {
	_ = s.ensureFederationSchema(ctx)
	key := strings.TrimSpace(idOrCode)
	if key == "" || len(key) > 64 {
		return nil, errP2PNotFound
	}
	where := `UPPER(code) = UPPER($1)`
	if byID {
		where = `(id = $1 OR UPPER(code) = UPPER($1))`
	}
	var sess P2PTransferSession
	var scJSON, rcJSON, iceJSON string
	if err := s.DB.QueryRow(ctx, `
		SELECT id, code, sender_handle, sender_server_id, sender_cert_json, receiver_handle, receiver_cert_json,
		       file_name, file_size, kem_ciphertext, offer_sdp, answer_sdp, ice_json, status, created_at, expires_at,
		       sender_user_id, receiver_user_id, claim_hash
		FROM p2p_sessions WHERE `+where+` AND expires_at > $2
	`, key, time.Now().Unix()).Scan(
		&sess.ID, &sess.Code, &sess.SenderHandle, &sess.SenderServerID, &scJSON, &sess.ReceiverHandle, &rcJSON,
		&sess.FileName, &sess.FileSize, &sess.KemCiphertext, &sess.OfferSDP, &sess.AnswerSDP, &iceJSON,
		&sess.Status, &sess.CreatedAt, &sess.ExpiresAt,
		&sess.senderUserID, &sess.receiverUserID, &sess.claimHash,
	); err != nil {
		return nil, errP2PNotFound
	}
	if scJSON != "" {
		var c DeviceCertificate
		if json.Unmarshal([]byte(scJSON), &c) == nil {
			sess.SenderCert = &c
		}
	}
	if rcJSON != "" {
		var c DeviceCertificate
		if json.Unmarshal([]byte(rcJSON), &c) == nil {
			sess.ReceiverCert = &c
		}
	}
	_ = json.Unmarshal([]byte(iceJSON), &sess.IceCandidates)
	if sess.IceCandidates == nil {
		sess.IceCandidates = []string{}
	}
	return &sess, nil
}

func (sess *P2PTransferSession) isSender(a Actor) bool {
	return a.User != nil && sess.senderUserID != "" && sess.senderUserID == a.User.ID.String()
}

func (sess *P2PTransferSession) isClaimedBy(a Actor, claimToken string) bool {
	if sess.claimHash == "" {
		return false
	}
	if a.User != nil && sess.receiverUserID != "" && sess.receiverUserID == a.User.ID.String() {
		return true
	}
	return claimToken != "" && hmac.Equal([]byte(p2pClaimHash(claimToken)), []byte(sess.claimHash))
}

// P2PSignalIn is one signalling message for a P2P session.
type P2PSignalIn struct {
	AnswerSDP     string
	KemCiphertext string
	IceCandidate  string
	Status        string
	ReceiverCert  *DeviceCertificate
	// ClaimToken is the token the claiming signal returned, for the
	// receiver's later signals when it has no account here.
	ClaimToken string
}

// SignalP2PSession applies a signal. The sender (by account) may add ICE
// candidates and set the status. A session not yet claimed is claimed by
// the first signal carrying answer_sdp; after that only the sender and that
// receiver (by account or claim token) may signal, and the answer can't be
// replaced.
// byID is false on the anonymous join route, which finds a session by its
// code only.
func (s *Service) SignalP2PSession(ctx context.Context, a Actor, idOrCode string, byID bool, in P2PSignalIn) (*P2PTransferSession, error) {
	sess, err := s.loadP2PSession(ctx, idOrCode, byID)
	if err != nil {
		return nil, err
	}
	status := strings.TrimSpace(in.Status)
	if status != "" && !p2pStatuses[status] {
		return nil, &Error{Code: ErrInvalid, Msg: "status must be answered, connected, completed, failed or cancelled"}
	}
	if len(in.AnswerSDP) > p2pMaxSDP || len(in.KemCiphertext) > p2pMaxKem || len(in.IceCandidate) > p2pMaxICE {
		return nil, &Error{Code: ErrInvalid, Msg: "signal too large"}
	}
	answering := in.AnswerSDP != "" || in.KemCiphertext != "" || in.ReceiverCert != nil
	prevClaim := sess.claimHash
	switch {
	case sess.isClaimedBy(a, in.ClaimToken):
		if answering {
			return nil, &Error{Code: ErrConflict, Msg: "this P2P session has already been answered"}
		}
	case sess.claimHash != "":
		if answering || !sess.isSender(a) {
			return nil, &Error{Code: ErrConflict, Msg: "this P2P session has already been joined"}
		}
	case !answering:
		if !sess.isSender(a) {
			return nil, &Error{Code: ErrInvalid, Msg: "answer_sdp is required to join a P2P session"}
		}
	default:
		// The claim. The sender's own account may claim too: a person
		// sending to another of their own devices.
		if in.AnswerSDP == "" {
			return nil, &Error{Code: ErrInvalid, Msg: "answer_sdp is required to join a P2P session"}
		}
		token := fedRandomToken(24)
		sess.claimHash = p2pClaimHash(token)
		sess.ClaimToken = token
		sess.AnswerSDP = in.AnswerSDP
		sess.KemCiphertext = in.KemCiphertext
		sess.ReceiverCert = in.ReceiverCert
		sess.Status = "answered"
		if a.User != nil {
			sess.receiverUserID = a.User.ID.String()
			sess.ReceiverHandle = a.User.Username
			if sess.ReceiverHandle == "" {
				sess.ReceiverHandle = a.User.Name
			}
		}
	}
	if in.IceCandidate != "" {
		if len(sess.IceCandidates) >= p2pMaxICECount {
			return nil, &Error{Code: ErrInvalid, Msg: "too many ICE candidates"}
		}
		sess.IceCandidates = append(sess.IceCandidates, in.IceCandidate)
	}
	if status != "" {
		sess.Status = status
	}
	rcJSON := ""
	if sess.ReceiverCert != nil {
		if b, err := json.Marshal(sess.ReceiverCert); err == nil {
			rcJSON = string(b)
		}
	}
	iceB, _ := json.Marshal(sess.IceCandidates)
	// claim_hash in the WHERE makes the claim single: of two answers racing,
	// only the first write matches.
	tag, err := s.DB.Exec(ctx, `
		UPDATE p2p_sessions SET receiver_handle=$1, receiver_cert_json=$2, kem_ciphertext=$3, answer_sdp=$4, ice_json=$5, status=$6,
		       receiver_user_id=$7, claim_hash=$8
		WHERE id=$9 AND claim_hash=$10
	`, sess.ReceiverHandle, rcJSON, sess.KemCiphertext, sess.AnswerSDP, string(iceB), sess.Status,
		sess.receiverUserID, sess.claimHash, sess.ID, prevClaim)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, &Error{Code: ErrConflict, Msg: "this P2P session has already been joined"}
	}
	return sess, nil
}

// GetP2PSession is a session for one of its parties: the sender, or the
// receiver who claimed it with this account.
func (s *Service) GetP2PSession(ctx context.Context, a Actor, idOrCode string) (*P2PTransferSession, error) {
	sess, err := s.loadP2PSession(ctx, idOrCode, true)
	if err != nil {
		return nil, err
	}
	if !sess.isSender(a) && !sess.isClaimedBy(a, "") {
		return nil, errP2PNotFound
	}
	return sess, nil
}

// JoinP2PSession is a session for whoever holds its code (the anonymous
// join route, rate limited per client).
func (s *Service) JoinP2PSession(ctx context.Context, code string) (*P2PTransferSession, error) {
	return s.loadP2PSession(ctx, code, false)
}

// ---- Federation Overview Aggregate ----

// FederationOverview is the federation page. Peer administration (grants,
// backups, quotas) and the person invites, whose codes sign someone up, are
// for admins. Anyone else gets this server's document and sign-in
// providers, the peers that aren't revoked (name, endpoint and key, enough
// to send them a drop) and their own P2P sessions.
func (s *Service) FederationOverview(ctx context.Context, a Actor) (*FederationOverviewOut, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	isAdmin := a.User.BaseRole == "admin"
	_ = s.ensureFederationSchema(ctx)
	doc, err := s.SignedServerDocument(ctx)
	if err != nil {
		return nil, err
	}
	out := &FederationOverviewOut{
		Server:      *doc,
		Auth:        s.AuthProvidersInfo(ctx),
		Peers:       []PeerServer{},
		Grants:      []PeerFolderGrant{},
		Backups:     []MutualBackupJob{},
		Invites:     []UserInviteOut{},
		P2PSessions: []P2PTransferSession{},
	}
	if s.DB == nil || !s.DB.IsSQLite() {
		return out, nil
	}

	peerNames := map[string]string{}
	if rows, err := s.DB.Query(ctx, `SELECT server_id, sign_pubkey, display_name, endpoint_url, trust_level, quota_bytes, used_bytes, last_seen_at, created_at FROM peer_servers ORDER BY created_at DESC`); err == nil {
		for rows.Next() {
			var p PeerServer
			if rows.Scan(&p.ServerID, &p.SignPubKey, &p.DisplayName, &p.EndpointURL, &p.TrustLevel, &p.QuotaBytes, &p.UsedBytes, &p.LastSeenAt, &p.CreatedAt) == nil {
				peerNames[p.ServerID] = p.DisplayName
				if !isAdmin {
					if p.TrustLevel == "revoked" {
						continue
					}
					p = PeerServer{ServerID: p.ServerID, SignPubKey: p.SignPubKey, DisplayName: p.DisplayName, EndpointURL: p.EndpointURL, TrustLevel: p.TrustLevel}
				}
				out.Peers = append(out.Peers, p)
			}
		}
		rows.Close()
	}

	now := time.Now().Unix()
	if !isAdmin {
		out.P2PSessions = s.ownP2PSessions(ctx, a, now)
		return out, nil
	}

	grantCounts := map[string]int{}
	if rows, err := s.DB.Query(ctx, `SELECT id, peer_server_id, scope_type, principal_sub, mount, rel_path, role, quota_bytes, created_at FROM peer_folder_grants ORDER BY created_at DESC`); err == nil {
		for rows.Next() {
			var g PeerFolderGrant
			if rows.Scan(&g.ID, &g.PeerServerID, &g.ScopeType, &g.PrincipalSub, &g.Mount, &g.RelPath, &g.Role, &g.QuotaBytes, &g.CreatedAt) == nil {
				g.PeerName = peerNames[g.PeerServerID]
				g.FolderLabel = g.Mount
				if g.RelPath != "" {
					g.FolderLabel = g.Mount + "/" + g.RelPath
				}
				if s.hostMounts != nil {
					if m := s.hostMounts.mounts[strings.ToLower(g.Mount)]; m != nil {
						if g.RelPath == "" {
							g.FolderID = m.AnchorID.String()
						} else {
							g.FolderID = hostEntryID(m.Name, g.RelPath).String()
						}
					}
				}
				grantCounts[g.PeerServerID]++
				out.Grants = append(out.Grants, g)
			}
		}
		rows.Close()
	}
	for i := range out.Peers {
		out.Peers[i].GrantsCount = grantCounts[out.Peers[i].ServerID]
	}

	if rows, err := s.DB.Query(ctx, `SELECT id, name, source_mount, source_rel, peer_server_id, target_subdir, encrypted, status, last_run_at, files_synced, bytes_synced, last_message FROM mutual_backups ORDER BY created_at DESC`); err == nil {
		for rows.Next() {
			var b MutualBackupJob
			var encInt int
			if rows.Scan(&b.ID, &b.Name, &b.SourceMount, &b.SourceRel, &b.PeerServerID, &b.TargetSubdir, &encInt, &b.Status, &b.LastRunAt, &b.FilesSynced, &b.BytesSynced, &b.LastMessage) == nil {
				b.Encrypted = encInt != 0
				b.PeerName = peerNames[b.PeerServerID]
				if s.hostMounts != nil {
					if m := s.hostMounts.mounts[strings.ToLower(b.SourceMount)]; m != nil {
						if b.SourceRel == "" {
							b.SourceFolderID = m.AnchorID.String()
						} else {
							b.SourceFolderID = hostEntryID(m.Name, b.SourceRel).String()
						}
					}
				}
				out.Backups = append(out.Backups, b)
			}
		}
		rows.Close()
	}

	base := strings.TrimRight(s.PublicURL, "/")
	if rows, err := s.DB.Query(ctx, `SELECT code, role, note, expires_at, used_by FROM auth_invites WHERE expires_at > $1 ORDER BY expires_at DESC LIMIT 12`, now); err == nil {
		for rows.Next() {
			var iv UserInviteOut
			if rows.Scan(&iv.Code, &iv.Role, &iv.Note, &iv.ExpiresAt, &iv.UsedBy) == nil {
				iv.InviteURL = base + "/invite/" + iv.Code
				out.Invites = append(out.Invites, iv)
			}
		}
		rows.Close()
	}

	// A session's code is what lets someone take the file, so even an admin
	// sees only the sessions they are a party to.
	out.P2PSessions = s.ownP2PSessions(ctx, a, now)

	for i := range out.Backups {
		_ = s.DB.QueryRow(ctx, `SELECT interval_mins FROM mutual_backup_schedules WHERE backup_id = $1`, out.Backups[i].ID).Scan(&out.Backups[i].ScheduleIntervalMins)
	}
	return out, nil
}

// ownP2PSessions are the caller's unexpired P2P sessions, as sender or as
// the receiver who claimed one, newest first.
func (s *Service) ownP2PSessions(ctx context.Context, a Actor, now int64) []P2PTransferSession {
	out := []P2PTransferSession{}
	uid := a.User.ID.String()
	rows, err := s.DB.Query(ctx, `SELECT id, code, sender_handle, sender_server_id, receiver_handle, file_name, file_size, status, created_at, expires_at FROM p2p_sessions WHERE expires_at > $1 AND (sender_user_id = $2 OR receiver_user_id = $2) ORDER BY created_at DESC LIMIT 12`, now, uid)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var ps P2PTransferSession
		if rows.Scan(&ps.ID, &ps.Code, &ps.SenderHandle, &ps.SenderServerID, &ps.ReceiverHandle, &ps.FileName, &ps.FileSize, &ps.Status, &ps.CreatedAt, &ps.ExpiresAt) == nil {
			ps.IceCandidates = []string{}
			out = append(out, ps)
		}
	}
	return out
}

// IssueLoginBearerToken issues a cross-origin Bearer API token during direct multi-server login.
func (s *Service) IssueLoginBearerToken(ctx context.Context, userID uuid.UUID, label string) (string, error) {
	return s.issueBearerToken(ctx, userID, label)
}

// hostMountPeerGrantRole checks if a federated user (subject "pock:<peer_id>:<sub_id>")
// has a domain-level (`peer_server`) or user-level (`federated_user`) grant on a host mount.
func (s *Service) hostMountPeerGrantRole(ctx context.Context, a Actor, mountName string) string {
	if a.User == nil || s.DB == nil || !s.DB.IsSQLite() {
		return ""
	}
	if !strings.HasPrefix(a.User.Subject, "pock:") {
		return ""
	}
	parts := strings.SplitN(a.User.Subject, ":", 3)
	if len(parts) < 3 {
		return ""
	}
	peerID := parts[1]
	_ = s.ensureFederationSchema(ctx)
	var role string
	if s.DB.QueryRow(ctx, `
		SELECT g.role FROM peer_folder_grants g
		JOIN peer_servers p ON p.server_id = g.peer_server_id
		WHERE p.trust_level != 'revoked'
		  AND g.peer_server_id = $1
		  AND LOWER(g.mount) = LOWER($2)
		  AND (g.scope_type = 'peer_server' OR (g.scope_type = 'federated_user' AND g.principal_sub = $3))
		ORDER BY (g.role = 'contributor') DESC, (g.role = 'backup_target') DESC
		LIMIT 1
	`, peerID, mountName, a.User.Subject).Scan(&role) == nil {
		return role
	}
	return ""
}
