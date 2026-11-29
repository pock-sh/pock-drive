package core

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/rerank"
)

type Service struct {
	Waiter Waiter
	DB     *db.Pool
	Blob   blob.Store
	Embed  *embed.Client
	// Rerank, when enabled, scores search candidates with a cross-encoder;
	// search works without it (fusion order, similarity floor).
	Rerank *rerank.Client
	// Tuning overrides DefaultSearchTuning (tests and the eval harness).
	Tuning *SearchTuning
	// BrowseCandidates overrides the browse window, maxCandidates (tests).
	BrowseCandidates int
	// TagCountCap overrides tagCountCap, the most carriers a vocabulary
	// count walks per tag (tests).
	TagCountCap int
	// TagQueryTimeout overrides tagQueryTimeout, the most one statement of a
	// heavy tag read may take (bounded.go); a request gets a few of them.
	TagQueryTimeout time.Duration
	// FreezeEvery overrides how often background work advances one freeze
	// (10 s); FreezeMaxOutputs overrides the outputs one freeze may hold
	// (50,000); PublicationEntriesMax overrides the paths one freeze
	// records (100,000), both the folders capture reaches and the mount's
	// publication directories. Tests shorten them.
	FreezeEvery           time.Duration
	FreezeMaxOutputs      int
	PublicationEntriesMax int
	Log                   *slog.Logger
	PublicURL             string
	WebURL    string
	Secret                []byte
	URLTTL                time.Duration
	Hooks                 Hooks
	// StaffDomains are the organisation's own email domains; only they can be members.
	StaffDomains []string
	// Costs price the admin storage report's monthly estimate (zero values
	// fall back to DefaultCostRates).
	Costs CostRates
	// Geo places share-link visitors' addresses (the sharing activity map);
	// nil leaves events without a place.
	Geo Locator
	// ArchiveMode is DRIVE_ARCHIVE: off | emulated | s3 ("" is off).
	ArchiveMode string
	// DeferredQuiet is how long a folder must go without a deferred upload
	// before its deferred jobs may run (DRIVE_DEFERRED_QUIET_MINUTES,
	// deferred.go): 0 is the default (15 min), negative is none.
	DeferredQuiet time.Duration
	// ArchiveRestoreManagers limits restoring one file from deep archive to
	// its managers; otherwise anyone who can read the file may.
	ArchiveRestoreManagers bool
	// Tiering is the storage side of archive tiers; nil when off.
	Tiering blob.Tiering
	// ArchiveRetryAfter and ArchiveRecheckAfter space the storage sync's
	// attempts on one row (see DefaultArchiveRetryAfter); zero means no wait.
	ArchiveRetryAfter, ArchiveRecheckAfter time.Duration
	// ArchiveMoveTimeout bounds one "move back to Standard" storage copy,
	// which runs detached from the request; zero means DefaultArchiveMoveTimeout.
	ArchiveMoveTimeout time.Duration
	// Databases is the SQLite databases feature (databases.go); nil when
	// DRIVE_DATABASES is off, and then every database route answers 404.
	Databases *Databases
	Scripts   *Scripts // scripts.go; nil when DRIVE_SCRIPTS is off
	// DatabaseOpLogRetention is how long the databases operations log keeps
	// entries (DRIVE_DATABASES_OPLOG_DAYS).
	DatabaseOpLogRetention time.Duration
	// ClientReleaseKeys are the Ed25519 public keys desktop client release
	// manifests may be signed with, by key id (DRIVE_CLIENT_RELEASE_KEYS;
	// clientreleases.go). Empty: publishing answers not_configured.
	ClientReleaseKeys map[string]ed25519.PublicKey
	// DatabaseResultRetention is how long a commit keeps its stored result
	// (the replay of a retried operation_id); the commit row stays
	// (DRIVE_DATABASES_RESULT_DAYS).
	DatabaseResultRetention time.Duration
	// DatabaseReadAuditEvery is how often repeated reads of one database by
	// one reader are recorded (databases_audit.go); 0: 15 minutes.
	DatabaseReadAuditEvery time.Duration
	// Notifications is DRIVE_NOTIFICATIONS: the bell, its queue and link
	// upload sessions (notify.go). Off: nothing is queued and every
	// notification route answers 404.
	Notifications bool

	// horizonFollowers is each event log reader's horizon state
	// (event_horizon.go), made on first use and guarded by horizonMu.
	horizonFollowers map[string]*horizonFollower
	hostMounts       *hostMountRegistry
	workerMesh       *workerMeshState
	pluginState      *pluginState
	brandingState    *brandingState
}

