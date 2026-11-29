package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type querier interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// nodeSelect loads a node with the caller's grant rank and restriction flag.
// $1 = user id (nullable), $2 = is_staff. Callers append their own WHERE.
const nodeColumns = `SELECT n.id, n.parent_id, n.kind, n.name, n.size, n.mime, n.restricted,
	n.created_at, n.updated_at, n.created_by, cu.name, n.trashed_at,
	CASE WHEN n.kind = 'file' THEN v.modified_at ELSE n.modified_at END,
	v.id, v.number, v.size, v.mime, v.sha256, v.created_at, v.modified_at, v.checksum_state, v.processing,
	CASE WHEN $1::uuid IS NULL THEN 0 ELSE drive_grant_rank($1::uuid, $2::boolean, n.id) END,
	`

const nodeStatusColumns = `,
	EXISTS (SELECT 1 FROM derivatives d WHERE d.version_id = n.current_version_id AND d.kind = 'thumbnail'),
	` + indexSQL + `,
	n.target_id, n.cover_id, n.auto_thumbnail, n.target_uri, n.target_folder,
	n.managed_by_user_id, mu.kind, mu.name, n.managed_by_token_id, mt.name, n.managed_at, ` + publicationColumn + `, f.captured_at, `

// publicationColumn is the publication a node is in by its real path: the
// outermost ready freeze on it or above it (a shortcut on the way needs
// ?publication=). It is only a candidate: activePublication applies it to a
// reader who can see its folder, or else an inner one they can see. Its own
// ready freeze (f) dates "Frozen" by when its capture completed.
const publicationColumn = `CASE WHEN EXISTS(SELECT FROM transform_freezes WHERE state='ready') THEN (SELECT pf.id FROM node_paths pp
	JOIN transform_freezes pf ON pf.folder_id=pp.ancestor_id AND pf.state='ready' WHERE pp.descendant_id=n.id ORDER BY pp.depth DESC LIMIT 1) END`

// sealColumns follow the sealed flag: the node's own seal and who set it,
// then the nearest sealing folder strictly above it (sealViaSQL).
const sealColumns = `, n.sealed_at, su.id, su.name, `

// sealViaSQL picks the nearest sealed folder among the ancestors in
// node_paths p where cond holds, with the caller's grant rank on it.
func sealViaSQL(cond string) string {
	return `CASE WHEN EXISTS (SELECT FROM nodes WHERE sealed_at IS NOT NULL) THEN (
	SELECT jsonb_build_object('id',s.id,'name',s.name,'rank',CASE WHEN $1::uuid IS NULL THEN 0 ELSE drive_grant_rank($1::uuid,$2::boolean,s.id) END)
	FROM node_paths p JOIN nodes s ON s.id=p.ancestor_id WHERE ` + cond + ` AND s.sealed_at IS NOT NULL ORDER BY p.depth LIMIT 1) END`
}

const nodeFrom = `
FROM nodes n
LEFT JOIN users su ON su.id = n.sealed_by
LEFT JOIN transform_freezes f ON f.folder_id=n.id AND f.state='ready'
LEFT JOIN users cu ON cu.id = n.created_by
LEFT JOIN versions v ON v.id = n.current_version_id
LEFT JOIN users mu ON mu.id = n.managed_by_user_id
LEFT JOIN api_tokens mt ON mt.id = n.managed_by_token_id `

// Siblings share their parent's inherited flags. The uncorrelated parent
// lookups run once in the page's snapshot, including after a concurrent move:
// the sealing folder above every child is the parent's nearest seal.
var childNodeSelect = nodeColumns + `(n.restricted OR (SELECT drive_in_restricted($3)))` + nodeStatusColumns +
	`(n.sealed_at IS NOT NULL OR (SELECT drive_sealed($3)))` + sealColumns + `(SELECT ` + sealViaSQL(`p.descendant_id=$3`) + `)` + nodeFrom

