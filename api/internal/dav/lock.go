package dav

import (
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Locks: Finder mounts a server read-only unless LOCK works, and locks a
// file while an app has it open for writing. Locks are rows in the
// database (core.LockDAV), so they hold across API replicas. A lock keeps
// other people's WebDAV changes off the item (423); one's own locks never
// get in one's way, from any computer. Changes made in the web app don't
// look at WebDAV locks.

const defaultLockTTL = 10 * time.Minute

type lockInfo struct {
	XMLName xml.Name `xml:"DAV: lockinfo"`
	Scope   struct {
		Shared *struct{} `xml:"DAV: shared"`
	} `xml:"DAV: lockscope"`
	Owner struct {
		Href string `xml:"DAV: href"`
		Text string `xml:",chardata"`
	} `xml:"DAV: owner"`
}

var tokenRE = regexp.MustCompile(`<(?:opaquelocktoken:|urn:uuid:)([0-9a-fA-F-]{36})>`)

// tokens are the lock tokens named in a header (If, Lock-Token).
func tokens(v string) []uuid.UUID {
	var out []uuid.UUID
	for _, m := range tokenRE.FindAllStringSubmatch(v, -1) {
		if id, err := uuid.Parse(m[1]); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// timeout reads "Timeout: Second-600" (or Infinite); core caps it at an hour.
func timeout(r *http.Request) time.Duration {
	for _, part := range strings.Split(r.Header.Get("Timeout"), ",") {
		part = strings.TrimSpace(part)
		if strings.EqualFold(part, "Infinite") {
			return time.Hour
		}
		if s, ok := strings.CutPrefix(part, "Second-"); ok {
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				return time.Duration(n) * time.Second
			}
		}
	}
	return defaultLockTTL
}

func lockToken(id uuid.UUID) string { return "opaquelocktoken:" + id.String() }

// activeLock renders one lock for lockdiscovery.
func (h *Handler) activeLock(l *core.DAVLock, root string) string {
	scope, depth := "<D:exclusive/>", "0"
	if !l.Exclusive {
		scope = "<D:shared/>"
	}
	if l.Deep {
		depth = "infinity"
	}
	secs := max(int(time.Until(l.ExpiresAt).Seconds()), 0)
	var b strings.Builder
	b.WriteString("<D:activelock><D:locktype><D:write/></D:locktype><D:lockscope>" + scope + "</D:lockscope>")
	b.WriteString("<D:depth>" + depth + "</D:depth>")
	if l.Owner != "" {
		b.WriteString("<D:owner><D:href>" + esc(l.Owner) + "</D:href></D:owner>")
	}
	b.WriteString("<D:timeout>Second-" + strconv.Itoa(secs) + "</D:timeout>")
	b.WriteString("<D:locktoken><D:href>" + lockToken(l.Token) + "</D:href></D:locktoken>")
	b.WriteString("<D:lockroot><D:href>" + esc(root) + "</D:href></D:lockroot></D:activelock>")
	return b.String()
}

func (h *Handler) writeLock(w http.ResponseWriter, r *http.Request, l *core.DAVLock, status int) error {
	w.Header().Set("Lock-Token", "<"+lockToken(l.Token)+">")
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(status)
	_, err := io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>`+"\n"+`<D:prop xmlns:D="DAV:"><D:lockdiscovery>`+
		h.activeLock(l, r.URL.EscapedPath())+`</D:lockdiscovery></D:prop>`)
	return err
}

// lock takes a lock, or refreshes one (no body, its token in If). LOCK on
// a name that doesn't exist yet creates the file empty (RFC 4918 7.3), as
// Finder expects. Locking needs the right to change the item; someone with
// view access gets 403, and Finder treats the file as read-only.
func (h *Handler) lock(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	if a.User.WritesPausedAt != nil {
		return core.Forbidden(a)
	}
	var info lockInfo
	has, err := readXML(r, &info)
	if err != nil {
		return err
	}
	if !has {
		ts := tokens(r.Header.Get("If"))
		if len(ts) == 0 {
			return &core.Error{Code: core.ErrInvalid, Msg: "LOCK needs a lockinfo body, or an If header to refresh a lock"}
		}
		if noise(segs) {
			return h.writeLock(w, r, &core.DAVLock{Token: ts[0], Exclusive: true, ExpiresAt: time.Now().Add(timeout(r))}, http.StatusOK)
		}
		l, err := h.S.RefreshDAVLock(r.Context(), a, ts[0], timeout(r))
		if errors.Is(err, core.ErrNotFound) {
			if wb, err := h.wbPath(r.Context(), a, segs); err != nil || wb {
				if err != nil {
					return err
				}
				return h.writeLock(w, r, &core.DAVLock{Token: ts[0], Exclusive: true, ExpiresAt: time.Now().Add(timeout(r))}, http.StatusOK)
			}
			return &core.Error{Code: errPrecondition, Msg: "that lock has expired; lock the file again"}
		}
		if err != nil {
			return err
		}
		return h.writeLock(w, r, l, http.StatusOK)
	}
	owner := strings.TrimSpace(info.Owner.Href)
	if owner == "" {
		owner = strings.TrimSpace(info.Owner.Text)
	}
	exclusive := info.Scope.Shared == nil
	if noise(segs) {
		// Never stored, so nothing to lock: hand back a token that works.
		l := &core.DAVLock{Token: uuid.Must(uuid.NewV7()), Exclusive: exclusive, Owner: owner, ExpiresAt: time.Now().Add(timeout(r))}
		return h.writeLock(w, r, l, http.StatusOK)
	}
	t, err := h.resolve(r.Context(), a, segs)
	if err != nil {
		return err
	}
	if t.held != nil || t.gen != nil || !t.exists() && !t.orphan {
		// Inside a generated folder that takes this person's write-backs:
		// a lock that holds nothing, and a new name held for them.
		wt, err := h.wbAt(r.Context(), a, t)
		if err != nil {
			return err
		}
		junk := false
		if wt == nil {
			if junk, err = h.junkHere(r.Context(), a, t); err != nil {
				return err
			}
		}
		switch {
		case junk:
			return h.writeLock(w, r, fakeLock(r, owner, exclusive), http.StatusOK)
		case wt != nil && !wt.Dir && !(t.held != nil && t.held.Kind == "dir"):
			status := http.StatusOK
			if !t.exists() {
				kind := "ghost"
				if wt.Temp {
					kind = "temp"
				}
				if _, err := h.S.HoldWriteBack(r.Context(), a, wt, kind, contentType(r, t.name), 0, nil); err != nil {
					return err
				}
				status = http.StatusCreated
			} else if err := h.S.TouchHeld(r.Context(), a, t.held); err != nil {
				return err // an open document's lock refresh keeps what it saved
			}
			w.Header().Set("X-Drive-Write-Back", wt.Mode)
			return h.writeLock(w, r, fakeLock(r, owner, exclusive), status)
		case t.held != nil:
			return errGenerated
		}
	}
	status := http.StatusOK
	switch {
	case t.virtual || len(segs) == 0:
		return &core.Error{Code: core.ErrForbidden, Msg: "this folder can't be locked"}
	case t.gen != nil:
		return errGenerated
	case t.orphan:
		return &core.Error{Code: core.ErrConflict, Msg: "its folder doesn't exist"}
	case !t.exists():
		parent := t.folder()
		if parent == nil {
			return &core.Error{Code: core.ErrForbidden, Msg: "items can't be added here"}
		}
		if err := h.S.CheckDAVLocks(r.Context(), a, parent.ID, false); err != nil {
			return err
		}
		n, _, err := h.S.SaveStream(r.Context(), a, core.UploadIn{ParentID: parent.ID, Name: segs[len(segs)-1],
			Mime: contentType(r, segs[len(segs)-1]), Conflict: "fail"}, strings.NewReader(""))
		if err != nil {
			return err
		}
		t, status = &res{node: n, up: t.up}, http.StatusCreated
	}
	// The lock goes on the real item, not a shortcut to it: writes are
	// checked against where the bytes live, whichever path they came by.
	n := t.node
	can := n.OwnCan(a)
	deep := t.dir() && !strings.EqualFold(r.Header.Get("Depth"), "0")
	// A deep lock holds a whole subtree against everyone else, so it takes
	// edit rights there, not just the right to add files.
	if (t.dir() && !can.Upload) || ((deep || !t.dir()) && !can.Write) {
		return core.Forbidden(a)
	}
	l, err := h.S.LockDAV(r.Context(), a, n.ID, exclusive, deep, owner, timeout(r))
	if err != nil {
		return err
	}
	return h.writeLock(w, r, l, status)
}

// unlock releases one of the caller's locks by its token, wherever the
// item has moved since.
func (h *Handler) unlock(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	ts := tokens(r.Header.Get("Lock-Token"))
	if len(ts) == 0 {
		return &core.Error{Code: core.ErrInvalid, Msg: "UNLOCK needs a Lock-Token header"}
	}
	if !noise(segs) {
		if err := h.S.UnlockDAV(r.Context(), a, ts[0]); err != nil {
			if wb, werr := h.wbPath(r.Context(), a, segs); err == core.ErrNotFound && (werr != nil || wb) {
				if werr != nil {
					return werr
				}
				w.WriteHeader(http.StatusNoContent)
				return nil
			}
			if err == core.ErrNotFound {
				return &core.Error{Code: core.ErrConflict, Msg: "no such lock of yours"}
			}
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
