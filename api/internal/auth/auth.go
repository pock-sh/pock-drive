// Package auth decides who may use the drive.
package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/pock-sh/pock-drive/api/internal/db"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Decider answers "may this person use the drive right now, and as what?".
// It is asked on every authenticated request and fails closed.
type Decider interface {
	Check(ctx context.Context, u *core.User) (Decision, error)
}

// Decision is one answer. Role is an externally-assigned base role (admin,
// member, guest), or "" when roles are managed directly by drive admins.
type Decision struct {
	Allowed bool
	Role    string
}

// ---- Local standalone auth (DB-backed) ----

// Local checks user status directly against the drive database.
type Local struct {
	DB *db.Pool
}

func NewLocal(db *db.Pool) *Local {
	return &Local{DB: db}
}

func (l *Local) Check(ctx context.Context, u *core.User) (Decision, error) {
	if u == nil || u.DisabledAt != nil {
		return Decision{Allowed: false}, nil
	}
	var disabled bool
	err := l.DB.QueryRow(ctx, `SELECT disabled_at IS NOT NULL FROM users WHERE id = $1`, u.ID).Scan(&disabled)
	if err != nil {
		return Decision{Allowed: false}, nil
	}
	return Decision{Allowed: !disabled}, nil
}

func (l *Local) Grant(_ context.Context, _ *core.User, g core.GrantRequest) (core.Identity, error) {
	staff := g.Role != "guest"
	subj := "local:" + strings.ToLower(strings.TrimSpace(g.Email))
	if g.Username != "" {
		subj = "local:" + strings.ToLower(strings.TrimSpace(g.Username))
	}
	return core.Identity{
		Subject:  subj,
		Username: strings.TrimSpace(g.Username),
		Email:    strings.ToLower(strings.TrimSpace(g.Email)),
		Name:     strings.TrimSpace(g.Name),
		IsStaff:  staff,
		BaseRole: g.Role,
	}, nil
}

func (l *Local) Revoke(_ context.Context, _ *core.User, _, _ string) error {
	return nil
}

// ---- Local development fixture ----

type FixturePerson struct {
	Subject  string `json:"subject"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	IsStaff  bool   `json:"is_staff"`
	BaseRole string `json:"base_role"`
}

// Dev reads a local JSON fixture plus people invited locally (dev_access).
type Dev struct {
	DB     *db.Pool
	People []FixturePerson
}

func LoadDev(db *db.Pool, path string) (*Dev, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read access fixture: %w", err)
	}
	var f struct {
		People []FixturePerson `json:"people"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("parse access fixture: %w", err)
	}
	return &Dev{DB: db, People: f.People}, nil
}

// Seed records the fixture people so they appear in the dev sign-in list.
func (d *Dev) Seed(ctx context.Context, s *core.Service) error {
	for _, p := range d.People {
		if _, err := s.UpsertUser(ctx, core.Identity{Subject: p.Subject, Email: p.Email, Name: p.Name, IsStaff: p.IsStaff, BaseRole: p.BaseRole}); err != nil {
			return err
		}
	}
	return nil
}

func (d *Dev) Allowed(ctx context.Context, u *core.User) (bool, error) {
	for _, p := range d.People {
		if strings.EqualFold(p.Email, u.Email) {
			return true, nil
		}
	}
	var ok bool
	err := d.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM dev_access WHERE lower(email) = lower($1) AND (expires_at IS NULL OR expires_at > now()))`, u.Email).Scan(&ok)
	return ok, err
}

func (d *Dev) Check(ctx context.Context, u *core.User) (Decision, error) {
	ok, err := d.Allowed(ctx, u)
	return Decision{Allowed: ok}, err
}

func (d *Dev) Grant(ctx context.Context, _ *core.User, g core.GrantRequest) (core.Identity, error) {
	staff := g.Role != "guest"
	_, err := d.DB.Exec(ctx, `INSERT INTO dev_access (email, name, is_staff, expires_at, reason) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (email) DO UPDATE SET name = EXCLUDED.name, is_staff = EXCLUDED.is_staff, expires_at = EXCLUDED.expires_at, reason = EXCLUDED.reason`,
		g.Email, g.Name, staff, g.ExpiresAt, g.Reason)
	return core.Identity{Subject: "invite:" + g.Email, Username: g.Username, Email: g.Email, Name: g.Name, IsStaff: staff}, err
}

func (d *Dev) Revoke(ctx context.Context, _ *core.User, email, _ string) error {
	_, err := d.DB.Exec(ctx, `UPDATE dev_access SET expires_at = now() WHERE lower(email) = lower($1)`, email)
	return err
}
