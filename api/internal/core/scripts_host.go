package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// scriptHost answers one run's host calls. Every call is checked, in this
// order: the stop switch and the script's approval (an admin's stop or
// revoke takes effect at the next call), the right the method needs among
// the rights approved for this version, the right's scope (the bound
// folder, or a path under it), and then the drive's own access check as
// the script's identity, which holds one grant: on the bound folder. The
// worker never sees the drive; it sees what these calls return.
//
// What a call returns follows the caller rule (docs/scripts.md, "What the
// person who clicked sees"): a script never learns, in a click run, an
// item the person who clicked could not see themselves. Reads (node,
// children, find, db.describe) answer only for items both the script's
// identity and the person who clicked may read, and whose folders between
// the bound folder and the item the person may read too (so a path never
// names a folder hidden from them). Writes still act as the identity
// within the approved scope; what they return about an item hidden from
// the person is cut to its id. Only an approved drive.read_beyond_caller
// lifts this, and then the run's result is shown to admins only.
type scriptHost struct {
	s       *Service
	run     uuid.UUID
	script  uuid.UUID
	version uuid.UUID
	anchor  uuid.UUID
	// binding: the run's own binding; it reaches only through it (ownReach).
	binding uuid.UUID
	grants  []scriptdecl.Right
	decl    *scriptdecl.Declaration
	as      Actor // the script's identity
	// caller: the person the run is for (who clicked, or who started its
	// chain); no User in a run with no person (a hook, a schedule): then
	// the caller rule has no one to follow and the identity acts alone.
	caller Actor
	seq    int
	// cost: the run's host-call units spent (spec S-33); writes: its
	// writes in a preview (counted in memory, spec S-15).
	cost, writes int
	// qualRight, qual: the current call's only-list values (allows).
	qualRight string
	qual      []string
	// preview: plan writes, make none (spec S-19); plan: what it would do.
	preview bool
	plan    *planState
	// tainted: what this run knows may include what its person can't see
	// (scripts_taint.go).
	tainted bool
	// bornTainted: tainted from its start (it reads beyond the person, or a
	// tainted run called it), not by what a call told it: only such a run
	// reads what a withheld target returns (review 2, High 1).
	bornTainted bool
	// lineage: this run's ancestry, itself last (scripts_lineage.go); a
	// call's run carries it on.
	lineage Lineage
	// hopWrites: writes this run made, against scriptapi.HopWrites (mu).
	hopWrites int
	// calls: drive.actions.call calls this run made, against
	// scriptapi.MaxCallsPerRun (mu).
	calls int
	// chain: the chain row this run counts against (nil in a preview);
	// depth: its depth in it. limited: the chain limit that stopped it.
	chain   *uuid.UUID
	depth   int
	limited string
	// created: what this run made, by kind (only these may be revealed);
	// callCreated: those of the current call (its record).
	// revealed: what the run asked to show the person (reveal).
	created     map[uuid.UUID]string
	callCreated []uuid.UUID
	revealed    []uuid.UUID
	// stop cancels the run. writing: a writing call is under way; gone:
	// the request went away (requestGone), so the run stops once no write
	// is under way.
	stop    context.CancelFunc
	mu      sync.Mutex
	writing bool
	gone    bool
}

// requestGone stops the run unless a write is under way; that write
// stops it when it returns (endWrite).
func (h *scriptHost) requestGone() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gone = true
	if !h.writing && h.stop != nil {
		h.stop()
	}
}

// beginWrite marks a write under way, unless the request is gone.
func (h *scriptHost) beginWrite() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.gone {
		return false
	}
	h.writing = true
	return true
}

func (h *scriptHost) endWrite() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.writing = false
	if h.gone && h.stop != nil {
		h.stop()
	}
}

// recordWrite keeps a writing call on its run's record (review M3, second
// review L-b): before it, as "started" (intent), then, once it returns,
// with its outcome in place of that entry. Whatever the run does next, or
// if its server stops mid-write, what it changed stays attributed to the
// run and so to the person who clicked (caller_id); a "started" entry
// left behind is a write whose outcome is unknown. Recorded even when the
// request is gone. Fail closed: if either record can't be made, the run
// is stopped (h.stop, so the script can't catch its way past it), and a
// write whose intent wasn't recorded is not made.
// maxWriteTargets bounds the ids one write's record keeps.
const maxWriteTargets = 50

