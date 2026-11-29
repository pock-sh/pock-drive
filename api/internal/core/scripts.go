package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// Scripts is the scripting feature (docs/scripts.md): Lua scripts from an
// uploaded repository release, approved by an admin version by version,
// bound to folders, run on a click by the people their gate admits. Every
// script runs in its own sandboxed worker process (internal/scriptexec)
// and acts on the drive only through host calls, each checked here against
// the rights an admin approved and the folder the script is bound to.
// Service.Scripts is nil when DRIVE_SCRIPTS is off: every scripts route
// then answers 404.
type Scripts struct {
	// Parts: hooks, schedules and calls, each switched on or not
	// (scripts_parts.go).
	Parts  ScriptParts
	Runner *scriptexec.Runner
	Limits scriptexec.Limits
	// slots bounds the runs in flight on this replica (overview R24: two,
	// separate from the databases' slots).
	slots chan struct{}
	// QueueWait is how long a click waits for a slot before it is refused
	// (takeSlot). 0: 2 seconds.
	QueueWait time.Duration
	mu        sync.Mutex
	live      map[uuid.UUID]liveRun // run id → its cancel
	// Automation: hooks and schedules (spec §6.5; workstream F2).
	Automation AutomationConfig
	// RunRetention and RunsPerBinding bound the finished runs kept
	// (ReapScriptRuns): older ones, and past the newest RunsPerBinding of
	// a binding, are deleted. 0: 30 days, 1000.
	RunRetention   time.Duration
	RunsPerBinding int
	// RunsPerMinute: run requests one person may make a minute, over every
	// way in (HTTP, MCP; review B: the limiter is RunScriptAction's own).
	// 0: 120.
	RunsPerMinute int
	asked         map[uuid.UUID]int // run requests this minute, per person (mu)
	askedSince    time.Time
}

// allowRun counts one run request by a person against RunsPerMinute.
func (sc *Scripts) allowRun(id uuid.UUID) bool {
	limit := sc.RunsPerMinute
	if limit <= 0 {
		limit = 120
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.asked == nil || time.Since(sc.askedSince) > time.Minute {
		sc.asked, sc.askedSince = map[uuid.UUID]int{}, time.Now()
	}
	sc.asked[id]++
	return sc.asked[id] <= limit
}

// ResetRunLimits forgets the run requests counted this minute: for the
// two-worlds harness, which puts the drive back to the same state before
// each world (each person's count is drive state like any other).
func (sc *Scripts) ResetRunLimits() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.asked = nil
}

type liveRun struct {
	script uuid.UUID
	cancel context.CancelFunc
}

// ScriptsConfig configures NewScripts.
type ScriptsConfig struct {
	Runner         *scriptexec.Runner
	Limits         scriptexec.Limits
	Slots          int
	QueueWait      time.Duration
	RunRetention   time.Duration
	RunsPerBinding int
	Automation     AutomationConfig // scripting v2 (scripts_automation.go)
	Parts          ScriptParts      // the release switches (scripts_parts.go)
}

// errScriptsBusy is the one answer when no slot frees within QueueWait:
// the same words, and the same Retry-After, whatever is running (R4).
var errScriptsBusy = &RunRetry{Reason: errf(ErrRateLimited, "the drive is running as many actions as it can; try again in a moment"), Seconds: 5}

