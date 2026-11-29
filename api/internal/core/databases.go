package core

// Databases: SQLite files the drive reads and writes (docs/databases.md).
// A database is an ordinary file node. Reads run on an immutable, validated
// copy of a version; writes run on a private copy and publish the result as
// a new version only if the head has not moved (compare-and-swap in the
// transaction that moves it, under the node row lock uploads take).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// DatabaseLimits bound the feature (DRIVE_DATABASES_* in config).
type DatabaseLimits struct {
	MaxBytes       int64
	Statement      time.Duration
	Transaction    time.Duration
	MaxRows        int
	MaxResultBytes int
	MaxStatements  int
	MaxParamsBytes int
	// MaxBulk: statement executions one transaction may run, param sets
	// and operation steps counted (the set-based write budget).
	MaxBulk     int
	Copies      int           // writes (private copies) at once, per process
	Reads       int           // reads at once, per process
	WorkerBytes int64         // memory of one database worker process
	Queue       int           // callers that may wait for one
	QueueWait   time.Duration // how long they wait
	Retries     int           // re-runs of an unpinned transaction that lost the race
	CacheBytes  int64         // validated version files kept for reads
	TempDir     string        // where the process's private directory goes
	ListBytes   int           // the most one list response (change log, monitor) holds; 0: 1 MiB (databases_lists.go)
}

// DefaultDatabaseLimits are the documented defaults.
func DefaultDatabaseLimits() DatabaseLimits {
	return DatabaseLimits{MaxBytes: 64 << 20, Statement: 5 * time.Second, Transaction: 15 * time.Second,
		MaxRows: 1000, MaxResultBytes: 4 << 20, MaxStatements: 100, MaxParamsBytes: 256 << 10, MaxBulk: 5000,
		Copies: 2, Reads: 3, WorkerBytes: sqlexec.DefaultWorkerBytes, Queue: 16, QueueWait: 10 * time.Second, Retries: 3, CacheBytes: 256 << 20}
}

// Databases is the feature's per-process state; Service.Databases is nil
// when DRIVE_DATABASES is off.
type Databases struct {
	Limits DatabaseLimits
	dir    string
	copies *dbGate
	reads  *dbGate
	cache  *dbCache
	exec   *sqlexec.Runner
	// lists: the change log and the admin monitor's lists, their own small
	// gate (no worker, but each holds a page of up to ListBytes until its
	// response is written): reading logs never takes a read slot, and at
	// most dbListSlots pages are in memory at once (databases_lists.go).
	lists *dbGate
	// BeforePublish, when set, runs after a transaction's SQL and before
	// its compare-and-swap (tests race other writers in between).
	BeforePublish func(nodeID uuid.UUID, attempt int)
	// BeforeCreate, when set, runs in a create's transaction after it has
	// claimed its operation id (tests race two of the same create).
	BeforeCreate func(operationID string)
}

const dbDirPrefix = "drive-databases-"

// NewDatabases makes the private directory (0700) and removes ones left by
// processes that are gone.
func NewDatabases(l DatabaseLimits) (*Databases, error) {
	def := DefaultDatabaseLimits()
	if l.MaxBytes <= 0 {
		l.MaxBytes = def.MaxBytes
	}
	if l.Statement <= 0 {
		l.Statement = def.Statement
	}
	if l.Transaction <= 0 {
		l.Transaction = def.Transaction
	}
	if l.MaxRows <= 0 {
		l.MaxRows = def.MaxRows
	}
	if l.MaxResultBytes <= 0 {
		l.MaxResultBytes = def.MaxResultBytes
	}
	if l.MaxStatements <= 0 {
		l.MaxStatements = def.MaxStatements
	}
	if l.MaxBulk <= 0 {
		l.MaxBulk = def.MaxBulk
	}
	if l.MaxParamsBytes <= 0 {
		l.MaxParamsBytes = def.MaxParamsBytes
	}
	if l.Copies <= 0 {
		l.Copies = def.Copies
	}
	if l.Reads <= 0 {
		l.Reads = def.Reads
	}
	if l.WorkerBytes <= 0 {
		l.WorkerBytes = def.WorkerBytes
	}
	switch {
	case l.Queue < 0:
		l.Queue = 0 // no queue: busy at once
	case l.Queue == 0:
		l.Queue = def.Queue
	}
	if l.QueueWait <= 0 {
		l.QueueWait = def.QueueWait
	}
	switch {
	case l.Retries < 0:
		l.Retries = 0
	case l.Retries == 0:
		l.Retries = def.Retries
	}
	if l.CacheBytes <= 0 {
		l.CacheBytes = def.CacheBytes
	}
	base := l.TempDir
	if base == "" {
		base = os.TempDir()
	}
	removeStaleDBDirs(base)
	dir, err := os.MkdirTemp(base, dbDirPrefix+strconv.Itoa(os.Getpid())+"-")
	if err != nil {
		return nil, fmt.Errorf("databases: private directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	cacheDir := filepath.Join(dir, "versions")
	if err := os.Mkdir(cacheDir, 0o700); err != nil {
		return nil, err
	}
	// Every SQL job runs in a worker process, one per held slot: at most
	// Copies + Reads workers, each within WorkerBytes (docs/databases.md,
	// "Memory and time"). A reply holds at most MaxResultBytes of rows.
	run, err := sqlexec.New(sqlexec.Config{Dir: dir, WorkerBytes: l.WorkerBytes, MaxReply: int64(l.MaxResultBytes) + 4<<20})
	if err != nil {
		return nil, err
	}
	// The sandbox is all or nothing (docs/databases.md, "The worker
	// sandbox"): the drive's own /proc closed to workers, then a real
	// worker shows every layer in force, or the feature does not start
	// (a *sqlexec.SandboxError names what is missing).
	if err := sqlexec.HardenParent(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, &sqlexec.SandboxError{Layers: []string{sqlexec.LayerDumpable}, Detail: err.Error()}
	}
	if _, err := run.CheckSandbox(context.Background()); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if l.ListBytes <= 0 {
		l.ListBytes = dbDefaultListBytes
	}
	lists := newDBGate(dbListSlots, 4*max(l.Queue, 1), l.QueueWait)
	lists.perKey = dbListSlotsShare
	return &Databases{Limits: l, dir: dir, exec: run, lists: lists,
		copies: newDBGate(l.Copies, l.Queue, l.QueueWait),
		reads:  newDBGate(l.Reads, 4*max(l.Queue, 1), l.QueueWait),
		cache:  &dbCache{dir: cacheDir, max: l.CacheBytes, m: map[uuid.UUID]*dbCacheEntry{}}}, nil
}

// Close removes the private directory.
func (d *Databases) Close() error {
	if d == nil || d.dir == "" {
		return nil
	}
	return os.RemoveAll(d.dir)
}

// removeStaleDBDirs deletes private directories whose process is gone
// (drive-databases-<pid>-…); other live processes' are left alone.
func removeStaleDBDirs(base string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !strings.HasPrefix(name, dbDirPrefix) {
			continue
		}
		rest := strings.TrimPrefix(name, dbDirPrefix)
		pid, err := strconv.Atoi(rest[:max(0, strings.IndexByte(rest, '-'))])
		if err != nil || pid <= 0 {
			continue
		}
		if pid != os.Getpid() && processExited(pid) {
			_ = os.RemoveAll(filepath.Join(base, name))
		}
	}
}

// dbGate bounds concurrent work, with a bounded queue in front. Each key
// (an actor) also has a share, perKey slots at most: past it the key's
// own calls wait their turn, so one caller can't hold every slot.
type dbGate struct {
	slots   chan struct{}
	waiting atomic.Int32
	queue   int32
	wait    time.Duration
	perKey  int
	mu      sync.Mutex
	keys    map[string]*dbKeySlots
}

type dbKeySlots struct {
	slots   chan struct{}
	refs    int
	waiting bool // one of the key's calls is in the queue
}

func newDBGate(n, queue int, wait time.Duration) *dbGate {
	return &dbGate{slots: make(chan struct{}, n), queue: int32(queue), wait: wait,
		perKey: dbPerKey(n), keys: map[string]*dbKeySlots{}}
}

// dbPerKey is one key's share of n slots: fewer than half, so that one
// caller always leaves at least one slot to the others (1 of 2 or 3, 2 of
// 5), and at least one.
func dbPerKey(n int) int {
	return max(1, (n-1)/2)
}

func errDBBusy() error {
	return &RunRetry{Reason: errf(ErrRateLimited, "the drive is busy with other database work; try again shortly"), Seconds: 2}
}

func errDBBusyYou() error {
	return &RunRetry{Reason: errf(ErrRateLimited, "you already have database work running; try again when it ends"), Seconds: 2}
}

func (g *dbGate) keySlots(key string) (*dbKeySlots, func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	k := g.keys[key]
	if k == nil {
		k = &dbKeySlots{slots: make(chan struct{}, g.perKey)}
		g.keys[key] = k
	}
	k.refs++
	return k, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if k.refs--; k.refs == 0 {
			delete(g.keys, key)
		}
	}
}

