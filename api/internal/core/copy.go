package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Copying inside the drive (docs/api.md "Copy"). A copy is a new tree of real
// nodes: files get a server-side copy of their current bytes (the stored
// object is never shared between nodes: purging either side deletes its own
// objects), folders are recreated, and shortcuts point where the originals
// do. Generated folders and files are computed at listing time and are not
// nodes, so walking node_paths never reaches them.
//
// It reads with the caller's own lasting access, like a zip download: an
// admin's override of a restricted area never carries content out of it,
// and neither does a grant that expires. Everything in the folder must be
// readable or nothing is copied.
//
// The bytes are copied before the one transaction that writes the rows, so
// that transaction is short (a handful of statements, whatever the size).
// It first share-locks every row the access checks read, then writes, then
// checks again everything the plan relied on, so a restriction, revoke,
// trash or purge made while the bytes were copying fails the copy instead
// of landing in it. Each object's key is recorded in copy_objects before
// storage writes it, and the row goes when the version is made: what a
// stopped process leaves behind is found and deleted by ReapCopies.
//
// Shortcuts are copied as shortcuts and never followed, so a copy ends
// whatever they point at, a folder holding them included.

// CopyNodeMax and CopyBytesMax cap one copy request.
var (
	CopyNodeMax        = 1000
	CopyBytesMax int64 = 20 << 30
)

const (
	// copyWorkers is how many objects are copied at once.
	copyWorkers = 8
	// copyOrphanAge is how long a recorded object may stay uncommitted
	// before the reaper deletes it: far longer than any capped copy takes.
	copyOrphanAge = 6 * time.Hour
	// copyRequestAge is how long an idempotency key is remembered.
	copyRequestAge = 24 * time.Hour
	// A running copy moves its key's heartbeat every copyBeat; a key whose
	// heartbeat is older than copyLease belongs to a copy that died.
	copyBeat  = 5 * time.Second
	copyLease = 30 * time.Second
	// copyCommitTimeout bounds writing a copy's rows, which no longer
	// stops when the request does.
	copyCommitTimeout = 2 * time.Minute
	// copyCommitTries is how often the rows are written after a deadlock
	// or serialization failure.
	copyCommitTries = 3
)

type CopyIn struct {
	ParentID uuid.UUID `json:"parent_id"`
	// Name defaults to the original's.
	Name string `json:"name"`
	// Conflict is "fail" (409 when the name is taken, the default) or
	// "rename" (the next free "name (n).ext").
	Conflict string `json:"conflict"`
	// IdempotencyKey (the Idempotency-Key header): a repeat with the same
	// key gets the first copy's answer instead of a second copy.
	IdempotencyKey string `json:"-"`
}


// CopyResult is the new top item and what was made.
type CopyResult struct {
	Node      *Node `json:"node"`
	Folders   int   `json:"folders"`
	Files     int   `json:"files"`
	Shortcuts int   `json:"shortcuts"`
	Bytes     int64 `json:"bytes"`
}

// CopyProgress is how far a running copy has got.
type CopyProgress struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type copyItem struct {
	id, parent  uuid.UUID
	newID       uuid.UUID
	kind, name  string
	mime        string
	key         string // a file's current object
	srcVersion  *uuid.UUID
	newKey      string
	versionID   uuid.UUID
	size        int64
	sha         *string
	crc         *int64
	processing  *string // the source version's class (deferred.go): a copy inherits it
	targetID    *uuid.UUID
	targetURI   *string
	targetDir   *bool
	readable    bool
	lasting     bool
	inProgress  bool
	parentIndex int
}

// CopyPlan is a checked copy waiting to run. Done is set instead when the
// request repeats one that already finished (same idempotency key).
type CopyPlan struct {
	Done *CopyResult
	// Items, Files and Bytes are what running it copies.
	Items, Files int
	Bytes        int64

	s        *Service
	a        Actor
	in       CopyIn
	src      *Node
	dest     *Node
	name     string
	items    []copyItem
	res      CopyResult
	runID    uuid.UUID
	request  bool   // holds an idempotency key row to settle
	stopBeat func() // stops the key's heartbeat
}

// CopyNode copies a file, a shortcut or a folder with everything in it
// into another folder.
func (s *Service) CopyNode(ctx context.Context, a Actor, id uuid.UUID, in CopyIn) (*CopyResult, error) {
	p, err := s.PrepareCopy(ctx, a, id, in)
	if err != nil {
		return nil, err
	}
	if p.Done != nil {
		return p.Done, nil
	}
	return p.Run(ctx, nil)
}

