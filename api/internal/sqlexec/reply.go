package sqlexec

// A worker's answer, and the size of a job (docs/databases.md, "Memory and
// time"). The drive never decodes what a database file holds: the worker
// renders everything a response carries from the file (tables, columns,
// rows, keys, statement results) as final JSON bytes, counted against one
// cap on reply bytes as encoded, and the drive passes them on (spliced into
// its own small JSON head). On the pipe a reply is framed: a 4-byte length,
// the gob header (small: errors, limits, the sandbox, counts), then Out and
// Stored as raw bytes of the lengths the header gives. The drive checks
// every length against the cap before it allocates, and stops the worker
// past it rather than reading on.

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// ResultPlan says how a write's per-step results become the statements of
// its answer: one result per call, an operation's steps under it, a set of
// param sets folded into one (changes summed, returned rows joined).
type ResultPlan struct {
	Names     []string // per step: its statement's name
	Group     []int    // per step: the call it belongs to; nil: every step is a call
	OpStep    []int    // per step: which step of its operation it is (-1: a statement call)
	StepsOf   []int    // per call: its operation's steps (0: a statement call)
	CallNames []string // per call: the statement or operation
	Total     string   // set: one result of this name with the totals (a migration)
	// StoreMax: the most the stored form (for replays) may take; 0: none.
	StoreMax int
}

// Stored forms of a write's statements (Reply.Store).
const (
	StoreFull = 'f' // Out itself fits: store it
	StoreCut  = 'c' // Stored: the statements without their returned rows
	StoreNone = 'n' // too many even without rows: the commit's identity only
)

const (
	// maxMeta bounds a reply's gob header.
	maxMeta = 64 << 10
	// maxErrMsg bounds an error message (an identifier in it can be long).
	maxErrMsg = 2000
	// DefaultMaxReply is the reply cap when Config.MaxReply is unset.
	DefaultMaxReply = 32 << 20
	// MaxJobBytes is the most a job may take encoded (Job.Bytes): the drive
	// refuses a bigger one before encoding it, and callers check the
	// expanded size by arithmetic before building one (core's planCalls).
	MaxJobBytes = 16 << 20
	// JobBase is what Job.Bytes counts beyond the steps, statements and
	// calls a caller adds up (gob's types, the kind, paths, the plan's
	// total): a caller plans within MaxJobBytes - JobBase.
	JobBase = 8 << 10
)

// CodeReply: the worker's answer is over the reply cap.
const CodeReply = "reply_too_large"

// errOverCap: a reply's framing claims more than the cap.
var errOverCap = errors.New("sqlexec: the reply is over the size limit")

// testDecode is set only in this package's test binary (export_test.go): it
// fills Reply's worker-side fields back from Out so the package's tests can
// look at tables and rows. The drive never decodes Out.
var testDecode func(*Job, *Reply)

// ---- job size ----

const (
	jobOverhead   = 4 << 10 // gob's type descriptors and the scalar fields
	stepOverhead  = 64      // a step's struct, its Stmt, its Edit pointer
	paramOverhead = 64      // a map entry: key, Value's type and scalars
	textOverhead  = 16
	planStepBytes = 48 // a step's name, Group and OpStep entries in the plan
)

// ParamBytes bounds one parameter's share of an encoded job (its value as
// ValueOf would make it), without building anything.
func ParamBytes(name string, v any) int64 {
	n := int64(len(name) + paramOverhead)
	switch x := v.(type) {
	case string:
		n += int64(len(x))
	case []byte:
		n += int64(len(x))
	case sqlitedb.Blob:
		n += int64(len(x))
	case Cut:
		n += int64(len(x.Text))
	case json.Number:
		n += int64(len(x))
	case nil, int64, int, float64, bool, sqlitedb.BlobSize:
	default:
		n += 64 // printed (fmt.Sprint): a number's width
	}
	return n
}

func paramsBytes(m map[string]Value) int64 {
	var n int64
	for k, v := range m {
		n += int64(len(k)+paramOverhead+len(v.S)) + int64(len(v.B))
	}
	return n
}

// StepBytes bounds a step's share of an encoded job, its params aside:
// inline SQL (0 for a step that names Job.Statements), its result name and
// its place in the plan.
func StepBytes(inlineSQL int, name string) int64 {
	return int64(stepOverhead + inlineSQL + len(name) + planStepBytes)
}

