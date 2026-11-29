package core

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func requireAdmin(a Actor) error {
	if !a.User.IsAdmin() || a.Scope != nil && a.Scope.ReadOnly {
		return ErrForbidden
	}
	return nil
}

// ---- Groups ----

func (s *Service) ListGroups(ctx context.Context, a Actor) ([]GroupRef, error) {
	if a.User.IsGuest() {
		return []GroupRef{}, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT g.id, g.name, (SELECT count(*) FROM group_members m WHERE m.group_id = g.id) FROM groups g ORDER BY g.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GroupRef{}
	for rows.Next() {
		var g GroupRef
		if err := rows.Scan(&g.ID, &g.Name, &g.MemberCount); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Service) CreateGroup(ctx context.Context, a Actor, name string) (*GroupRef, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return nil, errf(ErrInvalid, "group name is required")
	}
	g := &GroupRef{ID: newID(), Name: name}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO groups (id, name, created_by) VALUES ($1,$2,$3)`, g.ID, name, a.userID()); err != nil {
			if isUnique(err) {
				return errf(ErrConflict, "a group with that name exists")
			}
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "group.created", Data: map[string]any{"group_id": g.ID, "name": name}})
	})
	return g, err
}

func (s *Service) RenameGroup(ctx context.Context, a Actor, id uuid.UUID, name string) error {
	if err := requireAdmin(a); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errf(ErrInvalid, "group name is required")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE groups SET name = $2 WHERE id = $1`, id, name)
		if err != nil {
			if isUnique(err) {
				return errf(ErrConflict, "a group with that name exists")
			}
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.emit(ctx, tx, a, EventIn{Type: "group.updated", Data: map[string]any{"group_id": id, "name": name}})
	})
}

func (s *Service) DeleteGroup(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := requireAdmin(a); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Its members lose what it was granted: the changes feed resets them
		// (changes.go). The list goes on the event, which only admins read.
		var members []uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(user_id), '{}') FROM group_members WHERE group_id = $1`, id).Scan(&members); err != nil {
			return err
		}
		var name string
		if err := tx.QueryRow(ctx, `DELETE FROM groups WHERE id = $1 RETURNING name`, id).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM grants WHERE principal_type = 'group' AND principal_id = $1`, id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "group.deleted", Data: map[string]any{"group_id": id, "name": name, "members": members}})
	})
}

func (s *Service) GroupMembers(ctx context.Context, a Actor, id uuid.UUID) ([]User, error) {
	if a.User.IsGuest() {
		return nil, ErrForbidden
	}
	rows, err := s.DB.Query(ctx, `SELECT u.id, u.subject, coalesce(u.username, ''), u.email, u.name, u.is_staff, u.base_role, u.capabilities, u.last_seen_at, u.disabled_at, u.writes_paused_at, u.kind, u.description, u.guard_exempt
		FROM group_members m JOIN users u ON u.id = m.user_id WHERE m.group_id = $1 ORDER BY u.name`, id)
	if err != nil {
		return nil, err
	}
	return collectUsers(rows)
}

func (s *Service) SetGroupMember(ctx context.Context, a Actor, groupID, userID uuid.UUID, add bool) error {
	if err := requireAdmin(a); err != nil {
		return err
	}
	if add {
		if err := s.refuseScriptPrincipal(ctx, userID); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var q string
		if add {
			q = `INSERT INTO group_members (group_id, user_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`
		} else {
			q = `DELETE FROM group_members WHERE group_id = $1 AND user_id = $2`
		}
		if _, err := tx.Exec(ctx, q, groupID, userID); err != nil {
			return errf(ErrInvalid, "unknown group or person")
		}
		return s.emit(ctx, tx, a, EventIn{Type: "group.updated", Data: map[string]any{"group_id": groupID, "member": userID, "added": add}})
	})
}

// ---- Invites ----

// AccessGranter records who may use the drive, acting as the admin who
// asked: the built-in one keeps local accounts; a deployment may plug in an
// external access service instead.
type AccessGranter interface {
	Grant(ctx context.Context, actor *User, g GrantRequest) (Identity, error)
	Revoke(ctx context.Context, actor *User, email, reason string) error
}

// AccessLister is implemented by granters that can list everyone with access.
type AccessLister interface {
	Grants(ctx context.Context, actor *User) ([]CentralAccess, error)
}

