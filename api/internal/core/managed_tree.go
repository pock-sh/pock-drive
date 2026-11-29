package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Managed folders: a folder whose STRUCTURE belongs to one service account,
// say a material library that publishes one folder per material. Anywhere
// below it, only that service may add items (new folders, uploads of a new
// name, shortcuts, databases, copies, moves in, restores from the trash),
// rename, move or remove them, or replace the folder itself. Everyone else,
// admins acting through their override included, is refused (ErrManagedTree:
// 423 "managed", the same refusal as a managed file, naming the service, the
// folder when the caller can open it, and the service's own message).
//
// Someone who can manage the folder (a manager, an admin) may force one
// structural write (?force=true, or force in the body), which is recorded as
// node.managed_override. Over WebDAV there is no force: the refusal is 403.
//
// Contents are not structure: new versions of files already there (still
// governed by managed files, managed.go), tags, covers, locations, pins,
// grants and links follow the usual rules. A seal (seal.go) and a legal hold
// still win, for the service too: they are checked first.
//
// The owner is the service account, not a token: any of its tokens, folder-
// limited ones included, writes freely. Other services are treated like
// people. Only a service with the managed_folders capability can claim, and
// only where it can write (editor; services are never managers). One service
// per subtree: a claim above, on or below another service's folder is
// refused, and so is a move that would nest one service's tree in another's.

// ManagedTree is how a node shows that it is a managed folder or inside one.
type ManagedTree struct {
	// Folder is the managed folder (this node, when Root), when the caller
	// can open it.
	Folder *FolderRef `json:"folder,omitempty"`
	// Root: this node is the managed folder itself.
	Root bool `json:"root"`
	// ManagedBy is the service (kind "service").
	ManagedBy ManagedBy `json:"managed_by"`
	// Message is the service's own note on where things go instead.
	Message string `json:"message,omitempty"`
	// Yours: the caller is the service, so its structural writes go through.
	Yours bool `json:"yours"`
	// CanForce: the caller can manage the folder, so may force a change.
	CanForce bool `json:"can_force"`
}

// ManagedFolder is one managed folder in the admins' list.
type ManagedFolder struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	ManagedBy ManagedBy `json:"managed_by"`
	Since     time.Time `json:"since"`
	Message   string    `json:"message,omitempty"`
	Trashed   bool      `json:"trashed"`
}

// TreeMessageMax bounds the service's message (also a database check).
const TreeMessageMax = 300

// treeRoot is a managed folder as stored.
type treeRoot struct {
	id        uuid.UUID
	name      string
	owner     uuid.UUID
	ownerName string
	since     time.Time
	message   string
}

const treeRootColumns = `r.id, r.name, r.managed_tree_by, u.name, r.managed_tree_at, coalesce(r.managed_tree_message, '')`

func scanTreeRoot(row scanner) (*treeRoot, error) {
	var r treeRoot
	if err := row.Scan(&r.id, &r.name, &r.owner, &r.ownerName, &r.since, &r.message); err != nil {
		return nil, err
	}
	return &r, nil
}

func (r *treeRoot) by() ManagedBy {
	return ManagedBy{Kind: "service", Name: r.ownerName, Owner: UserRef{ID: r.owner, Name: r.ownerName}, Since: r.since}
}

// ownedBy: the actor is the service, through any of its tokens.
func (r *treeRoot) ownedBy(a Actor) bool {
	return a.User != nil && a.LinkID == nil && a.User.ID == r.owner
}

