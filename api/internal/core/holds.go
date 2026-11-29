package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Legal holds, retention and quotas are folder policies set by admins.
// They are enforced in the same transactions as the changes they guard, so
// a hold placed a moment ago already stops a trash in flight.

type Hold struct {
	ID            uuid.UUID  `json:"id"`
	Node          NodeRef    `json:"node"`
	Reason        string     `json:"reason"`
	CreatedBy     *UserRef   `json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
	ReleasedAt    *time.Time `json:"released_at"`
	ReleasedBy    *UserRef   `json:"released_by"`
	ReleaseReason *string    `json:"release_reason"`
}

// NodeRef names a node for admin listings, with its path ("/Projects/Alpha").
type NodeRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Path string    `json:"path"`
}

// pathOf is a SQL expression for a node's path from the root, given the
// node id column (the root itself is "/").
func pathOf(col string) string {
	return `('/' || coalesce((SELECT string_agg(pa.name, '/' ORDER BY pp.depth DESC) FROM node_paths pp
		JOIN nodes pa ON pa.id = pp.ancestor_id WHERE pp.descendant_id = ` + col + ` AND pa.parent_id IS NOT NULL), ''))`
}

func rootName(name string, isRoot bool) string {
	if isRoot {
		return "Drive"
	}
	return name
}

// holdSelect takes the node's path expression as its one %s.
const holdSelect = `SELECT h.id, h.node_id, n.name, n.parent_id IS NULL, %s, h.reason, h.created_by, coalesce(cu.name, ''),
	h.created_at, h.released_at, h.released_by, ru.name, h.release_reason
FROM legal_holds h JOIN nodes n ON n.id = h.node_id
LEFT JOIN users cu ON cu.id = h.created_by LEFT JOIN users ru ON ru.id = h.released_by `

func (s *Service) queryHolds(ctx context.Context, q querier, where string, args ...any) ([]Hold, error) {
	rows, err := q.Query(ctx, fmt.Sprintf(holdSelect, pathOf("n.id"))+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Hold{}
	for rows.Next() {
		var (
			h        Hold
			isRoot   bool
			cby, rby *uuid.UUID
			cname    string
			rname    *string
		)
		if err := rows.Scan(&h.ID, &h.Node.ID, &h.Node.Name, &isRoot, &h.Node.Path, &h.Reason, &cby, &cname,
			&h.CreatedAt, &h.ReleasedAt, &rby, &rname, &h.ReleaseReason); err != nil {
			return nil, err
		}
		h.Node.Name = rootName(h.Node.Name, isRoot)
		if cby != nil {
			h.CreatedBy = &UserRef{ID: *cby, Name: cname}
		}
		if rby != nil {
			h.ReleasedBy = &UserRef{ID: *rby, Name: deref(rname)}
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ListHolds lists legal holds, active first, newest first.
func (s *Service) ListHolds(ctx context.Context, a Actor, activeOnly bool) ([]Hold, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	return s.queryHolds(ctx, s.DB, `WHERE $1::boolean = false OR h.released_at IS NULL
		ORDER BY h.released_at IS NULL DESC, h.created_at DESC LIMIT 500`, activeOnly)
}

// PlaceHold puts a folder (and everything in it) on legal hold.
func (s *Service) PlaceHold(ctx context.Context, a Actor, nodeID uuid.UUID, reason string) (*Hold, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2000 {
		return nil, errf(ErrInvalid, "a reason is required (up to 2000 characters)")
	}
	n, err := s.loadNode(ctx, s.DB, a, nodeID, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "legal holds go on folders")
	}
	id := newID()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO legal_holds (id, node_id, reason, created_by) VALUES ($1,$2,$3,$4)`,
			id, nodeID, reason, a.userID()); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "hold.placed", NodeID: &nodeID, Data: map[string]any{"hold_id": id, "name": n.Name, "reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	hs, err := s.queryHolds(ctx, s.DB, `WHERE h.id = $1`, id)
	if err != nil || len(hs) == 0 {
		return nil, err
	}
	return &hs[0], nil
}

