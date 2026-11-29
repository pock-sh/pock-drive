package core

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Get returns a node and the breadcrumb path from the root to its parent.
func (s *Service) Get(ctx context.Context, a Actor, id uuid.UUID) (*Node, []PathSegment, error) {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok {
		return s.hostGet(ctx, a, m, rel)
	}
	if n, found, err := s.loadGenerated(ctx, s.DB, a, id); found || err != nil {
		if err != nil {
			return nil, nil, err
		}
		if err := s.generatedDetails(ctx, &n); err != nil {
			return nil, nil, err
		}
		if err := s.generatedThumbnails(ctx, []*Node{&n}); err != nil {
			return nil, nil, err
		}
		crumbs, err := s.generatedPath(ctx, a, n)
		return &n, crumbs, err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, nil, err
	}
	if err := s.addIndexDetail(ctx, n); err != nil {
		return nil, nil, err
	}
	if err := s.addThumbnailFallbacks(ctx, a, []*Node{n}); err != nil {
		return nil, nil, err
	}
	if err := s.addTargets(ctx, s.DB, a, []*Node{n}); err != nil {
		return nil, nil, err
	}
	if err := s.addTags(ctx, a, []*Node{n}); err != nil {
		return nil, nil, err
	}
	p, err := s.path(ctx, a, id)
	return n, p, err
}

func (s *Service) path(ctx context.Context, a Actor, id uuid.UUID) ([]PathSegment, error) {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.name, n.parent_id IS NULL,
			CASE WHEN $2::uuid IS NULL THEN 0 ELSE drive_access_rank($2::uuid, $3, $4, n.id) END
		FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
		WHERE np.descendant_id = $1 AND np.depth > 0 ORDER BY np.depth DESC`, id, uid, staff, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PathSegment{}
	for rows.Next() {
		var (
			nid    uuid.UUID
			name   string
			isRoot bool
			rank   int
		)
		if err := rows.Scan(&nid, &name, &isRoot, &rank); err != nil {
			return nil, err
		}
		if isRoot {
			name = "Drive"
		}
		// Folders the caller can't open are shown without id or name.
		seg := PathSegment{Name: "…"}
		if rank >= RankViewer {
			id := nid
			seg.ID, seg.Name = &id, name
		}
		if a.Scope != nil && a.Scope.Root != nil && !s.isWithin(ctx, *a.Scope.Root, nid) {
			continue
		}
		out = append(out, seg)
	}
	return out, rows.Err()
}

func (s *Service) isWithin(ctx context.Context, root, id uuid.UUID) bool {
	var ok bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2)`, root, id).Scan(&ok)
	return ok
}

type ListOpts struct {
	Sort   string // name | updated | size
	Order  string // asc | desc
	Cursor string
	Limit  int
}

func (o *ListOpts) normalize() {
	if o.Limit <= 0 {
		o.Limit = 200
	} else if o.Limit > 2000 {
		o.Limit = 2000
	}
	if o.Order != "desc" {
		o.Order = "asc"
	}
	switch o.Sort {
	case "updated", "size":
	default:
		o.Sort = "name"
	}
}

func decodeOffset(c string) int {
	if c == "" {
		return 0
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0
	}
	// A bad cursor starts from the top, like a crafted negative one (which
	// would otherwise reach SQL as a negative OFFSET).
	n, _ := strconv.Atoi(string(b))
	return max(n, 0)
}

func encodeOffset(n int) *string {
	s := base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(n)))
	return &s
}