// PrepareCopy checks a copy and lists what it copies, without copying
// anything. Run (or Abandon) must follow unless Done is set.
func (s *Service) PrepareCopy(ctx context.Context, a Actor, id uuid.UUID, in CopyIn) (plan *CopyPlan, err error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	if in.Conflict != "" && in.Conflict != "fail" && in.Conflict != "rename" {
		return nil, errf(ErrInvalid, `conflict is "fail" or "rename"`)
	}
	if in.ParentID == uuid.Nil {
		return nil, errf(ErrInvalid, "parent_id is required")
	}
	if len(in.IdempotencyKey) > 200 {
		return nil, errf(ErrInvalid, "the idempotency key is longer than 200 characters")
	}
	p := &CopyPlan{s: s, a: a, in: in, runID: newID(), stopBeat: func() {}}
	if in.IdempotencyKey != "" {
		done, err := s.claimCopyRequest(ctx, a, id, in, p.runID)
		if err != nil {
			return nil, err
		}
		if done != nil {
			return &CopyPlan{Done: done}, nil
		}
		p.request = true
		p.beat()
		defer func() {
			if err != nil {
				p.Abandon()
			}
		}()
	}
	if _, found, err := s.loadGenerated(ctx, s.DB, a, id); err != nil {
		return nil, err
	} else if found {
		return nil, ErrGeneratedTransfer
	}
	if err := s.refuseGenerated(ctx, s.DB, a, in.ParentID); err != nil {
		return nil, err
	}
	src, err := s.LoadOwn(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if src.ParentID == nil {
		return nil, errf(ErrInvalid, "the whole drive can't be copied; copy the folders inside it")
	}
	if src.Kind == "file" && src.CurrentVersion == nil {
		return nil, errf(ErrInvalid, fmt.Sprintf("“%s” is still uploading", src.Name))
	}
	dest, err := s.copyDest(ctx, s.DB, a, in.ParentID)
	if err != nil {
		return nil, err
	}
	name := in.Name
	if name == "" {
		name = src.Name
	}
	if name, err = ValidateName(name); err != nil {
		return nil, err
	}
	// Refused before any bytes are copied; the commit checks (and records
	// a forced copy) again.
	if err := s.guardTree(ctx, s.DB, a, dest.ID, name, "added here", false); err != nil {
		return nil, err
	}
	if src.Kind == "folder" {
		inside, err := isWithin(ctx, s.DB, dest.ID, src.ID)
		if err != nil {
			return nil, err
		}
		if inside {
			return nil, errf(ErrInvalid, "can't copy a folder into itself")
		}
	}
	items, err := s.planCopy(ctx, a, src)
	if err != nil {
		return nil, err
	}
	if in.Conflict != "rename" {
		// Refused before any bytes are copied; checked again on commit.
		taken, err := nameTaken(ctx, s.DB, dest.ID, name)
		if err != nil {
			return nil, err
		}
		if taken {
			return nil, errf(ErrConflict, "an item with that name already exists")
		}
	}
	var keys []string
	for _, it := range items {
		switch it.kind {
		case "folder":
			p.res.Folders++
		case "file":
			p.res.Files++
			p.res.Bytes += it.size
			keys = append(keys, it.key)
		default:
			p.res.Shortcuts++
		}
	}
	if p.res.Bytes > CopyBytesMax {
		return nil, errf(ErrInvalid, copyTooBig(formatSize(p.res.Bytes)))
	}
	if n, err := s.readableOriginals(ctx, a, keys); err != nil {
		return nil, err
	} else if n > 0 {
		return nil, &Error{Code: ErrArchived, Msg: fmt.Sprintf("%d of the files to copy are in deep archive. Restore them first.", n),
			Extra: map[string]any{"archived_files": n}}
	}
	if err := s.checkQuota(ctx, s.DB, dest.ID, p.res.Bytes); err != nil {
		return nil, err
	}
	p.src, p.dest, p.name, p.items = src, dest, name, items
	p.Items, p.Files, p.Bytes = len(items), p.res.Files, p.res.Bytes
	return p, nil
}

// copyDest loads the destination and checks the caller may add to it with
// their own access.
func (s *Service) copyDest(ctx context.Context, q querier, a Actor, id uuid.UUID) (*Node, error) {
	if d, err := s.loadNode(ctx, q, a, id, false); err != nil {
		return nil, err
	} else if d.Kind != "folder" {
		return nil, errf(ErrInvalid, "copy into a folder")
	}
	dest, err := s.require(ctx, q, a, id, func(c Can) bool { return c.Upload })
	if err != nil {
		return nil, err
	}
	if !dest.OwnCan(a).Upload {
		return nil, Forbidden(a)
	}
	return dest, nil
}

// copyTooBig refuses a copy over the caps, saying what they are.
func copyTooBig(what string) string {
	return fmt.Sprintf("that's %s, and one copy can hold up to %s items and %s; copy smaller folders", what, formatCount(CopyNodeMax), formatSize(CopyBytesMax))
}

// Abandon lets go of a prepared copy that won't run.
func (p *CopyPlan) Abandon() {
	p.stopBeat()
	if p.request {
		p.request = false
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := p.s.DB.Exec(ctx, `DELETE FROM copy_requests WHERE actor_id = $1 AND key = $2 AND run_id = $3 AND result IS NULL`,
			p.a.User.ID, p.in.IdempotencyKey, p.runID); err != nil {
			p.s.Log.Warn("release copy request", "err", err)
		}
	}
}

// beat keeps this copy's idempotency key alive while it runs, so a retry
// knows it isn't dead.
func (p *CopyPlan) beat() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(copyBeat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if _, err := p.s.DB.Exec(ctx, `UPDATE copy_requests SET heartbeat_at = now() WHERE actor_id = $1 AND key = $2 AND run_id = $3 AND result IS NULL`,
					p.a.User.ID, p.in.IdempotencyKey, p.runID); err != nil && ctx.Err() == nil {
					p.s.Log.Warn("copy heartbeat", "err", err)
				}
			}
		}
	}()
	var once sync.Once
	p.stopBeat = func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

// copyOutcome is what is known about a copy's rows.
type copyOutcome int

const (
	copyNotCommitted copyOutcome = iota // rolled back, or never sent
	copyCommitted
	copyUnknown // COMMIT was sent and its answer lost
)

