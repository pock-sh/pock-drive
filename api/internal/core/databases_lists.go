package core

// What the databases feature logs and lists is bounded both ways
// (docs/databases.md, "Limits"): a change-log or operations-log row names
// each distinct statement and operation once, with a count, and at most
// dbLogMaxNames names in dbLogMaxBytes (a transaction or edit batch whose
// entry would be larger is refused when it is planned, before any worker
// runs); and every list the feature serves (the change log, the admin
// monitor's lists and drill-down) pages under a row cap and a byte cap
// (DatabaseLimits.ListBytes), returns a cursor where it stopped, and holds
// a list slot (Databases.lists) until its response is written.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	// dbLogMaxNames and dbLogMaxBytes cap one log row's names (statements
	// and operations together, as JSON strings). The largest registry (200
	// statements and 200 operations of 64-character names) called whole
	// fits a single transaction's log, and 500 grid edits of distinct
	// tables fit.
	dbLogMaxNames = 512
	dbLogMaxBytes = 32 << 10
	// dbDefaultListBytes is DatabaseLimits.ListBytes's default: the most
	// one list response holds, encoded. A row is at most a log row's names
	// and its fixed fields, so a page always has room for dozens.
	dbDefaultListBytes = 1 << 20
	// dbListSlots lists may be built and written at once, per process, and
	// one caller's share of them (the admin page asks for several at once).
	dbListSlots      = 6
	dbListSlotsShare = 3
	// dbAdminSection is the drill-down's rows per section.
	dbAdminSection = 50
)

// dbLogNames folds the names a write logs (one per call, an operation's
// steps) into one entry per distinct name, in the order first named, with
// " ×N" when it was named N > 1 times. A transaction of 100 calls of one
// 100-step operation logs one statement and one operation, not 10,000.
func dbLogNames(names []string) []string {
	out := []string{}
	count := map[string]int{}
	for _, n := range names {
		if count[n] == 0 {
			out = append(out, n)
		}
		count[n]++
	}
	for i, n := range out {
		if c := count[n]; c > 1 {
			out[i] = n + " ×" + strconv.Itoa(c)
		}
	}
	return out
}

// dbLogBytes is what names take in a log row, as JSON strings.
func dbLogBytes(lists ...[]string) (n, bytes int) {
	for _, l := range lists {
		for _, s := range l {
			n++
			bytes += len(s) + 3 // quotes and comma
		}
	}
	return n, bytes
}

// dbLogCheck refuses, at planning, a write whose log entry (statements and
// operations, folded) is over the caps.
func dbLogCheck(statements, operations []string) error {
	n, b := dbLogBytes(statements, operations)
	if n <= dbLogMaxNames && b <= dbLogMaxBytes {
		return nil
	}
	limit := "max_log_names"
	if n <= dbLogMaxNames {
		limit = "max_log_bytes"
	}
	return &Error{Code: ErrInvalid, Msg: fmt.Sprintf("the write's log entry would name %d distinct statements and operations in %d bytes; a log entry holds at most %d names in %d bytes (limits.max_log_names, limits.max_log_bytes): split it into smaller writes",
		n, b, dbLogMaxNames, dbLogMaxBytes), Extra: map[string]any{"limit": limit, "max_log_names": dbLogMaxNames, "max_log_bytes": dbLogMaxBytes}}
}

// dbClipNames bounds names already written or about to be (the operations
// log of a registry change or a replay, rows from before the caps): within
// the caps, else cut with a last "… N more" entry.
func dbClipNames(names []string) []string {
	if n, b := dbLogBytes(names); n <= dbLogMaxNames && b <= dbLogMaxBytes {
		return names
	}
	const room = 32 // the "… N more" entry
	out := make([]string, 0, dbLogMaxNames)
	bytes := 0
	for _, s := range names {
		s = dbCut(s, 256)
		if len(out) == dbLogMaxNames-1 || bytes+len(s)+3 > dbLogMaxBytes-room {
			break
		}
		out = append(out, s)
		bytes += len(s) + 3
	}
	return append(out, fmt.Sprintf("… %d more", len(names)-len(out)))
}

