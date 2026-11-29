package core

// Workstream F1's host operations (docs/scripts-v2-spec.md §8 F1): move,
// rename and trash here; tags, links, files, search, databases and the
// store in the scripts_ops_f1_*.go and scripts_store.go files. Every row
// of the table owned by F1 that has no handler yet answers unavailable
// "not built yet" (registerStubs).
//
// The rule every write here follows (spec S-08, S-22; docs/scripts.md,
// "Writes"), in this order, so a later refusal can't tell a hidden item
// from a missing one:
//
//  1. The item (and a move's destination) is inside the bound folder and
//     inside the right's scope: a question about the script's grants only.
//  2. In a run started by a person, the person can see it, and every folder
//     between the bound folder and it (callerReads). drive.read_beyond_caller
//     widens reads, never writes. Hidden reads exactly as missing.
//  3. The script's identity can reach it (same answer as missing).
//  4. Unless the script holds drive.write_beyond_caller at every place the
//     write touches, the person could make this change themselves by hand:
//     first their coarse right, loaded as them (Write on the item for a
//     move or rename, Upload on the destination for a move, Delete for a
//     trash), in fixed words; then the drive's own path for exactly this
//     change, rehearsed as them (personMay, rehearse.go), so every guard
//     that depends on who acts (protected databases, tag rules, link
//     capabilities…) is judged for the person, by the code that judges
//     their own requests (review A, High).
//  5. The drive makes the change as the identity, through the same function
//     a person's request goes through (Service.Update, Service.Trash), so
//     sealed, generated, held, managed and protected items refuse as for a
//     person. Its refusal is re-worded (writeRefusal): the drive's own words
//     can name an item inside the one changed, which the identity may see
//     and the person not. A preview rehearses this step (identityMay).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.nodes.move", opNodesMove, planNodesMove)
	registerOp("drive.nodes.rename", opNodesRename, planNodesRename)
	registerOp("drive.nodes.trash", opNodesTrash, planNodesTrash)
	registerStubs("F1")
}

// errNotHere is the one refusal of a change the person running the action
// could not make themselves: fixed words per kind of change.
func errNotHere(what string) *scriptexec.HostError {
	return hostErr(scriptexec.CodeForbidden, "the person running this action can't "+what)
}

// errBoundFolder: the folder a script is attached to is not its to move,
// rename or trash (its binding would follow it, or go with it).
func errBoundFolder(what string) *scriptexec.HostError {
	return hostErr(scriptexec.CodeForbidden, "a script can't "+what+" the folder it is attached to")
}

// writeItem resolves an item a write acts on (rules 1 to 3 above): rel is
// its path under the bound folder. A placeholder is not resolved here.
func (h *scriptHost) writeItem(ctx context.Context, id uuid.UUID, right string) (*Node, []string, *scriptexec.HostError) {
	rel, under, err := h.rel(ctx, id)
	if err != nil {
		return nil, nil, h.fail(err)
	}
	if !under || !h.inScope(right, rel) {
		return nil, nil, errOutside
	}
	if ok, err := h.usable(ctx, id); err != nil {
		return nil, nil, h.fail(err)
	} else if !ok {
		return nil, nil, errOutside
	}
	n, err := h.s.loadNode(ctx, h.s.DB, h.as, id, false)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, errOutside
	}
	if err != nil {
		return nil, nil, h.fail(err)
	}
	return n, rel, nil
}

// callerCould is rule 4: whether the person running it could do need to id
// themselves, loaded as them. True in a run with no person, and where the
// script holds drive.write_beyond_caller at every one of rels.
func (h *scriptHost) callerCould(ctx context.Context, id uuid.UUID, need func(Can) bool, rels ...[]string) (bool, error) {
	if !h.person() {
		return true, nil
	}
	beyond := len(rels) > 0
	for _, r := range rels {
		beyond = beyond && h.inScope(scriptdecl.WriteBeyondCaller, r)
	}
	if beyond {
		return true, nil
	}
	n, err := h.s.loadNode(ctx, h.s.DB, h.caller, id, false)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return need(n.Can), nil
}