// TextBytes bounds one string of a job (a statement of Job.Statements, a
// call's name).
func TextBytes(s string) int64 { return int64(len(s) + textOverhead) }

// CallBytes bounds a call's share of the plan (its name).
func CallBytes(name string) int64 { return TextBytes(name) + 10 }

// Bytes is an upper bound on the job's gob encoding, by arithmetic: what a
// caller adds up with ParamBytes, StepBytes, TextBytes and CallBytes before
// building the job comes to no less.
func (j *Job) Bytes() int64 {
	n := int64(jobOverhead+len(j.Kind)+len(j.Path)+len(j.Dir)+len(j.SQL)) + paramsBytes(j.Params)
	n += int64(len(j.Grid.Table) + len(j.Grid.OrderBy))
	for _, q := range j.Statements {
		n += TextBytes(q)
	}
	for _, q := range j.Check {
		n += TextBytes(q)
	}
	var names []string
	if j.Plan != nil {
		names = j.Plan.Names
	}
	for i := range j.Steps {
		st := &j.Steps[i]
		name := ""
		if i < len(names) {
			name = names[i]
		}
		n += StepBytes(len(st.SQL), name) + paramsBytes(st.Params)
		if e := st.Edit; e != nil {
			n += int64(len(e.Op)+len(e.Table)) + 2*textOverhead + paramsBytes(e.Key) + paramsBytes(e.Values)
		}
	}
	if p := j.Plan; p != nil {
		n += TextBytes(p.Total)
		for i := len(j.Steps); i < len(p.Names); i++ {
			n += int64(len(p.Names[i])) + planStepBytes
		}
		for _, s := range p.CallNames {
			n += CallBytes(s)
		}
	}
	return n
}

// ---- rendering (in the worker) ----

// jsonOut builds a reply's JSON: HTML escaping off (a "<" stays one byte),
// counted as it grows.
type jsonOut struct {
	buf bytes.Buffer
	enc *json.Encoder
	max int
	err error
}

func newJSONOut(max int) *jsonOut {
	o := &jsonOut{max: max}
	o.enc = json.NewEncoder(&o.buf)
	o.enc.SetEscapeHTML(false)
	return o
}

func (o *jsonOut) s(x string)   { o.buf.WriteString(x) }
func (o *jsonOut) raw(b []byte) { o.buf.Write(b) }

func (o *jsonOut) v(x any) {
	if o.err != nil || o.over() {
		return
	}
	if err := o.enc.Encode(x); err != nil {
		o.err = err
		return
	}
	o.buf.Truncate(o.buf.Len() - 1) // Encode's newline
}

func (o *jsonOut) rawOr(b []byte, empty string) {
	if len(b) == 0 {
		o.s(empty)
		return
	}
	o.raw(b)
}

func (o *jsonOut) over() bool { return o.buf.Len() > o.max }

// replyRoom is what Out and Stored may take of the cap.
func replyRoom(max int64) int {
	if max <= 0 {
		max = DefaultMaxReply
	}
	return int(max) - maxMeta
}