func (h *scriptHost) recordWrite(ctx context.Context, method string, args []json.RawMessage, out []any, herr *scriptexec.HostError, intent bool) *scriptexec.HostError {
	w := ScriptWrite{Seq: h.seq, Method: method, Outcome: "ok", At: time.Now().UTC()}
	if intent {
		w.Outcome = "started"
	}
	if len(args) > 0 {
		var s string
		var many []string
		if json.Unmarshal(args[0], &s) == nil {
			w.Target = cutString(s, 200)
		} else if json.Unmarshal(args[0], &many) == nil {
			for i, t := range many {
				if i == maxWriteTargets {
					w.Targets = append(w.Targets, fmt.Sprintf("… and %d more", len(many)-i))
					break
				}
				w.Targets = append(w.Targets, cutString(t, 200))
			}
		}
	}
	if method == "drive.nodes.move" && len(args) > 1 {
		var s string
		if json.Unmarshal(args[1], &s) == nil {
			w.Dest = cutString(s, 200)
		}
	}
	if !intent {
		// What the call made, even when it then failed part way (an
		// ensure_path that made two folders before a name was taken).
		w.Created = h.callCreated
	}
	if herr != nil {
		w.Outcome = herr.Code
	} else if len(out) > 0 {
		var n struct {
			ID *uuid.UUID `json:"id"`
		}
		if b, err := json.Marshal(out[0]); err == nil && json.Unmarshal(b, &n) == nil {
			w.Node = n.ID
		}
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var err error
	var tag pgconn.CommandTag
	if intent {
		b, _ := json.Marshal([]ScriptWrite{w})
		tag, err = h.s.DB.Exec(rctx, `UPDATE script_runs SET writes = writes || $2::jsonb WHERE id = $1`, h.run, b)
	} else {
		b, _ := json.Marshal(w)
		tag, err = h.s.DB.Exec(rctx, `UPDATE script_runs SET writes = (
			SELECT jsonb_agg(CASE WHEN (x.w->>'seq')::int = $2 THEN $3::jsonb ELSE x.w END ORDER BY x.i)
			FROM jsonb_array_elements(writes) WITH ORDINALITY AS x(w, i)) WHERE id = $1`, h.run, h.seq, b)
	}
	if err == nil && tag.RowsAffected() != 1 {
		err = fmt.Errorf("script run %s: no row to record a write on", h.run)
	}
	if err != nil {
		h.s.Log.Error("script write record", "run", h.run, "intent", intent, "err", err)
		return h.halt()
	}
	return nil
}

// halt stops the run two ways (third review L): its context is cancelled
// (h.stop), and the answer is CodeStopped, on which the runner ends the
// run whatever the script does with it. Either alone keeps a pcall from
// carrying on; each is tested on its own (TestHaltCancelsTheRun,
// TestServeEndsTheRunOnStopped).
func (h *scriptHost) halt() *scriptexec.HostError {
	if h.stop != nil {
		h.stop()
	}
	return hostErr(scriptexec.CodeStopped, "this run's changes could not be recorded, so it was stopped")
}

// cutString shortens s to at most n bytes on a rune boundary.
func cutString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// live: still allowed to act (stop switch off, this version approved).
func (h *scriptHost) live(ctx context.Context) *scriptexec.HostError {
	st, err := h.s.scriptsState(ctx, h.s.DB)
	if err != nil {
		return h.fail(err)
	}
	if st.Stopped {
		return hostErr(scriptexec.CodeStopped, "an admin has stopped all scripts")
	}
	var ok bool
	if err := h.s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scripts sc JOIN script_bindings sb ON sb.script_id = sc.id
		WHERE sc.id = $1 AND sc.approved_version_id = $2 AND sc.revoked_at IS NULL AND sb.anchor_id = $3 AND sb.state = 'on')`,
		h.script, h.version, h.anchor).Scan(&ok); err != nil {
		return h.fail(err)
	}
	if !ok {
		return hostErr(scriptexec.CodeStopped, "this script's approval or binding was withdrawn")
	}
	return nil
}

// fail turns a drive error into what the script sees; internal errors are
// logged, never shown.
func (h *scriptHost) fail(err error) *scriptexec.HostError {
	var e *Error
	msg := ""
	if errors.As(err, &e) {
		msg = e.Msg
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return hostErr(scriptexec.CodeNotFound, or(msg, "not found (or outside what this script may see)"))
	case errors.Is(err, ErrManagedTree): // its words name the folder as the identity sees it
		return errManagedTreeRefusal
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrPaused), errors.Is(err, ErrHeld), errors.Is(err, ErrManaged):
		return hostErr(scriptexec.CodeForbidden, or(msg, "not allowed"))
	case errors.Is(err, ErrConflict), errors.Is(err, ErrStale), errors.Is(err, ErrOperationReused):
		return hostErr(scriptexec.CodeConflict, or(msg, "conflict"))
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrSQL), errors.Is(err, ErrNotDatabase):
		return hostErr(scriptexec.CodeInvalid, or(msg, "invalid"))
	case errors.Is(err, ErrQuota), errors.Is(err, ErrResultTooLarge), errors.Is(err, ErrDatabaseTooLarge):
		return hostErr(scriptexec.CodeQuota, or(msg, "too large"))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return hostErr(scriptexec.CodeStopped, "the run was stopped")
	}
	h.s.Log.Error("script host call", "run", h.run, "err", err)
	return hostErr(scriptexec.CodeUnavailable, "the drive could not do that just now")
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func argID(a []json.RawMessage, i int, what string) (uuid.UUID, *scriptexec.HostError) {
	var s string
	if i >= len(a) || json.Unmarshal(a[i], &s) != nil {
		return uuid.Nil, hostErr(scriptexec.CodeInvalid, what+" must be an item id")
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, hostErr(scriptexec.CodeInvalid, what+" must be an item id")
	}
	return id, nil
}

func argString(a []json.RawMessage, i int, what string, max int) (string, *scriptexec.HostError) {
	var s string
	if i >= len(a) || json.Unmarshal(a[i], &s) != nil || s == "" || len(s) > max {
		return "", hostErr(scriptexec.CodeInvalid, fmt.Sprintf("%s must be text of 1 to %d bytes", what, max))
	}
	return s, nil
}

// rel is id's path below the bound folder (nil, false when outside it).
func (h *scriptHost) rel(ctx context.Context, id uuid.UUID) ([]string, bool, error) {
	var depth int
	err := h.s.DB.QueryRow(ctx, `SELECT depth FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2`, h.anchor, id).Scan(&depth)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if depth == 0 {
		return []string{}, true, nil
	}
	rows, err := h.s.DB.Query(ctx, `SELECT n.name FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
		WHERE np.descendant_id = $1 AND np.depth < $2 ORDER BY np.depth DESC`, id, depth)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, false, err
		}
		out = append(out, n)
	}
	return out, true, rows.Err()
}

// inScope: rel (a path under the bound folder) is inside a scope of one of
// the granted rights named right (for the call's own right, one whose
// only-list allows the call's values).
func (h *scriptHost) inScope(right string, rel []string) bool {
	for _, g := range h.grants {
		if g.Name != right || right == h.qualRight && !h.allows(g) {
			continue
		}
		if right == "db.run" && !scriptdecl.DBRunScope(g.Scope) {
			continue // no path pattern (an approval from before review 2, Medium 5): no database
		}
		switch {
		case g.Scope == "binding":
			return true
		case strings.HasPrefix(g.Scope, "binding:"):
			if scriptdecl.MatchGlob(strings.TrimPrefix(g.Scope, "binding:"), rel) {
				return true
			}
		}
	}
	return false
}

var errOutside = hostErr(scriptexec.CodeNotFound, "not found (or outside what this script may see)")

// target loads an item the script may reach with right: inside the bound
// folder, in scope, readable by the script's identity and visible to the
// person who clicked (callerSees).
func (h *scriptHost) target(ctx context.Context, id uuid.UUID, right string) (*Node, []string, *scriptexec.HostError) {
	n, rel, herr := h.reach(ctx, id, right)
	if herr != nil {
		return nil, nil, herr
	}
	ok, err := h.callerSees(ctx, id, rel)
	if err != nil {
		return nil, nil, h.fail(err)
	}
	if !ok {
		return nil, nil, errOutside
	}
	return n, rel, nil
}

// reach is target without the caller rule: what the script's identity may
// reach (writes act this way; their answers are cut by callerSees).
func (h *scriptHost) reach(ctx context.Context, id uuid.UUID, right string) (*Node, []string, *scriptexec.HostError) {
	rel, under, err := h.rel(ctx, id)
	if err != nil {
		return nil, nil, h.fail(err)
	}
	if !under || !h.inScope(right, rel) {
		return nil, nil, errOutside
	}
	// Every run reads and writes only through its own binding (review B
	// for runs with no person; review 2, High 2 for clicks too): never
	// through the identity's grant from another binding of the same script,
	// past a restricted folder its own binding doesn't cross.
	if ok, err := h.ownReach(ctx, id); err != nil {
		return nil, nil, h.fail(err)
	} else if !ok {
		return nil, nil, errOutside
	}
	n, err := h.s.loadNode(ctx, h.s.DB, h.as, id, false)
	if err != nil {
		return nil, nil, h.fail(err)
	}
	return n, rel, nil
}

// ownReach: id is within this binding's own reach (hookReach's rule):
// every restricted folder between the bound folder and it, it included, is
// one this binding crosses (recordReach: in the scope of one of its
// rights, and its binder could grant those rights there when they bound
// it). A restricted folder stops the bound folder's grant, so what the
// identity reads past any other comes from another binding of the same
// script (review B, review 2 High 2: every run is confined to its own
// binding).
func (h *scriptHost) ownReach(ctx context.Context, id uuid.UUID) (bool, error) {
	var blocked bool
	err := h.s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths np JOIN nodes x ON x.id = np.ancestor_id
		JOIN node_paths a ON a.descendant_id = np.ancestor_id AND a.ancestor_id = $2 AND a.depth > 0
		WHERE np.descendant_id = $1 AND x.restricted
		AND NOT EXISTS (SELECT 1 FROM script_binding_reach r WHERE r.binding_id = $3 AND r.node_id = x.id))`, id, h.anchor, h.binding).Scan(&blocked)
	return !blocked, err
}