type GrantRequest struct {
	Username  string
	Email     string
	Name      string
	Role      string // guest | member
	ExpiresAt *time.Time
	Reason    string
}

// CentralAccess is one person's drive grant as an external access service
// records it.
type CentralAccess struct {
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Role        string     `json:"role"`
	Permissions []string   `json:"permissions"`
	Enabled     bool       `json:"enabled"`
	ExpiresAt   *time.Time `json:"expires_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

type InviteIn struct {
	Username  string     `json:"username"`
	Email     string     `json:"email"`
	Password  string     `json:"password"`
	Name      string     `json:"name"`
	BaseRole  string     `json:"base_role"`
	ExpiresAt *time.Time `json:"expires_at"`
	Reason    string     `json:"reason"`
}

// StaffEmail reports whether an address is on one of the staff domains.
// Only staff addresses can be made members: members see team-wide folders.
func (s *Service) StaffEmail(email string) bool {
	email = strings.ToLower(email)
	for _, d := range s.StaffDomains {
		if strings.HasSuffix(email, "@"+d) {
			return true
		}
	}
	return false
}

func (s *Service) checkGrantRole(email, role string) error {
	switch role {
	case "guest":
		return nil
	case "member":
		if len(s.StaffDomains) > 0 && !s.StaffEmail(email) {
			return errf(ErrInvalid, "only staff domains can be members")
		}
		return nil
	case "admin":
		return nil
	}
	return errf(ErrInvalid, "role must be admin, member or guest")
}

// Invite grants a person drive access through the granter (an external
// access service, when one is plugged in), then records them locally.
func (s *Service) Invite(ctx context.Context, a Actor, g AccessGranter, in InviteIn) (*User, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	if !strings.Contains(in.Email, "@") {
		return nil, errf(ErrInvalid, "a valid email is required")
	}

	if in.BaseRole == "" {
		in.BaseRole = "guest"
	}
	if err := s.checkGrantRole(in.Email, in.BaseRole); err != nil {
		return nil, err
	}
	var id Identity
	if g != nil {
		var err error
		id, err = g.Grant(ctx, a.User, GrantRequest{Username: in.Username, Email: in.Email, Name: in.Name, Role: in.BaseRole, ExpiresAt: in.ExpiresAt, Reason: in.Reason})
		if err != nil {
			return nil, err
		}
	} else {
		id = Identity{Subject: "local:" + in.Email, Username: in.Username, Email: in.Email, Name: in.Name}
	}
	id.BaseRole, id.IsStaff = in.BaseRole, in.BaseRole != "guest"
	if prev, err := s.userByEmail(ctx, in.Email); err == nil {
		id.Subject = prev.Subject // already known: keep their identity
	}
	u, err := s.UpsertUser(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.BaseRole != in.BaseRole || u.DisabledAt != nil {
		if _, err := s.DB.Exec(ctx, `UPDATE users SET base_role = $2, disabled_at = NULL WHERE id = $1`, u.ID, in.BaseRole); err != nil {
			return nil, err
		}
		u.BaseRole, u.DisabledAt = in.BaseRole, nil
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		return s.emit(ctx, tx, a, EventIn{Type: "user.invited", Data: map[string]any{
			"user_id": u.ID, "email": u.Email, "base_role": in.BaseRole, "expires_at": in.ExpiresAt, "reason": in.Reason}})
	})
	return u, err
}

// RevokeAccess ends a person's drive access through the granter and marks them removed
// here. Their files and grants stay; an admin can invite them again.
func (s *Service) RevokeAccess(ctx context.Context, a Actor, g AccessGranter, id uuid.UUID, reason string) (*User, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return nil, errf(ErrInvalid, "a reason is required; it is recorded in the audit log")
	}
	target, err := s.UserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if target.ID == a.User.ID {
		return nil, errf(ErrInvalid, "you can't remove your own access")
	}
	if g != nil {
		if err := g.Revoke(ctx, a.User, target.Email, reason); err != nil {
			return nil, err
		}
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "user.removed", Data: map[string]any{"user_id": id, "email": target.Email, "reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	return s.UserByID(ctx, id)
}

// ---- Events ----

type EventQuery struct {
	Type           string
	ActorID        *uuid.UUID
	NodeID         *uuid.UUID
	IncludeRoutine bool
	Cursor         string
	Limit          int
	// hidePrivate leaves out PrivateEventType events that don't record an
	// admin's override (item and folder activity).
	hidePrivate bool
}

const eventSelect = `SELECT e.id, e.seq, e.type, e.routine, CASE WHEN e.actor_kind = 'user' AND u.kind = 'service' THEN 'service' ELSE e.actor_kind END, e.actor_id, u.name, e.channel,
	e.node_id, n.name, n.parent_id IS NULL, e.data, e.client, e.at
FROM events e LEFT JOIN users u ON u.id = e.actor_id LEFT JOIN nodes n ON n.id = e.node_id `

func (s *Service) queryEvents(ctx context.Context, where string, args []any, q EventQuery) (*Page[Event], error) {
	q.Limit = eventLimit(q.Limit)
	where, args = eventConds(where, args, q)
	rows, err := s.DB.Query(ctx, eventSelect+"WHERE "+where+" ORDER BY e.seq DESC LIMIT "+strconv.Itoa(q.Limit+1), args...)
	if err != nil {
		return nil, err
	}
	items, err := scanEvents(rows)
	if err != nil {
		return nil, err
	}
	out := &Page[Event]{Items: items}
	if len(out.Items) > q.Limit {
		out.Items = out.Items[:q.Limit]
		c := strconv.FormatInt(out.Items[len(out.Items)-1].Seq, 10)
		out.NextCursor = &c
	}
	return out, nil
}

func eventLimit(n int) int {
	if n <= 0 || n > 200 {
		return 100
	}
	return n
}

// eventConds adds the query's filters and cursor to where.
func eventConds(where string, args []any, q EventQuery) (string, []any) {
	conds := []string{where}
	if !q.IncludeRoutine {
		conds = append(conds, "NOT e.routine")
	}
	if q.hidePrivate {
		args = append(args, privateEventTypes)
		conds = append(conds, "(e.actor_kind = 'admin_override' OR NOT e.type = ANY($"+strconv.Itoa(len(args))+"))")
	}
	if q.Type != "" {
		args = append(args, q.Type)
		conds = append(conds, "e.type = $"+strconv.Itoa(len(args)))
	}
	if q.ActorID != nil {
		args = append(args, *q.ActorID)
		conds = append(conds, "e.actor_id = $"+strconv.Itoa(len(args)))
	}
	if q.NodeID != nil {
		args = append(args, *q.NodeID)
		conds = append(conds, "e.node_id = $"+strconv.Itoa(len(args)))
	}
	if q.Cursor != "" {
		if seq, err := strconv.ParseInt(q.Cursor, 10, 64); err == nil {
			args = append(args, seq)
			conds = append(conds, "e.seq < $"+strconv.Itoa(len(args)))
		}
	}
	return strings.Join(conds, " AND "), args
}

// Older item-level downloads included the generated path in their audit
// data. Strip it when projecting those records for activity and delivery.
func (e *Event) redactGeneratedDownloadPath() {
	if e.Type == "file.downloaded" && e.Data["generated_id"] != nil {
		delete(e.Data, "path")
	}
}

// A re-point's event holds its targets' ids only (an earlier build stored
// their names too): names are added per viewer by nameEventTargets.
func (e *Event) redactTargetNames() {
	if e.Type == "shortcut.retargeted" {
		delete(e.Data, "from_name")
		delete(e.Data, "to_name")
	}
}

// nameEventTargets names the targets that re-point events mention, each
// only when the viewer can read it now with their own access (an admin's
// override doesn't count, as in openTargets): a target they can't open
// stays an id, which the web app shows as "an item you can't open".
func (s *Service) nameEventTargets(ctx context.Context, a Actor, items []Event) error {
	var ids []uuid.UUID
	for _, e := range items {
		if e.Type != "shortcut.retargeted" {
			continue
		}
		for _, k := range []string{"from_target_id", "to_target_id"} {
			if v, _ := e.Data[k].(string); v != "" {
				if id, err := uuid.Parse(v); err == nil {
					ids = append(ids, id)
				}
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	names := map[string]string{}
	if a.User != nil {
		uid, staff := userArgs(a)
		rows, err := s.DB.Query(ctx, `SELECT n.id::text, n.name FROM nodes n
			WHERE n.id = ANY($3) AND n.trashed_at IS NULL AND drive_access_rank($1::uuid, $2, false, n.id) >= 1
			  AND ($4::uuid IS NULL OR EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $4 AND descendant_id = n.id))`,
			uid, staff, ids, scopeRoot(a))
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				rows.Close()
				return err
			}
			names[id] = name
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for i := range items {
		e := &items[i]
		if e.Type != "shortcut.retargeted" {
			continue
		}
		for k, n := range map[string]string{"from_target_id": "from_name", "to_target_id": "to_name"} {
			if v, _ := e.Data[k].(string); v != "" && names[v] != "" {
				e.Data[n] = names[v]
			}
		}
	}
	return nil
}

func scanEvents(rows pgx.Rows) ([]Event, error) {
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var (
			e        Event
			nodeRoot *bool
		)
		if err := rows.Scan(&e.ID, &e.Seq, &e.Type, &e.Routine, &e.Actor.Kind, &e.Actor.ID, &e.Actor.Name, &e.Channel,
			&e.NodeID, &e.NodeName, &nodeRoot, &e.Data, &e.Client, &e.At); err != nil {
			return nil, err
		}
		e.takeOrigin()
		if nodeRoot != nil && *nodeRoot {
			root := "Drive"
			e.NodeName = &root
		}
		if e.Actor.Kind == "link" && e.Actor.Name == nil {
			l := "Share link"
			e.Actor.Name = &l
		}
		e.redactGeneratedDownloadPath()
		e.redactTargetNames()
		out = append(out, e)
	}
	return out, rows.Err()
}

// folderEvents pages the events under a folder that the caller can read.
// Bounded: it scans at most a window of the newest matching events (10 pages,
// at most 2,000), checks their nodes once, and keeps the readable ones. The
// cursor is the last event scanned, not the last one shown, so a window that
// is all unreadable (a busy restricted area) still moves the next page on;
// such a page can come back short or empty with a cursor.
func (s *Service) folderEvents(ctx context.Context, a Actor, folder uuid.UUID, q EventQuery) (*Page[Event], error) {
	q.Limit = eventLimit(q.Limit)
	window := min(q.Limit*10, 2000)
	where, args := eventConds(`e.node_id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)`, []any{folder}, q)
	rows, err := s.DB.Query(ctx, `SELECT e.seq, e.node_id FROM events e WHERE `+where+` ORDER BY e.seq DESC LIMIT `+strconv.Itoa(window), args...)
	if err != nil {
		return nil, err
	}
	type cand struct {
		seq  int64
		node uuid.UUID
	}
	var cands []cand
	var nodes []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.seq, &c.node); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
		if !seen[c.node] {
			seen[c.node] = true
			nodes = append(nodes, c.node)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ok, err := s.readableIDs(ctx, s.DB, a, nodes)
	if err != nil {
		return nil, err
	}
	var keep []int64
	var next *string
	for i, c := range cands {
		if !ok[c.node] {
			continue
		}
		if len(keep) == q.Limit {
			// Another readable one follows: page after the last shown.
			cur := strconv.FormatInt(cands[i-1].seq, 10)
			next = &cur
			break
		}
		keep = append(keep, c.seq)
	}
	if next == nil && len(cands) == window {
		// The window was full: older events may follow it.
		cur := strconv.FormatInt(cands[len(cands)-1].seq, 10)
		next = &cur
	}
	out := &Page[Event]{Items: []Event{}, NextCursor: next}
	if len(keep) == 0 {
		return out, nil
	}
	erows, err := s.DB.Query(ctx, eventSelect+`WHERE e.seq = ANY($1) ORDER BY e.seq DESC`, keep)
	if err != nil {
		return nil, err
	}
	if out.Items, err = scanEvents(erows); err != nil {
		return nil, err
	}
	return out, nil
}

// NodeActivity lists events on a node and, for folders, its subtree.
func (s *Service) NodeActivity(ctx context.Context, a Actor, id uuid.UUID, q EventQuery) (*Page[Event], error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	q.hidePrivate = true // who is told about a link's uploads isn't the folder's news
	var p *Page[Event]
	if n.Kind == "folder" {
		// Reading the folder doesn't mean reading everything in it: each
		// event's node is checked as loadNode would, so a restricted area's
		// names and tags stay inside it.
		p, err = s.folderEvents(ctx, a, id, q)
	} else {
		p, err = s.queryEvents(ctx, "e.node_id = $1", []any{id}, q)
	}
	if err != nil {
		return nil, err
	}
	return p, s.nameEventTargets(ctx, a, p.Items)
}

// AdminEvents is the drive-wide audit log.
func (s *Service) AdminEvents(ctx context.Context, a Actor, q EventQuery) (*Page[Event], error) {
	if !a.User.IsAdmin() {
		return nil, ErrForbidden
	}
	p, err := s.queryEvents(ctx, "true", nil, q)
	if err != nil {
		return nil, err
	}
	return p, s.nameEventTargets(ctx, a, p.Items)
}

// EventBySeq loads one event (live feed, webhooks).
func (s *Service) EventBySeq(ctx context.Context, seq int64) (*Event, *uuid.UUID, error) {
	var (
		e        Event
		nodeRoot *bool
		parent   *uuid.UUID
	)
	err := s.DB.QueryRow(ctx, `SELECT e.id, e.seq, e.type, e.routine, CASE WHEN e.actor_kind = 'user' AND u.kind = 'service' THEN 'service' ELSE e.actor_kind END, e.actor_id, u.name, e.channel,
		e.node_id, n.name, n.parent_id IS NULL, e.data, e.client, e.at, n.parent_id
		FROM events e LEFT JOIN users u ON u.id = e.actor_id LEFT JOIN nodes n ON n.id = e.node_id WHERE e.seq = $1`, seq).
		Scan(&e.ID, &e.Seq, &e.Type, &e.Routine, &e.Actor.Kind, &e.Actor.ID, &e.Actor.Name, &e.Channel,
			&e.NodeID, &e.NodeName, &nodeRoot, &e.Data, &e.Client, &e.At, &parent)
	if err != nil {
		return nil, nil, err
	}
	e.takeOrigin()
	e.redactGeneratedDownloadPath()
	e.redactTargetNames()
	return &e, parent, nil
}

// CanRead reports whether a person can currently read a node (live feed and
// webhook delivery re-check access per event).
func (s *Service) CanRead(ctx context.Context, u *User, id uuid.UUID) bool {
	var rank int
	if err := s.DB.QueryRow(ctx, `SELECT drive_access_rank($1, $2, $3, $4)`, u.ID, u.IsStaff, u.IsAdmin(), id).Scan(&rank); err != nil {
		return false
	}
	return rank >= RankViewer
}

type Stats struct {
	StorageBytes int64 `json:"storage_bytes"`
	Files        int64 `json:"files"`
	Folders      int64 `json:"folders"`
	Users        int64 `json:"users"`
	Guests       int64 `json:"guests"`
	ActiveLinks  int64 `json:"active_links"`
	JobsQueued   int64 `json:"jobs_queued"`
	EmbedBacklog int64 `json:"embed_backlog"`
	// JobsDeferred are the low-priority jobs waiting (deferred.go), part of
	// jobs_queued; DeferredFoldersWaiting the folders whose deferred work
	// waits for their uploads to go quiet.
	JobsDeferred           int64 `json:"jobs_deferred"`
	DeferredFoldersWaiting int64 `json:"deferred_folders_waiting"`
}

func (s *Service) Stats(ctx context.Context, a Actor) (*Stats, error) {
	if a.User != nil && !a.User.IsAdmin() {
		return nil, ErrForbidden
	}
	var st Stats
	err := s.DB.QueryRow(ctx, `SELECT
		(SELECT coalesce(sum(size), 0) FROM (SELECT DISTINCT ON (object_key) size FROM versions WHERE status = 'ready') o),
		(SELECT count(*) FROM nodes WHERE kind = 'file' AND trashed_at IS NULL AND current_version_id IS NOT NULL),
		(SELECT count(*) FROM nodes WHERE kind = 'folder' AND trashed_at IS NULL),
		(SELECT count(*) FROM users WHERE disabled_at IS NULL AND kind = 'person'),
		(SELECT count(*) FROM users WHERE disabled_at IS NULL AND base_role = 'guest'),
		(SELECT count(*) FROM share_links WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())),
		(SELECT count(*) FROM jobs WHERE status IN ('queued','running')),
		(SELECT count(*) FROM chunks WHERE embedding IS NULL)`).
		Scan(&st.StorageBytes, &st.Files, &st.Folders, &st.Users, &st.Guests, &st.ActiveLinks, &st.JobsQueued, &st.EmbedBacklog)
	if err != nil {
		return nil, err
	}
	dq, err := s.deferredQueue(ctx)
	if err != nil {
		return nil, err
	}
	st.JobsDeferred, st.DeferredFoldersWaiting = int64(dq.Waiting), int64(dq.FoldersWaitingForUploads)
	return &st, nil
}