// treeRootOf is the nearest managed folder at or above id, or nil.
func treeRootOf(ctx context.Context, q querier, id uuid.UUID) (*treeRoot, error) {
	r, err := scanTreeRoot(q.QueryRow(ctx, `SELECT `+treeRootColumns+`
		FROM node_paths p JOIN nodes r ON r.id = p.ancestor_id JOIN users u ON u.id = r.managed_tree_by
		WHERE p.descendant_id = $1 AND r.managed_tree_by IS NOT NULL ORDER BY p.depth LIMIT 1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// treeView is what the caller may know and do about a managed folder.
type treeView struct {
	readable, canForce, override bool
}

// viewTree applies the caller's access to the managed folder itself: they
// see its name only if they can open it, and may force only if they can
// manage it (an admin always can, as an override inside a restricted area).
func (s *Service) viewTree(ctx context.Context, q querier, a Actor, r *treeRoot) (treeView, error) {
	if a.User == nil || a.LinkID != nil {
		return treeView{}, nil
	}
	uid, staff := userArgs(a)
	n, inR, err := scanNode(q.QueryRow(ctx, nodeSelect+`WHERE n.id = $3`, uid, staff, r.id))
	if errors.Is(err, pgx.ErrNoRows) {
		return treeView{}, nil
	}
	if err != nil {
		return treeView{}, err
	}
	if err := s.finish(ctx, q, a, n, inR); err != nil {
		return treeView{}, err
	}
	v := treeView{readable: n.rank >= RankViewer}
	v.canForce = v.readable && n.Can.Manage
	v.override = n.overrideFor(RankManager)
	return v, nil
}

func (r *treeRoot) marker(v treeView, a Actor, root bool) *ManagedTree {
	mine := r.ownedBy(a)
	mt := &ManagedTree{Root: root, ManagedBy: r.by(), Message: r.message, Yours: mine, CanForce: v.canForce && !mine}
	mt.ManagedBy.Yours = mine
	if v.readable {
		mt.Folder = &FolderRef{ID: r.id, Name: r.name}
	}
	return mt
}

// errTreeVisitor is what a share link's visitor is told: nothing about who
// manages the folder.
var errTreeVisitor = &Error{Code: ErrManagedTree, Msg: "This folder doesn't take new items through a share link."}

// treeRefusal is the uniform refusal: who manages the folder, which folder
// (when the caller can open it) and the service's message.
func treeRefusal(item, action string, r *treeRoot, mt *ManagedTree) error {
	where := "this folder"
	if mt.Folder != nil {
		where = fmt.Sprintf("“%s”", r.name)
	}
	msg := fmt.Sprintf("“%s” can't be %s: %s is managed by the service “%s”, and only it adds, renames, moves or removes items there.",
		item, action, where, r.ownerName)
	if r.message != "" {
		msg += " " + r.message
	}
	if mt.CanForce {
		msg += " You can manage the folder, so you can override this."
	}
	return &Error{Code: ErrManagedTree, Msg: msg,
		Extra: map[string]any{"managed_by": mt.ManagedBy, "managed_tree": mt, "item": item, "action": action}}
}

// guardTree lets a structural write at `at` through (at is the folder that
// gains or loses an item, or the item that is renamed, moved or trashed):
// for the managing service, for the system, and for someone who can manage
// the managed folder and forces it. record: this is the transaction that
// makes the change, so a forced change is recorded; preflights pass false.
func (s *Service) guardTree(ctx context.Context, q querier, a Actor, at uuid.UUID, item, action string, record bool) error {
	if record {
		if err := lockTrees(ctx, q, false); err != nil {
			return err
		}
	}
	r, err := treeRootOf(ctx, q, at)
	if err != nil || r == nil {
		return err
	}
	return s.passTree(ctx, q, a, r, at, item, action, record)
}

func (s *Service) passTree(ctx context.Context, q querier, a Actor, r *treeRoot, at uuid.UUID, item, action string, record bool) error {
	if r.ownedBy(a) || (a.User == nil && a.LinkID == nil) {
		return nil
	}
	if a.User == nil || a.LinkID != nil {
		return errTreeVisitor
	}
	v, err := s.viewTree(ctx, q, a, r)
	if err != nil {
		return err
	}
	if !a.ForceManaged || a.Channel == "dav" {
		return treeRefusal(item, action, r, r.marker(v, a, false))
	}
	if !v.canForce {
		what := "the folder"
		if v.readable {
			what = fmt.Sprintf("“%s”", r.name)
		}
		return errf(ErrForbidden, fmt.Sprintf("only someone who can manage %s can override the service “%s” that manages it", what, r.ownerName))
	}
	if !record {
		return nil
	}
	tx, ok := q.(pgx.Tx)
	if !ok {
		return nil
	}
	return s.emit(ctx, tx, a, EventIn{Type: "node.managed_override", NodeID: &at, Override: v.override,
		Data: map[string]any{"name": item, "action": action, "managed_by": r.by(), "managed_folder": r.id}})
}

// lockTrees takes the managed-folders lock for this transaction. Claims and
// releases take it exclusively (they are rare); everything that adds an item
// a guard admits, renames, moves, trashes or restores takes it shared, so
// those never wait on each other, only on a claim in flight. A claim then
// reads the tree after every such write has committed, and such a write
// reads it after the claim has: two services can't claim nested folders at
// once, and a claim can't race a move, trash or restore that changes what is
// above or below it. Writers that also lock rows take this first (update,
// trashTx, Restore); the rest (insertNode, through guardTree) hold only
// KEY SHARE on ancestors beforehand, which a claim's NO KEY UPDATE doesn't
// wait for, so the two never wait on each other in opposite orders.
func lockTrees(ctx context.Context, q querier, exclusive bool) error {
	tx, ok := q.(pgx.Tx)
	if !ok {
		return nil // a preflight: reads only
	}
	fn := "pg_advisory_xact_lock_shared"
	if exclusive {
		fn = "pg_advisory_xact_lock"
	}
	_, err := tx.Exec(ctx, `SELECT `+fn+`(hashtextextended('drive-managed-trees', 0))`)
	return err
}

// treeWrite is a move's or a trash's turn to read the tree: under the
// shared lock when it is the writing transaction.
func (s *Service) treeWrite(ctx context.Context, q querier, record bool, op string) error {
	if !record {
		return nil
	}
	if err := lockTrees(ctx, q, false); err != nil {
		return err
	}
	if s.Hooks.TreeCheck != nil {
		s.Hooks.TreeCheck(op)
	}
	return nil
}

// ManagedTreeRefuses reports whether a new item in folder would be refused
// to a over WebDAV (which never forces): the folder is in a managed tree
// that isn't a's. WebDAV drops operating-system junk there instead.
func (s *Service) ManagedTreeRefuses(ctx context.Context, a Actor, folder uuid.UUID) (bool, error) {
	r, err := treeRootOf(ctx, s.DB, folder)
	if err != nil || r == nil {
		return false, err
	}
	return !r.ownedBy(a) && (a.User != nil || a.LinkID != nil), nil
}

// guardTreeMove checks a move of id (named name) into folder to: out of the
// tree it is in (or of the managed folder itself), into the tree there, and
// that no service's tree ends up inside another's.
func (s *Service) guardTreeMove(ctx context.Context, q querier, a Actor, id uuid.UUID, name string, to uuid.UUID, record bool) error {
	if err := s.treeWrite(ctx, q, record, "move"); err != nil {
		return err
	}
	src, err := treeRootOf(ctx, q, id)
	if err != nil {
		return err
	}
	dst, err := treeRootOf(ctx, q, to)
	if err != nil {
		return err
	}
	if src != nil {
		if err := s.passTree(ctx, q, a, src, id, name, "moved", record); err != nil {
			return err
		}
	}
	if dst != nil && (src == nil || dst.id != src.id) {
		if err := s.passTree(ctx, q, a, dst, to, name, "moved here", record); err != nil {
			return err
		}
	}
	return checkTreeNesting(ctx, q, id, name, dst)
}

// checkTreeNesting refuses putting subtree (a move, a restore) into dst's
// tree when it holds a folder another service manages.
func checkTreeNesting(ctx context.Context, q querier, subtree uuid.UUID, name string, dst *treeRoot) error {
	if dst == nil {
		return nil
	}
	var other string
	err := q.QueryRow(ctx, `SELECT u.name FROM node_paths p JOIN nodes r ON r.id = p.descendant_id JOIN users u ON u.id = r.managed_tree_by
		WHERE p.ancestor_id = $1 AND r.managed_tree_by IS NOT NULL AND r.managed_tree_by <> $2 LIMIT 1`, subtree, dst.owner).Scan(&other)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return errf(ErrConflict, fmt.Sprintf("“%s” holds a folder the service “%s” manages, and the service “%s” manages the folder it would go into: one service manages a tree",
		name, other, dst.ownerName))
}

// guardTreesBelow refuses trashing a folder that holds managed folders
// (other than the caller's own): it would take them along. As with managed
// files inside a folder (guardManagedTree), force is for someone who can
// manage the folder being trashed.
func (s *Service) guardTreesBelow(ctx context.Context, q querier, a Actor, n *Node, record bool) error {
	if n.Kind != "folder" || (a.User == nil && a.LinkID == nil) {
		return nil
	}
	if err := s.treeWrite(ctx, q, record, "trash"); err != nil {
		return err
	}
	var mine *uuid.UUID
	if a.User != nil && a.LinkID == nil {
		mine = &a.User.ID
	}
	var count int
	r := &treeRoot{}
	err := q.QueryRow(ctx, `SELECT count(*) OVER (), `+treeRootColumns+`
		FROM node_paths p JOIN nodes r ON r.id = p.descendant_id JOIN users u ON u.id = r.managed_tree_by
		WHERE p.ancestor_id = $1 AND p.depth > 0 AND r.managed_tree_by IS NOT NULL AND r.trashed_at IS NULL
		  AND r.managed_tree_by IS DISTINCT FROM $2
		ORDER BY p.depth, r.name, r.id LIMIT 1`, n.ID, mine).Scan(&count, &r.id, &r.name, &r.owner, &r.ownerName, &r.since, &r.message)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if a.User == nil || a.LinkID != nil {
		return errTreeVisitor
	}
	v, err := s.viewTree(ctx, q, a, r)
	if err != nil {
		return err
	}
	if !a.ForceManaged || a.Channel == "dav" {
		mt := r.marker(v, a, false)
		mt.CanForce = n.Can.Manage
		what := "a folder"
		if mt.Folder != nil {
			what = fmt.Sprintf("“%s”", r.name)
		}
		if count > 1 {
			what = fmt.Sprintf("%d managed folders, including %s,", count, what)
		}
		msg := fmt.Sprintf("“%s” holds %s which the service “%s” manages, so it can't be moved to the trash by hand.", n.Name, what, r.ownerName)
		if r.message != "" {
			msg += " " + r.message
		}
		if mt.CanForce {
			msg += " You can manage the folder, so you can override this."
		}
		return &Error{Code: ErrManagedTree, Msg: msg, Extra: map[string]any{"managed_by": mt.ManagedBy, "managed_tree": mt,
			"item": n.Name, "action": "moved to the trash", "managed_folders": count}}
	}
	if !n.Can.Manage {
		return errf(ErrForbidden, fmt.Sprintf("only someone who can manage “%s” can override the services that manage folders inside it", n.Name))
	}
	tx, ok := q.(pgx.Tx)
	if !record || !ok {
		return nil
	}
	return s.emit(ctx, tx, a, EventIn{Type: "node.managed_override", NodeID: &n.ID, Override: n.overrideFor(RankManager),
		Data: map[string]any{"name": n.Name, "action": "moved to the trash", "managed_by": r.by(), "managed_folder": r.id, "managed_folders": count}})
}

// refuseUploadLinkInTree: an upload link into a managed tree would only
// collect refusals (its visitors are never the service), so making one, or
// changing one, is refused, for the service too.
func (s *Service) refuseUploadLinkInTree(ctx context.Context, q querier, a Actor, id uuid.UUID) error {
	r, err := treeRootOf(ctx, q, id)
	if err != nil || r == nil {
		return err
	}
	v, err := s.viewTree(ctx, q, a, r)
	if err != nil {
		return err
	}
	mt := r.marker(v, a, r.id == id)
	mt.CanForce = false
	where := "this folder"
	if mt.Folder != nil {
		where = fmt.Sprintf("“%s”", r.name)
	}
	msg := fmt.Sprintf("Share links can't take uploads here: %s is managed by the service “%s”, and only it adds items there.", where, r.ownerName)
	if r.message != "" {
		msg += " " + r.message
	}
	return &Error{Code: ErrManagedTree, Msg: msg, Extra: map[string]any{"managed_by": mt.ManagedBy, "managed_tree": mt, "action": "upload link"}}
}

// addManagedTrees sets ManagedTree on nodes in or at a managed folder, in
// one query (none while no folder is managed). Not for share-link visitors.
func (s *Service) addManagedTrees(ctx context.Context, q querier, a Actor, nodes []*Node) error {
	if a.User == nil || a.LinkID != nil || len(nodes) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	rows, err := q.Query(ctx, `SELECT p.descendant_id, `+treeRootColumns+` FROM node_paths p
		JOIN nodes r ON r.id = p.ancestor_id
		JOIN users u ON u.id = r.managed_tree_by
		WHERE p.descendant_id = ANY($1) AND r.managed_tree_by IS NOT NULL
		  AND p.depth = (SELECT min(p2.depth) FROM node_paths p2 JOIN nodes r2 ON r2.id = p2.ancestor_id WHERE p2.descendant_id = p.descendant_id AND r2.managed_tree_by IS NOT NULL)`, ids)
	if err != nil {
		return err
	}
	roots := map[uuid.UUID]*treeRoot{}
	of := map[uuid.UUID]uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		r := &treeRoot{}
		if err := rows.Scan(&id, &r.id, &r.name, &r.owner, &r.ownerName, &r.since, &r.message); err != nil {
			rows.Close()
			return err
		}
		roots[r.id], of[id] = r, r.id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	views := map[uuid.UUID]treeView{}
	for id, r := range roots {
		v, err := s.viewTree(ctx, q, a, r)
		if err != nil {
			return err
		}
		views[id] = v
	}
	for _, n := range nodes {
		if rid, ok := of[n.ID]; ok {
			n.ManagedTree = roots[rid].marker(views[rid], a, rid == n.ID)
		}
	}
	return nil
}

// CleanTreeMessage makes the service's message one bounded line of text.
func CleanTreeMessage(m string) (string, error) {
	m = strings.TrimSpace(m)
	if utf8.RuneCountInString(m) > TreeMessageMax {
		return "", errf(ErrInvalid, fmt.Sprintf("managed_tree_message is at most %d characters", TreeMessageMax))
	}
	for _, c := range m {
		if unicode.IsControl(c) {
			return "", errf(ErrInvalid, "managed_tree_message is one line of plain text")
		}
	}
	return m, nil
}

// claimTree makes n a managed folder of the calling service (PATCH
// managed_tree: true), or changes its message when it already is.
func (s *Service) claimTree(ctx context.Context, tx pgx.Tx, a Actor, n *Node, message *string) error {
	if a.User == nil || !a.User.IsService() || a.LinkID != nil {
		return errf(ErrForbidden, "only a service account can manage a folder's structure")
	}
	if _, ok := managerToken(a); !ok {
		return errf(ErrForbidden, "claim a folder with the service's API token")
	}
	if !a.User.Capabilities.ManagedFolders {
		return errf(ErrForbidden, "this service can't manage folders: an admin turns on its managed_folders capability")
	}
	if n.Kind != "folder" {
		return errf(ErrInvalid, "only folders can be claimed this way; a file is claimed with managed")
	}
	if n.ParentID == nil {
		return errf(ErrInvalid, "the drive itself can't be managed")
	}
	if !n.Can.Write {
		return Forbidden(a)
	}
	var msg *string
	if message != nil {
		m, err := CleanTreeMessage(*message)
		if err != nil {
			return err
		}
		msg = &m
	}
	// The exclusive lock waits for every write in flight that guards or
	// changes the tree (they hold it shared) and holds new ones until the
	// claim commits; so does another claim or release (lockTrees). n was
	// read before it: read the row, and whether it is in the trash, again.
	if err := lockTrees(ctx, tx, true); err != nil {
		return err
	}
	var owner *uuid.UUID
	var prior *string
	var trashed bool
	if err := tx.QueryRow(ctx, `SELECT managed_tree_by, managed_tree_message, EXISTS (SELECT 1 FROM node_paths p
			JOIN nodes x ON x.id = p.ancestor_id WHERE p.descendant_id = $1 AND x.trashed_at IS NOT NULL)
		FROM nodes WHERE id = $1 FOR NO KEY UPDATE`, n.ID).Scan(&owner, &prior, &trashed); err != nil {
		return err
	}
	if trashed {
		return ErrNotFound // trashed meanwhile, or its folder was
	}
	if owner != nil {
		if *owner != a.User.ID {
			r, err := treeRootOf(ctx, tx, n.ID)
			if err != nil {
				return err
			}
			return errf(ErrConflict, fmt.Sprintf("“%s” is already managed by the service “%s”", n.Name, r.ownerName))
		}
		if msg == nil || *msg == deref(prior) {
			return nil
		}
		return s.setTreeMessageTx(ctx, tx, a, n, *msg)
	}
	if s.Hooks.TreeCheck != nil {
		s.Hooks.TreeCheck("claim")
	}
	var other string
	err := tx.QueryRow(ctx, `SELECT u.name FROM (
			SELECT p.ancestor_id AS id FROM node_paths p WHERE p.descendant_id = $1
			UNION ALL SELECT p.descendant_id FROM node_paths p WHERE p.ancestor_id = $1
		) x JOIN nodes r ON r.id = x.id JOIN users u ON u.id = r.managed_tree_by
		WHERE r.managed_tree_by <> $2 AND r.trashed_at IS NULL LIMIT 1`, n.ID, a.User.ID).Scan(&other)
	if err == nil {
		return errf(ErrConflict, fmt.Sprintf("part of “%s” is already managed by the service “%s”: one service manages a tree", n.Name, other))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	text := ""
	if msg != nil {
		text = *msg
	}
	if _, err := tx.Exec(ctx, `UPDATE nodes SET managed_tree_by = $2, managed_tree_at = now(), managed_tree_message = nullif($3, '') WHERE id = $1`,
		n.ID, a.User.ID, text); err != nil {
		return err
	}
	return s.emit(ctx, tx, a, EventIn{Type: "folder.managed", NodeID: &n.ID, Data: map[string]any{"name": n.Name, "message": text}})
}

// setTreeMessage changes the message of a folder the calling service manages.
func (s *Service) setTreeMessage(ctx context.Context, tx pgx.Tx, a Actor, n *Node, message string) error {
	m, err := CleanTreeMessage(message)
	if err != nil {
		return err
	}
	var owner *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT managed_tree_by FROM nodes WHERE id = $1 FOR UPDATE`, n.ID).Scan(&owner); err != nil {
		return err
	}
	if owner == nil {
		return errf(ErrInvalid, fmt.Sprintf("“%s” isn't a managed folder", n.Name))
	}
	if a.User == nil || a.LinkID != nil || *owner != a.User.ID {
		return errf(ErrForbidden, "only the service that manages the folder sets its message")
	}
	return s.setTreeMessageTx(ctx, tx, a, n, m)
}

func (s *Service) setTreeMessageTx(ctx context.Context, tx pgx.Tx, a Actor, n *Node, m string) error {
	if _, err := tx.Exec(ctx, `UPDATE nodes SET managed_tree_message = nullif($2, '') WHERE id = $1`, n.ID, m); err != nil {
		return err
	}
	return s.emit(ctx, tx, a, EventIn{Type: "folder.managed", NodeID: &n.ID, Data: map[string]any{"name": n.Name, "message": m, "updated": true}})
}

// releaseTree stops n being a managed folder: by its service, or by an
// admin who forces it (recorded as an override).
func (s *Service) releaseTree(ctx context.Context, tx pgx.Tx, a Actor, n *Node) error {
	if err := lockTrees(ctx, tx, true); err != nil {
		return err
	}
	var owner *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT managed_tree_by FROM nodes WHERE id = $1 FOR NO KEY UPDATE`, n.ID).Scan(&owner); err != nil {
		return err
	}
	if owner == nil {
		return nil
	}
	r, err := treeRootOf(ctx, tx, n.ID)
	if err != nil {
		return err
	}
	mine := r.ownedBy(a)
	if !mine {
		if a.User == nil || a.LinkID != nil || !a.User.IsAdmin() {
			return errf(ErrForbidden, fmt.Sprintf("only the service “%s” or an admin can stop it managing “%s”", r.ownerName, n.Name))
		}
		if !a.ForceManaged {
			mt := r.marker(treeView{readable: true, canForce: true}, a, true)
			return &Error{Code: ErrManagedTree,
				Msg: fmt.Sprintf("“%s” is managed by the service “%s”. Releasing it lets anyone who can edit there change its structure; confirm to override.",
					n.Name, r.ownerName),
				Extra: map[string]any{"managed_by": mt.ManagedBy, "managed_tree": mt, "item": n.Name, "action": "released"}}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE nodes SET managed_tree_by = NULL, managed_tree_at = NULL, managed_tree_message = NULL WHERE id = $1`, n.ID); err != nil {
		return err
	}
	return s.emit(ctx, tx, a, EventIn{Type: "folder.unmanaged", NodeID: &n.ID, Override: !mine && n.overrideFor(RankManager),
		Data: map[string]any{"name": n.Name, "managed_by": r.by()}})
}

