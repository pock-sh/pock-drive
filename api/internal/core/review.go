package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Access reviews: who can see what, what has gone unused, what is about to
// expire, and a bulk confirm/revoke that leaves an audit trail. Admins only.

// activityDays bounds the "last access" lookups: activity older than this
// counts as none.
const activityDays = 90

// HeldGrant is a grant as one person holds it: directly, through a group,
// or as staff (all_staff).
type HeldGrant struct {
	Grant
	Node NodeRef `json:"node"`
	Via  string  `json:"via"` // direct | group | all_staff
	// LastAccessAt is the person's latest activity (opening, listing,
	// changing) at or under the folder in the last 90 days, else null.
	LastAccessAt *time.Time `json:"last_access_at"`
}

// PersonAccess answers "what can this person reach, and how".
type PersonAccess struct {
	User    *User         `json:"user"`
	Groups  []GroupRef    `json:"groups"`
	Grants  []HeldGrant   `json:"grants"`
	Links   []CreatedLink `json:"links"`
	Devices []Device      `json:"devices"`
	Tokens  []Token       `json:"tokens"`
}

// CreatedLink is a share link with where it points.
type CreatedLink struct {
	Link
	Node NodeRef `json:"node"`
}

// PersonSummary is one row of the people list.
type PersonSummary struct {
	User         User       `json:"user"`
	DirectGrants int        `json:"direct_grants"`
	GroupGrants  int        `json:"group_grants"`
	ActiveLinks  int        `json:"active_links"`
	Devices      int        `json:"devices"`
	NextExpiry   *time.Time `json:"next_expiry"` // soonest grant expiry
}

const liveGrant = `(g.expires_at IS NULL OR g.expires_at > now())`

// AccessPeople lists everyone with drive access and how much they hold.
func (s *Service) AccessPeople(ctx context.Context, a Actor) ([]PersonSummary, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT id, subject, coalesce(username, ''), email, name, is_staff, base_role, capabilities, last_seen_at, disabled_at, writes_paused_at, kind, description, guard_exempt,
			(SELECT count(*) FROM grants g WHERE g.principal_type = 'user' AND g.principal_id = u.id AND `+liveGrant+`),
			(SELECT count(*) FROM grants g JOIN group_members m ON g.principal_type = 'group' AND g.principal_id = m.group_id
			 WHERE m.user_id = u.id AND `+liveGrant+`),
			(SELECT count(*) FROM share_links l WHERE l.created_by = u.id AND l.revoked_at IS NULL AND (l.expires_at IS NULL OR l.expires_at > now())),
			(SELECT count(*) FROM devices d WHERE d.user_id = u.id AND d.revoked_at IS NULL),
			(SELECT min(g.expires_at) FROM grants g WHERE g.expires_at > now() AND ((g.principal_type = 'user' AND g.principal_id = u.id)
			 OR (g.principal_type = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = u.id))))
		FROM users u WHERE disabled_at IS NULL
		ORDER BY (base_role = 'guest') DESC, name LIMIT 2000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PersonSummary{}
	for rows.Next() {
		var p PersonSummary
		u, err := scanUser(scanFunc(func(dest ...any) error {
			return rows.Scan(append(dest, &p.DirectGrants, &p.GroupGrants, &p.ActiveLinks, &p.Devices, &p.NextExpiry)...)
		}))
		if err != nil {
			return nil, err
		}
		p.User = *u
		out = append(out, p)
	}
	return out, rows.Err()
}

type scanFunc func(dest ...any) error

func (f scanFunc) Scan(dest ...any) error { return f(dest...) }