// callerSees: the item at rel (id) is within this binding's own reach, and
// the person who clicked may read it and every folder between the bound
// folder and it, or the script is granted drive.read_beyond_caller at rel.
func (h *scriptHost) callerSees(ctx context.Context, id uuid.UUID, rel []string) (bool, error) {
	// Through this binding only, for every run (review 2, High 2).
	if ok, err := h.ownReach(ctx, id); err != nil || !ok {
		return false, err
	}
	if !h.person() {
		return true, nil
	}
	if ok, err := h.callerReads(ctx, id); ok || err != nil {
		return ok, err
	}
	return h.inScope(scriptdecl.ReadBeyondCaller, rel), nil
}

// callerReads: the person who clicked can read id and every folder between
// the bound folder and it, whatever the script's rights. In a run with no
// person there is no one to follow: the identity's own access is the rule
// (its records are admins' only, R2).
func (h *scriptHost) callerReads(ctx context.Context, id uuid.UUID) (bool, error) {
	if !h.person() {
		return true, nil
	}
	rows, err := h.s.DB.Query(ctx, `SELECT np.ancestor_id FROM node_paths np
		JOIN node_paths a ON a.descendant_id = np.ancestor_id AND a.ancestor_id = $2 AND a.depth > 0
		WHERE np.descendant_id = $1`, id, h.anchor)
	if err != nil {
		return false, err
	}
	path, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return false, err
	}
	if len(path) == 0 {
		path = []uuid.UUID{id} // the bound folder itself (a path never names it)
	}
	seen, err := h.s.readableIDs(ctx, h.s.DB, h.caller, path)
	if err != nil {
		return false, err
	}
	return len(seen) == len(path), nil
}

