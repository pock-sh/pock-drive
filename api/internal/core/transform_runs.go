package core

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/transform"
)

type Progress struct {
	RunID   uuid.UUID `json:"run_id"`
	Step    int       `json:"step"`
	Steps   int       `json:"steps"`
	Label   string    `json:"label"`
	Percent *int      `json:"percent,omitempty"`
}

// ErrBuildFailed names the provider operation so clients can display it.
type ErrBuildFailed struct {
	Step    string `json:"step"`
	Message string `json:"error"`
}

func (e *ErrBuildFailed) Error() string { return e.Step + ": " + e.Message }

func listingRunStates(ctx context.Context, q querier, keys []string, out map[string]stepListing) error {
	// A live run builds its own outputs. A shared upstream step alone does
	// not mean that another output is being built.
	rows, err := q.Query(ctx, `SELECT DISTINCT ON (o->>'step_key') o->>'step_key',r.id,jsonb_array_length(r.plan->'steps'),
 coalesce(p.ord,0),coalesce(p.op,''),p.percent,(r.eager AND r.promoted_at IS NULL) FROM transform_runs r
 CROSS JOIN LATERAL jsonb_array_elements(r.plan->'outputs') o
 LEFT JOIN LATERAL (SELECT s.ord,s.v->>'op' AS op,sr.percent FROM jsonb_array_elements(r.plan->'steps') WITH ORDINALITY s(v,ord)
 JOIN transform_step_runs sr ON sr.run_id=r.id AND sr.step_id=s.v->>'id' AND sr.state='running' ORDER BY s.ord LIMIT 1) p ON true
 WHERE r.state IN ('queued','running') AND o->>'step_key'=ANY($1) ORDER BY o->>'step_key',r.queued_at DESC`, keys)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var p Progress
		var eager bool
		if err := rows.Scan(&key, &p.RunID, &p.Steps, &p.Step, &p.Label, &p.Percent, &eager); err != nil {
			return err
		}
		r := out[key]
		r.state, r.runID, r.eager = "building", &p.RunID, eager
		if p.Step > 0 {
			r.progress = &p
		}
		out[key] = r
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// A failure past its back-off stays (housekeeping drops it after 7 days)
	// until a build succeeds or is retried: it is reported, not enforced.
	rows, err = q.Query(ctx, `SELECT f.key,f.error,f.failed_at,f.retry_after>now(),(SELECT sr.run_id FROM transform_step_runs sr WHERE sr.key=f.key AND sr.state='failed'
 ORDER BY sr.finished_at DESC LIMIT 1) FROM transform_failures f WHERE f.key=ANY($1)`, keys)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key, msg string
		var at time.Time
		var live bool
		var id *uuid.UUID
		if err := rows.Scan(&key, &msg, &at, &live, &id); err != nil {
			return err
		}
		r := out[key]
		if live {
			r.state, r.message, r.runID = "failed", msg, id
		} else {
			r.message, r.lastFailedAt = msg, &at
		}
		out[key] = r
	}
	return rows.Err()
}

// workerPlan is the Python worker's wire contract. Planner structs deliberately
// use a separate representation for hashing; never serialize them directly.
type workerPlan struct {
	Key     string           `json:"key"`
	Steps   []workerStep     `json:"steps"`
	Outputs []map[string]any `json:"outputs"`
}
type workerStep struct {
	ProbePort  string              `json:"probe_port,omitempty"`
	ID         string              `json:"id"`
	NodeID     string              `json:"node_id"`
	Op         string              `json:"op"`
	ProviderID string              `json:"provider_id"`
	Digest     string              `json:"digest"`
	Key        string              `json:"key"`
	Settings   json.RawMessage     `json:"settings"`
	Element    string              `json:"element"`
	Inputs     []map[string]string `json:"inputs"`
}

func runPlan(p transform.Plan, g transform.Graph) workerPlan {
	probes := make(map[string]string)
	for _, o := range g.Outputs {
		if o.Probe != nil {
			probes[o.Probe.Node] = o.Probe.Port
		}
	}
	steps := make([]workerStep, 0, len(p.Steps))
	for _, s := range p.Steps {
		inputs := make([]map[string]string, 0, len(s.Inputs))
		for _, in := range s.Inputs {
			v := map[string]string{"port": in.Port, "name": in.Name}
			if in.VersionID != "" {
				v["version_id"], v["rel"], v["name"] = in.VersionID, in.Rel, path.Base(in.Rel)
			} else {
				v["step_key"], v["output"] = in.StepKey, in.Output
			}
			inputs = append(inputs, v)
		}
		steps = append(steps, workerStep{ProbePort: probes[s.NodeID], ID: s.ID, NodeID: s.NodeID, Op: s.Op, ProviderID: s.ProviderID, Digest: s.Digest, Key: s.Key, Settings: s.Settings, Element: s.Element, Inputs: inputs})
	}
	outputs := make([]map[string]any, 0, len(p.Outputs))
	for _, o := range p.Outputs {
		outputs = append(outputs, map[string]any{"path": o.Path, "step_key": o.StepKey, "output": o.Output, "open": o.Open})
	}
	return workerPlan{Key: p.Key, Steps: steps, Outputs: outputs}
}

type resultFile = ResultFile

// ResultFile describes the immutable object selected for a generated file.
type ResultFile struct {
	Key       string // storage object key
	ResultKey string
	Size      int64
	Mime      string
	SHA256    string
}

func (r ResultFile) ETag() string { return `"r-` + r.SHA256 + `"` }

func stepKeys(plan transform.Plan) []string {
	keys := make([]string, len(plan.Steps))
	for i, step := range plan.Steps {
		keys[i] = step.Key
	}
	return keys
}