// acquire takes a slot for key ("" for none): first one of key's share,
// then one of the gate's. Waiting, for either, counts against the queue,
// and the whole wait is at most g.wait. A key has at most one call
// waiting: its others are refused at once, so one caller (however many
// calls it sends) takes at most one place in the queue.
func (g *dbGate) acquire(ctx context.Context, key string) (func(), error) {
	var t *time.Timer
	timer := func() <-chan time.Time {
		if t == nil {
			t = time.NewTimer(g.wait)
		}
		return t.C
	}
	defer func() {
		if t != nil {
			t.Stop()
		}
	}()
	queued := false
	var k *dbKeySlots
	// enqueue takes a place in the queue; you is true when the refusal is
	// the key's own (it already has a call waiting).
	enqueue := func() (ok, you bool) {
		if queued {
			return true, false
		}
		if k != nil {
			g.mu.Lock()
			busy := k.waiting
			k.waiting = true
			g.mu.Unlock()
			if busy {
				return false, true
			}
		}
		if g.waiting.Add(1) > g.queue {
			g.waiting.Add(-1)
			if k != nil {
				g.mu.Lock()
				k.waiting = false
				g.mu.Unlock()
			}
			return false, false
		}
		queued = true
		return true, false
	}
	dequeue := func() {
		if !queued {
			return
		}
		queued = false
		g.waiting.Add(-1)
		if k != nil {
			g.mu.Lock()
			k.waiting = false
			g.mu.Unlock()
		}
	}
	defer dequeue()
	keyRelease := func() {}
	if key != "" {
		var unref func()
		k, unref = g.keySlots(key)
		select {
		case k.slots <- struct{}{}:
		default:
			if ok, you := enqueue(); !ok {
				unref()
				if you {
					return nil, errDBBusyYou()
				}
				return nil, errDBBusy()
			}
			select {
			case k.slots <- struct{}{}:
			case <-ctx.Done():
				unref()
				return nil, ctx.Err()
			case <-timer():
				unref()
				return nil, errDBBusyYou()
			}
		}
		keyRelease = func() { <-k.slots; unref() }
	}
	release := func() { <-g.slots; keyRelease() }
	select {
	case g.slots <- struct{}{}:
		return release, nil
	default:
	}
	if ok, you := enqueue(); !ok {
		keyRelease()
		if you {
			return nil, errDBBusyYou()
		}
		return nil, errDBBusy()
	}
	select {
	case g.slots <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		keyRelease()
		return nil, ctx.Err()
	case <-timer():
		keyRelease()
		return nil, errDBBusy()
	}
}

// dbHold keeps a request's database slots until its response is written
// (HoldDatabaseSlots): the reply's bytes stay counted against the slots
// while they are still in memory.
type dbHold struct {
	mu  sync.Mutex
	fns []func()
	// held: the gates this request already has a slot of, each with how
	// long the request waited for it (dbGate.takeQueued).
	held map[*dbGate]time.Duration
}

type dbHoldKey struct{}

// HoldDatabaseSlots makes the slots database work takes under ctx stay
// held until done is called (after the response is written).
func HoldDatabaseSlots(ctx context.Context) (context.Context, func()) {
	h := &dbHold{}
	return context.WithValue(ctx, dbHoldKey{}, h), func() {
		h.mu.Lock()
		fns := h.fns
		h.fns = nil
		h.mu.Unlock()
		for _, f := range fns {
			f()
		}
	}
}

