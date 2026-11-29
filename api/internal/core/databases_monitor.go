package core

// The databases monitor (admin → Databases): an operations log, read
// counts, work in flight across replicas, and the admin reads over them.
// Stored: who, through which channel and token, what kind, statement
// names, outcome, counts and timings. Never parameter values; SQL text only
// for slow or failed reads, cut to 500 bytes on a character boundary;
// statement names folded and capped (databases_lists.go).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// DBInflightTTL is how old a heartbeat may be before the row is stale.
const DBInflightTTL = 30 * time.Second

const dbHeartbeatEvery = 5 * time.Second

// dbSlowRead is when a read is logged with its SQL.
const dbSlowRead = time.Second

// dbSQLExcerpt is how much of a logged read's SQL is kept, in bytes.
const dbSQLExcerpt = 500

type dbOpRecord struct {
	kind        string
	statements  []string
	operationID string
	outcome     string
	reason      string
	rows        int64
	version     *uuid.UUID
	attempts    int
	queue, run  time.Duration
	sql         string
}

// dbOutcome classifies a failed write for the log and the metrics.
func dbOutcome(err error) (outcome, reason string) {
	if err == nil {
		return "ok", ""
	}
	reason = err.Error()
	var e *Error
	if errors.As(err, &e) && e.Code != nil {
		reason = e.Code.Error() + ": " + e.Msg
	}
	reason = dbCut(reason, 300) // on a character boundary: Postgres refuses a split one
	switch {
	case errors.Is(err, ErrStale):
		return "conflict", reason
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrNotFound), errors.Is(err, ErrInvalid), errors.Is(err, ErrRateLimited),
		errors.Is(err, ErrOperationReused), errors.Is(err, ErrDatabaseTooLarge), errors.Is(err, ErrNotDatabase),
		errors.Is(err, ErrPaused), errors.Is(err, ErrManaged), errors.Is(err, ErrQuota), errors.Is(err, ErrConflict),
		errors.Is(err, ErrSealed):
		return "refused", reason
	}
	return "error", reason
}

