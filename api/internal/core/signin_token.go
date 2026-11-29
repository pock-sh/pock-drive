package core

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// DefaultSignInLifetime is how long a sign-in token lives when the caller
// gives no session lifetime.
const DefaultSignInLifetime = 30 * 24 * time.Hour

// IssueSignInToken mints the bearer token a sign-in (password, passkey) hands
// to a client that can't hold the session cookie: the desktop app, or the web
// client on another origin. It stands in for the session it was issued with:
// kind 'session', full access, and it expires when that session would.
func (s *Service) IssueSignInToken(ctx context.Context, u *User, name string, lifetime time.Duration) (string, time.Time, error) {
	if u == nil || u.DisabledAt != nil || u.IsService() {
		return "", time.Time{}, ErrUnauthorized
	}
	if lifetime <= 0 {
		lifetime = DefaultSignInLifetime
	}
	exp := time.Now().Add(lifetime)
	tok, err := s.insertBearerToken(ctx, u.ID, name, "session", false, nil, exp)
	return tok, exp, err
}

// signInCredential: the caller holds a full sign-in (a session cookie, or a
// sign-in token that is neither read-only nor limited to a folder), not a
// personal API token, a drive-app token or a narrowed token. Only such a
// caller may add a way to sign in (a passkey, a password).
func signInCredential(a Actor) bool {
	if a.Scope == nil {
		return true
	}
	return (a.Scope.Kind == "session" || a.Scope.Kind == "federated") && !a.Scope.ReadOnly && a.Scope.Root == nil
}

// RequireSignInCredential is signInCredential as an error for handlers.
func RequireSignInCredential(a Actor) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	if !signInCredential(a) {
		return errf(ErrForbidden, "sign in to the drive to do this; a token can't")
	}
	return nil
}

func (s *Service) insertBearerToken(ctx context.Context, userID uuid.UUID, name, kind string, readOnly bool, root *uuid.UUID, exp time.Time) (string, error) {
	raw := "odt_" + randomToken(32)
	_, err := s.DB.Exec(ctx, `INSERT INTO api_tokens (id, user_id, name, token_hash, prefix, read_only, root_node_id, expires_at, kind)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, newID(), userID, name, hashToken(raw), raw[:10], readOnly, root, exp, kind)
	if err != nil {
		return "", err
	}
	return raw, nil
}

// PasswordHashOf returns a person's stored password hash ("" when they have
// none), by account id; ErrNotFound for no such person (or a service account).
func (s *Service) PasswordHashOf(ctx context.Context, id uuid.UUID) (string, error) {
	var hash string
	err := s.DB.QueryRow(ctx, `SELECT coalesce(password_hash, '') FROM users WHERE id = $1 AND kind = 'person'`, id).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return hash, err
}

// tokenExpiry is when the caller's own token expires (nil: never, or not a token).
func (s *Service) tokenExpiry(ctx context.Context, a Actor) (*time.Time, error) {
	if a.Scope == nil {
		return nil, nil
	}
	var exp *time.Time
	err := s.DB.QueryRow(ctx, `SELECT expires_at FROM api_tokens WHERE id = $1`, a.Scope.TokenID).Scan(&exp)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	return exp, err
}
