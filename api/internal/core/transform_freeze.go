package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/transform"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// MaxShortcutHops bounds traversal independently of ordinary directory depth.
const MaxShortcutHops = 32

// Freezes (docs/transforms.md section 11). Creating one only records it;
// RunFreezes captures it in bounded batches and then advances it.
const (
	freezeEvery      = 10 * time.Second // between two advancing passes of one freeze
	freezeMaxOutputs = 50000
	freezeStall      = 24 * time.Hour
	freezeItemBatch  = 200
	freezeRuleBatch  = 64
	freezePass       = 5 * time.Second // the most one RunFreezes call works
	// The most paths one freeze records: folders capture reaches, and the
	// mount's publication directories.
	publicationEntriesMax = 100000
)

func (s *Service) publicationEntriesMax() int {
	if s.PublicationEntriesMax > 0 {
		return s.PublicationEntriesMax
	}
	return publicationEntriesMax
}

// ErrTooManyEntries: a publication has more paths than one freeze records
// (HTTP 507).
var ErrTooManyEntries = errors.New("publication_too_large")

func (s *Service) freezeEvery() time.Duration {
	if s.FreezeEvery > 0 {
		return s.FreezeEvery
	}
	return freezeEvery
}

func (s *Service) freezeMaxOutputs() int {
	if s.FreezeMaxOutputs > 0 {
		return s.FreezeMaxOutputs
	}
	return freezeMaxOutputs
}

type publicationKey struct{}

func withPublication(ctx context.Context, id *uuid.UUID) context.Context {
	if id == nil || ctx.Value(publicationKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, publicationKey{}, *id)
}
func (n Node) PublicationContext(ctx context.Context) context.Context {
	return withPublication(ctx, n.freezeID)
}
func publicationID(ctx context.Context, n Node) *uuid.UUID {
	if id, ok := ctx.Value(publicationKey{}).(uuid.UUID); ok {
		return &id
	}
	return n.freezeID
}

// activePublication is the freeze whose results a listing under parent
// shows: the one the request is in (or the outermost on parent's real
// path), when it is ready and the reader can see its folder. Otherwise the
// outermost ready one on parent's real path whose folder the reader can
// see, as the mount's manifest applies; with none, live results. A frozen
// folder the reader can't see never hides what they were given below it.
func (s *Service) activePublication(ctx context.Context, q querier, a Actor, parent Node) (*uuid.UUID, error) {
	id := publicationID(ctx, parent)
	if id == nil {
		return nil, nil
	}
	if a.User == nil {
		// Nothing frozen is served without a reader (frozenNodes).
		var ready bool
		err := q.QueryRow(ctx, "SELECT state='ready' FROM transform_freezes WHERE id=$1", *id).Scan(&ready)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !ready {
			return nil, nil
		}
		return id, err
	}
	at := parent.ID
	if parent.Generated != nil {
		at = parent.Generated.ItemID
	}
	uid, staff := userArgs(a)
	override := adminOverride(a.User) && a.Channel != "dav" && a.Channel != "mount"
	var f uuid.UUID
	err := q.QueryRow(ctx, `SELECT f.id FROM transform_freezes f LEFT JOIN node_paths p ON p.ancestor_id=f.folder_id AND p.descendant_id=$2
 WHERE f.state='ready' AND (f.id=$1 OR p.descendant_id IS NOT NULL)
 AND ($6 OR drive_access_rank($3,$4,$5,f.folder_id)>0)
 AND ($7::uuid IS NULL OR EXISTS(SELECT FROM node_paths WHERE ancestor_id=$7 AND descendant_id=f.folder_id))
 ORDER BY f.id=$1 DESC,p.depth DESC LIMIT 1`, *id, at, uid, staff, a.User.IsAdmin(), override, scopeRoot(a)).Scan(&f)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// Publication is the frozen folder a node was requested in
// (?publication=<frozen folder id>), so a client keeps passing it.
// FrozenAt is when its capture completed.
type Publication struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	FrozenAt time.Time `json:"frozen_at"`
}

type publicationViewKey struct{}

// publicationView is what ?publication= gave: the publication whose frozen
// results are served, or why live results are served instead.
type publicationView struct {
	pub   *Publication
	state string // "", "building" or "gone"
}

// PublicationOf is the publication a request was made in, or nil.
func PublicationOf(ctx context.Context) *Publication {
	if v, _ := ctx.Value(publicationViewKey{}).(*publicationView); v != nil {
		return v.pub
	}
	return nil
}

// PublicationStateOf says why a request made in a publication is served
// live: "building" (its freeze isn't ready yet) or "gone" (no frozen copy
// of it is available). It is "" otherwise.
func PublicationStateOf(ctx context.Context) string {
	if v, _ := ctx.Value(publicationViewKey{}).(*publicationView); v != nil {
		return v.state
	}
	return ""
}

// InPublication applies ?publication=<frozen folder>. When the folder's
// freeze is ready and node is reachable from it, the context's listings and
// reads use the frozen results. It never makes a readable node unreadable:
// otherwise the context serves live results and says why
// (PublicationStateOf). Whether node itself is readable is the caller's.
func (s *Service) InPublication(ctx context.Context, a Actor, folder, node uuid.UUID) (context.Context, error) {
	live := func(state string) (context.Context, error) {
		// Another ready freeze may apply here anyway (a frozen folder
		// above node): report the one applied, not this one's state.
		pub, err := s.appliedPublication(ctx, a, node)
		if err != nil {
			return nil, err
		}
		if pub != nil {
			return context.WithValue(ctx, publicationViewKey{}, &publicationView{pub: pub}), nil
		}
		return context.WithValue(ctx, publicationViewKey{}, &publicationView{state: state}), nil
	}
	var freeze uuid.UUID
	var ready bool
	var at *time.Time
	err := s.DB.QueryRow(ctx, "SELECT id,state='ready',captured_at FROM transform_freezes WHERE folder_id=$1 AND state<>'failed'", folder).Scan(&freeze, &ready, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return live("gone")
	}
	if err != nil {
		return nil, err
	}
	frozen, err := s.loadNode(ctx, s.DB, a, folder, false)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
		return live("gone")
	} else if err != nil {
		return nil, err
	}
	if !ready || at == nil {
		return live("building")
	}
	if g, ok, err := s.loadGenerated(ctx, s.DB, a, node); err != nil {
		return nil, err
	} else if ok {
		if !g.Frozen || *g.freezeID != freeze {
			return live("gone")
		}
	} else {
		n, err := s.loadNode(ctx, s.DB, a, node, false)
		if err != nil {
			return nil, err
		}
		dir := n.ID
		if n.Kind != "folder" {
			dir = *n.ParentID
		}
		uid, staff := userArgs(a)
		var reachable bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT FROM node_paths WHERE ancestor_id=$1 AND descendant_id=$3)
 OR EXISTS(SELECT FROM node_paths p JOIN transform_freeze_reach r ON r.freeze_id=$2 AND r.node_id=p.ancestor_id
   WHERE p.descendant_id=$3 AND transform_reach_ok(r.via,$1,r.node_id,$4,$5,$6,$7))`,
			folder, freeze, dir, uid, staff, a.User.IsAdmin(), scopeRoot(a)).Scan(&reachable); err != nil {
			return nil, err
		}
		if !reachable {
			return live("gone")
		}
	}
	ctx = context.WithValue(ctx, publicationKey{}, freeze)
	return context.WithValue(ctx, publicationViewKey{}, &publicationView{pub: &Publication{ID: folder, Name: frozen.Name, FrozenAt: *at}}), nil
}

// appliedPublication is the publication whose results node shows without
// ?publication= (activePublication), or nil for live results.
func (s *Service) appliedPublication(ctx context.Context, a Actor, node uuid.UUID) (*Publication, error) {
	n, ok, err := s.loadGenerated(ctx, s.DB, a, node)
	if !ok && err == nil {
		var real *Node
		if real, err = s.loadNode(ctx, s.DB, a, node, false); err == nil {
			n = *real
		}
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id, err := s.activePublication(ctx, s.DB, a, n)
	if err != nil || id == nil {
		return nil, err
	}
	var p Publication
	var at *time.Time
	err = s.DB.QueryRow(ctx, "SELECT f.folder_id,n.name,f.captured_at FROM transform_freezes f JOIN nodes n ON n.id=f.folder_id WHERE f.id=$1", *id).Scan(&p.ID, &p.Name, &at)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && at == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.FrozenAt = *at
	return &p, nil
}

func frozenID(freeze, live uuid.UUID) uuid.UUID { return uuid.NewSHA1(freeze, live[:]) }

type Freeze struct {
	ID       uuid.UUID `json:"id"`
	FolderID uuid.UUID `json:"folder_id"`
	State    string    `json:"state"`
	// FolderPath is the frozen folder's path as the caller sees it ("…"
	// for a folder above it they can't open).
	FolderPath string    `json:"folder_path"`
	CreatedBy  *UserRef  `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	Captured   bool      `json:"captured"`
	// CapturedAt is when the capture completed: the date "Frozen" shows.
	CapturedAt *time.Time      `json:"captured_at"`
	Built      int             `json:"built"`
	Total      int             `json:"total"`
	Failed     int             `json:"failed"`
	Failures   []freezeFailure `json:"failures"`
	Error      string          `json:"error,omitempty"`
	// Problem is something wrong with a ready freeze, such as the mount
	// reaching more paths through it than a freeze records.
	Problem string `json:"problem,omitempty"`
}