// dbReasonLabel is a bounded label for metrics.
func dbReasonLabel(err error) string {
	var e *Error
	if errors.As(err, &e) && e.Code != nil {
		return e.Code.Error()
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	return "internal"
}

func (s *Service) dbRecordOp(ctx context.Context, a Actor, nodeID uuid.UUID, r dbOpRecord) {
	if s.Hooks.OnDatabaseOp != nil {
		label := ""
		if r.reason != "" {
			label = "internal"
			if i := strings.Index(r.reason, ":"); i > 0 && i < 40 && !strings.Contains(r.reason[:i], " ") {
				label = r.reason[:i]
			}
		}
		s.Hooks.OnDatabaseOp(r.kind, r.outcome, label, r.queue.Seconds(), r.run.Seconds())
	}
	var tokenID *uuid.UUID
	if a.Scope != nil {
		tokenID = &a.Scope.TokenID
	}
	var excerpt *string
	if r.sql != "" {
		// Cut on a character boundary: text split inside a UTF-8 sequence
		// fails the insert, and the slow or failed read drops out of the log.
		x := dbCut(r.sql, dbSQLExcerpt)
		excerpt = &x
	}
	var reason *string
	if r.reason != "" {
		reason = &r.reason
	}
	var opID *string
	if r.operationID != "" {
		opID = &r.operationID
	}
	if r.statements == nil {
		r.statements = []string{}
	}
	// Writes are checked against the log caps when planned; a registry
	// change or a replay logs names it was sent or found: cut to the caps.
	r.statements = dbClipNames(r.statements)
	_, err := s.DB.Exec(ctx, `INSERT INTO database_operations (id, node_id, kind, actor_id, token_name, channel, statements, operation_id,
			outcome, reason, rows_changed, version_id, attempts, queue_ms, duration_ms, sql_excerpt)
		SELECT $1,$2,$3,$4,(SELECT name FROM api_tokens WHERE id = $5),$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16
		WHERE EXISTS (SELECT 1 FROM nodes WHERE id = $2)`,
		newID(), nodeID, r.kind, a.userID(), tokenID, channelOr(a.Channel), r.statements, opID, r.outcome, reason, r.rows, r.version,
		r.attempts, r.queue.Milliseconds(), r.run.Milliseconds(), excerpt)
	if err != nil && ctx.Err() == nil {
		s.Log.Warn("databases: record operation", "err", err)
	}
}

// dbNoteRead counts a read (per database and hour) and logs it when it was
// slow or failed.
func (s *Service) dbNoteRead(ctx context.Context, a Actor, nodeID uuid.UUID, took time.Duration, sql string, err error) {
	ctx = context.WithoutCancel(ctx)
	failed := 0
	if err != nil {
		failed = 1
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	if s.Hooks.OnDatabaseRead != nil {
		s.Hooks.OnDatabaseRead(outcome, took.Seconds())
	}
	if a.scriptRun() {
		return // a script run's reads are counted on the run only (R1, as emitNow)
	}
	if _, xerr := s.DB.Exec(ctx, `INSERT INTO database_read_stats (node_id, hour, reads, errors, duration_ms)
		SELECT $1, date_trunc('hour', now()), 1, $2, $3 WHERE EXISTS (SELECT 1 FROM nodes WHERE id = $1)
		ON CONFLICT (node_id, hour) DO UPDATE SET reads = database_read_stats.reads + 1,
			errors = database_read_stats.errors + EXCLUDED.errors, duration_ms = database_read_stats.duration_ms + EXCLUDED.duration_ms`,
		nodeID, failed, took.Milliseconds()); xerr != nil {
		s.Log.Warn("databases: count read", "err", xerr)
	}
	if err != nil || took >= dbSlowRead {
		o, reason := "ok", ""
		if err != nil {
			o, reason = dbOutcome(err)
			if o == "conflict" {
				o = "error"
			}
		}
		s.dbRecordOp(ctx, a, nodeID, dbOpRecord{kind: "query", outcome: o, reason: reason, run: took, sql: sql})
	}
}

var dbReplica = sync.OnceValue(func() string {
	h, _ := os.Hostname()
	return fmt.Sprintf("%s/%d", h, os.Getpid())
})

// dbInflight records work waiting for or holding a private copy, visible
// to every replica, kept alive by a heartbeat until done.
func (s *Service) dbInflight(ctx context.Context, a Actor, nodeID uuid.UUID, kind string, names []string) (setState func(string), done func()) {
	ctx = context.WithoutCancel(ctx)
	id := newID()
	if names == nil {
		names = []string{}
	}
	names = dbClipNames(names)
	if _, err := s.DB.Exec(ctx, `INSERT INTO database_inflight (id, node_id, kind, state, actor_id, channel, statements, replica)
		VALUES ($1,$2,$3,'queued',$4,$5,$6,$7)`, id, nodeID, kind, a.userID(), channelOr(a.Channel), names, dbReplica()); err != nil {
		s.Log.Warn("databases: record in-flight", "err", err)
	}
	state := "queued"
	if s.Hooks.OnDatabaseInflight != nil {
		s.Hooks.OnDatabaseInflight(state, 1)
	}
	var mu sync.Mutex
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(dbHeartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				_, _ = s.DB.Exec(ctx, `UPDATE database_inflight SET heartbeat_at = now() WHERE id = $1`, id)
			}
		}
	}()
	setState = func(st string) {
		mu.Lock()
		defer mu.Unlock()
		if s.Hooks.OnDatabaseInflight != nil {
			s.Hooks.OnDatabaseInflight(state, -1)
			s.Hooks.OnDatabaseInflight(st, 1)
		}
		state = st
		_, _ = s.DB.Exec(ctx, `UPDATE database_inflight SET state = $2, heartbeat_at = now() WHERE id = $1`, id, st)
	}
	var once sync.Once
	done = func() {
		once.Do(func() {
			close(stop)
			mu.Lock()
			if s.Hooks.OnDatabaseInflight != nil {
				s.Hooks.OnDatabaseInflight(state, -1)
			}
			mu.Unlock()
			_, _ = s.DB.Exec(ctx, `DELETE FROM database_inflight WHERE id = $1`, id)
		})
	}
	return setState, done
}