// dbCut shortens s to at most n bytes on a character boundary: text cut
// inside a UTF-8 sequence is not valid text, and Postgres refuses it.
func dbCut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// DBListCaps is one list's caps: rows per page (the most a client may ask
// for) and bytes per response, as encoded.
type DBListCaps struct {
	Rows  int `json:"rows"`
	Bytes int `json:"bytes"`
}

// The lists the feature serves. httpapi tags each list route with its
// name, and TestDatabaseListsBounded walks the router: a database GET that
// is neither a named list nor a listed single-object read fails it.
const (
	DBListChanges         = "changes"
	DBListAdminDatabases  = "admin.databases"
	DBListAdminInflight   = "admin.inflight"
	DBListAdminOperations = "admin.operations"
	DBListAdminDatabase   = "admin.database" // the drill-down: each section is a page
)

// DBListCapsOf gives a list's caps under l (zero limits: the defaults).
func DBListCapsOf(l DatabaseLimits, name string) (DBListCaps, bool) {
	b := l.ListBytes
	if b <= 0 {
		b = dbDefaultListBytes
	}
	switch name {
	case DBListChanges:
		return DBListCaps{Rows: dbMaxChanges, Bytes: b}, true
	case DBListAdminDatabases, DBListAdminInflight, DBListAdminOperations:
		return DBListCaps{Rows: 500, Bytes: b}, true
	case DBListAdminDatabase:
		return DBListCaps{Rows: dbAdminSection, Bytes: b}, true
	}
	return DBListCaps{}, false
}

func (s *Service) dbListBytes() int {
	c, _ := DBListCapsOf(s.Databases.Limits, DBListChanges)
	return c.Bytes
}

// dbListSlot takes a list slot for a's call, kept until its response is
// written (HoldDatabaseSlots).
func (s *Service) dbListSlot(ctx context.Context, a Actor) (func(), error) {
	return s.Databases.lists.take(ctx, dbActorKey(a))
}

// dbPage admits rows into one page: at most rows rows and bytes bytes, as
// encoded. The first row is always admitted (a row is bounded by the log
// caps), so a page always makes progress.
type dbPage struct {
	rows, bytes int
	n, used     int
	full        bool // a row did not fit: there is more after the page
}

func (p *dbPage) fits(v any) bool {
	if p.full {
		return false
	}
	b, err := json.Marshal(v)
	size := len(b) + 1
	if err != nil || p.n >= p.rows || (p.n > 0 && p.used+size > p.bytes) {
		p.full = true
		return false
	}
	p.n++
	p.used += size
	return true
}

// dbClampLimit applies a list's default and cap to a client's limit.
func dbClampLimit(limit, def, most int) int {
	switch {
	case limit <= 0:
		return def
	case limit > most:
		return most // capped, not reset to the default
	}
	return limit
}

// A keyset cursor over (time, id), newest first: "<unix µs>.<id>".
func dbTimeCursor(at time.Time, id uuid.UUID) string {
	return strconv.FormatInt(at.UnixMicro(), 10) + "." + id.String()
}

func dbParseTimeCursor(c string) (*time.Time, *uuid.UUID, error) {
	if c == "" {
		return nil, nil, nil
	}
	us, rest, ok := strings.Cut(c, ".")
	n, err := strconv.ParseInt(us, 10, 64)
	id, err2 := uuid.Parse(rest)
	if !ok || err != nil || err2 != nil {
		return nil, nil, errf(ErrInvalid, "cursor is not one this list gave")
	}
	t := time.UnixMicro(n)
	return &t, &id, nil
}

// dbParseIntCursor reads an offset or a seq cursor ("" is 0).
func dbParseIntCursor(c string) (int64, error) {
	if c == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(c, 10, 64)
	if err != nil || n < 0 {
		return 0, errf(ErrInvalid, "cursor is not one this list gave")
	}
	return n, nil
}