// take is acquire for a request's database work. Under a holder
// (HoldDatabaseSlots, every database route and tool) the slot is the
// request's until its response is written, and a slot of g the request
// took before (decoding its body, DecodeDatabaseRequest) is reused, not
// queued for a second time; the release returned is then a no-op. With
// no holder (internal callers, tests) it is acquire.
func (g *dbGate) take(ctx context.Context, key string) (func(), error) {
	h, _ := ctx.Value(dbHoldKey{}).(*dbHold)
	if h == nil {
		return g.acquire(ctx, key)
	}
	h.mu.Lock()
	_, had := h.held[g]
	h.mu.Unlock()
	if had {
		return func() {}, nil
	}
	start := time.Now()
	release, err := g.acquire(ctx, key)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	if h.held == nil {
		h.held = map[*dbGate]time.Duration{}
	}
	h.held[g] = time.Since(start)
	h.fns = append(h.fns, release)
	h.mu.Unlock()
	return func() {}, nil
}

// takeQueued is take, and how long the request waited for its slot of g
// wherever it took it: decoding its body, usually (DecodeDatabaseRequest),
// before this call, which then reuses the slot at once. That is the queue
// time the monitor shows (Admin › Databases). With no holder, or refused,
// it is the wait in this call.
func (g *dbGate) takeQueued(ctx context.Context, key string) (func(), time.Duration, error) {
	start := time.Now()
	release, err := g.take(ctx, key)
	waited := time.Since(start)
	if h, _ := ctx.Value(dbHoldKey{}).(*dbHold); h != nil && err == nil {
		h.mu.Lock()
		if w, ok := h.held[g]; ok {
			waited = w
		}
		h.mu.Unlock()
	}
	return release, waited, err
}

// dbCache keeps validated, immutable files of database versions: reads
// open them read-only, writes copy them.
type dbCache struct {
	mu    sync.Mutex
	dir   string
	max   int64
	total int64
	tick  int64
	m     map[uuid.UUID]*dbCacheEntry
	// failed remembers versions whose file was refused (too large, not a
	// database, quick_check failing): versions never change, so the next
	// read fails at once instead of holding a slot through the whole check
	// again. A check that ran out of time is not remembered (on a busy pod a
	// good file can; refusing it for everyone would be worse than the
	// caller's own slot held again). Entries last dbFailTTL.
	failed map[uuid.UUID]dbCacheFailure
	now    func() time.Time
}

type dbCacheFailure struct {
	err   error
	until time.Time
}

// dbFailTTL is how long a refused version stays refused without being
// checked again; dbFailMax caps how many are remembered.
const (
	dbFailTTL = 5 * time.Minute
	dbFailMax = 1024
)