func scriptNode(n *Node, rel []string) map[string]any {
	return map[string]any{"id": n.ID, "name": n.Name, "kind": n.Kind, "parent_id": n.ParentID, "path": strings.Join(rel, "/")}
}

func (h *scriptHost) node(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, herr := argID(a, 0, "id")
	if herr != nil {
		return nil, herr
	}
	n, rel, herr := h.target(ctx, id, "drive.read")
	if herr != nil {
		return nil, herr
	}
	return []any{scriptNode(n, rel)}, nil
}

func (h *scriptHost) children(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, herr := argID(a, 0, "folder")
	if herr != nil {
		return nil, herr
	}
	var opt struct {
		Cursor string `json:"cursor"`
		Limit  int    `json:"limit"`
	}
	if len(a) > 1 && string(a[1]) != "null" && json.Unmarshal(a[1], &opt) != nil {
		return nil, hostErr(scriptexec.CodeInvalid, "options must be { cursor, limit }")
	}
	if opt.Limit <= 0 || opt.Limit > 100 {
		opt.Limit = 100
	}
	n, rel, herr := h.target(ctx, id, "drive.read")
	if herr != nil {
		return nil, herr
	}
	if n.Kind != "folder" {
		return nil, hostErr(scriptexec.CodeInvalid, "not a folder")
	}
	// Every filter applies before paging (second review M-a), so a page
	// never shows a hidden sibling's place: no short or empty pages, no
	// cursor left over by one. The query takes the children the identity
	// may read and, unless the script holds drive.read_beyond_caller, the
	// person who clicked too (the drive's own listing filter, with each
	// actor); the scope filter follows on names, then the page is cut.
	beyond := h.granted(scriptdecl.ReadBeyondCaller)
	// No person: no caller filter (the identity's own listing).
	nobody := !h.person()
	uid, staff := userArgs(h.as)
	cuid, cstaff := userArgs(h.caller)
	rows, err := h.s.DB.Query(ctx, `SELECT n.id, n.name,
		n.restricted AND NOT EXISTS (SELECT 1 FROM script_binding_reach r WHERE r.binding_id = $10 AND r.node_id = n.id)
		FROM nodes n WHERE `+childFilterSQL+`
		AND ($5::boolean OR $8::boolean OR NOT n.restricted OR drive_grant_rank($6::uuid,$7::boolean,n.id)>=1)
		ORDER BY `+childFolderSQL+` DESC, lower(n.name), n.id LIMIT $9`,
		uid, staff, id, h.as.User.IsAdmin(), beyond || nobody, cuid, cstaff, h.caller.User.IsAdmin(), maxScriptListing+1, h.binding)
	if err != nil {
		return nil, h.fail(err)
	}
	type child struct {
		id   uuid.UUID
		name string
		// stops: a restricted child this binding doesn't cross (recordReach)
		stops bool
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (child, error) {
		var c child
		return c, r.Scan(&c.id, &c.name, &c.stops)
	})
	if err != nil {
		return nil, h.fail(err)
	}
	if len(all) > maxScriptListing {
		return nil, hostErr(scriptexec.CodeQuota, fmt.Sprintf("the folder holds more than %d items; a script can't list it", maxScriptListing))
	}
	var seen map[uuid.UUID]bool
	if beyond && !nobody {
		ids := make([]uuid.UUID, 0, len(all))
		for _, c := range all {
			ids = append(ids, c.id)
		}
		if seen, err = h.s.readableIDs(ctx, h.s.DB, h.caller, ids); err != nil {
			return nil, h.fail(err)
		}
	}
	kept := all[:0]
	for _, c := range all {
		crel := append(slices.Clone(rel), c.name)
		// Every run reads through this binding only (review B; review 2,
		// High 2): never a restricted child it doesn't cross (the folder
		// itself passed target, so the path down to it is the binding's
		// own).
		if !c.stops && h.inScope("drive.read", crel) && (nobody || !beyond || seen[c.id] || h.inScope(scriptdecl.ReadBeyondCaller, crel)) {
			kept = append(kept, c)
		}
	}
	off := min(decodeOffset(opt.Cursor), len(kept))
	end := min(off+opt.Limit, len(kept))
	items := []any{}
	for _, c := range kept[off:end] {
		n, err := h.s.loadNode(ctx, h.s.DB, h.as, c.id, false)
		if err != nil {
			return nil, h.fail(err)
		}
		items = append(items, scriptNode(n, append(slices.Clone(rel), c.name)))
	}
	var next *string
	if end < len(kept) {
		next = encodeOffset(end)
	}
	return []any{map[string]any{"items": items, "next": next}}, nil
}

