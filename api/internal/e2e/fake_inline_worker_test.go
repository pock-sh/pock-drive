package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Decode the wire format independently of the API planner. In particular,
// Go names like ProviderID do not decode into provider_id.
type inlineInput struct {
	Port      string
	Name      string
	VersionID string `json:"version_id"`
	Rel       string
	StepKey   string `json:"step_key"`
	Output    string
}
type inlineStep struct {
	ProbePort  string `json:"probe_port"`
	ID         string
	NodeID     string `json:"node_id"`
	Op         string
	ProviderID string `json:"provider_id"`
	Digest     string
	Key        string
	Element    string
	Settings   map[string]any
	Inputs     []inlineInput
}
type inlinePlan struct {
	Key     string
	Steps   []inlineStep
	Outputs []struct {
		Path    string
		StepKey string `json:"step_key"`
		Output  string
		Open    bool
	}
}

func fakeInlineWorker(e *env, before func(context.Context, inlineStep) error) {
	fakeTransformWorker(e, before, "")
}

// The ordinary fake has a reserved inline pool and two job slots. A
// dedicated instance claims only its configured provider's queue.
func fakeTransformWorker(e *env, before func(context.Context, inlineStep) error, dedicated string) {
	ctx, cancel := context.WithCancel(e.ctx)
	conn, err := e.pool.PG().Acquire(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "LISTEN drive_transform"); err != nil {
		conn.Release()
		e.t.Fatal(err)
	}
	kinds := []string{"transform.inline", "transform.job"}
	if dedicated != "" {
		kinds = []string{"transform.dedicated." + dedicated}
	}
	worker := "fake" + dedicated
	e.exec(`INSERT INTO transform_workers(id,kinds,providers) VALUES($1,$2,'{"test":"test-digest-1"}') ON CONFLICT(id) DO UPDATE SET started_at=now(),seen_at=now(),kinds=excluded.kinds`, worker, kinds)
	var wg sync.WaitGroup
	var wakes []chan struct{}
	for _, kind := range kinds {
		for slot := range 2 {
			wake := make(chan struct{}, 1)
			wakes = append(wakes, wake)
			wg.Go(func() {
				for ctx.Err() == nil {
					done, err := fakeClaim(ctx, e, kind, worker, slot, before)
					if err != nil {
						if ctx.Err() == nil {
							e.t.Error(err)
						}
						return
					}
					if done {
						continue
					}
					select {
					case <-ctx.Done():
						return
					case <-wake:
					case <-time.After(250 * time.Millisecond):
					}
				}
			})
		}
	}
	wg.Go(func() {
		defer conn.Release()
		for ctx.Err() == nil {
			_, err := conn.Conn().WaitForNotification(ctx)
			if err != nil {
				return
			}
			for _, wake := range wakes {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}
	})
	wg.Go(func() {
		nextHeartbeat := time.Now().Add(30 * time.Second)
		for ctx.Err() == nil {
			err := fakeReap(ctx, e, kinds)
			if err != nil {
				if ctx.Err() == nil {
					e.t.Error(err)
				}
				return
			}
			if !time.Now().Before(nextHeartbeat) {
				if _, err := e.pool.Exec(ctx, "UPDATE transform_workers SET seen_at=now() WHERE id=$1", worker); err != nil {
					return
				}
				if _, err := e.pool.Exec(ctx, "UPDATE transform_providers SET seen_at=now() WHERE id='test'"); err != nil {
					return
				}
				nextHeartbeat = time.Now().Add(30 * time.Second)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	})
	e.t.Cleanup(func() { cancel(); wg.Wait(); e.exec("DELETE FROM transform_workers WHERE id=$1", worker) })
}

func fakeReap(ctx context.Context, e *env, kinds []string) error {
	return pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT j.id,r.id::text,j.attempts>=j.max_attempts,r.plan FROM jobs j JOIN transform_runs r ON r.id::text=j.payload->>'run_id'
   WHERE j.kind=ANY($1) AND ((j.status='running' AND j.locked_at<now()-CASE WHEN j.kind='transform.inline' THEN interval '120 seconds' ELSE interval '30 minutes' END) OR (j.status='queued' AND j.attempts>=j.max_attempts)) ORDER BY j.id FOR UPDATE OF j,r SKIP LOCKED`, kinds)
		if err != nil {
			return err
		}
		type lost struct {
			job       int64
			run       string
			exhausted bool
			plan      inlinePlan
		}
		jobs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (lost, error) {
			var j lost
			err := row.Scan(&j.job, &j.run, &j.exhausted, &j.plan)
			return j, err
		})
		if err != nil {
			return err
		}
		for _, j := range jobs {
			state, channel := "queued", "drive_transform"
			if j.exhausted {
				state, channel = "failed", "drive_transform_done"
				var id string
				err := tx.QueryRow(ctx, `SELECT s->>'id' FROM transform_runs r CROSS JOIN jsonb_array_elements(r.plan->'steps') WITH ORDINALITY p(s,ord)
     LEFT JOIN transform_step_runs sr ON sr.run_id=r.id AND sr.step_id=s->>'id' WHERE r.id=$1 AND coalesce(sr.state,'queued')<>'done' ORDER BY (sr.state='running') DESC NULLS LAST,ord LIMIT 1`, j.run).Scan(&id)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				for _, step := range j.plan.Steps {
					if step.ID == id {
						if err := fakeStepFailure(ctx, tx, j.run, step, "worker lost", true); err != nil {
							return err
						}
						break
					}
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE jobs SET status=$2,locked_by=NULL,locked_at=NULL,last_error='worker lost',run_after=now(),finished_at=CASE WHEN $2='failed' THEN now() END WHERE id=$1`, j.job, state); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE transform_runs SET state=$2,worker=NULL,error=CASE WHEN $2='failed' THEN 'worker lost' END,finished_at=CASE WHEN $2='failed' THEN now() END WHERE id=$1`, j.run, state); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "SELECT pg_notify($1,$2)", channel, j.run); err != nil {
				return err
			}
		}
		return nil
	})
}

type fakeLease struct {
	job              int64
	attempt          int
	token, run, kind string
}

func (l fakeLease) lock(ctx context.Context, tx pgx.Tx) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT true FROM jobs WHERE id=$1 AND kind=$2 AND locked_by=$3 AND status='running' AND attempts=$4 FOR UPDATE`, l.job, l.kind, l.token, l.attempt).Scan(&ok); err != nil {
		return err
	}
	return tx.QueryRow(ctx, `SELECT true FROM transform_runs WHERE id=$1 AND state='running' FOR UPDATE`, l.run).Scan(&ok)
}

func fakeClaim(ctx context.Context, e *env, kind, worker string, slot int, before func(context.Context, inlineStep) error) (bool, error) {
	var raw []byte
	lease := fakeLease{kind: kind, token: uuid.NewString()}
	budget := 20
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE jobs SET status='running',locked_by=$3,locked_at=now(),attempts=attempts+1 WHERE id=(
   SELECT id FROM jobs WHERE kind=$1 AND status='queued' AND attempts<max_attempts AND run_after<=now() AND ($2 OR coalesce(payload->>'priority','read')<>'eager') ORDER BY (coalesce(payload->>'priority','read')='eager'),id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id,payload->>'run_id',attempts`, kind, slot != 0 || kind == "transform.inline", lease.token).Scan(&lease.job, &lease.run, &lease.attempt)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `UPDATE transform_runs SET state='running',started_at=coalesce(started_at,now()),worker=$2 WHERE id=$1 AND state='queued' RETURNING plan`, lease.run, worker).Scan(&raw); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT coalesce(min(coalesce((manifest->>'inline_budget_seconds')::int,20)),20) FROM transform_providers WHERE id IN (SELECT step->>'provider_id' FROM jsonb_array_elements($1::jsonb->'steps') step)`, raw).Scan(&budget)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	attempt, stop := context.WithCancel(ctx)
	renewed := make(chan struct{})
	go func() {
		defer close(renewed)
		interval := 10 * time.Minute
		if kind == "transform.inline" {
			interval = 40 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-attempt.Done():
				return
			case <-ticker.C:
				tag, err := e.pool.Exec(attempt, `UPDATE jobs SET locked_at=now() WHERE id=$1 AND kind=$2 AND locked_by=$3 AND attempts=$4 AND status='running'`, lease.job, kind, lease.token, lease.attempt)
				if err == nil && tag.RowsAffected() == 0 {
					stop()
					return
				}
			}
		}
	}()
	err = fakeExecute(attempt, e, lease, raw, time.Duration(budget)*time.Second, before)
	stop()
	<-renewed
	if ctx.Err() != nil {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pgx.BeginFunc(c, e.pool, func(tx pgx.Tx) error { return lease.requeue(c, tx, kind) })
	}
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return true, err
}