type freezeFailure struct {
	ItemID uuid.UUID `json:"item_id"`
	Path   string    `json:"path"`
	Error  string    `json:"error"`
}

type freezeRecipe struct {
	Binding   Binding
	Name      string
	Graph     transform.Graph
	Registry  transform.Registry
	Plan      transform.Plan
	PlanError string
}

// CreateFreeze records a freeze on a folder the actor manages and returns at
// once. Capture and building happen in the background (RunFreezes). With
// requireSealed the folder must be sealed, so nothing is added to it while
// it is captured.
func (s *Service) CreateFreeze(ctx context.Context, a Actor, folder uuid.UUID, requireSealed bool) (Freeze, error) {
	var f Freeze
	if err := s.requireTransformWrites(a); err != nil {
		return f, err
	}
	if folder == uuid.Nil {
		return f, errf(ErrInvalid, "folder_id is required")
	}
	id := newID()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := s.freezable(ctx, tx, a, folder, requireSealed); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO transform_freezes(id,folder_id,state,created_by,require_sealed) VALUES($1,$2,'building',$3,$4)", id, folder, a.userID(), requireSealed)
		if isUnique(err) {
			return errf(ErrConflict, "this folder already has a freeze")
		}
		return err
	})
	if err != nil {
		return f, err
	}
	return s.freezeStatus(ctx, a, id)
}

// freezable checks the actor may freeze folder now.
func (s *Service) freezable(ctx context.Context, tx pgx.Tx, a Actor, folder uuid.UUID, requireSealed bool) error {
	n, err := s.require(ctx, tx, a, folder, func(c Can) bool { return c.Manage })
	if err != nil {
		return err
	}
	if n.Kind != "folder" {
		return errf(ErrInvalid, "freeze requires a folder")
	}
	if requireSealed && !n.Sealed {
		return errf(ErrInvalid, "seal the folder before freezing it, so nothing is added while it is captured (or set require_sealed to false)")
	}
	return nil
}

// RetryFreeze starts a failed freeze again from the beginning, capturing
// with the access of the person retrying it. It needs Manager rank on the
// folder (or admin), as freezing does.
func (s *Service) RetryFreeze(ctx context.Context, a Actor, id uuid.UUID) (Freeze, error) {
	var f Freeze
	if err := s.requireTransformWrites(a); err != nil {
		return f, err
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var folder uuid.UUID
		var state string
		var requireSealed bool
		if err := tx.QueryRow(ctx, "SELECT folder_id,state,require_sealed FROM transform_freezes WHERE id=$1 FOR UPDATE", id).Scan(&folder, &state, &requireSealed); err != nil {
			return err
		}
		if err := s.freezable(ctx, tx, a, folder, requireSealed); err != nil {
			return err
		}
		if state != "failed" {
			return errf(ErrConflict, "only a failed freeze can be retried")
		}
		_, err := tx.Exec(ctx, `UPDATE transform_freezes SET state='building',created_by=$2,error=NULL,failures=NULL,final_built=NULL,final_total=NULL,
 phase='reach',items_after=NULL,outputs=0,files=0,captured_at=NULL,next_at=now(),progress=0,progress_at=now(),problem=NULL WHERE id=$1`, id, a.userID())
		if isUnique(err) {
			return errf(ErrConflict, "this folder already has a freeze")
		}
		return err
	})
	if err != nil {
		return f, err
	}
	return s.freezeStatus(ctx, a, id)
}

// RunFreezes does the background work of freezes that are due: capture in
// batches, then advancing at most every 10 s per freeze. Each freeze is
// claimed alone, so an error marks that freeze and the others go on.
func (s *Service) RunFreezes(ctx context.Context) error {
	deadline := time.Now().Add(freezePass)
	for ctx.Err() == nil && time.Now().Before(deadline) {
		var id uuid.UUID
		err := s.DB.QueryRow(ctx, `UPDATE transform_freezes SET next_at=now()+make_interval(secs=>$1) WHERE id=(
 SELECT id FROM transform_freezes WHERE state='building' AND next_at<=now() ORDER BY next_at,id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id`,
			s.freezeEvery().Seconds()).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.stepFreeze(ctx, id); err != nil && ctx.Err() == nil {
			s.Log.Warn("transform freeze", "freeze", id, "err", err)
			if _, err := s.DB.Exec(ctx, "UPDATE transform_freezes SET error=$2 WHERE id=$1 AND state='building'", id, err.Error()); err != nil {
				return err
			}
		}
	}
	return nil
}

// stepFreeze does one bounded piece of one freeze's work.
func (s *Service) stepFreeze(ctx context.Context, id uuid.UUID) error {
	var phase string
	var folder uuid.UUID
	var creator *uuid.UUID
	var stalled bool
	err := s.DB.QueryRow(ctx, "SELECT phase,folder_id,created_by,progress_at<now()-make_interval(secs=>$2) FROM transform_freezes WHERE id=$1 AND state='building'",
		id, freezeStall.Seconds()).Scan(&phase, &folder, &creator, &stalled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if stalled {
		return s.stallFreeze(ctx, id)
	}
	// Capture uses the access of the person who froze the folder.
	var u *User
	if creator != nil {
		if u, err = s.UserByID(ctx, *creator); errors.Is(err, ErrNotFound) {
			u = nil
		} else if err != nil {
			return err
		}
	}
	if u == nil {
		return s.failFreeze(ctx, id, "the freeze's creator no longer exists; delete it and freeze the folder again")
	}
	a := Actor{User: u, Channel: "system"}
	switch phase {
	case "reach":
		err = s.captureReach(ctx, a, id, folder)
	case "items":
		err = s.captureBatch(ctx, a, id)
	default:
		if err = s.advanceFreezeRules(ctx, id); err == nil {
			err = s.settleFreeze(ctx, id)
		}
	}
	var fail errFreezeFail
	if errors.As(err, &fail) {
		return s.failFreeze(ctx, id, fail.msg)
	}
	if errors.Is(err, errFreezeEnded) {
		return nil
	}
	if err == nil {
		_, err = s.DB.Exec(ctx, "UPDATE transform_freezes SET error=NULL WHERE id=$1 AND error IS NOT NULL", id)
	}
	return err
}

// errFreezeFail ends a freeze: it fails with msg and releases what it holds.
type errFreezeFail struct{ msg string }

func (e errFreezeFail) Error() string { return e.msg }

// errFreezeEnded: the freeze failed while being worked on; stop.
var errFreezeEnded = errors.New("the freeze failed")

func ceilingError(outputs, max int) errFreezeFail {
	return errFreezeFail{fmt.Sprintf("this publication has %d outputs so far; a freeze holds at most %d. Freeze a smaller folder.", outputs, max)}
}

// failFreeze ends a freeze. Whatever stage it reached, it releases
// everything it holds (results pinned, rules, frozen entries, paths, mount
// entries), so its folder shows live results again. The row stays as a
// record of why, with the failures and counts at the time, and doesn't
// block a new freeze.
func (s *Service) failFreeze(ctx context.Context, id uuid.UUID, msg string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return failFreezeTx(ctx, tx, id, msg) })
}

func failFreezeTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string) error {
	var state string
	err := tx.QueryRow(ctx, "SELECT state FROM transform_freezes WHERE id=$1 FOR UPDATE", id).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && state != "building" {
		return nil
	}
	if err != nil {
		return err
	}
	// Each failure keeps its rule's sources, so the record discloses it
	// only to those who may use what they made (freezeStatus).
	if _, err := tx.Exec(ctx, `UPDATE transform_freezes SET failures=coalesce((SELECT jsonb_agg(jsonb_build_object('item_id',x.item_id,'path',x.path,'error',x.error,'sources',x.sources) ORDER BY x.item_id,x.path) FROM (
   SELECT n.item_id,n.rel_path AS path,n.failure AS error,r.sources FROM transform_frozen n JOIN transform_freeze_rules r USING(freeze_id,item_id,binding_id,concrete_name)
   WHERE n.freeze_id=$1 AND n.failure IS NOT NULL
   UNION ALL SELECT item_id,concrete_name,failure,sources FROM transform_freeze_rules WHERE freeze_id=$1 AND failure IS NOT NULL) x),'[]'),
 final_built=(SELECT count(*) FROM transform_frozen WHERE freeze_id=$1 AND kind='file' AND sha256 IS NOT NULL),
 final_total=(SELECT count(*) FROM transform_frozen WHERE freeze_id=$1 AND kind='file')+(SELECT count(*) FROM transform_freeze_rules WHERE freeze_id=$1 AND failure IS NOT NULL)
 WHERE id=$1`, id); err != nil {
		return err
	}
	for _, table := range []string{"transform_freeze_rules", "transform_freeze_keys", "transform_freeze_reach", "transform_freeze_sources", "transform_publication_entries"} {
		if _, err := tx.Exec(ctx, "DELETE FROM "+table+" WHERE freeze_id=$1", id); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE transform_freezes SET state='failed',error=$2,phase='reach',items_after=NULL,outputs=0,files=0,captured_at=NULL,progress=0,problem=NULL WHERE id=$1`, id, msg)
	return err
}

// A freeze that hasn't moved for 24 hours fails with the reason each
// unfinished rule was waiting.
func (s *Service) stallFreeze(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var captured bool
		var lastError *string
		if err := tx.QueryRow(ctx, "SELECT captured_at IS NOT NULL,error FROM transform_freezes WHERE id=$1 FOR UPDATE", id).Scan(&captured, &lastError); err != nil {
			return err
		}
		msg := "No progress for 24 hours"
		if !captured && lastError != nil {
			msg += ": " + *lastError
		}
		if _, err := tx.Exec(ctx, `UPDATE transform_freeze_rules SET complete=true,failure=$2||': '||coalesce(last_error,pending,'waiting for a build') WHERE freeze_id=$1 AND NOT complete`, id, msg); err != nil {
			return err
		}
		return failFreezeTx(ctx, tx, id, msg)
	})
}

// captureReach records every path from the frozen folder to a folder,
// through real folders and folder shortcuts the creator can read, with the
// shortcuts crossed. A path never visits a folder twice, so shortcuts that
// link each other end; past the path cap the freeze fails. One statement
// per shortcut hop.
func (s *Service) captureReach(ctx context.Context, a Actor, id, folder uuid.UUID) error {
	uid, staff := userArgs(a)
	admin := a.User.IsAdmin()
	max := int64(s.publicationEntriesMax())
	tooMany := errFreezeFail{fmt.Sprintf("this publication reaches its folders by more than %d paths through shortcuts; a freeze records at most %d. Remove shortcuts that link each other, or freeze a smaller folder.", max, max)}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// A freeze that failed meanwhile is a record: nothing changes it.
		var building bool
		if err := tx.QueryRow(ctx, "SELECT state='building' FROM transform_freezes WHERE id=$1 FOR UPDATE", id).Scan(&building); err != nil {
			return err
		}
		if !building {
			return errFreezeEnded
		}
		if _, err := tx.Exec(ctx, "DELETE FROM transform_freeze_reach WHERE freeze_id=$1", id); err != nil {
			return err
		}
		// Each statement stops one row past the cap, so none is heavier
		// than the cap allows. Paths differ in their shortcuts, so no row
		// is ever skipped as a conflict.
		tag, err := tx.Exec(ctx, `INSERT INTO transform_freeze_reach(freeze_id,node_id,via)
 SELECT $1,p.descendant_id,'{}' FROM node_paths p JOIN nodes n ON n.id=p.descendant_id
 WHERE p.ancestor_id=$2 AND n.kind='folder' AND n.trashed_at IS NULL AND drive_access_rank($3,$4,$5,n.id)>0 LIMIT $6`, id, folder, uid, staff, admin, max+1)
		if err != nil {
			return err
		}
		total := tag.RowsAffected()
		if total > max {
			return tooMany
		}
		for hop := range MaxShortcutHops {
			// Each new path crosses one more shortcut from a path of hop
			// shortcuts, to a target not on that path, then down through
			// real folders none of which is on it either.
			tag, err := tx.Exec(ctx, `INSERT INTO transform_freeze_reach(freeze_id,node_id,via)
 SELECT $1,d.descendant_id,x.via FROM (
   SELECT DISTINCT t.id,pr.via AS old,pr.node_id AS at,pr.via||ARRAY[s.id,t.id] AS via FROM transform_freeze_reach pr
   JOIN nodes s ON s.parent_id=pr.node_id AND s.kind='shortcut' AND s.trashed_at IS NULL
   JOIN nodes t ON t.id=s.target_id AND t.kind='folder' AND t.trashed_at IS NULL
   WHERE pr.freeze_id=$1 AND cardinality(pr.via)=$5
   AND drive_access_rank($2,$3,$4,s.id)>0 AND drive_access_rank($2,$3,$4,t.id)>0
   AND NOT transform_path_visits(pr.via,$6,pr.node_id,t.id)) x
 JOIN node_paths d ON d.ancestor_id=x.id JOIN nodes n ON n.id=d.descendant_id AND n.kind='folder' AND n.trashed_at IS NULL
 WHERE drive_access_rank($2,$3,$4,n.id)>0
 AND NOT EXISTS(SELECT FROM node_paths up WHERE up.descendant_id=d.descendant_id AND up.depth<=d.depth
   AND transform_path_visits(x.old,$6,x.at,up.ancestor_id))
 LIMIT $7 ON CONFLICT DO NOTHING`, id, uid, staff, admin, 2*hop, folder, max-total+1)
			if err != nil {
				return err
			}
			if total += tag.RowsAffected(); total > max {
				return tooMany
			}
			if tag.RowsAffected() == 0 {
				break
			}
		}
		_, err = tx.Exec(ctx, "UPDATE transform_freezes SET phase='items',next_at=now(),progress_at=now() WHERE id=$1", id)
		return err
	})
}

// captureBatch captures the next batch of reached items: winners, sources
// and the provider registry from one repeatable-read snapshot.
func (s *Service) captureBatch(ctx context.Context, a Actor, id uuid.UUID) error {
	capture := func(tx pgx.Tx) error {
		var after *uuid.UUID
		var outputs int
		// A freeze that failed meanwhile is a record: nothing changes it.
		err := tx.QueryRow(ctx, "SELECT items_after,outputs FROM transform_freezes WHERE id=$1 AND state='building' FOR UPDATE", id).Scan(&after, &outputs)
		if errors.Is(err, pgx.ErrNoRows) {
			return errFreezeEnded
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT r.node_id FROM transform_freeze_reach r WHERE r.freeze_id=$1 AND ($2::uuid IS NULL OR r.node_id>$2)
 AND EXISTS(SELECT FROM node_paths p JOIN transform_bindings b ON b.anchor_id=p.ancestor_id WHERE p.descendant_id=r.node_id AND p.depth>0)
 ORDER BY r.node_id LIMIT $3`, id, after, freezeItemBatch)
		if err != nil {
			return err
		}
		items, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		n, err := s.captureFreezeItems(ctx, tx, a, id, items)
		if err != nil {
			return err
		}
		outputs += n
		if outputs > s.freezeMaxOutputs() {
			return ceilingError(outputs, s.freezeMaxOutputs())
		}
		done := len(items) < freezeItemBatch
		if len(items) > 0 {
			after = &items[len(items)-1]
		}
		_, err = tx.Exec(ctx, `UPDATE transform_freezes SET items_after=$2,outputs=$3,progress_at=now(),next_at=now(),
 phase=CASE WHEN $4 THEN 'advance' ELSE 'items' END,captured_at=CASE WHEN $4 THEN now() END WHERE id=$1`, id, after, outputs, done)
		return err
	}
	// A worker may finish, or retention may remove a result, while the
	// snapshot takes its locks. Retry the whole uncommitted batch.
	var err error
	for range 3 {
		err = pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, capture)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || (pe.Code != "40001" && pe.Code != "40P01") {
			break
		}
	}
	return err
}

