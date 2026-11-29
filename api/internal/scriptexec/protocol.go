package scriptexec

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// The pipe protocol. Each frame is a 4-byte big-endian length and that
// many bytes of JSON. The reader checks the length against its cap (and
// against what is left of the run's traffic budget) before allocating
// anything for it.
//
//	drive  → worker: job                           (once, first)
//	worker → drive : hello {layers, abi, failed}   (once, after narrowing)
//	worker → drive : call {id, m, a}               (id = previous + 1)
//	drive  → worker: result {id, v | err}          (answers that call)
//	worker → drive : log {level, msg, f}
//	worker → drive : done {v | err, rss}           (last; the worker exits)
//
// Exactly one call is outstanding at a time. Anything else (an unknown
// frame, a wrong id, a call before hello or after done, a frame over the
// cap) and the drive kills the worker and fails the run (CodeProtocol).

// Job kinds.
const (
	KindDeclare = "declare" // read the declaration: no host calls at all
	KindRun     = "run"     // call one entry point with ctx
	KindCheck   = "check"   // the start-up sandbox check
)

// Entry kinds: which table of the declaration a run's entry is in.
const (
	EntryAction = "action" // actions[entry].run(ctx, input)
	EntryOn     = "on"     // on[entry].run(ctx): a hook, entry is the event type
	EntryEvery  = "every"  // every[entry].run(ctx): a schedule
)

// entryTables maps an entry kind to its declaration table.
var entryTables = map[string]string{"": "actions", EntryAction: "actions", EntryOn: "on", EntryEvery: "every"}

// job is the drive's first frame.
type job struct {
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Chunk  string `json:"chunk"` // the chunk name errors carry: "@<script>@<sha7>"
	Entry  string `json:"entry,omitempty"`
	// EntryKind is the declaration table the entry is in: EntryAction
	// (actions, the default), EntryOn (on) or EntryEvery (every).
	EntryKind string          `json:"entry_kind,omitempty"`
	Ctx       json.RawMessage `json:"ctx,omitempty"`
	Seed      int64           `json:"seed"`
	Timeout   time.Duration   `json:"timeout"`
	Limits    Limits          `json:"limits"`
	Canary    string          `json:"canary,omitempty"` // check: a file the worker must not read
	// Shape: a run's declaration shape as stored (decl_shape.go); the
	// worker runs nothing if its own reading has another.
	Shape string `json:"shape,omitempty"`
}

// fromWorker is every frame a worker sends.
type fromWorker struct {
	T string `json:"t"` // hello | call | log | done

	// hello
	Layers []string `json:"layers,omitempty"`
	ABI    int      `json:"abi,omitempty"`
	Failed string   `json:"failed,omitempty"`

	// call
	ID int             `json:"id,omitempty"`
	M  string          `json:"m,omitempty"`
	A  json.RawMessage `json:"a,omitempty"`

	// log
	Level string          `json:"level,omitempty"`
	Msg   string          `json:"msg,omitempty"`
	F     json.RawMessage `json:"f,omitempty"`

	// done
	V       json.RawMessage `json:"v,omitempty"`
	Err     *ScriptError    `json:"err,omitempty"`
	PeakRSS int64           `json:"rss,omitempty"`
	Checks  []string        `json:"checks,omitempty"`
	Shape   string          `json:"shape,omitempty"` // declare: the declaration's shape
}

// toWorker answers one call.
type toWorker struct {
	ID  int             `json:"id"`
	V   json.RawMessage `json:"v,omitempty"`
	Err *HostError      `json:"err,omitempty"`
}

var errOverCap = errors.New("frame over the cap")

// writeFrame sends v as one frame, refusing one over max bytes.
func writeFrame(w io.Writer, v any, max int) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > max {
		return errOverCap
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	if _, err := w.Write(append(hdr[:], b...)); err != nil {
		return err
	}
	return nil
}

// readFrame reads one frame of at most max bytes, and at most *budget
// bytes all told (the header included); it lowers *budget by what it read.
func readFrame(r io.Reader, max int, budget *int64) ([]byte, error) {
	var hdr [4]byte
	if *budget < 4 {
		return nil, errOverCap
	}
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	*budget -= 4
	n := int64(binary.BigEndian.Uint32(hdr[:]))
	if n > int64(max) || n > *budget {
		return nil, errOverCap
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	*budget -= n
	return b, nil
}