func (c *dbCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// remember notes that loading id failed with err, when the failure belongs
// to the file (a drive *Error from the size check or the validating worker)
// and not to the caller going away, the blob store or the clock.
func (c *dbCache) remember(ctx context.Context, id uuid.UUID, err error) {
	var de *Error
	if ctx.Err() != nil || !errors.As(err, &de) || errors.Is(de.Code, ErrStatementTimeout) {
		return
	}
	now := c.clock()
	if c.failed == nil {
		c.failed = map[uuid.UUID]dbCacheFailure{}
	}
	if len(c.failed) >= dbFailMax {
		for k, f := range c.failed {
			if !now.Before(f.until) || len(c.failed) >= dbFailMax {
				delete(c.failed, k)
			}
		}
	}
	c.failed[id] = dbCacheFailure{err: err, until: now.Add(dbFailTTL)}
}

type dbCacheEntry struct {
	path  string
	size  int64
	refs  int
	used  int64
	ready chan struct{}
	err   error
}

// get returns the file of version id, loading it with load (which writes a
// validated file at the path it is given) when it isn't cached.
func (c *dbCache) get(ctx context.Context, id uuid.UUID, load func(ctx context.Context, dst string) error) (string, func(), error) {
	c.mu.Lock()
	if f, ok := c.failed[id]; ok {
		if c.clock().Before(f.until) {
			c.mu.Unlock()
			return "", nil, f.err
		}
		delete(c.failed, id)
	}
	e := c.m[id]
	if e == nil {
		e = &dbCacheEntry{path: filepath.Join(c.dir, id.String()+".sqlite"), ready: make(chan struct{})}
		c.m[id] = e
		e.refs++
		c.mu.Unlock()
		tmp := e.path + ".loading-" + randomToken(6)
		err := load(ctx, tmp)
		if err == nil {
			err = os.Rename(tmp, e.path)
		}
		_ = os.Remove(tmp)
		c.mu.Lock()
		if err != nil {
			e.err = err
			delete(c.m, id)
			c.remember(ctx, id, err)
		} else if st, serr := os.Stat(e.path); serr == nil {
			e.size = st.Size()
			c.total += e.size
		}
		close(e.ready)
		c.mu.Unlock()
		if err != nil {
			return "", nil, err
		}
	} else {
		e.refs++
		c.mu.Unlock()
		select {
		case <-e.ready:
		case <-ctx.Done():
			c.release(e)
			return "", nil, ctx.Err()
		}
		if e.err != nil {
			c.release(e)
			return "", nil, e.err
		}
	}
	c.mu.Lock()
	c.tick++
	e.used = c.tick
	c.evict()
	c.mu.Unlock()
	return e.path, func() { c.release(e) }, nil
}

func (c *dbCache) release(e *dbCacheEntry) {
	c.mu.Lock()
	e.refs--
	c.evict()
	c.mu.Unlock()
}

// put adopts a file just validated and published as version id.
func (c *dbCache) put(id uuid.UUID, src string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m[id] != nil {
		return
	}
	e := &dbCacheEntry{path: filepath.Join(c.dir, id.String()+".sqlite"), ready: make(chan struct{})}
	if err := os.Rename(src, e.path); err != nil {
		return
	}
	if st, err := os.Stat(e.path); err == nil {
		e.size = st.Size()
	}
	close(e.ready)
	c.tick++
	e.used = c.tick
	c.m[id] = e
	c.total += e.size
	c.evict()
}

// evict drops the least recently used files nobody has open until the
// cache fits. c.mu is held.
func (c *dbCache) evict() {
	for c.total > c.max {
		var victim uuid.UUID
		var ve *dbCacheEntry
		for id, e := range c.m {
			if e.refs > 0 || e.size == 0 {
				continue
			}
			if ve == nil || e.used < ve.used {
				victim, ve = id, e
			}
		}
		if ve == nil {
			return
		}
		delete(c.m, victim)
		c.total -= ve.size
		_ = os.Remove(ve.path)
	}
}

// ---- nodes and versions ----

var dbExtensions = []string{".sqlite", ".sqlite3", ".db", ".db3"}

// IsDatabaseName reports whether a file name marks a SQLite database.
func IsDatabaseName(name string) bool {
	n := strings.ToLower(name)
	for _, ext := range dbExtensions {
		if strings.HasSuffix(n, ext) {
			return true
		}
	}
	return false
}

func isDatabaseNode(n *Node) bool {
	if n.Kind != "file" {
		return false
	}
	switch strings.ToLower(n.Mime) {
	case "application/vnd.sqlite3", "application/x-sqlite3":
		return true
	}
	return IsDatabaseName(n.Name)
}

func errDatabasesOff() error { return errf(ErrNotFound, "databases are not enabled") }

func (s *Service) dbOn() error {
	if s.Databases == nil {
		return errDatabasesOff()
	}
	return nil
}

// dbManageRight: the manager role (or admin) on the file, or a service with
// manage_databases that can write it.
func dbManageRight(a Actor, c Can) bool {
	return c.Manage || (a.User.IsService() && a.User.Capabilities.ManageDatabases && c.Write)
}

// dbRequire loads a database file and checks the caller's right on it.
func (s *Service) dbRequire(ctx context.Context, a Actor, id uuid.UUID, check func(Can) bool) (*Node, error) {
	if err := s.dbOn(); err != nil {
		return nil, err
	}
	n, err := s.require(ctx, s.DB, a, id, check)
	if err != nil {
		return nil, err
	}
	if !isDatabaseNode(n) {
		return nil, errf(ErrNotDatabase, fmt.Sprintf("“%s” isn't a database (a .sqlite, .sqlite3, .db or .db3 file)", n.Name))
	}
	if n.CurrentVersion == nil {
		return nil, errf(ErrNotDatabase, "the database has no content yet")
	}
	return n, nil
}

type dbVersion struct {
	id   uuid.UUID
	key  string
	size int64
}

// dbVersionOf is the node's current version, or the given one of its own.
func (s *Service) dbVersionOf(ctx context.Context, q querier, nodeID uuid.UUID, versionID *uuid.UUID) (*dbVersion, error) {
	var v dbVersion
	var err error
	if versionID != nil {
		err = q.QueryRow(ctx, `SELECT id, object_key, size FROM versions WHERE id = $1 AND node_id = $2 AND status = 'ready'`,
			*versionID, nodeID).Scan(&v.id, &v.key, &v.size)
	} else {
		err = q.QueryRow(ctx, `SELECT v.id, v.object_key, v.size FROM nodes n JOIN versions v ON v.id = n.current_version_id
			WHERE n.id = $1`, nodeID).Scan(&v.id, &v.key, &v.size)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errf(ErrNotFound, "no such version of this database")
	}
	if err != nil {
		return nil, err
	}
	if v.size > s.Databases.Limits.MaxBytes {
		return nil, errf(ErrDatabaseTooLarge, fmt.Sprintf("the database is %s; the drive works on databases up to %s",
			dbBytes(v.size), dbBytes(s.Databases.Limits.MaxBytes)))
	}
	return &v, nil
}

func (s *Service) dbLimits() sqlitedb.Limits {
	l := s.Databases.Limits
	return sqlitedb.Limits{MaxBytes: l.MaxBytes, Statement: l.Statement, MaxRows: l.MaxRows, MaxResultBytes: l.MaxResultBytes}
}

// dbFile is a cached, validated file of version v.
func (s *Service) dbFile(ctx context.Context, v *dbVersion) (string, func(), error) {
	return s.Databases.cache.get(ctx, v.id, func(ctx context.Context, dst string) error {
		// Fetching and checking together get one transaction's time: the
		// caller holds a slot throughout (docs/databases.md, "Fairness").
		ctx, cancel := context.WithTimeout(ctx, s.Databases.Limits.Transaction)
		defer cancel()
		r, err := s.Blob.Open(ctx, v.key)
		if err != nil {
			return err
		}
		defer r.Close()
		// Loaded and validated in a directory of its own (the worker may
		// write all of it), never in the cache beside other versions; then
		// moved into the cache.
		work, err := os.MkdirTemp(s.Databases.dir, "load-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(work)
		path := filepath.Join(work, "db.sqlite")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		n, err := io.Copy(f, io.LimitReader(r, s.Databases.Limits.MaxBytes+1))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if n > s.Databases.Limits.MaxBytes {
			return errf(ErrDatabaseTooLarge, "the database is over the size limit")
		}
		// Validate and normalise once per version, in a worker under the
		// transaction deadline: a WAL-mode file becomes a rollback-journal
		// one (only this copy), and quick_check must pass.
		if _, err = s.dbJob(ctx, &sqlexec.Job{Kind: "validate", Path: path, Dir: work}, nil); err != nil {
			return err
		}
		return os.Rename(path, dst)
	})
}

// dbJob runs a job in a worker under the transaction deadline and maps its
// error; step names the statement an error's index points at.
func (s *Service) dbJob(ctx context.Context, job *sqlexec.Job, step func(int) (string, string)) (*sqlexec.Reply, error) {
	if job.Limits == (sqlitedb.Limits{}) {
		job.Limits = s.dbLimits()
	}
	if job.Timeout <= 0 {
		job.Timeout = s.Databases.Limits.Transaction
	}
	r, err := s.Databases.exec.Run(ctx, job)
	return r, dbJobError(err, step)
}

// dbJobError maps a worker's error to the drive's.
func dbJobError(err error, step func(int) (string, string)) error {
	var e *sqlexec.Error
	if !errors.As(err, &e) {
		return err
	}
	extra := map[string]any{}
	where := ""
	if e.Index >= 0 && step != nil {
		label, name := step(e.Index)
		extra["statement_index"] = e.Index
		where = fmt.Sprintf("%s %d", label, e.Index+1)
		if name != "" {
			extra["statement"] = name
			where += " (" + name + ")"
		}
		where += ": "
	}
	switch e.Code {
	case sqlexec.CodeSQL, sqlexec.CodeTooBig:
		return &Error{Code: ErrSQL, Msg: where + e.Msg, Extra: extra}
	case sqlexec.CodeTimeout:
		if where == "" {
			return &Error{Code: ErrStatementTimeout, Msg: "the operation ran out of time", Extra: extra}
		}
		return &Error{Code: ErrStatementTimeout, Msg: where + "the statement ran out of time", Extra: extra}
	case sqlexec.CodeFull:
		return &Error{Code: ErrDatabaseTooLarge, Msg: where + "the database would grow past its size limit", Extra: extra}
	case sqlexec.CodeNotDB:
		return errf(ErrNotDatabase, "the file isn't a valid SQLite database")
	case sqlexec.CodeNoMemory:
		return &Error{Code: ErrStatementMemory, Msg: where + "the statement needed more memory than a database worker has", Extra: extra}
	case sqlexec.CodeResult:
		return &Error{Code: ErrResultTooLarge, Msg: where + "one row is larger than the result size limit; select fewer or shorter columns", Extra: extra}
	case sqlexec.CodeReply:
		// The whole answer as encoded (a schema's text, a page of cells,
		// every statement's rows) is over the reply cap.
		return &Error{Code: ErrResultTooLarge, Msg: where + e.Msg, Extra: extra}
	case sqlexec.CodeInvalid:
		return &Error{Code: ErrInvalid, Msg: where + e.Msg, Extra: extra}
	case sqlexec.CodeStale:
		return &Error{Code: ErrStale, Msg: where + e.Msg, Extra: extra}
	case sqlexec.CodeNotFound:
		return &Error{Code: ErrNotFound, Msg: e.Msg}
	}
	return fmt.Errorf("database worker: %s", e.Msg)
}

// dbActorKey is who a slot share is counted for: a person, whatever they
// call through (web, API token, MCP, a share link they made); each service
// account on its own (only admins make them, and one is often an
// integration's whole traffic: pooling them let one starve the rest); a
// link whose maker is unknown, links together.
func dbActorKey(a Actor) string {
	switch {
	case a.LinkID != nil && a.LinkOwner != nil:
		return "user/" + a.LinkOwner.String()
	case a.LinkID != nil:
		return "link"
	case a.User == nil:
		return "system"
	case a.User.IsService():
		return "service/" + a.User.ID.String()
	}
	return "user/" + a.User.ID.String()
}

// dbRead runs a read job on version (or the head) of a database, holding
// a read slot.
func (s *Service) dbRead(ctx context.Context, a Actor, n *Node, versionID *uuid.UUID, job *sqlexec.Job) (*sqlexec.Reply, uuid.UUID, error) {
	v, err := s.dbVersionOf(ctx, s.DB, n.ID, versionID)
	if err != nil {
		return nil, uuid.Nil, err
	}
	release, err := s.Databases.reads.take(ctx, dbActorKey(a))
	if err != nil {
		return nil, uuid.Nil, err
	}
	defer release()
	path, done, err := s.dbFile(ctx, v)
	if err != nil {
		return nil, uuid.Nil, err
	}
	defer done()
	job.Path = path
	if job.Timeout <= 0 {
		job.Timeout = s.Databases.Limits.Statement // reads are one statement
	}
	r, err := s.dbJob(ctx, job, nil)
	return r, v.id, err
}

// dbError maps engine errors to the drive's; index/name say which
// statement failed (index -1: none in particular).
func dbError(err error, index int, name string) error {
	if err == nil {
		return nil
	}
	extra := map[string]any{}
	if index >= 0 {
		extra["statement_index"] = index
		if name != "" {
			extra["statement"] = name
		}
	}
	where := ""
	if index >= 0 {
		where = fmt.Sprintf("statement %d", index+1)
		if name != "" {
			where += " (" + name + ")"
		}
		where += ": "
	}
	var se *sqlitedb.SQLError
	switch {
	case errors.As(err, &se):
		return &Error{Code: ErrSQL, Msg: where + se.Msg, Extra: extra}
	case errors.Is(err, sqlitedb.ErrTimeout):
		return &Error{Code: ErrStatementTimeout, Msg: where + "the statement ran out of time", Extra: extra}
	case errors.Is(err, sqlitedb.ErrFull):
		return &Error{Code: ErrDatabaseTooLarge, Msg: where + "the database would grow past its size limit", Extra: extra}
	case errors.Is(err, sqlitedb.ErrNotDatabase):
		return errf(ErrNotDatabase, "the file isn't a valid SQLite database")
	}
	return err
}

// ---- commits ----

// DBCommit is a published commit (or the stored one, Replayed).
// Statements is the statement results as the worker rendered them (or as
// stored, for a replay): a JSON array of {name, columns?, rows?,
// truncated?, steps?, changes, last_insert_rowid}, where changes is
// total_changes() across the statement (triggers included) and an
// operation's steps sum into it. WriteJSON splices it in (databases_out.go).
type DBCommit struct {
	OperationID   string          `json:"operation_id"`
	NodeID        uuid.UUID       `json:"node_id"`
	VersionID     uuid.UUID       `json:"version_id"`
	BaseVersionID *uuid.UUID      `json:"base_version_id"`
	Seq           int64           `json:"seq"`
	Attempts      int             `json:"attempts"`
	Replayed      bool            `json:"replayed"`
	Statements    json.RawMessage `json:"-"`
	// names: the statement names it logged (the operations log's); run:
	// the worker's answer (what is stored for replays).
	names []string
	run   *dbRunOut
	// ResultTruncated: the stored result was over 64 KiB, so a replay has
	// each statement's counts but none of its returned rows. ResultExpired:
	// the stored result is past DRIVE_DATABASES_RESULT_DAYS; a replay says
	// which commit it was (version, seq, statement names) and nothing more.
	ResultTruncated bool `json:"result_truncated,omitempty"`
	ResultExpired   bool `json:"result_expired,omitempty"`
}

// dbResultMax is the most a commit's stored result (its replay) may be.
const dbResultMax = 64 << 10

// dbRunOut is what a write's worker returned: its statements array as
// rendered, the form kept for replays (sqlexec.StoreFull: the same bytes;
// StoreCut: without returned rows; StoreNone: nothing), the total changes.
type dbRunOut struct {
	statements json.RawMessage
	stored     json.RawMessage
	store      byte
	changes    int64
}

// storedResult is what a commit stores for replays (column result, as
// text: never parsed into a value), and whether it was cut. The worker
// sized both forms against dbResultMax; nothing is re-encoded here.
func storedResult(r *dbRunOut) (stmts []byte, truncated bool) {
	switch r.store {
	case sqlexec.StoreFull:
		return r.statements, false
	case sqlexec.StoreCut:
		return r.stored, true
	}
	// Thousands of statements: the commit's identity only.
	return nil, true
}

// dbOp is one write: what it may do, what it runs, how it is identified.
type dbOp struct {
	kind        string // transaction | edit | migrate (the operations log's kind)
	operationID string
	hash        string
	base        *uuid.UUID
	mode        sqlitedb.Mode
	names       []string
	steps       []sqlexec.Step
	label       string // what an error's index counts: statement | edit
	// logNames: the statement names the change log and the operations log
	// keep (one per call, an operation's steps), when not names (one per
	// step, which a set-based call repeats). operations: the registered
	// operations called.
	logNames, operations []string
	// registrySeq: the registry the calls were checked against; the
	// publish refuses if it changed since. editRows: the publish re-checks
	// the right to edit rows directly.
	registrySeq *int64
	editRows    bool
	// group: the call each step belongs to (callNames: the calls' names),
	// when calls expand into several steps.
	group     []int
	callNames []string
	// sqls: each distinct statement once (steps name it by Stmt).
	sqls []string
	// plan: how the worker folds per-step results into the answer's.
	plan *sqlexec.ResultPlan
}

func (op *dbOp) logged() []string {
	if op.logNames != nil {
		return op.logNames
	}
	if op.names == nil {
		return []string{}
	}
	return op.names
}

func (op *dbOp) ops() []string {
	if op.operations == nil {
		return []string{}
	}
	return op.operations
}

// dbRecheck repeats, inside the publish's transaction and under the node's
// lock, the checks a write passed before its SQL ran: the registry it was
// planned against is still the registry, and an edit's author may still
// edit rows directly.
func (s *Service) dbRecheck(ctx context.Context, tx pgx.Tx, a Actor, n *Node, op *dbOp) error {
	if op.registrySeq != nil {
		var seq int64
		if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT registry_seq FROM databases WHERE node_id = $1), 0)`, n.ID).Scan(&seq); err != nil {
			return err
		}
		if seq != *op.registrySeq {
			return errf(ErrStale, "the database's statements or operations changed while this ran; try again")
		}
	}
	if op.editRows {
		st, err := s.dbSettingsOf(ctx, tx, n.ID)
		if err != nil {
			return err
		}
		if !s.dbCan(a, n, st).EditRows {
			return errf(ErrForbidden, "you can't edit rows of this database directly (it was protected while this ran)")
		}
	}
	return nil
}

// stepName names step i for errors and results.
func (op *dbOp) stepName(i int) (string, string) {
	label := op.label
	if label == "" {
		label = "statement"
	}
	if len(op.names) == 0 {
		return label, ""
	}
	return label, op.names[min(i, len(op.names)-1)]
}

func requestHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func checkOperationID(id string) error {
	if id == "" || len(id) > 200 || strings.ContainsAny(id, "\r\n\x00") {
		return errf(ErrInvalid, "operation_id is required (1-200 characters), and unique per change")
	}
	return nil
}

// dbPrior returns the stored result of an operation already committed.
// A replay is the same caller sending the same change: another caller's
// operation_id, or a different change under it, is a conflict
// (ErrOperationReused), never another caller's stored answer.
func (s *Service) dbPrior(ctx context.Context, q querier, a Actor, nodeID uuid.UUID, op *dbOp) (*DBCommit, error) {
	var (
		hash     string
		hasStore bool
		stmts    *string
		attempts *int
		trunc    bool
		sameCall bool
		names    []string
		c        DBCommit
	)
	// The stored statements come back as text and are passed on as such
	// (statements_json; a result stored before it, the whole commit, gives
	// its statements member): never decoded into values.
	err := q.QueryRow(ctx, `SELECT request_hash, result IS NOT NULL,
			coalesce(result->>'statements_json', (result->'statements')::text), (result->>'attempts')::int,
			result_truncated OR coalesce((result->>'result_truncated')::bool, false),
			actor_id IS NOT DISTINCT FROM $3, version_id, base_version_id, seq, statements
		FROM database_commits WHERE node_id = $1 AND operation_id = $2`,
		nodeID, op.operationID, a.userID()).Scan(&hash, &hasStore, &stmts, &attempts, &trunc, &sameCall, &c.VersionID, &c.BaseVersionID, &c.Seq, &names)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !sameCall {
		return nil, errf(ErrOperationReused, "that operation_id was already used by someone else on this database; use your own")
	}
	if hash != op.hash {
		return nil, errf(ErrOperationReused, "that operation_id was already used for a different change")
	}
	c.OperationID, c.NodeID, c.names = op.operationID, nodeID, names
	c.Attempts = 1
	if attempts != nil {
		c.Attempts = *attempts
	}
	switch {
	case !hasStore:
		// Past the result retention: the commit, without its results.
		c.ResultExpired = true
		c.Statements = namesOnly(names)
	case stmts == nil || *stmts == "null":
		// Too many statements to store even without rows.
		c.Statements = namesOnly(names)
	default:
		c.Statements = json.RawMessage(*stmts)
	}
	c.Replayed, c.ResultTruncated = true, trunc
	return &c, nil
}

// namesOnly is a statements array of names and zero counts.
func namesOnly(names []string) json.RawMessage {
	type named struct {
		Name    string `json:"name"`
		Changes int64  `json:"changes"`
		LastID  int64  `json:"last_insert_rowid"`
	}
	out := make([]named, len(names))
	for i, n := range names {
		out[i].Name = n
	}
	b, _ := json.Marshal(out)
	return b
}

var (
	errHeadMoved   = errors.New("database head moved")
	errCreateRaced = errors.New("database create raced its retry")
)

// dbCommit runs op on a private copy of the head and publishes the result
// as a new version if the head has not moved (docs/databases.md, "Commit").
func (s *Service) dbCommit(ctx context.Context, a Actor, n *Node, op *dbOp) (c *DBCommit, err error) {
	var queued, ran time.Duration
	rec := dbOpRecord{kind: op.kind, statements: op.logged(), operationID: op.operationID}
	defer func() {
		rec.queue, rec.run = queued, ran
		if c != nil {
			rec.outcome, rec.attempts, rec.version = "committed", c.Attempts, &c.VersionID
			if c.Replayed {
				rec.outcome = "replayed"
			}
			if c.run != nil { // a replay changed nothing
				rec.rows = c.run.changes
			}
		} else {
			rec.outcome, rec.reason = dbOutcome(err)
		}
		s.dbRecordOp(context.WithoutCancel(ctx), a, n.ID, rec)
	}()
	if err := checkOperationID(op.operationID); err != nil {
		return nil, err
	}
	if prior, err := s.dbPrior(ctx, s.DB, a, n.ID, op); prior != nil || err != nil {
		return prior, err
	}
	if err := checkUnsealed(ctx, s.DB, n.ID, false); err != nil {
		return nil, err
	}
	setState, done := s.dbInflight(ctx, a, n.ID, op.kind, op.logged())
	defer done()
	// The wait for the slot, which the request usually took decoding its
	// body (DecodeDatabaseRequest), before this was called.
	var release func()
	release, queued, err = s.Databases.copies.takeQueued(ctx, dbActorKey(a))
	if err != nil {
		return nil, err
	}
	defer release()
	setState("running")
	runStart := time.Now()
	defer func() { ran = time.Since(runStart) }()
	for attempt := 1; ; attempt++ {
		rec.attempts = attempt
		if attempt > 1 {
			// A commit that lost the race may have lost it to its own retry
			// on another replica.
			if prior, err := s.dbPrior(ctx, s.DB, a, n.ID, op); prior != nil || err != nil {
				return prior, err
			}
		}
		c, err := s.dbAttempt(ctx, a, n, op, attempt)
		if errors.Is(err, errHeadMoved) {
			// The head may have moved because this very operation committed:
			// a client's retry that ran alongside the first try. Answer with
			// that commit rather than a conflict.
			if prior, err := s.dbPrior(ctx, s.DB, a, n.ID, op); prior != nil || err != nil {
				return prior, err
			}
			if op.base != nil || attempt > s.Databases.Limits.Retries {
				return nil, errf(ErrStale, "the database changed since this change was based on it; reload and try again")
			}
			continue
		}
		return c, err
	}
}

func (s *Service) dbAttempt(ctx context.Context, a Actor, n *Node, op *dbOp, attempt int) (*DBCommit, error) {
	head, err := s.dbVersionOf(ctx, s.DB, n.ID, nil)
	if err != nil {
		return nil, err
	}
	if op.base != nil && *op.base != head.id {
		return nil, errHeadMoved
	}
	src, done, err := s.dbFile(ctx, head)
	if err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(s.Databases.dir, "op-")
	if err != nil {
		done()
		return nil, err
	}
	defer os.RemoveAll(work)
	path := filepath.Join(work, "db.sqlite")
	err = copyFile(src, path)
	done()
	if err != nil {
		return nil, err
	}
	run, err := s.dbRun(ctx, path, op)
	if err != nil {
		return nil, err
	}
	vid := newID()
	key := "objects/" + vid.String()
	if s.Databases.BeforePublish != nil {
		s.Databases.BeforePublish(n.ID, attempt)
	}
	size, sum, err := s.dbUpload(ctx, path, key, n.Mime, "the database would grow past its size limit")
	if err != nil {
		return nil, err
	}
	c := &DBCommit{OperationID: op.operationID, NodeID: n.ID, VersionID: vid, BaseVersionID: &head.id, Attempts: attempt, Statements: run.statements, run: run}
	err = s.dbPublish(ctx, a, n, head.id, key, size, sum, op, c)
	if err != nil {
		_ = s.Blob.Delete(context.WithoutCancel(ctx), key)
		var raced *dbRaced
		if errors.As(err, &raced) {
			return raced.prior, nil
		}
		return nil, err
	}
	s.Databases.cache.put(vid, path)
	return c, nil
}

// dbRun runs op's steps on the private copy in one transaction, in a
// worker under the transaction deadline; the worker commits and checks the
// result.
func (s *Service) dbRun(ctx context.Context, path string, op *dbOp) (*dbRunOut, error) {
	plan := op.plan
	if plan == nil {
		plan = &sqlexec.ResultPlan{Names: op.names}
	}
	p := *plan
	p.StoreMax = dbResultMax
	r, err := s.dbJob(ctx, &sqlexec.Job{Kind: "write", Path: path, Mode: op.mode, Steps: op.steps, Statements: op.sqls, Plan: &p}, op.stepName)
	var e *Error
	if errors.As(err, &e) && op.group != nil && e.Extra != nil {
		// A step of an operation or a param set: the index the caller
		// knows is the call's; the step's is step_index.
		if i, ok := e.Extra["statement_index"].(int); ok && i < len(op.group) {
			e.Extra["step_index"], e.Extra["statement_index"] = i, op.group[i]
			if op.callNames != nil {
				e.Extra["call"] = op.callNames[op.group[i]]
			}
		}
	}
	if err != nil {
		return nil, err
	}
	out := &dbRunOut{statements: r.Out, stored: r.Stored, store: r.Store, changes: r.Changes}
	if len(out.statements) == 0 {
		out.statements = json.RawMessage("[]")
	}
	return out, nil
}

// dbUpload stores the file at path as object key, streaming it, and
// returns its size and SHA-256.
func (s *Service) dbUpload(ctx context.Context, path, key, mime, tooLarge string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	if size > s.Databases.Limits.MaxBytes {
		return 0, "", errf(ErrDatabaseTooLarge, tooLarge)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	if err := s.Blob.PutReader(ctx, key, mime, f, size); err != nil {
		return 0, "", err
	}
	return size, hex.EncodeToString(h.Sum(nil)), nil
}

type dbRaced struct{ prior *DBCommit }

func (e *dbRaced) Error() string { return "operation committed concurrently" }

// dbPublish moves the head from base to the new version, records the
// commit and emits database.committed, in one transaction; errHeadMoved
// when the head is no longer base.
func (s *Service) dbPublish(ctx context.Context, a Actor, n *Node, base uuid.UUID, key string, size int64, sha string, op *dbOp, c *DBCommit) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var cur *uuid.UUID
		var parent uuid.UUID
		// The lock upload completion takes (uploads.go), so a plain replace,
		// a WebDAV save or a restore and this commit serialise on it.
		if err := tx.QueryRow(ctx, `SELECT current_version_id, parent_id FROM nodes WHERE id = $1 AND trashed_at IS NULL FOR NO KEY UPDATE`,
			n.ID).Scan(&cur, &parent); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if cur == nil || *cur != base {
			return errHeadMoved
		}
		if prior, err := s.dbPrior(ctx, tx, a, n.ID, op); err != nil || prior != nil {
			if err != nil {
				return err
			}
			return &dbRaced{prior: prior}
		}
		if err := checkUnsealed(ctx, tx, n.ID, false); err != nil {
			return err
		}
		if err := s.guardManaged(ctx, tx, a, n, "replaced"); err != nil {
			return err
		}
		// What was checked before the SQL ran, again under the node's lock
		// (settings and registry changes take it too).
		if err := s.dbRecheck(ctx, tx, a, n, op); err != nil {
			return err
		}
		if err := s.checkQuota(ctx, tx, parent, size); err != nil {
			return err
		}
		var number int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(number), 0) + 1 FROM versions WHERE node_id = $1`, n.ID).Scan(&number); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO versions (id, node_id, number, object_key, size, mime, sha256, status, created_by, ready_at, immutable_object, base_version_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7,'ready',$8,now(),true,$9)`, c.VersionID, n.ID, number, key, size, n.Mime, sha, a.userID(), base); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET current_version_id = $2, size = $3, updated_at = now() WHERE id = $1`, n.ID, c.VersionID, size); err != nil {
			return err
		}
		if err := dbQueueExtract(ctx, tx, n.ID, c.VersionID); err != nil {
			return err
		}
		return s.dbRecordCommit(ctx, tx, a, n, op, c, number)
	})
}

