package dav

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Write-backs over WebDAV (docs/transforms.md, "Write-backs"). A generated
// folder whose rule takes writes from this person answers their client's
// save sequence without changing the folder:
//
//   - a temporary or lock file (Office's ~$x.docx, a .tmp, macOS's .sb-…,
//     anything in macOS's "(A Document Being Saved By …)" folder) is held
//     for its writer and never recorded; renaming it to a real name records
//     one put with its bytes;
//   - a zero-byte PUT or a LOCK on a new name holds an empty placeholder;
//   - a PUT with bytes is recorded (capture: 201/204; signal: 403 with the
//     change recorded);
//   - LOCK, UNLOCK and PROPPATCH answer as if they worked;
//   - MKCOL, DELETE and a rename within the folder are recorded.
//
// For a while afterwards its writer (and only they) sees the folder as
// their client expects: what they saved, at its name, with its length and
// ETag (over a generated file too); names they renamed or deleted away
// gone; their new names and folders listed. Everyone else, and every rule
// that refuses, gets today's answers.

// heldChild is the held entry at rel below base for the actor, or nil.
func (h *Handler) heldChild(ctx context.Context, a core.Actor, up *res, base *core.Node, rel string) (*res, error) {
	// A lookup that fails finds nothing: the name is missing, as before.
	wt, err := h.S.WriteBackTo(ctx, a, base, rel)
	if err != nil || wt == nil {
		return nil, nil
	}
	held, err := h.S.HeldWriteBack(ctx, a, wt)
	if err != nil || held == nil {
		return nil, nil
	}
	return &res{up: up, held: held, wbBase: base, wbRel: rel, name: pathBase(rel), inLink: up.inLink}, nil
}