// Run copies the objects and then writes the rows. progress, when set, is
// called as each file's object is copied.
//
// The request's context stops the copy only while bytes are copying. Once
// they are, the rows are written on a context of their own (bounded by
// copyCommitTimeout): a cancel arriving while COMMIT is in flight can't
// make it look failed and have its objects deleted under committed
// versions. Objects are deleted inline only when the transaction surely
// rolled back, and never one a version uses; when the outcome is unknown
// they are left to ReapCopies.
func (p *CopyPlan) Run(ctx context.Context, progress func(CopyProgress)) (res *CopyResult, err error) {
	s, a := p.s, p.a
	items := p.items
	outcome := copyNotCommitted
	defer func() {
		switch outcome {
		case copyCommitted:
			p.stopBeat()
		case copyUnknown:
			p.Abandon() // the key's row only goes if the result never landed
		default:
			p.drop()
			p.Abandon()
		}
	}()

	// Record every destination key before storage writes it.
	var newKeys []string
	for i := range items {
		if items[i].kind == "file" {
			items[i].newKey = "objects/" + items[i].versionID.String()
			newKeys = append(newKeys, items[i].newKey)
		}
	}
	if len(newKeys) > 0 {
		if _, err := s.DB.Exec(ctx, `INSERT INTO copy_objects (object_key, run_id) SELECT k, $2 FROM unnest($1::text[]) AS k`, newKeys, p.runID); err != nil {
			return nil, err
		}
	}
	if err := s.copyObjects(ctx, items, progress); err != nil {
		return nil, err
	}
	if s.Hooks.BeforeCopyCommit != nil {
		s.Hooks.BeforeCopyCommit()
	}

	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), copyCommitTimeout)
	defer cancel()
	for attempt := 1; ; attempt++ {
		began := time.Now()
		var sent bool
		_, sent, err = p.commit(wctx, ctx)
		if err == nil {
			if s.Hooks.CopyCommitted != nil {
				s.Hooks.CopyCommitted(len(items), time.Since(began))
			}
			break
		}
		var pe *pgconn.PgError
		if sent && !errors.As(err, &pe) {
			// COMMIT went out and its answer was lost: look. If the rows
			// aren't there yet a slow COMMIT could still land them, so the
			// objects are left to the reaper rather than deleted here.
			landed, lerr := p.landed(wctx)
			if lerr != nil || !landed {
				outcome = copyUnknown
				s.Log.Error("copy commit outcome unknown; its objects are left to the reaper", "run", p.runID, "err", err, "check", lerr)
				return nil, err
			}
			s.Log.Warn("copy committed though COMMIT reported an error", "run", p.runID, "err", err)
			err = nil
			break
		}
		// Refused by the database (the transaction rolled back), or never sent.
		if attempt < copyCommitTries && retryable(err) {
			continue // the bytes are copied: writing the rows again is cheap
		}
		return nil, err
	}
	outcome = copyCommitted
	p.request = false
	n, err := s.loadTagged(ctx, a, items[0].newID)
	if err != nil {
		if ctx.Err() == nil {
			return nil, err
		}
		// The caller went away after the copy committed.
		return nil, ctx.Err()
	}
	out := p.res
	out.Node = n
	return &out, nil
}

// retryable is a deadlock or serialization failure: the transaction can be
// run again as it was.
func retryable(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "40P01" || pe.Code == "40001")
}