// maxScriptListing: the most children drive.children pages over.
const maxScriptListing = 10000

func splitPath(p string) ([]string, *scriptexec.HostError) {
	segs := strings.Split(strings.Trim(p, "/"), "/")
	if len(segs) > 10 {
		return nil, hostErr(scriptexec.CodeInvalid, "a path is at most 10 folders deep")
	}
	for i, seg := range segs {
		name, err := ValidateName(seg)
		if err != nil || name != seg {
			return nil, hostErr(scriptexec.CodeInvalid, fmt.Sprintf("%q is not a valid name", seg))
		}
		segs[i] = name
	}
	return segs, nil
}

func (h *scriptHost) find(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, herr := argID(a, 0, "folder")
	if herr != nil {
		return nil, herr
	}
	p, herr := argString(a, 1, "path", 1000)
	if herr != nil {
		return nil, herr
	}
	segs, herr := splitPath(p)
	if herr != nil {
		return nil, herr
	}
	if _, _, herr := h.target(ctx, id, "drive.read"); herr != nil {
		return nil, herr
	}
	n, rest, err := h.s.ResolveUnder(ctx, h.as, id, segs)
	if errors.Is(err, ErrNotFound) || (err == nil && len(rest) > 0) {
		return []any{nil}, nil
	}
	if err != nil {
		return nil, h.fail(err)
	}
	rel, under, err := h.rel(ctx, n.ID)
	if err != nil {
		return nil, h.fail(err)
	}
	if !under || !h.inScope("drive.read", rel) {
		return []any{nil}, nil
	}
	if ok, err := h.callerSees(ctx, n.ID, rel); err != nil {
		return nil, h.fail(err)
	} else if !ok {
		return []any{nil}, nil // as if it were not there
	}
	return []any{scriptNode(n, rel)}, nil
}

// errNoCreate is the one refusal of a folder the person who clicked could
// not make themselves (second review M-b): fixed words, whatever is there.
var errNoCreate = hostErr(scriptexec.CodeForbidden, "the person running this action can't create folders there")

// callerMayCreate: whether the person who clicked could make a folder in
// parent themselves (upload on it, as the drive's own CreateFolder asks).
func (h *scriptHost) callerMayCreate(ctx context.Context, parent uuid.UUID) (bool, error) {
	if !h.person() {
		return true, nil
	}
	n, err := h.s.loadNode(ctx, h.s.DB, h.caller, parent, false)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return n.Can.Upload, nil
}

// usable: an item ensure_* may act on or in (third review, rules 1-2): one
// the person who clicked can see themselves, whatever the script may read
// (drive.read_beyond_caller widens reads, never writes). There is no
// exception for folders this run made (fourth review confirmed): a new
// folder inherits exactly its parent's access, so it is visible to them.
// Only if someone else restricts, moves or removes access mid-run does it
// stop being so; then the next create in it is refused like any hidden
// folder's, the run fails, and an admin sees what was made (writes).
func (h *scriptHost) usable(ctx context.Context, id uuid.UUID) (bool, error) {
	// Through this binding only, for every run (review 2, High 2): writes
	// never reach through another binding's grant.
	if ok, err := h.ownReach(ctx, id); err != nil || !ok {
		return false, err
	}
	return h.callerReads(ctx, id)
}