func (l fakeLease) requeue(ctx context.Context, tx pgx.Tx, kind string) error {
	if err := l.lock(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE jobs SET kind=$2,status='queued',run_after=now(),locked_by=NULL,locked_at=NULL,attempts=attempts-1 WHERE id=$1`, l.job, kind); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE transform_runs SET state='queued',worker=NULL,class=CASE WHEN $2 THEN 'job' ELSE class END,handed_off_at=CASE WHEN $2 THEN now() ELSE handed_off_at END WHERE id=$1`, l.run, l.kind != kind); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE transform_step_runs SET state='queued' WHERE run_id=$1 AND state='running'`, l.run); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "SELECT pg_notify('drive_transform',$1),pg_notify('drive_transform_progress',$1)", l.run)
	return err
}

func fakeExecute(ctx context.Context, e *env, lease fakeLease, raw []byte, budget time.Duration, before func(context.Context, inlineStep) error) error {
	var err error
	id := lease.run
	started := time.Now()
	var plan inlinePlan
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&plan); err != nil {
		return err
	}
	if plan.Key == "" || len(plan.Steps) == 0 || len(plan.Outputs) == 0 || plan.Outputs[0].StepKey == "" {
		return fmt.Errorf("incomplete inline plan %s", raw)
	}
	state := "done"
	var failure *string
	var failedStep inlineStep
	rememberFailure := true
	for i, s := range plan.Steps {
		if i > 0 && lease.kind == "transform.inline" && time.Since(started) >= budget {
			return pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error { return lease.requeue(ctx, tx, "transform.job") })
		}
		var cached bool
		if err = e.pool.QueryRow(ctx, "SELECT EXISTS(SELECT FROM transform_results WHERE key=$1)", s.Key).Scan(&cached); err != nil {
			return err
		}
		if !cached && (s.ProviderID != "test" || s.Digest != "test-digest-1") {
			rememberFailure = false
			message := "provider digest changed"
			if s.ProviderID != "test" {
				message = "provider unavailable"
			}
			state, failure, failedStep = "failed", &message, s
			break
		}
		stepState := "running"
		if cached {
			stepState = "done"
		}
		err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			if err := lease.lock(ctx, tx); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO transform_step_runs(run_id,step_id,key,provider_id,digest,state,cache_hit,started_at,finished_at,percent)
 VALUES ($1,$2,$3,$4,$5,$6,$7,now(),CASE WHEN $7 THEN now() END,CASE WHEN $8 THEN 42 END)
 ON CONFLICT(run_id,step_id) DO UPDATE SET state=excluded.state,finished_at=excluded.finished_at,error=NULL,percent=greatest(transform_step_runs.percent,excluded.percent)
 WHERE transform_step_runs.state<>'done'`, id, s.ID, s.Key, s.ProviderID, s.Digest, stepState, cached, !cached && (s.Op == "test.upper" || s.Op == "test.extract"))
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "SELECT pg_notify('drive_transform_progress',$1)", id)
			return err
		})
		if err != nil {
			return err
		}
		if cached {
			continue
		}
		stepCtx, cancel := context.WithTimeout(ctx, 30*time.Second) // seedTestProvider manifest
		if before != nil {
			err = before(stepCtx, s)
		}
		if err == nil {
			err = fakeInlineStep(stepCtx, e, lease, s)
		}
		cancel()
		if err != nil {
			chars := []rune(err.Error())
			msg := string(chars[max(0, len(chars)-2000):])
			state = "failed"
			failure = &msg
			failedStep = s
			break
		}
	}
	err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if err := lease.lock(ctx, tx); err != nil {
			return err
		}
		if failure != nil {
			if err := fakeStepFailure(ctx, tx, id, failedStep, *failure, rememberFailure); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE transform_runs SET state=$2,error=$3,finished_at=now() WHERE id=$1", id, state, failure); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE jobs SET status=$2,last_error=$3,finished_at=now(),locked_by=NULL,locked_at=NULL WHERE id=$1", lease.job, state, failure); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "SELECT pg_notify('drive_transform_done',$1)", id)
		return err
	})
	return err
}

