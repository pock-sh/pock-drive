package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type AccessInfo struct {
	EffectiveRole string  `json:"effective_role"`
	Restricted    bool    `json:"restricted"`
	InRestricted  bool    `json:"in_restricted"`
	Direct        []Grant `json:"direct"`
	Inherited     []Grant `json:"inherited"`
	Links         []Link  `json:"links"`
}

const grantSelect = `SELECT g.id, g.node_id, g.principal_type, g.role, g.created_at,
	g.principal_id, coalesce(pu.name, pg.name, ''), CASE WHEN pu.kind = 'service' THEN '' ELSE coalesce(pu.email, '') END,
	g.created_by, coalesce(cu.name, ''), an.id, an.name, an.parent_id IS NULL, g.expires_at, g.reviewed_at, coalesce(pu.kind, '')
FROM grants g
LEFT JOIN users pu ON g.principal_type = 'user' AND pu.id = g.principal_id
LEFT JOIN groups pg ON g.principal_type = 'group' AND pg.id = g.principal_id
LEFT JOIN users cu ON cu.id = g.created_by
JOIN nodes an ON an.id = g.node_id `

func scanGrant(r scanner) (Grant, error) {
	var (
		g        Grant
		pid, cby *uuid.UUID
		pname    string
		pemail   string
		cname    string
		fromID   uuid.UUID
		fromName string
		fromRoot bool
		pkind    string
	)
	if err := r.Scan(&g.ID, &g.NodeID, &g.PrincipalType, &g.Role, &g.CreatedAt, &pid, &pname, &pemail, &cby, &cname, &fromID, &fromName, &fromRoot, &g.ExpiresAt, &g.ReviewedAt, &pkind); err != nil {
		return g, err
	}
	if pid != nil {
		g.Principal = &Principal{ID: *pid, Name: pname, Email: pemail}
		if pkind == "service" {
			g.Principal.Kind = "service"
		}
	}
	if cby != nil {
		g.CreatedBy = &UserRef{ID: *cby, Name: cname}
	}
	if fromRoot {
		fromName = "Drive"
	}
	g.From = &PathSegment{ID: &fromID, Name: fromName}
	return g, nil
}

// Access describes who can reach a node and why. Managers also see links.
func (s *Service) Access(ctx context.Context, a Actor, id uuid.UUID) (*AccessInfo, error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	info := &AccessInfo{EffectiveRole: n.Role, Restricted: n.Restricted, InRestricted: n.inRestricted, Direct: []Grant{}, Inherited: []Grant{}, Links: []Link{}}
	rows, err := s.DB.Query(ctx, grantSelect+`
		JOIN node_paths np ON np.ancestor_id = g.node_id AND np.descendant_id = $1
		WHERE np.depth <= (SELECT coalesce(min(np2.depth) FILTER (WHERE n2.restricted), 2147483647)
		                   FROM node_paths np2 JOIN nodes n2 ON n2.id = np2.ancestor_id WHERE np2.descendant_id = $1)
		  AND (g.expires_at IS NULL OR g.expires_at > now())
		ORDER BY np.depth, g.created_at`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if g.NodeID == id {
			g.From = nil
			info.Direct = append(info.Direct, g)
		} else {
			info.Inherited = append(info.Inherited, g)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.labelScriptGrants(ctx, append(info.Direct, info.Inherited...), n.Can.Manage); err != nil {
		return nil, err
	}
	if n.Can.Manage {
		links, err := s.links(ctx, id)
		if err != nil {
			return nil, err
		}
		info.Links = links
	}
	return info, nil
}

type GrantIn struct {
	PrincipalType string     `json:"principal_type"`
	PrincipalID   *uuid.UUID `json:"principal_id"`
	Role          string     `json:"role"`
	// ExpiresAt ends the grant on its own. Left out, a changed grant keeps
	// its expiry (and a new one has none); null clears it.
	ExpiresAt OptTime `json:"expires_at"`
}

// OptTime is a JSON time that tells a missing field from an explicit null.
type OptTime struct {
	Set  bool
	Time *time.Time
}

func (o *OptTime) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Time = nil
		return nil
	}
	var t time.Time
	if err := json.Unmarshal(b, &t); err != nil {
		return err
	}
	o.Time = &t
	return nil
}