// ReleaseHold ends a hold. The row stays, with who released it and why.
func (s *Service) ReleaseHold(ctx context.Context, a Actor, id uuid.UUID, reason string) (*Hold, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2000 {
		return nil, errf(ErrInvalid, "a reason is required (up to 2000 characters)")
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var nodeID uuid.UUID
		err := tx.QueryRow(ctx, `UPDATE legal_holds SET released_at = now(), released_by = $2, release_reason = $3
			WHERE id = $1 AND released_at IS NULL RETURNING node_id`, id, a.userID(), reason).Scan(&nodeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errf(ErrNotFound, "no active hold with that id")
		}
		if err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "hold.released", NodeID: &nodeID, Data: map[string]any{"hold_id": id, "reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	hs, err := s.queryHolds(ctx, s.DB, `WHERE h.id = $1`, id)
	if err != nil || len(hs) == 0 {
		return nil, err
	}
	return &hs[0], nil
}

// checkHold refuses an action on id while an active hold covers it. whole
// means the action takes the subtree with it (trash, purge), so a hold on
// a folder inside counts too. The reason isn't shown: it may be privileged.
func checkHold(ctx context.Context, q querier, id uuid.UUID, whole bool, what string) error {
	var (
		name   string
		isRoot bool
	)
	err := q.QueryRow(ctx, `SELECT n.name, n.parent_id IS NULL FROM legal_holds h JOIN nodes n ON n.id = h.node_id
		WHERE h.released_at IS NULL AND (
			EXISTS (SELECT 1 FROM node_paths np WHERE np.ancestor_id = h.node_id AND np.descendant_id = $1)
			OR ($2 AND EXISTS (SELECT 1 FROM node_paths np WHERE np.ancestor_id = $1 AND np.descendant_id = h.node_id)))
		LIMIT 1`, id, whole).Scan(&name, &isRoot)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return errf(ErrHeld, fmt.Sprintf("“%s” is on legal hold, so this can't be %s until an admin releases the hold", rootName(name, isRoot), what))
}

// checkHoldMove refuses moving a held folder, or anything inside one to
// somewhere outside it. Moves within the held folder are fine.
func checkHoldMove(ctx context.Context, q querier, id, to uuid.UUID) error {
	var (
		name   string
		isRoot bool
	)
	err := q.QueryRow(ctx, `SELECT n.name, n.parent_id IS NULL FROM legal_holds h JOIN nodes n ON n.id = h.node_id
		WHERE h.released_at IS NULL
		  AND EXISTS (SELECT 1 FROM node_paths np WHERE np.ancestor_id = h.node_id AND np.descendant_id = $1)
		  AND (h.node_id = $1 OR NOT EXISTS (SELECT 1 FROM node_paths np WHERE np.ancestor_id = h.node_id AND np.descendant_id = $2))
		LIMIT 1`, id, to).Scan(&name, &isRoot)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return errf(ErrHeld, fmt.Sprintf("“%s” is on legal hold, so nothing can be moved out of it until an admin releases the hold", rootName(name, isRoot)))
}

// checkRetention refuses deleting a subtree for good while any item in it
// is younger than a retention period that covers it. An item's age runs
// from its newest content (its last version, or creation for folders).
func (s *Service) checkRetention(ctx context.Context, q querier, id uuid.UUID) error {
	var some bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM folder_policies WHERE retention_days IS NOT NULL)`).Scan(&some); err != nil || !some {
		return err
	}
	var (
		folder, item string
		isRoot       bool
		days         int
		until        time.Time
	)
	var err error
	if s.DB.IsSQLite() {
		err = q.QueryRow(ctx, `SELECT pn.name, pn.parent_id IS NULL, m.name, p.retention_days,
				datetime(greatest(m.created_at, coalesce((SELECT max(v.created_at) FROM versions v WHERE v.node_id = m.id AND v.status = 'ready'), m.created_at)), '+' || p.retention_days || ' days')
			FROM node_paths xm
			JOIN nodes m ON m.id = xm.descendant_id
			JOIN node_paths pm ON pm.descendant_id = m.id
			JOIN folder_policies p ON p.node_id = pm.ancestor_id AND p.retention_days IS NOT NULL
			JOIN nodes pn ON pn.id = p.node_id
			WHERE xm.ancestor_id = $1
			  AND datetime(greatest(m.created_at, coalesce((SELECT max(v.created_at) FROM versions v WHERE v.node_id = m.id AND v.status = 'ready'), m.created_at)), '+' || p.retention_days || ' days') > datetime('now')
			ORDER BY 5 DESC LIMIT 1`, id).Scan(&folder, &isRoot, &item, &days, &until)
	} else {
		err = q.QueryRow(ctx, `SELECT pn.name, pn.parent_id IS NULL, m.name, p.retention_days,
				greatest(m.created_at, coalesce(lv.at, m.created_at)) + make_interval(days => p.retention_days)
			FROM node_paths xm
			JOIN nodes m ON m.id = xm.descendant_id
			JOIN node_paths pm ON pm.descendant_id = m.id
			JOIN folder_policies p ON p.node_id = pm.ancestor_id AND p.retention_days IS NOT NULL
			JOIN nodes pn ON pn.id = p.node_id
			LEFT JOIN LATERAL (SELECT max(v.created_at) AS at FROM versions v WHERE v.node_id = m.id AND v.status = 'ready') lv ON true
			WHERE xm.ancestor_id = $1
			  AND greatest(m.created_at, coalesce(lv.at, m.created_at)) > now() - make_interval(days => p.retention_days)
			ORDER BY 5 DESC LIMIT 1`, id).Scan(&folder, &isRoot, &item, &days, &until)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return errf(ErrRetained, fmt.Sprintf("“%s” keeps everything for %d days; “%s” can't be deleted forever before %s",
		rootName(folder, isRoot), days, item, until.UTC().Format("2 Jan 2006")))
}

// ---- Folder policies ----

type FolderPolicy struct {
	Node NodeRef `json:"node"`
	// RetentionDays is set on this folder; EffectiveRetentionDays is the
	// longest that applies here, from this folder or one above it.
	RetentionDays          *int   `json:"retention_days"`
	EffectiveRetentionDays *int   `json:"effective_retention_days"`
	QuotaBytes             *int64 `json:"quota_bytes"`
	UsedBytes              int64  `json:"used_bytes"`
	// Indexing is set on this folder ('full' | 'light' | nil);
	// EffectiveIndexing is what applies here: the nearest one set at or
	// above, else 'full'.
	Indexing          *string    `json:"indexing"`
	EffectiveIndexing string     `json:"effective_indexing"`
	Holds             []Hold     `json:"holds"` // active holds at or above the folder
	UpdatedBy         *UserRef   `json:"updated_by"`
	UpdatedAt         *time.Time `json:"updated_at"`
	// Archive is the folder's archive setting (nil when archiving is off).
	Archive *ArchivePolicy `json:"archive,omitempty"`
}

// policyEmpty is the WHERE that finds a folder_policies row holding nothing.
const policyEmpty = `retention_days IS NULL AND quota_bytes IS NULL AND indexing IS NULL
	AND archive_after_days IS NULL AND deep_archive_after_days IS NULL`

// FolderPolicyOf is a folder's governance at a glance, for its settings panel.
func (s *Service) FolderPolicyOf(ctx context.Context, a Actor, id uuid.UUID) (*FolderPolicy, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "policies go on folders")
	}
	p := &FolderPolicy{Node: NodeRef{ID: n.ID, Name: n.Name}}
	var (
		by   *uuid.UUID
		name *string
	)
	err = s.DB.QueryRow(ctx, `SELECT `+pathOf("$1::uuid")+`,
			(SELECT max(retention_days) FROM folder_policies fp JOIN node_paths np ON np.ancestor_id = fp.node_id WHERE np.descendant_id = $1),
			p.retention_days, p.quota_bytes, p.indexing, `+effectiveIndexingSQL("$1::uuid")+`, p.updated_by, u.name, p.updated_at
		FROM (SELECT 1) one LEFT JOIN folder_policies p ON p.node_id = $1 LEFT JOIN users u ON u.id = p.updated_by`, id).
		Scan(&p.Node.Path, &p.EffectiveRetentionDays, &p.RetentionDays, &p.QuotaBytes, &p.Indexing, &p.EffectiveIndexing, &by, &name, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if by != nil {
		p.UpdatedBy = &UserRef{ID: *by, Name: deref(name)}
	}
	if p.UsedBytes, err = subtreeBytes(ctx, s.DB, id); err != nil {
		return nil, err
	}
	p.Holds, err = s.queryHolds(ctx, s.DB, `WHERE h.released_at IS NULL
		AND h.node_id IN (SELECT ancestor_id FROM node_paths WHERE descendant_id = $1) ORDER BY h.created_at`, id)
	if err != nil {
		return nil, err
	}
	if s.archiveOn() {
		p.Archive, err = s.archivePolicy(ctx, a, NodeRef{ID: n.ID, Name: n.Name}, true)
	}
	return p, err
}

// ListPolicies lists every folder with a retention period or a quota.
func (s *Service) ListPolicies(ctx context.Context, a Actor) ([]FolderPolicy, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT p.node_id, n.name, n.parent_id IS NULL, `+pathOf("n.id")+`, p.retention_days,
			(SELECT max(fp.retention_days) FROM folder_policies fp JOIN node_paths np ON np.ancestor_id = fp.node_id WHERE np.descendant_id = n.id),
			p.quota_bytes, p.indexing, `+effectiveIndexingSQL("n.id")+`, p.updated_by, u.name, p.updated_at
		FROM folder_policies p JOIN nodes n ON n.id = p.node_id LEFT JOIN users u ON u.id = p.updated_by
		WHERE p.retention_days IS NOT NULL OR p.quota_bytes IS NOT NULL OR p.indexing IS NOT NULL
			   OR p.archive_after_days IS NOT NULL OR p.deep_archive_after_days IS NOT NULL ORDER BY 4`)
	if err != nil {
		return nil, err
	}
	out := []FolderPolicy{}
	for rows.Next() {
		var (
			p      FolderPolicy
			isRoot bool
			by     *uuid.UUID
			name   *string
		)
		if err := rows.Scan(&p.Node.ID, &p.Node.Name, &isRoot, &p.Node.Path, &p.RetentionDays, &p.EffectiveRetentionDays,
			&p.QuotaBytes, &p.Indexing, &p.EffectiveIndexing, &by, &name, &p.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		p.Node.Name = rootName(p.Node.Name, isRoot)
		if by != nil {
			p.UpdatedBy = &UserRef{ID: *by, Name: deref(name)}
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].QuotaBytes != nil {
			if out[i].UsedBytes, err = subtreeBytes(ctx, s.DB, out[i].Node.ID); err != nil {
				return nil, err
			}
		}
		if out[i].Holds, err = s.queryHolds(ctx, s.DB, `WHERE h.released_at IS NULL
			AND h.node_id IN (SELECT ancestor_id FROM node_paths WHERE descendant_id = $1) ORDER BY h.created_at`, out[i].Node.ID); err != nil {
			return nil, err
		}
		if s.archiveOn() {
			if out[i].Archive, err = s.archivePolicy(ctx, a, NodeRef{ID: out[i].Node.ID, Name: out[i].Node.Name}, true); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// SetRetention sets (days > 0) or clears (nil) a folder's retention period.
func (s *Service) SetRetention(ctx context.Context, a Actor, id uuid.UUID, days *int) (*FolderPolicy, error) {
	if days != nil && (*days < 1 || *days > 36500) {
		return nil, errf(ErrInvalid, "days must be between 1 and 36500, or null to clear it")
	}
	return s.setPolicy(ctx, a, id, "retention_days", days, "folder.retention_set", map[string]any{"retention_days": days})
}

// SetQuota sets (bytes > 0) or clears (nil) a folder's quota. A quota below
// what the folder already holds is allowed: it only stops further growth.
func (s *Service) SetQuota(ctx context.Context, a Actor, id uuid.UUID, bytes *int64) (*FolderPolicy, error) {
	if bytes != nil && *bytes < 1 {
		return nil, errf(ErrInvalid, "bytes must be positive, or null to clear it")
	}
	return s.setPolicy(ctx, a, id, "quota_bytes", bytes, "folder.quota_set", map[string]any{"quota_bytes": bytes})
}

// SetIndexing sets how the worker indexes files under a folder: 'light'
// (render frames: thumbnails only, no OCR or embedding), 'full' (to undo a
// light folder above), or nil to inherit. It applies to files uploaded or
// re-extracted afterwards; what's already indexed stays as it is.
func (s *Service) SetIndexing(ctx context.Context, a Actor, id uuid.UUID, mode *string) (*FolderPolicy, error) {
	if mode != nil && *mode != "full" && *mode != "light" {
		return nil, errf(ErrInvalid, `mode must be "full", "light", or null to inherit`)
	}
	return s.setPolicy(ctx, a, id, "indexing", mode, "folder.indexing_set", map[string]any{"indexing": mode})
}

// effectiveIndexingSQL is the indexing that applies at node `id`: the
// nearest folder policy at or above it that sets one, else 'full'. The
// worker's load_version asks the same question.
func effectiveIndexingSQL(id string) string {
	return `coalesce((SELECT fp.indexing FROM node_paths np JOIN folder_policies fp ON fp.node_id = np.ancestor_id
		WHERE np.descendant_id = ` + id + ` AND fp.indexing IS NOT NULL ORDER BY np.depth LIMIT 1), 'full')`
}

func (s *Service) setPolicy(ctx context.Context, a Actor, id uuid.UUID, col string, v any, typ string, data map[string]any) (*FolderPolicy, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "policies go on folders")
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var prev any
		_ = tx.QueryRow(ctx, `SELECT `+col+` FROM folder_policies WHERE node_id = $1`, id).Scan(&prev)
		if _, err := tx.Exec(ctx, `INSERT INTO folder_policies (node_id, `+col+`, updated_by) VALUES ($1,$2,$3)
			ON CONFLICT (node_id) DO UPDATE SET `+col+` = EXCLUDED.`+col+`, updated_by = EXCLUDED.updated_by, updated_at = now()`,
			id, v, a.userID()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM folder_policies WHERE node_id = $1 AND `+policyEmpty, id); err != nil {
			return err
		}
		data["name"], data["previous"] = n.Name, prev
		return s.emit(ctx, tx, a, EventIn{Type: typ, NodeID: &id, Data: data})
	})
	if err != nil {
		return nil, err
	}
	return s.FolderPolicyOf(ctx, a, id)
}

// ---- Quotas ----

// subtreeBytes is what a folder holds in storage: every version of every
// item under it, the trash included, plus uploads in flight (a pending
// version reserves its size). Versions that share an object (restores)
// count once.
func subtreeBytes(ctx context.Context, q querier, id uuid.UUID) (int64, error) {
	var n int64
	err := q.QueryRow(ctx, `SELECT coalesce(sum(size), 0) FROM (
			SELECT DISTINCT ON (v.object_key) v.size FROM node_paths np JOIN versions v ON v.node_id = np.descendant_id
			WHERE np.ancestor_id = $1 AND v.status IN ('ready', 'pending')) o`, id).Scan(&n)
	return n, err
}

type quotaFolder struct {
	id     uuid.UUID
	name   string
	isRoot bool
	quota  int64
}

// quotasAbove lists the quota folders at or above id, locking each one's
// quota (an advisory lock per folder, released at commit) so concurrent
// uploads are checked one after another.
func quotasAbove(ctx context.Context, q querier, id uuid.UUID, lock bool) ([]quotaFolder, error) {
	rows, err := q.Query(ctx, `SELECT p.node_id, n.name, n.parent_id IS NULL, p.quota_bytes FROM folder_policies p
		JOIN node_paths np ON np.ancestor_id = p.node_id AND np.descendant_id = $1
		JOIN nodes n ON n.id = p.node_id WHERE p.quota_bytes IS NOT NULL ORDER BY np.depth`, id)
	if err != nil {
		return nil, err
	}
	var out []quotaFolder
	for rows.Next() {
		var f quotaFolder
		if err := rows.Scan(&f.id, &f.name, &f.isRoot, &f.quota); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if lock {
		for _, f := range out {
			var ok bool
			if err := q.QueryRow(ctx, `SELECT true FROM (SELECT pg_advisory_xact_lock(hashtextextended('drive-quota:' || $1::text, 0))) l`, f.id).Scan(&ok); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func quotaError(f quotaFolder, used, add int64) error {
	return errf(ErrQuota, fmt.Sprintf("“%s” has a quota of %s and holds %s, so %s more doesn't fit. Empty its trash, or ask an admin to raise the quota.",
		rootName(f.name, f.isRoot), humanBytes(f.quota), humanBytes(used), humanBytes(add)))
}

// checkQuota refuses adding bytes under parent when a folder at or above it
// would go over its quota. Run it in the transaction that adds them.
func (s *Service) checkQuota(ctx context.Context, q querier, parent uuid.UUID, add int64) error {
	fs, err := quotasAbove(ctx, q, parent, true)
	if err != nil || len(fs) == 0 {
		return err
	}
	for _, f := range fs {
		used, err := subtreeBytes(ctx, q, f.id)
		if err != nil {
			return err
		}
		if used+add > f.quota {
			return quotaError(f, used, add)
		}
	}
	return nil
}

// checkQuotaMove refuses moving id into a quota folder it isn't already
// inside when its bytes don't fit there.
func (s *Service) checkQuotaMove(ctx context.Context, q querier, id, to uuid.UUID) error {
	fs, err := quotasAbove(ctx, q, to, true)
	if err != nil || len(fs) == 0 {
		return err
	}
	var add int64 = -1
	for _, f := range fs {
		var inside bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2)`, f.id, id).Scan(&inside); err != nil {
			return err
		}
		if inside {
			continue
		}
		if add < 0 {
			if add, err = subtreeBytes(ctx, q, id); err != nil {
				return err
			}
		}
		used, err := subtreeBytes(ctx, q, f.id)
		if err != nil {
			return err
		}
		if used+add > f.quota {
			return quotaError(f, used, add)
		}
	}
	return nil
}

// humanBytes is a size for messages: "9.5 GiB".
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d bytes", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	v := fmt.Sprintf("%.1f", float64(n)/float64(div))
	return strings.TrimSuffix(v, ".0") + " " + []string{"KiB", "MiB", "GiB", "TiB", "PiB"}[exp]
}

// ---- Settings ----

// Settings are the site-wide knobs admins change at runtime.
type Settings struct {
	TransformLiveRunLimit int `json:"transform_live_run_limit"`
	// TrashPurgeDays empties items from the trash this many days after they
	// were trashed (0 = never). Holds and retention still apply.
	TrashPurgeDays int           `json:"trash_purge_days"`
	Guard          GuardSettings `json:"guard"`
	// Archive holds the site defaults for archive tiers. Only set when the
	// archive mode is not off, and never stored in the governance JSON: the
	// values live in their own settings rows.
	Archive *ArchiveDefaults `json:"archive,omitempty"`
}

// GuardSettings tune the mass-delete / ransomware guard (guard.go).
type GuardSettings struct {
	Enabled bool `json:"enabled"`
	// WindowMinutes is how far back each check counts one person's changes.
	WindowMinutes int `json:"window_minutes"`
	// DeleteThreshold: this many trashes + permanent deletes in the window.
	DeleteThreshold int `json:"delete_threshold"`
	// OverwriteThreshold: this many new versions of existing files.
	OverwriteThreshold int `json:"overwrite_threshold"`
	// SuspiciousThreshold: this many rewrites that look like encryption (an
	// extension changed by rename, a new version whose type changed or whose
	// content became random-looking).
	SuspiciousThreshold int `json:"suspicious_threshold"`
	// AutoPause pauses the person's writes on detection: "suspicious" (only
	// for encryption-like rewrites), "all" (any rule) or "off".
	AutoPause string `json:"auto_pause"`
}

func DefaultSettings() Settings {
	return Settings{TransformLiveRunLimit: defaultLiveRunLimit, Guard: GuardSettings{Enabled: true, WindowMinutes: 10, DeleteThreshold: 200, OverwriteThreshold: 200,
		SuspiciousThreshold: 20, AutoPause: "suspicious"}}
}

// SettingsPatch changes only the fields it sets.
type SettingsPatch struct {
	TransformLiveRunLimit *int `json:"transform_live_run_limit"`
	TrashPurgeDays        *int `json:"trash_purge_days"`
	Archive               *struct {
		ArchiveAfterDays     *int `json:"archive_after_days"`
		DeepArchiveAfterDays *int `json:"deep_archive_after_days"`
	} `json:"archive"`
	Guard *struct {
		Enabled             *bool   `json:"enabled"`
		WindowMinutes       *int    `json:"window_minutes"`
		DeleteThreshold     *int    `json:"delete_threshold"`
		OverwriteThreshold  *int    `json:"overwrite_threshold"`
		SuspiciousThreshold *int    `json:"suspicious_threshold"`
		AutoPause           *string `json:"auto_pause"`
	} `json:"guard"`
}

const settingsKey = "governance"

func (s *Service) settings(ctx context.Context) (Settings, error) {
	st := DefaultSettings()
	var raw []byte
	err := s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, settingsKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	err = json.Unmarshal(raw, &st) // fields missing from older rows keep their defaults
	return st, err
}

func (s *Service) GetSettings(ctx context.Context, a Actor) (*Settings, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	if s.archiveOn() {
		d, err := s.archiveDefaults(ctx)
		if err != nil {
			return nil, err
		}
		st.Archive = &d
	}
	return &st, nil
}

func (s *Service) UpdateSettings(ctx context.Context, a Actor, p SettingsPatch) (*Settings, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	prev := st
	var archive, archivePrev *ArchiveDefaults // set inside the transaction below
	if p.Archive != nil {
		if !s.archiveOn() {
			return nil, errf(ErrNotConfigured, "archive tiers are off on this drive")
		}
		if err := checkArchiveDays("archive.archive_after_days", p.Archive.ArchiveAfterDays); err != nil {
			return nil, err
		}
		if err := checkArchiveDays("archive.deep_archive_after_days", p.Archive.DeepArchiveAfterDays); err != nil {
			return nil, err
		}
	}
	positive := func(name string, v *int, dst *int, max int) error {
		if v == nil {
			return nil
		}
		if *v < 1 || *v > max {
			return errf(ErrInvalid, fmt.Sprintf("%s must be between 1 and %d", name, max))
		}
		*dst = *v
		return nil
	}
	if err := positive("transform_live_run_limit", p.TransformLiveRunLimit, &st.TransformLiveRunLimit, 1000000); err != nil {
		return nil, err
	}
	if p.TrashPurgeDays != nil {
		if *p.TrashPurgeDays < 0 || *p.TrashPurgeDays > 3650 {
			return nil, errf(ErrInvalid, "trash_purge_days must be between 0 (never) and 3650")
		}
		st.TrashPurgeDays = *p.TrashPurgeDays
	}
	if g := p.Guard; g != nil {
		if g.Enabled != nil {
			st.Guard.Enabled = *g.Enabled
		}
		for _, f := range []struct {
			name string
			v    *int
			dst  *int
			max  int
		}{
			{"guard.window_minutes", g.WindowMinutes, &st.Guard.WindowMinutes, 1440},
			{"guard.delete_threshold", g.DeleteThreshold, &st.Guard.DeleteThreshold, 1000000},
			{"guard.overwrite_threshold", g.OverwriteThreshold, &st.Guard.OverwriteThreshold, 1000000},
			{"guard.suspicious_threshold", g.SuspiciousThreshold, &st.Guard.SuspiciousThreshold, 1000000},
		} {
			if err := positive(f.name, f.v, f.dst, f.max); err != nil {
				return nil, err
			}
		}
		if g.AutoPause != nil {
			switch *g.AutoPause {
			case "suspicious", "all", "off":
				st.Guard.AutoPause = *g.AutoPause
			default:
				return nil, errf(ErrInvalid, "guard.auto_pause must be suspicious, all or off")
			}
		}
	}
	b, _ := json.Marshal(st) // the archive values are stored apart, never in this JSON
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		archive, archivePrev = nil, nil
		if p.Archive != nil {
			// Lock the two rows, read what is there now, validate against it, write.
			if _, err := tx.Exec(ctx, `SELECT 1 FROM settings WHERE key IN ('archive_after_days', 'deep_archive_after_days') ORDER BY key FOR UPDATE`); err != nil {
				return err
			}
			d, err := readArchiveDefaults(ctx, tx)
			if err != nil {
				return err
			}
			prevD := d
			if v := p.Archive.ArchiveAfterDays; v != nil {
				d.ArchiveAfterDays = *v
			}
			if v := p.Archive.DeepArchiveAfterDays; v != nil {
				d.DeepArchiveAfterDays = *v
			}
			if err := checkDeepGap(d.ArchiveAfterDays, d.DeepArchiveAfterDays); err != nil {
				return err
			}
			archive, archivePrev = &d, &prevD
			st.Archive, prev.Archive = archive, archivePrev
			for _, kv := range []struct {
				key string
				v   int
			}{{"archive_after_days", d.ArchiveAfterDays}, {"deep_archive_after_days", d.DeepArchiveAfterDays}} {
				key, v := kv.key, kv.v
				if _, err := tx.Exec(ctx, `INSERT INTO settings (key, value, updated_by) VALUES ($1, to_jsonb($2::int), $3)
					ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`,
					key, v, a.userID()); err != nil {
					return err
				}
			}
		} else if s.archiveOn() {
			d, err := readArchiveDefaults(ctx, tx)
			if err != nil {
				return err
			}
			st.Archive = &d
		}
		if _, err := tx.Exec(ctx, `INSERT INTO settings (key, value, updated_by) VALUES ($1,$2,$3)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`,
			settingsKey, b, a.userID()); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "settings.updated", Data: map[string]any{"settings": st, "previous": prev}})
	})
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// ---- Chores ----