// ensureChild finds the folder name in parent (usable, whose path is prel),
// or makes it. The rules (docs/scripts.md, "Writes"; third review):
//
//  1. A name held by an item the person who clicked can't see (folder or
//     not, readable by the script or not) is "taken": one outcome. Such an
//     item is never reused, returned or entered.
//  2. Only an item they can see is used (a folder this run made is one:
//     see usable): their folder is returned, a file of theirs is "in the
//     way".
//  3. A missing (or hidden) name is made only where the scope allows a
//     folder, and, without drive.write_beyond_caller, only where they could
//     make one themselves (else errNoCreate, whatever is there). Where it
//     can't be made because the name is taken, it is "taken".
//
// So, without the right, someone who can't make folders there learns
// nothing; someone who can (or anyone, with the right) learns "taken or
// not", what the drive tells anyone who may create there. Messages name
// only what the script passed.
func (h *scriptHost) ensureChild(ctx context.Context, parent uuid.UUID, prel []string, name string) (*Node, []string, bool, *scriptexec.HostError) {
	crel := append(slices.Clone(prel), name)
	if !h.inScope("drive.create", crel) && !h.inScope("drive.read", crel) {
		return nil, nil, false, hostErr(scriptexec.CodeForbidden, "this script may not make a folder named "+name+" there")
	}
	n, rest, err := h.s.ResolveUnder(ctx, h.as, parent, []string{name})
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, nil, false, h.fail(err)
	}
	if err == nil && len(rest) == 0 {
		ok, err := h.usable(ctx, n.ID)
		if err != nil {
			return nil, nil, false, h.fail(err)
		}
		if ok && n.Kind != "folder" {
			return nil, nil, false, hostErr(scriptexec.CodeConflict, "a file named "+name+" is in the way")
		}
		if ok {
			return n, crel, false, nil
		}
	}
	// Missing, or held by something the person can't see: one path from here.
	if !h.inScope("drive.create", crel) {
		return nil, nil, false, hostErr(scriptexec.CodeForbidden, "this script may not make a folder named "+name+" there")
	}
	if herr := h.mayCreateIn(ctx, parent, crel, true); herr != nil {
		return nil, nil, false, herr
	}
	n, err = h.s.CreateFolder(ctx, h.as, parent, name, "")
	if errors.Is(err, ErrConflict) {
		// Held by an item the person can't see (or made a moment ago).
		return nil, nil, false, hostErr(scriptexec.CodeConflict, "the name "+name+" is taken there")
	}
	if err != nil {
		return nil, nil, false, h.fail(err)
	}
	h.created[n.ID] = "folder"
	h.callCreated = append(h.callCreated, n.ID)
	return n, crel, true, nil
}

// ensureParent: the folder ensure_* start from must be inside the binding
// and usable (rule 2); a hidden one not made by this run reads exactly
// like a missing one.
func (h *scriptHost) ensureParent(ctx context.Context, id uuid.UUID) ([]string, *scriptexec.HostError) {
	rel, under, err := h.rel(ctx, id)
	if err != nil {
		return nil, h.fail(err)
	}
	if !under {
		return nil, errOutside
	}
	ok, err := h.usable(ctx, id)
	if err != nil {
		return nil, h.fail(err)
	}
	if !ok {
		return nil, errOutside
	}
	return rel, nil
}

// folderName checks one folder name with the drive's own rules (no
// separators, no "." or "..", no control characters, at most 255 bytes),
// refusing rather than trimming, so a form value is one name or nothing.
func folderName(v string) (string, *scriptexec.HostError) {
	name, err := ValidateName(v)
	if err != nil || name != v {
		return "", hostErr(scriptexec.CodeInvalid, fmt.Sprintf("%q is not a valid folder name", cutString(v, 100)))
	}
	return name, nil
}

func (h *scriptHost) ensureFolder(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, herr := argID(a, 0, "parent")
	if herr != nil {
		return nil, herr
	}
	raw, herr := argString(a, 1, "name", 1000)
	if herr != nil {
		return nil, herr
	}
	name, herr := folderName(raw)
	if herr != nil {
		return nil, herr
	}
	rel, herr := h.ensureParent(ctx, id)
	if herr != nil {
		return nil, herr
	}
	n, crel, created, herr := h.ensureChild(ctx, id, rel, name)
	if herr != nil {
		return nil, herr
	}
	return h.written(ctx, n, crel, created)
}

// written is what ensure_folder and ensure_path return: the folder and
// whether it was made. Every folder they act on is one the person who
// clicked can see (usable), so it is returned whole.
func (h *scriptHost) written(ctx context.Context, n *Node, rel []string, created bool) ([]any, *scriptexec.HostError) {
	return []any{scriptNode(n, rel), created}, nil
}