// Children lists a folder, folders first. Items the caller can't read (a
// restricted subfolder without a grant) are left out.
func (s *Service) Children(ctx context.Context, a Actor, id uuid.UUID, o ListOpts) (*Page[*Node], error) {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok {
		return s.hostChildren(ctx, a, m, rel, o)
	}
	ctx = s.WithGeneratedListing(ctx, a)
	o.normalize()
	parent, err := s.listingNode(ctx, s.DB, a, id)
	if err != nil {
		return nil, err
	}
	if parent.Kind != "folder" {
		return nil, errf(ErrInvalid, "not a folder")
	}
	generated, err := s.generatedChildren(ctx, s.DB, a, *parent)
	if err != nil {
		return nil, err
	}
	if parent.Generated != nil {
		page, err := generatedPage(ctx, s.DB, generated, o)
		if err != nil {
			return nil, err
		}
		if err := s.generatedThumbnails(ctx, page.Items); err != nil {
			return nil, err
		}
		g := parent.Generated
		s.emitNow(ctx, a, EventIn{Type: "folder.listed", Routine: true, NodeID: &g.ItemID, Override: parent.overrideFor(RankViewer),
			Data: map[string]any{"binding_id": g.BindingID, "path": g.Path}})
		return page, nil
	}
	window, err := s.childWindow(ctx, a, *parent, generated, o)
	if err != nil {
		return nil, err
	}
	uid, staff := userArgs(a)
	// Pick the real page from bare ids before computing its status columns.
	rows, err := s.DB.Query(ctx, childNodeSelect+fmt.Sprintf(`JOIN (
			SELECT n.id, %s AS f, %s AS k FROM nodes n WHERE %s
			ORDER BY f DESC, k %s, n.id LIMIT %d OFFSET %d) pg ON pg.id=n.id
		ORDER BY pg.f DESC, pg.k %s, n.id`, childFolderSQL, listingSortKey(o, "n"), childFilterSQL,
		o.Order, window.realLimit, window.realOffset, o.Order), uid, staff, id, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	items, err := s.collect(ctx, a, rows)
	if err != nil {
		return nil, err
	}
	items = window.merge(items)
	page := &Page[*Node]{Items: items}
	if len(items) > o.Limit {
		page.Items = items[:o.Limit]
		page.NextCursor = encodeOffset(decodeOffset(o.Cursor) + o.Limit)
	}
	if err := recordGenerated(ctx, s.DB, page.Items); err != nil {
		return nil, err
	}
	// A shortcut to a folder shows the target's previews.
	withTargets := append([]*Node(nil), page.Items...)
	for _, n := range page.Items {
		if n.Target != nil {
			withTargets = append(withTargets, n.Target)
		}
	}
	if err := s.addPreviews(ctx, a, withTargets); err != nil {
		return nil, err
	}
	if err := s.addThumbnailFallbacks(ctx, a, withTargets); err != nil {
		return nil, err
	}
	s.emitNow(ctx, a, EventIn{Type: "folder.listed", Routine: true, NodeID: &id, Override: parent.overrideFor(RankViewer)})
	return page, nil
}

// addPreviews gives each folder up to 4 thumbnails of files directly
// inside, newest first. Only files the caller can read without an admin
// override count (inside restricted areas drive_access_rank counts grants
// only), so a preview never shows what opening the folder wouldn't. In a
// folder the caller reads without an override, an unrestricted file
// inherits that access, so only restricted files need the full check.
func (s *Service) addPreviews(ctx context.Context, a Actor, nodes []*Node) error {
	var folders, trusted []uuid.UUID
	byID := map[uuid.UUID]*Node{}
	for _, n := range nodes {
		if n.Kind == "folder" {
			empty := []PreviewRef{}
			n.Preview = &empty
			folders = append(folders, n.ID)
			byID[n.ID] = n
			if !n.overrideFor(RankViewer) {
				trusted = append(trusted, n.ID)
			}
		}
	}
	if len(folders) == 0 || a.User == nil {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT parent_id, id, current_version_id FROM (
			SELECT c.parent_id, c.id, c.current_version_id,
			       ROW_NUMBER() OVER (PARTITION BY c.parent_id ORDER BY c.updated_at DESC, c.id) AS rn
			FROM nodes c
			JOIN derivatives d ON d.version_id = c.current_version_id AND d.kind = 'thumbnail'
			WHERE c.parent_id = ANY($1) AND c.kind = 'file' AND c.trashed_at IS NULL
			  AND ((NOT c.restricted AND c.parent_id = ANY($6)) OR drive_access_rank($2, $3, $5, c.id) >= $4)
		) sub WHERE rn <= 4`, folders, a.User.ID, a.User.IsStaff, RankViewer, a.User.IsAdmin(), trusted)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var f uuid.UUID
		var r PreviewRef
		if err := rows.Scan(&f, &r.ID, &r.VersionID); err != nil {
			return err
		}
		*byID[f].Preview = append(*byID[f].Preview, r)
	}
	return rows.Err()
}

// thumbnailNames are the files that stand in for a folder's picture, best first.
var thumbnailNames = []string{"thumbnail.png", "thumbnail.jpg", "thumbnail.jpeg", "thumbnail.webp"}

// addThumbnailFallbacks sets ThumbnailFrom: a folder without a custom cover
// shows the thumbnail.png inside it, and a file without a preview of its own
// shows the one beside it, unless the folder turned that off. As with
// previews, only a picture the caller can read without an override counts.
func (s *Service) addThumbnailFallbacks(ctx context.Context, a Actor, nodes []*Node) error {
	if a.User == nil {
		return nil
	}
	var ids, in []uuid.UUID
	byID := map[uuid.UUID]*Node{}
	for _, n := range nodes {
		var folder *uuid.UUID
		switch {
		case n.Kind == "folder" && n.CoverID == nil:
			folder = &n.ID
		case n.Kind == "file" && !n.Thumbnail && n.ParentID != nil:
			folder = n.ParentID
		}
		if folder != nil {
			ids, in = append(ids, n.ID), append(in, *folder)
			byID[n.ID] = n
		}
	}
	if len(ids) == 0 {
		return nil
	}
	uniqFolders := make([]uuid.UUID, 0, len(in))
	seenF := map[uuid.UUID]bool{}
	for _, fid := range in {
		if !seenF[fid] {
			seenF[fid] = true
			uniqFolders = append(uniqFolders, fid)
		}
	}
	rows, err := s.DB.Query(ctx, `SELECT c.parent_id, c.id, c.current_version_id, lower(c.name)
		FROM nodes c
		JOIN nodes p ON p.id = c.parent_id AND p.auto_thumbnail
		JOIN derivatives d ON d.version_id = c.current_version_id AND d.kind = 'thumbnail'
		WHERE c.parent_id = ANY($1) AND lower(c.name) = ANY($2) AND c.kind = 'file' AND c.trashed_at IS NULL
		  AND drive_access_rank($3, $4, $5, c.id) >= $6`,
		uniqFolders, thumbnailNames, a.User.ID, a.User.IsStaff, a.User.IsAdmin(), RankViewer)
	if err != nil {
		return err
	}
	defer rows.Close()
	type cand struct {
		ref  PreviewRef
		rank int
	}
	bestByFolder := map[uuid.UUID][]cand{}
	nameRank := map[string]int{}
	for i, nm := range thumbnailNames {
		nameRank[nm] = i
	}
	for rows.Next() {
		var fid uuid.UUID
		var r PreviewRef
		var lname string
		if err := rows.Scan(&fid, &r.ID, &r.VersionID, &lname); err != nil {
			return err
		}
		bestByFolder[fid] = append(bestByFolder[fid], cand{ref: r, rank: nameRank[lname]})
	}
	for i, id := range ids {
		cands := bestByFolder[in[i]]
		var best *cand
		for j := range cands {
			if cands[j].ref.ID == id {
				continue
			}
			if best == nil || cands[j].rank < best.rank {
				best = &cands[j]
			}
		}
		if best != nil {
			r := best.ref
			byID[id].ThumbnailFrom = &r
		}
	}
	return rows.Err()
}

// collect scans node rows, applies access, and drops unreadable ones.
func (s *Service) collect(ctx context.Context, a Actor, rows pgx.Rows) ([]*Node, error) {
	type pending struct {
		n   *Node
		inR bool
	}
	var ps []pending
	for rows.Next() {
		n, inR, err := scanNode(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		ps = append(ps, pending{n, inR})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Batch token-root membership before projecting capabilities. Keep the
	// original actor for shortcuts, whose targets may be outside the root.
	checked := a
	var readable map[uuid.UUID]bool
	if scopeRoot(a) != nil {
		ids := make([]uuid.UUID, 0, len(ps))
		for _, p := range ps {
			ids = append(ids, p.n.ID)
		}
		var err error
		readable, err = s.readableIDs(ctx, s.DB, a, ids)
		if err != nil {
			return nil, err
		}
		checked = afterScopeCheck(a)
	}
	out := make([]*Node, 0, len(ps))
	for _, p := range ps {
		if readable != nil && !readable[p.n.ID] {
			continue
		}
		if err := s.finish(ctx, s.DB, checked, p.n, p.inR); err != nil {
			return nil, err
		}
		if p.n.rank >= RankViewer {
			out = append(out, p.n)
		}
	}
	if err := scopeSealVia(ctx, s.DB, a, out); err != nil {
		return nil, err
	}
	if err := s.addTargets(ctx, s.DB, a, out); err != nil {
		return nil, err
	}
	if err := s.addGeo(ctx, s.DB, a, out); err != nil {
		return nil, err
	}
	if err := s.addTags(ctx, a, out); err != nil {
		return nil, err
	}
	if err := s.addManagedTrees(ctx, s.DB, a, out); err != nil {
		return nil, err
	}
	files := append([]*Node(nil), out...)
	for _, n := range out {
		if n.Target != nil {
			files = append(files, n.Target)
		}
	}
	return out, s.markFailedExtracts(ctx, files)
}

// ValidateName rejects names that can't live in a path on Mac or Windows.
func ValidateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "" || name == "." || name == "..":
		return "", errf(ErrName, "name is empty")
	case len(name) > 255:
		return "", errf(ErrName, "name is longer than 255 bytes")
	case strings.ContainsAny(name, `/\`):
		return "", errf(ErrName, "name can't contain / or \\")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", errf(ErrName, "name can't contain control characters")
		}
	}
	return name, nil
}

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// freeName returns name, or "name (n).ext", that is unused in parent.
func freeName(ctx context.Context, q querier, parent uuid.UUID, name string) (string, error) {
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	candidate := name
	for i := 1; i < 1000; i++ {
		var taken bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE parent_id = $1 AND lower(name) = lower($2) AND trashed_at IS NULL)`,
			parent, candidate).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
	return "", errf(ErrConflict, "no free name")
}

// insertNode adds an item to parent: every new folder, file, shortcut and
// database, and the top of every copy. A seal refuses it first, then a
// managed folder (managed_tree.go) unless a is its service or forces it.
func (s *Service) insertNode(ctx context.Context, tx pgx.Tx, a Actor, id, parent uuid.UUID, kind, name, mime string) error {
	var gate *string
	if err := tx.QueryRow(ctx, "SELECT drive_child_gate($1)", parent).Scan(&gate); err != nil {
		return err
	}
	switch deref(gate) {
	case "open":
	case "sealed":
		return sealedAt(parent)
	case "moved":
		return errf(ErrConflict, "the parent folder moved; retry")
	default:
		return ErrNotFound
	}
	if err := s.guardTree(ctx, tx, a, parent, name, "added here", true); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO nodes (id, parent_id, kind, name, mime, created_by) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, parent, kind, name, mime, a.userID()); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO node_paths (ancestor_id, descendant_id, depth)
		SELECT ancestor_id, $1::uuid, depth + 1 FROM node_paths WHERE descendant_id = $2
		UNION ALL SELECT $1::uuid, $1::uuid, 0`, id, parent)
	return err
}

// CreateFolder makes a folder. A person without manage rights on the parent
// becomes manager of the folder they create, so they can share it. A
// service never does: it can't be granted manager, and making a folder
// mustn't make it one.
func (s *Service) CreateFolder(ctx context.Context, a Actor, parentID uuid.UUID, name, conflict string) (*Node, error) {
	return s.CreateFolderAt(ctx, a, parentID, name, conflict, nil)
}

// CreateFolderAt is CreateFolder with the client's modified time for it
// (modtime.go), already checked; nil for none.
func (s *Service) CreateFolderAt(ctx context.Context, a Actor, parentID uuid.UUID, name, conflict string, modifiedAt *time.Time) (*Node, error) {
	if m, rel, ok := s.resolveHostNode(ctx, parentID); ok {
		return s.hostCreateFolder(ctx, a, m, rel, name, conflict)
	}
	name, err := ValidateName(name)
	if err != nil {
		return nil, err
	}
	id := newID()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return s.createFolderTx(ctx, tx, a, id, parentID, name, conflict, modifiedAt) })
	if err != nil {
		return nil, err
	}
	return s.loadTagged(ctx, a, id)
}

// createFolderTx is CreateFolder's checks and writes, in tx, for a name
// already validated; modifiedAt is the client's time for it, or nil.
func (s *Service) createFolderTx(ctx context.Context, tx pgx.Tx, a Actor, id, parentID uuid.UUID, name, conflict string, modifiedAt *time.Time) error {
	parent, err := s.require(ctx, tx, a, parentID, func(c Can) bool { return c.Upload })
	if err != nil {
		return err
	}
	if conflict == "rename" {
		if name, err = freeName(ctx, tx, parentID, name); err != nil {
			return err
		}
	}
	if err := s.inheritWriteAllowed(ctx, tx, a, parentID, nil, nil); err != nil {
		return err
	}
	if err := s.insertNode(ctx, tx, a, id, parentID, "folder", name, ""); err != nil {
		if isUnique(err) {
			return errf(ErrConflict, "an item with that name already exists")
		}
		return err
	}
	if modifiedAt != nil {
		if _, err := tx.Exec(ctx, `UPDATE nodes SET modified_at = $2 WHERE id = $1`, id, *modifiedAt); err != nil {
			return err
		}
	}
	if a.User != nil && parent.rawRank < RankManager && !a.User.IsAdmin() && !a.User.IsService() {
		if _, err := tx.Exec(ctx, `INSERT INTO grants (id, node_id, principal_type, principal_id, role, created_by)
			VALUES ($1,$2,'user',$3,'manager',$3)`, newID(), id, a.User.ID); err != nil {
			return err
		}
	}
	return s.emit(ctx, tx, a, EventIn{Type: "folder.created", NodeID: &id,
		Data: map[string]any{"name": name, "parent_id": parentID}, Override: parent.overrideFor(RankContributor)})
}

// rehearseCreateFolder is CreateFolder's every check for a, none of its
// writes (rehearse.go). A name another item holds is a conflict, as for a.
func (s *Service) rehearseCreateFolder(ctx context.Context, a Actor, parentID uuid.UUID, name string) error {
	name, err := ValidateName(name)
	if err != nil {
		return err
	}
	return s.rehearse(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.createFolderTx(ctx, tx, a, newID(), parentID, name, "", nil)
	})
}

type UpdateIn struct {
	Name       *string    `json:"name"`
	ParentID   *uuid.UUID `json:"parent_id"`
	Restricted *bool      `json:"restricted"`
	// Managed true makes the calling API token the file's manager; false
	// stops the file being managed (managed.go).
	Managed *bool `json:"managed"`
	// ManagedTree true makes the calling service manage a folder's
	// structure; false stops it (managed_tree.go). ManagedTreeMessage is
	// the service's note on where things go instead.
	ManagedTree        *bool   `json:"managed_tree"`
	ManagedTreeMessage *string `json:"managed_tree_message"`
	// Force confirms overriding the automation that manages the file, or
	// the service that manages the folder's structure.
	Force bool `json:"force"`
	// ModifiedAt sets (null clears) the client modified time (modtime.go).
	ModifiedAt ModTime `json:"modified_at"`
}

// Update renames, moves and/or restricts a node.
func (s *Service) Update(ctx context.Context, a Actor, id uuid.UUID, in UpdateIn) (*Node, error) {
	return s.update(ctx, a, id, in, nil)
}

// MoveReplacing trashes the existing DAV destination and moves the source in
// the same transaction. Any refusal keeps the original names and contents.
func (s *Service) MoveReplacing(ctx context.Context, a Actor, id uuid.UUID, in UpdateIn, replaced uuid.UUID) (*Node, error) {
	return s.update(ctx, a, id, in, &replaced)
}

func (s *Service) update(ctx context.Context, a Actor, id uuid.UUID, in UpdateIn, replaced *uuid.UUID) (*Node, error) {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok && rel != "" {
		return s.hostUpdate(ctx, a, m, rel, in)
	}
	if _, found, err := s.loadGenerated(ctx, s.DB, a, id); err != nil {
		return nil, err
	} else if found {
		if in.ParentID != nil {
			return nil, ErrGeneratedTransfer
		}
		return nil, errf(ErrForbidden, "generated items are read-only")
	}
	a.ForceManaged = a.ForceManaged || in.Force
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return s.updateTx(ctx, tx, a, id, in, replaced) })
	if err != nil {
		return nil, err
	}
	// A move changes what it inherits.
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	return n, s.addTags(ctx, a, []*Node{n})
}

// rehearseUpdate is update's every check for a, none of its writes
// (rehearse.go): what a person's PATCH of id with in would answer.
func (s *Service) rehearseUpdate(ctx context.Context, a Actor, id uuid.UUID, in UpdateIn) error {
	return s.rehearse(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, found, err := s.loadGenerated(ctx, tx, a, id); err != nil {
			return err
		} else if found {
			if in.ParentID != nil {
				return ErrGeneratedTransfer
			}
			return errf(ErrForbidden, "generated items are read-only")
		}
		a.ForceManaged = a.ForceManaged || in.Force
		return s.updateTx(ctx, tx, a, id, in, nil)
	})
}

// updateTx is update's transaction, after the generated-item check.
func (s *Service) updateTx(ctx context.Context, tx pgx.Tx, a Actor, id uuid.UUID, in UpdateIn, replaced *uuid.UUID) error {
	mod, err := in.ModifiedAt.Resolve()
	if err != nil {
		return err
	}
	// Managed folders: before any row lock (lockTrees). A claim or
	// release takes it exclusively; a rename or move shared.
	if in.ParentID != nil || in.Name != nil || in.ManagedTree != nil || replaced != nil {
		if err := lockTrees(ctx, tx, in.ManagedTree != nil); err != nil {
			return err
		}
	}
	if in.ParentID != nil {
		roots := []uuid.UUID{id}
		if replaced != nil {
			roots = append(roots, *replaced)
		}
		if err := lockBranches(ctx, tx, roots, []uuid.UUID{*in.ParentID}); err != nil {
			return err
		}
	}
	if replaced != nil {
		if err := s.trashTx(ctx, tx, a, *replaced); err != nil {
			return err
		}
	}
	// Load against the current tree. In particular a DAV MOVE cannot
	// replace an ancestor: trashing it also makes the source unavailable.
	n, err := s.loadNode(ctx, tx, a, id, false)
	if err != nil {
		return err
	}
	if n.ParentID == nil {
		return errf(ErrForbidden, "the drive root can't be changed")
	}
	if in.ParentID != nil {
		// The source and destination paths are already held for the move.
		if n.Sealed {
			return sealedAt(n.ID)
		}
	} else if in.Name != nil {
		if err := checkUnsealed(ctx, tx, id, false); err != nil {
			return err
		}
	}
	if in.Managed != nil && !*in.Managed {
		if err := s.releaseManaged(ctx, tx, a, n); err != nil {
			return err
		}
	}
	if in.Name != nil && *in.Name != n.Name {
		if !n.Can.Write {
			return Forbidden(a)
		}
		name, err := ValidateName(*in.Name)
		if err != nil {
			return err
		}
		if err := s.guardManaged(ctx, tx, a, n, "renamed"); err != nil {
			return err
		}
		if err := s.guardProtectedTree(ctx, tx, a, n, "renamed"); err != nil {
			return err
		}
		if err := s.guardTree(ctx, tx, a, n.ID, n.Name, "renamed", true); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET name = $2, updated_at = now() WHERE id = $1`, id, name); err != nil {
			if isUnique(err) {
				return errf(ErrConflict, "an item with that name already exists")
			}
			return err
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: "node.renamed", NodeID: &id,
			Data: map[string]any{"from": n.Name, "to": name}, Override: n.overrideFor(RankEditor)}); err != nil {
			return err
		}
	}
	if in.ParentID != nil && *in.ParentID != *n.ParentID {
		if err := s.guardManaged(ctx, tx, a, n, "moved"); err != nil {
			return err
		}
		if err := s.guardProtectedTree(ctx, tx, a, n, "moved"); err != nil {
			return err
		}
		if err := s.move(ctx, tx, a, n, *in.ParentID); err != nil {
			return err
		}
	}
	if in.Managed != nil && *in.Managed {
		if !n.Can.Write {
			return Forbidden(a)
		}
		if err := s.claimManaged(ctx, tx, a, n); err != nil {
			return err
		}
	}
	switch {
	case in.ManagedTree != nil && *in.ManagedTree:
		if err := s.claimTree(ctx, tx, a, n, in.ManagedTreeMessage); err != nil {
			return err
		}
	case in.ManagedTree != nil:
		if err := s.releaseTree(ctx, tx, a, n); err != nil {
			return err
		}
	case in.ManagedTreeMessage != nil:
		if err := s.setTreeMessage(ctx, tx, a, n, *in.ManagedTreeMessage); err != nil {
			return err
		}
	}
	if in.Restricted != nil && *in.Restricted != n.Restricted {
		if !n.Can.Manage {
			return Forbidden(a)
		}
		if n.Kind == "shortcut" {
			return errf(ErrInvalid, "a shortcut grants nothing, so it can't be restricted")
		}
		// Restricting cuts inherited access, including the restricter's own:
		// keep them as a direct manager so they don't lock themselves out.
		if *in.Restricted && !a.User.IsAdmin() {
			if _, err := tx.Exec(ctx, `INSERT INTO grants (id, node_id, principal_type, principal_id, role, created_by)
				VALUES ($1,$2,'user',$3,'manager',$3)
				ON CONFLICT (node_id, principal_type, coalesce(principal_id, '00000000-0000-0000-0000-000000000000'::uuid))
				DO UPDATE SET role = 'manager'`, newID(), id, a.User.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET restricted = $2, updated_at = now() WHERE id = $1`, id, *in.Restricted); err != nil {
			return err
		}
		typ := "node.unrestricted"
		if *in.Restricted {
			typ = "node.restricted"
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: typ, NodeID: &id, Override: n.overrideFor(RankManager)}); err != nil {
			return err
		}
	}
	if in.ModifiedAt.Present {
		if err := s.setModifiedAt(ctx, tx, a, n, mod); err != nil {
			return err
		}
	}
	return nil
}

// rehearseTrash is Trash's every check for a, none of its writes.
func (s *Service) rehearseTrash(ctx context.Context, a Actor, id uuid.UUID) error {
	return s.rehearse(ctx, func(ctx context.Context, tx pgx.Tx) error { return s.trashTx(ctx, tx, a, id) })
}

func (s *Service) move(ctx context.Context, tx pgx.Tx, a Actor, n *Node, to uuid.UUID) error {
	if !n.Can.Write {
		return Forbidden(a)
	}
	if err := s.refuseGenerated(ctx, tx, a, to); err != nil {
		return err
	}
	dest, err := s.loadNode(ctx, tx, a, to, false)
	if err != nil {
		return err
	}
	if dest.Sealed {
		return sealedAt(dest.ID)
	}
	if !dest.Can.Upload {
		return Forbidden(a)
	}
	// Before the paths change: what the item carries where it is now.
	if err := s.inheritWriteAllowed(ctx, tx, a, to, &n.ID, nil); err != nil {
		return err
	}
	var cycle bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2)`, n.ID, to).Scan(&cycle); err != nil {
		return err
	}
	if cycle {
		return errf(ErrInvalid, "can't move a folder into itself")
	}
	if err := checkHoldMove(ctx, tx, n.ID, to); err != nil {
		return err
	}
	if err := s.guardTreeMove(ctx, tx, a, n.ID, n.Name, to, true); err != nil {
		return err
	}
	if err := s.checkQuotaMove(ctx, tx, n.ID, to); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE nodes SET parent_id = $2, updated_at = now() WHERE id = $1`, n.ID, to); err != nil {
		if isUnique(err) {
			return errf(ErrConflict, "an item with that name already exists in the destination")
		}
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM node_paths
		WHERE descendant_id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)
		  AND ancestor_id IN (SELECT ancestor_id FROM node_paths WHERE descendant_id = $1 AND ancestor_id <> $1)`, n.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO node_paths (ancestor_id, descendant_id, depth)
		SELECT up.ancestor_id, down.descendant_id, up.depth + down.depth + 1
		FROM node_paths up CROSS JOIN node_paths down
		WHERE up.descendant_id = $2 AND down.ancestor_id = $1`, n.ID, to); err != nil {
		return err
	}
	return s.emit(ctx, tx, a, EventIn{Type: "node.moved", NodeID: &n.ID,
		Data: map[string]any{"from_parent": n.ParentID, "to_parent": to, "name": n.Name}, Override: n.overrideFor(RankEditor)})
}

// Trash moves a node and its subtree to the trash.
func (s *Service) Trash(ctx context.Context, a Actor, id uuid.UUID) error {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok {
		return s.hostTrash(ctx, a, m, rel)
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return s.trashTx(ctx, tx, a, id) })
}

// ErrNotEmpty: a trash asked only for an empty folder found it holding
// something (external review 2026-11, finding E).
var ErrNotEmpty = errors.New("not_empty")

// TrashIfEmpty is Trash with the precondition that the item holds nothing
// that isn't already in the trash: every child counts, whoever can see it
// (the trash takes the whole subtree, so a check of what the asker sees
// would take what they can't). It is checked in the trash's transaction,
// with the folder's row locked: putting an item in it (made, moved or
// restored there) takes a key-share lock on that row through the parent
// foreign key, so it waits for this, and nothing arrives between the count
// and the trash. The refusal is the same whatever the folder held.
func (s *Service) TrashIfEmpty(ctx context.Context, a Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := s.require(ctx, tx, a, id, func(c Can) bool { return c.Delete }); err != nil {
			return err
		}
		if err := folderEmpty(ctx, tx, id); err != nil {
			return err
		}
		return s.trashTx(ctx, tx, a, id)
	})
}

// folderEmpty locks id's row and refuses (ErrNotEmpty) if any item not in
// the trash has it as its folder.
func folderEmpty(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM nodes WHERE id = $1 FOR UPDATE`, id); err != nil {
		return err
	}
	var any bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE parent_id = $1 AND trashed_at IS NULL)`, id).Scan(&any); err != nil {
		return err
	}
	if any {
		return ErrNotEmpty
	}
	return nil
}

func (s *Service) trashTx(ctx context.Context, tx pgx.Tx, a Actor, id uuid.UUID) error {
	if err := lockTrees(ctx, tx, false); err != nil { // before the row locks below
		return err
	}
	n, err := s.require(ctx, tx, a, id, func(c Can) bool { return c.Delete })
	if err != nil {
		return err
	}

	if err := checkUnsealedTree(ctx, tx, a, id); err != nil {
		return err
	}
	if a.Channel == "dav" {
		if !n.OwnCan(a).Delete {
			return Forbidden(a)
		}
		lock, err := otherLock(ctx, tx, a, id, true, false)
		if err != nil {
			return err
		}
		if lock != nil {
			return lockedBy(lock)
		}
	}
	if err := checkHold(ctx, tx, id, true, "moved to the trash"); err != nil {
		return err
	}
	if err := s.guardManagedTree(ctx, tx, a, n); err != nil {
		return err
	}
	if err := s.guardProtectedTree(ctx, tx, a, n, "moved to the trash"); err != nil {
		return err
	}
	if err := s.guardTree(ctx, tx, a, n.ID, n.Name, "moved to the trash", true); err != nil {
		return err
	}
	if err := s.guardTreesBelow(ctx, tx, a, n, true); err != nil {
		return err
	}
	// The database's clock, as for the tag rows a restore compares this
	// with (inheritWriteAllowed): the API host's clock may run ahead of it.
	if _, err := tx.Exec(ctx, `UPDATE nodes SET trashed_at = now(), trashed_by = $2
			WHERE trashed_at IS NULL AND id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)`, id, a.userID()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE nodes SET trashed_root = true WHERE id = $1`, id); err != nil {
		return err
	}
	return s.emit(ctx, tx, a, EventIn{Type: "node.trashed", NodeID: &id,
		Data: map[string]any{"name": n.Name, "parent_id": n.ParentID}, Override: n.overrideFor(RankEditor)})
}

