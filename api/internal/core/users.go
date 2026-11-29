package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const userSelect = `SELECT id, subject, coalesce(username, ''), email, name, is_staff, base_role, capabilities, last_seen_at, disabled_at, writes_paused_at, kind, description, guard_exempt FROM users `

func scanUser(r scanner) (*User, error) {
	var u User
	var caps []byte
	if err := r.Scan(&u.ID, &u.Subject, &u.Username, &u.Email, &u.Name, &u.IsStaff, &u.BaseRole, &caps, &u.LastSeenAt, &u.DisabledAt, &u.WritesPausedAt,
		&u.Kind, &u.Description, &u.GuardExempt); err != nil {
		return nil, err
	}
	u.Capabilities = DefaultCapabilities(u.BaseRole)
	if len(caps) > 2 {
		_ = json.Unmarshal(caps, &u.Capabilities)
	}
	if u.BaseRole == "guest" {
		// Guests never create links, webhooks or transforms, whatever is stored.
		u.Capabilities.PublicLinks, u.Capabilities.UploadLinks, u.Capabilities.Webhooks = false, false, false
		u.Capabilities.ManageTransforms = false
	}
	if u.Kind != "service" {
		u.Capabilities.AccessCheck = false     // asking about other people is for services
		u.Capabilities.ManageDatabases = false // people manage databases by role
		u.Capabilities.PublishClientReleases = false
	}
	return &u, nil
}

func collectUsers(rows pgx.Rows) ([]User, error) {
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// Identity is what central access control says about a person who is allowed
// to use the drive.
type Identity struct {
	Subject  string
	Username string
	WorkOSID string
	Email    string
	Name     string
	IsStaff  bool
	BaseRole string // only used when the person is first seen
}

// UpsertUser records or refreshes a person from an access decision. The base
// role is set on first sight and afterwards owned by drive admins.
func (s *Service) UpsertUser(ctx context.Context, id Identity) (*User, error) {
	role := id.BaseRole
	if role == "" {
		role = "member"
		if !id.IsStaff {
			role = "guest"
		}
	}
	var workos *string
	if id.WorkOSID != "" {
		workos = &id.WorkOSID
	}
	var uname *string
	if u := strings.TrimSpace(id.Username); u != "" {
		uname = &u
	}
	return scanUser(s.DB.QueryRow(ctx, `INSERT INTO users (id, subject, username, workos_id, email, name, is_staff, base_role)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (subject) DO UPDATE SET username = coalesce(EXCLUDED.username, users.username), email = EXCLUDED.email, name = EXCLUDED.name,
			is_staff = EXCLUDED.is_staff, workos_id = coalesce(EXCLUDED.workos_id, users.workos_id), last_seen_at = now()
		RETURNING id, subject, coalesce(username, ''), email, name, is_staff, base_role, capabilities, last_seen_at, disabled_at, writes_paused_at, kind, description, guard_exempt`,
		newID(), id.Subject, uname, workos, id.Email, id.Name, id.IsStaff, role))
}

func (s *Service) UserByID(ctx context.Context, id uuid.UUID) (*User, error) {
	u, err := scanUser(s.DB.QueryRow(ctx, userSelect+`WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s *Service) userByEmail(ctx context.Context, email string) (*User, error) {
	u, err := scanUser(s.DB.QueryRow(ctx, userSelect+`WHERE lower(email) = lower($1) ORDER BY last_seen_at DESC NULLS LAST LIMIT 1`, email))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

// SyncRole applies the base role central access control assigns. A no-op when
// the role is unchanged or the decider leaves roles to drive admins ("").
func (s *Service) SyncRole(ctx context.Context, u *User, role string) error {
	staff := role != "guest"
	if role == "" || (u.BaseRole == role && u.IsStaff == staff) {
		return nil
	}
	prev := u.BaseRole
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET base_role = $2, is_staff = $3 WHERE id = $1`, u.ID, role, staff); err != nil {
			return err
		}
		// Also when only the staff flag moved: it decides "all staff" grants,
		// so the changes feed must reset this person (changes.go).
		return s.emit(ctx, tx, Actor{Channel: "system"}, EventIn{Type: "user.updated", Data: map[string]any{
			"user_id": u.ID, "email": u.Email, "base_role": role, "previous_base_role": prev,
			"is_staff": staff, "previous_is_staff": u.IsStaff, "source": "oidc"}})
	})
	if err != nil {
		return err
	}
	fresh, err := s.UserByID(ctx, u.ID)
	if err != nil {
		return err
	}
	*u = *fresh
	return nil
}