// landed reports whether the copy's rows are there.
func (p *CopyPlan) landed(ctx context.Context) (bool, error) {
	var ok bool
	err := p.s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE id = $1)`, p.items[0].newID).Scan(&ok)
	return ok, err
}

// commit writes the copy's rows in one transaction. sent says COMMIT went
// to the database (an error then leaves the outcome open). reqCtx is the
// request's context, for the CopyCommitting hook.
func (p *CopyPlan) commit(ctx, reqCtx context.Context) (name string, sent bool, err error) {
	tx, err := p.s.DB.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if name, err = p.write(ctx, tx); err != nil {
		return "", false, err
	}
	if h := p.s.Hooks.CopyCommitting; h != nil {
		if err := h(reqCtx); err != nil {
			return "", false, err
		}
	}
	err = tx.Commit(ctx)
	if err == nil && p.s.Hooks.CopyCommitErr != nil {
		err = p.s.Hooks.CopyCommitErr()
	}
	return name, true, err
}

// write is the copy's transaction: take the locks, write every row in a
// handful of statements, and last of all check again everything the plan
// relied on.
func (p *CopyPlan) write(ctx context.Context, tx pgx.Tx) (string, error) {
	s, a := p.s, p.a
	items := p.items
	root := &items[0]
	if err := p.lock(ctx, tx); err != nil {
		return "", err
	}
	if err := s.checkQuota(ctx, tx, p.dest.ID, p.res.Bytes); err != nil {
		return "", err
	}
	// The top item's name is settled here: a name taken since freeName
	// looked (another copy committing the same "name (1)") is retried in
	// the database, never by copying again.
	name, err := s.insertFreeNamed(ctx, tx, a, root.newID, p.dest.ID, root.kind, p.name, root.mime, p.in.Conflict == "rename")
	if err != nil {
		return "", err
	}
	if root.kind == "shortcut" {
		if _, err := tx.Exec(ctx, `UPDATE nodes SET target_id = $2, target_uri = $3, target_folder = $4 WHERE id = $1`,
			root.newID, root.targetID, root.targetURI, root.targetDir); err != nil {
			return "", err
		}
	}
	if err := insertCopyTree(ctx, tx, items, p.dest.ID, a.userID()); err != nil {
		return "", err
	}
	var (
		vids, vnodes []uuid.UUID
		vkeys, vmime []string
		vsize        []int64
		vsha         []*string
		vcrc         []*int64
		vproc        []*string
		// The copies' processing, by class (deferred.go): a copy inherits
		// its source's, so copying a folder of deferred frames doesn't
		// queue them all at normal priority.
		normal, deferred, deferredIn []uuid.UUID
	)
	for i, it := range items {
		if it.kind == "file" {
			vids, vnodes, vkeys, vmime = append(vids, it.versionID), append(vnodes, it.newID), append(vkeys, it.newKey), append(vmime, it.mime)
			vsize, vsha, vcrc, vproc = append(vsize, it.size), append(vsha, it.sha), append(vcrc, it.crc), append(vproc, it.processing)
			folder := p.dest.ID
			if i > 0 {
				folder = items[it.parentIndex].newID
			}
			switch deref(it.processing) {
			case ProcessingNone:
			case ProcessingDeferred:
				deferred, deferredIn = append(deferred, it.versionID), append(deferredIn, folder)
			default:
				normal = append(normal, it.versionID)
			}
		}
	}
	if len(vids) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO versions (id, node_id, number, object_key, size, mime, sha256, crc32, status, created_by, ready_at, immutable_object, processing)
			SELECT v, n, 1, k, sz, m, sha, crc, 'ready', $8::uuid, now(), true, pr
			FROM unnest($1::uuid[], $2::uuid[], $3::text[], $4::bigint[], $5::text[], $6::text[], $7::bigint[], $9::text[]) AS t(v, n, k, sz, m, sha, crc, pr)`,
			vids, vnodes, vkeys, vsize, vmime, vsha, vcrc, a.userID(), vproc); err != nil {
			return "", err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes n SET current_version_id = t.v, size = t.sz
			FROM unnest($1::uuid[], $2::uuid[], $3::bigint[]) AS t(id, v, sz) WHERE n.id = t.id`, vnodes, vids, vsize); err != nil {
			return "", err
		}
		// The objects are now held by versions: no longer the reaper's.
		tag, err := tx.Exec(ctx, `DELETE FROM copy_objects WHERE run_id = $1`, p.runID)
		if err != nil {
			return "", err
		}
		if int(tag.RowsAffected()) != len(vids) {
			return "", errf(ErrConflict, "the copy took too long and was cleaned up; try again")
		}
	}
	if err := copyModifiedTimes(ctx, tx, items); err != nil {
		return "", err
	}
	// Whoever copies a folder they couldn't otherwise share manages the
	// copy, as with a new folder (a service never: CreateFolder).
	if root.kind == "folder" && p.dest.rawRank < RankManager && !a.User.IsAdmin() && !a.User.IsService() {
		if _, err := tx.Exec(ctx, `INSERT INTO grants (id, node_id, principal_type, principal_id, role, created_by)
			VALUES ($1,$2,'user',$3,'manager',$3)`, newID(), root.newID, a.User.ID); err != nil {
			return "", err
		}
	}
	if len(normal) > 0 {
		if _, err := tx.Exec(ctx, `WITH queued AS (INSERT INTO jobs (kind, payload)
				SELECT 'extract', jsonb_build_object('version_id', v) FROM unnest($1::uuid[]) AS v)
			SELECT pg_notify('drive_jobs', 'extract')`, normal); err != nil {
			return "", err
		}
	}
	if len(deferred) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO jobs (kind, payload)
			SELECT 'extract', jsonb_build_object('version_id', v, 'priority', 'deferred', 'folder', f)
			FROM unnest($1::uuid[], $2::uuid[]) AS t(v, f)`, deferred, deferredIn); err != nil {
			return "", err
		}
		seen := map[uuid.UUID]bool{}
		for _, f := range deferredIn {
			if !seen[f] {
				seen[f] = true
				if err := s.bumpDeferredFolder(ctx, tx, f); err != nil {
					return "", err
				}
			}
		}
	}
	if p.request {
		stored, _ := json.Marshal(map[string]any{"node_id": root.newID, "folders": p.res.Folders, "files": p.res.Files,
			"shortcuts": p.res.Shortcuts, "bytes": p.res.Bytes})
		tag, err := tx.Exec(ctx, `UPDATE copy_requests SET result = $4 WHERE actor_id = $1 AND key = $2 AND run_id = $3`,
			a.User.ID, p.in.IdempotencyKey, p.runID, stored)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() != 1 {
			// A retry took the key over after this copy's heartbeat stopped.
			return "", errf(ErrConflict, "a retry of this copy took over from it; nothing was copied here")
		}
	}
	if err := s.emit(ctx, tx, a, EventIn{Type: "node.copied", NodeID: &root.newID, Data: map[string]any{
		"name": name, "parent_id": p.dest.ID, "from_id": p.src.ID, "kind": root.kind,
		"folders": p.res.Folders, "files": p.res.Files, "shortcuts": p.res.Shortcuts, "bytes": p.res.Bytes}}); err != nil {
		return "", err
	}
	// Last, with everything it reads locked since the start.
	if err := p.recheck(ctx, tx); err != nil {
		return "", err
	}
	return name, nil
}