// Restore brings a trashed subtree back, renaming on a name clash, always
// into the folder it was trashed from. The protected tags it carried there
// when it was trashed come back with it; one its folders were given since
// is a new write and refuses the restore (tags_inherit.go).
func (s *Service) Restore(ctx context.Context, a Actor, id uuid.UUID) (*Node, error) {
	if n, handled, err := s.hostRestoreTrash(ctx, a, id); handled {
		return n, err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, true)
	if err != nil {
		return nil, err
	}
	if n.TrashedAt == nil {
		return n, s.addTags(ctx, a, []*Node{n})
	}
	if !n.Can.Delete {
		return nil, Forbidden(a)
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockTrees(ctx, tx, false); err != nil { // managed folders: before the row lock
			return err
		}
		if err := checkUnsealedTree(ctx, tx, a, id); err != nil {
			return err
		}
		// n was read before this transaction; checkUnsealedTree holds the
		// row now, so read where and when it was trashed again.
		if err := tx.QueryRow(ctx, `SELECT parent_id, trashed_at FROM nodes WHERE id = $1`, id).Scan(&n.ParentID, &n.TrashedAt); err != nil {
			return err
		}
		if n.TrashedAt == nil {
			return nil // restored meanwhile
		}
		var parentTrashed bool
		if err := tx.QueryRow(ctx, `SELECT trashed_at IS NOT NULL FROM nodes WHERE id = $1`, *n.ParentID).Scan(&parentTrashed); err != nil {
			return err
		}
		if parentTrashed {
			return errf(ErrInvalid, "its folder is in the trash; restore that first")
		}
		if err := s.inheritWriteAllowed(ctx, tx, a, *n.ParentID, nil, n.TrashedAt); err != nil {
			return err
		}
		// Coming back into a managed folder adds an item there. The managed
		// folder itself comes back like anything else, still managed.
		dst, err := treeRootOf(ctx, tx, *n.ParentID)
		if err != nil {
			return err
		}
		if dst != nil {
			if err := s.passTree(ctx, tx, a, dst, *n.ParentID, n.Name, "restored here", true); err != nil {
				return err
			}
			if err := checkTreeNesting(ctx, tx, id, n.Name, dst); err != nil {
				return err
			}
		}
		name, err := freeName(ctx, tx, *n.ParentID, n.Name)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET name = $2, trashed_root = false WHERE id = $1`, id, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET trashed_at = NULL, trashed_by = NULL
			WHERE trashed_at = $2 AND id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)`, id, *n.TrashedAt); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "node.restored", NodeID: &id, Data: map[string]any{"name": name}})
	})
	if err != nil {
		return nil, err
	}
	return s.loadTagged(ctx, a, id)
}