// A cache read through another binding may introduce a longer retention
// period. An already recorded association needs no INSERT or UPDATE.
func recordResultBindings(ctx context.Context, tx pgx.Tx, binding uuid.UUID, keys []string) error {
	if binding == uuid.Nil {
		// A captured publication whose live binding was deleted owns its
		// reservations in transform_freeze_keys.
		return nil
	}
	var missing []string
	if err := tx.QueryRow(ctx, `SELECT ARRAY(SELECT unnest($2::text[]) EXCEPT
		SELECT key FROM transform_result_bindings WHERE binding_id=$1 AND key=ANY($2) ORDER BY 1)`, binding, keys).Scan(&missing); err != nil || len(missing) == 0 {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO transform_result_bindings(key,binding_id)
		SELECT unnest($2::text[]),$1 ON CONFLICT DO NOTHING`, binding, missing)
	return err
}

func (s *Service) lookupResult(ctx context.Context, g *Generated) (resultFile, error) {
	r := resultFile{ResultKey: g.ResultKey}
	keys := stepKeys(g.index.ForOutputs(g.output))
	// Use the same MVCC snapshot for every dependency and its object.
	// A racing eviction starts a fresh grace period for the stored bytes.
	var recorded bool
	err := s.DB.QueryRow(ctx, `WITH dependencies AS MATERIALIZED (
            SELECT key,outputs FROM transform_results WHERE key=ANY($1)
        ), stale AS (
            SELECT key FROM transform_results WHERE key=ANY($1)
            AND (last_read_at IS NULL OR last_read_at<=now()-interval '1 hour')
            ORDER BY key FOR NO KEY UPDATE SKIP LOCKED
        ), touched AS (
            UPDATE transform_results r SET last_read_at=now() FROM stale WHERE r.key=stale.key
        ), selected AS MATERIALIZED (
            SELECT o.object_key,o.size,o.mime,o.sha256 FROM dependencies d
            CROSS JOIN LATERAL jsonb_array_elements(d.outputs) j JOIN transform_objects o ON o.sha256=j->>'sha256'
            WHERE d.key=$2 AND j->>'name'=$3 AND NOT EXISTS (
                SELECT unnest($1::text[]) EXCEPT SELECT key FROM dependencies)
            AND NOT EXISTS (SELECT FROM transform_failures WHERE key=ANY($1) AND retry_after>now())
        ), sized AS (
            UPDATE generated_refs g SET last_size=s.size FROM selected s WHERE g.id=$5 AND g.last_size IS DISTINCT FROM s.size
        ) SELECT object_key,size,mime,sha256,NOT EXISTS (
            SELECT unnest($1::text[]) EXCEPT SELECT key FROM transform_result_bindings WHERE binding_id=$4 AND key=ANY($1)
        ) FROM selected`, keys, g.output.StepKey, g.outputName, g.BindingID, generatedID(g.ItemID, g.BindingID, g.Path)).Scan(&r.Key, &r.Size, &r.Mime, &r.SHA256, &recorded)
	if err == nil && !recorded {
		err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return recordResultBindings(ctx, tx, g.BindingID, keys) })
	}
	return r, err
}

// EnsureResult re-resolves the generated id at open time for this reader.
func (s *Service) EnsureResult(ctx context.Context, a Actor, g Node) (ResultFile, error) {
	return s.ensureResult(ctx, a, g)
}
func (s *Service) ensureResult(ctx context.Context, a Actor, g Node) (resultFile, error) {
	ctx = freshGeneratedRead(ctx)
	n, ok, err := s.openGeneratedID(ctx, a, g.ID)
	if err != nil {
		return resultFile{}, err
	}
	if !ok || n.Kind != "file" {
		return resultFile{}, ErrNotFound
	}
	return s.readResult(ctx, a, n)
}

func (s *Service) readResult(ctx context.Context, a Actor, n Node) (resultFile, error) {
	if n.Frozen {
		return s.readFrozen(ctx, a, n)
	}
	var empty resultFile
	// A path walk (notably DAV) may have cached the old listing. Always
	// reload after waiting, including when the previous build failed.

	deadline := time.Now().Add(time.Duration(min(n.Generated.binding.WaitSeconds, 120)) * time.Second)
	for round := 0; round < 3; round++ {
		g := n.Generated
		if g.State == "failed" {
			return empty, &ErrBuildFailed{Step: g.ErrorStep, Message: g.Error}
		}
		if g.Built || g.checkCache {
			hit, err := s.lookupResult(ctx, g)
			if err == nil {
				if s.Hooks.OnTransformHit != nil {
					s.Hooks.OnTransformHit()
				}
				return hit, nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return empty, err
			}
		}
		req := dispatchRequest{binding: *g.binding, plan: g.index.ForOutputs(g.output), privateError: g.privateError}
		run, err := s.dispatch(ctx, a, g.ItemID, req)
		if err != nil {
			return empty, err
		}
		state := "done"
		if run.id != uuid.Nil {
			if g.binding.OnMiss == "fail" || g.binding.WaitSeconds == 0 {
				return empty, run.retry(ErrBuilding)
			}
			waiter := s.runWaiter()
			start := time.Now()
			state, err = waiter.Wait(ctx, run.id, min(time.Until(deadline), time.Duration(min(g.binding.WaitSeconds, 120))*time.Second))
			if s.Hooks.OnTransformWait != nil {
				s.Hooks.OnTransformWait(time.Since(start).Seconds())
			}
			if err != nil && !errors.Is(err, ErrBuilding) {
				return empty, err
			}
		}
		current, ok, err := s.loadGenerated(ctx, s.DB, a, n.ID)
		if err != nil {
			return empty, err
		}
		if !ok || current.Kind != "file" {
			return empty, ErrNotFound
		}
		n = current
		if n.Generated.ResultKey != g.ResultKey {
			continue
		}
		if n.Generated.Built {
			hit, err := s.lookupResult(ctx, n.Generated)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			} // evicted since the listing
			return hit, err
		}
		if n.Generated.State == "failed" {
			return empty, &ErrBuildFailed{Step: n.Generated.ErrorStep, Message: n.Generated.Error}
		}
		if state == "failed" {
			return empty, s.waitFailure(ctx, run.id, n.Generated)
		}
		if state == "done" || state == "cancelled" {
			return empty, errf(ErrBusy, "The build ended without creating this file. Try opening it again.")
		}

		return empty, run.retry(ErrBuilding)
	}
	return empty, errf(ErrBusy, "The source files changed during the build. Open the file again to use the current version.")
}

// A worker can record the failed step even if writing the back-off row
// failed. Only reveal its diagnostic using the freshly planned permissions.
func (s *Service) waitFailure(ctx context.Context, id uuid.UUID, g *Generated) error {
	var step *string
	var msg string
	err := s.DB.QueryRow(ctx, `SELECT failure.op,coalesce(failure.error,r.error,'build failed') FROM transform_runs r
 LEFT JOIN LATERAL (SELECT p->>'op' AS op,sr.error FROM jsonb_array_elements(r.plan->'steps') p
 JOIN transform_step_runs sr ON sr.run_id=r.id AND sr.step_id=p->>'id' WHERE sr.state='failed' LIMIT 1) failure ON true
 WHERE r.id=$1`, id).Scan(&step, &msg)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	switch msg {
	case "provider unavailable":
		return errProviderUnavailable
	case "provider digest changed":
		return errf(ErrBusy, "The provider changed during this build. Try opening the file again.")
	}
	if step == nil {
		return errf(ErrBusy, "The build ended without creating this file. Try opening it again.")
	}
	return &ErrBuildFailed{Step: *step, Message: g.failureMessage(msg)}
}

var errProviderUnavailable = errf(ErrBusy, "A provider required by this transform is offline. Check its status under Providers.")
var errNoWorker = errf(ErrBusy, "No worker is online for this build. Check the workers assigned to this transform.")

const defaultLiveRunLimit = 32
const privateBuildMessage = "Couldn't be generated"

type dispatchRequest struct {
	binding      resolvedBinding
	plan         transform.Plan
	privateError bool
	eager        bool
}

func (req dispatchRequest) key() string {
	if len(req.plan.Outputs) == 1 {
		return req.plan.Outputs[0].StepKey
	}
	return req.plan.Key
}

type dispatchedRun struct {
	id      uuid.UUID
	queued  time.Time
	started bool
}
type RunRetry struct {
	Reason  error
	Seconds int
}

func (e *RunRetry) Error() string { return e.Reason.Error() }
func (e *RunRetry) Unwrap() error { return e.Reason }
func (r dispatchedRun) retry(reason error) error {
	return &RunRetry{Reason: reason, Seconds: min(10, max(1, 1+int(time.Since(r.queued)/time.Second)))}
}

func (s *Service) dispatch(ctx context.Context, a Actor, item uuid.UUID, req dispatchRequest) (dispatchedRun, error) {
	var run dispatchedRun
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		run, err = s.dispatchTx(ctx, tx, a, item, req)
		return err
	})
	return run, err
}
func planQueue(p transform.Plan, reg transform.Registry) (string, string) {
	class, kind := "inline", "transform.inline"
	for _, step := range p.Steps {
		_, op, _ := reg.Operation(step.Op)
		if op.Class == "dedicated" {
			class, kind = "dedicated", "transform.dedicated."+step.ProviderID
			break
		}
		if op.Class == "job" {
			class, kind = "job", "transform.job"
		}
	}
	return class, kind
}

// Called under the actor's admission lock for both starts and promotions.
func checkReadBudget(ctx context.Context, tx pgx.Tx, a Actor) error {
	var full bool
	var oldest *time.Time
	err := tx.QueryRow(ctx, `SELECT count(*) >= coalesce((SELECT (value->>'transform_live_run_limit')::int FROM settings WHERE key='governance'),$2),min(queued_at)
 FROM transform_runs WHERE started_by=$1 AND state IN ('queued','running')`, a.User.ID, defaultLiveRunLimit).Scan(&full, &oldest)
	if err != nil {
		return err
	}
	if full {
		if oldest != nil {
			return (dispatchedRun{queued: *oldest}).retry(ErrRateLimited)
		}
		return ErrRateLimited
	}
	return nil
}

// Caller owns the queued eager job row and the actor admission lock.
func promoteEager(ctx context.Context, tx pgx.Tx, a Actor, id uuid.UUID) error {
	if err := checkReadBudget(ctx, tx, a); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE jobs SET payload=payload-'priority' WHERE payload->>'run_id'=$1", id.String()); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `WITH promoted AS (UPDATE transform_runs SET started_by=$2,promoted_at=now(),unserved_since=NULL WHERE id=$1 RETURNING id)
    SELECT pg_notify('drive_transform',id::text) FROM promoted`, id, a.User.ID)
	return err
}

func (s *Service) dispatchTx(ctx context.Context, tx pgx.Tx, a Actor, item uuid.UUID, req dispatchRequest) (dispatchedRun, error) {
	b, p := req.binding, req.plan
	var run dispatchedRun
	if len(p.Outputs) == 0 {
		return run, ErrNotFound
	}
	p.Key = req.key()
	// All callers acquire locks in actor, then key order. Batch callers
	// additionally sort their keys before entering this transaction.
	if !req.eager {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,1))", a.User.ID.String()); err != nil {
			return run, err
		}
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", p.Key); err != nil {
		return run, err
	}
	// Pin only this plan's reservations until its live run is visible.
	// Cache-hit reads do not take these locks.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended(k,3))
        FROM unnest($1::text[]) k`, stepKeys(p)); err != nil {
		return run, err
	}
	var owner *uuid.UUID
	var liveKind string
	var promotable bool
	err := tx.QueryRow(ctx, "SELECT r.id,r.item_id,coalesce(r.promoted_at,r.queued_at),j.kind,coalesce(j.status='queued' AND j.payload->>'priority'='eager',false) FROM transform_runs r JOIN jobs j ON j.payload->>'run_id'=r.id::text WHERE r.key=$1 AND r.state IN ('queued','running') AND j.status IN ('queued','running') FOR UPDATE OF j", p.Key).Scan(&run.id, &owner, &run.queued, &liveKind, &promotable)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return run, err
	}
	missing, versions, err := missingSteps(ctx, tx, p, b.registry)
	unavailable := err == errProviderUnavailable
	if err != nil && !unavailable {
		var failure *ErrBuildFailed
		if req.privateError && errors.As(err, &failure) {
			failure.Message = privateBuildMessage
		}
		return run, err
	}
	if !missing || run.id != uuid.Nil {
		if err := recordResultBindings(ctx, tx, b.ID, stepKeys(p)); err != nil {
			return run, err
		}
	}
	if !missing {
		return dispatchedRun{}, nil
	}
	class, kind := planQueue(p, b.registry)
	if liveKind != "" {
		kind = liveKind
	}
	var served bool
	if err := tx.QueryRow(ctx, "SELECT "+servedTransformKind("$1"), kind).Scan(&served); err != nil {
		return run, err
	}
	if !served {
		return run, errNoWorker
	}
	if unavailable {
		return run, errProviderUnavailable
	}
	if run.id != uuid.Nil {
		if !req.eager && promotable {
			if err := promoteEager(ctx, tx, a, run.id); err != nil {
				return run, err
			}
			run.queued = time.Now()
		}
		if owner != nil && *owner != item {
			_, err = tx.Exec(ctx, "SELECT pg_notify('drive_transform_join',$1)", run.id.String()+"/"+item.String())
		}
		return run, err
	}
	if !req.eager {
		if err := checkReadBudget(ctx, tx, a); err != nil {
			return run, err
		}
	}
	if err := checkTransformSources(ctx, tx, versions); err != nil {
		return run, err
	}
	if err := recordResultBindings(ctx, tx, b.ID, stepKeys(p)); err != nil {
		return run, err
	}
	run.id = newID()
	startedBy := a.userID()
	payload := map[string]string{"run_id": run.id.String()}
	if req.eager {
		startedBy = nil
		payload["priority"] = "eager"
	}
	var bindingID *uuid.UUID
	if b.ID != uuid.Nil {
		bindingID = &b.ID
	}
	err = tx.QueryRow(ctx, `INSERT INTO transform_runs(id,item_id,binding_id,key,class,plan,started_by,eager,concrete_folder) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING queued_at`, run.id, item, bindingID, p.Key, class, runPlan(p, b.Graph), startedBy, req.eager, b.FolderName).Scan(&run.queued)
	if err != nil {
		return run, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO jobs(kind,payload,max_attempts) VALUES ($1,$2,3)`, kind, payload); err != nil {
		return run, err
	}
	_, err = tx.Exec(ctx, "SELECT pg_notify('drive_transform',$1)", run.id.String())
	run.started = err == nil
	return run, err
}

// missingSteps checks back-off on every dependency and collects only the
// source versions the worker will need to open.
func missingSteps(ctx context.Context, q querier, p transform.Plan, reg transform.Registry) (bool, []string, error) {
	keys := stepKeys(p)
	rows, err := q.Query(ctx, `SELECT r.key IS NULL,f.error FROM unnest($1::text[]) WITH ORDINALITY ks(k,ord)
 LEFT JOIN transform_results r ON r.key=k LEFT JOIN transform_failures f ON f.key=k AND f.retry_after>now()
 ORDER BY ord`, keys)
	if err != nil {
		return false, nil, err
	}
	defer rows.Close()
	var versions []string
	missing := false
	for i := 0; rows.Next(); i++ {
		var absent bool
		var msg *string
		if err := rows.Scan(&absent, &msg); err != nil {
			return false, nil, err
		}
		step := p.Steps[i]
		if msg != nil {
			return false, nil, &ErrBuildFailed{Step: step.Op, Message: *msg}
		}
		if absent {
			if !reg[step.ProviderID].Available {
				return true, nil, errProviderUnavailable
			}
			missing = true
			for _, in := range step.Inputs {
				if in.VersionID != "" {
					versions = append(versions, in.VersionID)
				}
			}
		}
	}
	return missing, versions, rows.Err()
}

// Only source versions of uncached steps will be staged by the worker.
func checkTransformSources(ctx context.Context, q querier, versions []string) error {
	if len(versions) == 0 {
		return nil
	}
	var t tierRow
	err := q.QueryRow(ctx, `SELECT t.tier,t.confirmed_class,t.restore_status,t.restore_expires_at,t.release_after
 FROM versions v JOIN object_tiers t ON t.object_key=v.object_key
 WHERE v.id=ANY($1::uuid[]) AND `+tierBlockedSQL("t")+` LIMIT 1`, versions).Scan(&t.tier, &t.confirmedClass, &t.restoreStatus, &t.restoreExpiresAt, &t.releaseAfter)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return archivedError("Source file", &t)
}

type BindingInfo struct {
	ID         uuid.UUID         `json:"id"`
	FolderName string            `json:"folder_name"`
	Labels     map[string]string `json:"labels"`
}
type ItemBinding struct {
	BindingInfo
	// State is the generated folder's: built when everything in it is.
	State   string `json:"state,omitempty"`
	Error   string `json:"error,omitempty"`
	Clash   bool   `json:"clash"`
	Outputs []Node `json:"outputs"`
}
type GeneratedInfo struct {
	ItemID   uuid.UUID     `json:"item_id"`
	Path     string        `json:"path"`
	Binding  BindingInfo   `json:"binding"`
	Siblings []BindingInfo `json:"siblings"`
}

func (s *Service) itemPlans(ctx context.Context, q querier, a Actor, id uuid.UUID, folder ...string) (*Node, []bindingListing, error) {
	item, err := s.loadNode(ctx, q, a, id, false)
	if err != nil {
		return nil, nil, err
	}
	if item.Kind != "folder" {
		return nil, nil, ErrNotFound
	}
	bs, err := s.bindingsFor(ctx, q, id, folder...)
	if err != nil {
		return nil, nil, err
	}
	if len(bs) == 0 {
		return item, nil, nil
	}
	plans, err := s.bindingPlans(ctx, q, a, *item, bs)
	return item, plans, err
}

func (s *Service) ItemOutputs(ctx context.Context, a Actor, itemID uuid.UUID) ([]ItemBinding, error) {
	item, plans, err := s.itemPlans(ctx, s.DB, a, itemID)
	if err != nil {
		return nil, err
	}
	out := make([]ItemBinding, 0, len(plans))
	var refs []*Node
	canRetry := s.requireTransformWrites(a) == nil
	if err := s.rootStates(ctx, s.DB, item.ID, plans); err != nil {
		return nil, err
	}
	for _, p := range plans {
		b := p.binding
		entry := ItemBinding{BindingInfo: BindingInfo{b.ID, b.FolderName, b.Labels}, Clash: b.Clash, Outputs: []Node{}}
		if !b.Clash {
			entry.State = p.root.Generated.State
		}
		if !b.Clash && p.root.Generated.State == "failed" {
			entry.Error = p.root.Generated.Error
		}
		if !b.Clash && (entry.Error == "" || p.plan.Expansion != nil) {
			if err := s.startListingProbes(ctx, a, item.ID, &p); err != nil {
				return nil, err
			}
			b = p.binding
			nodes, err := s.outputNodes(ctx, s.DB, *item, b, p.plan, p.matched, p.root.inRestricted)
			if err != nil {
				return nil, err
			}
			sortGenerated(nodes, ListOpts{})
			for _, n := range nodes {
				if n.Kind == "file" {
					n.Generated.CanRetry = canRetry
					entry.Outputs = append(entry.Outputs, n)
				}
			}
			for i := range entry.Outputs {
				refs = append(refs, &entry.Outputs[i])
			}
		}
		out = append(out, entry)
	}
	return out, recordGenerated(ctx, s.DB, refs)
}

func (s *Service) ResolveGenerated(ctx context.Context, a Actor, id uuid.UUID) (GeneratedInfo, error) {
	var item, binding uuid.UUID
	var rel string
	if err := s.DB.QueryRow(ctx, "SELECT item_id,binding_id,rel_path FROM generated_refs WHERE id=$1", id).Scan(&item, &binding, &rel); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return s.resolveFrozen(ctx, a, id)
		}
		return GeneratedInfo{}, err
	}
	folder, _, _ := strings.Cut(rel, "/")
	n, plans, err := s.itemPlans(ctx, s.DB, a, item, folder)
	if err != nil {
		return GeneratedInfo{}, err
	}
	info := GeneratedInfo{ItemID: item, Path: rel, Siblings: []BindingInfo{}}
	for _, p := range plans {
		b := p.binding
		if b.Clash {
			continue
		}
		bi := BindingInfo{b.ID, b.FolderName, b.Labels}
		if b.ID != binding || b.FolderName != folder {
			info.Siblings = append(info.Siblings, bi)
			continue
		}
		if id != p.root.ID {
			nodes, err := s.outputNodes(ctx, s.DB, *n, b, p.plan, p.matched, p.root.inRestricted)
			if err != nil {
				return GeneratedInfo{}, err
			}
			if !slices.ContainsFunc(nodes, func(n Node) bool { return n.ID == id }) {
				return GeneratedInfo{}, ErrNotFound
			}
		}
		info.Binding = bi
	}
	if info.Binding.ID == uuid.Nil {
		return GeneratedInfo{}, ErrNotFound
	}
	return info, nil
}

func sortDispatchRequests(requests []dispatchRequest) {
	slices.SortFunc(requests, func(a, b dispatchRequest) int { return strings.Compare(a.key(), b.key()) })
}

type BuildCount struct {
	Failed    int `json:"failed"`
	Started   int `json:"started"`
	Remaining int `json:"remaining"`
}

func (s *Service) BuildItem(ctx context.Context, a Actor, itemID uuid.UUID, rel string) (BuildCount, error) {
	var count BuildCount
	folder, _, _ := strings.Cut(rel, "/")
	item, plans, err := s.itemPlans(ctx, s.DB, a, itemID, folder)
	if err != nil {
		return count, err
	}
	found := rel == ""
	var requests []dispatchRequest
	joined := map[uuid.UUID]bool{}
	discoveries := map[string]bool{}
	known := map[uuid.UUID][]string{}
	var cachedFolders []resolvedBinding
	recordKnown := func(binding uuid.UUID, plan transform.Plan) {
		known[binding] = append(known[binding], stepKeys(plan)...)
	}
	add := func(b resolvedBinding, plan transform.Plan, private bool) {
		if len(requests) == 200 {
			count.Remaining++
			return
		}
		requests = append(requests, dispatchRequest{binding: b, plan: plan, privateError: private})
	}
	for _, p := range plans {
		b := p.binding
		all := rel == "" || rel == b.FolderName
		if b.Clash || !all && !strings.HasPrefix(rel, b.FolderName+"/") {
			continue
		}
		if p.root.Generated.State == "failed" {
			if all {
				found = true
				count.Failed++
			}
			if p.plan.Expansion == nil {
				continue
			}
		}
		results, err := listingResults(ctx, s.DB, p.plan)
		if err != nil {
			return count, err
		}
		nodes := s.projectOutputs(*item, b, p.plan, p.matched, results, sizeHints{}, p.root.inRestricted)
		found = found || all
		sortGenerated(nodes, ListOpts{})
		remember := len(b.Params) > 0
		for _, n := range nodes {
			g := n.Generated
			if !all && g.Path != rel && !strings.HasPrefix(g.Path, rel+"/") {
				continue
			}
			found = true
			if g.State == "building" && g.RunID != nil {
				if results[g.output.StepKey].eager {
					add(b, g.index.ForOutputs(g.output), g.privateError)
					continue
				}
				joined[*g.RunID] = true
				recordKnown(b.ID, g.index.ForOutputs(g.output))
				continue
			}
			if n.Kind != "file" {
				if g.State == "failed" {
					count.Failed++
				}
				continue
			}
			if g.Built {
				if remember {
					cachedFolders = append(cachedFolders, b)
					remember = false
				}
				recordKnown(b.ID, g.index.ForOutputs(g.output))
				continue
			}
			if g.State == "failed" {
				count.Failed++
				continue
			}
			add(b, g.index.ForOutputs(g.output), g.privateError)
		}
		// A wildcard has no file node until its producer finishes. Count
		// and dispatch each missing producer, including on a subsequent page.
		if all {
			for _, need := range p.needs {
				plan := p.discoveryPlan(need)
				discoveries[need.StepKey] = true
				add(b, plan, b.hideErrors(plan))
			}
			ix := p.plan.Index()
			for _, o := range p.plan.Outputs {
				if !o.Open {
					continue
				}
				state := results[o.StepKey]
				if state.state == "building" && state.runID != nil {
					if state.eager {
						add(b, ix.ForOutputs(o), b.hideErrors(ix.ForOutputs(o)))
						continue
					}
					joined[*state.runID] = true
					recordKnown(b.ID, ix.ForOutputs(o))
					continue
				}
				if state.objects != nil {
					recordKnown(b.ID, ix.ForOutputs(o))
					continue
				}
				plan := ix.ForOutputs(o)
				if slices.ContainsFunc(plan.Steps, func(step transform.PlannedStep) bool { return results[step.Key].state == "failed" }) {
					count.Failed++
					continue
				}
				add(b, plan, b.hideErrors(plan))
			}
		}
	}
	if !found {
		return count, ErrNotFound
	}
	sortDispatchRequests(requests)
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		for _, b := range cachedFolders {
			if _, err := tx.Exec(ctx, "INSERT INTO transform_built_folders(item_id,binding_id,concrete_name) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", itemID, b.ID, b.FolderName); err != nil {
				return err
			}
		}
		for _, req := range requests {
			run, err := s.dispatchTx(ctx, tx, a, itemID, req)
			if errors.Is(err, ErrRateLimited) {
				count.Remaining++
				continue
			}
			var failed *ErrBuildFailed
			if errors.As(err, &failed) {
				count.Failed++
				continue
			}
			if err != nil {
				return err
			}
			// A live discovery still hides downstream outputs. Ask the caller
			// to revisit this wave even if another request started its run.
			if run.id != uuid.Nil && discoveries[req.key()] {
				count.Remaining++
				delete(discoveries, req.key())
			}
			if run.started {
				count.Started++
			}
		}
		if len(known) > 0 {
			for _, p := range plans {
				if keys := known[p.binding.ID]; len(keys) > 0 {
					if err := recordResultBindings(ctx, tx, p.binding.ID, keys); err != nil {
						return err
					}
				}
			}
		}
		if len(joined) > 0 {
			ids := slices.Collect(maps.Keys(joined))
			var unavailable bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM jobs j JOIN transform_runs r ON j.payload->>'run_id'=r.id::text WHERE r.id=ANY($1::uuid[]) AND j.status IN ('queued','running') AND NOT `+servedTransformKind("j.kind")+`)`, ids).Scan(&unavailable); err != nil {
				return err
			}
			if unavailable {
				return errNoWorker
			}
			_, err := tx.Exec(ctx, `SELECT pg_notify('drive_transform_join',id::text||'/'||$2::text)
 FROM transform_runs WHERE id=ANY($1::uuid[]) AND item_id<>$2::uuid AND state IN ('queued','running')`, slices.Collect(maps.Keys(joined)), itemID.String())
			return err
		}
		return nil
	})
	if err != nil {
		return BuildCount{}, err
	}
	return count, nil
}