// beyondAt: the script holds drive.write_beyond_caller at every one of
// rels (none given: no).
func (h *scriptHost) beyondAt(rels ...[]string) bool {
	beyond := len(rels) > 0
	for _, r := range rels {
		beyond = beyond && h.inScope(scriptdecl.WriteBeyondCaller, r)
	}
	return beyond
}

// personMay is rule 4 judged by the drive itself (review A, High; the
// rule in docs/scripts.md, "Writes in a person's run"): in a run started
// by a person, unless the script holds drive.write_beyond_caller at every
// one of rels, try runs the drive's own path for exactly this change as
// the person, with every check it makes for their own request and none of
// its writes (the rehearse* functions, rehearse.go). Whatever that path
// refuses them by hand is refused here: their role, restricted folders,
// protected databases, seals, generated items, holds, tag rules, link
// capabilities, names. The change is then made as the identity, whose own
// path checks it again for the identity. what words the refusal of the
// person's right ("rename that"); name is the item's new name, if any.
func (h *scriptHost) personMay(ctx context.Context, what, name string, try func(a Actor) error, rels ...[]string) *scriptexec.HostError {
	if !h.person() || h.beyondAt(rels...) {
		return nil
	}
	if err := try(h.caller); err != nil {
		return h.personRefusal(err, what, name)
	}
	return nil
}

// identityMay is the same rehearsal as the script's identity: in a preview,
// "everything but the act", so a preview answers what the real run would.
func (h *scriptHost) identityMay(try func(a Actor) error, name string) *scriptexec.HostError {
	if err := try(h.as); err != nil {
		return h.writeRefusal(err, name)
	}
	return nil
}

// personRefusal is what the drive told the person, as the script sees it.
// The person's own answer by hand, so it may say what they could learn by
// hand, in the fixed words: missing (404 by hand, as for an item inside
// that is hidden from them) reads as missing; a refusal of their right in
// errNotHere's words; a guard in writeRefusal's.
func (h *scriptHost) personRefusal(err error, what, name string) *scriptexec.HostError {
	var de *Error
	errors.As(err, &de)
	switch {
	case errors.Is(err, ErrNotFound):
		return errOutside
	case errors.Is(err, ErrPaused):
		return errNotHere(what)
	case errors.Is(err, ErrForbidden) && de != nil && strings.Contains(de.Msg, "generated"):
		return hostErr(scriptexec.CodeForbidden, "generated items can't be changed")
	case errors.Is(err, ErrForbidden) && !(de != nil && de.Extra != nil && de.Extra["protected"] == true) &&
		!errors.Is(err, ErrSealed):
		return errNotHere(what)
	}
	return h.writeRefusal(err, name)
}

// errManagedTreeRefusal is a managed folder's refusal of a structural
// write, as every script sees it: one sentence, whichever write, run,
// preview or identity (review of #140, C). Never the drive's own, which
// names the folder, its service and its note as the identity sees them.
var errManagedTreeRefusal = hostErr(scriptexec.CodeConflict,
	"it, a folder it is in or goes into, or a folder in it is managed by a service, and only that service adds, renames, moves or removes items there")