func pathBase(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

// wbAt is the write-back target for t: a generated entry, a held one, or a
// new name inside a generated folder (or a held folder). nil means the
// write is answered as before.
func (h *Handler) wbAt(ctx context.Context, a core.Actor, t *res) (*core.WriteBackTarget, error) {
	switch {
	case t.held != nil:
		return h.S.WriteBackTo(ctx, a, t.wbBase, t.wbRel)
	case t.node != nil && t.gen != nil && t.link == nil:
		return h.S.WriteBackTo(ctx, a, t.node, "")
	case t.node == nil && !t.orphan && t.up != nil && t.name != "":
		up := t.up
		if up.held != nil && up.held.Kind == "dir" {
			return h.S.WriteBackTo(ctx, a, up.wbBase, up.wbRel+"/"+t.name)
		}
		if up.node != nil && up.gen != nil && up.link == nil {
			return h.S.WriteBackTo(ctx, a, up.node, t.name)
		}
	}
	return nil, nil
}

// junkHere: t is a new junk name (core.WriteBackJunk: Thumbs.db,
// desktop.ini, …) directly inside a generated folder that takes write-backs
// (or a held one), or inside a managed folder that would refuse this caller
// a new item: there it is answered as if stored and dropped, so Explorer
// shows no error for its own bookkeeping.
func (h *Handler) junkHere(ctx context.Context, a core.Actor, t *res) (bool, error) {
	if t.node != nil || t.held != nil || t.orphan || t.up == nil || !core.WriteBackJunk(t.name) {
		return false, nil
	}
	if t.up.held != nil {
		return t.up.held.Kind == "dir", nil
	}
	if t.up.gen == nil {
		if t.up.node == nil || t.up.node.Kind != "folder" {
			return false, nil
		}
		return h.S.ManagedTreeRefuses(ctx, a, t.up.node.ID)
	}
	return h.S.TakesWriteBacks(ctx, a, t.up.node)
}

// wbAnswer sets the header naming the rule's mode and turns a signal's
// outcome into its refusal.
func wbAnswer(w http.ResponseWriter, out core.WriteBackOutcome) error {
	w.Header().Set("X-Drive-Write-Back", out.Mode)
	return core.WriteBackResult(out)
}

// fakeLock is a lock on something that is never stored: a token that
// refreshes and unlocks, and holds nothing.
func fakeLock(r *http.Request, owner string, exclusive bool) *core.DAVLock {
	return &core.DAVLock{Token: uuid.Must(uuid.NewV7()), Exclusive: exclusive, Owner: owner, ExpiresAt: time.Now().Add(timeout(r))}
}

// putWriteBack is PUT at a write-back target.
func (h *Handler) putWriteBack(w http.ResponseWriter, r *http.Request, a core.Actor, t *res, wt *core.WriteBackTarget) error {
	ctx := r.Context()
	if wt.Dir || t.held != nil && t.held.Kind == "dir" {
		return &core.Error{Code: errMethod, Msg: "a folder has that name"}
	}
	size := r.ContentLength
	if size < 0 {
		if n, err := strconv.ParseInt(r.Header.Get("X-Expected-Entity-Length"), 10, 64); err == nil && n >= 0 {
			size = n
		}
	}
	mime := contentType(r, pathBase(wt.Path))
	gone := isGone(t)
	existed := !gone && (wt.Exists || t.held != nil)
	if err := wbPrecondition(r, t, existed); err != nil {
		return err
	}
	body, done := timedBody(w, r, wt)
	defer done()
	empty := size == 0
	if size < 0 {
		empty, body = core.EmptyBody(body)
	}
	switch {
	case empty && !wt.Temp:
		// The empty file a client creates before writing (Finder's first PUT,
		// after its LOCK): a placeholder, never recorded.
		w.Header().Set("X-Drive-Write-Back", wt.Mode)
		if !wt.Exists || gone {
			if _, err := h.S.HoldWriteBack(ctx, a, wt, "ghost", mime, 0, nil); err != nil {
				return err
			}
		}
		return created(w, !existed)
	case wt.Temp:
		w.Header().Set("X-Drive-Write-Back", wt.Mode)
		if _, err := h.S.HoldWriteBack(ctx, a, wt, "temp", mime, size, body); err != nil {
			return err
		}
		return created(w, !existed)
	}
	out, err := h.S.CaptureWriteBack(ctx, a, wt, "webdav", mime, size, body)
	if err != nil {
		return err
	}
	if err := wbAnswer(w, out); err != nil {
		_ = h.S.DropHeldWriteBack(ctx, a, wt) // a signal: the placeholder goes too
		return err
	}
	if err := h.ghost(w, ctx, a, wt, out, mime); err != nil {
		return err
	}
	return created(w, !existed)
}

// wbPrecondition checks If-Match and If-None-Match against what the writer
// sees at t: their held entry's ETag, else the generated file's.
func wbPrecondition(r *http.Request, t *res, existed bool) error {
	cur := ""
	switch {
	case !existed:
	case t.held != nil:
		cur = t.held.ETag()
	case t.node != nil && t.node.Kind == "file":
		cur = etagOf(t.node)
	}
	if r.Header.Get("If-None-Match") == "*" && existed {
		return &core.Error{Code: errPrecondition, Msg: "the file already exists"}
	}
	if m := r.Header.Get("If-Match"); m != "" && (!existed || m != "*" && m != cur) {
		return &core.Error{Code: errPrecondition, Msg: "the file changed since it was read"}
	}
	return nil
}

// WriteBackIdle cuts off a write-back body that sends nothing for this
// long (408), so a stalled client never keeps one of the few slots bodies
// stream through; and no body may take longer than writeBackBodyTime. A
// variable so tests can shorten it. Ordinary saves keep their timeouts.
var WriteBackIdle = 30 * time.Second

// writeBackBodyTime: two minutes, or max_bytes at 64 KiB/s if longer.
func writeBackBodyTime(maxBytes int64) time.Duration {
	return max(2*time.Minute, time.Duration(maxBytes/(64<<10))*time.Second)
}

// deadlineBody sets the connection's read deadline before each read: the
// idle limit, never past the overall end.
type deadlineBody struct {
	r   io.Reader
	rc  *http.ResponseController
	end time.Time
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	d := time.Now().Add(WriteBackIdle)
	if d.After(b.end) {
		d = b.end
	}
	_ = b.rc.SetReadDeadline(d)
	n, err := b.r.Read(p)
	if err != nil && errors.Is(err, os.ErrDeadlineExceeded) {
		return n, &core.Error{Code: errTimeout, Msg: "the file stopped arriving; send it again"}
	}
	return n, err
}

// timedBody wraps a write-back PUT's body in its deadlines; done lifts
// them for the rest of the connection.
func timedBody(w http.ResponseWriter, r *http.Request, wt *core.WriteBackTarget) (io.Reader, func()) {
	rc := http.NewResponseController(w)
	b := &deadlineBody{r: r.Body, rc: rc, end: time.Now().Add(writeBackBodyTime(wt.MaxBytes()))}
	return b, func() { _ = rc.SetReadDeadline(time.Time{}) }
}

// ghost keeps what was just recorded at wt's name for its writer, and
// answers with the ETag they will read back.
func (h *Handler) ghost(w http.ResponseWriter, ctx context.Context, a core.Actor, wt *core.WriteBackTarget, out core.WriteBackOutcome, mime string) error {
	held, err := h.S.HoldGhost(ctx, a, wt, out, -1, mime)
	if err == nil && held != nil {
		w.Header().Set("ETag", held.ETag())
	}
	return err
}

// isGone: t is a generated name its writer renamed or deleted away.
func isGone(t *res) bool { return t.held != nil && t.held.Kind == "gone" }

// mkcolWriteBack is MKCOL of a new name at a write-back target.
func (h *Handler) mkcolWriteBack(w http.ResponseWriter, r *http.Request, a core.Actor, wt *core.WriteBackTarget) error {
	ctx := r.Context()
	if wt.Exists {
		return &core.Error{Code: errMethod, Msg: "something already has that name"}
	}
	if !wt.Temp {
		out, err := h.S.RecordWriteBack(ctx, a, wt, core.WriteBackWrite{Op: "mkdir", Surface: "webdav"})
		if err != nil {
			return err
		}
		if err := wbAnswer(w, out); err != nil {
			return err
		}
	}
	w.Header().Set("X-Drive-Write-Back", wt.Mode)
	if _, err := h.S.HoldWriteBack(ctx, a, wt, "dir", "", 0, nil); err != nil {
		return err
	}
	w.WriteHeader(http.StatusCreated)
	return nil
}

// deleteWriteBack is DELETE of a held entry (dropped) or a generated one
// (recorded; gone for its writer for a while). A generated file showing
// what its writer saved over it is generated: the delete is recorded.
func (h *Handler) deleteWriteBack(w http.ResponseWriter, r *http.Request, a core.Actor, t *res, wt *core.WriteBackTarget) error {
	ctx := r.Context()
	w.Header().Set("X-Drive-Write-Back", wt.Mode)
	if t.held != nil && !wt.Exists {
		if err := h.S.DropHeldWriteBack(ctx, a, wt); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	out, err := h.S.RecordWriteBack(ctx, a, wt, core.WriteBackWrite{Op: "delete", Surface: "webdav"})
	if err != nil {
		return err
	}
	if err := wbAnswer(w, out); err != nil {
		return err
	}
	if err := h.S.HoldGone(ctx, a, wt, false); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// moveWriteBack is a MOVE with a held or generated source, or into a
// generated folder. handled is false when it isn't a write-back: the MOVE
// is then refused as before.
func (h *Handler) moveWriteBack(w http.ResponseWriter, r *http.Request, a core.Actor, src, dst *res, overwrite bool) (bool, error) {
	ctx := r.Context()
	st, err := h.wbAt(ctx, a, src)
	if err != nil || st == nil {
		return false, err
	}
	dt, err := h.wbAt(ctx, a, dst)
	if err != nil || dt == nil || !st.SameFolder(dt) {
		return false, err
	}
	if dt.Path == st.Path {
		return true, created(w, false) // nothing changes
	}
	// A generated file showing what its writer saved over it moves as the
	// generated file. A generated name its writer moved away is free: an
	// app renaming its new file there with Overwrite: F finds it so.
	held := src.held
	if held != nil && st.Exists {
		held = nil
	}
	free := isGone(dst)
	replaced := !free && (dt.Exists || dst.held != nil)
	if replaced && !overwrite {
		return true, &core.Error{Code: errPrecondition, Msg: "something already has that name"}
	}
	w.Header().Set("X-Drive-Write-Back", st.Mode)
	switch {
	case held != nil && held.Kind == "temp" && !dt.Temp:
		// An app's save: the temporary file renamed over (or to) the real name.
		if dt.Dir || dst.held != nil && dst.held.Kind == "dir" {
			return true, &core.Error{Code: errMethod, Msg: "a folder has that name"}
		}
		out, err := h.S.PromoteHeldWriteBack(ctx, a, held, dt)
		if err == nil {
			err = wbAnswer(w, out)
		}
		if err != nil {
			// The save didn't go through: the original it moved away shows again.
			if isGone(dst) {
				_ = h.S.DropHeldWriteBack(context.WithoutCancel(ctx), a, dt)
			}
			return true, err
		}
		// What was held at the name (the original moved away) goes.
		if err := h.S.DropHeldWriteBack(ctx, a, dt); err != nil {
			return true, err
		}
		if out.ID != nil {
			if err := h.ghost(w, ctx, a, dt, out, held.Mime); err != nil {
				return true, err
			}
		} else if !dt.Exists {
			// Nothing recorded (unchanged, or a file renamed away and back):
			// the name stays for its writer a moment.
			if _, err := h.S.HoldWriteBack(ctx, a, dt, "ghost", held.Mime, held.Size, nil); err != nil {
				return true, err
			}
		}
		return true, created(w, !replaced)
	case held != nil:
		if dt.Exists && !free {
			return true, errGenerated
		}
		if err := h.S.RenameHeldWriteBack(ctx, a, held, st, dt); err != nil {
			return true, err
		}
		return true, created(w, !replaced)
	case dt.Exists && !free:
		return false, nil // one generated entry over another: refused
	case dt.Temp:
		// Renaming the generated file away before a save (Office): held,
		// with nothing in it, and the name free for the writer; nothing
		// recorded.
		kind := "temp"
		if st.Dir {
			kind = "dir"
		}
		if _, err := h.S.HoldWriteBack(ctx, a, dt, kind, "", 0, nil); err != nil {
			return true, err
		}
		if err := h.S.HoldGone(ctx, a, st, true); err != nil {
			return true, err
		}
		return true, created(w, !replaced)
	}
	out, err := h.S.RecordWriteBack(ctx, a, st, core.WriteBackWrite{Op: "move", Destination: dt.Path, Surface: "webdav"})
	if err != nil {
		return true, err
	}
	if err := wbAnswer(w, out); err != nil {
		return true, err
	}
	kind := "ghost"
	if st.Dir {
		kind = "dir"
	}
	if _, err := h.S.HoldWriteBack(ctx, a, dt, kind, "", 0, nil); err != nil {
		return true, err
	}
	if err := h.S.HoldGone(ctx, a, st, false); err != nil {
		return true, err
	}
	return true, created(w, !replaced)
}

// wbPath: segs names a write-back target for the actor (a lock token there
// that the drive never stored still refreshes and unlocks).
func (h *Handler) wbPath(ctx context.Context, a core.Actor, segs []string) (bool, error) {
	t, err := h.resolve(ctx, a, segs)
	if err != nil {
		return false, err
	}
	wt, err := h.wbAt(ctx, a, t)
	if err != nil || wt != nil {
		return wt != nil, err
	}
	return h.junkHere(ctx, a, t)
}
