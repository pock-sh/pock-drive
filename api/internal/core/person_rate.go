package core

import (
	"sync"
	"time"
)

// personRate bounds how often something is recorded per person, in this
// process (each API replica keeps its own count): n per fixed window. The
// table is bounded: past maxKeys people, windows that ended are dropped, and
// if that frees nothing it starts over (everyone gets a fresh window).
type personRate struct {
	n       int
	window  time.Duration
	maxKeys int

	mu sync.Mutex
	m  map[string]*rateWindow
}

type rateWindow struct {
	start time.Time
	used  int
	last  string // the last value allowed (allowNew)
}

func newPersonRate(n int, window time.Duration) *personRate {
	return &personRate{n: n, window: window, maxKeys: 10_000}
}

// allow counts one more for key and reports whether it is within the limit.
func (p *personRate) allow(key string) bool {
	return p.take(key, "", false)
}

// allowNew is allow for a value worth recording only when it differs from
// the last one recorded for key in this window (the same search again).
func (p *personRate) allowNew(key, value string) bool {
	return p.take(key, value, true)
}

func (p *personRate) take(key, value string, distinct bool) bool {
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]*rateWindow{}
	}
	w := p.m[key]
	if w == nil || now.Sub(w.start) >= p.window {
		if w == nil && len(p.m) >= p.maxKeys {
			for k, x := range p.m {
				if now.Sub(x.start) >= p.window {
					delete(p.m, k)
				}
			}
			if len(p.m) >= p.maxKeys {
				p.m = map[string]*rateWindow{}
			}
		}
		w = &rateWindow{start: now}
		p.m[key] = w
	}
	if distinct && w.used > 0 && w.last == value {
		return false
	}
	if w.used >= p.n {
		return false
	}
	w.used++
	w.last = value
	return true
}