// writeRefusal turns the drive's refusal of a move, rename or trash into
// what the script sees (rule 5). Never the drive's own words where they
// may name something inside: a hold, a seal, a managed file or a protected
// database on an item below, which the identity may see and the person
// not. Each kind keeps its one sentence.
func (h *scriptHost) writeRefusal(err error, name string) *scriptexec.HostError {
	var de *Error
	errors.As(err, &de)
	sealed := errors.Is(err, ErrSealed) // its own code since main's seal work, a kind of forbidden
	protected := de != nil && de.Extra != nil && de.Extra["protected"] == true
	switch {
	case errors.Is(err, ErrNotFound):
		return errOutside
	case errors.Is(err, ErrConflict):
		return hostErr(scriptexec.CodeConflict, "the name "+name+" is taken there")
	case errors.Is(err, ErrNotEmpty):
		return errNotEmptyRefusal
	case errors.Is(err, ErrHeld):
		return hostErr(scriptexec.CodeConflict, "it, or something in it, is on legal hold")
	case errors.Is(err, ErrManagedTree):
		return errManagedTreeRefusal
	case errors.Is(err, ErrManaged):
		return hostErr(scriptexec.CodeConflict, "it, or something in it, is managed by an automation")
	case protected:
		return hostErr(scriptexec.CodeConflict, "it, or something in it, is a protected database")
	case sealed:
		return hostErr(scriptexec.CodeConflict, "it, a folder it is in, or a folder in it is sealed")
	case errors.Is(err, ErrGeneratedTransfer):
		return hostErr(scriptexec.CodeForbidden, "generated items can't be changed")
	case errors.Is(err, ErrQuota):
		return hostErr(scriptexec.CodeQuota, "there isn't room for it there")
	case errors.Is(err, ErrPaused):
		return hostErr(scriptexec.CodeForbidden, "this script's changes are paused")
	case errors.Is(err, ErrForbidden):
		return hostErr(scriptexec.CodeForbidden, "the drive refused this change")
	}
	// The drive's checks of the request itself (a folder into itself, a
	// name) are about what the script passed; anything else is logged.
	return h.fail(err)
}

// ---- move (spec S-22) ----

// moveCheck is everything a move checks before it is made, shared by the
// real call and its preview. item or dest may be a planned folder in a
// preview (pItem, pDest); base is the real folder a planned destination
// is made in.
type moveCheck struct {
	item, dest   *Node
	pItem, pDest *PlanItem
	rel, drel    []string
	name         string
	destKey      string
	destName     string
}