// ManagedFolders lists every managed folder, for admins.
func (s *Service) ManagedFolders(ctx context.Context, a Actor) ([]ManagedFolder, error) {
	if !a.User.IsAdmin() {
		return nil, ErrForbidden
	}
	rows, err := s.DB.Query(ctx, `SELECT `+treeRootColumns+`, r.trashed_at IS NOT NULL,
			coalesce((SELECT '/' || string_agg(an.name, '/' ORDER BY ap.depth DESC) FROM node_paths ap JOIN nodes an ON an.id = ap.ancestor_id
			 WHERE ap.descendant_id = r.id AND an.parent_id IS NOT NULL), '')
		FROM nodes r JOIN users u ON u.id = r.managed_tree_by
		WHERE r.managed_tree_by IS NOT NULL ORDER BY 8, r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ManagedFolder{}
	for rows.Next() {
		var r treeRoot
		var f ManagedFolder
		if err := rows.Scan(&r.id, &r.name, &r.owner, &r.ownerName, &r.since, &r.message, &f.Trashed, &f.Path); err != nil {
			return nil, err
		}
		f.ID, f.Name, f.ManagedBy, f.Since, f.Message = r.id, r.name, r.by(), r.since, r.message
		out = append(out, f)
	}
	return out, rows.Err()
}