// ensurePath takes the path as a list of names, each checked as one name
// (third review, rule 3): a value from a form can't carry a separator.
func (h *scriptHost) ensurePath(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, herr := argID(a, 0, "folder")
	if herr != nil {
		return nil, herr
	}
	var raw []string
	if len(a) < 2 || json.Unmarshal(a[1], &raw) != nil || len(raw) == 0 || len(raw) > 10 {
		return nil, hostErr(scriptexec.CodeInvalid, `drive.ensure_path takes a list of 1 to 10 folder names, e.g. { "Models", name }`)
	}
	segs := make([]string, len(raw))
	for i, v := range raw {
		if segs[i], herr = folderName(v); herr != nil {
			return nil, herr
		}
	}
	rel, herr := h.ensureParent(ctx, id)
	if herr != nil {
		return nil, herr
	}
	cur, created := id, false
	var n *Node
	for _, seg := range segs {
		var made bool
		n, rel, made, herr = h.ensureChild(ctx, cur, rel, seg)
		if herr != nil {
			return nil, herr
		}
		created = created || made
		cur = n.ID
	}
	return h.written(ctx, n, rel, created)
}

// reveal marks a folder this run made to be shown to the person who
// clicked when the run ends, if they can read it then (third review, rule
// 5): how a script holding a beyond right, whose result is withheld,
// still sends them to what it made. Nothing found, nothing hidden: only
// ids in h.created.
func (h *scriptHost) reveal(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, herr := argID(a, 0, "id")
	if herr != nil {
		return nil, herr
	}
	if h.created[id] == "" {
		return nil, hostErr(scriptexec.CodeForbidden, "only something this run made (a folder, file, database or link) can be revealed")
	}
	if !slices.Contains(h.revealed, id) {
		if len(h.revealed) >= maxRevealed {
			return nil, hostErr(scriptexec.CodeQuota, fmt.Sprintf("a run reveals at most %d folders", maxRevealed))
		}
		h.revealed = append(h.revealed, id)
	}
	return []any{true}, nil
}

const maxRevealed = 20

// callerCan: whether the person who clicked may read, upload to, write or
// manage an item the script may see (so a script acts for them only where
// they could act themselves).
func (h *scriptHost) callerCan(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, herr := argID(a, 0, "id")
	if herr != nil {
		return nil, herr
	}
	what, herr := argString(a, 1, "what", 10)
	if herr != nil {
		return nil, herr
	}
	if _, _, herr := h.target(ctx, id, "drive.read"); herr != nil {
		return nil, herr
	}
	n, err := h.s.loadNode(ctx, h.s.DB, h.caller, id, false)
	if errors.Is(err, ErrNotFound) {
		return []any{false}, nil
	}
	if err != nil {
		return nil, h.fail(err)
	}
	switch what {
	case "read":
		return []any{n.Can.Read}, nil
	case "upload":
		return []any{n.Can.Upload}, nil
	case "write":
		return []any{n.Can.Write}, nil
	case "manage":
		return []any{n.Can.Manage}, nil
	}
	return nil, hostErr(scriptexec.CodeInvalid, "what must be read, upload, write or manage")
}

var errNoDBWrite = hostErr(scriptexec.CodeForbidden, "the person running this action can't change this database")

func (h *scriptHost) dbTarget(ctx context.Context, a []json.RawMessage, right string) (uuid.UUID, *scriptexec.HostError) {
	if h.s.Databases == nil {
		return uuid.Nil, hostErr(scriptexec.CodeUnavailable, "databases are not available on this drive")
	}
	id, herr := argID(a, 0, "database")
	if herr != nil {
		return uuid.Nil, herr
	}
	if right == "db.run" {
		// A write: as the identity, within scope, and only on a database the
		// person who clicked can open (their own standing on it, a grant on
		// it or above: the drive's own check), whatever the script's rights
		// (else the same "not found" as a missing one, before anything runs:
		// second review L-c; review of #140, item 2: drive.write_beyond_caller
		// still only changes what that person can see). Unless the script
		// holds drive.write_beyond_caller there, they must be able to edit
		// it too.
		var rel []string
		if _, rel, herr = h.reach(ctx, id, right); herr == nil && h.person() {
			n, err := h.s.loadNode(ctx, h.s.DB, h.caller, id, false)
			if errors.Is(err, ErrNotFound) {
				return uuid.Nil, errOutside
			}
			if err != nil {
				return uuid.Nil, h.fail(err)
			}
			if !h.inScope(scriptdecl.WriteBeyondCaller, rel) && !n.Can.Write {
				return uuid.Nil, errNoDBWrite
			}
		}
	} else {
		_, _, herr = h.target(ctx, id, right)
	}
	if herr != nil {
		return uuid.Nil, herr
	}
	return id, nil
}

