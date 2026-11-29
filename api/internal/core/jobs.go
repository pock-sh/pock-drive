package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The API runs the jobs that need its own logic (webhook delivery); the
// Python worker runs extract and embed. Both share the jobs table and claim
// by kind with SKIP LOCKED, so either side can run several replicas.

type JobRunner struct {
	S        *Service
	Webhooks WebhookPolicy
	Worker   string
	OnJob    func(kind, outcome string)
	// IdlePoll is how long an idle transform chore sleeps between checks
	// (default idleChorePoll).
	IdlePoll time.Duration

	// archiveSkip counts ticks since ArchiveDue last ran; archiveFull says
	// its last run wrote a full batch (more is waiting, so run every tick).
	nextTransformReap time.Time
	archiveSkip       int
	archiveFull       bool
}

const (
	staleAfter     = 15 * time.Minute
	deliveryWindow = 24 * time.Hour
)

var apiJobKinds = []string{"webhook.deliver"}

// Run processes jobs and periodic chores until ctx ends. Wakeups come from
// LISTEN drive_jobs/drive_events, with a poll as the safety net.
func (r *JobRunner) Run(ctx context.Context) {
	if r.Worker == "" {
		host, _ := os.Hostname()
		r.Worker = fmt.Sprintf("api-%s-%d", host, os.Getpid())
	}
	wake := make(chan struct{}, 1)
	eagerWake := make(chan struct{}, 1)
	freezeWake := make(chan struct{}, 1)
	if ctx.Err() != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.listen(ctx, map[string]chan<- struct{}{
			"drive_jobs": wake, "drive_events": wake,
			EagerChannel: eagerWake, FreezeChannel: freezeWake,
		})
	}()
	defer func() { <-done }()
	chores := time.NewTicker(time.Minute)
	defer chores.Stop()
	poll := time.NewTicker(5 * time.Second)
	defer poll.Stop()
	// Eager builds and freezes run apart from each other and from this loop:
	// neither delays the other. With nothing to do they cost one query per
	// idleChorePoll per replica, woken early by their NOTIFY channels.
	eagerDone := make(chan struct{})
	go func() {
		defer close(eagerDone)
		r.transformChore(ctx, "eager transforms", eagerWake, r.S.EagerTransformsPending, r.S.RunEagerTransforms)
	}()
	defer func() { <-eagerDone }()
	freezeDone := make(chan struct{})
	go func() {
		defer close(freezeDone)
		r.transformChore(ctx, "transform freezes", freezeWake, r.S.FreezesPending, r.S.RunFreezes)
	}()
	defer func() { <-freezeDone }()
	r.chores(ctx)
	for ctx.Err() == nil {
		r.drain(ctx)
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-poll.C:
		case <-chores.C:
			r.chores(ctx)
		}
	}
}

// Transform chores sleep this long between checks while they have nothing
// to do (no eager bindings' changes, scans or items; no building freeze).
// Their NOTIFY wakes them sooner; this is the safety net for a missed one.
const idleChorePoll = 30 * time.Second

// Busy transform chores run once a second, as before.
const busyChorePoll = time.Second

// EagerChannel and FreezeChannel are notified (0028) when eager work or a
// freeze appears.
const (
	EagerChannel  = "drive_transform_eager"
	FreezeChannel = "drive_transform_freeze"
)

// transformChore runs run once a second while pending reports work, and
// otherwise waits for a wake or idleChorePoll.
func (r *JobRunner) transformChore(ctx context.Context, name string, wake <-chan struct{},
	pending func(context.Context) (bool, error), run func(context.Context) error) {
	for ctx.Err() == nil {
		busy, err := pending(ctx)
		if err != nil {
			if ctx.Err() == nil {
				r.S.Log.Error(name, "err", err)
			}
			sleep(ctx, 5*time.Second)
			continue
		}
		if busy {
			if err := run(ctx); err != nil && ctx.Err() == nil {
				r.S.Log.Error(name, "err", err)
			}
			sleep(ctx, busyChorePoll)
			continue
		}
		idle := r.IdlePoll
		if idle <= 0 {
			idle = idleChorePoll
		}
		t := time.NewTimer(idle)
		select {
		case <-ctx.Done():
		case <-wake:
		case <-t.C:
		}
		t.Stop()
	}
}