func (s *Service) UserBySubject(ctx context.Context, subject string) (*User, error) {
	u, err := scanUser(s.DB.QueryRow(ctx, userSelect+`WHERE subject = $1`, subject))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s *Service) ListUsers(ctx context.Context, q string) ([]User, error) {
	rows, err := s.DB.Query(ctx, userSelect+`WHERE kind = 'person' AND ($1 = '' OR name ILIKE '%'||$1||'%' OR email ILIKE '%'||$1||'%' OR coalesce(username, '') ILIKE '%'||$1||'%')
		ORDER BY (base_role = 'admin') DESC, name LIMIT 500`, q)
	if err != nil {
		return nil, err
	}
	return collectUsers(rows)
}

type UserPatch struct {
	BaseRole *string `json:"base_role"`
	// Capabilities is merged onto the person's current ones: only the keys
	// sent change.
	Capabilities json.RawMessage `json:"capabilities"`
}

// UpdateUser changes a person's base role or capabilities (admins only).
// When an external access service owns roles (g != nil) a role change goes
// through it first; the local row follows.
func (s *Service) UpdateUser(ctx context.Context, a Actor, g AccessGranter, id uuid.UUID, p UserPatch) (*User, error) {
	if !a.User.IsAdmin() {
		return nil, ErrForbidden
	}
	target, err := s.UserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.BaseRole != nil {
		switch *p.BaseRole {
		case "admin", "member", "guest":
		default:
			return nil, errf(ErrInvalid, "base_role must be admin, member or guest")
		}
		if target.ID == a.User.ID && *p.BaseRole != "admin" {
			return nil, errf(ErrInvalid, "you can't remove your own admin role")
		}
		if g != nil {
			if err := s.checkGrantRole(target.Email, *p.BaseRole); err != nil {
				return nil, err
			}
			if _, err := g.Grant(ctx, a.User, GrantRequest{Username: target.Username, Email: target.Email, Name: target.Name, Role: *p.BaseRole,
				Reason: "role changed to " + *p.BaseRole}); err != nil {
				return nil, err
			}
		} else if len(s.StaffDomains) > 0 && *p.BaseRole != "guest" && !target.IsStaff {
			return nil, errf(ErrInvalid, "only staff can be members or admins")
		}
	}
	var caps *Capabilities
	if len(p.Capabilities) > 0 && string(p.Capabilities) != "null" {
		merged := target.Capabilities
		dec := json.NewDecoder(bytes.NewReader(p.Capabilities))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&merged); err != nil {
			return nil, errf(ErrInvalid, "capabilities: "+err.Error())
		}
		if merged.AccessCheck && !target.IsService() {
			return nil, errf(ErrInvalid, "access_check is for service accounts")
		}
		if merged.ManageDatabases && !target.IsService() {
			return nil, errf(ErrInvalid, "manage_databases is for service accounts")
		}
		if merged.ManagedFolders && !target.IsService() {
			return nil, errf(ErrInvalid, "managed_folders is for service accounts")
		}
		if merged.PublishClientReleases && !target.IsService() {
			return nil, errf(ErrInvalid, "publish_client_releases is for service accounts")
		}
		caps = &merged
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		data := map[string]any{"user_id": id, "email": target.Email}
		if p.BaseRole != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET base_role = $2, is_staff = is_staff OR $2 <> 'guest' WHERE id = $1`, id, *p.BaseRole); err != nil {
				return err
			}
			data["base_role"] = *p.BaseRole
			data["previous_base_role"] = target.BaseRole
		}
		if caps != nil {
			b, _ := json.Marshal(caps)
			if _, err := tx.Exec(ctx, `UPDATE users SET capabilities = $2 WHERE id = $1`, id, b); err != nil {
				return err
			}
			data["capabilities"] = caps
			data["previous_capabilities"] = target.Capabilities
		}
		return s.emit(ctx, tx, a, EventIn{Type: "user.updated", Data: data})
	})
	if err != nil {
		return nil, err
	}
	return s.UserByID(ctx, id)
}

// ---- Sessions ----

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

// CreateSession signs a person in and returns the cookie value.
func (s *Service) CreateSession(ctx context.Context, a Actor, u *User, lifetime time.Duration) (string, error) {
	tok := randomToken(32)
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO sessions (id_hash, user_id, expires_at, user_agent, ip) VALUES ($1,$2,$3,$4,$5)`,
			hashToken(tok), u.ID, time.Now().Add(lifetime), a.Agent, a.IP); err != nil {
			return err
		}
		a.User = u
		return s.emit(ctx, tx, a, EventIn{Type: "auth.signed_in"})
	})
	return tok, err
}

