package core

import (
	"cmp"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Reads of a database (its info, a grid page, a query) are audited as
// file.previewed, like a preview of any other file: routine, with the
// version read, and flagged admin_override (not routine) when an admin
// reads inside a restricted area without a grant. A paging grid would write
// one event per page, so repeats fold the way access checks do
// (httpapi/access_check.go): a read is recorded when it is the first for
// its (reader, database, version, kind) in this process or the last one
// recorded is older than DatabaseReadAuditEvery; "reads" counts the calls
// the event stands for. A query's key includes the SHA-256 of its whole
// SQL (sql_sha256 in the event; the SQL itself is cut at 500 bytes), so
// different queries are told apart. At most dbAuditDistinctMax distinct
// queries per (reader, database, version) are recorded in one window;
// past that, the rest of that window's new queries fold into one event
// with "distinct_over_cap": true and no SQL, its "reads" counting them.
// An override read is always recorded, SQL and all.

const (
	dbReadAuditEvery = 15 * time.Minute
	dbReadLogMax     = 10000
	dbAuditSQLMax    = 500 // bytes of a query's SQL kept in its event
	// dbAuditDistinctMax: distinct queries recorded per (reader, database,
	// version) in one window before the rest fold together.
	dbAuditDistinctMax = 50
)

// dbReads is the process's log (one per process, like the API's access
// check log; a Service is copied by value in places, so it isn't a field).
var dbReads dbReadLog

type dbReadLog struct {
	mu   sync.Mutex
	seen map[string]*list.Element
	lru  list.List // of *dbReadSeen, most recently seen first
	// distinct counts the query keys made per base key in its window.
	distinct map[string]*dbDistinct
}

type dbDistinct struct {
	start time.Time
	n     int
}

// queryKey is the fold key for a query read: key itself while its base is
// under the cap of distinct queries this window, else the base's one
// overflow key (over: true).
func (l *dbReadLog) queryKey(base, key string, now time.Time, every time.Duration) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.seen[key]; ok {
		return key, false
	}
	if l.distinct == nil {
		l.distinct = map[string]*dbDistinct{}
	}
	d := l.distinct[base]
	if d == nil || now.Sub(d.start) >= every {
		if len(l.distinct) >= dbReadLogMax {
			clear(l.distinct) // bounded; a reset only lets more through
		}
		d = &dbDistinct{start: now}
		l.distinct[base] = d
	}
	if d.n >= dbAuditDistinctMax {
		return base + "|over", true
	}
	d.n++
	return key, false
}

type dbReadSeen struct {
	key   string
	at    time.Time
	calls int // folded since the last event
}

// pending reports whether this read must be recorded and how many reads the
// event stands for.
func (l *dbReadLog) pending(key string, now time.Time, every time.Duration) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	el := l.seen[key]
	if el == nil {
		return true, 1
	}
	l.lru.MoveToFront(el)
	c := el.Value.(*dbReadSeen)
	if now.Sub(c.at) >= every {
		return true, c.calls + 1
	}
	c.calls++
	return false, 0
}

func (l *dbReadLog) recorded(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if el := l.seen[key]; el != nil {
		c := el.Value.(*dbReadSeen)
		c.at, c.calls = now, 0
		l.lru.MoveToFront(el)
		return
	}
	if l.seen == nil {
		l.seen = map[string]*list.Element{}
	}
	if l.lru.Len() >= dbReadLogMax {
		oldest := l.lru.Back()
		l.lru.Remove(oldest)
		delete(l.seen, oldest.Value.(*dbReadSeen).key)
	}
	l.seen[key] = l.lru.PushFront(&dbReadSeen{key: key, at: now})
}

// dbAuditRead records a successful read of version vid (kind: info | rows
// | query; sql for a query).
func (s *Service) dbAuditRead(ctx context.Context, a Actor, n *Node, vid uuid.UUID, kind, sql string) {
	override := n.overrideFor(RankViewer)
	data := map[string]any{"version_id": vid, "database": kind}
	sum := ""
	if kind == "query" {
		h := sha256.Sum256([]byte(sql))
		sum = hex.EncodeToString(h[:])
		data["sql_sha256"] = sum
		if len(sql) > dbAuditSQLMax {
			sql = sql[:dbAuditSQLMax]
		}
		data["sql"] = sql
	}
	if override {
		data["reads"] = 1
		s.emitNow(context.WithoutCancel(ctx), a, EventIn{Type: "file.previewed", NodeID: &n.ID, Data: data, Override: true})
		return
	}
	reader := a.kind()
	for _, id := range []*uuid.UUID{a.userID(), a.LinkID} {
		if id != nil {
			reader += "/" + id.String()
		}
	}
	if a.Member != nil {
		reader += "/m" + a.Member.ID.String()
	}
	every := cmp.Or(s.DatabaseReadAuditEvery, dbReadAuditEvery)
	key, now := reader+"|"+n.ID.String()+"|"+vid.String()+"|"+kind, time.Now()
	if kind == "query" {
		var over bool
		if key, over = dbReads.queryKey(key, key+"|"+sum, now, every); over {
			delete(data, "sql")
			delete(data, "sql_sha256")
			data["distinct_over_cap"] = true
		}
	}
	record, reads := dbReads.pending(key, now, every)
	if !record {
		return
	}
	data["reads"] = reads
	s.emitNow(context.WithoutCancel(ctx), a, EventIn{Type: "file.previewed", Routine: true, NodeID: &n.ID, Data: data})
	dbReads.recorded(key, now)
}