func (h *scriptHost) checkMove(ctx context.Context, e *OpEnv) (*moveCheck, *scriptexec.HostError) {
	const right = "drive.move"
	m := &moveCheck{}
	pItem, isPlanItem, herr := h.placeholderArg(e.Args, 0)
	if herr != nil {
		return nil, herr
	}
	pDest, isPlanDest, herr := h.placeholderArg(e.Args, 1)
	if herr != nil {
		return nil, herr
	}
	var itemID, destID uuid.UUID
	if !isPlanItem {
		if itemID, herr = argID(e.Args, 0, "id"); herr != nil {
			return nil, herr
		}
	}
	if !isPlanDest {
		if destID, herr = argID(e.Args, 1, "folder"); herr != nil {
			return nil, herr
		}
	}
	// 1. Inside the binding and the right's scope, both ends.
	if isPlanItem {
		m.pItem, m.rel, m.name = pItem, slices.Clone(pItem.path), pItem.name
		if !h.inScope(right, m.rel) {
			return nil, errOutside
		}
	} else {
		rel, under, err := h.rel(ctx, itemID)
		if err != nil {
			return nil, h.fail(err)
		}
		if !under || !h.inScope(right, rel) {
			return nil, errOutside
		}
		m.rel = rel
	}
	if isPlanDest {
		if pDest.kind != "folder" {
			return nil, hostErr(scriptexec.CodeInvalid, "the destination is not a folder")
		}
		m.pDest, m.drel, m.destKey, m.destName = pDest, slices.Clone(pDest.path), *pDest.Result, pDest.name
		if !h.inScope(right, m.drel) {
			return nil, errOutside
		}
	} else {
		drel, under, err := h.rel(ctx, destID)
		if err != nil {
			return nil, h.fail(err)
		}
		if !under || !h.inScope(right, drel) {
			return nil, errOutside
		}
		m.drel = drel
	}
	// 2. The person sees both ends (each checked, then refused together).
	seeItem, seeDest := true, true
	if !isPlanItem {
		ok, err := h.usable(ctx, itemID)
		if err != nil {
			return nil, h.fail(err)
		}
		seeItem = ok
	}
	if !isPlanDest {
		ok, err := h.usable(ctx, destID)
		if err != nil {
			return nil, h.fail(err)
		}
		seeDest = ok
	}
	if !seeItem || !seeDest {
		return nil, errOutside
	}
	// 3. The identity reaches both.
	if !isPlanItem {
		n, err := h.s.loadNode(ctx, h.s.DB, h.as, itemID, false)
		if errors.Is(err, ErrNotFound) {
			return nil, errOutside
		}
		if err != nil {
			return nil, h.fail(err)
		}
		m.item, m.name = n, n.Name
	}
	if !isPlanDest {
		d, err := h.s.loadNode(ctx, h.s.DB, h.as, destID, false)
		if errors.Is(err, ErrNotFound) {
			return nil, errOutside
		}
		if err != nil {
			return nil, h.fail(err)
		}
		if d.Kind != "folder" {
			return nil, hostErr(scriptexec.CodeInvalid, "the destination is not a folder")
		}
		m.dest, m.destKey, m.destName = d, d.ID.String(), d.Name
	}
	if !isPlanItem && len(m.rel) == 0 {
		return nil, errBoundFolder("move")
	}
	// Where it lands must be in scope too.
	if !h.inScope(right, append(slices.Clone(m.drel), m.name)) {
		return nil, hostErr(scriptexec.CodeForbidden, "this script may not move "+m.name+" there")
	}
	// And it brings nothing under a right it wasn't under (review A).
	destReal := destID
	if isPlanDest {
		destReal = pDest.realBase
	}
	var itemNode *uuid.UUID
	if !isPlanItem {
		itemNode = &itemID
	}
	if herr := h.entersScope(ctx, m.name, m.rel, append(slices.Clone(m.drel), m.name), itemNode, &destReal); herr != nil {
		return nil, herr
	}
	// 4. The person could move it there themselves: Write on the item and
	// Upload on the destination (a planned folder: its nearest real one).
	itemReal := itemID
	if isPlanItem {
		itemReal = pItem.realBase
	}
	okItem, err := h.callerCould(ctx, itemReal, func(c Can) bool { return c.Write }, m.rel, m.drel)
	if err != nil {
		return nil, h.fail(err)
	}
	okDest, err := h.callerCould(ctx, destReal, func(c Can) bool { return c.Upload }, m.rel, m.drel)
	if err != nil {
		return nil, h.fail(err)
	}
	if !okItem || !okDest {
		return nil, errNotHere("move that there")
	}
	// The drive's own move, rehearsed as the person (both ends real).
	if m.item != nil && m.dest != nil {
		in := UpdateIn{ParentID: &m.dest.ID}
		if herr := h.personMay(ctx, "move that there", m.name, func(a Actor) error { return h.s.rehearseUpdate(ctx, a, m.item.ID, in) }, m.rel, m.drel); herr != nil {
			return nil, herr
		}
	}
	return m, nil
}

func opNodesMove(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	m, herr := h.checkMove(ctx, e)
	if herr != nil {
		return nil, herr
	}
	n, err := h.s.Update(ctx, h.as, m.item.ID, UpdateIn{ParentID: &m.dest.ID})
	if err != nil {
		return nil, h.writeRefusal(err, m.name)
	}
	return []any{scriptNode(n, append(slices.Clone(m.drel), n.Name))}, nil
}

