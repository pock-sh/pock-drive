package httpapi

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// handle adapts the common "id from the path, call core, write JSON" shape.
func (h *Server) withID(name string, fn func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r, name)
		if err == nil {
			a := ActorFrom(r.Context())
			a.ForceManaged = forced(r)
			err = fn(w, r, a, id)
		}
		if err != nil {
			h.fail(w, r, err)
		}
	}
}

// inPublication applies ?publication=<frozen folder id>: when that folder's
// freeze is ready and the node is reachable from it, listings and reads use
// its frozen results. It never hides a readable node: otherwise results
// are live and the node says why (publication_state).
func (h *Server) inPublication(r *http.Request, a core.Actor, id uuid.UUID) (context.Context, error) {
	v := r.URL.Query().Get("publication")
	if v == "" {
		return r.Context(), nil
	}
	folder, err := uuid.Parse(v)
	if err != nil {
		folder = uuid.Nil
	}
	return h.S.InPublication(r.Context(), a, folder, id)
}

func (h *Server) getNode(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ctx, err := h.inPublication(r, a, id)
		if err != nil {
			return err
		}
		n, path, err := h.S.Get(ctx, a, id)
		if err != nil {
			return err
		}
		n.Publication, n.PublicationState = core.PublicationOf(ctx), core.PublicationStateOf(ctx)
		writeJSON(w, 200, map[string]any{"node": n, "path": path})
		return nil
	})(w, r)
}

func (h *Server) children(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ctx, err := h.inPublication(r, a, id)
		if err != nil {
			return err
		}
		q := r.URL.Query()
		p, err := h.S.Children(ctx, a, id, core.ListOpts{Sort: q.Get("sort"), Order: q.Get("order"), Cursor: q.Get("cursor"), Limit: queryInt(r, "limit")})
		if err != nil {
			return err
		}
		if pub, state := core.PublicationOf(ctx), core.PublicationStateOf(ctx); pub != nil || state != "" {
			for _, n := range p.Items {
				n.Publication, n.PublicationState = pub, state
			}
		}
		writeJSON(w, 200, p)
		return nil
	})(w, r)
}

func (h *Server) createFolder(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Name       string       `json:"name"`
			Conflict   string       `json:"conflict"`
			ModifiedAt core.ModTime `json:"modified_at"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if in.Conflict == "" {
			in.Conflict = r.URL.Query().Get("conflict")
		}
		mod, err := in.ModifiedAt.Resolve()
		if err != nil {
			return err
		}
		if done, err := writeBackAnswer(w)(h.S.WriteBackMkdir(r.Context(), a, id, in.Name)); done || err != nil {
			return err
		}
		n, err := h.S.CreateFolderAt(r.Context(), a, id, in.Name, in.Conflict, mod)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, n)
		return nil
	})(w, r)
}

func (h *Server) updateNode(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.UpdateIn
		if err := decode(r, &in); err != nil {
			return err
		}
		if done, err := writeBackAnswer(w)(h.S.WriteBackMove(r.Context(), a, id, in)); done || err != nil {
			return err
		}
		n, err := h.S.Update(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, 200, n)
		return nil
	})(w, r)
}

func (h *Server) trashNode(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if done, err := writeBackAnswer(w)(h.S.WriteBackDelete(r.Context(), a, id)); done || err != nil {
			return err
		}
		if err := h.S.Trash(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) restoreNode(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		n, err := h.S.Restore(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, n)
		return nil
	})(w, r)
}

func (h *Server) purge(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.Purge(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) page(fn func(r *http.Request, a core.Actor) (*core.Page[*core.Node], error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := fn(r, ActorFrom(r.Context()))
		if err != nil {
			h.fail(w, r, err)
			return
		}
		writeJSON(w, 200, p)
	}
}

func (h *Server) trash(w http.ResponseWriter, r *http.Request) {
	h.page(func(r *http.Request, a core.Actor) (*core.Page[*core.Node], error) {
		return h.S.ListTrash(r.Context(), a)
	})(w, r)
}

func (h *Server) shared(w http.ResponseWriter, r *http.Request) {
	h.page(func(r *http.Request, a core.Actor) (*core.Page[*core.Node], error) { return h.S.Shared(r.Context(), a) })(w, r)
}

func (h *Server) recent(w http.ResponseWriter, r *http.Request) {
	h.page(func(r *http.Request, a core.Actor) (*core.Page[*core.Node], error) { return h.S.Recent(r.Context(), a) })(w, r)
}

func (h *Server) resolve(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	n, rest, err := h.S.Resolve(r.Context(), a, r.URL.Query().Get("uri"), r.URL.Query().Get("path"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if len(rest) > 0 {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	writeJSON(w, 200, n)
}

// indexStates answers the index state of files a listing shows as still
// being read, so it can poll those rows instead of re-listing the folder.
func (h *Server) indexStates(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []uuid.UUID `json:"ids"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	items, err := h.S.IndexStates(r.Context(), ActorFrom(r.Context()), in.IDs)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (h *Server) content(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ctx, err := h.inPublication(r, a, id)
		if err != nil {
			return err
		}
		u, err := h.S.ContentURL(ctx, a, id, r.URL.Query().Get("version"), r.URL.Query().Get("disposition"))
		if err != nil {
			return err
		}
		redirect(w, r, u)
		return nil
	})(w, r)
}

