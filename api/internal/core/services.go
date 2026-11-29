package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Service accounts are principals that aren't people: the render farm
// writing frames, an encoder turning them into video, a Slack bot. No one
// person owns them, so they outlive whoever set them up. Drive admins make
// them, share folders with them like with anyone, and give them tokens; they
// never sign in, aren't staff (so "All staff" grants don't reach them) and
// central access control doesn't decide about them.

// ServiceAccount is a service with what an admin needs at a glance.
type ServiceAccount struct {
	User
	CreatedAt  time.Time  `json:"created_at"`
	CreatedBy  *UserRef   `json:"created_by"`
	Tokens     int        `json:"tokens"`
	Folders    int        `json:"folders"` // shared with it (not what it made itself)
	LastUsedAt *time.Time `json:"last_used_at"`
}

// ServiceIn creates or changes a service account; absent fields are unchanged.
type ServiceIn struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	// Capabilities: on create, the whole set (keys not sent are off); on
	// change, merged onto the current set (only the keys sent change).
	Capabilities json.RawMessage `json:"capabilities"`
	GuardExempt  *bool           `json:"guard_exempt"`
	Disabled     *bool           `json:"disabled"`
}

// withCapabilities applies the capability keys in raw onto base: keys not
// sent keep base's value; unknown keys are refused.
func withCapabilities(base Capabilities, raw json.RawMessage) (Capabilities, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&base); err != nil {
		return base, errf(ErrInvalid, "capabilities: "+err.Error())
	}
	return base, nil
}

func capabilitiesSent(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// ServiceCapabilities is what a new service can do: the API (and so webhooks,
// to react to new files), but no share links and no Finder mount until an
// admin turns them on.
var ServiceCapabilities = Capabilities{APIAccess: true, Webhooks: true}

const serviceSelect = `SELECT u.id, u.subject, coalesce(u.username, ''), u.email, u.name, u.is_staff, u.base_role, u.capabilities, u.last_seen_at, u.disabled_at, u.writes_paused_at, u.kind, u.description, u.guard_exempt,
	u.created_at, u.created_by, coalesce(cu.name, ''),
	(SELECT count(*) FROM api_tokens t WHERE t.user_id = u.id AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > now())),
	(SELECT count(*) FROM grants g WHERE g.principal_type = 'user' AND g.principal_id = u.id AND g.created_by IS DISTINCT FROM u.id AND (g.expires_at IS NULL OR g.expires_at > now())),
	(SELECT max(t.last_used_at) FROM api_tokens t WHERE t.user_id = u.id)
FROM users u LEFT JOIN users cu ON cu.id = u.created_by
WHERE u.kind = 'service' `

func scanService(r scanner) (*ServiceAccount, error) {
	var (
		sa    ServiceAccount
		cby   *uuid.UUID
		cname string
	)
	u, err := scanUser(scanFunc(func(dest ...any) error {
		return r.Scan(append(dest, &sa.CreatedAt, &cby, &cname, &sa.Tokens, &sa.Folders, &sa.LastUsedAt)...)
	}))
	if err != nil {
		return nil, err
	}
	sa.User = *u
	sa.Email = "" // the placeholder address is for the database only
	if cby != nil {
		sa.CreatedBy = &UserRef{ID: *cby, Name: cname}
	}
	return &sa, nil
}

// ListServices lists every service account, disabled ones last.
func (s *Service) ListServices(ctx context.Context, a Actor) ([]ServiceAccount, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, serviceSelect+`ORDER BY u.disabled_at IS NOT NULL, lower(u.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServiceAccount{}
	for rows.Next() {
		sa, err := scanService(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sa)
	}
	return out, rows.Err()
}

// GetService loads one service account (admins only).
func (s *Service) GetService(ctx context.Context, a Actor, id uuid.UUID) (*ServiceAccount, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	sa, err := scanService(s.DB.QueryRow(ctx, serviceSelect+`AND u.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sa, err
}

func cleanServiceName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errf(ErrInvalid, "name is required")
	}
	if len(name) > 80 {
		return "", errf(ErrInvalid, "name is too long")
	}
	return name, nil
}

// CreateService makes a service account. It can reach nothing until a folder
// is shared with it, and do nothing until it has a token.
func (s *Service) CreateService(ctx context.Context, a Actor, in ServiceIn) (*ServiceAccount, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if in.Name == nil {
		return nil, errf(ErrInvalid, "name is required")
	}
	name, err := cleanServiceName(*in.Name)
	if err != nil {
		return nil, err
	}
	desc := ""
	if in.Description != nil {
		desc = strings.TrimSpace(*in.Description)
	}
	caps := ServiceCapabilities
	if capabilitiesSent(in.Capabilities) {
		if caps, err = withCapabilities(Capabilities{}, in.Capabilities); err != nil {
			return nil, err
		}
	}
	exempt := in.GuardExempt != nil && *in.GuardExempt
	id := newID()
	b, _ := json.Marshal(caps)
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE kind = 'service' AND lower(name) = lower($1))`, name).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return errf(ErrConflict, "a service with that name already exists")
		}
		// .invalid is reserved (RFC 2606): no one can ever sign in as this address.
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, subject, email, name, is_staff, base_role, capabilities, kind, description, created_by, guard_exempt)
			VALUES ($1, $2, $3, $4, false, 'member', $5, 'service', $6, $7, $8)`,
			id, "service:"+id.String(), "service-"+id.String()+"@service.invalid", name, b, desc, a.User.ID, exempt); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "service.created", Data: map[string]any{"user_id": id, "name": name, "capabilities": caps, "guard_exempt": exempt}})
	})
	if err != nil {
		return nil, err
	}
	return s.GetService(ctx, a, id)
}