type RunFilter struct {
	BindingID       *uuid.UUID
	Provider, State string
	Limit           int
}
type Run struct {
	ItemPath          string          `json:"item_path,omitempty"`
	BindingFolderName string          `json:"binding_folder_name,omitempty"`
	TransformName     string          `json:"transform_name,omitempty"`
	FailedStepOp      string          `json:"failed_step_op,omitempty"`
	ConcreteFolder    string          `json:"concrete_folder,omitempty"`
	ID                uuid.UUID       `json:"id"`
	ItemID            *uuid.UUID      `json:"item_id"`
	BindingID         *uuid.UUID      `json:"binding_id"`
	Key               string          `json:"key"`
	Class             string          `json:"class"`
	State             string          `json:"state"`
	Error             *string         `json:"error"`
	Worker            *string         `json:"worker"`
	QueuedAt          time.Time       `json:"queued_at"`
	StartedAt         *time.Time      `json:"started_at"`
	FinishedAt        *time.Time      `json:"finished_at"`
	Plan              json.RawMessage `json:"plan,omitempty"`
	Steps             json.RawMessage `json:"steps,omitempty"`

	// Eager is background work (a rule's build policy), not a reader's.
	// StartedBy is the reader whose request queued it; null for the system
	// (background work) or a removed account. PromotedAt: a reader joined
	// queued background work, which then counted as theirs. HandedOffAt: an
	// inline run moved to the job pool. UnservedSince: no live worker has
	// served its queue kind since then.
	Eager         bool       `json:"eager"`
	StartedBy     *UserRef   `json:"started_by"`
	PromotedAt    *time.Time `json:"promoted_at"`
	HandedOffAt   *time.Time `json:"handed_off_at"`
	UnservedSince *time.Time `json:"unserved_since"`
}

