package core

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// Archive tiers:
// object_tiers rows say which objects are on cheaper storage. This file holds
// the read side: the state shown on nodes and versions.

const (
	TierArchive = "archive"
	TierDeep    = "deep"

	// archiveMinBytes is the smallest file worth archiving.
	archiveMinBytes = 128 << 10
)

// ArchiveInfo is a file's tier as shown to people.
type ArchiveInfo struct {
	Tier             string     `json:"tier"`  // archive | deep
	State            string     `json:"state"` // archiving | archived | restoring | restored
	Since            time.Time  `json:"since"`
	RestoreExpiresAt *time.Time `json:"restore_expires_at"`
}

type tierRow struct {
	key, tier, reason string
	setAt             time.Time
	confirmedClass    *string
	restoreStatus     *string
	restoreExpiresAt  *time.Time
	releaseAfter      *time.Time
}

func (r *tierRow) class() string {
	if r.tier == TierDeep {
		return "DEEP_ARCHIVE"
	}
	return "GLACIER_IR"
}

// reported is the class storage last reported ("" before the first check).
func (r *tierRow) reported() string {
	if r.confirmedClass == nil {
		return ""
	}
	return *r.confirmedClass
}

// watching: the drive untagged the object (storage held it readable) and keeps
// the row only in case storage moves it anyway. Such a row follows the class
// storage last reported, not its tier.
func (r *tierRow) watching() bool { return r.releaseAfter != nil }

// restored: a restored copy is readable now. A finished window counts as not
// restored whether or not a chore has cleared the row yet.
func (r *tierRow) restored() bool {
	return r.restoreStatus != nil && *r.restoreStatus == "ready" &&
		r.restoreExpiresAt != nil && time.Now().Before(*r.restoreExpiresAt)
}

func (r *tierRow) info() *ArchiveInfo {
	if r.watching() {
		tier := ""
		switch r.reported() {
		case blob.ClassDeep:
			tier = TierDeep
		case blob.ClassArchive:
			tier = TierArchive
		default:
			return nil // readable in Standard as far as storage says
		}
		return &ArchiveInfo{Tier: tier, State: "archived", Since: r.setAt}
	}
	state := "archived"
	var expires *time.Time
	// A restore someone asked for comes first: it is what they are waiting on,
	// whether or not storage has finished moving the file.
	switch {
	case r.restoreStatus != nil && *r.restoreStatus == "requested":
		state = "restoring"
	case r.restored():
		state = "restored"
	case r.confirmedClass == nil || *r.confirmedClass != r.class():
		state = "archiving"
	}
	if r.restoreStatus != nil && (*r.restoreStatus != "ready" || r.restored()) {
		expires = r.restoreExpiresAt
	}
	return &ArchiveInfo{Tier: r.tier, State: state, Since: r.setAt, RestoreExpiresAt: expires}
}

// blocked: the original can't be read now (deep, and not restored; for a
// watch row, storage last reported deep).
func (r *tierRow) blocked() bool {
	if r.watching() {
		return r.reported() == blob.ClassDeep
	}
	return r.tier == TierDeep && !r.restored()
}

// tierBlockedSQL is tierRow.blocked over the object_tiers alias t; false when
// there is no row (t.* NULL). The worker carries a copy (drive_worker.jobs).
func tierBlockedSQL(t string) string {
	return `coalesce(CASE WHEN ` + t + `.release_after IS NOT NULL THEN ` + t + `.confirmed_class = 'DEEP_ARCHIVE'
		ELSE ` + t + `.tier = 'deep' AND NOT coalesce(` + t + `.restore_status = 'ready' AND ` + t + `.restore_expires_at > now(), false) END, false)`
}