// UpdateService renames, describes, changes what a service may do, or turns
// it off and on. A disabled service's tokens stop working at once.
func (s *Service) UpdateService(ctx context.Context, a Actor, id uuid.UUID, in ServiceIn) (*ServiceAccount, error) {
	prev, err := s.GetService(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if capabilitiesSent(in.Capabilities) || in.GuardExempt != nil {
		if err := s.refuseScriptPrincipal(ctx, id); err != nil { // scripts_admin.go
			return nil, err
		}
	}
	data := map[string]any{"user_id": id}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if in.Name != nil {
			name, err := cleanServiceName(*in.Name)
			if err != nil {
				return err
			}
			var taken bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE kind = 'service' AND lower(name) = lower($1) AND id <> $2)`, name, id).Scan(&taken); err != nil {
				return err
			}
			if taken {
				return errf(ErrConflict, "a service with that name already exists")
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET name = $2 WHERE id = $1`, id, name); err != nil {
				return err
			}
			data["name"], data["previous_name"] = name, prev.Name
		}
		if in.Description != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET description = $2 WHERE id = $1`, id, strings.TrimSpace(*in.Description)); err != nil {
				return err
			}
			data["description"] = strings.TrimSpace(*in.Description)
		}
		if capabilitiesSent(in.Capabilities) {
			caps, err := withCapabilities(prev.Capabilities, in.Capabilities)
			if err != nil {
				return err
			}
			b, _ := json.Marshal(caps)
			if _, err := tx.Exec(ctx, `UPDATE users SET capabilities = $2 WHERE id = $1`, id, b); err != nil {
				return err
			}
			data["capabilities"], data["previous_capabilities"] = caps, prev.Capabilities
		}
		if in.GuardExempt != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET guard_exempt = $2 WHERE id = $1`, id, *in.GuardExempt); err != nil {
				return err
			}
			data["guard_exempt"] = *in.GuardExempt
		}
		if in.Disabled != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET disabled_at = CASE WHEN $2 THEN coalesce(disabled_at, now()) END WHERE id = $1`, id, *in.Disabled); err != nil {
				return err
			}
			data["disabled"] = *in.Disabled
		}
		return s.emit(ctx, tx, a, EventIn{Type: "service.updated", Data: data})
	})
	if err != nil {
		return nil, err
	}
	return s.GetService(ctx, a, id)
}

// CreateServiceToken gives a service a token, shown once. Several can be live
// at a time so one can be rotated without downtime.
func (s *Service) CreateServiceToken(ctx context.Context, a Actor, id uuid.UUID, in TokenIn) (*Token, error) {
	sa, err := s.GetService(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if err := s.refuseScriptPrincipalToken(ctx, id); err != nil { // scripts_admin.go
		return nil, err
	}
	if a.Scope != nil {
		return nil, errf(ErrForbidden, "tokens can't create tokens")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errf(ErrInvalid, "name is required")
	}
	if in.RootNodeID != nil {
		// The folder must be one the service itself can open.
		if _, err := s.loadNode(ctx, s.DB, Actor{User: &sa.User, Channel: "system"}, *in.RootNodeID, false); err != nil {
			return nil, errf(ErrInvalid, "share that folder with the service first")
		}
	}
	raw := "odt_" + randomToken(32)
	t := &Token{ID: newID(), Name: in.Name, Prefix: raw[:10], ReadOnly: in.ReadOnly, RootNodeID: in.RootNodeID, ExpiresAt: in.ExpiresAt, Token: raw}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO api_tokens (id, user_id, name, token_hash, prefix, read_only, root_node_id, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING created_at`,
			t.ID, id, t.Name, hashToken(raw), t.Prefix, t.ReadOnly, t.RootNodeID, t.ExpiresAt).Scan(&t.CreatedAt); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "token.created", Data: map[string]any{"token_id": t.ID, "name": t.Name, "read_only": t.ReadOnly,
			"service_id": id, "service_name": sa.Name}})
	})
	return t, err
}

// ServiceTokens lists a service's live tokens.
func (s *Service) ServiceTokens(ctx context.Context, a Actor, id uuid.UUID) ([]Token, error) {
	if _, err := s.GetService(ctx, a, id); err != nil {
		return nil, err
	}
	return s.ListTokens(ctx, Actor{User: &User{ID: id}})
}

// RevokeServiceToken ends one of a service's tokens.
func (s *Service) RevokeServiceToken(ctx context.Context, a Actor, id, tokenID uuid.UUID) error {
	sa, err := s.GetService(ctx, a, id)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at = now() WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, tokenID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.emit(ctx, tx, a, EventIn{Type: "token.revoked", Data: map[string]any{"token_id": tokenID, "service_id": id, "service_name": sa.Name}})
	})
}