// dbRecordCommit takes the next seq, stores the commit (idempotency record
// and change log) and emits the event, in the caller's transaction.
func (s *Service) dbRecordCommit(ctx context.Context, tx pgx.Tx, a Actor, n *Node, op *dbOp, c *DBCommit, number int) error {
	if _, err := tx.Exec(ctx, `INSERT INTO databases (node_id) VALUES ($1) ON CONFLICT DO NOTHING`, n.ID); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `UPDATE databases SET seq = seq + 1, updated_at = now() WHERE node_id = $1 RETURNING seq`, n.ID).Scan(&c.Seq); err != nil {
		return err
	}
	stmts, truncated := c.Statements, false
	if c.run != nil {
		stmts, truncated = storedResult(c.run)
	}
	var stored *string
	if stmts != nil {
		s := string(stmts)
		stored = &s
	}
	// The statements are kept as text inside the result (statements_json):
	// replays pass them on as they are (dbPrior).
	tag, err := tx.Exec(ctx, `INSERT INTO database_commits (node_id, seq, operation_id, request_hash, version_id, base_version_id, statements, operations, actor_id, result, result_truncated)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,jsonb_strip_nulls(jsonb_build_object('attempts', $10::int, 'statements_json', $11::text)),$12)
		ON CONFLICT (node_id, operation_id) DO NOTHING`,
		n.ID, c.Seq, op.operationID, op.hash, c.VersionID, c.BaseVersionID, op.logged(), op.ops(), a.userID(), c.Attempts, stored, truncated)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		prior, err := s.dbPrior(ctx, tx, a, n.ID, op)
		if err != nil {
			return err
		}
		return &dbRaced{prior: prior}
	}
	// The rank the commit needed: a migration is the manage right
	// (manager), every other write the edit right.
	need := RankEditor
	if op.mode == sqlitedb.Manage {
		need = RankManager
	}
	return s.emit(ctx, tx, a, EventIn{Type: "database.committed", NodeID: &n.ID, Override: n.overrideFor(need),
		Data: map[string]any{"name": n.Name, "version_id": c.VersionID, "version": number, "base_version_id": c.BaseVersionID,
			"operation_id": op.operationID, "seq": c.Seq, "statements": op.logged(), "operations": op.ops(), "attempts": c.Attempts}})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func dbBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// dbExtractDelay is how long a commit's extract job waits, so a burst of
// commits to one database is indexed once.
const dbExtractDelay = 5 * time.Second

// dbQueueExtract indexes a commit's version like any new version (the
// extract job: search text), coalesced per database: a job still queued
// for an older version of the node is pointed at this one instead of
// adding another. A job already running finishes its version; the next
// commit queues a fresh one.
func dbQueueExtract(ctx context.Context, tx pgx.Tx, nodeID, versionID uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE jobs SET payload = jsonb_build_object('version_id', $2::uuid)
		WHERE id = (SELECT j.id FROM jobs j JOIN versions v ON v.id = (j.payload->>'version_id')::uuid
		            WHERE j.kind = 'extract' AND j.status = 'queued' AND v.node_id = $1
		            ORDER BY j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED)`, nodeID, versionID)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	b, _ := json.Marshal(map[string]any{"version_id": versionID})
	if _, err := tx.Exec(ctx, `INSERT INTO jobs (kind, payload, run_after) VALUES ('extract', $1, now() + make_interval(secs => $2))`,
		b, dbExtractDelay.Seconds()); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `SELECT pg_notify('drive_jobs', 'extract')`)
	return err
}