func (r *JobRunner) listen(ctx context.Context, wake map[string]chan<- struct{}) {
	names := make([]string, 0, len(wake))
	for name := range wake {
		names = append(names, name)
	}
	sort.Strings(names)
	for ctx.Err() == nil {
		notifs, cancel, err := r.S.DB.Listen(ctx, names...)
		if err != nil {
			sleep(ctx, 2*time.Second)
			continue
		}
		for _, ch := range wake {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
		for {
			select {
			case <-ctx.Done():
				cancel()
				return
			case n, ok := <-notifs:
				if !ok {
					goto reconnect
				}
				if ch, ok := wake[n.Channel]; ok {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
			}
		}
	reconnect:
		cancel()
		if ctx.Err() == nil {
			r.S.Log.Warn("job listener reconnecting")
			sleep(ctx, time.Second)
		}
	}
}

func (r *JobRunner) chores(ctx context.Context) {
	if !time.Now().Before(r.nextTransformReap) {
		r.nextTransformReap = time.Now().Add(10 * time.Minute)
		if err := r.S.ReapTransformRuns(ctx); err != nil {
			r.S.Log.Error("reap transform runs", "err", err)
		}
	}
	if n, err := r.S.ReapStaleJobs(ctx); err != nil {
		r.S.Log.Error("reap stale jobs", "err", err)
	} else if n > 0 {
		r.S.Log.Warn("requeued stale jobs", "count", n)
	}
	if n, err := r.S.ReapUploads(ctx); err != nil {
		r.S.Log.Error("reap uploads", "err", err)
	} else if n > 0 {
		r.S.Log.Info("aborted abandoned uploads", "count", n)
	}
	if n, err := r.S.ReapCopies(ctx); err != nil && ctx.Err() == nil {
		r.S.Log.Error("reap copies", "err", err)
	} else if n > 0 {
		r.S.Log.Info("deleted objects of unfinished copies", "count", n)
	}
	if r.S.Databases != nil {
		if _, err := r.S.ReapDatabases(ctx, r.S.DatabaseOpLogRetention); err != nil && ctx.Err() == nil {
			r.S.Log.Error("reap databases monitor rows", "err", err)
		}
	}
	if r.S.AutomationOn() {
		if err := r.S.scriptAutomationChores(ctx); err != nil && ctx.Err() == nil {
			r.S.Log.Error("script automation chores", "err", err)
		}
	}
	if n, err := r.S.ReapScriptRuns(ctx); err != nil && ctx.Err() == nil {
		r.S.Log.Error("reap script runs", "err", err)
	} else if n > 0 {
		r.S.Log.Info("deleted old script runs", "count", n)
	}
	if n, err := r.S.ReapWriteBacks(ctx); err != nil && ctx.Err() == nil {
		r.S.Log.Error("reap write-backs", "err", err)
	} else if n > 0 {
		r.S.Log.Info("deleted write-back bytes", "count", n)
	}
	if n, err := r.S.DetectIncidents(ctx); err != nil {
		r.S.Log.Error("detect incidents", "err", err)
	} else if n > 0 {
		r.S.Log.Warn("incidents opened or grown", "count", n)
	}
	if n, err := r.S.ExpireGrants(ctx); err != nil {
		r.S.Log.Error("expire grants", "err", err)
	} else if n > 0 {
		r.S.Log.Info("expired grants", "count", n)
	}
	r.notifyChores(ctx) // notify_consume.go
	if n, err := r.S.PrunePurgedGrants(ctx); err != nil {
		r.S.Log.Error("prune purged grants", "err", err)
	} else if n > 0 {
		r.S.Log.Info("pruned purged grants past the changes feed's retention", "count", n)
	}
	if n, err := r.S.PurgeOldTrash(ctx); err != nil {
		r.S.Log.Error("purge old trash", "err", err)
	} else if n > 0 {
		r.S.Log.Info("purged old trash", "count", n)
	}
	// The archive chores call storage; each gets its own deadline so a hung
	// call cannot hold up the other chores on this loop for long. What a run
	// did not reach it picks up next time.
	sctx, cancel := context.WithTimeout(ctx, archiveChoreTimeout)
	if n, err := r.S.SyncTiers(sctx); err != nil && ctx.Err() == nil {
		r.S.Log.Error("sync archive tiers", "err", err)
	} else if n > 0 {
		r.S.Log.Info("synced archive tiers", "count", n)
	}
	cancel()
	sctx, cancel = context.WithTimeout(ctx, archiveChoreTimeout)
	if n, err := r.S.AdvanceRestores(sctx); err != nil && ctx.Err() == nil {
		r.S.Log.Error("advance archive restores", "err", err)
	} else if n > 0 {
		r.S.Log.Info("advanced archive restores", "count", n)
	}
	cancel()
	// The policy chore walks every folder, so while nothing is waiting it runs
	// every 10th tick; a full batch means more is due and it runs every tick.
	if r.archiveFull || r.archiveSkip >= 9 {
		r.archiveSkip = 0
		n, err := r.S.ArchiveDue(ctx)
		r.archiveFull = n >= archiveBatch
		if err != nil {
			if ctx.Err() == nil {
				r.S.Log.Error("archive due files", "err", err)
			}
		} else if n > 0 {
			r.S.Log.Info("marked files for archive", "count", n)
		}
	} else {
		r.archiveSkip++
	}
}

func (r *JobRunner) drain(ctx context.Context) {
	r.processNotifications(ctx) // notify_consume.go: first, it never waits
	// Near-duplicate vectors follow the worker's file.indexed events.
	if _, _, err := r.S.IndexSimilar(ctx, 5*time.Second); err != nil && ctx.Err() == nil {
		r.S.Log.Error("index similar files", "err", err)
	}
	for ctx.Err() == nil {
		if _, err := r.S.DispatchWebhooks(ctx); err != nil {
			r.S.Log.Error("dispatch webhooks", "err", err)
			break
		}
		job, err := r.S.claimJob(ctx, r.Worker, apiJobKinds)
		if err != nil {
			r.S.Log.Error("claim job", "err", err)
			return
		}
		if job == nil {
			return
		}
		r.run(ctx, job)
	}
}

type job struct {
	ID          int64
	Kind        string
	Payload     json.RawMessage
	Attempts    int
	MaxAttempts int
	CreatedAt   time.Time
}

func (s *Service) claimJob(ctx context.Context, worker string, kinds []string) (*job, error) {
	var j job
	err := s.DB.QueryRow(ctx, `UPDATE jobs SET status = 'running', locked_by = $1, locked_at = now(), attempts = attempts + 1
		WHERE id = (SELECT id FROM jobs WHERE status = 'queued' AND kind = ANY($2) AND run_after <= now()
		            ORDER BY run_after, id FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id, kind, payload, attempts, max_attempts, created_at`, worker, kinds).
		Scan(&j.ID, &j.Kind, &j.Payload, &j.Attempts, &j.MaxAttempts, &j.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return &j, err
}

func (r *JobRunner) run(ctx context.Context, j *job) {
	jctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var err error
	giveUp := j.Attempts >= j.MaxAttempts
	switch j.Kind {
	case "webhook.deliver":
		var p struct {
			DeliveryID uuid.UUID `json:"delivery_id"`
		}
		if err = json.Unmarshal(j.Payload, &p); err == nil {
			err = r.S.DeliverWebhook(jctx, r.Webhooks, p.DeliveryID)
			// Webhooks keep retrying for a day, not a fixed count.
			giveUp = time.Since(j.CreatedAt) > deliveryWindow
			if err != nil && giveUp {
				r.S.MarkDeliveryFailed(ctx, p.DeliveryID)
			}
		}
	default:
		err, giveUp = fmt.Errorf("unknown job kind %q", j.Kind), true
	}
	outcome := "done"
	switch {
	case err == nil:
		_, err = r.S.DB.Exec(ctx, `UPDATE jobs SET status = 'done', finished_at = now(), locked_by = NULL, last_error = NULL WHERE id = $1`, j.ID)
	case giveUp:
		outcome = "failed"
		_, err = r.S.DB.Exec(ctx, `UPDATE jobs SET status = 'failed', finished_at = now(), locked_by = NULL, last_error = $2 WHERE id = $1`, j.ID, err.Error())
	default:
		outcome = "retry"
		_, err = r.S.DB.Exec(ctx, `UPDATE jobs SET status = 'queued', locked_by = NULL, last_error = $2, run_after = now() + make_interval(secs => $3) WHERE id = $1`,
			j.ID, err.Error(), backoff(j.Attempts).Seconds())
	}
	if err != nil {
		r.S.Log.Error("finish job", "id", j.ID, "err", err)
	}
	if r.OnJob != nil {
		r.OnJob(j.Kind, outcome)
	}
}

// backoff: 10s, 20s, 40s … capped at 30 minutes.
func backoff(attempt int) time.Duration {
	d := 10 * time.Second
	for i := 1; i < attempt && d < 30*time.Minute; i++ {
		d *= 2
	}
	return min(d, 30*time.Minute)
}

// ReapStaleJobs requeues jobs whose worker died mid-run.
func (s *Service) ReapStaleJobs(ctx context.Context) (int64, error) {
	// Only the API's own kinds: the Python worker reaps extract/embed itself.
	tag, err := s.DB.Exec(ctx, `UPDATE jobs SET status = 'queued',
		locked_by = NULL, last_error = coalesce(last_error, 'worker stopped responding'), run_after = now()
		WHERE status = 'running' AND kind = ANY($2) AND locked_at < now() - make_interval(secs => $1)`, staleAfter.Seconds(), apiJobKinds)
	return tag.RowsAffected(), err
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
