package sqlexec

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A worker that claims (or streams) more than the reply cap is stopped:
// the drive reads the frame's lengths, refuses past the cap before
// allocating for them, and kills the worker instead of reading on.
func TestReplyOverCapKillsWorker(t *testing.T) {
	r := runner(t)
	for _, tc := range []struct {
		name          string
		claim, header int
	}{
		{"answer past the cap", 1 << 40, 0},
		{"answer just past the cap", int(r.cfg.MaxReply), 0},
		{"header past its bound", 0, 1 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			_, err := r.Run(context.Background(), &Job{Kind: kindFlood, Path: file(t), Grid: GridIn{Offset: tc.claim, Limit: tc.header}, Timeout: 20 * time.Second})
			took := time.Since(start)
			runtime.ReadMemStats(&after)
			var e *Error
			if !errors.As(err, &e) || e.Code != CodeReply {
				t.Fatalf("want %s, got %v", CodeReply, err)
			}
			if took > 5*time.Second {
				t.Fatalf("the flooding worker ran %v: not stopped at the cap", took)
			}
			if grew := after.TotalAlloc - before.TotalAlloc; grew > 4<<20 {
				t.Fatalf("the drive allocated %d bytes reading a refused reply", grew)
			}
			t.Logf("refused in %v: %v", took, err)
		})
	}
}

// readReply checks each length before allocating for it.
func TestReadReplyBounds(t *testing.T) {
	frame := func(r *Reply, extra []byte) []byte {
		var meta bytes.Buffer
		if err := gob.NewEncoder(&meta).Encode(r); err != nil {
			t.Fatal(err)
		}
		n := meta.Len()
		out := []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
		return append(append(out, meta.Bytes()...), extra...)
	}
	var rep Reply
	// Out and Stored together past the cap.
	b := frame(&Reply{OutLen: 600 << 10, StoredLen: 600 << 10}, nil)
	if err := readReply(bytes.NewReader(b), 1<<20, &rep); !errors.Is(err, errOverCap) {
		t.Fatalf("over the cap: %v", err)
	}
	// Negative lengths.
	b = frame(&Reply{OutLen: -1}, nil)
	if err := readReply(bytes.NewReader(b), 1<<20, &rep); !errors.Is(err, errOverCap) {
		t.Fatalf("negative: %v", err)
	}
	// Within: Out and Stored come back as the bytes sent; anything a worker
	// put in the worker-side fields is dropped.
	b = frame(&Reply{OutLen: 3, StoredLen: 2, Columns: []string{"leak"}}, []byte(`"a"[]`))
	rep = Reply{}
	if err := readReply(bytes.NewReader(b), 1<<20, &rep); err != nil {
		t.Fatal(err)
	}
	if string(rep.Out) != `"a"` || string(rep.Stored) != `[]` || rep.Columns != nil {
		t.Fatalf("got out %q stored %q columns %v", rep.Out, rep.Stored, rep.Columns)
	}
	// A long error message is cut.
	b = frame(&Reply{Err: &Error{CodeSQL, strings.Repeat("é", 10000), -1}}, nil)
	rep = Reply{}
	if err := readReply(bytes.NewReader(b), 1<<20, &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Err.Msg) > maxErrMsg+4 {
		t.Fatalf("message of %d bytes", len(rep.Err.Msg))
	}
}

// The worker renders with HTML escaping off and counts what it renders
// against the cap: an answer of "<" is one byte a character, and one past
// the cap is refused in the worker.
func TestRenderCountsEncodedBytes(t *testing.T) {
	saved := testDecode
	testDecode = nil
	defer func() { testDecode = saved }()
	path := file(t)
	l := lim
	l.MaxRows, l.MaxResultBytes = 10, 1<<20
	rep, err := runner(t).Run(context.Background(), &Job{Kind: "query", Path: path, SQL: "SELECT replace(hex(zeroblob(1000)), '00', '<') AS lt", Limits: l, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(rep.Out, bytes.Repeat([]byte("<"), 1000)) || bytes.Contains(rep.Out, []byte("\\u003c")) {
		t.Fatalf("not passed on as is: %.200s", rep.Out)
	}
	// A cap smaller than the answer: the worker refuses it.
	small, err := New(Config{Dir: t.TempDir(), MaxReply: maxMeta + 500})
	if err != nil {
		t.Fatal(err)
	}
	_, err = small.Run(context.Background(), &Job{Kind: "query", Path: path, SQL: "SELECT replace(hex(zeroblob(1000)), '00', '<') AS lt", Limits: l, Timeout: 10 * time.Second})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeReply {
		t.Fatalf("want %s, got %v", CodeReply, err)
	}
}

// Job.Bytes bounds the encoded job from above, and what a caller adds up
// before building one (ParamBytes, StepBytes, TextBytes, CallBytes) comes
// to no less than Job.Bytes.
func TestJobBytesBound(t *testing.T) {
	big := strings.Repeat("x", 100<<10)
	job := &Job{Kind: "write", Path: "/tmp/x", Statements: []string{"INSERT INTO t VALUES (:a, :b)"}, Plan: &ResultPlan{CallNames: []string{"op"}}}
	var planned int64 = TextBytes(job.Statements[0]) + CallBytes("op")
	for i := 0; i < 50; i++ {
		params := map[string]any{"a": int64(i), "b": big, "blob": []byte(big[:i])}
		job.Steps = append(job.Steps, Step{Stmt: 1, Params: Values(params)})
		job.Plan.Names = append(job.Plan.Names, "ins")
		job.Plan.Group = append(job.Plan.Group, 0)
		job.Plan.OpStep = append(job.Plan.OpStep, 0)
		planned += StepBytes(0, "ins")
		for k, v := range params {
			planned += ParamBytes(k, v)
		}
	}
	job.Plan.StepsOf = []int{1}
	var enc bytes.Buffer
	if err := gob.NewEncoder(&enc).Encode(job); err != nil {
		t.Fatal(err)
	}
	bound := job.Bytes()
	t.Logf("encoded %d, Job.Bytes %d, planned %d", enc.Len(), bound, planned)
	if int64(enc.Len()) > bound {
		t.Fatalf("encoded %d > bound %d", enc.Len(), bound)
	}
	if planned+JobBase < bound {
		t.Fatalf("planned %d (+%d) < bound %d", planned, JobBase, bound)
	}
}