func (s *Service) archiveOn() bool { return s.ArchiveMode != "" && s.ArchiveMode != "off" }

func (s *Service) archiveMoveTimeout() time.Duration {
	if s.ArchiveMoveTimeout > 0 {
		return s.ArchiveMoveTimeout
	}
	return DefaultArchiveMoveTimeout
}

// Locator places an IP address at a city; nil when it can't.
type Locator interface {
	Locate(ip string) *GeoPlace
}

// GeoPlace is where an address is, as far as the database knows.
type GeoPlace struct {
	Country     string  `json:"country"`
	CountryName string  `json:"country_name,omitempty"`
	Region      string  `json:"region,omitempty"`
	City        string  `json:"city,omitempty"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
}

func (s *Service) locate(ip string) *GeoPlace {
	if s.Geo == nil || ip == "" {
		return nil
	}
	return s.Geo.Locate(ip)
}

// Hooks lets the HTTP layer observe domain activity (metrics) without core
// importing it.
type Hooks struct {
	OnEvent                 func(eventType string, routine bool)
	OnTransformHit          func()
	OnGeneratedStates       func() // a listing asked for its generated folders' states
	OnTransformWait         func(float64)
	OnTransformRun          func(state string, seconds float64)
	OnTransformStuckDeletes func(float64)
	OnTransformStepCacheHit func(provider, op string)
	OnTransformStep         func(provider, op, state string, seconds float64)
	// TreeCheck runs inside a managed-folder claim, a move or a trash of a
	// folder, just before it reads the tree (op: "claim", "move", "trash"),
	// so tests can line two of them up.
	TreeCheck func(op string)
	// BeforeCopyCommit runs after a copy's objects are copied and before its
	// rows are written (tests change things in between).
	BeforeCopyCommit func()
	// CopyCommitted reports how long a copy's commit transaction held its
	// locks.
	CopyCommitted func(items int, locked time.Duration)
	// CopyCommitting runs inside a copy's transaction just before COMMIT,
	// with the request's context (an error fails that attempt);
	// CopyCommitErr, when it returns an error, stands in for COMMIT's
	// answer being lost after it succeeded (tests).
	CopyCommitting func(request context.Context) error
	CopyCommitErr  func() error
	// Databases (databases_monitor.go): one write attempt's outcome and
	// timings, a read, and in-flight work entering or leaving a state.
	OnDatabaseOp       func(kind, outcome, reason string, queueSeconds, runSeconds float64)
	OnDatabaseRead     func(outcome string, seconds float64)
	OnDatabaseInflight func(state string, delta int)
}

// Actor is who is doing something, and through which channel.
type Actor struct {
	User    *User
	Channel string // web | api | mcp | mount | link | system
	Scope   *TokenScope
	LinkID  *uuid.UUID
	// LinkOwner: who made the link (a share-link visit); what it uses of a
	// shared budget (database slots) counts against them.
	LinkOwner *uuid.UUID
	IP        string
	Agent     string
	// Share-link visits: who it was when a signed-in member opened the link
	// (recorded, never used for access), the visitor cookie and the place.
	Member  *User
	Visitor string
	Place   *GeoPlace
	// ForceManaged: the caller confirmed overriding the automation that
	// manages a file (?force=true, or force in the body). Honoured only for
	// someone who can manage the file, and recorded (managed.go).
	ForceManaged bool
	// Cause: why an automated actor acted (overview §4.11); emit copies it
	// to the event's client.cause. Ids only, never input values.
	Cause *Cause
	// LinkShare: a script's identity making or revoking a share link under
	// links.create (scripts_ops_f1_links.go) shares where it can edit.
	// Making a link needs the share right, which in the drive comes with
	// the manager role; the identity is given no more than editor for
	// links.create (scriptapi.Rights), and this lifts only Can.Share, only
	// for that call, so the right grants nothing else a manager may do.
	LinkShare bool
	// DBOps: database operations an approved db.run right names, for a
	// script's identity on a database in that right's scope (coordinator,
	// bug 2): dbMayCall admits it for exactly these, min_role manager and
	// named principals included, without raising its folder role. The
	// person running it is checked by hand as before (personMay).
	DBOps string // names, one per line (an Actor stays comparable)
}

// Cause is the agreed shape of overview §4.11.
type Cause struct {
	Kind       string     `json:"kind"` // script | wizard | migration
	RunID      uuid.UUID  `json:"run_id"`
	Step       *string    `json:"step"`
	BindingID  *uuid.UUID `json:"binding_id"`
	VersionID  *uuid.UUID `json:"version_id"`
	ReleaseID  *uuid.UUID `json:"release_id"`
	OnBehalfOf *uuid.UUID `json:"on_behalf_of"`
	Depth      int        `json:"depth"`
	// ScriptID and ChainID (scripting v2, spec S-15): the script, and the
	// chain of runs this one counts against (nil in a preview).
	ScriptID *uuid.UUID `json:"script_id,omitempty"`
	ChainID  *uuid.UUID `json:"chain_id,omitempty"`
	// Tainted: the run was tainted (scripts_taint.go); a hook its events
	// set off is too.
	Tainted bool `json:"tainted,omitempty"`
	// Lineage: the run's ancestry, itself last (scripts_lineage.go). Never
	// in the event's client record (json "-"): kept beside the event, for
	// admins and the executor only.
	Lineage Lineage `json:"-"`
}

// TokenScope narrows a personal API token; it can never widen access.
type TokenScope struct {
	TokenID  uuid.UUID
	Kind     string // api | mount | session (a sign-in token) | federated
	ReadOnly bool
	Root     *uuid.UUID
}

// scriptRun: the actor is a script's identity acting for a run.
func (a Actor) scriptRun() bool { return a.Cause != nil && a.Cause.Kind == "script" }

func (a Actor) userID() *uuid.UUID {
	if a.User == nil {
		return nil
	}
	return &a.User.ID
}

func (a Actor) kind() string {
	switch {
	case a.LinkID != nil:
		return "link"
	case a.User == nil:
		return "system"
	default:
		return "user"
	}
}

// EventIn is one row for the event log.
type EventIn struct {
	Type     string
	Routine  bool
	NodeID   *uuid.UUID
	Data     map[string]any
	Override bool // admin acted inside a restricted area without a grant
}

// emit writes an event in the caller's transaction and notifies listeners on
// commit. This one log is the audit trail, the webhook outbox and the live feed.
func (s *Service) emit(ctx context.Context, tx pgx.Tx, a Actor, e EventIn) error {
	if miss := missingAccessFields(e.Type, e.Data); len(miss) > 0 {
		// Without them the changes feed would reset every sync client.
		// Checked before a rehearsal returns, so it fails as the write would.
		return fmt.Errorf("event %s needs %s (changes.go accessEvents)", e.Type, strings.Join(miss, ", "))
	}
	if rehearsing(ctx) {
		return nil // rolled back anyway; takes no sequence number (rehearse.go)
	}
	kind := a.kind()
	if e.Override {
		kind = "admin_override"
	}
	data, _ := json.Marshal(nonNil(e.Data))
	cl := map[string]any{"ip": a.IP, "user_agent": a.Agent}
	if a.Visitor != "" {
		cl["visitor"] = a.Visitor
	}
	if a.Place != nil {
		cl["place"] = a.Place
	}
	if a.Cause != nil {
		cl["cause"] = a.Cause
	}
	if a.Scope != nil {
		// The token that wrote (Event.Origin): only the live stream of that
		// same token is told, so its client can ignore its own echoes. Every
		// read of an event takes it out (takeOrigin).
		cl[originKey] = a.Scope.TokenID
	}
	client, _ := json.Marshal(cl)
	actorID := a.userID()
	if actorID == nil && a.Member != nil {
		actorID = &a.Member.ID
	}
	var seq int64
	id := newID()
	err := tx.QueryRow(ctx, `INSERT INTO events (id, type, routine, actor_id, actor_kind, link_id, channel, node_id, data, client)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING seq`,
		id, e.Type, e.Routine, actorID, kind, a.LinkID, channelOr(a.Channel), e.NodeID, data, client).Scan(&seq)
	if err != nil {
		return err
	}
	if err := recordEventLineage(ctx, tx, seq, a.Cause); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify('drive_events', $1)`, strconv.FormatInt(seq, 10)); err != nil {
		return err
	}
	if err := s.queueNotifications(ctx, tx, a, e, id); err != nil { // notify.go
		return err
	}
	if s.Hooks.OnEvent != nil {
		s.Hooks.OnEvent(e.Type, e.Routine)
	}
	s.dispatchPluginEvent(e.Type, e.NodeID, e.Data)
	return nil
}