func fakeStepFailure(ctx context.Context, tx pgx.Tx, id string, failedStep inlineStep, message string, rememberFailure bool) error {

	if _, err := tx.Exec(ctx, `INSERT INTO transform_step_runs(run_id,step_id,key,provider_id,digest,state,error,finished_at)
    VALUES($1,$2,$3,$4,$5,'failed',$6,now()) ON CONFLICT(run_id,step_id) DO UPDATE
    SET state='failed',error=excluded.error,finished_at=excluded.finished_at`, id, failedStep.ID, failedStep.Key, failedStep.ProviderID, failedStep.Digest, message); err != nil {
		return err
	}
	if rememberFailure {
		if _, err := tx.Exec(ctx, `INSERT INTO transform_failures(key,step_id,error,retry_after) VALUES ($1,$2,$3,now()+interval '1 minute')
    ON CONFLICT(key) DO UPDATE SET step_id=excluded.step_id,error=excluded.error,failed_at=now(),
    retry_after=now()+least(interval '1 hour',2*(transform_failures.retry_after-transform_failures.failed_at))`, failedStep.Key, failedStep.ID, message); err != nil {
			return err
		}
	}
	return nil
}

func fakeInlineStep(ctx context.Context, e *env, lease fakeLease, s inlineStep) error {
	id := lease.run
	if s.NodeID == "" || s.Settings == nil || len(s.Inputs) != 1 {
		return errors.New("invalid test operation")
	}
	in := s.Inputs[0]
	var key string
	staged := in.Rel
	var err error
	if in.VersionID != "" && in.Rel != "" && in.StepKey == "" && in.Output == "" && in.Name == path.Base(in.Rel) {
		err = e.pool.QueryRow(ctx, "SELECT object_key FROM versions WHERE id=$1", in.VersionID).Scan(&key)
	} else if in.VersionID == "" && in.Rel == "" && in.StepKey != "" && in.Output != "" {
		staged = filepath.Join("_in", in.Port, in.Name)
		err = e.pool.QueryRow(ctx, `SELECT o.object_key FROM transform_results r CROSS JOIN LATERAL jsonb_array_elements(r.outputs) j JOIN transform_objects o ON o.sha256=j->>'sha256' WHERE r.key=$1 AND j->>'name'=$2`, in.StepKey, in.Output).Scan(&key)
	} else {
		return errors.New("invalid wire input")
	}
	if err != nil {
		return err
	}
	r, err := e.svc.Blob.Open(ctx, key)
	if err != nil {
		return err
	}
	defer r.Close()
	if !filepath.IsLocal(staged) {
		return errors.New("invalid staging path")
	}
	dir, err := os.MkdirTemp("", "drive-test-step-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, staged)
	if err := os.MkdirAll(filepath.Dir(input), 0700); err != nil {
		return err
	}
	file, err := os.Create(input)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, r)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	n := len(data)
	name, mime := "out", "text/plain"
	// Further files of a set port, as a material export writes them.
	var more []map[string]any
	switch s.Op {
	case "test.extract":
		name = "files/member.txt"
	case "test.material_files":
		name, mime = "list", "application/json"
		data = []byte(`["base_color.jpg","glossiness.png","revit-material.json"]`)
		if s.Settings["target"] == "preview" {
			data = []byte(`["preview-material.json","preview.jpg","swatch.jpg"]`)
		}
	case "test.material_export":
		name, mime = "files/base_color.jpg", "image/jpeg"
		data = fmt.Appendf(nil, "base %v", s.Settings["max_px"])
		extras := []struct{ name, mime, data string }{
			{"files/glossiness.png", "image/png", "gloss"}, {"files/revit-material.json", "application/json", "{}"}}
		if s.Settings["target"] == "preview" {
			name, data = "files/preview.jpg", []byte("preview")
			extras = []struct{ name, mime, data string }{
				{"files/swatch.jpg", "image/jpeg", fmt.Sprintf("swatch %v", s.Settings["max_px"])},
				{"files/preview-material.json", "application/json", `{"target":"preview"}`}}
		}
		for _, extra := range extras {
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(extra.data)))
			if err := fakeUpload(ctx, e, hash, "transforms/objects/"+hash[:2]+"/"+hash[2:4]+"/"+hash, extra.mime, []byte(extra.data)); err != nil {
				return err
			}
			more = append(more, map[string]any{"name": extra.name, "size": len(extra.data), "sha256": hash, "mime": extra.mime})
		}
	case "test.names":
		name, mime = "list", "application/json"
		if string(data) == "invalid probe" {
			data = []byte(`["../invalid"]`)
		} else {
			data = []byte(`["member.txt"]`)
		}
	case "test.copy":
		if detected := http.DetectContentType(data); strings.HasPrefix(detected, "image/") {
			mime = detected
		}
	case "test.upper":
		data = bytes.ToUpper(data)
	default:
		return fmt.Errorf("unknown operation %s", s.Op)
	}
	if suffix, ok := s.Settings["suffix"].(string); ok {
		data = append(data, suffix...)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	key = "transforms/objects/" + hash[:2] + "/" + hash[2:4] + "/" + hash
	if err := fakeUpload(ctx, e, hash, key, mime, data); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if err := lease.lock(ctx, tx); err != nil {
			return err
		}
		outputs := append([]map[string]any{{"name": name, "size": len(data), "sha256": hash, "mime": mime}}, more...)
		names := map[string]any{}
		if s.ProbePort == name {
			var list []string
			if err := json.Unmarshal(data, &list); err == nil && len(list) <= 10000 {
				names[name] = list
			} else {
				names[name] = nil
			}
		}
		if _, err := tx.Exec(ctx, "INSERT INTO transform_results(key,provider_id,digest,outputs,probe_names) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING", s.Key, s.ProviderID, s.Digest, outputs, names); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM transform_failures WHERE key=$1", s.Key); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE transform_step_runs SET state='done',percent=CASE WHEN percent IS NOT NULL THEN 100 END,finished_at=now(),bytes_in=$3,bytes_out=$4 WHERE run_id=$1 AND step_id=$2", id, s.ID, n, len(data))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "SELECT pg_notify('drive_transform_progress',$1)", id)
		return err
	})
}

func fakeUpload(ctx context.Context, e *env, hash, key, mime string, data []byte) error {
	for ctx.Err() == nil {
		if _, err := e.pool.Exec(ctx, `INSERT INTO transform_object_deletes(sha256,object_key,next_attempt_at) SELECT $1,$2,now()+interval '1 hour'
   WHERE NOT EXISTS(SELECT FROM transform_objects WHERE sha256=$1) ON CONFLICT DO NOTHING`, hash, key); err != nil {
			return err
		}
		err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,2))", hash); err != nil {
				return err
			}
			var exists bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM transform_objects WHERE sha256=$1)", hash).Scan(&exists); err != nil || exists {
				return err
			}
			if err := tx.QueryRow(ctx, "SELECT true FROM transform_object_deletes WHERE sha256=$1 FOR UPDATE", hash).Scan(&exists); err != nil {
				return err
			}
			if err := e.svc.Blob.PutSmall(ctx, key, mime, data); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO transform_objects(sha256,object_key,size,mime) VALUES($1,$2,$3,$4)", hash, key, len(data), mime)
			return err
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return ctx.Err()
}

func waitInlineStep(ctx context.Context, release <-chan struct{}) error {
	select {
	case <-release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Second):
		return errors.New("test step timed out")
	}
}