// Transform managers may inspect run history only while its binding anchor
// is readable. Admins can also inspect history after a binding is deleted.
const runVisibleSQL = `($3::boolean OR r.binding_id IN (
	SELECT b.id FROM transform_bindings b WHERE b.anchor_id IN (
		SELECT drive_readable($1::uuid, $2::boolean, false, ARRAY(SELECT DISTINCT anchor_id FROM transform_bindings)))))`

// runJSON is the run row as the API shows it (without the columns in
// omit), with who started it as {id,name}.
func runJSON(omit string) string {
	return `(to_jsonb(r)-'started_by'-'metrics_reported'` + omit + `) || jsonb_build_object('started_by',
    CASE WHEN su.id IS NOT NULL THEN jsonb_build_object('id',su.id,'name',su.name) END) || `
}

const runNamesSQL = `jsonb_build_object('binding_folder_name',b.folder_name,'transform_name',t.name,
    'failed_step_op',CASE WHEN r.state='failed' THEN (SELECT step->>'op' FROM transform_step_runs sr
    JOIN jsonb_array_elements(r.plan->'steps') step ON step->>'id'=sr.step_id WHERE sr.run_id=r.id AND sr.state='failed'
    ORDER BY sr.finished_at DESC LIMIT 1) END)`

const runTablesSQL = ` FROM transform_runs r LEFT JOIN transform_bindings b ON b.id=r.binding_id
    LEFT JOIN transforms t ON t.id=b.transform_id LEFT JOIN users su ON su.id=r.started_by `

func (s *Service) Runs(ctx context.Context, a Actor, f RunFilter) ([]Run, error) {
	if err := s.requireTransforms(a); err != nil {
		return nil, err
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `SELECT `+runJSON("-'plan'")+runNamesSQL+runTablesSQL+` WHERE `+runVisibleSQL+` AND ($4::uuid IS NULL OR r.binding_id=$4)
 AND ($5='' OR r.state=$5) AND ($6='' OR EXISTS(SELECT FROM jsonb_array_elements(r.plan->'steps') s WHERE s->>'provider_id'=$6))
 ORDER BY r.queued_at DESC,r.id LIMIT $7`, uid, staff, a.User.IsAdmin(), f.BindingID, f.State, f.Provider, min(f.Limit, 1000))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for _, r := range out {
		if r.ItemID != nil {
			ids = append(ids, *r.ItemID)
		}
	}
	paths, err := transformPaths(ctx, s.DB, a, ids, false)
	for i := range out {
		if id := out[i].ItemID; id != nil {
			out[i].ItemPath = paths[*id]
		}
	}
	return out, err
}
func (s *Service) GetRun(ctx context.Context, a Actor, id uuid.UUID) (Run, error) {
	if err := s.requireTransforms(a); err != nil {
		return Run{}, err
	}
	var r Run
	uid, staff := userArgs(a)
	err := s.DB.QueryRow(ctx, `SELECT `+runJSON("")+runNamesSQL+`,coalesce((SELECT jsonb_agg(to_jsonb(s) ORDER BY started_at,step_id) FROM transform_step_runs s WHERE s.run_id=r.id),'[]')
 `+runTablesSQL+` WHERE r.id=$4 AND `+runVisibleSQL, uid, staff, a.User.IsAdmin(), id).Scan(&r, &r.Steps)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	if err == nil && !a.User.IsAdmin() {
		err = s.redactRunInputs(ctx, a, &r)
	}
	if err == nil && r.ItemID != nil {
		var paths map[uuid.UUID]string
		paths, err = transformPaths(ctx, s.DB, a, []uuid.UUID{*r.ItemID}, false)
		r.ItemPath = paths[*r.ItemID]
	}
	if err == nil {
		err = readableStepIDs(&r)
	}
	return r, err
}

// Storage ids are opaque tuples. Format both sides of the history join
// after redaction, leaving the worker contract and historical keys intact.
func readableStepIDs(r *Run) error {
	var p workerPlan
	if err := json.Unmarshal(r.Plan, &p); err != nil {
		return err
	}
	labels := map[string]string{}
	escape := strings.NewReplacer("\\", "\\\\", ":", "\\:")
	for i := range p.Steps {
		step := &p.Steps[i]
		label := escape.Replace(step.NodeID)
		if step.Element != "" {
			label += ": " + escape.Replace(step.Element)
		}
		if step.Element == "[redacted]" {
			label = step.ID
		}
		labels[step.ID] = label
		step.ID = label
	}
	var history []map[string]json.RawMessage
	if err := json.Unmarshal(r.Steps, &history); err != nil {
		return err
	}
	for _, row := range history {
		var id string
		if err := json.Unmarshal(row["step_id"], &id); err != nil {
			return err
		}
		if name, ok := labels[id]; ok {
			row["step_id"], _ = json.Marshal(name)
		}
	}
	var err error
	r.Plan, err = json.Marshal(p)
	if err != nil {
		return err
	}
	r.Steps, err = json.Marshal(history)
	return err
}

// A historical shortcut or path may now point at a different file. Check
// both the entry used by the plan and the owner of the recorded version.
func (s *Service) redactRunInputs(ctx context.Context, a Actor, r *Run) error {
	var p workerPlan
	if err := json.Unmarshal(r.Plan, &p); err != nil {
		return err
	}
	var paths, versions []string
	for _, step := range p.Steps {
		for _, in := range step.Inputs {
			if in["version_id"] != "" {
				paths = append(paths, in["rel"])
				versions = append(versions, in["version_id"])
			}
		}
	}
	if len(versions) == 0 {
		return nil
	}
	var src itemSources
	if r.ItemID != nil {
		var err error
		src, err = s.itemSources(ctx, s.DB, a, *r.ItemID, paths)
		if err != nil {
			return err
		}
	}
	rows, err := s.DB.Query(ctx, "SELECT id::text,node_id FROM versions WHERE id=ANY($1::uuid[])", versions)
	if err != nil {
		return err
	}
	defer rows.Close()
	owners := map[string]uuid.UUID{}
	for rows.Next() {
		var v string
		var node uuid.UUID
		if err := rows.Scan(&v, &node); err != nil {
			return err
		}
		owners[v] = node
	}
	if err := rows.Err(); err != nil {
		return err
	}
	const placeholder = "[redacted]"
	hidden := map[string]bool{}
	for _, step := range p.Steps {
		for _, in := range step.Inputs {
			rel, v := in["rel"], in["version_id"]
			if v == "" {
				continue
			}
			owner, ok := owners[v]
			if !ok || src.ids[rel].target != owner || src.unreadable[rel] {
				hidden[rel] = true
				in["rel"], in["name"] = placeholder, placeholder
				delete(in, "version_id")
			}
		}
	}
	if len(hidden) == 0 {
		return nil
	}
	ids := map[string]string{}
	for i := range p.Steps {
		step := &p.Steps[i]
		if hidden[step.Element] {
			ids[step.ID] = step.Key
			step.ID, step.Element = step.Key, placeholder
		}
		for _, in := range step.Inputs {
			if hidden[in["name"]] {
				in["name"] = placeholder
			}
		}
	}
	r.Plan, err = json.Marshal(p)
	if err != nil {
		return err
	}
	var history []map[string]json.RawMessage
	if err := json.Unmarshal(r.Steps, &history); err != nil {
		return err
	}
	for _, step := range history {
		var id string
		if err := json.Unmarshal(step["step_id"], &id); err != nil {
			return err
		}
		if replacement, ok := ids[id]; ok {
			step["step_id"], _ = json.Marshal(replacement)
		}
	}
	r.Steps, err = json.Marshal(history)
	return err
}