// insertCopyTree inserts every item below the top one (already inserted)
// and their paths: two statements, whatever the size of the copy.
func insertCopyTree(ctx context.Context, tx pgx.Tx, items []copyItem, dest uuid.UUID, by *uuid.UUID) error {
	if len(items) < 2 {
		return nil
	}
	n := len(items) - 1
	var (
		ids, parents = make([]uuid.UUID, 0, n), make([]uuid.UUID, 0, n)
		kinds, names = make([]string, 0, n), make([]string, 0, n)
		mimes        = make([]string, 0, n)
		targets      = make([]*uuid.UUID, 0, n)
		uris         = make([]*string, 0, n)
		dirs         = make([]*bool, 0, n)
		depth        = make([]int, len(items)) // below the top item
		anc, desc    []uuid.UUID
		gap, below   []int
		belowIDs     []uuid.UUID
	)
	for i := 1; i < len(items); i++ {
		it := &items[i]
		ids, parents = append(ids, it.newID), append(parents, items[it.parentIndex].newID)
		kinds, names, mimes = append(kinds, it.kind), append(names, it.name), append(mimes, it.mime)
		targets, uris, dirs = append(targets, it.targetID), append(uris, it.targetURI), append(dirs, it.targetDir)
		depth[i] = depth[it.parentIndex] + 1
		// Its paths inside the copy: itself, each new folder above it, the top.
		for j, d := i, 0; ; j, d = items[j].parentIndex, d+1 {
			anc, desc, gap = append(anc, items[j].newID), append(desc, it.newID), append(gap, d)
			if j == 0 {
				break
			}
		}
		belowIDs, below = append(belowIDs, it.newID), append(below, depth[i])
	}
	if _, err := tx.Exec(ctx, `INSERT INTO nodes (id, parent_id, kind, name, mime, created_by, target_id, target_uri, target_folder)
		SELECT id, parent, kind, name, mime, $6::uuid, target, uri, dir
		FROM unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::text[], $7::uuid[], $8::text[], $9::bool[])
			AS t(id, parent, kind, name, mime, target, uri, dir)`,
		ids, parents, kinds, names, mimes, by, targets, uris, dirs); err != nil {
		return err
	}
	// And above the copy: each of dest's ancestors (dest included).
	_, err := tx.Exec(ctx, `INSERT INTO node_paths (ancestor_id, descendant_id, depth)
		SELECT a, d, k FROM unnest($1::uuid[], $2::uuid[], $3::int[]) AS t(a, d, k)
		UNION ALL
		SELECT np.ancestor_id, t.d, np.depth + t.k + 1
		FROM node_paths np CROSS JOIN unnest($4::uuid[], $5::int[]) AS t(d, k)
		WHERE np.descendant_id = $6`,
		anc, desc, gap, belowIDs, below, dest)
	return err
}