func (h *Server) thumbnail(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		// Only with a worker to make one: opening the content has effects
		// of its own (it builds a generated file), which a thumbnail request
		// must not have when the built-in thumbnail will answer anyway.
		if h.S.MeshOnline(r.Context()) {
			if c, err := h.S.Download(r.Context(), a, id, ""); err == nil {
				if h.serveExtensionThumbnail(w, r, id, c) {
					return nil
				}
			}
		}
		u, err := h.S.ThumbnailURL(r.Context(), a, id)
		if err != nil {
			return err
		}
		redirect(w, r, u)
		return nil
	})(w, r)
}

// redirect sends the browser to a short-lived signed URL. ?redirect=0 returns
// it as JSON instead (for agents and the preview pane).
func redirect(w http.ResponseWriter, r *http.Request, u string) {
	if r.URL.Query().Get("redirect") == "0" {
		writeJSON(w, 200, map[string]string{"url": u})
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, u, http.StatusFound)
}

func (h *Server) versions(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		v, err := h.S.Versions(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, items(v))
		return nil
	})(w, r)
}

func (h *Server) text(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		c, err := h.S.Text(r.Context(), a, id, r.URL.Query().Get("version"))
		if err != nil {
			return err
		}
		if c == nil {
			c = []core.TextChunk{}
		}
		writeJSON(w, 200, map[string]any{"chunks": c})
		return nil
	})(w, r)
}

func (h *Server) activity(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		p, err := h.S.NodeActivity(r.Context(), a, id, core.EventQuery{Cursor: r.URL.Query().Get("cursor"),
			Limit: queryInt(r, "limit"), IncludeRoutine: queryBool(r, "include_routine")})
		if err != nil {
			return err
		}
		writeJSON(w, 200, p)
		return nil
	})(w, r)
}

