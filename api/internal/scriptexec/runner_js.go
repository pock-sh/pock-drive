//go:build js

package scriptexec

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

type Config struct {
	Exe         string
	Dir         string
	WorkerBytes int64
	Grace       time.Duration
}

type Runner struct{ cfg Config }

type Host interface {
	Call(ctx context.Context, method string, args json.RawMessage) (json.RawMessage, *HostError)
}

type Result struct {
	Value      json.RawMessage
	Err        *ScriptError
	Log        []LogLine
	LogDropped int
	Calls      []Call
	Writes     int
	PeakRSS    int64
	Duration   time.Duration
	Layers     []string
	Checks     []string
	Shape      string
}

type RunJob struct {
	Source    string
	Chunk     string
	Entry     string
	EntryKind string
	Ctx       json.RawMessage
	Seed      int64
	Limits    Limits
	Shape     string
}

func Main() {}

func New(cfg Config) (*Runner, error) {
	return &Runner{cfg: cfg}, nil
}

func (r *Runner) Declare(_ context.Context, _, _ string, _ Limits) (*Result, error) {
	return nil, errors.New("scripts worker unavailable in browser wasm")
}

func (r *Runner) Run(_ context.Context, _ RunJob, _ Host) (*Result, error) {
	return nil, errors.New("scripts worker unavailable in browser wasm")
}

func (r *Runner) CheckSandbox(_ context.Context) ([]string, error) {
	return nil, errors.New("scripts sandbox unavailable in browser wasm")
}
var exitWorker = func(int) {}