// CancelRun fences any in-flight publication by removing its job under the
// same job/run locks as the worker. Already published steps remain reusable.
func (s *Service) CancelRun(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := s.requireTransformWrites(a); err != nil {
		return err
	}
	uid, staff := userArgs(a)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var job int64
		err := tx.QueryRow(ctx, `SELECT j.id FROM jobs j JOIN transform_runs r ON r.id::text=j.payload->>'run_id' WHERE r.id=$4 AND `+runVisibleSQL+` AND (j.kind IN ('transform.inline','transform.job') OR j.kind LIKE 'transform.dedicated.%') AND j.status IN ('queued','running') AND r.state IN ('queued','running') FOR UPDATE OF j`, uid, staff, a.User.IsAdmin(), id).Scan(&job)
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM transform_runs r WHERE r.id=$4 AND `+runVisibleSQL+`)`, uid, staff, a.User.IsAdmin(), id).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrNotFound
			}
			return errf(ErrConflict, "Only a queued or running build can be cancelled.")
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT id FROM transform_runs r WHERE id=$4 AND `+runVisibleSQL+` AND state IN ('queued','running') FOR UPDATE`, uid, staff, a.User.IsAdmin(), id).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errf(ErrConflict, "Only a queued or running build can be cancelled.")
			}
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM jobs WHERE id=$1", job); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE transform_step_runs SET state='cancelled',finished_at=now() WHERE run_id=$1 AND state IN ('queued','running')`, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `WITH stopped AS (UPDATE transform_runs SET state='cancelled',finished_at=now() WHERE id=$1 RETURNING id) SELECT pg_notify('drive_transform_done',id::text) FROM stopped`, id)
		return err
	})
}

func (s *Service) RetryRun(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := s.requireTransformWrites(a); err != nil {
		return err
	}
	r, err := s.GetRun(ctx, a, id)
	if err != nil {
		return err
	}
	if r.State != "failed" {
		return errf(ErrConflict, "Only a failed build can be retried.")
	}
	if r.BindingID == nil {
		return errf(ErrConflict, "The folder binding for this build was deleted.")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// A concurrent binding deletion must either win before retry changes
		// back-off, or wait until the new run has been enqueued.
		var exists int
		if err := tx.QueryRow(ctx, "SELECT 1 FROM transform_bindings WHERE id=$1 FOR KEY SHARE", r.BindingID).Scan(&exists); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errf(ErrConflict, "The folder binding for this build was deleted.")
			}
			return err
		}
		// Never clear a newer run's failure.
		_, err := tx.Exec(ctx, `DELETE FROM transform_failures f USING transform_step_runs sr
  WHERE sr.run_id=$1 AND sr.state='failed' AND sr.key=f.key AND f.failed_at <= $2
  AND sr.run_id=(SELECT latest.run_id FROM transform_step_runs latest
   WHERE latest.key=f.key AND latest.state='failed' ORDER BY latest.finished_at DESC LIMIT 1)`, id, r.FinishedAt)
		if err != nil {
			return err
		}
		if r.ItemID == nil {
			return nil
		}
		_, plans, err := s.itemPlans(ctx, tx, a, *r.ItemID, r.ConcreteFolder)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		i := slices.IndexFunc(plans, func(p bindingListing) bool {
			return p.binding.ID == *r.BindingID && (r.ConcreteFolder == "" || r.ConcreteFolder == p.binding.FolderName) && !p.binding.Clash
		})
		if i < 0 {
			return nil
		}
		p := plans[i]
		var old struct{ Outputs []struct{ Path string } }
		if err := json.Unmarshal(r.Plan, &old); err != nil {
			return err
		}
		current := map[string]bool{}
		for _, o := range p.plan.Outputs {
			current[o.Path] = true
		}
		// Retry the current versions and settings at the failed paths. Do not
		// replay an old worker plan after a source or recipe changes.
		wanted := map[string]bool{}
		for _, o := range old.Outputs {
			if current[o.Path] {
				wanted[o.Path] = true
			}
		}
		ix := p.plan.Index()
		var requests []dispatchRequest
		for _, need := range p.needs {
			// A discovery run can fail before any output paths are known.
			plan := p.discoveryPlan(need)
			var previous workerPlan
			if err := json.Unmarshal(r.Plan, &previous); err != nil {
				return err
			}
			if slices.ContainsFunc(previous.Steps, func(step workerStep) bool {
				return step.NodeID == need.Step.NodeID && step.Element == need.Step.Element
			}) {
				requests = append(requests, dispatchRequest{binding: p.binding, plan: plan})
			}
		}
		for name := range wanted {
			requests = append(requests, dispatchRequest{binding: p.binding, plan: ix.For(name)})
		}
		sortDispatchRequests(requests)
		for _, req := range requests {
			if _, err := s.dispatchTx(ctx, tx, a, *r.ItemID, req); err != nil {
				return err
			}
		}
		return nil
	})
}

// TransformNotice identifies work, never authorizes delivery. Resolve its
// outputs against each subscriber's current view before putting them on SSE.
type TransformNotice struct {
	terminal  bool
	ItemID    *uuid.UUID
	keys      map[string]bool
	failedKey string
}
type TransformRunEvent struct {
	Refetch   bool       `json:"-"`
	ItemID    uuid.UUID  `json:"item_id"`
	BindingID uuid.UUID  `json:"binding_id"`
	Path      string     `json:"path"`
	State     string     `json:"state"`
	Progress  *Progress  `json:"progress,omitempty"`
	RunID     *uuid.UUID `json:"run_id,omitempty"`
	ErrorStep string     `json:"error_step,omitempty"`
	Error     string     `json:"error,omitempty"`
	Size      *int64     `json:"size,omitempty"`
}

// ObserveTransformRuns claims one batch across all API replicas. A burst
// that collapses SSE progress into a refetch still counts every completion.
func (s *Service) ObserveTransformRuns(ctx context.Context) (bool, error) {
	if s.Hooks.OnTransformRun == nil && s.Hooks.OnTransformStep == nil && s.Hooks.OnTransformStepCacheHit == nil {
		return false, nil
	}
	const batch = 256
	if s.DB.IsSQLite() {
		rows, err := s.DB.Query(ctx, `SELECT id, state, started_at, finished_at FROM transform_runs
			WHERE NOT metrics_reported AND finished_at IS NOT NULL AND started_at IS NOT NULL
			ORDER BY finished_at LIMIT $1`, batch)
		if err != nil {
			return false, err
		}
		type obs struct {
			id      uuid.UUID
			state   string
			started time.Time
			fin     time.Time
		}
		var items []obs
		for rows.Next() {
			var o obs
			if err := rows.Scan(&o.id, &o.state, &o.started, &o.fin); err != nil {
				rows.Close()
				return false, err
			}
			items = append(items, o)
		}
		rows.Close()
		if err := rows.Err(); err != nil || len(items) == 0 {
			return false, err
		}
		ids := make([]uuid.UUID, len(items))
		for i, o := range items {
			ids[i] = o.id
			if s.Hooks.OnTransformRun != nil {
				s.Hooks.OnTransformRun(o.state, o.fin.Sub(o.started).Seconds())
			}
		}
		_, err = s.DB.Exec(ctx, `UPDATE transform_runs SET metrics_reported = true WHERE id = ANY($1)`, ids)
		return len(items) == batch, err
	}
	rows, err := s.DB.Query(ctx, `WITH completed AS (
		SELECT id FROM transform_runs WHERE NOT metrics_reported AND finished_at IS NOT NULL AND started_at IS NOT NULL
		ORDER BY finished_at LIMIT $1 FOR UPDATE SKIP LOCKED
	), claimed AS (
		UPDATE transform_runs r SET metrics_reported=true FROM completed c WHERE r.id=c.id
		RETURNING r.id,r.plan,r.state,r.started_at,r.finished_at
	)
	SELECT false,false,'','',state,extract(epoch FROM finished_at-started_at)::float8 FROM claimed
	UNION ALL
	SELECT true,s.cache_hit,s.provider_id,p->>'op',s.state,extract(epoch FROM s.finished_at-s.started_at)::float8
	FROM claimed c CROSS JOIN LATERAL jsonb_array_elements(c.plan->'steps') p
	JOIN transform_step_runs s ON s.step_id=p->>'id'
	WHERE s.run_id=c.id AND s.started_at IS NOT NULL AND s.finished_at IS NOT NULL`, batch)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var step, cacheHit bool
		var provider, op, state string
		var seconds float64
		if err := rows.Scan(&step, &cacheHit, &provider, &op, &state, &seconds); err != nil {
			return false, err
		}
		if cacheHit {
			if s.Hooks.OnTransformStepCacheHit != nil {
				s.Hooks.OnTransformStepCacheHit(provider, op)
			}
		} else if step {
			if s.Hooks.OnTransformStep != nil {
				s.Hooks.OnTransformStep(provider, op, state, seconds)
			}
		} else {
			n++
			if s.Hooks.OnTransformRun != nil {
				s.Hooks.OnTransformRun(state, seconds)
			}
		}
	}
	return n == batch, rows.Err()
}

func (s *Service) TransformNotice(ctx context.Context, id uuid.UUID) (TransformNotice, error) {
	var n TransformNotice
	var keys []string
	err := s.DB.QueryRow(ctx, `SELECT item_id,state IN ('done','failed','cancelled'),
 ARRAY(SELECT j->>'step_key' FROM jsonb_array_elements(plan->'outputs') j),
 coalesce((SELECT key FROM transform_step_runs s WHERE s.run_id=r.id AND s.state='failed' LIMIT 1),'') FROM transform_runs r WHERE id=$1`, id).
		Scan(&n.ItemID, &n.terminal, &keys, &n.failedKey)
	if err != nil {
		return n, err
	}
	n.keys = map[string]bool{}
	for _, key := range keys {
		n.keys[key] = true
	}
	return n, nil
}

// RunEventSnapshot holds one item projection for all subscribers. Source
// identities stay private to core until delivery checks the current actor.
type RunEventSnapshot struct {
	item   uuid.UUID
	groups []runBindingEvents
	ids    []uuid.UUID
}
type runBindingEvents struct {
	public  bool
	inputs  []sourceIDs
	outputs []runOutputEvent
}
type runOutputEvent struct {
	event  TransformRunEvent
	inputs []sourceIDs
}