// Purge permanently deletes a trashed subtree and its objects.
func (s *Service) Purge(ctx context.Context, a Actor, id uuid.UUID) error {
	if handled, err := s.hostPurgeTrash(ctx, a, id); handled {
		return err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, true)
	if err != nil {
		return err
	}
	if n.TrashedAt == nil {
		return errf(ErrInvalid, "only items in the trash can be deleted forever")
	}
	if !n.Can.Manage && !(n.Can.Delete && n.createdByID != nil && a.User != nil && *n.createdByID == a.User.ID) {
		return Forbidden(a)
	}
	return s.purgeTree(ctx, a, id, map[string]any{"name": n.Name})
}

// purgeTree deletes a trashed subtree for good: the rows in one transaction
// (refused under a legal hold or inside a retention period), then the
// stored objects. data goes on the node.purged event.
func (s *Service) purgeTree(ctx context.Context, a Actor, id uuid.UUID, data map[string]any) error {
	var keys []string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := checkUnsealedTree(ctx, tx, a, id); err != nil {
			return err
		}
		// The row lock makes a concurrent purge (another replica's
		// auto-purge, a double click) wait, then find nothing to do.
		var trashedAt *time.Time
		var parentID *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT trashed_at, parent_id FROM nodes WHERE id = $1 FOR UPDATE`, id).Scan(&trashedAt, &parentID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if trashedAt == nil {
			return errf(ErrInvalid, "only items in the trash can be deleted forever")
		}
		if err := checkHold(ctx, tx, id, true, "deleted forever"); err != nil {
			return err
		}
		if err := s.checkRetention(ctx, tx, id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT v.object_key FROM versions v
			WHERE v.node_id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)
			UNION ALL SELECT d.object_key FROM derivatives d JOIN versions v ON v.id = d.version_id
			WHERE v.node_id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)
			UNION ALL SELECT 'covers/' || n.id || '/' || n.cover_id FROM nodes n
			WHERE n.cover_id IS NOT NULL AND n.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return err
			}
			keys = append(keys, k)
		}
		rows.Close()
		if parentID != nil {
			data["parent_id"] = *parentID
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: "node.purged", NodeID: &id, Data: data}); err != nil {
			return err
		}
		if err := recordPurgedGrants(ctx, tx, id); err != nil {
			return err
		}
		if err := s.purgeFreezes(ctx, tx, a, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM object_tiers WHERE object_key = ANY($1)`, keys); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET current_version_id = NULL
			WHERE id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)`, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM nodes WHERE id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)`, id)
		return err
	})
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := s.Blob.Delete(ctx, k); err != nil {
			s.Log.Warn("delete purged object", "err", err)
		}
	}
	return nil
}