// PersonAccessOf lists one person's groups, grants (direct, via groups and
// as staff), the links they created, their devices and API tokens.
func (s *Service) PersonAccessOf(ctx context.Context, a Actor, id uuid.UUID) (*PersonAccess, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	u, err := s.UserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &PersonAccess{User: u, Groups: []GroupRef{}}
	grows, err := s.DB.Query(ctx, `SELECT g.id, g.name, (SELECT count(*) FROM group_members x WHERE x.group_id = g.id)
		FROM groups g JOIN group_members m ON m.group_id = g.id WHERE m.user_id = $1 ORDER BY g.name`, id)
	if err != nil {
		return nil, err
	}
	for grows.Next() {
		var g GroupRef
		if err := grows.Scan(&g.ID, &g.Name, &g.MemberCount); err != nil {
			grows.Close()
			return nil, err
		}
		out.Groups = append(out.Groups, g)
	}
	grows.Close()
	if err := grows.Err(); err != nil {
		return nil, err
	}
	if out.Grants, err = s.heldGrants(ctx, `WHERE `+liveGrant+` AND ((g.principal_type = 'user' AND g.principal_id = $1)
		OR (g.principal_type = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = $1))
		OR (g.principal_type = 'all_staff' AND $2))`, id, u.IsStaff); err != nil {
		return nil, err
	}
	for i := range out.Grants {
		if err := s.lastAccess(ctx, id, &out.Grants[i]); err != nil {
			return nil, err
		}
	}
	if out.Links, err = s.createdLinks(ctx, `WHERE l.created_by = $1 AND (l.revoked_at IS NULL OR l.revoked_at > now() - interval '30 days')`, id); err != nil {
		return nil, err
	}
	if out.Devices, err = s.queryDevices(ctx, `WHERE d.user_id = $1 AND d.revoked_at IS NULL`, id); err != nil {
		return nil, err
	}
	out.Tokens, err = s.ListTokens(ctx, Actor{User: u})
	return out, err
}