func (h *scriptHost) dbDescribe(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, herr := h.dbTarget(ctx, a, "db.read")
	if herr != nil {
		return nil, herr
	}
	info, err := h.s.DatabaseInfo(ctx, h.as, id, nil)
	if err != nil {
		return nil, h.fail(err)
	}
	return []any{info}, nil
}

// scriptDBCall reads drive.db.run's arguments: (id, "operation" or
// "statement:name", params). The pipeline has already checked the name
// against the db.run right's only-list.
func scriptDBCall(a []json.RawMessage) (DBCallIn, *scriptexec.HostError) {
	var name string
	if len(a) < 2 || json.Unmarshal(a[1], &name) != nil || name == "" || len(a) > 3 {
		return DBCallIn{}, hostErr(scriptexec.CodeInvalid, `drive.db.run(id, "operation" or "statement:name", params)`)
	}
	var call DBCallIn
	if st, ok := strings.CutPrefix(name, "statement:"); ok {
		call.Name = st
	} else {
		call.Operation = name
	}
	if len(a) == 3 && string(a[2]) != "null" {
		if len(a[2]) == 0 || a[2][0] != '{' {
			return DBCallIn{}, hostErr(scriptexec.CodeInvalid, "drive.db.run: params are a table of named values")
		}
		call.Params = a[2]
	}
	return call, nil
}

// dbRun runs one registered operation or statement its right allows, as
// one commit. Its operation_id comes from the run's key and this call, so
// a retried run never applies a change twice (overview R16).
// dbRunCheck is drive.db.run's checks: the database (dbTarget), the
// arguments, and the drive's own transaction checks for the person
// (personMay: their right on it and each operation's grant, min_role and
// principals, as dbMayCall judges them for their own request).
func (h *scriptHost) dbRunCheck(ctx context.Context, a []json.RawMessage) (uuid.UUID, []string, DBTransactionIn, *scriptexec.HostError) {
	id, herr := h.dbTarget(ctx, a, "db.run")
	if herr != nil {
		return uuid.Nil, nil, DBTransactionIn{}, herr
	}
	call, herr := scriptDBCall(a)
	if herr != nil {
		return uuid.Nil, nil, DBTransactionIn{}, herr
	}
	body := sha256.Sum256(mustJSON(a[1:]))
	op := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%x", h.run, h.seq, body)))
	in := DBTransactionIn{OperationID: "script:" + hex.EncodeToString(op[:20]), Statements: []DBCallIn{call}}
	rel, _, err := h.rel(ctx, id)
	if err != nil {
		return uuid.Nil, nil, DBTransactionIn{}, h.fail(err)
	}
	if herr := h.personMay(ctx, "change this database", "", func(p Actor) error { return h.s.checkTransaction(ctx, p, id, in) }, rel); herr != nil {
		return uuid.Nil, nil, DBTransactionIn{}, herr
	}
	// With no person, the admin who confirmed the binding stands in for
	// the operation's own check (scripts_binder_db.go, finding B).
	if herr := h.confirmerMayRunOp(ctx, id, call.Operation); herr != nil {
		return uuid.Nil, nil, DBTransactionIn{}, herr
	}
	return id, rel, in, nil
}

// dbActor is the identity running operations on a database at rel: the
// operations its approved db.run rights covering rel name (Actor.DBOps).
func (h *scriptHost) dbActor(rel []string) Actor {
	a := h.as
	var ops []string
	for _, g := range h.grants {
		if g.Name != "db.run" || !scriptdecl.DBRunScope(g.Scope) {
			continue
		}
		in := scriptdecl.MatchGlob(strings.TrimPrefix(g.Scope, "binding:"), rel)
		for _, o := range g.Only {
			if in && !strings.HasPrefix(o, "statement:") {
				ops = append(ops, o)
			}
		}
	}
	a.DBOps = strings.Join(ops, "\n")
	return a
}

func (h *scriptHost) dbRun(ctx context.Context, a []json.RawMessage) ([]any, *scriptexec.HostError) {
	id, rel, in, herr := h.dbRunCheck(ctx, a)
	if herr != nil {
		return nil, herr
	}
	commit, err := h.s.DatabaseTransaction(ctx, h.dbActor(rel), id, in)
	if err != nil {
		return nil, h.fail(err)
	}
	if ok, err := h.callerSees(ctx, id, rel); err != nil {
		return nil, h.fail(err)
	} else if !ok {
		// A database hidden from the person who clicked: the change is
		// made and recorded, but its versions are not theirs to learn.
		return []any{map[string]any{"replayed": commit.Replayed, "hidden": true}}, nil
	}
	return []any{map[string]any{"version_id": commit.VersionID, "seq": commit.Seq, "replayed": commit.Replayed}}, nil
}