// SessionUser returns the person behind a session cookie, or ErrUnauthorized.
func (s *Service) SessionUser(ctx context.Context, tok string) (*User, error) {
	u, err := scanUser(s.DB.QueryRow(ctx, `SELECT u.id, u.subject, coalesce(u.username, ''), u.email, u.name, u.is_staff, u.base_role, u.capabilities, u.last_seen_at, u.disabled_at, u.writes_paused_at, u.kind, u.description, u.guard_exempt
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id_hash = $1 AND s.expires_at > now()`, hashToken(tok)))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if u.DisabledAt != nil || u.IsService() {
		return nil, ErrUnauthorized
	}
	return u, nil
}

func (s *Service) DeleteSession(ctx context.Context, tok string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM sessions WHERE id_hash = $1`, hashToken(tok))
	return err
}

func (s *Service) TouchUser(ctx context.Context, id uuid.UUID) {
	_, _ = s.DB.Exec(ctx, `UPDATE users SET last_seen_at = now() WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < now() - interval '1 minute')`, id)
}

// ---- Personal API tokens ----

type Token struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Kind       string     `json:"kind,omitempty"` // api | mount; set only by TokensOf
	ReadOnly   bool       `json:"read_only"`
	RootNodeID *uuid.UUID `json:"root_node_id"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	CreatedAt  time.Time  `json:"created_at"`
	Token      string     `json:"token,omitempty"`
}

type TokenIn struct {
	Name       string     `json:"name"`
	ReadOnly   bool       `json:"read_only"`
	RootNodeID *uuid.UUID `json:"root_node_id"`
	ExpiresAt *time.Time `json:"expires_at"`
}

