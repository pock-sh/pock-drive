package core

// Workstream F1: drive.tags.list, add, remove and suggest (spec §7.3,
// S-25). Reads intersect what the person running it can read; writes
// follow the rule in scripts_ops_f1.go, plus the tag rules: the person's
// (unless drive.write_beyond_caller) and the identity's (ApplyTags).

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.tags.list", opTagsList, nil)
	registerOp("drive.tags.add", opTagsWrite(true), planTags(true))
	registerOp("drive.tags.remove", opTagsWrite(false), planTags(false))
	registerOp("drive.tags.suggest", opTagsSuggest, nil)
}

// errPlannedNoContent: reads of content refuse a planned item.
var errPlannedNoContent = hostErr(scriptexec.CodeInvalid, "a planned item has no content yet")

// asReader is the actor a read that the drive answers from many items
// (suggestions, search) runs as: the person running it, so the answer is
// at most what they could get themselves (spec S-25); the identity in a
// run with no person, or where the script may read beyond them at rel.
func (h *scriptHost) asReader(rel []string) Actor {
	if h.person() && (rel == nil || !h.inScope(scriptdecl.ReadBeyondCaller, rel)) {
		return h.caller
	}
	return h.as
}

// opTagsList: an item's effective tags, as both the identity and (in a
// run with a person, unless the script reads beyond them) the person read
// them; where an inherited one comes from is not given (only that it is).
func opTagsList(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	if _, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		return []any{map[string]any{"tags": []any{}}}, nil
	}
	id, herr := argID(e.Args, 0, "id")
	if herr != nil {
		return nil, herr
	}
	_, rel, herr := h.target(ctx, id, "drive.read")
	if herr != nil {
		return nil, herr
	}
	tags, err := h.s.Tags(ctx, h.as, id)
	if err != nil {
		return nil, h.fail(err)
	}
	var keep map[string]bool
	if h.person() && !h.inScope(scriptdecl.ReadBeyondCaller, rel) {
		mine, err := h.s.Tags(ctx, h.caller, id)
		if err != nil {
			return nil, h.fail(err)
		}
		keep = map[string]bool{}
		for _, t := range mine {
			keep[t.Tag] = true
		}
	}
	out := []any{}
	for _, t := range tags {
		if keep != nil && !keep[t.Tag] {
			continue
		}
		out = append(out, map[string]any{"tag": t.Tag, "name": t.Name, "value": t.Value, "inherited": t.InheritedFrom != nil})
	}
	return []any{map[string]any{"tags": out}}, nil
}

// tagCheck is what a tag write checked: the real items and the planned
// ones, by position, and the parsed tags.
type tagCheck struct {
	real    []*Node
	planned []*PlanItem
	ops     tagOps
	tags    []string
}

const maxScriptTagIDs = 100

func (h *scriptHost) checkTags(ctx context.Context, e *OpEnv, add bool) (*tagCheck, *scriptexec.HostError) {
	const right = "tags.write"
	var raw []string
	if len(e.Args) < 1 || json.Unmarshal(e.Args[0], &raw) != nil || len(raw) == 0 || len(raw) > maxScriptTagIDs {
		return nil, hostErr(scriptexec.CodeInvalid, "ids must be a list of 1 to 100 item ids")
	}
	c := &tagCheck{}
	_ = json.Unmarshal(e.Args[1], &c.tags) // the qualifier has read it
	in := TagsIn{Remove: c.tags}
	if add {
		in = TagsIn{Add: c.tags}
	}
	ops, err := parseTagsIn(in)
	if err != nil {
		return nil, h.fail(err) // about the tags the script passed
	}
	c.ops = ops
	var rels [][]string
	seen := map[string]bool{}
	for i := range raw {
		if seen[raw[i]] {
			continue
		}
		seen[raw[i]] = true
		args := []json.RawMessage{mustJSON(raw[i])}
		if it, ok, herr := h.placeholderArg(args, 0); ok {
			if herr != nil {
				return nil, herr
			}
			if !h.inScope(right, it.path) {
				return nil, errOutside
			}
			c.planned = append(c.planned, it)
			rels = append(rels, it.path)
			continue
		}
		id, herr := argID(args, 0, "id")
		if herr != nil {
			return nil, herr
		}
		n, rel, herr := h.writeItem(ctx, id, right)
		if herr != nil {
			return nil, herr
		}
		c.real = append(c.real, n)
		rels = append(rels, rel)
	}
	// The person could tag each themselves (Write on it; a planned folder:
	// its nearest real one) and may write these tags (the tag rules).
	for i, n := range c.real {
		if ok, err := h.callerCould(ctx, n.ID, func(c Can) bool { return c.Write }, rels[i]); err != nil {
			return nil, h.fail(err)
		} else if !ok {
			return nil, errNotHere("tag that")
		}
	}
	for i, it := range c.planned {
		if ok, err := h.callerCould(ctx, it.realBase, func(c Can) bool { return c.Write }, rels[len(c.real)+i]); err != nil {
			return nil, h.fail(err)
		} else if !ok {
			return nil, errNotHere("tag that")
		}
	}
	beyond := len(rels) > 0
	for _, r := range rels {
		beyond = beyond && h.inScope(scriptdecl.WriteBeyondCaller, r)
	}
	if h.person() && !beyond {
		if err := h.s.tagWriteAllowed(ctx, h.s.DB, h.caller, ops.names()); err != nil {
			return nil, errNotHere("write those tags")
		}
	}
	if err := h.s.tagWriteAllowed(ctx, h.s.DB, h.as, ops.names()); err != nil {
		return nil, hostErr(scriptexec.CodeForbidden, "this script may not write those tags")
	}
	// The drive's own tag write, rehearsed as the person on the real items
	// (every check ApplyTags makes for them: each item, the tag rules).
	if len(c.real) > 0 {
		ids := make([]uuid.UUID, len(c.real))
		for i, n := range c.real {
			ids[i] = n.ID
		}
		if herr := h.personMay(ctx, "tag that", "", func(a Actor) error { return h.s.rehearseApplyTags(ctx, a, ids, in) }, rels...); herr != nil {
			return nil, herr
		}
	}
	// A new tag that looks like one in use is refused, with the ones in use
	// that the reader can see (the person's, else the identity's), never
	// with tags on items hidden from them.
	if add {
		hints, err := h.s.boundedHints(ctx, h.asReader(nil), ops.add, true)
		if err != nil {
			return nil, h.fail(err)
		}
		if len(hints) > 0 {
			return nil, hostErr(scriptexec.CodeConflict, "“"+hints[0].Tag+"” looks like “"+strings.Join(hints[0].DidYouMean, "”, “")+
				"”, which is already in use; use that")
		}
	}
	return c, nil
}