// render turns the worker-side fields of r into Out (and, for a write,
// Stored), counted against the job's reply cap, and clears them: they are
// never sent.
func render(job *Job, r *Reply) *Error {
	room := replyRoom(job.MaxReply)
	o := newJSONOut(room)
	switch job.Kind {
	case "info":
		tables := r.Tables
		if tables == nil {
			tables = []Table{}
		}
		o.s(`"tables":[`)
		for i := range tables {
			if i > 0 {
				o.s(",")
			}
			o.v(&tables[i])
			if o.over() {
				break
			}
		}
		o.s(fmt.Sprintf(`],"user_version":%d,"application_id":%d`, r.UserVersion, r.ApplicationID))
	case "query", kindEnv, kindProbe:
		cols := r.Columns
		if cols == nil {
			cols = []string{}
		}
		o.s(`"columns":`)
		o.v(cols)
		o.s(`,"rows":`)
		o.rawOr(r.Rows, "[]")
		o.s(fmt.Sprintf(`,"truncated":%t`, r.Truncated))
	case "rows":
		if g := r.Grid; g != nil {
			cols, keys := g.Columns, g.KeyColumns
			if cols == nil {
				cols = []string{}
			}
			if keys == nil {
				keys = []string{}
			}
			o.s(`"table":`)
			o.v(g.Table)
			o.s(`,"type":`)
			o.v(g.Type)
			o.s(`,"columns":`)
			o.v(cols)
			o.s(`,"key_columns":`)
			o.v(keys)
			o.s(`,"keys":`)
			o.rawOr(g.Keys, "[]")
			o.s(`,"rows":`)
			o.rawOr(g.Rows, "[]")
			o.s(fmt.Sprintf(`,"total":%d,"truncated":%t`, g.Total, g.Truncated))
		}
	case "write":
		calls := results(job.Plan, r.Steps)
		for _, st := range r.Steps {
			r.Changes += st.Changes
		}
		writeResults(o, calls, true)
		if p := job.Plan; p != nil && p.StoreMax > 0 && o.err == nil && !o.over() {
			switch {
			case o.buf.Len() <= p.StoreMax:
				r.Store = StoreFull
			default:
				cut := newJSONOut(p.StoreMax)
				writeResults(cut, calls, false)
				if cut.err == nil && !cut.over() {
					r.Store, r.Stored = StoreCut, cut.buf.Bytes()
				} else {
					r.Store = StoreNone
				}
			}
		}
	}
	if o.err != nil {
		return &Error{CodeInternal, "rendering the answer: " + o.err.Error(), -1}
	}
	if o.over() || o.buf.Len()+len(r.Stored) > room {
		return &Error{CodeReply, fmt.Sprintf("the answer is over the reply size limit (%d bytes); select fewer or shorter columns, or page", room), -1}
	}
	r.Out = o.buf.Bytes()
	r.Tables, r.Columns, r.Rows, r.Grid, r.Steps = nil, nil, nil, nil, nil
	return nil
}

// result is one statement result of a write's answer.
type result struct {
	name      string
	columns   []string
	rows      [][]byte // the inside of each step's JSON array
	truncated bool
	steps     []*result
	changes   int64
	lastID    int64
}

func inner(rows []byte) []byte {
	if len(rows) > 2 {
		return rows[1 : len(rows)-1]
	}
	return nil
}

// results folds per-step results into the answer's, per plan.
func results(p *ResultPlan, steps []StepResult) []*result {
	if p == nil {
		p = &ResultPlan{}
	}
	name := func(i int) string {
		if i < len(p.Names) {
			return p.Names[i]
		}
		return ""
	}
	if p.Total != "" {
		t := &result{name: p.Total}
		for _, st := range steps {
			t.changes += st.Changes
			t.lastID = st.LastInsertRowID
		}
		return []*result{t}
	}
	if p.Group == nil {
		out := make([]*result, 0, len(steps))
		for i, st := range steps {
			r := &result{name: name(i), columns: st.Columns, truncated: st.Truncated, changes: st.Changes, lastID: st.LastInsertRowID}
			if b := inner(st.Rows); b != nil {
				r.rows = [][]byte{b}
			}
			out = append(out, r)
		}
		return out
	}
	parts := make([][]*result, len(p.CallNames))
	for g := range parts {
		n := 1
		if g < len(p.StepsOf) {
			n = max(1, p.StepsOf[g])
		}
		parts[g] = make([]*result, n)
	}
	for i, st := range steps {
		if i >= len(p.Group) || i >= len(p.OpStep) || p.Group[i] >= len(parts) {
			break
		}
		g, k := p.Group[i], max(0, p.OpStep[i])
		if k >= len(parts[g]) {
			continue
		}
		a := parts[g][k]
		if a == nil {
			a = &result{name: name(i), columns: st.Columns}
			parts[g][k] = a
		}
		a.changes += st.Changes
		a.lastID = st.LastInsertRowID
		a.truncated = a.truncated || st.Truncated
		if b := inner(st.Rows); b != nil {
			a.rows = append(a.rows, b)
		}
	}
	out := make([]*result, len(parts))
	for g := range parts {
		for k := range parts[g] {
			if parts[g][k] == nil {
				parts[g][k] = &result{}
			}
		}
		if g >= len(p.StepsOf) || p.StepsOf[g] == 0 {
			r := parts[g][0]
			r.name = p.CallNames[g]
			out[g] = r
			continue
		}
		c := &result{name: p.CallNames[g]}
		for _, a := range parts[g] {
			c.changes += a.changes
			c.lastID = max(c.lastID, a.lastID)
			c.truncated = c.truncated || a.truncated
			c.steps = append(c.steps, a)
		}
		out[g] = c
	}
	return out
}