var nodeSelect = nodeColumns + `drive_in_restricted(n.id)` + nodeStatusColumns + `CASE WHEN EXISTS (SELECT FROM nodes WHERE sealed_at IS NOT NULL) THEN EXISTS (
	SELECT FROM node_paths p JOIN nodes s ON s.id=p.ancestor_id WHERE p.descendant_id=n.id AND s.sealed_at IS NOT NULL) ELSE false END` +
	sealColumns + sealViaSQL(`p.descendant_id=n.id AND p.depth>0`) + nodeFrom

type scanner interface{ Scan(dest ...any) error }

func scanNode(r scanner) (*Node, bool, error) {
	var (
		n            Node
		createdBy    *uuid.UUID
		createdName  *string
		vID          *uuid.UUID
		vNum         *int
		vSize        *int64
		vMime, vSha  *string
		vCheck       *string
		vProc        *string
		vAt          *time.Time
		mod, vMod    *time.Time
		inRestricted bool
		index        string
		autoThumb    bool
		targetURI    *string
		targetFolder *bool
		mUser        *uuid.UUID
		mKind, mName *string
		mTokenName   *string
		mAt          *time.Time
		sealer       *uuid.UUID
		sealerName   *string
	)
	err := r.Scan(&n.ID, &n.ParentID, &n.Kind, &n.Name, &n.Size, &n.Mime, &n.Restricted,
		&n.CreatedAt, &n.UpdatedAt, &createdBy, &createdName, &n.TrashedAt, &mod,
		&vID, &vNum, &vSize, &vMime, &vSha, &vAt, &vMod, &vCheck, &vProc,
		&n.rank, &inRestricted, &n.Thumbnail, &index, &n.targetID, &n.CoverID, &autoThumb, &targetURI, &targetFolder,
		&mUser, &mKind, &mName, &n.managedToken, &mTokenName, &mAt, &n.freezeID, &n.FrozenAt, &n.Sealed,
		&n.SealedAt, &sealer, &sealerName, &n.sealedVia)
	if err != nil {
		return nil, false, err
	}
	if sealer != nil {
		n.SealedBy = &UserRef{ID: *sealer, Name: deref(sealerName)}
	}
	if mUser != nil {
		n.managedUser = mUser
		b := managedBy(*mUser, deref(mKind), deref(mName), n.managedToken, mTokenName, mAt)
		n.Managed = &b
	}
	if n.Kind == "folder" {
		n.AutoThumbnail = &autoThumb
	}
	n.IndexState, n.Indexed = indexStates(index)
	n.createdByID = createdBy
	if createdBy != nil {
		n.CreatedBy = &UserRef{ID: *createdBy, Name: deref(createdName)}
	}
	if vID != nil {
		n.CurrentVersion = &VersionInfo{ID: *vID, Number: *vNum, Size: *vSize, Mime: deref(vMime), SHA256: vSha, CreatedAt: deref(vAt),
			ModifiedAt: clientTime(vMod), ChecksumState: vCheck, Processing: vProc}
	}
	n.ModifiedAt = clientTime(mod)
	return &n, inRestricted, nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// adminOverride: the person reaches every node as a manager (finish), inside
// restricted areas too, so loadNode lets them read anything.
func adminOverride(u *User) bool { return u.IsAdmin() }

// readableIDs is the subset of ids the caller can read by the rule loadNode
// applies (trash aside): readable by grants (drive_readable, as search uses),
// everything for an admin (adminOverride), and only inside a token's root.
// For listings that show many nodes at once.
func (s *Service) readableIDs(ctx context.Context, q querier, a Actor, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	if len(ids) == 0 || a.User == nil {
		return out, nil
	}
	uid, staff := userArgs(a)
	rows, err := q.Query(ctx, `SELECT n.id FROM nodes n
		WHERE n.id = ANY($4)
		  AND ($5 OR drive_access_rank($1, $2, $3, n.id) >= 1)
		  AND ($6::uuid IS NULL OR EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $6::uuid AND descendant_id = n.id))`,
		uid, staff, a.User.IsAdmin(), ids, adminOverride(a.User), scopeRoot(a))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// afterScopeCheck skips the individual root query in finish after a batch
// has already checked membership. Keep the token's read-only constraint.
func afterScopeCheck(a Actor) Actor {
	if scopeRoot(a) != nil {
		scope := *a.Scope
		scope.Root = nil
		a.Scope = &scope
	}
	return a
}

// finish applies base-role rules, token scope and computes Can.
//
// Admins are implicit managers everywhere. Inside a restricted area their own
// grants are what they "really" hold; acting beyond them is allowed but is an
// admin override, recorded on the event (see Node.overrideFor).
func (s *Service) finish(ctx context.Context, q querier, a Actor, n *Node, inRestricted bool) error {
	u := a.User
	n.rawRank = n.rank
	n.inRestricted = inRestricted
	rank := n.rank
	if adminOverride(u) {
		rank = RankManager
	}
	if u.IsGuest() && rank > RankEditor {
		rank = RankEditor
	}
	if u != nil && u.WritesPausedAt != nil && rank > RankViewer {
		rank = RankViewer // paused: reads only, until an admin resumes them
	}
	if a.Scope != nil {
		if a.Scope.Root != nil {
			var inside bool
			if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2)`,
				*a.Scope.Root, n.ID).Scan(&inside); err != nil {
				return err
			}
			if !inside {
				rank = RankNone
			}
			if v := n.sealedVia; v != nil {
				if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2)`,
					*a.Scope.Root, v.ID).Scan(&inside); err != nil {
					return err
				}
				if !inside {
					n.sealedVia = nil
				}
			}
		}
		if a.Scope.ReadOnly && rank > RankViewer {
			rank = RankViewer
		}
	}
	n.rank = rank
	n.Role = RankRole(rank)
	own := u != nil && n.createdByID != nil && *n.createdByID == u.ID
	isRoot := n.ParentID == nil
	canEdit := !isRoot && (rank >= RankEditor || (rank == RankContributor && own))
	n.Can = Can{
		Read:   rank >= RankViewer,
		Upload: !n.Sealed && n.Kind == "folder" && rank >= RankContributor,
		Write:  canEdit,
		Delete: !n.Sealed && canEdit,
		Share:  rank >= RankManager || (a.LinkShare && !isRoot && rank >= RankEditor),
		Manage: rank >= RankManager,
	}
	n.URI = s.nodeURI(n.ID)
	if n.Managed != nil {
		if a.LinkID != nil {
			n.Managed = nil // who automates a file is the drive's business, not a visitor's
		} else {
			n.Managed.Yours = heldBy(a, *n.managedUser, n.managedToken)
		}
	}
	if isRoot {
		n.Name = "Drive"
	}
	// Name the sealing folder above only to someone who can open it, as
	// breadcrumbs do (a folder-scoped token was checked above, or is by the
	// caller's batch: scopeSealVia).
	n.SealedVia = nil
	if v := n.sealedVia; v != nil && a.LinkID == nil && (adminOverride(u) || v.Rank >= RankViewer) {
		n.SealedVia = &FolderRef{ID: v.ID, Name: v.Name}
	}
	n.isAdmin = u.IsAdmin()
	return nil
}