func (s *Service) CreateToken(ctx context.Context, a Actor, in TokenIn) (*Token, error) {
	if a.User == nil || !a.User.Capabilities.APIAccess {
		return nil, errf(ErrForbidden, "API access isn't enabled for you")
	}
	if a.Scope != nil {
		return nil, errf(ErrForbidden, "tokens can't create tokens")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errf(ErrInvalid, "name is required")
	}
	if in.RootNodeID != nil {
		if _, err := s.loadNode(ctx, s.DB, a, *in.RootNodeID, false); err != nil {
			return nil, err
		}
	}
	raw := "odt_" + randomToken(32)
	t := &Token{ID: newID(), Name: in.Name, Prefix: raw[:10], ReadOnly: in.ReadOnly, RootNodeID: in.RootNodeID, ExpiresAt: in.ExpiresAt, Token: raw}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO api_tokens (id, user_id, name, token_hash, prefix, read_only, root_node_id, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING created_at`,
			t.ID, a.User.ID, t.Name, hashToken(raw), t.Prefix, t.ReadOnly, t.RootNodeID, t.ExpiresAt).Scan(&t.CreatedAt); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "token.created", Data: map[string]any{"token_id": t.ID, "name": t.Name, "read_only": t.ReadOnly}})
	})
	return t, err
}

func (s *Service) ListTokens(ctx context.Context, a Actor) ([]Token, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, name, prefix, read_only, root_node_id, expires_at, last_used_at, created_at
		FROM api_tokens WHERE user_id = $1 AND revoked_at IS NULL AND kind = 'api' ORDER BY created_at DESC`, a.User.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.Name, &t.Prefix, &t.ReadOnly, &t.RootNodeID, &t.ExpiresAt, &t.LastUsedAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Service) RevokeToken(ctx context.Context, a Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at = now() WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL AND kind = 'api'`, id, a.User.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.emit(ctx, tx, a, EventIn{Type: "token.revoked", Data: map[string]any{"token_id": id}})
	})
}

// TokenUser resolves a bearer token to its owner and scope.
func (s *Service) TokenUser(ctx context.Context, raw string) (*User, *TokenScope, error) {
	if !strings.HasPrefix(raw, "odt_") {
		return nil, nil, ErrUnauthorized
	}
	var (
		scope TokenScope
		uid   uuid.UUID
	)
	err := s.DB.QueryRow(ctx, `UPDATE api_tokens SET last_used_at = now()
		WHERE token_hash = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())
		RETURNING id, kind, user_id, read_only, root_node_id`, hashToken(raw)).Scan(&scope.TokenID, &scope.Kind, &uid, &scope.ReadOnly, &scope.Root)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrUnauthorized
	}
	if err != nil {
		return nil, nil, err
	}
	u, err := s.UserByID(ctx, uid)
	if err != nil {
		return nil, nil, err
	}
	allowed := u.Capabilities.APIAccess
	if scope.Kind == "mount" {
		allowed = u.Capabilities.Mount
	} else if scope.Kind == "federated" || scope.Kind == "session" {
		allowed = true
	}
	if u.DisabledAt != nil || !allowed {
		return nil, nil, ErrUnauthorized
	}
	return u, &scope, nil
}

// SignInIdentity records a person who has just authenticated. Someone invited
// before their first sign-in has a placeholder subject (invite:<email>); the
// first real sign-in with that email takes the record over.
func (s *Service) SignInIdentity(ctx context.Context, id Identity) (*User, error) {
	if _, err := s.UserBySubject(ctx, id.Subject); err != nil {
		_, _ = s.DB.Exec(ctx, `UPDATE users SET subject = $2 WHERE lower(email) = lower($1) AND subject LIKE 'invite:%'`, id.Email, id.Subject)
	}
	return s.UpsertUser(ctx, id)
}


// ---- Local username + password auth & CLI admin helpers ----

// UserByIdentifier finds a person by username or email (case-insensitive).
func (s *Service) UserByIdentifier(ctx context.Context, identifier string) (*User, error) {
	id := strings.TrimSpace(identifier)
	if id == "" {
		return nil, ErrNotFound
	}
	u, err := scanUser(s.DB.QueryRow(ctx, userSelect+`WHERE kind = 'person' AND (lower(username) = lower($1) OR lower(email) = lower($1)) ORDER BY last_seen_at DESC NULLS LAST LIMIT 1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

// LocalCredentials returns the active person and stored password hash for a username or email.
func (s *Service) LocalCredentials(ctx context.Context, identifier string) (*User, string, error) {
	id := strings.TrimSpace(identifier)
	if id == "" {
		return nil, "", ErrNotFound
	}
	var hash string
	u, err := scanUser(scanFunc(func(dest ...any) error {
		return s.DB.QueryRow(ctx, `SELECT id, subject, coalesce(username, ''), email, name, is_staff, base_role, capabilities, last_seen_at, disabled_at, writes_paused_at, kind, description, guard_exempt, coalesce(password_hash, '')
			FROM users WHERE kind = 'person' AND (lower(username) = lower($1) OR lower(email) = lower($1)) ORDER BY last_seen_at DESC NULLS LAST LIMIT 1`, id).Scan(append(dest, &hash)...)
	}))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	return u, hash, err
}

// SetPasswordHash stores a pre-hashed password for a user.
func (s *Service) SetPasswordHash(ctx context.Context, userID uuid.UUID, hash string) error {
	tag, err := s.DB.Exec(ctx, `UPDATE users SET password_hash = $2, password_changed_at = now() WHERE id = $1`, userID, hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchLastSeen updates last_seen_at for a user.
func (s *Service) TouchLastSeen(ctx context.Context, userID uuid.UUID) {
	_, _ = s.DB.Exec(ctx, `UPDATE users SET last_seen_at = now() WHERE id = $1`, userID)
}

// UpsertLocalUser creates or updates a local user (used by CLI admin override and startup bootstrap).
func (s *Service) UpsertLocalUser(ctx context.Context, username, email, name, role, passwordHash string) (*User, error) {
	username = strings.TrimSpace(username)
	email = strings.ToLower(strings.TrimSpace(email))
	name = strings.TrimSpace(name)
	if username == "" && email == "" {
		return nil, errf(ErrInvalid, "username or email is required")
	}
	if email == "" {
		email = strings.ToLower(username) + "@local"
	}
	if username == "" {
		username, _, _ = strings.Cut(email, "@")
	}
	if name == "" {
		name = username
	}
	if role == "" {
		role = "member"
	}
	switch role {
	case "admin", "member", "guest":
	default:
		return nil, errf(ErrInvalid, "role must be admin, member or guest")
	}
	staff := role != "guest"
	var existing *User
	if u, err := s.UserByIdentifier(ctx, username); err == nil {
		existing = u
	} else if u, err := s.UserByIdentifier(ctx, email); err == nil {
		existing = u
	}
	if existing != nil {
		_, err := s.DB.Exec(ctx, `UPDATE users SET username = $2, email = $3, name = $4, base_role = $5, is_staff = $6, disabled_at = NULL,
			password_hash = CASE WHEN $7::text <> '' THEN $7::text ELSE password_hash END,
			password_changed_at = CASE WHEN $7::text <> '' THEN now() ELSE password_changed_at END
			WHERE id = $1`, existing.ID, username, email, name, role, staff, passwordHash)
		if err != nil {
			if isUnique(err) {
				return nil, errf(ErrConflict, "username or email is already in use")
			}
			return nil, err
		}
		return s.UserByID(ctx, existing.ID)
	}
	subj := "local:" + strings.ToLower(username)
	var ph *string
	if passwordHash != "" {
		ph = &passwordHash
	}
	u, err := scanUser(s.DB.QueryRow(ctx, `INSERT INTO users (id, subject, username, email, name, is_staff, base_role, password_hash, password_changed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8::text, CASE WHEN $8::text IS NOT NULL THEN now() ELSE NULL END)
		RETURNING id, subject, coalesce(username, ''), email, name, is_staff, base_role, capabilities, last_seen_at, disabled_at, writes_paused_at, kind, description, guard_exempt`,
		newID(), subj, username, email, name, staff, role, ph))
	if err != nil {
		if isUnique(err) {
			return nil, errf(ErrConflict, "username or email is already in use")
		}
		return nil, err
	}
	return u, nil
}

// SetUserRoleDirect updates a user role directly (CLI admin override).
func (s *Service) SetUserRoleDirect(ctx context.Context, userID uuid.UUID, role string) (*User, error) {
	switch role {
	case "admin", "member", "guest":
	default:
		return nil, errf(ErrInvalid, "role must be admin, member or guest")
	}
	staff := role != "guest"
	tag, err := s.DB.Exec(ctx, `UPDATE users SET base_role = $2, is_staff = $3 WHERE id = $1`, userID, role, staff)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.UserByID(ctx, userID)
}

// SetUserDisabledDirect enables or disables a user directly (CLI admin override).
func (s *Service) SetUserDisabledDirect(ctx context.Context, userID uuid.UUID, disabled bool) (*User, error) {
	if disabled {
		if _, err := s.DB.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, userID); err != nil {
			return nil, err
		}
		_, _ = s.DB.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	} else {
		if _, err := s.DB.Exec(ctx, `UPDATE users SET disabled_at = NULL WHERE id = $1`, userID); err != nil {
			return nil, err
		}
	}
	return s.UserByID(ctx, userID)
}