// writeResults writes the statements array; full: with columns, rows and
// steps, else the stored cut (counts, and truncated where rows were).
func writeResults(o *jsonOut, rs []*result, full bool) {
	o.s("[")
	for i, r := range rs {
		if i > 0 {
			o.s(",")
		}
		writeResult(o, r, full)
		if o.over() {
			break
		}
	}
	o.s("]")
}

func writeResult(o *jsonOut, r *result, full bool) {
	o.s(`{"name":`)
	o.v(r.name)
	trunc := r.truncated
	if full {
		if len(r.columns) > 0 {
			o.s(`,"columns":`)
			o.v(r.columns)
		}
		if len(r.rows) > 0 {
			o.s(`,"rows":[`)
			for j, b := range r.rows {
				if j > 0 {
					o.s(",")
				}
				o.raw(b)
			}
			o.s("]")
		}
	} else {
		trunc = trunc || len(r.rows) > 0
	}
	if trunc {
		o.s(`,"truncated":true`)
	}
	if full && len(r.steps) > 0 {
		o.s(`,"steps":[`)
		for j, st := range r.steps {
			if j > 0 {
				o.s(",")
			}
			writeResult(o, st, true)
		}
		o.s("]")
	}
	o.s(fmt.Sprintf(`,"changes":%d,"last_insert_rowid":%d}`, r.changes, r.lastID))
}

// ---- the pipe ----

// cutMsg shortens an error message, on a rune boundary.
func cutMsg(s string) string {
	if len(s) <= maxErrMsg {
		return s
	}
	cut := maxErrMsg
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// sendReply writes r framed: the header's length, the header, Out, Stored.
func sendReply(w io.Writer, r *Reply) error {
	if r.Err != nil {
		r.Err.Msg = cutMsg(r.Err.Msg)
	}
	out, stored := r.Out, r.Stored
	r.Out, r.Stored = nil, nil
	r.OutLen, r.StoredLen = len(out), len(stored)
	var meta bytes.Buffer
	if err := gob.NewEncoder(&meta).Encode(r); err != nil {
		return err
	}
	if meta.Len() > maxMeta {
		return fmt.Errorf("reply header of %d bytes", meta.Len())
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(meta.Len()))
	for _, b := range [][]byte{hdr[:], meta.Bytes(), out, stored} {
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	return nil
}

// readReply reads a framed reply of at most max bytes in all, checking each
// length before allocating for it: errOverCap past the cap.
func readReply(r io.Reader, max int64, rep *Reply) error {
	if max <= 0 {
		max = DefaultMaxReply
	}
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > maxMeta || int64(n) > max {
		return errOverCap
	}
	meta := make([]byte, n)
	if _, err := io.ReadFull(r, meta); err != nil {
		return err
	}
	if err := gob.NewDecoder(bytes.NewReader(meta)).Decode(rep); err != nil {
		return err
	}
	// Whatever a worker put in the worker-side fields is dropped: the
	// database's content comes only as Out's bytes.
	rep.Tables, rep.Columns, rep.Rows, rep.Grid, rep.Steps = nil, nil, nil, nil, nil
	rep.Out, rep.Stored = nil, nil
	if rep.Err != nil {
		rep.Err.Msg = cutMsg(rep.Err.Msg)
	}
	out, stored := int64(rep.OutLen), int64(rep.StoredLen)
	if out < 0 || stored < 0 || int64(n)+out+stored > max {
		return errOverCap
	}
	if out+stored == 0 {
		return nil
	}
	buf := make([]byte, out+stored)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	if out > 0 {
		rep.Out = json.RawMessage(buf[:out:out])
	}
	if stored > 0 {
		rep.Stored = json.RawMessage(buf[out:])
	}
	return nil
}