// heldGrants loads grants (grantSelect) with their folder's path, newest
// first. where may use $1.. with args.
func (s *Service) heldGrants(ctx context.Context, where string, args ...any) ([]HeldGrant, error) {
	rows, err := s.DB.Query(ctx, grantSelect+where+` ORDER BY g.created_at DESC LIMIT 2000`, args...)
	if err != nil {
		return nil, err
	}
	var gs []Grant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		gs = append(gs, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]HeldGrant, 0, len(gs))
	for _, g := range gs {
		h := HeldGrant{Grant: g, Via: map[string]string{"user": "direct", "group": "group", "all_staff": "all_staff"}[g.PrincipalType]}
		h.Node = NodeRef{ID: g.NodeID, Name: g.From.Name}
		h.Grant.From = nil
		if err := s.DB.QueryRow(ctx, `SELECT `+pathOf("$1::uuid"), g.NodeID).Scan(&h.Node.Path); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// lastAccess fills in the person's latest activity under the grant's folder.
func (s *Service) lastAccess(ctx context.Context, user uuid.UUID, h *HeldGrant) error {
	return s.DB.QueryRow(ctx, `SELECT max(e.at) FROM events e
		WHERE e.actor_id = $1 AND e.at > now() - make_interval(days => $3)
		  AND EXISTS (SELECT 1 FROM node_paths np WHERE np.ancestor_id = $2 AND np.descendant_id = e.node_id)`,
		user, h.NodeID, activityDays).Scan(&h.LastAccessAt)
}

func (s *Service) createdLinks(ctx context.Context, where string, args ...any) ([]CreatedLink, error) {
	rows, err := s.DB.Query(ctx, `SELECT l.id, l.node_id, l.mode, l.token_enc, l.password_hash IS NOT NULL, l.expires_at, l.max_uses, l.uses,
			l.created_by, u.name, l.created_at, l.revoked_at, n.name, n.parent_id IS NULL, `+pathOf("n.id")+`
		FROM share_links l JOIN users u ON u.id = l.created_by JOIN nodes n ON n.id = l.node_id `+where+`
		ORDER BY l.created_at DESC LIMIT 2000`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CreatedLink{}
	for rows.Next() {
		var (
			l      CreatedLink
			enc    []byte
			by     uuid.UUID
			name   string
			isRoot bool
		)
		if err := rows.Scan(&l.ID, &l.NodeID, &l.Mode, &enc, &l.HasPassword, &l.ExpiresAt, &l.MaxUses, &l.Uses, &by, &name,
			&l.CreatedAt, &l.RevokedAt, &l.Node.Name, &isRoot, &l.Node.Path); err != nil {
			return nil, err
		}
		l.CreatedBy = &UserRef{ID: by, Name: name}
		l.Node.ID, l.Node.Name = l.NodeID, rootName(l.Node.Name, isRoot)
		if l.RevokedAt == nil {
			if tok := s.openToken(enc); tok != "" {
				l.URL = s.linkURL(tok)
			}
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// StaleGrant is a guest's grant they haven't used.
type StaleGrant struct {
	HeldGrant
	User       Principal  `json:"user"`
	LastSeenAt *time.Time `json:"last_seen_at"`
}

// StaleGuestGrants lists grants held by guests (directly or through a
// group) older than days, with no activity by them at or under the folder
// in that time: contractor access that has gone quiet.
func (s *Service) StaleGuestGrants(ctx context.Context, a Actor, days int) ([]StaleGrant, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if days <= 0 || days > activityDays {
		days = 30
	}
	rows, err := s.DB.Query(ctx, `SELECT g.id, u.id, u.name, u.email, u.last_seen_at
		FROM users u
		JOIN grants g ON (g.principal_type = 'user' AND g.principal_id = u.id)
			OR (g.principal_type = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = u.id))
		WHERE u.base_role = 'guest' AND u.disabled_at IS NULL AND `+liveGrant+`
		  AND g.created_at < now() - make_interval(days => $1)
		  AND NOT EXISTS (SELECT 1 FROM events e WHERE e.actor_id = u.id AND e.at > now() - make_interval(days => $1)
		      AND EXISTS (SELECT 1 FROM node_paths np WHERE np.ancestor_id = g.node_id AND np.descendant_id = e.node_id))
		ORDER BY u.name, g.created_at LIMIT 2000`, days)
	if err != nil {
		return nil, err
	}
	type row struct {
		grant uuid.UUID
		user  Principal
		seen  *time.Time
	}
	var rs []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.grant, &r.user.ID, &r.user.Name, &r.user.Email, &r.seen); err != nil {
			rows.Close()
			return nil, err
		}
		rs = append(rs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []StaleGrant{}
	for _, r := range rs {
		hs, err := s.heldGrants(ctx, `WHERE g.id = $1`, r.grant)
		if err != nil {
			return nil, err
		}
		if len(hs) == 1 {
			out = append(out, StaleGrant{HeldGrant: hs[0], User: r.user, LastSeenAt: r.seen})
		}
	}
	return out, nil
}

type Expiring struct {
	Grants []HeldGrant   `json:"grants"`
	Links  []CreatedLink `json:"links"`
}

// ExpiringAccess lists grants and live share links that expire within days.
func (s *Service) ExpiringAccess(ctx context.Context, a Actor, days int) (*Expiring, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if days <= 0 || days > 365 {
		days = 14
	}
	gs, err := s.heldGrants(ctx, `WHERE g.expires_at > now() AND g.expires_at <= now() + make_interval(days => $1)`, days)
	if err != nil {
		return nil, err
	}
	ls, err := s.createdLinks(ctx, `WHERE l.revoked_at IS NULL AND l.expires_at > now() AND l.expires_at <= now() + make_interval(days => $1)`, days)
	if err != nil {
		return nil, err
	}
	return &Expiring{Grants: gs, Links: ls}, nil
}

// ---- Review decisions ----

type ReviewIn struct {
	Items []ReviewItem `json:"items"`
	Note  string       `json:"note"`
}

type ReviewItem struct {
	Type   string    `json:"type"`   // grant | link
	ID     uuid.UUID `json:"id"`     //
	Action string    `json:"action"` // confirm | revoke
	// ExpiresAt, on confirm, sets a new expiry (null clears it; left out
	// keeps it).
	ExpiresAt OptTime `json:"expires_at"`
}

type ReviewOut struct {
	Confirmed int         `json:"confirmed"`
	Revoked   int         `json:"revoked"`
	Missing   []uuid.UUID `json:"missing"` // already gone (revoked, expired, deleted)
}

// Review confirms or revokes grants and links in bulk, all or nothing.
// Each item is audited (access.reviewed, or access.revoked / link.revoked
// with review: true), then the batch (access.review).
func (s *Service) Review(ctx context.Context, a Actor, in ReviewIn) (*ReviewOut, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if len(in.Items) == 0 || len(in.Items) > 1000 {
		return nil, errf(ErrInvalid, "review 1 to 1000 items at a time")
	}
	note := strings.TrimSpace(in.Note)
	for _, it := range in.Items {
		if (it.Type != "grant" && it.Type != "link") || (it.Action != "confirm" && it.Action != "revoke") {
			return nil, errf(ErrInvalid, "each item needs type grant|link and action confirm|revoke")
		}
		if it.ExpiresAt.Time != nil && !it.ExpiresAt.Time.After(time.Now()) {
			return nil, errf(ErrInvalid, "expires_at is in the past")
		}
	}
	out := &ReviewOut{Missing: []uuid.UUID{}}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		for _, it := range in.Items {
			ok, err := s.reviewOne(ctx, tx, a, it, note)
			if err != nil {
				return err
			}
			switch {
			case !ok:
				out.Missing = append(out.Missing, it.ID)
			case it.Action == "confirm":
				out.Confirmed++
			default:
				out.Revoked++
			}
		}
		return s.emit(ctx, tx, a, EventIn{Type: "access.review", Data: map[string]any{
			"confirmed": out.Confirmed, "revoked": out.Revoked, "missing": len(out.Missing), "note": note}})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) reviewOne(ctx context.Context, tx pgx.Tx, a Actor, it ReviewItem, note string) (bool, error) {
	var (
		node uuid.UUID
		data = map[string]any{"action": it.Action, "note": note}
		typ  = "access.reviewed"
		err  error
	)
	switch {
	case it.Type == "grant" && it.Action == "confirm":
		var exp *time.Time
		err = tx.QueryRow(ctx, `UPDATE grants SET reviewed_at = now(), reviewed_by = $2,
				expires_at = CASE WHEN $3 THEN $4 ELSE expires_at END
			WHERE id = $1 AND (expires_at IS NULL OR expires_at > now()) RETURNING node_id, expires_at`,
			it.ID, a.userID(), it.ExpiresAt.Set, it.ExpiresAt.Time).Scan(&node, &exp)
		data["grant_id"], data["expires_at"] = it.ID, exp
	case it.Type == "grant":
		g, gerr := scanGrant(tx.QueryRow(ctx, grantSelect+`WHERE g.id = $1`, it.ID))
		if errors.Is(gerr, pgx.ErrNoRows) {
			return false, nil
		}
		if gerr != nil {
			return false, gerr
		}
		if _, err := tx.Exec(ctx, `DELETE FROM grants WHERE id = $1`, it.ID); err != nil {
			return false, err
		}
		name := "All staff"
		var pid *uuid.UUID
		if g.Principal != nil {
			name, pid = g.Principal.Name, &g.Principal.ID
		}
		node, typ = g.NodeID, "access.revoked"
		// principal_id: the changes feed resets only the grantee (changes.go).
		data["grant_id"], data["principal_type"], data["principal_id"], data["principal_name"], data["role"], data["review"] =
			it.ID, g.PrincipalType, pid, name, g.Role, true
	case it.Action == "confirm":
		var exp *time.Time
		err = tx.QueryRow(ctx, `UPDATE share_links SET reviewed_at = now(), reviewed_by = $2,
				expires_at = CASE WHEN $3 THEN $4 ELSE expires_at END
			WHERE id = $1 AND revoked_at IS NULL RETURNING node_id, expires_at`,
			it.ID, a.userID(), it.ExpiresAt.Set, it.ExpiresAt.Time).Scan(&node, &exp)
		data["link_id"], data["expires_at"] = it.ID, exp
	default:
		err = tx.QueryRow(ctx, `UPDATE share_links SET revoked_at = now(), revoked_by = $2 WHERE id = $1 AND revoked_at IS NULL RETURNING node_id`,
			it.ID, a.userID()).Scan(&node)
		typ = "link.revoked"
		data["link_id"], data["review"] = it.ID, true
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, s.emit(ctx, tx, a, EventIn{Type: typ, NodeID: &node, Data: data})
}