// captureFreezeItems records each item's winning rules, the folders of their
// sources, and pins the step results they have now. It returns the number
// of declared outputs recorded. Only concrete output plans need rows.
func (s *Service) captureFreezeItems(ctx context.Context, tx pgx.Tx, a Actor, freeze uuid.UUID, items []uuid.UUID) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	type concrete struct {
		item, binding uuid.UUID
		name          string
	}
	rows, err := tx.Query(ctx, `SELECT item_id,binding_id,split_part(rel_path,'/',1) FROM generated_refs WHERE item_id=ANY($1) AND last_size IS NOT NULL
 UNION SELECT item_id,binding_id,concrete_name FROM transform_built_folders WHERE item_id=ANY($1)`, items)
	if err != nil {
		return 0, err
	}
	built := map[concrete]bool{}
	names := map[uuid.UUID][]string{}
	for rows.Next() {
		var c concrete
		if err := rows.Scan(&c.item, &c.binding, &c.name); err != nil {
			rows.Close()
			return 0, err
		}
		built[c] = true
		names[c.item] = append(names[c.item], c.name)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rules, err := s.allBindings(ctx, tx)
	if err != nil {
		return 0, err
	}
	winners, err := s.bindingsForFolders(ctx, tx, items, rules, names)
	if err != nil || len(winners) == 0 {
		return 0, err
	}
	var bs []resolvedBinding
	for _, rules := range winners {
		bs = append(bs, rules...)
	}
	sources, err := s.itemSourcesBulk(ctx, tx, a, slices.Collect(maps.Keys(winners)), sourcePatterns(bs))
	if err != nil {
		return 0, err
	}
	reg, err := s.registry(ctx, tx)
	if err != nil {
		return 0, err
	}
	outputs := 0
	recorded := map[uuid.UUID]bool{}
	var keys []string
	for _, itemID := range items {
		src := sources[itemID]
		item := Node{ID: itemID, Kind: "folder", Can: Can{Read: true}, rank: RankViewer}
		for _, p := range s.planBindings(a, item, winners[itemID], src, reg) {
			b := p.binding
			ids := map[uuid.UUID]bool{}
			if !b.OutputsPublic {
				for _, files := range p.matched {
					for _, f := range files {
						v := src.ids[f.Rel]
						ids[v.entry], ids[v.target] = true, true
					}
				}
			}
			listed := false
			for _, preset := range b.folder.Presets() {
				if preset.Name == b.FolderName {
					listed = true
					break
				}
			}
			if !listed && !built[concrete{itemID, b.ID, b.FolderName}] {
				continue
			}
			recipe := freezeRecipe{Binding: b.Binding, Name: b.TransformName, Graph: b.Graph, Registry: reg, Plan: p.plan, PlanError: p.root.Generated.Error}
			_, err = tx.Exec(ctx, `INSERT INTO transform_freeze_rules(freeze_id,item_id,binding_id,concrete_name,listed,sources,snapshot) VALUES($1,$2,$3,$4,$5,$6,$7)`, freeze, itemID, b.ID, b.FolderName, listed, slices.Collect(maps.Keys(ids)), recipe)
			if err != nil {
				return 0, err
			}
			outputs += len(p.plan.Outputs)
			keys = append(keys, stepKeys(p.plan)...)
			maps.Copy(recorded, ids)
		}
	}
	// A source purged later is judged by the folder above it that survives.
	if _, err := tx.Exec(ctx, `INSERT INTO transform_freeze_sources(freeze_id,node_id,parent_id)
 SELECT $1,id,parent_id FROM nodes WHERE id=ANY($2) ON CONFLICT DO NOTHING`, freeze, slices.Collect(maps.Keys(recorded))); err != nil {
		return 0, err
	}
	// Pin the results captured now before retention can remove them. A row
	// lock per stored result also works for libraries larger than the
	// PostgreSQL advisory lock table. Missing results are pinned by key.
	if _, err := tx.Exec(ctx, `SELECT key FROM transform_results WHERE key=ANY($1) ORDER BY key FOR KEY SHARE`, keys); err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO transform_freeze_keys SELECT $1,unnest($2::text[]) ON CONFLICT DO NOTHING`, freeze, keys)
	return outputs, err
}

type frozenRule struct {
	item   uuid.UUID
	recipe freezeRecipe
}

type ruleKey struct {
	item, binding uuid.UUID
	concrete      string
}

// lockRule serialises work on one captured rule without ever waiting: a
// reader or pass that finds it busy leaves it to the holder.
func lockRule(ctx context.Context, tx pgx.Tx, freeze uuid.UUID, k ruleKey) (bool, error) {
	var locked bool
	err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1::text||'/'||$2::text||'/'||$3::text||'/'||$4,7))",
		freeze, k.item, k.binding, k.concrete).Scan(&locked)
	return locked, err
}

// advanceRule advances one incomplete rule if no one else is. When that
// takes the freeze past a limit, the freeze fails and errFreezeEnded says so.
func (s *Service) advanceRule(ctx context.Context, freeze uuid.UUID, k ruleKey, live transform.Registry, budget *int, firstPath string) error {
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if locked, err := lockRule(ctx, tx, freeze, k); err != nil || !locked {
			return err
		}
		r := frozenRule{item: k.item}
		err := tx.QueryRow(ctx, `SELECT snapshot FROM transform_freeze_rules WHERE freeze_id=$1 AND item_id=$2 AND binding_id=$3 AND concrete_name=$4 AND NOT complete`,
			freeze, k.item, k.binding, k.concrete).Scan(&r.recipe)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if live == nil {
			if live, err = s.registry(ctx, tx); err != nil {
				return err
			}
		}
		return s.advanceFrozenRule(ctx, tx, freeze, r, live, budget, firstPath)
	})
	var fail errFreezeFail
	if errors.As(err, &fail) {
		if err := s.failFreeze(ctx, freeze, fail.msg); err != nil {
			return err
		}
		return errFreezeEnded
	}
	return err
}

// advanceFreezeRules advances the least recently checked incomplete rules
// that aren't backing off. A rule that errors records the error and backs
// off (10 s, doubling, at most an hour); the others go on.
func (s *Service) advanceFreezeRules(ctx context.Context, id uuid.UUID) error {
	rows, err := s.DB.Query(ctx, `SELECT item_id,binding_id,concrete_name FROM transform_freeze_rules WHERE freeze_id=$1 AND NOT complete
 AND (retry_at IS NULL OR retry_at<=now()) ORDER BY checked_at NULLS FIRST,item_id,binding_id,concrete_name LIMIT $2`, id, freezeRuleBatch)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ruleKey, error) {
		var k ruleKey
		err := row.Scan(&k.item, &k.binding, &k.concrete)
		return k, err
	})
	if err != nil || len(keys) == 0 {
		return err
	}
	live, err := s.registry(ctx, s.DB)
	if err != nil {
		return err
	}
	budget := 64
	for _, k := range keys {
		err := s.advanceRule(ctx, id, k, live, &budget, "")
		if err == nil {
			continue
		}
		if errors.Is(err, errFreezeEnded) || ctx.Err() != nil {
			return err
		}
		s.Log.Warn("transform freeze rule", "freeze", id, "item", k.item, "binding", k.binding, "folder", k.concrete, "err", err)
		if _, err := s.DB.Exec(ctx, `UPDATE transform_freeze_rules SET last_error=$5,attempts=attempts+1,checked_at=clock_timestamp(),
 retry_at=clock_timestamp()+least(make_interval(secs=>10*power(2,least(attempts,10))),interval '1 hour')
 WHERE freeze_id=$1 AND item_id=$2 AND binding_id=$3 AND concrete_name=$4`, id, k.item, k.binding, k.concrete, err.Error()); err != nil {
			return err
		}
	}
	return nil
}

// settleFreeze records progress and decides the state once every rule is
// done: ready, or failed when any output couldn't be built.
func (s *Service) settleFreeze(ctx context.Context, id uuid.UUID) error {
	var files, built, rows, complete, open, failed int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FILTER(WHERE kind='file'),count(*) FILTER(WHERE kind='file' AND sha256 IS NOT NULL),count(*),
 (SELECT count(*) FILTER(WHERE complete) FROM transform_freeze_rules WHERE freeze_id=$1),(SELECT count(*) FILTER(WHERE NOT complete) FROM transform_freeze_rules WHERE freeze_id=$1),
 count(*) FILTER(WHERE failure IS NOT NULL)+(SELECT count(*) FROM transform_freeze_rules WHERE freeze_id=$1 AND failure IS NOT NULL)
 FROM transform_frozen WHERE freeze_id=$1`, id).Scan(&files, &built, &rows, &complete, &open, &failed); err != nil {
		return err
	}
	if files > s.freezeMaxOutputs() {
		return ceilingError(files, s.freezeMaxOutputs())
	}
	if open == 0 && failed > 0 {
		return errFreezeFail{fmt.Sprintf("%d of this publication's outputs couldn't be built; see its failures, then retry it", failed)}
	}
	_, err := s.DB.Exec(ctx, `UPDATE transform_freezes SET progress_at=CASE WHEN $2>progress THEN now() ELSE progress_at END,progress=greatest(progress,$2),
 state=CASE WHEN $3 THEN state ELSE 'ready' END WHERE id=$1 AND state='building'`, id, rows+built+complete, open > 0)
	return err
}