func (s *Service) RunEventSnapshot(ctx context.Context, notice TransformNotice) (*RunEventSnapshot, error) {
	item := Node{ID: *notice.ItemID}
	// An unlisted parameter value may have been opened by path. Include
	// those concrete folders when projecting updates for authorized subscribers.
	var opened []string
	if err := s.DB.QueryRow(ctx, `SELECT ARRAY(SELECT DISTINCT split_part(r.rel_path,'/',1) FROM generated_refs r JOIN transform_bindings b ON b.id=r.binding_id WHERE r.item_id=$1 AND b.params<>'{}')`, item.ID).Scan(&opened); err != nil {
		return nil, err
	}
	bs, err := s.bindingsFor(ctx, s.DB, item.ID, opened...)
	if err != nil {
		return nil, err
	}
	src, err := s.itemSources(ctx, s.DB, Actor{}, item.ID, sourcePatterns(bs))
	if err != nil {
		return nil, err
	}
	// This snapshot is not a reader's listing. Project every candidate,
	// then apply item, binding and per-output access in VisibleRunEvents.
	src.unreadable = nil
	reg, err := s.registry(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	plans := s.planBindings(Actor{}, item, bs, src, reg)
	snapshot := &RunEventSnapshot{item: item.ID, ids: []uuid.UUID{item.ID}}
	unique := map[uuid.UUID]bool{item.ID: true}
	for _, pair := range src.ids {
		for _, id := range []uuid.UUID{pair.entry, pair.target} {
			if !unique[id] {
				snapshot.ids = append(snapshot.ids, id)
				unique[id] = true
			}
		}
	}
	for _, p := range plans {
		if err := s.expandListing(ctx, s.DB, &p); err != nil {
			return nil, err
		}
		if p.binding.Clash || !slices.ContainsFunc(p.plan.Steps, func(s transform.PlannedStep) bool { return notice.keys[s.Key] || notice.failedKey == s.Key }) {
			continue
		}
		nodes, err := s.outputNodes(ctx, s.DB, item, p.binding, p.plan, p.matched, p.root.inRestricted)
		if err != nil {
			return nil, err
		}
		var bindingInputs []sourceIDs
		for _, files := range p.matched {
			for _, file := range files {
				bindingInputs = append(bindingInputs, src.ids[file.Rel])
			}
		}
		group := runBindingEvents{public: p.binding.OutputsPublic, inputs: bindingInputs}
		// The first probe result introduces names that have no cached web rows
		// to patch. Ask visible subscribers to refetch the directory once.
		if notice.terminal && slices.ContainsFunc(p.binding.Graph.ProbeSteps(p.plan), func(step transform.PlannedStep) bool { return notice.keys[step.Key] }) {
			group.outputs = append(group.outputs, runOutputEvent{event: TransformRunEvent{Refetch: true}})
		}
		for _, n := range nodes {
			g := n.Generated
			if n.Kind != "file" {
				continue
			}
			if !notice.keys[g.output.StepKey] {
				if notice.failedKey == "" || g.State != "failed" {
					continue
				}
				pruned := g.index.ForOutputs(g.output)
				if !slices.ContainsFunc(pruned.Steps, func(s transform.PlannedStep) bool { return s.Key == notice.failedKey }) {
					continue
				}
			}
			ev := TransformRunEvent{ItemID: g.ItemID, BindingID: g.BindingID, Path: g.Path, State: g.State, Progress: g.Progress, RunID: g.RunID, ErrorStep: g.ErrorStep, Error: g.Error}
			if g.SizeExact {
				ev.Size = &n.Size
			}
			candidate := runOutputEvent{event: ev}
			if ev.State == "failed" {
				for _, step := range g.index.ForOutputs(g.output).Steps {
					for _, in := range step.Inputs {
						if in.VersionID != "" {
							candidate.inputs = append(candidate.inputs, src.ids[in.Rel])
						}
					}
				}
			}
			group.outputs = append(group.outputs, candidate)
		}
		if len(group.outputs) > 0 {
			snapshot.groups = append(snapshot.groups, group)
		}
	}
	return snapshot, nil
}

func (s *Service) VisibleRunEvents(ctx context.Context, a Actor, snapshot *RunEventSnapshot) ([]TransformRunEvent, error) {
	if a.User == nil || len(snapshot.groups) == 0 {
		return nil, nil
	}
	var token *uuid.UUID
	if a.Scope != nil {
		token = &a.Scope.TokenID
	}
	user, err := scanUser(s.DB.QueryRow(ctx, userSelect+` WHERE id=$1 AND disabled_at IS NULL AND
  ($2::uuid IS NULL OR EXISTS (SELECT FROM api_tokens t WHERE t.id=$2 AND t.user_id=users.id AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at>now())))`, a.User.ID, token))
	if err != nil {
		return nil, err
	}
	if a.Scope != nil && (a.Scope.Kind == "mount" && !user.Capabilities.Mount || a.Scope.Kind != "mount" && !user.Capabilities.APIAccess) {
		return nil, ErrUnauthorized
	}
	a.User = user

	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `WITH readable AS MATERIALIZED (SELECT drive_readable($1,$2,$3,$4::uuid[]) AS id)
 SELECT n.id FROM nodes n WHERE n.id=ANY($4) AND n.trashed_at IS NULL AND ($3 OR n.id IN (SELECT id FROM readable))
 AND ($5::uuid IS NULL OR EXISTS(SELECT FROM node_paths WHERE ancestor_id=$5 AND descendant_id=n.id))`, uid, staff, user.IsAdmin(), snapshot.ids, scopeRoot(a))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	allowed := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		allowed[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !allowed[snapshot.item] {
		return nil, nil
	}
	canRead := func(inputs []sourceIDs) bool {
		for _, pair := range inputs {
			if !allowed[pair.entry] || !allowed[pair.target] {
				return false
			}
		}
		return true
	}
	manager := s.requireTransforms(a) == nil
	var events []TransformRunEvent
	for _, group := range snapshot.groups {
		if !group.public && !canRead(group.inputs) {
			continue
		}
		for _, candidate := range group.outputs {
			ev := candidate.event
			if ev.State == "failed" && !manager && !canRead(candidate.inputs) {
				ev.Error = privateBuildMessage
			}
			events = append(events, ev)
		}
	}
	return events, nil
}

// Each chore handles at most one batch per tick. SKIP LOCKED allows other
// replicas to make progress and leaves busy rows for a later sweep.
const transformReapBatch = 128

func servedTransformKind(kind string) string {
	return "EXISTS(SELECT FROM transform_workers w WHERE " + kind + "=ANY(w.kinds) AND w.seen_at>=now()-interval '2 minutes')"
}

func (s *Service) ReapTransformRuns(ctx context.Context) error {
	// Workers claim the job before the run. Acquire both locks in that order,
	// then recheck state and the worker registry in a fresh snapshot.
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT j.id,r.id FROM jobs j JOIN transform_runs r ON j.payload->>'run_id'=r.id::text
  WHERE j.status='queued' AND r.state='queued' AND (
   j.kind='transform.inline' AND coalesce(r.promoted_at,r.queued_at)<now()-interval '10 minutes' OR
   (j.kind='transform.job' OR j.kind LIKE 'transform.dedicated.%') AND (
    (r.unserved_since IS NULL) <> `+servedTransformKind("j.kind")+` OR
    r.unserved_since<=now()-interval '10 minutes' OR greatest(r.promoted_at,r.handed_off_at,r.queued_at)<=now()-interval '24 hours'))
  ORDER BY r.queued_at LIMIT $1 FOR UPDATE OF j SKIP LOCKED`, transformReapBatch)
		if err != nil {
			return err
		}
		type candidate struct {
			job int64
			run uuid.UUID
		}
		batch, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (candidate, error) {
			var c candidate
			err := row.Scan(&c.job, &c.run)
			return c, err
		})
		if err != nil {
			return err
		}
		for _, c := range batch {
			var stale, served bool
			err := tx.QueryRow(ctx, `SELECT CASE WHEN j.kind='transform.inline' THEN coalesce(r.promoted_at,r.queued_at)<=now()-interval '10 minutes'
    ELSE greatest(r.promoted_at,r.handed_off_at,r.queued_at)<=now()-interval '24 hours' OR coalesce(r.unserved_since<=now()-interval '10 minutes' AND NOT `+servedTransformKind("j.kind")+`,false) END,`+servedTransformKind("j.kind")+`
    FROM jobs j JOIN transform_runs r ON j.payload->>'run_id'=r.id::text WHERE j.id=$1 AND r.id=$2 AND j.status='queued' AND r.state='queued' FOR UPDATE OF r`, c.job, c.run).Scan(&stale, &served)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if !stale {
				if _, err := tx.Exec(ctx, `UPDATE transform_runs SET unserved_since=CASE WHEN $2 THEN NULL ELSE coalesce(unserved_since,now()) END WHERE id=$1`, c.run, served); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(ctx, "DELETE FROM jobs WHERE id=$1", c.job); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `WITH cancelled AS (UPDATE transform_runs SET state='cancelled',finished_at=now() WHERE id=$1 RETURNING id) SELECT pg_notify('drive_transform_done',id::text) FROM cancelled`, c.run); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Save timing before removing the producing step's history. Once every
	// step of an expired run has been removed its parent can be deleted.
	if s.DB.IsSQLite() {
		rows, err := s.DB.Query(ctx, `SELECT sr.run_id, sr.step_id FROM transform_step_runs sr JOIN transform_runs tr ON tr.id = sr.run_id
			WHERE (sr.finished_at < now() - interval '30 days' AND sr.state IN ('done','failed','cancelled'))
			   OR (tr.finished_at < now() - interval '30 days' AND tr.state IN ('done','failed','cancelled'))
			ORDER BY sr.finished_at LIMIT $1`, transformReapBatch)
		if err != nil {
			return err
		}
		type oldStep struct {
			runID  uuid.UUID
			stepID string
		}
		var oldSteps []oldStep
		for rows.Next() {
			var os oldStep
			if err := rows.Scan(&os.runID, &os.stepID); err != nil {
				rows.Close()
				return err
			}
			oldSteps = append(oldSteps, os)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, os := range oldSteps {
			if _, err := s.DB.Exec(ctx, `DELETE FROM transform_step_runs WHERE run_id = $1 AND step_id = $2`, os.runID, os.stepID); err != nil {
				return err
			}
		}
	} else if _, err = s.DB.Exec(ctx, `WITH old AS MATERIALIZED (
        SELECT sr.run_id,sr.step_id,sr.key FROM transform_step_runs sr JOIN transform_runs tr ON tr.id=sr.run_id
        WHERE (sr.finished_at<now()-interval '30 days' AND sr.state IN ('done','failed','cancelled'))
           OR (tr.finished_at<now()-interval '30 days' AND tr.state IN ('done','failed','cancelled'))
        ORDER BY sr.finished_at LIMIT $1 FOR UPDATE OF sr SKIP LOCKED
    ), timed AS (UPDATE transform_results r SET build_ms=`+resultBuildTimeSQL+`
        WHERE r.build_ms IS NULL AND r.key IN (SELECT key FROM old))
    DELETE FROM transform_step_runs s USING old WHERE s.run_id=old.run_id AND s.step_id=old.step_id`, transformReapBatch); err != nil {
		return err
	}
	if _, err = s.DB.Exec(ctx, `DELETE FROM transform_runs WHERE id IN (
        SELECT r.id FROM transform_runs r WHERE r.finished_at<now()-interval '30 days' AND r.state IN ('done','failed','cancelled')
        AND NOT EXISTS(SELECT FROM transform_step_runs s WHERE s.run_id=r.id)
        ORDER BY r.finished_at LIMIT $1 FOR UPDATE SKIP LOCKED)`, transformReapBatch); err != nil {
		return err
	}
	if _, err = s.DB.Exec(ctx, `DELETE FROM transform_failures WHERE key IN (
        SELECT key FROM transform_failures WHERE retry_after<now()-interval '7 days'
        ORDER BY retry_after LIMIT $1 FOR UPDATE SKIP LOCKED)`, transformReapBatch); err != nil {
		return err
	}
	if !s.DB.IsSQLite() {
		if err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return expireTransformResults(ctx, tx) }); err != nil {
			return err
		}
		if err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return retireTransformObjects(ctx, tx, max(time.Hour, s.URLTTL)) }); err != nil {
			return err
		}
	}
	if err = s.deleteTransformBlobs(ctx); err != nil {
		return err
	}
	if s.Hooks.OnTransformStuckDeletes != nil {
		var stuck float64
		if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM transform_object_deletes WHERE attempts>0").Scan(&stuck); err != nil {
			return err
		}
		s.Hooks.OnTransformStuckDeletes(stuck)
	}
	return nil
}

const liveTransformKeys = `live AS MATERIALIZED (
    SELECT key FROM transform_runs WHERE state IN ('queued','running')
    UNION SELECT step->>'key' FROM transform_runs r CROSS JOIN LATERAL jsonb_array_elements(r.plan->'steps') step
    WHERE r.state IN ('queued','running'))`

const expiredTransformResult = `NOT EXISTS(SELECT FROM transform_freeze_keys fk WHERE fk.key=r.key) AND NOT EXISTS(SELECT FROM live WHERE key=r.key)
    AND NOT EXISTS (SELECT FROM transform_result_bindings rb JOIN transform_bindings b ON b.id=rb.binding_id
        WHERE rb.key=r.key AND b.state='on' AND (b.keep_days IS NULL OR
        now()-coalesce(r.last_read_at,r.created_at)<=b.keep_days*interval '1 day'))`

func expireTransformResults(ctx context.Context, tx pgx.Tx) error {
	// Combine actual results with reservations from a failed or cancelled
	// dispatch. Take per-key locks without waiting for publications or runs.
	var keys []string
	err := tx.QueryRow(ctx, `WITH `+liveTransformKeys+`, expired AS (
        SELECT r.key FROM transform_results r WHERE `+expiredTransformResult+`
        ORDER BY r.key LIMIT $1 FOR UPDATE SKIP LOCKED
    ), unused AS (
        SELECT rb.key FROM transform_result_bindings rb WHERE NOT EXISTS(SELECT FROM live WHERE key=rb.key)
        AND NOT EXISTS(SELECT FROM transform_results r WHERE r.key=rb.key)
        ORDER BY rb.key LIMIT $1 FOR UPDATE SKIP LOCKED
    ), candidates AS MATERIALIZED (SELECT key FROM expired UNION SELECT key FROM unused)
    SELECT ARRAY(SELECT key FROM candidates WHERE pg_try_advisory_xact_lock(hashtextextended(key,3)))`, transformReapBatch).Scan(&keys)
	if err != nil || len(keys) == 0 {
		return err
	}
	// Fresh snapshot after locking: a dispatch may just have committed
	// a longer binding or a new live run depending on this step.
	if _, err = tx.Exec(ctx, `WITH `+liveTransformKeys+` DELETE FROM transform_results r
        WHERE r.key=ANY($1) AND `+expiredTransformResult, keys); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH `+liveTransformKeys+` DELETE FROM transform_result_bindings rb WHERE rb.key=ANY($1)
        AND NOT EXISTS(SELECT FROM live WHERE key=rb.key)
        AND NOT EXISTS(SELECT FROM transform_results r WHERE r.key=rb.key)`, keys)
	return err
}