// planNodesMove: the real call's checks, then the name check the drive
// would make at the destination (any item holding the name, seen or not,
// and anything this preview plans there), then one planned move.
func planNodesMove(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	m, herr := h.checkMove(ctx, e)
	if herr != nil {
		return nil, herr
	}
	if herr := h.planNameFree(ctx, m.dest, m.destKey, m.name, m.item); herr != nil {
		return nil, herr
	}
	// Everything but the act: the drive's move as the identity, rehearsed
	// (a hold, a seal, a generated item, a cycle refuse here as they would).
	if m.item != nil && m.dest != nil {
		in := UpdateIn{ParentID: &m.dest.ID}
		if herr := h.identityMay(func(a Actor) error { return h.s.rehearseUpdate(ctx, a, m.item.ID, in) }, m.name); herr != nil {
			return nil, herr
		}
	}
	var node map[string]any
	if m.item != nil {
		node = scriptNode(m.item, append(slices.Clone(m.drel), m.name))
		node["parent_id"] = m.destKey
	} else {
		node = plannedNode(m.pItem)
	}
	e.Plan(PlanItem{Summary: "Move “" + m.name + "” to “" + m.destName + "”",
		Target: PlanTarget{ID: m.destKey, Name: m.destName, Path: strings.Join(m.drel, "/")}}, "")
	return []any{node}, nil
}

// planNameFree is the drive's name check, for a preview: the name is
// taken in a real folder by any live item but self (seen by the person or
// not: the one outcome the real write gives), or by something this
// preview plans there.
func (h *scriptHost) planNameFree(ctx context.Context, real *Node, key, name string, self *Node) *scriptexec.HostError {
	if real != nil {
		var selfID uuid.UUID
		if self != nil {
			selfID = self.ID
		}
		var taken bool
		if err := h.s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE parent_id = $1 AND lower(name) = lower($2) AND trashed_at IS NULL AND id <> $3)`,
			real.ID, name, selfID).Scan(&taken); err != nil {
			return h.fail(err)
		}
		if taken {
			return hostErr(scriptexec.CodeConflict, "the name "+name+" is taken there")
		}
	}
	if pc := h.plannedChild(key, name); pc != nil {
		return hostErr(scriptexec.CodeConflict, "the name "+name+" is taken there")
	}
	return nil
}

// MaxScopeCheck: the items a rename or move may carry and still be checked
// item by item (entersScope); a larger one is refused. A variable only so
// a test can lower it.
var MaxScopeCheck = 2000

// entersScope refuses a rename or a move that would bring the item, or
// anything in it, under one of the script's rights it isn't under now
// (review A, scope stability): a right's paths are matched at each call,
// so renaming Docs to Inbox, or moving it into Inbox, would otherwise hand
// "binding:*/Inbox/*" rights (say drive.trash) everything in it. For a
// move, a fixed item's right (node:<id>) counts too: the destination under
// that item, the item not.
func (h *scriptHost) entersScope(ctx context.Context, name string, oldRel, newRel []string, item, dest *uuid.UUID) *scriptexec.HostError {
	// What actually matches (review 2, Medium 3): a "**" glob "could" match
	// under any path, so the check above it is blind to it. The item and
	// every item in it are matched by path before and after; none may come
	// under a right it isn't under now. A subtree too large to check is
	// refused, never skipped.
	// A db.run right acts on databases only (review 2, Medium 5): for it,
	// only databases are matched (a planned item counts as one).
	type sub struct {
		path []string
		db   bool
	}
	subs := []sub{{nil, true}}
	if item != nil {
		subs = nil
		rows, err := h.s.DB.Query(ctx, `WITH RECURSIVE t(id, path, n) AS (
			SELECT id, ARRAY[]::text[], 0 FROM nodes WHERE id = $1
			UNION ALL SELECT c.id, t.path || c.name, t.n + 1 FROM nodes c JOIN t ON c.parent_id = t.id WHERE c.trashed_at IS NULL)
			SELECT path, EXISTS (SELECT 1 FROM databases d WHERE d.node_id = t.id) FROM t ORDER BY n LIMIT $2`, *item, MaxScopeCheck+2)
		if err != nil {
			return h.fail(err)
		}
		for rows.Next() {
			var x sub
			if err := rows.Scan(&x.path, &x.db); err != nil {
				rows.Close()
				return h.fail(err)
			}
			subs = append(subs, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return h.fail(err)
		}
		if len(subs) > MaxScopeCheck {
			return hostErr(scriptexec.CodeForbidden, name+" holds too many items to check what this script's rights would cover after it")
		}
	}
	for _, g := range h.grants {
		glob, ok := strings.CutPrefix(g.Scope, "binding:")
		if !ok {
			continue
		}
		for _, sub := range subs {
			if g.Name == "db.run" && !sub.db {
				continue
			}
			before, after := append(slices.Clone(oldRel), sub.path...), append(slices.Clone(newRel), sub.path...)
			if scriptdecl.MatchGlob(glob, after) && !scriptdecl.MatchGlob(glob, before) {
				return hostErr(scriptexec.CodeForbidden, "that would bring "+name+" or something in it under this script's "+g.Name+" right ("+glob+"), which it isn't under now")
			}
		}
	}
	for _, g := range h.grants {
		if glob, ok := strings.CutPrefix(g.Scope, "binding:"); ok {
			if g.Name == "db.run" {
				// Databases only, matched above; one a person places at
				// that path later is covered, and the screens say so
				// (DBLaterNote).
				continue
			}
			if scriptdecl.CouldMatchUnder(glob, newRel) && !scriptdecl.CouldMatchUnder(glob, oldRel) {
				return hostErr(scriptexec.CodeForbidden, "that would bring "+name+" under this script's "+g.Name+" right ("+glob+"), which it isn't under now")
			}
			continue
		}
		fixed, ok := strings.CutPrefix(g.Scope, "node:")
		if !ok || dest == nil {
			continue
		}
		var into, already bool
		if err := h.s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id::text = $1 AND descendant_id = $2),
			$3::uuid IS NOT NULL AND EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id::text = $1 AND descendant_id = $3)`, fixed, *dest, item).Scan(&into, &already); err != nil {
			return h.fail(err)
		}
		if into && !already {
			return hostErr(scriptexec.CodeForbidden, "that would bring "+name+" under this script's "+g.Name+" right on a fixed item, which it isn't under now")
		}
	}
	return nil
}