// Rebuild listing projections only from the captured recipe, versions and
// provider registry. Discovery can span several durable worker jobs.
func (s *Service) advanceFrozenRule(ctx context.Context, tx pgx.Tx, id uuid.UUID, r frozenRule, live transform.Registry, budget *int, firstPath string) error {
	snap := r.recipe
	// Digests and operations belong to the snapshot. Worker availability
	// can recover while a job or discovery wave is pending.
	for id, saved := range snap.Registry {
		current := live[id]
		saved.Available = current.Available && current.Digest == saved.Digest
		snap.Registry[id] = saved
	}
	b := resolvedBinding{Binding: snap.Binding, Graph: snap.Graph, TransformName: snap.Name, registry: snap.Registry}
	item := Node{ID: r.item, Kind: "folder"}
	p := bindingListing{binding: b, plan: snap.Plan, root: s.generatedNode(item, b, b.FolderName, "folder", false)}
	if err := s.expandListing(ctx, tx, &p); err != nil {
		return err
	}
	keys := append(stepKeys(snap.Plan), stepKeys(p.plan)...)
	if _, err := tx.Exec(ctx, `SELECT key FROM transform_results WHERE key=ANY($1) ORDER BY key FOR KEY SHARE`, keys); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO transform_freeze_keys SELECT $1,unnest($2::text[]) ON CONFLICT DO NOTHING`, id, keys); err != nil {
		return err
	}
	results, err := listingResults(ctx, tx, p.plan)
	if err != nil {
		return err
	}
	nodes := s.projectOutputs(item, p.binding, p.plan, nil, results, sizeHints{}, false)
	nodes = append(nodes, p.root)
	sortGenerated(nodes, ListOpts{})
	if firstPath != "" {
		for i := range nodes {
			if nodes[i].Generated.Path == firstPath {
				nodes[0], nodes[i] = nodes[i], nodes[0]
				break
			}
		}
	}
	complete := true
	ruleError := snap.PlanError
	pending := ""
	wait := func(why string) {
		complete = false
		if pending == "" {
			pending = why
		}
	}
	// A capture may need more runs than a single reader can start. These
	// system jobs use the existing low-priority queue and join matching reads.
	var bindingExists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM transform_bindings WHERE id=$1)", b.ID).Scan(&bindingExists); err != nil {
		return err
	}
	dispatch := func(plan transform.Plan) (*uuid.UUID, string, error) {
		if *budget <= 0 {
			wait("waiting for capacity to start builds")
			return nil, "", nil
		}
		work := b
		if !bindingExists {
			work.ID = uuid.Nil
		}
		req := dispatchRequest{binding: work, plan: plan, eager: true, privateError: true}
		var locked bool
		if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", req.key()).Scan(&locked); err != nil {
			return nil, "", err
		}
		if !locked {
			wait("waiting for another build of the same files")
			return nil, "", nil
		}
		run, err := s.dispatchTx(ctx, tx, Actor{}, item.ID, req)
		if err != nil {
			var failed *ErrBuildFailed
			if errors.Is(err, errProviderUnavailable) {
				for _, step := range plan.Steps {
					if p, ok := live[step.ProviderID]; ok && p.Digest != step.Digest {
						return nil, "provider digest changed", nil
					}
				}
			}
			if errors.Is(err, errNoWorker) || errors.Is(err, errProviderUnavailable) {
				wait(err.Error())
				return nil, "", nil
			}
			if errors.As(err, &failed) || errors.Is(err, ErrBusy) || errors.Is(err, ErrArchived) {
				return nil, err.Error(), nil
			}
			return nil, "", err
		}
		wait("building")
		if run.started {
			*budget--
		}
		if run.id != uuid.Nil {
			return &run.id, "", nil
		}
		return nil, "", nil
	}
	// Outputs are counted as capture expands them (open producers, probed
	// names), so the ceiling holds at once rather than at the end.
	ruleFiles := func() (int, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM transform_frozen WHERE freeze_id=$1 AND item_id=$2 AND binding_id=$3 AND concrete_name=$4 AND kind='file'`,
			id, item.ID, b.ID, b.FolderName).Scan(&n)
		return n, err
	}
	before, err := ruleFiles()
	if err != nil {
		return err
	}
	for _, n := range nodes {
		g := n.Generated
		var sha *string
		var run *uuid.UUID
		var failure string
		switch {
		case g.State == "failed":
			failure = privateBuildMessage
		case n.Kind == "file" && g.Built:
			sha = &g.objectSHA
		case n.Kind == "file" && results[g.output.StepKey].objects != nil && !g.Built:
			// An otherwise complete plan whose producer omitted the declared member
			// cannot be repaired by dispatching the same cached plan again.
			if _, ok := results[g.output.StepKey].objects[g.outputName]; !ok {
				failure = privateBuildMessage
				break
			}
			run, failure, err = dispatch(g.index.ForOutputs(g.output))
			if err != nil {
				return err
			}
		case n.Kind == "file" && g.RunID != nil:
			run = g.RunID
			wait("building")
		case n.Kind == "file":
			run, failure, err = dispatch(g.index.ForOutputs(g.output))
			if err != nil {
				return err
			}
		}
		parent := r.item
		if *n.ParentID != r.item {
			parent = frozenID(id, *n.ParentID)
		}
		_, err = tx.Exec(ctx, `INSERT INTO transform_frozen(freeze_id,item_id,binding_id,concrete_name,rel_path,id,parent_id,kind,result_key,sha256,run_id,failure)
   VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12,''))
   ON CONFLICT (id) DO UPDATE SET sha256=excluded.sha256,run_id=excluded.run_id,failure=excluded.failure
   WHERE transform_frozen.sha256 IS NULL AND transform_frozen.failure IS NULL`, id, item.ID, b.ID, b.FolderName, g.Path, frozenID(id, n.ID), parent, n.Kind, g.ResultKey, sha, run, failure)
		if err != nil {
			return err
		}
	}
	// Names that cannot be listed yet require a probe or an open producer.
	for _, need := range p.needs {
		_, msg, err := dispatch(p.discoveryPlan(need))
		if err != nil {
			return err
		}
		if msg != "" {
			ruleError = msg
		}
	}
	ix := p.plan.Index()
	for _, out := range p.plan.Outputs {
		if out.Open && results[out.StepKey].objects == nil {
			_, msg, err := dispatch(ix.ForOutputs(out))
			if err != nil {
				return err
			}
			if msg != "" {
				ruleError = msg
			}
		}
	}
	after, err := ruleFiles()
	if err != nil {
		return err
	}
	if after > before {
		var files int
		if err := tx.QueryRow(ctx, "UPDATE transform_freezes SET files=files+$2 WHERE id=$1 RETURNING files", id, after-before).Scan(&files); err != nil {
			return err
		}
		if files > s.freezeMaxOutputs() {
			return ceilingError(files, s.freezeMaxOutputs())
		}
	}
	_, err = tx.Exec(ctx, `UPDATE transform_freeze_rules SET complete=$5,failure=nullif($6,''),pending=nullif($7,''),checked_at=clock_timestamp(),
 last_error=NULL,attempts=0,retry_at=NULL WHERE freeze_id=$1 AND item_id=$2 AND binding_id=$3 AND concrete_name=$4`, id, item.ID, b.ID, b.FolderName, complete, ruleError, pending)
	return err
}