const unreferencedObject = `NOT EXISTS (SELECT FROM transform_frozen f WHERE f.sha256=o.sha256) AND NOT EXISTS (SELECT FROM transform_results r
    WHERE r.outputs @> jsonb_build_array(jsonb_build_object('sha256',o.sha256)))`

func retireTransformObjects(ctx context.Context, tx pgx.Tx, grace time.Duration) error {
	var hashes []string
	err := tx.QueryRow(ctx, `WITH candidates AS MATERIALIZED (
        SELECT o.sha256 FROM transform_objects o
        WHERE (unreferenced_since IS NULL OR unreferenced_since<=now()-$2::interval)
        AND `+unreferencedObject+` ORDER BY unreferenced_since NULLS LAST,sha256 LIMIT $1 FOR UPDATE SKIP LOCKED
    ) SELECT ARRAY(SELECT sha256 FROM candidates WHERE pg_try_advisory_xact_lock(hashtextextended(sha256,2)))`,
		transformReapBatch, grace).Scan(&hashes)
	if err != nil || len(hashes) == 0 {
		return err
	}
	// Publishers reserve the same hash before checking for existing bytes.
	// Recheck references with a new snapshot under that reservation, then
	// hand the blob off to the queue in the transaction that retires its row.
	_, err = tx.Exec(ctx, `WITH retired AS (
        DELETE FROM transform_objects o WHERE sha256=ANY($1) AND unreferenced_since<=now()-$2::interval
        AND `+unreferencedObject+` RETURNING sha256,object_key
    ), marked AS (UPDATE transform_objects o SET unreferenced_since=clock_timestamp()
        WHERE sha256=ANY($1) AND unreferenced_since IS NULL AND `+unreferencedObject+`)
    INSERT INTO transform_object_deletes(sha256,object_key) SELECT * FROM retired`, hashes, grace)
	return err
}