// ---- rename ----

type renameCheck struct {
	item  *Node
	pItem *PlanItem
	rel   []string
	name  string
}

func (h *scriptHost) checkRename(ctx context.Context, e *OpEnv) (*renameCheck, *scriptexec.HostError) {
	const right = "drive.rename"
	raw, herr := argString(e.Args, 1, "name", 1000)
	if herr != nil {
		return nil, herr
	}
	name, err := ValidateName(raw)
	if err != nil || name != raw {
		return nil, hostErr(scriptexec.CodeInvalid, "“"+cutString(raw, 100)+"” is not a valid name")
	}
	r := &renameCheck{name: name}
	if it, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		r.pItem, r.rel = it, slices.Clone(it.path)
		if !h.inScope(right, r.rel) {
			return nil, errOutside
		}
		if !h.inScope(right, append(slices.Clone(r.rel[:len(r.rel)-1]), name)) {
			return nil, hostErr(scriptexec.CodeForbidden, "this script may not give it that name")
		}
		if herr := h.entersScope(ctx, name, r.rel, append(slices.Clone(r.rel[:len(r.rel)-1]), name), nil, nil); herr != nil {
			return nil, herr
		}
		if ok, err := h.callerCould(ctx, it.realBase, func(c Can) bool { return c.Write }, r.rel); err != nil {
			return nil, h.fail(err)
		} else if !ok {
			return nil, errNotHere("rename that")
		}
		return r, nil
	}
	id, herr := argID(e.Args, 0, "id")
	if herr != nil {
		return nil, herr
	}
	n, rel, herr := h.writeItem(ctx, id, right)
	if herr != nil {
		return nil, herr
	}
	if len(rel) == 0 {
		return nil, errBoundFolder("rename")
	}
	r.item, r.rel = n, rel
	if !h.inScope(right, append(slices.Clone(rel[:len(rel)-1]), name)) {
		return nil, hostErr(scriptexec.CodeForbidden, "this script may not give it that name")
	}
	if herr := h.entersScope(ctx, name, rel, append(slices.Clone(rel[:len(rel)-1]), name), &id, nil); herr != nil {
		return nil, herr
	}
	if ok, err := h.callerCould(ctx, id, func(c Can) bool { return c.Write }, rel); err != nil {
		return nil, h.fail(err)
	} else if !ok {
		return nil, errNotHere("rename that")
	}
	if herr := h.personMay(ctx, "rename that", name, func(a Actor) error { return h.s.rehearseUpdate(ctx, a, id, UpdateIn{Name: &name}) }, rel); herr != nil {
		return nil, herr
	}
	return r, nil
}