// PurgeOldTrash deletes trash roots trashed longer ago than the site's
// trash_purge_days, as the system, exactly like a manual purge (objects
// too). Held and retained items are skipped and stay in the trash. Returns
// how many it purged; each run does at most a few hundred.
func (s *Service) PurgeOldTrash(ctx context.Context) (int, error) {
	st, err := s.settings(ctx)
	if err != nil || st.TrashPurgeDays <= 0 {
		return 0, err
	}
	sys := Actor{Channel: "system"}
	purged, scanned := 0, 0
	var (
		afterAt time.Time
		afterID uuid.UUID
	)
	// Keyset pages, so a backlog of held items never blocks the ones behind.
	for purged < 200 && scanned < 2000 {
		rows, err := s.DB.Query(ctx, `SELECT id, name, trashed_at FROM nodes
			WHERE trashed_root AND trashed_at IS NOT NULL AND trashed_at < now() - make_interval(days => $1)
			  AND (trashed_at, id) > ($2, $3) ORDER BY trashed_at, id LIMIT 100`, st.TrashPurgeDays, afterAt, afterID)
		if err != nil {
			return purged, err
		}
		type cand struct {
			id   uuid.UUID
			name string
			at   time.Time
		}
		var cs []cand
		for rows.Next() {
			var c cand
			if err := rows.Scan(&c.id, &c.name, &c.at); err != nil {
				rows.Close()
				return purged, err
			}
			cs = append(cs, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return purged, err
		}
		if len(cs) == 0 {
			break
		}
		for _, c := range cs {
			scanned++
			afterAt, afterID = c.at, c.id
			err := s.purgeTree(ctx, sys, c.id, map[string]any{"name": c.name, "auto": true, "trashed_at": c.at,
				"trash_purge_days": st.TrashPurgeDays})
			switch {
			case err == nil:
				purged++
			case errors.Is(err, ErrSealed), errors.Is(err, ErrHeld), errors.Is(err, ErrRetained), errors.Is(err, ErrNotFound), errors.Is(err, ErrInvalid):
				// Kept (sealed, held, retained) or already gone / restored meanwhile.
			default:
				return purged, err
			}
		}
	}
	return purged, nil
}

// ExpireGrants deletes grants past their expiry (they already stopped
// counting) and records each as access.expired.
func (s *Service) ExpireGrants(ctx context.Context) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM grants WHERE id IN (
				SELECT id FROM grants WHERE expires_at <= now() ORDER BY expires_at LIMIT 500 FOR UPDATE SKIP LOCKED)
			RETURNING id, node_id, principal_type, principal_id, role, expires_at`)
		if err != nil {
			return err
		}
		type gone struct {
			id, node uuid.UUID
			typ      string
			pid      *uuid.UUID
			role     string
			exp      time.Time
		}
		var gs []gone
		for rows.Next() {
			var g gone
			if err := rows.Scan(&g.id, &g.node, &g.typ, &g.pid, &g.role, &g.exp); err != nil {
				rows.Close()
				return err
			}
			gs = append(gs, g)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, g := range gs {
			name := "All staff"
			if g.pid != nil {
				_ = tx.QueryRow(ctx, `SELECT coalesce((SELECT name FROM users WHERE id = $1), (SELECT name FROM groups WHERE id = $1), '')`, *g.pid).Scan(&name)
			}
			if err := s.emit(ctx, tx, Actor{Channel: "system"}, EventIn{Type: "access.expired", NodeID: &g.node, Data: map[string]any{
				"grant_id": g.id, "principal_type": g.typ, "principal_id": g.pid, "principal_name": name, "role": g.role, "expired_at": g.exp}}); err != nil {
				return err
			}
		}
		n = len(gs)
		return nil
	})
	return n, err
}