// SetGrant creates or changes a grant on a node (managers only).
func (s *Service) SetGrant(ctx context.Context, a Actor, nodeID uuid.UUID, in GrantIn) (*Grant, error) {
	if !ValidRole(in.Role) {
		return nil, errf(ErrInvalid, "role must be viewer, contributor, editor or manager")
	}
	if in.ExpiresAt.Time != nil && !in.ExpiresAt.Time.After(time.Now()) {
		return nil, errf(ErrInvalid, "expires_at is in the past")
	}
	n, err := s.require(ctx, s.DB, a, nodeID, func(c Can) bool { return c.Manage })
	if err != nil {
		return nil, err
	}
	if n.Kind == "shortcut" {
		return nil, errf(ErrInvalid, "a shortcut grants nothing; share its target instead")
	}
	var principalName string
	switch in.PrincipalType {
	case "all_staff":
		in.PrincipalID = nil
		principalName = "All staff"
	case "user":
		if in.PrincipalID == nil {
			return nil, errf(ErrInvalid, "principal_id is required")
		}
		var kind string
		if err := s.DB.QueryRow(ctx, `SELECT name, kind FROM users WHERE id = $1 AND disabled_at IS NULL`, *in.PrincipalID).Scan(&principalName, &kind); err != nil {
			return nil, errf(ErrInvalid, "unknown person")
		}
		// A service isn't a person anyone can manage on others' behalf.
		if kind == "service" && in.Role == "manager" {
			return nil, errf(ErrInvalid, "a service account can be a viewer, contributor or editor, not a manager")
		}
		if kind == "service" {
			if err := s.refuseScriptPrincipal(ctx, *in.PrincipalID); err != nil {
				return nil, err
			}
		}
	case "group":
		if in.PrincipalID == nil {
			return nil, errf(ErrInvalid, "principal_id is required")
		}
		if err := s.DB.QueryRow(ctx, `SELECT name FROM groups WHERE id = $1`, *in.PrincipalID).Scan(&principalName); err != nil {
			return nil, errf(ErrInvalid, "unknown group")
		}
	default:
		return nil, errf(ErrInvalid, "principal_type must be user, group or all_staff")
	}
	var gid uuid.UUID
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// An expired grant still waiting for the cleanup chore counts as
		// absent: setting it again is a new grant.
		var (
			prev    *string
			prevExp *time.Time
		)
		err := tx.QueryRow(ctx, `SELECT role, expires_at FROM grants WHERE node_id = $1 AND principal_type = $2
			AND coalesce(principal_id, '00000000-0000-0000-0000-000000000000'::uuid) = coalesce($3::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
			AND (expires_at IS NULL OR expires_at > now())`,
			nodeID, in.PrincipalType, in.PrincipalID).Scan(&prev, &prevExp)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		exp := in.ExpiresAt.Time
		if !in.ExpiresAt.Set && prev != nil {
			exp = prevExp
		}
		if err := tx.QueryRow(ctx, `INSERT INTO grants (id, node_id, principal_type, principal_id, role, created_by, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (node_id, principal_type, coalesce(principal_id, '00000000-0000-0000-0000-000000000000'::uuid))
			DO UPDATE SET role = EXCLUDED.role, expires_at = EXCLUDED.expires_at RETURNING id`,
			newID(), nodeID, in.PrincipalType, in.PrincipalID, in.Role, a.userID(), exp).Scan(&gid); err != nil {
			return err
		}
		typ := "access.granted"
		data := map[string]any{"principal_type": in.PrincipalType, "principal_id": in.PrincipalID, "principal_name": principalName,
			"role": in.Role, "expires_at": exp}
		if prev != nil {
			if *prev == in.Role && sameTime(prevExp, exp) {
				return nil
			}
			typ = "access.changed"
			data["previous_role"] = *prev
			data["previous_expires_at"] = prevExp
		}
		return s.emit(ctx, tx, a, EventIn{Type: typ, NodeID: &nodeID, Data: data, Override: n.overrideFor(RankManager)})
	})
	if err != nil {
		return nil, err
	}
	g, err := scanGrant(s.DB.QueryRow(ctx, grantSelect+`WHERE g.id = $1`, gid))
	if err != nil {
		return nil, err
	}
	g.From = nil
	return &g, nil
}