// Trash lists the trash roots the caller may restore.
func (s *Service) ListTrash(ctx context.Context, a Actor) (*Page[*Node], error) {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.trashed_root AND n.trashed_at IS NOT NULL
		ORDER BY n.trashed_at DESC LIMIT 500`, uid, staff)
	if err != nil {
		return nil, err
	}
	items, err := s.collect(ctx, a, rows)
	if err != nil {
		return nil, err
	}
	out := items[:0]
	// Include sealed trash in the same role-based listing, even though it
	// can only be restored or purged after the seal is removed.
	for _, n := range items {
		if n.Can.Write {
			out = append(out, n)
		}
	}
	if err := s.addTags(ctx, a, out); err != nil {
		return nil, err
	}
	if htrash, err := s.hostListTrash(ctx, a); err == nil && len(htrash) > 0 {
		out = append(out, htrash...)
	}
	return &Page[*Node]{Items: out}, nil
}

// Shared lists items granted directly to the caller (or their groups) whose
// folder they can't otherwise read.
func (s *Service) Shared(ctx context.Context, a Actor) (*Page[*Node], error) {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.trashed_at IS NULL AND n.parent_id IS NOT NULL
		AND (n.kind = 'folder' OR n.current_version_id IS NOT NULL)
		AND EXISTS (SELECT 1 FROM grants g WHERE g.node_id = n.id AND (
			(g.principal_type = 'user' AND g.principal_id = $1::uuid) OR
			(g.principal_type = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = $1::uuid))))
		AND drive_access_rank($1::uuid, $2::boolean, $3, n.parent_id) = 0
		ORDER BY n.updated_at DESC LIMIT 500`, uid, staff, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	items, err := s.collect(ctx, a, rows)
	if err == nil {
		err = s.addTags(ctx, a, items)
	}
	return &Page[*Node]{Items: items}, err
}