// takeSlot takes a run slot, waiting up to QueueWait for one (R4: fifth
// review L). A run that stays busy only when its clicker can see something
// can't make another person's click fail by itself: with two slots it
// leaves one free, and a short burst is absorbed by the wait. Use heavy
// enough to fill every slot for the whole wait shows as slowness and then
// this refusal: shared capacity (docs/scripts.md, R4).
func (sc *Scripts) takeSlot(ctx context.Context) error {
	select {
	case sc.slots <- struct{}{}:
		return nil
	default:
	}
	t := time.NewTimer(cmp.Or(sc.QueueWait, 2*time.Second))
	defer t.Stop()
	select {
	case sc.slots <- struct{}{}:
		return nil
	case <-t.C:
		return errScriptsBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

// NewScripts makes the feature. Its runner must already have passed its
// sandbox check where one is required (cmd/drive-api).
func NewScripts(c ScriptsConfig) *Scripts {
	if c.Slots <= 0 {
		c.Slots = 2
	}
	if c.RunRetention <= 0 {
		c.RunRetention = 30 * 24 * time.Hour
	}
	if c.RunsPerBinding <= 0 {
		c.RunsPerBinding = 1000
	}
	return &Scripts{Runner: c.Runner, Limits: c.Limits, slots: make(chan struct{}, c.Slots), QueueWait: c.QueueWait, live: map[uuid.UUID]liveRun{},
		RunRetention: c.RunRetention, RunsPerBinding: c.RunsPerBinding, Automation: c.Automation, Parts: c.Parts}
}

// ReapScriptRuns deletes finished runs older than the retention, and a
// binding's finished runs past its newest RunsPerBinding (review M1: one
// busy button can't grow the table without bound). Runs in flight stay.
// The event of a run (script.run_started) is the audit trail and is not
// touched.
func (s *Service) ReapScriptRuns(ctx context.Context) (int64, error) {
	if s.Scripts == nil {
		return 0, nil
	}
	tag, err := s.DB.Exec(ctx, `DELETE FROM script_runs WHERE state NOT IN ('queued', 'running')
		AND coalesce(finished_at, queued_at) < now() - make_interval(secs => $1)`, s.Scripts.RunRetention.Seconds())
	if err != nil {
		return 0, err
	}
	n := tag.RowsAffected()
	// An event's lineage outlives any delivery of it: events past the hook
	// age limit are never delivered (scripts_lineage.go).
	if _, err := s.DB.Exec(ctx, `DELETE FROM script_event_lineage WHERE created_at < now() - make_interval(secs => $1)`,
		2*s.Scripts.hookMaxAge().Seconds()); err != nil {
		return n, err
	}
	tag, err = s.DB.Exec(ctx, `DELETE FROM script_runs r USING (
			SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY binding_id ORDER BY queued_at DESC, id DESC) AS k
				FROM script_runs WHERE state NOT IN ('queued', 'running')) ranked WHERE k > $1) old
		WHERE r.id = old.id`, s.Scripts.RunsPerBinding)
	if err != nil {
		return n, err
	}
	return n + tag.RowsAffected(), nil
}

func (s *Service) scriptsOn() error {
	if s.Scripts == nil {
		return ErrNotFound
	}
	return nil
}

// cancelRuns stops the runs in flight on this replica, of one script or
// (uuid.Nil) all. Another replica's runs stop at their next host call,
// which reads the stop switch and the script's approval.
func (sc *Scripts) cancelRuns(script uuid.UUID) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, r := range sc.live {
		if script == uuid.Nil || r.script == script {
			r.cancel()
		}
	}
}

// ---- the stop switch ----

const scriptsStopKey = "scripts_stopped"

// ScriptsState is the global stop switch.
type ScriptsState struct {
	Stopped   bool       `json:"stopped"`
	Reason    string     `json:"reason,omitempty"`
	StoppedBy *uuid.UUID `json:"stopped_by,omitempty"`
	StoppedAt *time.Time `json:"stopped_at,omitempty"`
}

func (s *Service) scriptsState(ctx context.Context, q querier) (ScriptsState, error) {
	var st ScriptsState
	var raw []byte
	var by *uuid.UUID
	var at time.Time
	err := q.QueryRow(ctx, `SELECT value, updated_by, updated_at FROM settings WHERE key = $1`, scriptsStopKey).Scan(&raw, &by, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		// Unreadable: treat as stopped (fail closed).
		return ScriptsState{Stopped: true, Reason: "the stop switch could not be read"}, nil
	}
	if st.Stopped {
		st.StoppedBy, st.StoppedAt = by, &at
	}
	return st, nil
}

// ScriptsStatus is the stop switch, for admins.
func (s *Service) ScriptsStatus(ctx context.Context, a Actor) (ScriptsState, error) {
	if err := s.scriptAdmin(a); err != nil {
		return ScriptsState{}, err
	}
	return s.scriptsState(ctx, s.DB)
}

// StopScripts stops every script: no run starts, and runs in flight stop
// at their next host call (here at once). Bindings and approvals stay.
func (s *Service) StopScripts(ctx context.Context, a Actor, stop bool, reason string) (ScriptsState, error) {
	if err := s.scriptAdmin(a); err != nil {
		return ScriptsState{}, err
	}
	reason = cutText(reason, 500)
	if stop && reason == "" {
		return ScriptsState{}, errf(ErrInvalid, "say why scripts are being stopped")
	}
	v, _ := json.Marshal(ScriptsState{Stopped: stop, Reason: reason})
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO settings (key, value, updated_by, updated_at) VALUES ($1,$2,$3,now())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`,
			scriptsStopKey, v, a.userID()); err != nil {
			return err
		}
		typ := "scripts.resumed"
		if stop {
			typ = "scripts.stopped"
		}
		return s.emit(ctx, tx, a, EventIn{Type: typ, Data: map[string]any{"reason": reason}})
	})
	if err != nil {
		return ScriptsState{}, err
	}
	if stop {
		s.Scripts.cancelRuns(uuid.Nil)
	}
	return s.scriptsState(ctx, s.DB)
}

func cutText(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