func (s *Service) deleteTransformBlobs(ctx context.Context) error {
	for range transformReapBatch {
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			var sha, key string
			if err := tx.QueryRow(ctx, `SELECT sha256,object_key FROM transform_object_deletes
                WHERE next_attempt_at<=now() ORDER BY next_attempt_at,sha256 LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&sha, &key); err != nil {
				return err
			}
			// A publisher cancels this queue row before it can upload. Keep
			// the row locked until the store has acknowledged the deletion.
			var referenced bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM transform_objects WHERE sha256=$1)
                OR EXISTS(SELECT FROM transform_results WHERE outputs @> jsonb_build_array(jsonb_build_object('sha256',$1::text)))`, sha).Scan(&referenced); err != nil {
				return err
			}
			var deleteErr error
			if !strings.HasPrefix(key, "transforms/objects/") {
				deleteErr = errors.New("refusing deletion outside transforms/objects/")
			} else if !referenced {
				deleteErr = s.Blob.Delete(ctx, key)
			}
			if deleteErr != nil && !errors.Is(deleteErr, blob.ErrNotFound) {
				log := s.Log
				if log == nil {
					log = slog.Default()
				}
				log.Error("transform blob deletion failed", "object_key", key, "err", deleteErr)
				_, err := tx.Exec(ctx, `UPDATE transform_object_deletes SET attempts=attempts+1,
                    next_attempt_at=clock_timestamp()+least(60,1<<least(attempts,6))*interval '1 minute'
                    WHERE sha256=$1`, sha)
				return err
			}
			_, err := tx.Exec(ctx, "DELETE FROM transform_object_deletes WHERE sha256=$1", sha)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// RunEagerTransforms visits a bounded batch. Each item's queue entry and
// newly dispatched runs commit together, including their rolling rate charge.
func (s *Service) RunEagerTransforms(ctx context.Context) error {
	// Source changes noted by the nodes triggers (0028) become queue entries
	// here, after their commit, a bounded batch per pass.
	if _, err := s.DB.Exec(ctx, `SELECT transform_eager_resolve(20000)`); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, `WITH RECURSIVE picked AS (
  DELETE FROM transform_eager_scans WHERE binding_id IN (SELECT binding_id FROM transform_eager_scans ORDER BY binding_id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING binding_id
 ), folders(binding,id,rel) AS (
  SELECT b.id,b.anchor_id,''::text FROM picked JOIN transform_bindings b ON b.id=picked.binding_id
  UNION ALL SELECT f.binding,n.id,f.rel||n.name||'/' FROM folders f JOIN nodes n ON n.parent_id=f.id WHERE n.kind='folder' AND n.trashed_at IS NULL
 ) INSERT INTO transform_eager_items SELECT b.id,f.id,now() FROM folders f JOIN transform_bindings b ON b.id=f.binding
 WHERE f.rel<>'' AND f.rel COLLATE "C" ~ b.selector_regex ORDER BY b.id,f.id ON CONFLICT(binding_id,item_id) DO UPDATE
 SET dispatched_all=false,after_key='',waiting='{}',retry_seconds=0,due_at=least(transform_eager_items.due_at,excluded.due_at)`)
	if err != nil {
		return err
	}
	// Retire a completed final batch even when workers have since gone
	// offline. Source and scan writes clear dispatched_all on new work.
	_, err = s.DB.Exec(ctx, `DELETE FROM transform_eager_items WHERE (binding_id,item_id) IN (
        SELECT e.binding_id,e.item_id FROM transform_eager_items e WHERE dispatched_all AND NOT EXISTS(
          SELECT FROM unnest(e.waiting) id LEFT JOIN transform_runs r USING(id) WHERE r.state IS DISTINCT FROM 'done')
        ORDER BY binding_id,item_id LIMIT 50 FOR UPDATE SKIP LOCKED)`)
	if err != nil {
		return err
	}
	for range 50 {
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			// Only chores share this short admission lock. Capacity and rate
			// accounting therefore see the preceding batch across replicas.
			var admitted bool
			if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended('eager-admission',4))").Scan(&admitted); err != nil {
				return err
			}
			if !admitted {
				return pgx.ErrNoRows
			}
			var binding, item uuid.UUID
			var blocked []string
			var afterKey string
			var retrySeconds int
			err := tx.QueryRow(ctx, `SELECT e.binding_id,e.item_id,backoff.kinds,e.retry_seconds,e.after_key
              FROM transform_eager_items e JOIN transform_bindings b ON b.id=e.binding_id
              LEFT JOIN transform_eager_backoff backoff ON backoff.binding_id=e.binding_id
              WHERE e.due_at<=now() AND b.state='on' AND (backoff.retry_at IS NULL OR backoff.retry_at<=now())
              AND NOT EXISTS(SELECT FROM transform_runs r WHERE r.id=ANY(e.waiting) AND
                (r.state IN ('queued','running') OR r.state IN ('failed','cancelled') AND
                 r.finished_at + greatest(5,e.retry_seconds)*interval '1 second'>now()))
              ORDER BY e.due_at,e.binding_id,e.item_id LIMIT 1 FOR NO KEY UPDATE OF b SKIP LOCKED`).Scan(&binding, &item, &blocked, &retrySeconds, &afterKey)
			if err != nil {
				return err
			}
			// Recheck the debounce after acquiring the item, since source writes
			// can push its due time forward independently of a binding update.
			var due bool
			if err := tx.QueryRow(ctx, "SELECT due_at<=now() FROM transform_eager_items WHERE binding_id=$1 AND item_id=$2 FOR UPDATE", binding, item).Scan(&due); err != nil {
				return err
			}
			if !due {
				return nil
			}
			if len(blocked) > 0 {
				room, err := eagerRoom(ctx, tx, blocked)
				if err != nil {
					return err
				}
				if room <= 0 {
					return deferEagerBinding(ctx, tx, binding, blocked, room < 0)
				}
				if _, err := tx.Exec(ctx, "DELETE FROM transform_eager_backoff WHERE binding_id=$1", binding); err != nil {
					return err
				}
			}
			var budget int
			var next time.Time
			if err := tx.QueryRow(ctx, `SELECT 500-count(*),coalesce(min(queued_at),now())+interval '1 minute' FROM transform_runs WHERE binding_id=$1 AND eager AND queued_at>now()-interval '1 minute'`, binding).Scan(&budget, &next); err != nil {
				return err
			}
			delay := func(at time.Time) error {
				_, err := tx.Exec(ctx, `UPDATE transform_eager_items SET due_at=$3 WHERE binding_id=$1 AND item_id=$2`, binding, item, at)
				return err
			}
			if budget <= 0 {
				return delay(next)
			}
			waiting, retry, err := s.buildEagerItem(ctx, tx, binding, item, min(budget, 8), afterKey)
			if err != nil {
				return err
			}
			if retry || len(waiting) > 0 {
				seconds := 5
				if retry && len(waiting) == 0 {
					seconds = min(600, max(5, 2*retrySeconds))
				}
				_, err := tx.Exec(ctx, `UPDATE transform_eager_items SET dispatched_all=$5,waiting=$3,retry_seconds=$4,due_at=now()+$4::int*interval '1 second'
                WHERE binding_id=$1 AND item_id=$2`, binding, item, waiting, seconds, !retry)
				return err
			}
			_, err = tx.Exec(ctx, "DELETE FROM transform_eager_items WHERE binding_id=$1 AND item_id=$2", binding, item)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Return the largest remaining queue allowance among the requested kinds.
// -1 means no worker has an eager slot. A legacy heartbeat counts as one slot.
func eagerRoom(ctx context.Context, tx pgx.Tx, kinds []string) (int, error) {
	var room int
	err := tx.QueryRow(ctx, `WITH capacity AS (
        SELECT k,sum(coalesce((w.eager_slots->>k)::int,1)) AS slots FROM unnest($1::text[]) k
        JOIN transform_workers w ON k=ANY(w.kinds) AND w.seen_at>=now()-interval '2 minutes' GROUP BY k)
        SELECT coalesce(max(greatest(0,4*slots-(SELECT count(*) FROM jobs j WHERE j.kind=k
        AND j.payload->>'priority'='eager' AND j.status IN ('queued','running')))) FILTER(WHERE slots>0),-1)
        FROM capacity`, kinds).Scan(&room)
	return room, err
}

func deferEagerBinding(ctx context.Context, tx pgx.Tx, binding uuid.UUID, kinds []string, outage bool) error {
	_, err := tx.Exec(ctx, `INSERT INTO transform_eager_backoff(binding_id,kinds,seconds,retry_at)
        VALUES($1,$2,5,now()+interval '5 seconds') ON CONFLICT(binding_id) DO UPDATE
        SET kinds=excluded.kinds,seconds=CASE WHEN $3 THEN least(600,transform_eager_backoff.seconds*2) ELSE 5 END,
        retry_at=now()+interval '1 second'*CASE WHEN $3 THEN least(600,transform_eager_backoff.seconds*2) ELSE 5 END`, binding, kinds, outage)
	return err
}

// Resolve queue kinds from graph dependencies before walking the item's files.
// A set producer can itself be a discovery run before downstream fan-out.
func eagerGraphKinds(g transform.Graph, reg transform.Registry) []string {
	nodes := map[string]transform.Node{}
	for _, node := range g.Nodes {
		nodes[node.ID] = node
	}
	memo := map[string]string{}
	var kindFor func(string) string
	kindFor = func(id string) string {
		if kind, ok := memo[id]; ok {
			return kind
		}
		n := nodes[id]
		provider, op, _ := reg.Operation(n.Op)
		kind := "transform.inline"
		if op.Class == "job" {
			kind = "transform.job"
		}
		if op.Class == "dedicated" {
			kind = "transform.dedicated." + provider.ID
		}
		memo[id] = kind
		for _, ref := range n.In {
			if ref.Node == "" {
				continue
			}
			upstream := kindFor(ref.Node)
			if kind == "transform.inline" || strings.HasPrefix(upstream, "transform.dedicated.") {
				kind = upstream
			}
		}
		memo[id] = kind
		return kind
	}
	kinds := map[string]bool{}
	for _, o := range g.Outputs {
		kinds[kindFor(o.From.Node)] = true
		if o.Probe != nil {
			kinds[kindFor(o.Probe.Node)] = true
		}
	}
	for _, node := range g.Nodes {
		for _, ref := range node.In {
			if _, source := g.Inputs[node.Each]; !source && ref.Node != "" && node.Each == ref.Node+"."+ref.Port {
				kinds[kindFor(ref.Node)] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(kinds))
}

func (s *Service) buildEagerItem(ctx context.Context, tx pgx.Tx, binding, itemID uuid.UUID, budget int, afterKey string) ([]uuid.UUID, bool, error) {
	rules, err := s.bindingsFor(ctx, tx, itemID)
	if err != nil {
		return nil, false, err
	}
	rules = slices.DeleteFunc(rules, func(b resolvedBinding) bool { return b.ID != binding || b.Clash || len(b.Build) == 1 })
	if len(rules) == 0 {
		return nil, false, nil
	}
	reg, err := s.registry(ctx, tx)
	if err != nil {
		return nil, false, err
	}
	kinds := eagerGraphKinds(rules[0].Graph, reg)
	room, err := eagerRoom(ctx, tx, kinds)
	if err != nil {
		return nil, false, err
	}
	if room <= 0 {
		return []uuid.UUID{}, true, deferEagerBinding(ctx, tx, binding, kinds, room < 0)
	}
	item := Node{ID: itemID}
	actor := Actor{Channel: "system"}
	src, err := s.itemSources(ctx, tx, actor, itemID, sourcePatterns(rules))
	if err != nil {
		return nil, false, err
	}
	src.unreadable, src.override = nil, nil
	var requests []dispatchRequest
	retry := false
	for _, p := range s.planBindings(actor, item, rules, src, reg) {
		if err := s.expandListing(ctx, tx, &p); err != nil {
			return nil, false, err
		}
		for _, need := range p.needs {
			requests = append(requests, dispatchRequest{binding: p.binding, plan: p.discoveryPlan(need), eager: true})
			retry = true
		}
		ix := p.plan.Index()
		for _, out := range p.plan.Outputs {
			requests = append(requests, dispatchRequest{binding: p.binding, plan: ix.ForOutputs(out), eager: true})
		}
	}
	sortDispatchRequests(requests)
	// Skip complete plans in bulk, so later batches make progress
	// without taking advisory locks for previously built outputs.
	keys := map[string]bool{}
	for _, req := range requests {
		for _, step := range req.plan.Steps {
			keys[step.Key] = true
		}
	}
	allKeys := slices.Collect(maps.Keys(keys))
	rows, err := tx.Query(ctx, "SELECT key FROM transform_results WHERE key=ANY($1)", allKeys)
	if err != nil {
		return nil, false, err
	}
	built, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, false, err
	}
	if err := recordResultBindings(ctx, tx, binding, built); err != nil {
		return nil, false, err
	}
	for _, key := range built {
		delete(keys, key)
	}
	requests = slices.CompactFunc(requests, func(a, b dispatchRequest) bool { return a.key() == b.key() })
	pending := slices.DeleteFunc(requests, func(req dispatchRequest) bool {
		return !slices.ContainsFunc(req.plan.Steps, func(step transform.PlannedStep) bool { return keys[step.Key] })
	})
	rooms := map[string]int{}
	kindOf := make(map[string]string, len(pending))
	for _, req := range pending {
		_, kind := planQueue(req.plan, reg)
		kindOf[req.key()] = kind
		if _, ok := rooms[kind]; !ok {
			rooms[kind], err = eagerRoom(ctx, tx, []string{kind})
			if err != nil {
				return nil, false, err
			}
		}
	}
	pending = slices.DeleteFunc(pending, func(req dispatchRequest) bool {
		blocked := rooms[kindOf[req.key()]] <= 0
		retry = retry || blocked
		return blocked
	})
	if len(pending) == 0 && len(rooms) > 0 {
		outage := true
		for _, room := range rooms {
			outage = outage && room < 0
		}
		return []uuid.UUID{}, true, deferEagerBinding(ctx, tx, binding, slices.Sorted(maps.Keys(rooms)), outage)
	}
	// Resume after the last batch, so an archived or failing key cannot
	// monopolize every pass. Keep each batch in advisory-lock order.
	start := slices.IndexFunc(pending, func(req dispatchRequest) bool { return req.key() > afterKey })
	if start < 0 {
		start = 0
	}
	batch := pending[start:min(len(pending), start+budget)]
	if len(batch) < len(pending) {
		retry = true
		if _, err := tx.Exec(ctx, `UPDATE transform_eager_items SET after_key=$3 WHERE binding_id=$1 AND item_id=$2`, binding, itemID, batch[len(batch)-1].key()); err != nil {
			return nil, false, err
		}
	}
	waiting := []uuid.UUID{}
	for _, req := range batch {
		kind := kindOf[req.key()]
		if rooms[kind] == 0 {
			retry = true
			continue
		}
		run, err := s.dispatchTx(ctx, tx, actor, itemID, req)
		var failed *ErrBuildFailed
		if errors.Is(err, ErrBusy) || errors.As(err, &failed) {
			retry = true
			continue
		}
		if errors.Is(err, ErrArchived) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if run.started {
			rooms[kind]--
		}
		if run.id != uuid.Nil {
			waiting = append(waiting, run.id)
		}
	}
	return waiting, retry, nil
}

// EagerTransformsPending reports whether the eager chore has anything to
// look at: noted source changes, binding scans or queued items. Without
// any, the chore sleeps until NOTIFY drive_transform_eager.
func (s *Service) EagerTransformsPending(ctx context.Context) (bool, error) {
	var pending bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT FROM transform_eager_changes) OR EXISTS(SELECT FROM transform_eager_scans)
		OR EXISTS(SELECT FROM transform_eager_items)`).Scan(&pending)
	return pending, err
}