func (h *Server) search(w http.ResponseWriter, r *http.Request) {
	in, err := searchParams(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.S.Search(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

// searchParams reads ?q=&folder_id=&limit=&type=pdf,image&modified_after=
// &modified_before=&owner=me|<user id>&quick=1&all=1&tag=<filter> (repeated)
// &sort=tag:<name>&order=asc|desc&cursor=. Dates are RFC 3339 or YYYY-MM-DD
// (UTC midnight).
func searchParams(r *http.Request) (core.SearchIn, error) {
	q := r.URL.Query()
	folder, err := queryID(r, "folder_id")
	if err != nil {
		return core.SearchIn{}, err
	}
	run, err := searchRun(r)
	if err != nil {
		return core.SearchIn{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(q.Get("mode")))
	if mode != "exact" && mode != "semantic" && mode != "hybrid" {
		mode = ""
	}
	in := core.SearchIn{Q: q.Get("q"), Folder: folder, Limit: run.Limit, Quick: queryBool(r, "quick"),
		All: queryBool(r, "all"), Cursor: run.Cursor, Sort: run.Sort, Desc: run.Desc, Mode: mode}
	if err := searchExtras(r, &in); err != nil { // search_extras.go: lite, group
		return in, err
	}
	for _, v := range q["tag"] {
		f, err := core.ParseTagFilter(v)
		if err != nil {
			return in, err
		}
		in.Tags = append(in.Tags, f)
	}
	for _, v := range q["type"] {
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				in.Types = append(in.Types, t)
			}
		}
	}
	for key, dst := range map[string]**time.Time{"modified_after": &in.After, "modified_before": &in.Before} {
		v := q.Get(key)
		if v == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			if t, err = time.Parse(time.DateOnly, v); err != nil {
				return in, &core.Error{Code: core.ErrInvalid, Msg: key + " must be a date (YYYY-MM-DD) or RFC 3339 time"}
			}
		}
		*dst = &t
	}
	switch owner := q.Get("owner"); owner {
	case "":
	case "me":
		if u := ActorFrom(r.Context()).User; u != nil {
			in.Owner = &u.ID
		}
	default:
		id, err := uuid.Parse(owner)
		if err != nil {
			return in, &core.Error{Code: core.ErrInvalid, Msg: "owner must be me or a user id"}
		}
		in.Owner = &id
	}
	return in, nil
}

// searchRun reads the paging and order of a search or saved search run:
// ?limit=&cursor=&sort=&order=asc|desc. Search checks sort itself.
func searchRun(r *http.Request) (core.SavedRun, error) {
	q := r.URL.Query()
	run := core.SavedRun{Limit: queryInt(r, "limit"), Cursor: q.Get("cursor"), Sort: q.Get("sort")}
	switch q.Get("order") {
	case "", "asc":
	case "desc":
		run.Desc = true
	default:
		return run, &core.Error{Code: core.ErrInvalid, Msg: "order must be asc or desc"}
	}
	return run, nil
}

// ---- Uploads ----

func (h *Server) startUpload(w http.ResponseWriter, r *http.Request) {
	var in struct {
		core.UploadIn
		// The client's own modified time for the file (core/modtime.go).
		ModifiedAt core.ModTime `json:"modified_at"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	// Checked before anything is created: a refused time leaves no upload
	// behind, so a retry without it is a clean start.
	mod, err := in.ModifiedAt.Resolve()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	a := ActorFrom(r.Context())
	a.ForceManaged = forced(r)
	t, err := h.S.StartUpload(r.Context(), a, in.UploadIn)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if mod != nil && t.WriteBack == nil {
		if err := h.S.SetUploadModifiedAt(r.Context(), a, t.UploadID, *mod); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, t)
}

// checkUploads answers which files about to be uploaded are already there.
func (h *Server) checkUploads(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Files []core.UploadCheckIn `json:"files"`
		// MtimeHint asks for probable: true on same size + same modified_at.
		MtimeHint bool `json:"mtime_hint"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	// Per person, in the shared limiter (as geocoding): one call is up to
	// MaxUploadCheck files in MaxUploadCheckFolders folders, so this bounds
	// the database work one person can ask for in a minute.
	a := ActorFrom(r.Context())
	if a.User != nil && !h.limiter.allowUpTo("upload-check:"+a.User.ID.String(), cmp.Or(h.UploadCheckPerMin, h.limiter.limit)) {
		w.Header().Set("Retry-After", "60")
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	items, err := h.S.CheckUploadsHinted(r.Context(), a, in.Files, in.MtimeHint)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

type completeIn struct {
	Parts []blob.Part `json:"parts"`
}

// signedInCompleteIn is what a signed-in uploader may send at complete
// (upload links send completeIn).
type signedInCompleteIn struct {
	completeIn
	// The client's own modified time for this version (core/modtime.go);
	// wins over the one given at start.
	ModifiedAt core.ModTime `json:"modified_at"`
	// SHA256 the client computed (core/checksum.go): checked now when the
	// upload is one PUT, else by the worker.
	SHA256 string `json:"sha256"`
}

func (h *Server) completeUpload(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in signedInCompleteIn
		if err := decode(r, &in); err != nil {
			return err
		}
		mod, err := in.ModifiedAt.Resolve()
		if err != nil {
			return err
		}
		if wb, err := h.S.CompleteWriteBackUpload(r.Context(), a, id); err != nil || wb != nil {
			if err != nil {
				return err
			}
			// Sent to a generated folder whose rule captures writes: the
			// folder is unchanged; the response is the entry written to (the
			// generated file, or the new name as sent) and what was recorded.
			w.Header().Set("X-Drive-Write-Back", wb.Outcome.Mode)
			if n, _, err := h.S.Get(r.Context(), a, wb.NodeID); err == nil {
				writeJSON(w, 200, struct {
					*core.Node
					WriteBack core.WriteBackOutcome `json:"write_back"`
				}{n, wb.Outcome})
				return nil
			}
			writeJSON(w, 200, map[string]any{"id": wb.NodeID, "name": wb.Name, "parent_id": wb.Parent, "kind": "file",
				"size": wb.Size, "mime": wb.Mime, "write_back": wb.Outcome})
			return nil
		}
		if mod != nil {
			if err := h.S.SetUploadModifiedAt(r.Context(), a, id, *mod); err != nil {
				return err
			}
		}
		if in.SHA256 != "" {
			if err := h.S.ClaimUploadChecksum(r.Context(), a, id, in.SHA256); err != nil {
				return err
			}
		}
		nodeID, refused, err := h.S.CompleteUploadTagged(r.Context(), a, id, in.Parts)
		if err != nil {
			return err
		}
		n, _, err := h.S.Get(r.Context(), a, nodeID)
		if err != nil {
			return err
		}
		// The file landed either way; tags_refused says why its tags didn't.
		writeJSON(w, 200, struct {
			*core.Node
			TagsRefused string `json:"tags_refused,omitempty"`
		}{n, refused})
		return nil
	})(w, r)
}

func (h *Server) pendingUploads(w http.ResponseWriter, r *http.Request) {
	us, err := h.S.PendingUploads(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(us))
}

func (h *Server) uploadState(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		st, err := h.S.UploadState(r.Context(), a, id)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, st)
		return nil
	})(w, r)
}