func opNodesRename(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	r, herr := h.checkRename(ctx, e)
	if herr != nil {
		return nil, herr
	}
	n, err := h.s.Update(ctx, h.as, r.item.ID, UpdateIn{Name: &r.name})
	if err != nil {
		return nil, h.writeRefusal(err, r.name)
	}
	return []any{scriptNode(n, append(slices.Clone(r.rel[:len(r.rel)-1]), n.Name))}, nil
}

func planNodesRename(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	r, herr := h.checkRename(ctx, e)
	if herr != nil {
		return nil, herr
	}
	crel := append(slices.Clone(r.rel[:len(r.rel)-1]), r.name)
	if r.item == nil {
		// A planned item: its planned siblings hold names too.
		if pc := h.plannedChild(r.pItem.parent, r.name); pc != nil && pc != r.pItem {
			return nil, hostErr(scriptexec.CodeConflict, "the name "+r.name+" is taken there")
		}
		e.Plan(PlanItem{Summary: "Rename “" + r.pItem.name + "” to “" + r.name + "”",
			Target: PlanTarget{ID: *r.pItem.Result, Name: r.pItem.name, Path: strings.Join(r.rel, "/")}}, "")
		node := plannedNode(r.pItem)
		node["name"], node["path"] = r.name, strings.Join(crel, "/")
		return []any{node}, nil
	}
	if !strings.EqualFold(r.name, r.item.Name) {
		parent, err := h.s.loadNode(ctx, h.s.DB, h.as, *r.item.ParentID, false)
		if err != nil {
			return nil, h.fail(err)
		}
		if herr := h.planNameFree(ctx, parent, parent.ID.String(), r.name, r.item); herr != nil {
			return nil, herr
		}
	}
	if herr := h.identityMay(func(a Actor) error { return h.s.rehearseUpdate(ctx, a, r.item.ID, UpdateIn{Name: &r.name}) }, r.name); herr != nil {
		return nil, herr
	}
	e.Plan(PlanItem{Summary: "Rename “" + r.item.Name + "” to “" + r.name + "”",
		Target: PlanTarget{ID: r.item.ID.String(), Name: r.item.Name, Path: strings.Join(r.rel, "/")}}, "")
	return []any{scriptNode(r.item, crel)}, nil
}

// ---- trash (spec S-22: the drive's normal, recoverable trash) ----