// RevokeGrant removes a grant (managers of its node only).
func (s *Service) RevokeGrant(ctx context.Context, a Actor, grantID uuid.UUID) error {
	g, err := scanGrant(s.DB.QueryRow(ctx, grantSelect+`WHERE g.id = $1`, grantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	n, err := s.require(ctx, s.DB, a, g.NodeID, func(c Can) bool { return c.Manage })
	if err != nil {
		return err
	}
	if g.PrincipalType == "user" && g.Principal != nil {
		if err := s.refuseScriptPrincipal(ctx, g.Principal.ID); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM grants WHERE id = $1`, grantID); err != nil {
			return err
		}
		name := "All staff"
		var pid *uuid.UUID
		if g.Principal != nil {
			name, pid = g.Principal.Name, &g.Principal.ID
		}
		// principal_id lets the changes feed tell the grantee its access
		// ended (changes.go); the other access events carry it already.
		return s.emit(ctx, tx, a, EventIn{Type: "access.revoked", NodeID: &g.NodeID, Override: n.overrideFor(RankManager),
			Data: map[string]any{"principal_type": g.PrincipalType, "principal_id": pid, "principal_name": name, "role": g.Role}})
	})
}

type GroupRef struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	MemberCount int       `json:"member_count"`
}

type Principals struct {
	Users  []User     `json:"users"`
	Groups []GroupRef `json:"groups"`
}

// SearchPrincipals finds people and groups to share with. Guests don't get
// to browse the directory.
func (s *Service) SearchPrincipals(ctx context.Context, a Actor, q string) (*Principals, error) {
	out := &Principals{Users: []User{}, Groups: []GroupRef{}}
	if a.User == nil || a.User.IsGuest() {
		return out, nil
	}
	like := "%" + q + "%"
	// A script's identity is never offered: its access comes only from its
	// bindings (scripts_admin.go, syncScriptGrants).
	rows, err := s.DB.Query(ctx, userSelect+`WHERE disabled_at IS NULL AND (name ILIKE $1 OR (kind = 'person' AND email ILIKE $1))
		AND NOT EXISTS (SELECT 1 FROM scripts sc WHERE sc.principal_id = users.id) ORDER BY name LIMIT 20`, like)
	if err != nil {
		return nil, err
	}
	users, err := collectUsers(rows)
	if err != nil {
		return nil, err
	}
	for i := range users {
		if users[i].IsService() {
			users[i].Email = "" // a placeholder no one should see or type
		}
	}
	out.Users = users
	grows, err := s.DB.Query(ctx, `SELECT g.id, g.name, (SELECT count(*) FROM group_members m WHERE m.group_id = g.id)
		FROM groups g WHERE g.name ILIKE $1 ORDER BY g.name LIMIT 20`, like)
	if err != nil {
		return nil, err
	}
	defer grows.Close()
	for grows.Next() {
		var g GroupRef
		if err := grows.Scan(&g.ID, &g.Name, &g.MemberCount); err != nil {
			return nil, err
		}
		out.Groups = append(out.Groups, g)
	}
	return out, grows.Err()
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// labelScriptGrants marks grants held by a script's identity as that
// script: its name and, for a manager of the item, the rights an admin
// approved for it, in words. Such a grant comes from a binding; it can't
// be changed or removed here (syncScriptGrants owns it).
func (s *Service) labelScriptGrants(ctx context.Context, gs []Grant, manager bool) error {
	byPrincipal := map[uuid.UUID][]*Principal{}
	var ids []uuid.UUID
	for i := range gs {
		if p := gs[i].Principal; p != nil && p.Kind == "service" {
			if byPrincipal[p.ID] == nil {
				ids = append(ids, p.ID)
			}
			byPrincipal[p.ID] = append(byPrincipal[p.ID], p)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT principal_id, id, source || '/' || path, approved_version_id FROM scripts WHERE principal_id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	type found struct {
		principal, id uuid.UUID
		name          string
		version       *uuid.UUID
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (found, error) {
		var f found
		return f, r.Scan(&f.principal, &f.id, &f.name, &f.version)
	})
	if err != nil {
		return err
	}
	for _, f := range all {
		label := &PrincipalScript{ID: f.id, Name: f.name}
		if manager && f.version != nil {
			rights, err := s.scriptGrants(ctx, s.DB, *f.version)
			if err != nil {
				return err
			}
			for _, r := range rights {
				label.Rights = append(label.Rights, scriptdecl.Sentence(r))
			}
		}
		for _, p := range byPrincipal[f.principal] {
			p.Script = label
		}
	}
	return nil
}