// ReapDatabases deletes stale in-flight rows and operations past retention.
func (s *Service) ReapDatabases(ctx context.Context, retention time.Duration) (int64, error) {
	tag, err := s.DB.Exec(ctx, `DELETE FROM database_inflight WHERE heartbeat_at < now() - make_interval(secs => $1)`, DBInflightTTL.Seconds())
	if err != nil {
		return 0, err
	}
	n := tag.RowsAffected()
	if retention <= 0 {
		return n, nil
	}
	tag, err = s.DB.Exec(ctx, `DELETE FROM database_operations WHERE at < now() - make_interval(secs => $1)`, retention.Seconds())
	if err != nil {
		return n, err
	}
	n += tag.RowsAffected()
	tag, err = s.DB.Exec(ctx, `DELETE FROM database_read_stats WHERE hour < now() - make_interval(secs => $1)`, retention.Seconds())
	if err != nil {
		return n, err
	}
	n += tag.RowsAffected()
	m, err := s.ReapDatabaseResults(ctx, s.DatabaseResultRetention)
	return n + m, err
}

// ReapDatabaseResults drops the stored results (replays) of commits older
// than retention; the commit rows (the change log, the operation_id
// record) stay, and a replay then says its result expired.
func (s *Service) ReapDatabaseResults(ctx context.Context, retention time.Duration) (int64, error) {
	if retention <= 0 {
		return 0, nil
	}
	tag, err := s.DB.Exec(ctx, `UPDATE database_commits SET result = NULL
		WHERE result IS NOT NULL AND created_at < now() - make_interval(secs => $1)`, retention.Seconds())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ---- admin reads ----
//
// Every admin list pages under a row cap and a byte cap (dbPage) and gives
// a cursor where it stopped (next_cursor; null: the list is whole), and
// holds a list slot until its response is written (databases_lists.go).

// DBAdminRow is one database in the admin list.
type DBAdminRow struct {
	NodeID         uuid.UUID  `json:"node_id"`
	Name           string     `json:"name"`
	Path           string     `json:"path"`
	Size           int64      `json:"size"`
	HeadVersionID  *uuid.UUID `json:"head_version_id"`
	Seq            int64      `json:"seq"`
	CommitsHour    int64      `json:"commits_hour"`
	CommitsDay     int64      `json:"commits_day"`
	ReadsHour      int64      `json:"reads_hour"`
	ReadsDay       int64      `json:"reads_day"`
	ConflictsDay   int64      `json:"conflicts_day"`
	ErrorsDay      int64      `json:"errors_day"`
	QueueMSDay     int64      `json:"queue_ms_day"`
	TxnMSDay       int64      `json:"transaction_ms_day"`
	LastWriter     *UserRef   `json:"last_writer"`
	LastCommitAt   *time.Time `json:"last_commit_at"`
	InflightNow    int64      `json:"inflight_now"`
	HotScore       float64    `json:"hot_score"`
	EditorsEditRow bool       `json:"editors_edit_rows"`
	Protected      bool       `json:"protected"`
	// Versions and VersionBytes: the file's ready versions, and the bytes
	// they hold counted the way quotas count them (each object once: a
	// restore shares the object it restores). Every commit is a version and
	// none is dropped until the file is deleted forever.
	Versions     int64 `json:"versions"`
	VersionBytes int64 `json:"version_bytes"`
}

// DBAdminList is a page of the admin list; NextCursor continues it.
type DBAdminList struct {
	Items      []DBAdminRow `json:"items"`
	NextCursor *string      `json:"next_cursor"`
}

// AdminDatabases lists every database the drive has worked on, with
// activity. sort: name | size | commits | reads | conflicts | errors |
// last_commit | hot (default). cursor: a NextCursor (an offset in the sort).
func (s *Service) AdminDatabases(ctx context.Context, a Actor, q, sort string, limit int, cursor string) (*DBAdminList, error) {
	// The switch first: while the feature is off every database route is
	// a 404, for admins and others alike.
	if err := s.dbOn(); err != nil {
		return nil, err
	}
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	offset, err := dbParseIntCursor(cursor)
	if err != nil {
		return nil, err
	}
	release, err := s.dbListSlot(ctx, a)
	if err != nil {
		return nil, err
	}
	defer release()
	limit = dbClampLimit(limit, 200, 500)
	rows, err := s.adminDatabaseRows(ctx, q, sort, limit+1, offset, nil)
	if err != nil {
		return nil, err
	}
	out := &DBAdminList{Items: []DBAdminRow{}}
	page := dbPage{rows: limit, bytes: s.dbListBytes()}
	for _, r := range rows {
		r.Path = s.namePath(ctx, r.NodeID)
		if !page.fits(r) {
			break
		}
		out.Items = append(out.Items, r)
	}
	if page.full {
		out.NextCursor = ptr(strconv.FormatInt(offset+int64(len(out.Items)), 10))
	}
	return out, nil
}

// adminDatabaseRows reads at most limit rows of the admin list from offset
// (only node's, when node is set), without their paths.
func (s *Service) adminDatabaseRows(ctx context.Context, q, sort string, limit int, offset int64, node *uuid.UUID) ([]DBAdminRow, error) {
	order := map[string]string{
		"name": "name", "size": "size DESC", "commits": "commits_day DESC", "reads": "reads_day DESC",
		"conflicts": "conflicts_day DESC", "errors": "errors_day DESC", "last_commit": "last_commit_at DESC NULLS LAST",
		"hot": "hot_score DESC, last_commit_at DESC NULLS LAST", "": "hot_score DESC, last_commit_at DESC NULLS LAST",
		"versions": "version_bytes DESC",
	}[sort]
	if order == "" {
		return nil, errf(ErrInvalid, "sort is one of name, size, versions, commits, reads, conflicts, errors, last_commit, hot")
	}
	rows, err := s.DB.Query(ctx, `WITH known AS (
			SELECT node_id FROM databases UNION SELECT DISTINCT node_id FROM database_operations UNION SELECT node_id FROM database_read_stats
		), ops AS (
			SELECT node_id,
				count(*) FILTER (WHERE outcome = 'committed' AND at > now() - interval '1 hour') AS commits_hour,
				count(*) FILTER (WHERE outcome = 'committed') AS commits_day,
				count(*) FILTER (WHERE outcome = 'conflict') AS conflicts_day,
				count(*) FILTER (WHERE outcome = 'error') AS errors_day,
				coalesce(sum(queue_ms), 0) AS queue_ms, coalesce(sum(duration_ms) FILTER (WHERE kind <> 'query'), 0) AS txn_ms,
				count(*) FILTER (WHERE outcome = 'committed' AND at > now() - interval '1 hour') * 1.0
				  + count(*) FILTER (WHERE outcome = 'conflict' AND at > now() - interval '1 hour') * 5.0
				  + coalesce(sum(queue_ms + duration_ms) FILTER (WHERE at > now() - interval '1 hour'), 0) / 1000.0 AS hot
			FROM database_operations WHERE at > now() - interval '1 day' GROUP BY node_id
		), reads AS (
			SELECT node_id, coalesce(sum(reads) FILTER (WHERE hour >= date_trunc('hour', now())), 0) AS reads_hour, sum(reads) AS reads_day
			FROM database_read_stats WHERE hour > now() - interval '1 day' GROUP BY node_id
		), last AS (
			SELECT DISTINCT ON (node_id) node_id, actor_id, created_at FROM database_commits ORDER BY node_id, seq DESC
		), vers AS (
			SELECT v.node_id, count(*) AS n,
				coalesce(sum(v.size) FILTER (WHERE v.first_of_object), 0) AS bytes
			FROM (SELECT node_id, size, row_number() OVER (PARTITION BY object_key ORDER BY number) = 1 AS first_of_object
			      FROM versions WHERE status = 'ready' AND node_id IN (SELECT node_id FROM known)) v GROUP BY v.node_id
		), live AS (
			SELECT node_id, count(*) AS n FROM database_inflight WHERE heartbeat_at > now() - make_interval(secs => $3) GROUP BY node_id
		)
		SELECT * FROM (
			SELECT n.id, n.name, n.size, n.current_version_id, coalesce(d.seq, 0) AS seq,
				coalesce(o.commits_hour, 0) AS commits_hour, coalesce(o.commits_day, 0) AS commits_day,
				coalesce(r.reads_hour, 0) AS reads_hour, coalesce(r.reads_day, 0) AS reads_day,
				coalesce(o.conflicts_day, 0) AS conflicts_day, coalesce(o.errors_day, 0) AS errors_day,
				coalesce(o.queue_ms, 0) AS queue_ms, coalesce(o.txn_ms, 0) AS txn_ms,
				l.actor_id, u.name AS writer, l.created_at AS last_commit_at, coalesce(lv.n, 0) AS inflight,
				coalesce(o.hot, 0) + coalesce(lv.n, 0) * 2.0 AS hot_score, coalesce(d.editors_edit_rows, false) AS editors,
				coalesce(d.protected, false) OR EXISTS (SELECT 1 FROM database_statements st WHERE st.node_id = n.id) AS protected,
				coalesce(vs.n, 0) AS versions, coalesce(vs.bytes, 0) AS version_bytes
			FROM known k JOIN nodes n ON n.id = k.node_id AND n.trashed_at IS NULL
			LEFT JOIN databases d ON d.node_id = n.id LEFT JOIN ops o ON o.node_id = n.id LEFT JOIN reads r ON r.node_id = n.id
			LEFT JOIN last l ON l.node_id = n.id LEFT JOIN users u ON u.id = l.actor_id LEFT JOIN live lv ON lv.node_id = n.id
			LEFT JOIN vers vs ON vs.node_id = n.id
			WHERE ($1 = '' OR n.name ILIKE '%' || $1 || '%') AND ($4::uuid IS NULL OR n.id = $4)
		) x ORDER BY `+order+`, id LIMIT $2 OFFSET $5`, strings.TrimSpace(q), limit, DBInflightTTL.Seconds(), node, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DBAdminRow{}
	for rows.Next() {
		var r DBAdminRow
		var writerID *uuid.UUID
		var writer *string
		if err := rows.Scan(&r.NodeID, &r.Name, &r.Size, &r.HeadVersionID, &r.Seq, &r.CommitsHour, &r.CommitsDay, &r.ReadsHour, &r.ReadsDay,
			&r.ConflictsDay, &r.ErrorsDay, &r.QueueMSDay, &r.TxnMSDay, &writerID, &writer, &r.LastCommitAt, &r.InflightNow, &r.HotScore, &r.EditorsEditRow,
			&r.Protected, &r.Versions, &r.VersionBytes); err != nil {
			return nil, err
		}
		if writerID != nil && writer != nil {
			r.LastWriter = &UserRef{ID: *writerID, Name: *writer}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DBInflightRow is work running or queued now.
type DBInflightRow struct {
	ID          uuid.UUID `json:"id"`
	NodeID      uuid.UUID `json:"node_id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	State       string    `json:"state"`
	Actor       *UserRef  `json:"actor"`
	Channel     string    `json:"channel"`
	Statements  []string  `json:"statements"`
	Replica     string    `json:"replica"`
	StartedAt   time.Time `json:"started_at"`
	HeartbeatAt time.Time `json:"heartbeat_at"`
	AgeMS       int64     `json:"age_ms"`
}

// DBInflight is the "open now" view: live rows on every replica (a page of
// them: NextCursor continues it), and the cap.
type DBInflight struct {
	Items            []DBInflightRow `json:"items"`
	NextCursor       *string         `json:"next_cursor"`
	CopiesPerReplica int             `json:"copies_per_replica"`
	QueuePerReplica  int             `json:"queue_per_replica"`
	Replicas         map[string]int  `json:"running_by_replica"`
}

func (s *Service) AdminDatabaseInflight(ctx context.Context, a Actor, limit int, cursor string) (*DBInflight, error) {
	// The switch first: while the feature is off every database route is
	// a 404, for admins and others alike.
	if err := s.dbOn(); err != nil {
		return nil, err
	}
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	offset, err := dbParseIntCursor(cursor)
	if err != nil {
		return nil, err
	}
	release, err := s.dbListSlot(ctx, a)
	if err != nil {
		return nil, err
	}
	defer release()
	limit = dbClampLimit(limit, 200, 500)
	out := &DBInflight{Items: []DBInflightRow{}, CopiesPerReplica: s.Databases.Limits.Copies, QueuePerReplica: s.Databases.Limits.Queue, Replicas: map[string]int{}}
	// Running per replica: one row per replica, whatever the page holds.
	reps, err := s.DB.Query(ctx, `SELECT replica, count(*) FROM database_inflight
		WHERE state = 'running' AND heartbeat_at > now() - make_interval(secs => $1) GROUP BY replica ORDER BY replica LIMIT 1000`, DBInflightTTL.Seconds())
	if err != nil {
		return nil, err
	}
	for reps.Next() {
		var r string
		var n int
		if err := reps.Scan(&r, &n); err != nil {
			reps.Close()
			return nil, err
		}
		out.Replicas[r] = n
	}
	reps.Close()
	if err := reps.Err(); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT f.id, f.node_id, n.name, f.kind, f.state, f.actor_id, u.name, f.channel, f.statements[1:$4], f.replica,
			f.started_at, f.heartbeat_at, (extract(epoch FROM now() - f.started_at) * 1000)::bigint
		FROM database_inflight f JOIN nodes n ON n.id = f.node_id LEFT JOIN users u ON u.id = f.actor_id
		WHERE f.heartbeat_at > now() - make_interval(secs => $1) ORDER BY f.started_at, f.id LIMIT $2 OFFSET $3`,
		DBInflightTTL.Seconds(), limit+1, offset, dbLogMaxNames+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := dbPage{rows: limit, bytes: s.dbListBytes()}
	for rows.Next() {
		var r DBInflightRow
		var aid *uuid.UUID
		var an *string
		if err := rows.Scan(&r.ID, &r.NodeID, &r.Name, &r.Kind, &r.State, &aid, &an, &r.Channel, &r.Statements, &r.Replica,
			&r.StartedAt, &r.HeartbeatAt, &r.AgeMS); err != nil {
			return nil, err
		}
		if aid != nil && an != nil {
			r.Actor = &UserRef{ID: *aid, Name: *an}
		}
		r.Statements = dbClipNames(r.Statements)
		if !page.fits(r) {
			break
		}
		out.Items = append(out.Items, r)
	}
	if page.full {
		out.NextCursor = ptr(strconv.FormatInt(offset+int64(len(out.Items)), 10))
	}
	return out, rows.Err()
}

// DBOperationRow is one entry of the operations log.
type DBOperationRow struct {
	ID          uuid.UUID  `json:"id"`
	NodeID      uuid.UUID  `json:"node_id"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Actor       *UserRef   `json:"actor"`
	ActorKind   string     `json:"actor_kind"`
	TokenName   *string    `json:"token_name"`
	Channel     string     `json:"channel"`
	Statements  []string   `json:"statements"`
	OperationID *string    `json:"operation_id"`
	Outcome     string     `json:"outcome"`
	Reason      *string    `json:"reason"`
	Rows        int64      `json:"rows_changed"`
	VersionID   *uuid.UUID `json:"version_id"`
	Attempts    int        `json:"attempts"`
	QueueMS     int        `json:"queue_ms"`
	DurationMS  int        `json:"duration_ms"`
	SQL         *string    `json:"sql_excerpt"`
	At          time.Time  `json:"at"`
}

// DBOperationFilter narrows the log.
type DBOperationFilter struct {
	NodeID  *uuid.UUID
	ActorID *uuid.UUID
	Kind    string
	Outcome string
	Since   *time.Time
	Until   *time.Time
	Before  *time.Time // paging by time: older than this
	Cursor  string     // paging: a NextCursor (older than its entry)
	Limit   int
}

// DBOperationList is a page of the operations log, newest first.
type DBOperationList struct {
	Items      []DBOperationRow `json:"items"`
	NextCursor *string          `json:"next_cursor"`
}

func (s *Service) AdminDatabaseOperations(ctx context.Context, a Actor, f DBOperationFilter) (*DBOperationList, error) {
	// The switch first: while the feature is off every database route is
	// a 404, for admins and others alike.
	if err := s.dbOn(); err != nil {
		return nil, err
	}
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	release, err := s.dbListSlot(ctx, a)
	if err != nil {
		return nil, err
	}
	defer release()
	f.Limit = dbClampLimit(f.Limit, 100, 500)
	items, next, err := s.dbOperations(ctx, f, s.dbListBytes())
	if err != nil {
		return nil, err
	}
	return &DBOperationList{Items: items, NextCursor: next}, nil
}

// dbOperations reads one page of the operations log (f.Limit rows at most,
// in bytes), newest first, and the cursor past it (nil: no more).
func (s *Service) dbOperations(ctx context.Context, f DBOperationFilter, bytes int) ([]DBOperationRow, *string, error) {
	cAt, cID, err := dbParseTimeCursor(f.Cursor)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT o.id, o.node_id, n.name, o.kind, o.actor_id, u.name, coalesce(u.kind, ''), o.token_name, o.channel,
			o.statements[1:$11], o.operation_id, o.outcome, o.reason, o.rows_changed, o.version_id, o.attempts, o.queue_ms, o.duration_ms, o.sql_excerpt, o.at
		FROM database_operations o JOIN nodes n ON n.id = o.node_id LEFT JOIN users u ON u.id = o.actor_id
		WHERE ($1::uuid IS NULL OR o.node_id = $1) AND ($2::uuid IS NULL OR o.actor_id = $2)
		  AND ($3 = '' OR o.kind = $3) AND ($4 = '' OR o.outcome = $4)
		  AND ($5::timestamptz IS NULL OR o.at >= $5) AND ($6::timestamptz IS NULL OR o.at <= $6) AND ($7::timestamptz IS NULL OR o.at < $7)
		  AND ($9::timestamptz IS NULL OR (o.at, o.id) < ($9, $10::uuid))
		ORDER BY o.at DESC, o.id DESC LIMIT $8`, f.NodeID, f.ActorID, f.Kind, f.Outcome, f.Since, f.Until, f.Before, f.Limit+1, cAt, cID, dbLogMaxNames+1)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := []DBOperationRow{}
	page := dbPage{rows: f.Limit, bytes: bytes}
	for rows.Next() {
		var r DBOperationRow
		var aid *uuid.UUID
		var an *string
		if err := rows.Scan(&r.ID, &r.NodeID, &r.Name, &r.Kind, &aid, &an, &r.ActorKind, &r.TokenName, &r.Channel, &r.Statements, &r.OperationID,
			&r.Outcome, &r.Reason, &r.Rows, &r.VersionID, &r.Attempts, &r.QueueMS, &r.DurationMS, &r.SQL, &r.At); err != nil {
			return nil, nil, err
		}
		if aid != nil && an != nil {
			r.Actor = &UserRef{ID: *aid, Name: *an}
		}
		r.Statements = dbClipNames(r.Statements)
		if !page.fits(r) {
			break
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *string
	if page.full && len(out) > 0 {
		last := out[len(out)-1]
		next = ptr(dbTimeCursor(last.At, last.ID))
	}
	return out, next, nil
}

// DBAdminDetail is one database's drill-down. Each section is one page
// (at most dbAdminSection rows in a quarter of the list byte cap); Next
// holds each section's cursor where it stopped (null: it is whole), sent
// back as <section>_cursor for that section's next page.
type DBAdminDetail struct {
	Row        *DBAdminRow      `json:"database"`
	Operations []DBOperationRow `json:"operations"`
	Changes    []DBChange       `json:"changes"`
	Statements []DBStatement    `json:"statements"`
	Deliveries []DBDelivery     `json:"deliveries"`
	Next       DBAdminNext      `json:"next"`
}

// DBAdminNext holds the drill-down sections' cursors.
type DBAdminNext struct {
	Operations *string `json:"operations"`
	Changes    *string `json:"changes"`
	Statements *string `json:"statements"`
	Deliveries *string `json:"deliveries"`
}

// DBAdminCursors are the drill-down sections' cursors a client sent.
type DBAdminCursors struct {
	Operations, Changes, Statements, Deliveries string
}

// DBDelivery is a webhook delivery of one of the database's events.
type DBDelivery struct {
	Delivery
	WebhookID  uuid.UUID `json:"webhook_id"`
	WebhookURL string    `json:"webhook_url"`
	Seq        *int64    `json:"seq"`
}

func (s *Service) AdminDatabase(ctx context.Context, a Actor, nodeID uuid.UUID, cur DBAdminCursors) (*DBAdminDetail, error) {
	// The switch first: while the feature is off every database route is
	// a 404, for admins and others alike.
	if err := s.dbOn(); err != nil {
		return nil, err
	}
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	changesBefore, err := dbParseIntCursor(cur.Changes)
	if err != nil {
		return nil, err
	}
	dAt, dID, err := dbParseTimeCursor(cur.Deliveries)
	if err != nil {
		return nil, err
	}
	var name string
	if err := s.DB.QueryRow(ctx, `SELECT name FROM nodes WHERE id = $1`, nodeID).Scan(&name); err != nil {
		return nil, ErrNotFound
	}
	release, err := s.dbListSlot(ctx, a)
	if err != nil {
		return nil, err
	}
	defer release()
	section := s.dbListBytes() / 4
	d := &DBAdminDetail{}
	if rows, err := s.adminDatabaseRows(ctx, "", "name", 1, 0, &nodeID); err != nil {
		return nil, err
	} else if len(rows) == 1 {
		d.Row = &rows[0]
	} else {
		d.Row = &DBAdminRow{NodeID: nodeID, Name: name}
	}
	d.Row.Path = s.namePath(ctx, nodeID)
	if d.Operations, d.Next.Operations, err = s.dbOperations(ctx, DBOperationFilter{NodeID: &nodeID, Limit: dbAdminSection, Cursor: cur.Operations}, section); err != nil {
		return nil, err
	}
	changes, next, more, err := s.dbChanges(ctx, nodeID, changesBefore, dbAdminSection, section, true)
	if err != nil {
		return nil, err
	}
	if d.Changes = changes; more {
		d.Next.Changes = ptr(strconv.FormatInt(next, 10))
	}
	if d.Statements, d.Next.Statements, err = s.dbStatementsPage(ctx, nodeID, cur.Statements, section); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT d.id, d.event_id, e.type, d.status, d.attempts, d.response_code, left(d.last_error, 1000), d.created_at, d.delivered_at,
			w.id, w.url, (e.data->>'seq')::bigint
		FROM webhook_deliveries d JOIN events e ON e.id = d.event_id JOIN webhooks w ON w.id = d.webhook_id
		WHERE e.node_id = $1 AND e.type IN ('database.committed', 'database.replaced')
		  AND ($3::timestamptz IS NULL OR (d.created_at, d.id) < ($3, $4::uuid))
		ORDER BY d.created_at DESC, d.id DESC LIMIT $2`, nodeID, dbAdminSection+1, dAt, dID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	d.Deliveries = []DBDelivery{}
	page := dbPage{rows: dbAdminSection, bytes: section}
	for rows.Next() {
		var x DBDelivery
		if err := rows.Scan(&x.ID, &x.EventID, &x.EventType, &x.Status, &x.Attempts, &x.ResponseCode, &x.LastError, &x.CreatedAt, &x.DeliveredAt,
			&x.WebhookID, &x.WebhookURL, &x.Seq); err != nil {
			return nil, err
		}
		if x.LastError != nil {
			x.LastError = ptr(dbCut(*x.LastError, 1000))
		}
		if !page.fits(x) {
			break
		}
		d.Deliveries = append(d.Deliveries, x)
	}
	if page.full && len(d.Deliveries) > 0 {
		last := d.Deliveries[len(d.Deliveries)-1]
		d.Next.Deliveries = ptr(dbTimeCursor(last.CreatedAt, last.ID))
	}
	return d, rows.Err()
}

// dbStatementsPage reads registered statements by name after cursor, at
// most dbAdminSection in bytes, and the cursor past them (nil: no more).
func (s *Service) dbStatementsPage(ctx context.Context, nodeID uuid.UUID, cursor string, bytes int) ([]DBStatement, *string, error) {
	rows, err := s.DB.Query(ctx, `SELECT st.name, st.sql, st.description, st.params, st.internal, st.updated_by, u.name, st.updated_at
		FROM database_statements st LEFT JOIN users u ON u.id = st.updated_by WHERE st.node_id = $1 AND st.name > $2 ORDER BY st.name LIMIT $3`,
		nodeID, cursor, dbAdminSection+1)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := []DBStatement{}
	page := dbPage{rows: dbAdminSection, bytes: bytes}
	for rows.Next() {
		var st DBStatement
		var by *uuid.UUID
		var name *string
		if err := rows.Scan(&st.Name, &st.SQL, &st.Description, &st.Params, &st.Internal, &by, &name, &st.UpdatedAt); err != nil {
			return nil, nil, err
		}
		if by != nil && name != nil {
			st.UpdatedBy = &UserRef{ID: *by, Name: *name}
		}
		if !page.fits(st) {
			break
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *string
	if page.full && len(out) > 0 {
		next = ptr(out[len(out)-1].Name)
	}
	return out, next, nil
}