// lock takes, in one order shared with sealing (folders from the top down,
// then everything else by id), share locks on every row the copy's checks
// read: the items copied, the destination, each shortcut's target and all
// the folders above them; then the caller's group memberships, the grants
// on those folders that could apply to the caller, and the versions
// copied. Restricting, revoking, removing from a group, trashing, moving,
// sealing or purging any of them waits until the copy commits, so the
// checks made at the end of the transaction hold at COMMIT.
func (p *CopyPlan) lock(ctx context.Context, tx pgx.Tx) error {
	ids := make([]uuid.UUID, 0, len(p.items)+2)
	reach := []uuid.UUID{p.dest.ID, p.src.ID}
	var versions []uuid.UUID
	for _, it := range p.items {
		ids = append(ids, it.id)
		if it.targetID != nil {
			reach = append(reach, *it.targetID)
		}
		if it.srcVersion != nil {
			versions = append(versions, *it.srcVersion)
		}
	}
	ids = append(ids, reach...)
	if _, err := tx.Exec(ctx, `WITH wanted AS (
			SELECT ancestor_id AS id FROM node_paths WHERE descendant_id = ANY($1)
			UNION SELECT unnest($2::uuid[]))
		SELECT n.id FROM nodes n JOIN wanted w ON w.id = n.id
		WHERE n.parent_id IS NOT NULL
		ORDER BY n.kind <> 'folder',
			CASE WHEN n.kind = 'folder' THEN (SELECT max(depth) FROM node_paths WHERE descendant_id = n.id) END,
			n.id
		FOR SHARE OF n`, reach, ids); err != nil {
		return err
	}
	uid, _ := userArgs(p.a)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM group_members WHERE user_id = $1 ORDER BY group_id FOR SHARE`, uid); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT g.id FROM grants g
		WHERE g.node_id IN (SELECT ancestor_id FROM node_paths WHERE descendant_id = ANY($1))
		  AND (g.principal_type = 'all_staff' OR (g.principal_type = 'user' AND g.principal_id = $2)
		       OR (g.principal_type = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = $2)))
		ORDER BY g.id FOR SHARE`, ids, uid); err != nil {
		return err
	}
	if len(versions) > 0 {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM versions WHERE id = ANY($1) ORDER BY id FOR SHARE`, versions); err != nil {
			return err
		}
	}
	return nil
}

// recheck repeats what the plan checked, at the end of the transaction
// with the rows locked: the destination is still a folder the caller may
// add to, everything copied (and every shortcut's target) is still there,
// out of the trash and readable with the caller's own lasting access, and
// each file's copied version still exists.
func (p *CopyPlan) recheck(ctx context.Context, tx pgx.Tx) error {
	s, a := p.s, p.a
	if _, err := s.copyDest(ctx, tx, a, p.dest.ID); err != nil {
		return err
	}
	if err := s.inheritWriteAllowed(ctx, tx, a, p.dest.ID, nil, nil); err != nil {
		return err
	}
	if p.src.Kind == "folder" {
		inside, err := isWithin(ctx, tx, p.dest.ID, p.src.ID)
		if err != nil {
			return err
		}
		if inside {
			return errf(ErrInvalid, "can't copy a folder into itself")
		}
	}
	ids := make([]uuid.UUID, len(p.items))
	var versions, targets []uuid.UUID
	for i, it := range p.items {
		ids[i] = it.id
		if it.srcVersion != nil {
			versions = append(versions, *it.srcVersion)
		}
		if it.targetID != nil {
			targets = append(targets, *it.targetID)
		}
	}
	uid, staff := userArgs(a)
	var ok int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM nodes n
		WHERE n.id = ANY($1) AND n.trashed_at IS NULL
		  AND drive_access_rank($2::uuid, $3, false, n.id) >= 1 AND drive_lasting_rank($2::uuid, $3, n.id) >= 1`,
		ids, uid, staff).Scan(&ok); err != nil {
		return err
	}
	if ok != len(ids) {
		return errf(ErrForbidden, "something being copied was restricted, moved to the trash or deleted while it copied; nothing was copied")
	}
	if len(versions) > 0 {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM versions WHERE id = ANY($1) AND status = 'ready'`, versions).Scan(&ok); err != nil {
			return err
		}
		if ok != len(versions) {
			return errf(ErrConflict, "a file being copied was deleted while it copied; nothing was copied")
		}
	}
	if len(targets) > 0 {
		open, err := s.openTargets(ctx, tx, a, targets)
		if err != nil {
			return err
		}
		for _, it := range p.items {
			if it.targetID != nil && !open[*it.targetID] {
				return errf(ErrForbidden, fmt.Sprintf("the shortcut “%s” points at something you can't open any more, or that is in the trash, so it can't be copied", it.name))
			}
		}
	}
	return nil
}

// drop deletes the objects of a copy whose transaction surely rolled back,
// and forgets each one deleted (any left are the reaper's). It looks first,
// on a context of its own, and keeps any object a version uses.
func (p *CopyPlan) drop() {
	ctx, cancel := context.WithTimeout(context.Background(), copyCommitTimeout)
	defer cancel()
	var keys []string
	for _, it := range p.items {
		if it.newKey != "" {
			keys = append(keys, it.newKey)
		}
	}
	if len(keys) == 0 {
		return
	}
	rows, err := p.s.DB.Query(ctx, `SELECT object_key FROM versions WHERE object_key = ANY($1)`, keys)
	if err != nil {
		p.s.Log.Warn("check abandoned copy; its objects are left to the reaper", "err", err)
		return
	}
	used, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		p.s.Log.Warn("check abandoned copy; its objects are left to the reaper", "err", err)
		return
	}
	held := make(map[string]bool, len(used))
	for _, k := range used {
		held[k] = true
	}
	var gone []string
	for _, k := range keys {
		if held[k] {
			continue
		}
		if err := p.s.Blob.Delete(ctx, k); err != nil {
			p.s.Log.Warn("delete abandoned copy", "err", err)
			continue
		}
		gone = append(gone, k)
	}
	if len(gone) > 0 {
		if _, err := p.s.DB.Exec(ctx, `DELETE FROM copy_objects WHERE object_key = ANY($1) AND run_id = $2`, gone, p.runID); err != nil {
			p.s.Log.Warn("forget abandoned copy", "err", err)
		}
	}
}

// insertFreeNamed inserts the top item of a copy. With rename it takes the
// first free name, and when another writer takes that name first (a unique
// violation, rolled back to a savepoint) it looks again.
func (s *Service) insertFreeNamed(ctx context.Context, tx pgx.Tx, a Actor, id, parent uuid.UUID, kind, name, mime string, rename bool) (string, error) {
	for range 20 {
		candidate := name
		if rename {
			var err error
			if candidate, err = freeName(ctx, tx, parent, name); err != nil {
				return "", err
			}
		}
		sp, err := tx.Begin(ctx)
		if err != nil {
			return "", err
		}
		err = s.insertNode(ctx, sp, a, id, parent, kind, candidate, mime)
		if err == nil {
			return candidate, sp.Commit(ctx)
		}
		_ = sp.Rollback(ctx)
		if !isUnique(err) {
			return "", err
		}
		if !rename {
			return "", errf(ErrConflict, "an item with that name already exists")
		}
	}
	return "", errf(ErrConflict, "no free name")
}

func nameTaken(ctx context.Context, q querier, parent uuid.UUID, name string) (bool, error) {
	var taken bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE parent_id = $1 AND lower(name) = lower($2) AND trashed_at IS NULL)`, parent, name).Scan(&taken)
	return taken, err
}