func (s *Service) freezeStatus(ctx context.Context, a Actor, id uuid.UUID) (Freeze, error) {
	var f Freeze
	var msg, problem *string
	var failures []freezeFailure
	var finalBuilt, finalTotal *int
	var creator *uuid.UUID
	var creatorName *string
	var folderName string
	var top uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT f.id,f.folder_id,f.created_by,u.name,f.created_at,f.state,f.captured_at IS NOT NULL,f.captured_at,f.error,f.problem,f.failures,f.final_built,f.final_total,
 fn.name,(SELECT ancestor_id FROM node_paths WHERE descendant_id=f.folder_id ORDER BY depth DESC LIMIT 1),
 count(*) FILTER(WHERE n.kind='file' AND n.sha256 IS NOT NULL),count(*) FILTER(WHERE n.kind='file')
 FROM transform_freezes f JOIN nodes fn ON fn.id=f.folder_id LEFT JOIN users u ON u.id=f.created_by LEFT JOIN transform_frozen n ON n.freeze_id=f.id
 WHERE f.id=$1 GROUP BY f.id,u.name,fn.name`, id).Scan(&f.ID, &f.FolderID, &creator, &creatorName, &f.CreatedAt, &f.State, &f.Captured, &f.CapturedAt, &msg, &problem,
		&failures, &finalBuilt, &finalTotal, &folderName, &top, &f.Built, &f.Total)
	if err != nil {
		return f, err
	}
	if creator != nil {
		f.CreatedBy = &UserRef{ID: *creator}
		if creatorName != nil {
			f.CreatedBy.Name = *creatorName
		}
	}
	crumbs, err := s.path(ctx, a, f.FolderID)
	if err != nil {
		return f, err
	}
	for _, c := range crumbs {
		if c.ID == nil || *c.ID != top {
			f.FolderPath += "/" + c.Name
		}
	}
	if f.FolderID != top {
		f.FolderPath += "/" + folderName
	} else if f.FolderPath == "" {
		f.FolderPath = "/"
	}
	if msg != nil {
		f.Error = *msg
	}
	if problem != nil {
		f.Problem = *problem
	}
	if f.State == "failed" {
		// Released: report the record kept when it failed. A failure is
		// counted for everyone and listed, as for a freeze that hasn't
		// failed, to an inspector who can read its item and may use what
		// its sources made. The sources' purge record went with the
		// freeze, so a source purged since (or a record without sources)
		// lists it for the frozen folder's managers only.
		if finalBuilt != nil && finalTotal != nil {
			f.Built, f.Total = *finalBuilt, *finalTotal
		}
		f.Failed = len(failures)
		f.Failures = []freezeFailure{}
		uid, staff := userArgs(a)
		override := adminOverride(a.User) && a.Channel != "dav" && a.Channel != "mount"
		rows, err := s.DB.Query(ctx, `SELECT x.item_id,x.path,x.error FROM transform_freezes f
 CROSS JOIN jsonb_to_recordset(f.failures) x(item_id uuid,path text,error text,sources uuid[])
 WHERE f.id=$1 AND ($5 OR transform_frozen_sources_ok(f.id,coalesce(x.sources,ARRAY[NULL::uuid]),f.folder_id,$2,$3,$4,$6))
 ORDER BY x.item_id,x.path`, id, uid, staff, a.User.IsAdmin(), override, scopeRoot(a))
		if err != nil {
			return f, err
		}
		usable, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (freezeFailure, error) {
			var e freezeFailure
			err := row.Scan(&e.ItemID, &e.Path, &e.Error)
			return e, err
		})
		if err != nil {
			return f, err
		}
		readable := map[uuid.UUID]bool{}
		for _, e := range usable {
			ok, seen := readable[e.ItemID]
			if !seen {
				_, err := s.loadNode(ctx, s.DB, a, e.ItemID, false)
				if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) {
					return f, err
				}
				ok = err == nil
				readable[e.ItemID] = ok
			}
			if ok {
				f.Failures = append(f.Failures, e)
			}
		}
		return f, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT id,item_id,rel_path,failure,kind='file' FROM transform_frozen WHERE freeze_id=$1 AND failure IS NOT NULL
 UNION ALL SELECT n.id,r.item_id,r.concrete_name,r.failure,false FROM transform_freeze_rules r JOIN transform_frozen n USING(freeze_id,item_id,binding_id,concrete_name)
 WHERE r.freeze_id=$1 AND r.failure IS NOT NULL AND n.rel_path=r.concrete_name ORDER BY 2,3`, id)
	if err != nil {
		return f, err
	}
	type entry struct {
		id     uuid.UUID
		detail freezeFailure
		file   bool
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (entry, error) {
		var e entry
		err := row.Scan(&e.id, &e.detail.ItemID, &e.detail.Path, &e.detail.Error, &e.file)
		return e, err
	})
	if err != nil {
		return f, err
	}
	f.Failed = len(entries)
	f.Failures = []freezeFailure{}
	for _, e := range entries {
		if !e.file {
			f.Total++
		}
		// The manager inspecting a freeze may have less access than its creator.
		// Keep the progress count, and disclose paths only for visible entries.
		_, found, err := s.frozenByID(ctx, s.DB, a, e.id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return f, err
		}
		if found {
			f.Failures = append(f.Failures, e.detail)
		}
	}
	return f, nil
}