// Recent lists recently changed files the caller can read.
func (s *Service) Recent(ctx context.Context, a Actor) (*Page[*Node], error) {
	uid, staff := userArgs(a)
	// Walks files newest first (nodes_recent) with a cheap check: an
	// unrestricted file is readable when its folder is, and the readable
	// folders are worked out once. Only restricted files and files with
	// grants of their own need the full check.
	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.trashed_at IS NULL AND n.kind = 'file' AND n.current_version_id IS NOT NULL
		AND ((NOT n.restricted AND n.parent_id IN (SELECT drive_readable($1::uuid, $2::boolean, $3,
				ARRAY(SELECT id FROM nodes WHERE kind = 'folder' AND trashed_at IS NULL))))
			OR ((n.restricted OR EXISTS (SELECT 1 FROM grants g WHERE g.node_id = n.id))
				AND drive_access_rank($1::uuid, $2::boolean, $3, n.id) >= 1))
		ORDER BY n.updated_at DESC LIMIT 50`, uid, staff, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	items, err := s.collect(ctx, a, rows)
	if err == nil {
		err = s.addTags(ctx, a, items)
	}
	return &Page[*Node]{Items: items}, err
}

// Resolve turns a stable URI (…/n/<id>) or a /path/to/item into a node.
// A path that runs past what exists inside a host mount stops at the last
// item found: rest is the part of the path left over (empty otherwise), and
// callers treat a non-empty rest as not found.
func (s *Service) Resolve(ctx context.Context, a Actor, uri, p string) (n *Node, rest []string, err error) {
	ctx = s.WithGeneratedListing(ctx, a)
	if uri != "" {
		i := strings.LastIndex(uri, "/n/")
		if i < 0 {
			return nil, nil, errf(ErrInvalid, "not a drive URI")
		}
		id, err := uuid.Parse(strings.SplitN(uri[i+3:], "?", 2)[0])
		if err != nil {
			return nil, nil, errf(ErrInvalid, "not a drive URI")
		}
		if n, ok, err := s.loadGenerated(ctx, s.DB, a, id); ok || err != nil {
			return &n, nil, err
		}
		n, err := s.loadTagged(ctx, a, id)
		return n, nil, err
	}
	cur, err := s.RootID(ctx)
	if err != nil {
		return nil, nil, err
	}
	var segs []string
	for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
		if seg != "" {
			segs = append(segs, seg)
		}
	}
	return s.walk(ctx, a, cur, segs)
}

// ResolveUnder finds the node at segs below the folder (each segment one
// name), the way Resolve does from the root. The folder must be readable
// too, and segs can't leave it ("." and ".." are refused).
func (s *Service) ResolveUnder(ctx context.Context, a Actor, folder uuid.UUID, segs []string) (n *Node, rest []string, err error) {
	ctx = s.WithGeneratedListing(ctx, a)
	f, err := s.listingNode(ctx, s.DB, a, folder)
	if err != nil {
		return nil, nil, err
	}
	if f.Kind != "folder" {
		return nil, nil, ErrNotFound
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\\x00") {
			return nil, nil, ErrNotFound
		}
	}
	return s.walk(f.PublicationContext(ctx), a, folder, segs)
}

// walk follows segs down from cur (into a host mount when it reaches one)
// and loads what it finds as a.
func (s *Service) walk(ctx context.Context, a Actor, cur uuid.UUID, segs []string) (n *Node, rest []string, err error) {
	if m, rel, ok := s.resolveHostNode(ctx, cur); ok {
		return s.hostWalk(ctx, a, m, rel, segs)
	}
	// The root can itself be a publication when walking an absolute path.
	if len(segs) > 0 {
		var freeze *uuid.UUID
		if err := s.DB.QueryRow(ctx, "SELECT (SELECT id FROM transform_freezes WHERE folder_id=$1 AND state='ready')", cur).Scan(&freeze); err != nil {
			return nil, nil, err
		}
		ctx = withPublication(ctx, freeze)
	}
	seen := map[uuid.UUID]bool{cur: true}
	hops := 0
	var generated *Node
	for i, seg := range segs {
		var shortcut bool
		var freeze *uuid.UUID
		var next uuid.UUID
		if generated == nil {
			err = s.DB.QueryRow(ctx, `SELECT n.id,n.target_id IS NOT NULL,f.id FROM nodes n LEFT JOIN transform_freezes f ON f.folder_id=n.id AND f.state='ready' WHERE n.parent_id=$1 AND lower(n.name)=lower($2) AND n.trashed_at IS NULL`, cur, seg).Scan(&next, &shortcut, &freeze)
		}
		if generated != nil || errors.Is(err, pgx.ErrNoRows) {
			parent := generated
			if parent == nil {
				parent, err = s.listingNode(ctx, s.DB, a, cur)
				if err != nil {
					return nil, nil, err
				}
			}
			g, ok, err := s.findGeneratedNamed(ctx, s.DB, a, *parent, seg)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, ErrNotFound
			}
			generated = &g
			cur = g.ID
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		cur = next
		if m, rel, ok := s.resolveHostNode(ctx, cur); ok {
			return s.hostWalk(ctx, a, m, rel, segs[i+1:])
		}
		ctx = withPublication(ctx, freeze)
		// Shortcuts are followed only on the way: a path ending at one names
		// the shortcut itself, so acting on what it resolves to never reaches
		// the target.
		if shortcut && i < len(segs)-1 {
			link, err := s.loadNode(ctx, s.DB, a, cur, false)
			if err != nil {
				return nil, nil, err
			}
			if link.Target != nil && link.Target.Kind == "folder" {
				if seen[link.Target.ID] || hops >= MaxShortcutHops {
					return nil, nil, ErrNotFound
				}
				hops++
				cur = link.Target.ID
				ctx = link.Target.PublicationContext(ctx)
			} else {
				return nil, nil, ErrNotFound
			}
		}
		seen[cur] = true
	}
	if generated != nil {
		return generated, nil, recordGenerated(ctx, s.DB, []*Node{generated})
	}
	if len(segs) == 0 {
		if g, ok, err := s.loadGenerated(ctx, s.DB, a, cur); ok || err != nil {
			return &g, nil, err
		}
	}
	n, err = s.loadTagged(ctx, a, cur)
	if err != nil {
		return nil, nil, err
	}
	return n, nil, nil
}

func (s *Service) Versions(ctx context.Context, a Actor, id uuid.UUID) ([]VersionInfo, error) {
	if _, err := s.loadNode(ctx, s.DB, a, id, false); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT v.id, v.number, v.size, v.mime, v.sha256, v.created_at, v.created_by, u.name, v.object_key, v.modified_at, v.checksum_state, v.processing
		FROM versions v LEFT JOIN users u ON u.id = v.created_by
		WHERE v.node_id = $1 AND v.status = 'ready' ORDER BY v.number DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VersionInfo{}
	var keys []string
	for rows.Next() {
		var (
			v    VersionInfo
			by   *uuid.UUID
			name *string
			key  string
			mod  *time.Time
		)
		if err := rows.Scan(&v.ID, &v.Number, &v.Size, &v.Mime, &v.SHA256, &v.CreatedAt, &by, &name, &key, &mod, &v.ChecksumState, &v.Processing); err != nil {
			return nil, err
		}
		v.ModifiedAt = clientTime(mod)
		if by != nil {
			v.CreatedBy = &UserRef{ID: *by, Name: deref(name)}
		}
		out = append(out, v)
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, s.addVersionArchive(ctx, out, keys)
}

type versionRow struct {
	id     uuid.UUID
	key    string
	mime   string
	size   int64
	sha256 *string
}

func (s *Service) pickVersion(ctx context.Context, n *Node, version string) (*versionRow, error) {
	if n.Generated != nil {
		return nil, errf(ErrInvalid, "generated files have no stored versions")
	}
	if n.Kind == "shortcut" {
		return nil, errf(ErrInvalid, "a shortcut has no content; open its target")
	}
	if n.Kind != "file" || n.CurrentVersion == nil {
		return nil, errf(ErrInvalid, "folders have no content")
	}
	const cols = `id, object_key, mime, size, sha256`
	q := `SELECT ` + cols + ` FROM versions WHERE node_id = $1 AND status = 'ready' AND id = $2`
	var arg any = n.CurrentVersion.ID
	if version != "" {
		if num, err := strconv.Atoi(version); err == nil {
			q = `SELECT ` + cols + ` FROM versions WHERE node_id = $1 AND status = 'ready' AND number = $2`
			arg = num
		} else if vid, err := uuid.Parse(version); err == nil {
			arg = vid
		} else {
			return nil, errf(ErrInvalid, "bad version")
		}
	}
	var v versionRow
	if err := s.DB.QueryRow(ctx, q, n.ID, arg).Scan(&v.id, &v.key, &v.mime, &v.size, &v.sha256); err != nil {
		return nil, ErrNotFound
	}
	return &v, nil
}

// ContentURL authorises a read and returns a short-lived signed URL. Downloads
// are significant events; inline previews are routine.
func (s *Service) ContentURL(ctx context.Context, a Actor, id uuid.UUID, version, disposition string) (string, error) {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok {
		return s.hostContentURL(ctx, a, m, rel, disposition)
	}
	ctx = freshGeneratedRead(ctx)
	n, err := s.contentNode(ctx, a, id)
	if err != nil {
		return "", err
	}
	if n.Generated != nil {
		c, err := s.generatedContent(ctx, a, n, version)
		if err != nil {
			return "", err
		}
		u, err := s.Blob.PresignGet(ctx, c.Key, c.Name, c.Mime, disposition, s.URLTTL)
		if err != nil {
			return "", err
		}
		return u, c.Record(ctx)
	}
	v, err := s.pickVersion(ctx, n, version)
	if err != nil {
		return "", err
	}
	if err := s.readableOriginal(ctx, a, n.ID, v.key); err != nil {
		return "", err
	}
	url, err := s.Blob.PresignGet(ctx, v.key, n.Name, v.mime, disposition, s.URLTTL)
	if err != nil {
		return "", err
	}
	typ, routine := "file.previewed", true
	if disposition == "attachment" {
		typ, routine = "file.downloaded", false
	}
	s.emitNow(ctx, a, EventIn{Type: typ, Routine: routine && !n.overrideFor(RankViewer), NodeID: &id,
		Data: map[string]any{"version_id": v.id}, Override: n.overrideFor(RankViewer)})
	return url, nil
}

// Content is one stored version, for serving its bytes through the API.
type Content struct {
	ResultKey string
	Key       string
	Name      string
	Mime      string
	Size      int64
	VersionID uuid.UUID
	SHA256    *string
	// Tag, when set, is the ETag instead (a write-back's held bytes: the
	// same value WebDAV lists for them).
	Tag    string
	record func(context.Context) error
}

// Record audits the download. The handler calls it once per download, after
// resolving Range/If-Range, so a resumed range isn't counted again.
func (c *Content) Record(ctx context.Context) error {
	if c.record == nil {
		return nil
	}
	return c.record(ctx)
}

// ETag is strong and never changes for a version (its bytes never do). It
// is deliberately not the sha256: that arrives minutes after upload, and a
// download begun before then must still resume with If-Range. The hash goes
// in Repr-Digest once known.
func (c *Content) ETag() string {
	if c.Tag != "" {
		return c.Tag
	}
	if c.ResultKey != "" {
		if c.SHA256 == nil {
			return ""
		}
		return `"r-` + *c.SHA256 + `"`
	}
	return `"v-` + c.VersionID.String() + `"`
}

// Download authorises a download served through the API (a stable URL the
// browser can resume, unlike a signed redirect that expires).
func (s *Service) Download(ctx context.Context, a Actor, id uuid.UUID, version string) (*Content, error) {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok {
		return s.hostDownload(ctx, a, m, rel)
	}
	ctx = freshGeneratedRead(ctx)
	n, err := s.contentNode(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if n.Generated != nil {
		return s.generatedContent(ctx, a, n, version)
	}
	v, err := s.pickVersion(ctx, n, version)
	if err != nil {
		return nil, err
	}
	if err := s.readableOriginal(ctx, a, n.ID, v.key); err != nil {
		return nil, err
	}
	return &Content{Key: v.key, Name: n.Name, Mime: v.mime, Size: v.size, VersionID: v.id, SHA256: v.sha256,
		record: func(ctx context.Context) error {
			s.emitNow(ctx, a, EventIn{Type: "file.downloaded", NodeID: &id,
				Data: map[string]any{"version_id": v.id}, Override: n.overrideFor(RankViewer)})
			return nil
		}}, nil
}

func (s *Service) contentNode(ctx context.Context, a Actor, id uuid.UUID) (*Node, error) {
	if n, found, err := s.openGeneratedID(ctx, a, id); found || err != nil {
		return &n, err
	}
	return s.loadNode(ctx, s.DB, a, id, false)
}

func (s *Service) generatedContent(ctx context.Context, a Actor, n *Node, version string) (*Content, error) {
	if version != "" {
		return nil, GeneratedNoVersions()
	}
	if n.Kind != "file" {
		return nil, errf(ErrInvalid, "generated content requires a file without a version")
	}
	g := n.Generated
	r, err := s.readResult(ctx, a, *n)
	if err != nil {
		return nil, err
	}
	return &Content{Key: r.Key, ResultKey: r.ResultKey, Size: r.Size, Mime: outputMime(n.Name, r.Mime), SHA256: &r.SHA256, Name: n.Name,
		record: func(ctx context.Context) error {
			return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
				return s.emit(ctx, tx, a, EventIn{Type: "file.downloaded", NodeID: &g.ItemID, Override: n.overrideFor(RankViewer), Data: map[string]any{"generated_id": n.ID, "binding_id": g.BindingID, "bytes": r.Size}})
			})
		}}, nil
}

func (s *Service) ThumbnailURL(ctx context.Context, a Actor, id uuid.UUID) (string, error) {
	if n, found, err := s.loadGenerated(ctx, s.DB, a, id); found || err != nil {
		if err != nil {
			return "", err
		}
		if err := s.generatedThumbnails(ctx, []*Node{&n}); err != nil {
			return "", err
		}
		if !n.Thumbnail {
			return "", ErrNotFound
		}
		url, err := s.Blob.PresignGet(ctx, n.Generated.objectKey, n.Name, n.Mime, "inline", time.Hour)
		if err == nil && n.overrideFor(RankViewer) {
			s.emitNow(ctx, a, EventIn{Type: "file.previewed", NodeID: &n.Generated.ItemID, Override: true, Data: map[string]any{"generated_id": id, "binding_id": n.Generated.BindingID}})
		}
		return url, err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return "", err
	}
	if n.CurrentVersion != nil {
		s.viewed(ctx, a, n.CurrentVersion.ID) // deferred.go: someone is looking
	}
	url, err := s.thumbnailFor(ctx, n)
	if err == nil && n.overrideFor(RankViewer) {
		s.emitNow(ctx, a, EventIn{Type: "file.previewed", NodeID: &id, Override: true, Data: map[string]any{"version_id": n.CurrentVersion.ID}})
	}
	return url, err
}

func (s *Service) thumbnailFor(ctx context.Context, n *Node) (string, error) {
	if n.CurrentVersion == nil {
		return "", ErrNotFound
	}
	var key string
	if err := s.DB.QueryRow(ctx, `SELECT object_key FROM derivatives WHERE version_id = $1 AND kind = 'thumbnail'`,
		n.CurrentVersion.ID).Scan(&key); err != nil {
		return "", ErrNotFound
	}
	return s.Blob.PresignGet(ctx, key, "thumbnail.webp", "image/webp", "inline", time.Hour)
}

type TextChunk struct {
	Ordinal  int            `json:"ordinal"`
	Modality string         `json:"modality"`
	Locator  map[string]any `json:"locator"`
	Content  string         `json:"content"`
}

// Text returns the extracted text of a file (for previews, MCP and agents).
func (s *Service) Text(ctx context.Context, a Actor, id uuid.UUID, version string) ([]TextChunk, error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	v, err := s.pickVersion(ctx, n, version)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT ordinal, modality, locator, content FROM chunks WHERE version_id = $1 ORDER BY ordinal`, v.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TextChunk{}
	for rows.Next() {
		var c TextChunk
		if err := rows.Scan(&c.Ordinal, &c.Modality, &c.Locator, &c.Content); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	s.emitNow(ctx, a, EventIn{Type: "file.previewed", Routine: true, NodeID: &id, Data: map[string]any{"text": true}})
	return out, rows.Err()
}