// emitNow records an event in its own transaction (reads, downloads).
//
// Not for a script run (docs/scripts.md, R1: fifth review H1): its reads
// leave no event, whatever core read they go through (a database read's
// audit, a listing, a preview), since whether a run reads something can
// depend on what the person who ran it can see. What a run read is on the
// run (its calls), for that person and admins. A run's writes are emitted
// in their own transaction (emit), never through here.
func (s *Service) emitNow(ctx context.Context, a Actor, e EventIn) {
	if a.scriptRun() {
		return
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return s.emit(ctx, tx, a, e) })
	if err != nil {
		s.Log.Error("record event", "type", e.Type, "err", err)
	}
}

// enqueue adds a job and wakes the workers on commit.
func enqueue(ctx context.Context, tx pgx.Tx, kind string, payload any) error {
	if rehearsing(ctx) {
		return nil // rehearse.go
	}
	b, _ := json.Marshal(payload)
	if _, err := tx.Exec(ctx, `INSERT INTO jobs (kind, payload) VALUES ($1, $2)`, kind, b); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `SELECT pg_notify('drive_jobs', $1)`, kind)
	return err
}

func channelOr(c string) string {
	if c == "" {
		return "system"
	}
	return c
}

func nonNil(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func (s *Service) nodeURI(id uuid.UUID) string { return s.PublicURL + "/n/" + id.String() }

// RootID returns the root folder's id, creating it (with an all-staff
// contributor grant) on first start.
func (s *Service) EnsureRoot(ctx context.Context) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT id FROM nodes WHERE parent_id IS NULL`).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != pgx.ErrNoRows {
		return uuid.Nil, err
	}
	id = newID()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO nodes (id, parent_id, kind, name) VALUES ($1, NULL, 'folder', '')`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO node_paths (ancestor_id, descendant_id, depth) VALUES ($1,$1,0)`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO grants (id, node_id, principal_type, principal_id, role) VALUES ($1,$2,'all_staff',NULL,'contributor')`, newID(), id)
		return err
	})
	return id, err
}

func (s *Service) RootID(ctx context.Context) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT id FROM nodes WHERE parent_id IS NULL`).Scan(&id)
	return id, err
}