// claimCopyRequest takes the idempotency key for this request, or returns
// the answer of the earlier request that used it. A key whose copy stopped
// beating for copyLease (its process died) is taken over, and that copy's
// objects are handed to the reaper.
func (s *Service) claimCopyRequest(ctx context.Context, a Actor, id uuid.UUID, in CopyIn, runID uuid.UUID) (*CopyResult, error) {
	request := fmt.Sprintf("%s>%s:%s:%s", id, in.ParentID, in.Name, in.Conflict)
	var (
		prior  string
		result []byte
	)
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO copy_requests (actor_id, key, request, run_id) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
			a.User.ID, in.IdempotencyKey, request, runID)
		if err != nil || tag.RowsAffected() == 1 {
			return err
		}
		var (
			dead bool
			old  uuid.UUID
		)
		if err := tx.QueryRow(ctx, `SELECT request, result, run_id, heartbeat_at < now() - make_interval(secs => $3)
			FROM copy_requests WHERE actor_id = $1 AND key = $2 FOR UPDATE`,
			a.User.ID, in.IdempotencyKey, copyLease.Seconds()).Scan(&prior, &result, &old, &dead); err != nil {
			return err
		}
		if prior != request || result != nil || !dead {
			return nil
		}
		// The request that held it stopped without finishing.
		prior = ""
		if _, err := tx.Exec(ctx, `UPDATE copy_requests SET run_id = $3, created_at = now(), heartbeat_at = now() WHERE actor_id = $1 AND key = $2`,
			a.User.ID, in.IdempotencyKey, runID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE copy_objects SET created_at = least(created_at, now() - make_interval(secs => $2)) WHERE run_id = $1`,
			old, copyOrphanAge.Seconds())
		return err
	})
	if err != nil || prior == "" {
		return nil, err
	}
	if prior != request {
		return nil, errf(ErrInvalid, "that idempotency key was already used for a different copy")
	}
	if result == nil {
		return nil, errf(ErrConflict, "the same copy is still running")
	}
	return s.copyRequestResult(ctx, a, result)
}

func (s *Service) copyRequestResult(ctx context.Context, a Actor, result []byte) (*CopyResult, error) {
	var r struct {
		NodeID    uuid.UUID `json:"node_id"`
		Folders   int       `json:"folders"`
		Files     int       `json:"files"`
		Shortcuts int       `json:"shortcuts"`
		Bytes     int64     `json:"bytes"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return nil, err
	}
	n, err := s.loadTagged(ctx, a, r.NodeID)
	if err != nil {
		return nil, err
	}
	return &CopyResult{Node: n, Folders: r.Folders, Files: r.Files, Shortcuts: r.Shortcuts, Bytes: r.Bytes}, nil
}

// CopyRequestState says what became of the copy sent with an idempotency
// key, without starting one: "done" (with its result), "running", or
// "none" (never seen, undone, or its process died).
func (s *Service) CopyRequestState(ctx context.Context, a Actor, key string) (string, *CopyResult, error) {
	if a.User == nil {
		return "", nil, ErrUnauthorized
	}
	var (
		result []byte
		dead   bool
	)
	err := s.DB.QueryRow(ctx, `SELECT result, heartbeat_at < now() - make_interval(secs => $3)
		FROM copy_requests WHERE actor_id = $1 AND key = $2`, a.User.ID, key, copyLease.Seconds()).Scan(&result, &dead)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "none", nil, nil
	case err != nil:
		return "", nil, err
	case result != nil:
		res, err := s.copyRequestResult(ctx, a, result)
		if err != nil {
			return "", nil, err
		}
		return "done", res, nil
	case dead:
		return "none", nil, nil
	}
	return "running", nil, nil
}