type partsIn struct {
	Numbers []int32 `json:"numbers"`
}

func (h *Server) uploadParts(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in partsIn
		if err := decode(r, &in); err != nil {
			return err
		}
		ps, err := h.S.UploadPartURLs(r.Context(), a, id, in.Numbers)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"parts": ps})
		return nil
	})(w, r)
}

func (h *Server) abortUpload(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.AbortUpload(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

// ---- Shortcuts and covers ----

func (h *Server) createShortcut(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			TargetID uuid.UUID `json:"target_id"`
			Name     string    `json:"name"`
			Conflict string    `json:"conflict"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		n, err := h.S.CreateShortcut(r.Context(), a, id, in.TargetID, in.Name, in.Conflict)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, n)
		return nil
	})(w, r)
}

// retargetShortcut points a shortcut at another item in place.
func (h *Server) retargetShortcut(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			TargetID uuid.UUID `json:"target_id"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if in.TargetID == uuid.Nil {
			return &core.Error{Code: core.ErrInvalid, Msg: "target_id is required"}
		}
		n, err := h.S.RetargetShortcut(r.Context(), a, id, in.TargetID)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, n)
		return nil
	})(w, r)
}

// cover redirects to the folder's cover image.
func (h *Server) cover(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		u, err := h.S.CoverURL(r.Context(), a, id)
		if err != nil {
			return err
		}
		redirect(w, r, u)
		return nil
	})(w, r)
}

// setCover takes the image itself as the body, or JSON {"from_id": file}
// to use a file's picture.
func (h *Server) setCover(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var (
			n   *core.Node
			err error
		)
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			var in struct {
				FromID uuid.UUID `json:"from_id"`
			}
			if err := decode(r, &in); err != nil {
				return err
			}
			n, err = h.S.SetCoverFrom(r.Context(), a, id, in.FromID)
		} else {
			body, rerr := io.ReadAll(io.LimitReader(r.Body, core.CoverMaxBytes+1))
			if rerr != nil {
				return &core.Error{Code: core.ErrInvalid, Msg: "couldn't read the image"}
			}
			n, err = h.S.SetCover(r.Context(), a, id, body)
		}
		if err != nil {
			return err
		}
		writeJSON(w, 200, n)
		return nil
	})(w, r)
}

func (h *Server) removeCover(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.RemoveCover(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) setAutoThumbnail(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if in.Enabled == nil {
			return &core.Error{Code: core.ErrInvalid, Msg: "enabled is required"}
		}
		n, err := h.S.SetAutoThumbnail(r.Context(), a, id, *in.Enabled)
		return send(w, 200, n, err)
	})(w, r)
}

func (h *Server) shortcutsTo(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		p, err := h.S.ShortcutsTo(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, p)
		return nil
	})(w, r)
}

func (h *Server) setSeal(seal bool) http.HandlerFunc {
	return h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.SetSeal(r.Context(), a, id, seal); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// writeBackAnswer answers a write the rule of a generated folder records
// (docs/transforms.md, "Write-backs"): 202 with the outcome for a capture,
// the error for a signal (403 generated_write_recorded). done is false when
// the write wasn't one (out nil and no error): handle it as before.
func writeBackAnswer(w http.ResponseWriter) func(out *core.WriteBackOutcome, err error) (bool, error) {
	return func(out *core.WriteBackOutcome, err error) (bool, error) {
		if out != nil {
			w.Header().Set("X-Drive-Write-Back", out.Mode)
		}
		if err != nil || out == nil {
			return out != nil, err
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"write_back": out})
		return true, nil
	}
}
