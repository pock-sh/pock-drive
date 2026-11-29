package dav

import (
	"errors"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// ---- GET / HEAD ----

// get streams a file through the API's download path: Range, If-Range,
// the version's strong ETag, access checked on every read, and the first
// read of a download audited as file.downloaded. The path's bytes change
// with each new version, so clients revalidate (no-cache) rather than
// keep them; an unchanged file answers 304.
func (h *Handler) get(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	if noise(segs) {
		return core.ErrNotFound
	}
	t, err := h.resolve(r.Context(), a, segs)
	if err != nil {
		return err
	}
	if !t.exists() {
		return core.ErrNotFound
	}
	if t.held != nil && !t.dir() {
		// What its writer just saved here, back to them (writeback.go).
		c, err := h.S.HeldContent(r.Context(), a, t.held)
		if err != nil {
			return err
		}
		w.Header().Set("Last-Modified", t.held.Modified.UTC().Format(http.TimeFormat))
		return h.Serve(&revalidate{ResponseWriter: w}, r, c)
	}
	if t.dir() {
		w.Header().Set("Allow", "OPTIONS, PROPFIND, PROPPATCH, MKCOL, DELETE, MOVE, COPY, LOCK, UNLOCK")
		return &core.Error{Code: errMethod, Msg: "this is a folder; list it with PROPFIND"}
	}
	if t.gen != nil && r.Method == http.MethodHead {
		return h.headGenerated(w, r, t.node)
	}
	// A generated file not built yet is built here, following its binding's
	// on_miss: wait and stream, or 503 with Retry-After; a failed build is 502.
	c, err := h.S.Download(r.Context(), a, t.node.ID, "")
	if err != nil {
		return err
	}
	if !t.node.UpdatedAt.IsZero() {
		w.Header().Set("Last-Modified", t.node.UpdatedAt.UTC().Format(http.TimeFormat))
	}
	return h.Serve(&revalidate{ResponseWriter: w}, r, c)
}

// headGenerated answers HEAD for a generated file from its listing, never
// building it. A built file has its exact length and result ETag; one not
// built yet has neither (its length is known once it is opened); a failed
// one is 502 until its back-off ends.
func (h *Handler) headGenerated(w http.ResponseWriter, r *http.Request, n *core.Node) error {
	g := n.Generated
	if g.State == "failed" {
		return &core.ErrBuildFailed{Step: g.ErrorStep, Message: g.Error}
	}
	hd := w.Header()
	ct := n.Mime
	if ct == "" {
		ct = "application/octet-stream"
	}
	hd.Set("Content-Type", ct)
	hd.Set("Cache-Control", "private, no-cache")
	hd.Set("X-Content-Type-Options", "nosniff")
	if !n.UpdatedAt.IsZero() {
		hd.Set("Last-Modified", n.UpdatedAt.UTC().Format(http.TimeFormat))
	}
	if g.Built {
		etag := etagOf(n)
		hd.Set("ETag", etag)
		hd.Set("Accept-Ranges", "bytes")
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
		hd.Set("Content-Length", strconv.FormatInt(n.Size, 10))
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

// revalidate replaces the download path's immutable caching: a version's
// URL never changes, but a WebDAV path gets new versions.
type revalidate struct{ http.ResponseWriter }

func (w *revalidate) WriteHeader(status int) {
	w.Header().Set("Cache-Control", "private, no-cache")
	w.ResponseWriter.WriteHeader(status)
}

func (w *revalidate) Write(b []byte) (int, error) {
	if w.Header().Get("Cache-Control") != "private, no-cache" {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *revalidate) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// ---- PUT ----

// put saves the body as a new file, or a new version of the file there.
// The body streams to storage as it arrives; Finder sends it chunked with
// no Content-Length (its X-Expected-Entity-Length is used for the quota
// check up front). If-Match "v-<version>" makes the save conditional
// (412 when someone saved in between); If-None-Match * refuses to
// replace.
func (h *Handler) put(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	if noise(segs) {
		if err := discard(r); err != nil {
			return err
		}
		w.WriteHeader(http.StatusCreated)
		return nil
	}
	t, err := h.resolve(r.Context(), a, segs)
	if err != nil {
		return err
	}
	if wt, err := h.wbAt(r.Context(), a, t); err != nil || wt != nil {
		if err != nil {
			return err
		}
		return h.putWriteBack(w, r, a, t, wt)
	}
	if junk, err := h.junkHere(r.Context(), a, t); err != nil || junk {
		if err == nil {
			err = discard(r)
		}
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusCreated)
		return nil
	}
	if t.held != nil {
		return errGenerated
	}
	if len(segs) == 0 || t.virtual {
		return &core.Error{Code: errMethod, Msg: "this is a folder"}
	}
	if t.gen != nil {
		return errGenerated
	}
	if t.orphan {
		return &core.Error{Code: core.ErrConflict, Msg: "its folder doesn't exist"}
	}
	in := core.UploadIn{Size: r.ContentLength, Conflict: "new_version", Mime: contentType(r, segs[len(segs)-1])}
	if in.Size < 0 {
		if n, err := strconv.ParseInt(r.Header.Get("X-Expected-Entity-Length"), 10, 64); err == nil && n >= 0 {
			in.Size = n
		}
	}
	if t.exists() {
		if t.dir() {
			return &core.Error{Code: errMethod, Msg: "a folder has that name"}
		}
		if r.Header.Get("If-None-Match") == "*" {
			return &core.Error{Code: errPrecondition, Msg: "the file already exists"}
		}
		if m := r.Header.Get("If-Match"); m != "" && m != "*" {
			id, ok := versionFromETag(m)
			if !ok {
				return &core.Error{Code: errPrecondition, Msg: "If-Match doesn't name a version of this file"}
			}
			in.BaseVersionID = &id
		}
		if err := h.S.CheckDAVLocks(r.Context(), a, t.node.ID, false); err != nil {
			return err
		}
		// Saved where the file really is (a shortcut's target included).
		in.ParentID, in.Name = *t.node.ParentID, t.node.Name
	} else {
		if r.Header.Get("If-Match") != "" {
			return &core.Error{Code: errPrecondition, Msg: "the file doesn't exist"}
		}
		parent := t.folder()
		if parent == nil {
			return &core.Error{Code: core.ErrForbidden, Msg: "items can't be added here"}
		}
		if err := h.S.CheckDAVLocks(r.Context(), a, parent.ID, false); err != nil {
			return err
		}
		in.ParentID, in.Name, in.Conflict = parent.ID, segs[len(segs)-1], "fail"
	}
	n, created, err := h.S.SaveStream(r.Context(), a, in, r.Body)
	if errors.Is(err, core.ErrNotFound) && t.exists() {
		// A file shared directly, in a folder the caller can't open: like
		// the upload API, a new version needs upload rights there.
		err = &core.Error{Code: core.ErrForbidden, Msg: "you can't save new versions of this file"}
	}
	if err != nil {
		return err
	}
	if mt, ok := ocMtime(r); ok && h.keepModTime(r.Context(), a, n.ID, mt) {
		w.Header().Set("X-OC-MTime", "accepted") // modtime.go
	}
	w.Header().Set("ETag", etagOf(n))
	if created {
		w.WriteHeader(http.StatusCreated)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
	return nil
}

// contentType is the body's type, or one guessed from the name when the
// client sends none (Finder doesn't).
func contentType(r *http.Request, name string) string {
	ct := r.Header.Get("Content-Type")
	if ct == "" || strings.HasPrefix(ct, "application/octet-stream") {
		if g := mime.TypeByExtension(strings.ToLower(path.Ext(name))); g != "" {
			return g
		}
	}
	return ct
}

// ---- MKCOL ----

func (h *Handler) mkcol(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	if r.ContentLength > 0 {
		return &core.Error{Code: core.ErrInvalid, Msg: "MKCOL takes no body"}
	}
	if noise(segs) {
		w.WriteHeader(http.StatusCreated)
		return nil
	}
	t, err := h.resolve(r.Context(), a, segs)
	if err != nil {
		return err
	}
	if !t.exists() && !t.orphan {
		if wt, err := h.wbAt(r.Context(), a, t); err != nil || wt != nil {
			if err != nil {
				return err
			}
			return h.mkcolWriteBack(w, r, a, wt)
		}
		if junk, err := h.junkHere(r.Context(), a, t); err != nil || junk {
			if err == nil {
				w.WriteHeader(http.StatusCreated)
			}
			return err
		}
	}
	switch {
	case len(segs) == 0 || t.exists():
		return &core.Error{Code: errMethod, Msg: "something already has that name"}
	case t.orphan:
		return &core.Error{Code: core.ErrConflict, Msg: "its folder doesn't exist"}
	case t.folder() == nil:
		return &core.Error{Code: core.ErrForbidden, Msg: "folders can't be added here"}
	}
	parent := t.folder()
	if err := h.S.CheckDAVLocks(r.Context(), a, parent.ID, false); err != nil {
		return err
	}
	if !parent.OwnCan(a).Upload {
		return core.Forbidden(a)
	}
	_, err = h.S.CreateFolder(r.Context(), a, parent.ID, segs[len(segs)-1], "fail")
	if errors.Is(err, core.ErrConflict) {
		return &core.Error{Code: errMethod, Msg: "something already has that name"}
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusCreated)
	return nil
}

// ---- DELETE ----

// delete moves the item (with everything inside) to the trash, exactly as
// the web app does; nothing is deleted forever through WebDAV.
func (h *Handler) delete(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	if noise(segs) {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	t, err := h.resolve(r.Context(), a, segs)
	if err != nil {
		return err
	}
	if !t.exists() {
		return core.ErrNotFound
	}
	if t.virtual || len(segs) == 0 {
		return &core.Error{Code: core.ErrForbidden, Msg: "this folder can't be deleted"}
	}
	if t.gen != nil || t.held != nil {
		wt, err := h.wbAt(r.Context(), a, t)
		if err != nil {
			return err
		}
		if wt == nil {
			return errGenerated
		}
		return h.deleteWriteBack(w, r, a, t, wt)
	}
	if err := h.trash(r, a, t.item()); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) trash(r *http.Request, a core.Actor, n *core.Node) error {
	if err := h.canTrash(r, a, n); err != nil {
		return err
	}
	return h.S.Trash(r.Context(), a, n.ID)
}

// canTrash is every reason trash would refuse n, changing nothing.
func (h *Handler) canTrash(r *http.Request, a core.Actor, n *core.Node) error {
	if err := h.S.CheckDAVLocks(r.Context(), a, n.ID, true); err != nil {
		return err
	}
	if !n.OwnCan(a).Delete {
		return core.Forbidden(a)
	}
	return h.S.CheckTrash(r.Context(), a, n.ID)
}

// ---- MOVE / COPY ----

// moveOrCopy renames and/or moves an item, or copies a file. A MOVE onto
// an existing file (an app's "save to a temporary file, then rename over
// the original") saves the bytes as a new version of that file, so its
// history is kept, and trashes the source. Copying folders isn't offered.
func (h *Handler) moveOrCopy(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	dsegs, overwrite, err := h.destination(r)
	if err != nil {
		return err
	}
	move := r.Method == "MOVE"
	switch {
	case noise(segs) && noise(dsegs):
		w.WriteHeader(http.StatusCreated)
		return nil
	case noise(segs):
		return core.ErrNotFound
	case noise(dsegs):
		return &core.Error{Code: core.ErrForbidden, Msg: "that name is reserved for macOS"}
	case len(segs) == 0 || len(dsegs) == 0:
		return &core.Error{Code: core.ErrForbidden, Msg: "the top folder can't be moved or replaced"}
	}
	ctx := r.Context()
	src, err := h.resolve(ctx, a, segs)
	if err != nil {
		return err
	}
	if !src.exists() {
		return core.ErrNotFound
	}
	if src.virtual {
		return &core.Error{Code: core.ErrForbidden, Msg: "this folder can't be moved or copied"}
	}
	if move && (src.held != nil || src.gen != nil) {
		dst, err := h.resolve(ctx, a, dsegs)
		if err != nil {
			return err
		}
		if done, err := h.moveWriteBack(w, r, a, src, dst, overwrite); done || err != nil {
			return err
		}
	}
	if src.held != nil {
		return errGenerated
	}
	if src.item() != nil && src.item().Generated != nil {
		return core.ErrGeneratedTransfer
	}
	if !move && src.dir() {
		return &core.Error{Code: errNotImplemented, Msg: "copying folders isn't supported; copy the files inside"}
	}
	dst, err := h.resolve(ctx, a, dsegs)
	if err != nil {
		return err
	}
	if dst.orphan {
		return &core.Error{Code: core.ErrConflict, Msg: "the destination folder doesn't exist"}
	}
	if dst.virtual {
		return &core.Error{Code: core.ErrForbidden, Msg: "that folder can't be replaced"}
	}
	if dst.gen != nil || dst.held != nil {
		return errGenerated // a new name inside a generated folder: folder() below refuses
	}
	name := dsegs[len(dsegs)-1]
	item := src.item()
	same := dst.exists() && dst.item().ID == item.ID // a rename that only changes case or normalisation
	replaced := dst.exists() && !same
	if same && !move {
		return &core.Error{Code: core.ErrForbidden, Msg: "a file can't be copied onto itself"}
	}
	if replaced && !overwrite {
		return &core.Error{Code: errPrecondition, Msg: "something already has that name"}
	}
	parent := dst.folder()
	if same {
		if item.ParentID != nil {
			parent = &core.Node{ID: *item.ParentID}
		}
	} else if parent == nil {
		return &core.Error{Code: core.ErrForbidden, Msg: "items can't be added here"}
	} else if !parent.OwnCan(a).Upload {
		return core.Forbidden(a)
	}

	if !move || (replaced && src.node.Kind == "file" && dst.node.Kind == "file" && src.link == nil && dst.link == nil) {
		// A copy, or bytes saved over an existing file as a new version.
		toParent, toName := parent.ID, name
		if replaced {
			if err := h.S.CheckDAVLocks(ctx, a, dst.node.ID, false); err != nil {
				return err
			}
			toParent, toName = *dst.node.ParentID, dst.node.Name
		} else if err := h.S.CheckDAVLocks(ctx, a, parent.ID, false); err != nil {
			return err
		}
		// Checked before the copy, so a source that can't be trashed (a
		// legal hold, say) leaves the destination untouched.
		if move {
			if err := h.canTrash(r, a, item); err != nil {
				return err
			}
		}
		if _, _, err := h.S.TransferDAVFile(ctx, a, src.node.ID, toParent, toName, replaced, move); err != nil {
			return err
		}
		return created(w, !replaced)
	}

	if err := h.S.CheckDAVLocks(ctx, a, item.ID, true); err != nil {
		return err
	}
	if item.ParentID != nil {
		if err := h.S.CheckDAVLocks(ctx, a, *item.ParentID, false); err != nil {
			return err
		}
	}
	if err := h.S.CheckDAVLocks(ctx, a, parent.ID, false); err != nil {
		return err
	}
	if !item.OwnCan(a).Write {
		return core.Forbidden(a)
	}
	var in core.UpdateIn
	if name != item.Name {
		in.Name = &name
	}
	if item.ParentID != nil && parent.ID != *item.ParentID {
		pid := parent.ID
		in.ParentID = &pid
		if err := h.S.CheckMove(ctx, a, item.ID, pid); err != nil {
			return err
		}
	}
	if in.Name == nil && in.ParentID == nil {
		return created(w, false)
	}
	if replaced {
		if err := h.canTrash(r, a, dst.item()); err != nil {
			return err
		}
		_, err = h.S.MoveReplacing(ctx, a, item.ID, in, dst.item().ID)
	} else {
		_, err = h.S.Update(ctx, a, item.ID, in)
	}
	if err != nil {
		return err
	}
	return created(w, !replaced)
}

// created answers 201 for a new name, 204 when one was replaced.
func created(w http.ResponseWriter, isNew bool) error {
	if isNew {
		w.WriteHeader(http.StatusCreated)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
	return nil
}