func isWithin(ctx context.Context, q querier, id, ancestor uuid.UUID) (bool, error) {
	var inside bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2)`, ancestor, id).Scan(&inside)
	return inside, err
}

func formatGiB(b int64) string {
	return fmt.Sprintf("%d GiB", b>>30)
}

// formatSize is b in GiB, or MiB below one GiB.
func formatSize(b int64) string {
	if b >= 1<<30 {
		if b%(1<<30) == 0 {
			return formatGiB(b)
		}
		return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
}

func formatCount(n int) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("%d,%03d", n/1000, n%1000)
}

// planCopy lists what copying src makes, parents before their contents,
// src first. It refuses the whole copy when anything in it is unreadable
// with the caller's own lasting access, when a shortcut in it points at
// something the caller can't open, or when it holds more than CopyNodeMax
// items.
func (s *Service) planCopy(ctx context.Context, a Actor, src *Node) ([]copyItem, error) {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `SELECT n.id, coalesce(n.parent_id, n.id), n.kind, n.name, n.current_version_id IS NULL,
			v.id, coalesce(v.object_key, ''), coalesce(v.size, 0), coalesce(v.mime, n.mime), v.sha256, v.crc32, v.processing,
			n.target_id, n.target_uri, n.target_folder,
			drive_access_rank($2::uuid, $3, false, n.id) >= 1, drive_lasting_rank($2::uuid, $3, n.id) >= 1
		FROM node_paths np JOIN nodes n ON n.id = np.descendant_id
		LEFT JOIN versions v ON v.id = n.current_version_id
		WHERE np.ancestor_id = $1 AND n.trashed_at IS NULL
		ORDER BY np.depth, lower(n.name), n.id
		LIMIT $4`, src.ID, uid, staff, CopyNodeMax+1)
	if err != nil {
		return nil, err
	}
	var items []copyItem
	for rows.Next() {
		var it copyItem
		if err := rows.Scan(&it.id, &it.parent, &it.kind, &it.name, &it.inProgress, &it.srcVersion, &it.key, &it.size, &it.mime, &it.sha, &it.crc, &it.processing,
			&it.targetID, &it.targetURI, &it.targetDir, &it.readable, &it.lasting); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) > CopyNodeMax {
		return nil, errf(ErrInvalid, copyTooBig("more than "+formatCount(CopyNodeMax)+" items"))
	}
	if len(items) == 0 || items[0].id != src.ID {
		return nil, ErrNotFound
	}
	index := map[uuid.UUID]int{}
	out := make([]copyItem, 0, len(items))
	var targets []uuid.UUID
	for _, it := range items {
		if !it.readable {
			return nil, errf(ErrForbidden, "this folder holds items you can't open, so it can't be copied; ask for access to all of it, or copy what you can open")
		}
		if !it.lasting {
			// Err on refusing: lasting access has to come from a grant
			// with no expiry, whatever else applies.
			return nil, errf(ErrForbidden, fmt.Sprintf("your access to “%s” is for a limited time, so it can't be copied; ask for lasting access", it.name))
		}
		if it.kind == "file" && (it.inProgress || it.key == "") {
			continue // an upload still in flight is not a file yet
		}
		if len(out) > 0 {
			p, ok := index[it.parent]
			if !ok {
				continue // inside a pending item (can't happen: files have no children)
			}
			it.parentIndex = p
		}
		it.newID = newID()
		if it.kind == "file" {
			it.versionID = newID() // its object goes to objects/<versionID>
		}
		if it.kind == "shortcut" && it.targetID != nil {
			targets = append(targets, *it.targetID)
		}
		index[it.id] = len(out)
		out = append(out, it)
	}
	if len(targets) > 0 {
		ok, err := s.openTargets(ctx, s.DB, a, targets)
		if err != nil {
			return nil, err
		}
		for _, it := range out {
			if it.kind == "shortcut" && it.targetID != nil && !ok[*it.targetID] {
				return nil, errf(ErrForbidden, fmt.Sprintf("the shortcut “%s” points at something you can't open, or that is in the trash, so it can't be copied", it.name))
			}
		}
	}
	return out, nil
}

// openTargets returns which of ids the caller can open with their own
// access: out of the trash, readable, inside a scoped token's folder, and
// for a file one whose upload has finished. The same rule as making a
// shortcut to it.
func (s *Service) openTargets(ctx context.Context, q querier, a Actor, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	uid, staff := userArgs(a)
	rows, err := q.Query(ctx, `SELECT n.id FROM nodes n
		WHERE n.id = ANY($3) AND n.trashed_at IS NULL AND n.parent_id IS NOT NULL
		  AND (n.kind = 'folder' OR n.current_version_id IS NOT NULL)
		  AND drive_access_rank($1::uuid, $2, false, n.id) >= 1
		  AND ($4::uuid IS NULL OR EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $4 AND descendant_id = n.id))`,
		uid, staff, ids, scopeRoot(a))
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]bool, len(found))
	for _, id := range found {
		out[id] = true
	}
	return out, nil
}

// copyObjects copies each file's object to its new key inside storage,
// copyWorkers at a time, stopping at the first failure. The caller deletes
// what was copied when the copy doesn't commit.
func (s *Service) copyObjects(ctx context.Context, items []copyItem, progress func(CopyProgress)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := make(chan int)
	var (
		mu    sync.Mutex
		first error
		done  CopyProgress
		wg    sync.WaitGroup
	)
	for range copyWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				it := &items[i]
				err := s.Blob.Copy(ctx, it.key, it.newKey, it.size)
				mu.Lock()
				if err != nil && first == nil {
					first = err
					cancel()
				} else if err == nil {
					done.Files++
					done.Bytes += it.size
					if progress != nil {
						progress(done)
					}
				}
				mu.Unlock()
			}
		}()
	}
	for i := range items {
		if items[i].kind != "file" {
			continue
		}
		mu.Lock()
		stop := first != nil
		mu.Unlock()
		if stop || ctx.Err() != nil {
			break
		}
		work <- i
	}
	close(work)
	wg.Wait()
	if first != nil {
		return fmt.Errorf("copy stored file: %w", first)
	}
	return ctx.Err()
}

// ReapCopies deletes objects that copies recorded but never committed
// (the process stopped, or deleting them failed) once they are older than
// copyOrphanAge, and forgets idempotency keys after copyRequestAge. A key
// that a version holds is never deleted: its row is only forgotten.
func (s *Service) ReapCopies(ctx context.Context) (int, error) {
	if _, err := s.DB.Exec(ctx, `DELETE FROM copy_requests WHERE created_at < now() - make_interval(secs => $1)`, copyRequestAge.Seconds()); err != nil {
		return 0, err
	}
	n := 0
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Locked rows belong to a copy committing right now: skipped.
		rows, err := tx.Query(ctx, `SELECT c.object_key, EXISTS (SELECT 1 FROM versions v WHERE v.object_key = c.object_key)
			FROM copy_objects c WHERE c.created_at < now() - make_interval(secs => $1)
			ORDER BY c.created_at LIMIT 200 FOR UPDATE SKIP LOCKED`, copyOrphanAge.Seconds())
		if err != nil {
			return err
		}
		type orphan struct {
			key  string
			used bool
		}
		var found []orphan
		for rows.Next() {
			var o orphan
			if err := rows.Scan(&o.key, &o.used); err != nil {
				rows.Close()
				return err
			}
			found = append(found, o)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var forget []string
		for _, o := range found {
			if !o.used {
				if err := s.Blob.Delete(ctx, o.key); err != nil {
					s.Log.Warn("delete orphaned copy", "err", err)
					continue
				}
				n++
			}
			forget = append(forget, o.key)
		}
		if len(forget) == 0 {
			return nil
		}
		_, err = tx.Exec(ctx, `DELETE FROM copy_objects WHERE object_key = ANY($1)`, forget)
		return err
	})
	if errors.Is(err, context.Canceled) {
		return n, nil
	}
	return n, err
}