func (h *scriptHost) checkTrash(ctx context.Context, e *OpEnv) (*Node, *PlanItem, []string, *scriptexec.HostError) {
	const right = "drive.trash"
	if it, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, nil, nil, herr
		}
		if !h.inScope(right, it.path) {
			return nil, nil, nil, errOutside
		}
		if ok, err := h.callerCould(ctx, it.realBase, func(c Can) bool { return c.Delete }, it.path); err != nil {
			return nil, nil, nil, h.fail(err)
		} else if !ok {
			return nil, nil, nil, errNotHere("move that to the trash")
		}
		return nil, it, it.path, nil
	}
	id, herr := argID(e.Args, 0, "id")
	if herr != nil {
		return nil, nil, nil, herr
	}
	n, rel, herr := h.writeItem(ctx, id, right)
	if herr != nil {
		return nil, nil, nil, herr
	}
	if len(rel) == 0 {
		return nil, nil, nil, errBoundFolder("move to the trash")
	}
	if ok, err := h.callerCould(ctx, id, func(c Can) bool { return c.Delete }, rel); err != nil {
		return nil, nil, nil, h.fail(err)
	} else if !ok {
		return nil, nil, nil, errNotHere("move that to the trash")
	}
	if herr := h.personMay(ctx, "move that to the trash", n.Name, func(a Actor) error { return h.s.rehearseTrash(ctx, a, id) }, rel); herr != nil {
		return nil, nil, nil, herr
	}
	return n, nil, rel, nil
}

// trashOpts: drive.nodes.trash(id, { if_empty = true }) (external review
// 2026-11, finding E).
type trashOpts struct {
	IfEmpty bool `json:"if_empty"`
}

func trashOptions(e *OpEnv) (trashOpts, *scriptexec.HostError) {
	var o trashOpts
	if len(e.Args) > 1 && string(e.Args[1]) != "null" {
		dec := json.NewDecoder(bytes.NewReader(e.Args[1]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&o); err != nil {
			return o, hostErr(scriptexec.CodeInvalid, "drive.nodes.trash takes { if_empty = true|false }")
		}
	}
	return o, nil
}

// errNotEmptyRefusal is the one refusal of a trash asked only for an empty
// folder, whatever it held: a child the person or the script can't see,
// one they can, or one that arrived after they looked.
var errNotEmptyRefusal = hostErr(scriptexec.CodeConflict, "it isn't empty, so it stays where it is")

func opNodesTrash(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	o, herr := trashOptions(e)
	if herr != nil {
		return nil, herr
	}
	n, _, _, herr := h.checkTrash(ctx, e)
	if herr != nil {
		return nil, herr
	}
	// A folder goes with everything in it, including items the person can't
	// see, exactly as when they trash it themselves (spec S-22). With
	// if_empty, only if it holds nothing at all, counted by the drive in
	// the trash's own transaction (finding E).
	trash := h.s.Trash
	if o.IfEmpty {
		trash = h.s.TrashIfEmpty
	}
	if err := trash(ctx, h.as, n.ID); err != nil {
		return nil, h.writeRefusal(err, n.Name)
	}
	return []any{map[string]any{"id": n.ID, "trashed": true}}, nil
}

func planNodesTrash(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	o, herr := trashOptions(e)
	if herr != nil {
		return nil, herr
	}
	n, it, rel, herr := h.checkTrash(ctx, e)
	if herr != nil {
		return nil, herr
	}
	id, name := "", ""
	if n != nil {
		id, name = n.ID.String(), n.Name
		if herr := h.identityMay(func(a Actor) error { return h.s.rehearseTrash(ctx, a, n.ID) }, n.Name); herr != nil {
			return nil, herr
		}
		// The preview refuses as the run would (finding E): the same count.
		if o.IfEmpty {
			var full bool
			if err := h.s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE parent_id = $1 AND trashed_at IS NULL)`, n.ID).Scan(&full); err != nil {
				return nil, h.fail(err)
			}
			if full {
				return nil, errNotEmptyRefusal
			}
		}
	} else {
		id, name = *it.Result, it.name
	}
	e.Plan(PlanItem{Summary: "Move “" + name + "” to the trash", Target: PlanTarget{ID: id, Name: name, Path: strings.Join(rel, "/")}}, "")
	return []any{map[string]any{"id": id, "trashed": true, "planned": true}}, nil
}