// ownTags is each item's own tags, as one comparable string.
func (h *scriptHost) ownTags(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	rows, err := h.s.DB.Query(ctx, `SELECT node_id, string_agg(name || '=' || value_key, ',' ORDER BY name, value_key)
		FROM tags WHERE node_id = ANY($1) GROUP BY node_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var s string
		if err := rows.Scan(&id, &s); err != nil {
			return nil, err
		}
		out[id] = s
	}
	return out, rows.Err()
}

func opTagsWrite(add bool) OpFunc {
	return func(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
		h := e.H
		c, herr := h.checkTags(ctx, e, add)
		if herr != nil {
			return nil, herr
		}
		ids := make([]uuid.UUID, len(c.real))
		for i, n := range c.real {
			ids[i] = n.ID
		}
		before, err := h.ownTags(ctx, ids)
		if err != nil {
			return nil, h.fail(err)
		}
		in := TagsIn{Remove: c.tags}
		if add {
			in = TagsIn{Add: c.tags}
		}
		if _, _, err := h.s.ApplyTags(ctx, h.as, ids, in); err != nil {
			return nil, h.writeRefusal(err, "")
		}
		after, err := h.ownTags(ctx, ids)
		if err != nil {
			return nil, h.fail(err)
		}
		changed := 0
		for _, id := range ids {
			if before[id] != after[id] {
				changed++
			}
		}
		return []any{map[string]any{"changed": changed}}, nil
	}
}

func planTags(add bool) PlanFunc {
	verb, prep := "Remove", "from"
	if add {
		verb, prep = "Add", "to"
	}
	return func(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
		h := e.H
		c, herr := h.checkTags(ctx, e, add)
		if herr != nil {
			return nil, herr
		}
		what := "the tag " + scriptapi.Quoted(c.tags)
		if len(c.tags) > 1 {
			what = "the tags " + scriptapi.Quoted(c.tags)
		}
		if len(c.real) > 0 {
			ids := make([]uuid.UUID, len(c.real))
			for i, n := range c.real {
				ids[i] = n.ID
			}
			in := TagsIn{Remove: c.tags}
			if add {
				in = TagsIn{Add: c.tags}
			}
			if herr := h.identityMay(func(a Actor) error { return h.s.rehearseApplyTags(ctx, a, ids, in) }, ""); herr != nil {
				return nil, herr
			}
		}
		for _, n := range c.real {
			rel, _, _ := h.rel(ctx, n.ID)
			e.Plan(PlanItem{Summary: verb + " " + what + " " + prep + " “" + n.Name + "”",
				Target: PlanTarget{ID: n.ID.String(), Name: n.Name, Path: strings.Join(rel, "/")}}, "")
		}
		for _, it := range c.planned {
			e.Plan(PlanItem{Summary: verb + " " + what + " " + prep + " “" + it.name + "”",
				Target: PlanTarget{ID: *it.Result, Name: it.name, Path: strings.Join(it.path, "/")}}, "")
		}
		return []any{map[string]any{"changed": len(c.real) + len(c.planned), "planned": true}}, nil
	}
}

// opTagsSuggest: SuggestTags as the person running it (spec S-25), after
// the item check: its evidence (similar files, siblings) and the names it
// leaves out (those they may not write) are then theirs, so no count can
// carry an item hidden from them.
func opTagsSuggest(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	if _, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		return nil, errPlannedNoContent
	}
	id, herr := argID(e.Args, 0, "id")
	if herr != nil {
		return nil, herr
	}
	_, rel, herr := h.target(ctx, id, "drive.read")
	if herr != nil {
		return nil, herr
	}
	sugg, err := h.s.SuggestTags(ctx, h.asReader(rel), id)
	if err != nil {
		return nil, h.fail(err)
	}
	out := []any{}
	for _, s := range sugg {
		out = append(out, map[string]any{"tag": s.Tag, "support": s.Support, "of": s.Of})
	}
	return []any{out}, nil
}