// GetFreeze reports a freeze's progress. It has no side effects.
func (s *Service) GetFreeze(ctx context.Context, a Actor, id uuid.UUID) (Freeze, error) {
	var f Freeze
	if err := s.requireTransforms(a); err != nil {
		return f, err
	}
	var folder uuid.UUID
	if err := s.DB.QueryRow(ctx, "SELECT folder_id FROM transform_freezes WHERE id=$1", id).Scan(&folder); err != nil {
		return f, err
	}
	if _, err := s.loadNode(ctx, s.DB, a, folder, false); err != nil {
		return f, err
	}
	return s.freezeStatus(ctx, a, id)
}
func (s *Service) Freezes(ctx context.Context, a Actor, folder *uuid.UUID) ([]Freeze, error) {
	if err := s.requireTransforms(a); err != nil {
		return nil, err
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `SELECT f.id FROM transform_freezes f JOIN nodes n ON n.id=f.folder_id WHERE n.trashed_at IS NULL AND ($1::uuid IS NULL OR f.folder_id=$1) AND ($4 OR drive_access_rank($2,$3,$4,n.id)>0) ORDER BY f.created_at DESC`, folder, uid, staff, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := make([]Freeze, 0, len(ids))
	for _, id := range ids {
		f, err := s.GetFreeze(ctx, a, id)
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// DeleteFreeze deletes a freeze: an admin any, the folder's managers a
// failed one (a record of what went wrong).
func (s *Service) DeleteFreeze(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := s.requireTransformWrites(a); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var folder uuid.UUID
		var state string
		if err := tx.QueryRow(ctx, "SELECT folder_id,state FROM transform_freezes WHERE id=$1 FOR UPDATE", id).Scan(&folder, &state); err != nil {
			return err
		}
		if !a.User.IsAdmin() {
			if _, err := s.require(ctx, tx, a, folder, func(c Can) bool { return c.Manage }); err != nil {
				return err
			}
			if state != "failed" {
				return errf(ErrForbidden, "only an admin can delete a freeze that hasn't failed")
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM transform_freezes WHERE id=$1", id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "transform.freeze.deleted", NodeID: &folder, Data: map[string]any{"freeze_id": id}})
	})
}

// purgeFreezes records, as an admin deletion does, the freezes that purging
// root removes with their folders. a is who purged. It also moves the
// recorded sources purged with root (or whose surviving folder is) to the
// folder above root, locking those that were inside anything restricted
// on the way: their outputs are then for the frozen folders' managers.
func (s *Service) purgeFreezes(ctx context.Context, tx pgx.Tx, a Actor, root uuid.UUID) error {
	if s.DB.IsSQLite() {
		if _, err := tx.Exec(ctx, `WITH gone AS (SELECT descendant_id AS id FROM node_paths WHERE ancestor_id=$1),
 above AS (SELECT parent_id AS id FROM nodes WHERE id=$1),
 affected AS (SELECT fs.freeze_id,fs.node_id,coalesce(n.id,fs.parent_id) AS anchor FROM transform_freeze_sources fs LEFT JOIN nodes n ON n.id=fs.node_id
   WHERE n.id IN (SELECT id FROM gone) OR (n.id IS NULL AND fs.parent_id IN (SELECT id FROM gone)))
 UPDATE transform_freeze_sources SET parent_id=(SELECT id FROM above),
   locked=transform_freeze_sources.locked OR (SELECT id FROM above) IS NULL OR EXISTS(SELECT 1 FROM node_paths p JOIN nodes c ON c.id=p.ancestor_id
     WHERE p.descendant_id=affected.anchor AND c.restricted AND p.ancestor_id IN (SELECT id FROM gone))
 FROM affected WHERE transform_freeze_sources.freeze_id=affected.freeze_id AND transform_freeze_sources.node_id=affected.node_id`, root); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, `WITH gone AS (SELECT descendant_id AS id FROM node_paths WHERE ancestor_id=$1),
 above AS (SELECT parent_id AS id FROM nodes WHERE id=$1),
 affected AS (SELECT fs.freeze_id,fs.node_id,coalesce(n.id,fs.parent_id) AS anchor FROM transform_freeze_sources fs LEFT JOIN nodes n ON n.id=fs.node_id
   WHERE n.id IN (SELECT id FROM gone) OR n.id IS NULL AND fs.parent_id IN (SELECT id FROM gone))
 UPDATE transform_freeze_sources fs SET parent_id=(SELECT id FROM above),
   locked=fs.locked OR (SELECT id FROM above) IS NULL OR EXISTS(SELECT FROM node_paths p JOIN nodes c ON c.id=p.ancestor_id
     WHERE p.descendant_id=x.anchor AND c.restricted AND p.ancestor_id IN (SELECT id FROM gone))
 FROM affected x WHERE fs.freeze_id=x.freeze_id AND fs.node_id=x.node_id`, root); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT f.id,f.folder_id FROM transform_freezes f JOIN node_paths p ON p.descendant_id=f.folder_id WHERE p.ancestor_id=$1 ORDER BY f.id`, root)
	if err != nil {
		return err
	}
	type gone struct{ id, folder uuid.UUID }
	freezes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (gone, error) {
		var g gone
		err := row.Scan(&g.id, &g.folder)
		return g, err
	})
	if err != nil {
		return err
	}
	for _, g := range freezes {
		if err := s.emit(ctx, tx, a, EventIn{Type: "transform.freeze.deleted", NodeID: &g.folder, Data: map[string]any{"freeze_id": g.id, "reason": "folder purged"}}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) frozenByID(ctx context.Context, q querier, a Actor, id uuid.UUID) (Node, bool, error) {
	var freeze uuid.UUID
	err := q.QueryRow(ctx, "SELECT freeze_id FROM transform_frozen WHERE id=$1", id).Scan(&freeze)
	if errors.Is(err, pgx.ErrNoRows) {
		return Node{}, false, nil
	}
	if err != nil {
		return Node{}, false, err
	}
	ns, err := s.frozenNodes(ctx, q, a, freeze, &id, nil, "")
	if err != nil {
		return Node{}, true, err
	}
	if len(ns) == 0 {
		return Node{}, true, ErrNotFound
	}
	return ns[0], true, nil
}
func (s *Service) frozenChildren(ctx context.Context, q querier, a Actor, freeze uuid.UUID, parent Node, name string) ([]Node, error) {
	return s.frozenNodes(ctx, q, a, freeze, nil, &parent.ID, name)
}

// frozenSourcesOK: the reader may use what the recorded sources made
// (transform_frozen_sources_ok). $2-$4 are the reader, $6 a token's root.
const frozenSourcesOK = `transform_frozen_sources_ok(r.freeze_id,r.sources,f.folder_id,$2,$3,$4,$6)`

// frozenNodes loads a freeze's entries by id or by parent. Access is decided
// on the frozen folder, the item and the recorded sources. A lookup by id
// also checks that one of the paths recorded at capture still leads to the
// item for this reader, so an id handed out before a shortcut, grant or
// token scope changed grants nothing; a lookup by parent comes from a path
// its caller already walked.
func (s *Service) frozenNodes(ctx context.Context, q querier, a Actor, freeze uuid.UUID, id, parent *uuid.UUID, name string) ([]Node, error) {
	uid, staff := userArgs(a)
	override := adminOverride(a.User) && a.Channel != "dav" && a.Channel != "mount"
	var folder uuid.UUID
	err := q.QueryRow(ctx, "SELECT folder_id FROM transform_freezes WHERE id=$1", freeze).Scan(&folder)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if a.User == nil {
		return nil, nil
	}
	rows, err := q.Query(ctx, `SELECT n.id,n.parent_id,n.item_id,n.binding_id,n.rel_path,n.kind,n.result_key,
 coalesce(f.captured_at,f.created_at),r.snapshot->>'Name',r.snapshot->'Binding'->'labels',
 (r.snapshot->'Binding'->>'wait_seconds')::int,r.snapshot->'Binding'->>'on_miss',
 n.sha256,o.object_key,o.size,o.mime,n.run_id,n.failure,
 `+frozenSourcesOK+` AND drive_access_rank($2,$3,$4,n.item_id)>0 AND drive_access_rank($2,$3,$4,f.folder_id)>0 AS own
 FROM transform_frozen n JOIN transform_freeze_rules r USING(freeze_id,item_id,binding_id,concrete_name)
 JOIN transform_freezes f ON f.id=n.freeze_id LEFT JOIN transform_objects o ON o.sha256=n.sha256
 JOIN nodes item ON item.id=n.item_id AND item.trashed_at IS NULL
 JOIN nodes root ON root.id=f.folder_id AND root.trashed_at IS NULL
 WHERE n.freeze_id=$1 AND ($7::uuid IS NULL OR n.id=$7) AND ($8::uuid IS NULL OR n.parent_id=$8)
 AND ($8::uuid IS NULL OR r.listed OR n.rel_path<>r.concrete_name OR $9<>'')
 AND ($5 OR drive_access_rank($2,$3,$4,f.folder_id)>0 AND drive_access_rank($2,$3,$4,n.item_id)>0)
 AND ($6::uuid IS NULL OR EXISTS(SELECT FROM node_paths WHERE ancestor_id=$6 AND descendant_id=f.folder_id)
   AND EXISTS(SELECT FROM node_paths WHERE ancestor_id=$6 AND descendant_id=n.item_id))
 AND EXISTS(SELECT FROM transform_freeze_reach reach WHERE reach.freeze_id=n.freeze_id AND reach.node_id=n.item_id
   AND ($7::uuid IS NULL OR transform_reach_ok(reach.via,f.folder_id,n.item_id,$2,$3,$4,$6)))
 AND ($5 OR `+frozenSourcesOK+`)
 AND NOT EXISTS(SELECT FROM nodes c WHERE c.parent_id=n.item_id AND c.trashed_at IS NULL AND lower(c.name)=lower(r.concrete_name))
 ORDER BY n.rel_path`, freeze, uid, staff, a.User.IsAdmin(), override, scopeRoot(a), id, parent, name)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Node, error) {
		n := Node{Frozen: true, freezeID: &freeze, Can: Can{Read: true}, Role: RankRole(RankViewer), rank: RankViewer, Indexed: "none", isAdmin: a.User.IsAdmin()}
		g := &Generated{State: "building", binding: &resolvedBinding{}}
		n.Generated = g
		var sha, key, mime, failure *string
		var size *int64
		var own bool
		err := row.Scan(&n.ID, &n.ParentID, &g.ItemID, &g.BindingID, &g.Path, &n.Kind, &g.ResultKey, &n.CreatedAt, &g.BindingName, &g.Labels, &g.binding.WaitSeconds, &g.binding.OnMiss, &sha, &key, &size, &mime, &g.RunID, &failure, &own)
		if err != nil {
			return Node{}, err
		}
		n.inRestricted = !own
		n.Name = path.Base(g.Path)
		n.URI = s.nodeURI(n.ID)
		n.UpdatedAt = n.CreatedAt
		if sha != nil {
			g.Built, g.SizeExact, g.State = true, true, "built"
			g.objectSHA, g.objectKey = *sha, *key
			g.ETag = resultETag(g.objectSHA)
			n.Size, n.Mime = *size, outputMime(n.Name, *mime)
		}
		if n.Kind == "folder" {
			g.State = "built"
		}
		if failure != nil {
			g.State, g.Error = "failed", privateBuildMessage
		}
		return n, err
	})
}

// readFrozen serves a frozen file. A missing one is advanced for this file
// alone, never waiting for background work on the same rule.
func (s *Service) readFrozen(ctx context.Context, a Actor, n Node) (ResultFile, error) {
	g := n.Generated
	deadline := time.Now().Add(time.Duration(g.binding.WaitSeconds) * time.Second)
	for {
		if g.Built {
			return ResultFile{Key: g.objectKey, ResultKey: g.ResultKey, Size: n.Size, Mime: n.Mime, SHA256: g.objectSHA}, nil
		}
		if g.State == "failed" {
			return ResultFile{}, &ErrBuildFailed{Message: g.Error}
		}
		concrete, _, _ := strings.Cut(g.Path, "/")
		budget := 64
		if err := s.advanceRule(ctx, *n.freezeID, ruleKey{g.ItemID, g.BindingID, concrete}, nil, &budget, g.Path); err != nil {
			return ResultFile{}, err
		}
		current, _, err := s.frozenByID(ctx, s.DB, a, n.ID)
		if err != nil {
			return ResultFile{}, err
		}
		n = current
		g = n.Generated
		if g.Built || g.State == "failed" {
			continue
		}
		if g.binding.OnMiss == "fail" || time.Until(deadline) <= 0 || g.RunID == nil {
			return ResultFile{}, &RunRetry{Reason: ErrBuilding, Seconds: 1}
		}
		if _, err := s.runWaiter().Wait(ctx, *g.RunID, time.Until(deadline)); err != nil && !errors.Is(err, ErrBuilding) {
			return ResultFile{}, err
		}
	}
}

func (s *Service) resolveFrozen(ctx context.Context, a Actor, id uuid.UUID) (GeneratedInfo, error) {
	n, found, err := s.frozenByID(ctx, s.DB, a, id)
	if err != nil {
		return GeneratedInfo{}, err
	}
	if !found {
		return GeneratedInfo{}, ErrNotFound
	}
	g := n.Generated
	name, _, _ := strings.Cut(g.Path, "/")
	info := GeneratedInfo{ItemID: g.ItemID, Path: g.Path, Binding: BindingInfo{g.BindingID, name, g.Labels}, Siblings: []BindingInfo{}}
	siblings, err := s.frozenNodes(ctx, s.DB, a, *n.freezeID, nil, &g.ItemID, "")
	for _, sib := range siblings {
		if sib.Name != name {
			info.Siblings = append(info.Siblings, BindingInfo{sib.Generated.BindingID, sib.Name, sib.Generated.Labels})
		}
	}
	return info, err
}

// FreezesPending reports whether any freeze is still being built. Without
// one, the freeze chore sleeps until NOTIFY drive_transform_freeze.
func (s *Service) FreezesPending(ctx context.Context) (bool, error) {
	var pending bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT FROM transform_freezes WHERE state='building')`).Scan(&pending)
	return pending, err
}