// scopeSealVia drops sealed_via outside a folder-scoped token's root, in one
// query for nodes finished after a batch scope check (afterScopeCheck).
func scopeSealVia(ctx context.Context, q querier, a Actor, nodes []*Node) error {
	root := scopeRoot(a)
	if root == nil {
		return nil
	}
	var ids []uuid.UUID
	for _, n := range nodes {
		if n.SealedVia != nil {
			ids = append(ids, n.SealedVia.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT descendant_id FROM node_paths WHERE ancestor_id=$1 AND descendant_id=ANY($2)`, *root, ids)
	if err != nil {
		return err
	}
	inside, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.SealedVia != nil && !slices.Contains(inside, n.SealedVia.ID) {
			n.SealedVia = nil
		}
	}
	return nil
}

// overrideFor reports whether acting at rank need is an admin override.
func (n *Node) overrideFor(need int) bool {
	return n.isAdmin && n.inRestricted && n.rawRank < need
}

func userArgs(a Actor) (any, bool) {
	if a.User == nil {
		return nil, false
	}
	return a.User.ID, a.User.IsStaff
}

// loadNode returns the node with the caller's access applied, or ErrNotFound
// when it doesn't exist, is trashed (unless includeTrashed), or isn't readable.
func (s *Service) loadNode(ctx context.Context, q querier, a Actor, id uuid.UUID, includeTrashed bool) (*Node, error) {
	uid, staff := userArgs(a)
	n, inR, err := scanNode(q.QueryRow(ctx, nodeSelect+`WHERE n.id = $3`, uid, staff, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if n.TrashedAt != nil && !includeTrashed {
		return nil, ErrNotFound
	}
	if n.Kind == "file" && n.CurrentVersion == nil {
		return nil, ErrNotFound // upload still in flight
	}
	if err := s.finish(ctx, q, a, n, inR); err != nil {
		return nil, err
	}
	if n.rank < RankViewer {
		return nil, ErrNotFound
	}
	if err := s.addTargets(ctx, q, a, []*Node{n}); err != nil {
		return nil, err
	}
	if err := s.addGeo(ctx, q, a, []*Node{n}); err != nil {
		return nil, err
	}
	if err := s.addManagedTrees(ctx, q, a, []*Node{n}); err != nil {
		return nil, err
	}
	return n, nil
}

// addTargets resolves shortcuts to their targets with the caller's own
// access. A target readable only through an admin override counts as
// unavailable: a shortcut is never a way into a restricted area.
func (s *Service) addTargets(ctx context.Context, q querier, a Actor, nodes []*Node) error {
	byTarget := map[uuid.UUID][]*Node{}
	var ids []uuid.UUID
	for _, n := range nodes {
		if n.Kind == "shortcut" && n.targetID != nil {
			if byTarget[*n.targetID] == nil {
				ids = append(ids, *n.targetID)
			}
			byTarget[*n.targetID] = append(byTarget[*n.targetID], n)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	uid, staff := userArgs(a)
	rows, err := q.Query(ctx, nodeSelect+`WHERE n.id = ANY($3) AND n.trashed_at IS NULL
		AND (n.kind = 'folder' OR n.current_version_id IS NOT NULL)
		AND ($4::uuid IS NULL OR EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id=$4 AND descendant_id=n.id))`, uid, staff, ids, scopeRoot(a))
	if err != nil {
		return err
	}
	type found struct {
		t   *Node
		inR bool
	}
	var fs []found
	for rows.Next() {
		t, inR, err := scanNode(rows)
		if err != nil {
			rows.Close()
			return err
		}
		fs = append(fs, found{t, inR})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	checked := afterScopeCheck(a)
	targets := make([]*Node, 0, len(fs))
	for _, f := range fs {
		if err := s.finish(ctx, q, checked, f.t, f.inR); err != nil {
			return err
		}
		targets = append(targets, f.t)
	}
	if err := scopeSealVia(ctx, q, a, targets); err != nil {
		return err
	}
	for _, f := range fs {
		if f.t.rank < RankViewer || f.t.overrideFor(RankViewer) {
			continue
		}
		for _, n := range byTarget[f.t.ID] {
			n.Target = f.t
		}
	}
	return nil
}

// require loads the node and checks a capability. Errors: not found when it
// can't be read at all, forbidden when it can be read but not acted on.
func (s *Service) require(ctx context.Context, q querier, a Actor, id uuid.UUID, check func(Can) bool) (*Node, error) {
	if err := s.refuseGenerated(ctx, q, a, id); err != nil {
		return nil, err
	}
	n, err := s.loadNode(ctx, q, a, id, false)
	if err != nil {
		return nil, err
	}
	if !check(n.Can) {
		if n.Sealed {
			// Explain a refusal due to the seal when this role would
			// otherwise allow the structural operation.
			role := n.Can
			role.Upload = n.Kind == "folder" && n.rank >= RankContributor
			role.Delete = role.Write
			if check(role) {
				return nil, sealedAt(n.ID)
			}
		}
		return nil, Forbidden(a)
	}
	return n, nil
}

// Forbidden explains a refusal to someone whose writes are paused (the
// likely reason), and is a plain ErrForbidden otherwise.
func Forbidden(a Actor) error {
	if a.User != nil && a.User.WritesPausedAt != nil {
		return errf(ErrPaused, "an admin has paused your changes after unusual activity; you can still open files. Ask an admin to resume them.")
	}
	return ErrForbidden
}