// tierRows loads the rows for object keys, in one query.
func tierRows(ctx context.Context, q querier, keys []string) (map[string]*tierRow, error) {
	out := map[string]*tierRow{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT object_key, tier, reason, set_at, confirmed_class, restore_status, restore_expires_at, release_after
		FROM object_tiers WHERE object_key = ANY($1)`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r := &tierRow{}
		if err := rows.Scan(&r.key, &r.tier, &r.reason, &r.setAt, &r.confirmedClass, &r.restoreStatus, &r.restoreExpiresAt, &r.releaseAfter); err != nil {
			return nil, err
		}
		out[r.key] = r
	}
	return out, rows.Err()
}

// addArchive fills Archive on files (and the files shortcuts point at) from
// their current version's object, in one query. A no-op when the mode is off.
func (s *Service) addArchive(ctx context.Context, nodes []*Node) error {
	if !s.archiveOn() {
		return nil
	}
	var files []*Node
	for _, n := range nodes {
		if n.Kind == "shortcut" && n.Target != nil {
			n = n.Target
		}
		if n.Kind == "file" && n.CurrentVersion != nil {
			files = append(files, n)
		}
	}
	if len(files) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(files))
	for _, n := range files {
		ids = append(ids, n.CurrentVersion.ID)
	}
	rows, err := s.DB.Query(ctx, `SELECT id, object_key FROM versions WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return err
	}
	keyOf := map[uuid.UUID]string{}
	var keys []string
	for rows.Next() {
		var (
			id  uuid.UUID
			key string
		)
		if err := rows.Scan(&id, &key); err != nil {
			rows.Close()
			return err
		}
		keyOf[id] = key
		keys = append(keys, key)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	tiers, err := tierRows(ctx, s.DB, keys)
	if err != nil {
		return err
	}
	for _, n := range files {
		if r := tiers[keyOf[n.CurrentVersion.ID]]; r != nil {
			n.Archive = r.info()
		}
	}
	return nil
}

// addVersionArchive fills Archive on a node's versions.
func (s *Service) addVersionArchive(ctx context.Context, vs []VersionInfo, keys []string) error {
	if !s.archiveOn() {
		return nil
	}
	tiers, err := tierRows(ctx, s.DB, keys)
	if err != nil {
		return err
	}
	for i := range vs {
		if r := tiers[keys[i]]; r != nil {
			vs[i].Archive = r.info()
		}
	}
	return nil
}

// archivedError is the plain answer for a deep-archived original that has not
// been restored: what the person sees, and the fields the app acts on.
func archivedError(name string, r *tierRow) error {
	// A finished restore window answers like no restore at all: asking again
	// is what the person can do.
	var status, expires any
	if r.restoreStatus != nil && (*r.restoreStatus != "ready" || r.restored()) {
		status = *r.restoreStatus
		if r.restoreExpiresAt != nil {
			expires = *r.restoreExpiresAt
		}
	}
	tier := r.tier
	if r.watching() {
		tier = TierDeep // blocked only when storage reported deep
	}
	return &Error{Code: ErrArchived,
		Msg:   fmt.Sprintf("“%s” is in deep archive. Restore it to open the original.", name),
		Extra: map[string]any{"tier": tier, "restore_status": status, "restore_expires_at": expires}}
}

// readableOriginal is the one guard every path that reads a file's original
// bytes calls, after it has resolved the version and before it signs, opens
// or records anything. It returns ErrArchived (an *Error carrying tier,
// restore_status and restore_expires_at) when key is deep and not restored.
// It always consults object_tiers, also when the mode is off, so a deployment
// switched back to off still refuses a deep read. Otherwise, for a person
// (not the system) and with the mode on, it records the read on the node.
func (s *Service) readableOriginal(ctx context.Context, a Actor, nodeID uuid.UUID, key string) error {
	tiers, err := tierRows(ctx, s.DB, []string{key})
	if err != nil {
		return err
	}
	if r := tiers[key]; r != nil && r.blocked() {
		var name string
		_ = s.DB.QueryRow(ctx, `SELECT name FROM nodes WHERE id = $1`, nodeID).Scan(&name)
		return archivedError(name, r)
	}
	s.markRead(ctx, a, `id = $1`, nodeID)
	return nil
}

// readableOriginals is the guard for plans (zip, copy): how many of
// keys are blocked. When none are, the nodes that own them count as read.
func (s *Service) readableOriginals(ctx context.Context, a Actor, keys []string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	tiers, err := tierRows(ctx, s.DB, keys)
	if err != nil {
		return 0, err
	}
	blocked := 0
	for _, k := range keys {
		if r := tiers[k]; r != nil && r.blocked() {
			blocked++
		}
	}
	if blocked == 0 {
		s.markRead(ctx, a, `current_version_id IN (SELECT id FROM versions WHERE object_key = ANY($1))`, keys)
	}
	return blocked, nil
}

// archivedFiles is the refusal for a bulk read that would include n
// deep-archived files.
func archivedFiles(n int) error {
	msg := fmt.Sprintf("%d files in this download are in deep archive. Restore them first.", n)
	if n == 1 {
		msg = "1 file in this download is in deep archive. Restore it first."
	}
	return &Error{Code: ErrArchived, Msg: msg,
		Extra: map[string]any{"archived_files": n}}
}

// planKeys are the object keys a zip or copy plan reads.
func planKeys(entries []ZipEntry) []string {
	var keys []string
	for _, e := range entries {
		if e.Key != "" {
			keys = append(keys, e.Key)
		}
	}
	return keys
}

// refuseArchived is the plan-time guard: nil when every file in the plan can
// be read (and records the reads), else the refusal with the count.
func (s *Service) refuseArchived(ctx context.Context, a Actor, entries []ZipEntry) error {
	n, err := s.readableOriginals(ctx, a, planKeys(entries))
	if err != nil {
		return err
	}
	if n > 0 {
		return archivedFiles(n)
	}
	return nil
}

// markRead sets nodes.read_at (the folder clock reads it) for reads by
// people, at most once a day per node. Best effort: a failed write never
// stops a read. Only when the mode is on.
func (s *Service) markRead(ctx context.Context, a Actor, where string, arg any) {
	if a.Channel == "system" || !s.archiveOn() {
		return
	}
	if _, err := s.DB.Exec(ctx, `UPDATE nodes SET read_at = now() WHERE `+where+
		` AND (read_at IS NULL OR read_at < now() - interval '1 day')`, arg); err != nil && s.Log != nil {
		s.Log.Warn("record read", "err", err)
	}
}
