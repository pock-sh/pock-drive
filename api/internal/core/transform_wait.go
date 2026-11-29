package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/pock-sh/pock-drive/api/internal/db"
)

var ErrBuilding = errors.New("building")

type Waiter interface {
	Wait(ctx context.Context, runID uuid.UUID, d time.Duration) (state string, err error)
}

// The event hub already owns a LISTEN connection. A notification wakes every
// local reader of this run. The state query covers completion before Wait,
// a disconnected listener, and a worker that commits but dies before NOTIFY.
type RunWaiter struct {
	db      *db.Pool
	mu      sync.Mutex
	waiting map[uuid.UUID]*runWait
}
type runWait struct {
	refs   int
	wake   chan struct{}
	done   chan struct{}
	cancel context.CancelFunc
	state  string
	err    error
}

// Services without a stream hub still share their fallback poller.
var initWaiter sync.Mutex

func (s *Service) runWaiter() Waiter {
	initWaiter.Lock()
	defer initWaiter.Unlock()
	if s.Waiter == nil {
		s.Waiter = NewRunWaiter(s.DB)
	}
	return s.Waiter
}

func NewRunWaiter(db *db.Pool) *RunWaiter {
	return &RunWaiter{db: db, waiting: map[uuid.UUID]*runWait{}}
}
func (w *RunWaiter) Notify(id uuid.UUID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if r := w.waiting[id]; r != nil {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}
func (w *RunWaiter) Wait(ctx context.Context, id uuid.UUID, d time.Duration) (string, error) {
	w.mu.Lock()
	r := w.waiting[id]
	if r == nil {
		poll, cancel := context.WithCancel(context.WithoutCancel(ctx))
		r = &runWait{cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
		w.waiting[id] = r
		go w.poll(poll, id, r)
	}
	r.refs++
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		r.refs--
		if r.refs == 0 {
			delete(w.waiting, id)
			r.cancel()
		}
	}()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
		return "", ErrBuilding
	case <-r.done:
		return r.state, r.err
	}
}
func (w *RunWaiter) poll(ctx context.Context, id uuid.UUID, r *runWait) {
	defer close(r.done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		r.err = w.db.QueryRow(ctx, "SELECT state FROM transform_runs WHERE id=$1", id).Scan(&r.state)
		if r.err != nil || r.state != "queued" && r.state != "running" {
			return
		}
		select {
		case <-ctx.Done():
			r.err = ctx.Err()
			return
		case <-ticker.C:
		case <-r.wake:
		}
	}
}
