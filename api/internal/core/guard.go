package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The mass-delete / ransomware guard. Every minute it counts, per person,
// the destructive changes in the event log over a short window and opens
// an incident when one passes a threshold (settings.guard):
//
//   - mass_delete:    trashes + permanent deletes
//   - mass_overwrite: new versions of existing files
//   - ransomware:     rewrites that look like encryption: a rename that
//     changes the extension (plan.pdf → plan.pdf.locked), or a new version
//     whose type changed or whose bytes became random-looking (Shannon
//     entropy of the first 64 KiB ≥ 7.5 bits/byte when the version before
//     was < 7.0; compressed formats are already high and so never "become"
//     random)
//
// An incident is an event (incident.opened, on the drive root, so webhooks
// on the root can alert) and, for ransomware by default, pauses the
// person's writes until an admin resumes them. Bulk restore undoes what
// they did in the window. Changes made through the system channel (chores,
// bulk restore itself) never count.

const (
	entropySample   = 64 << 10
	entropyMinBytes = 1024
	entropyHigh     = 7.5
	entropyLow      = 7.0
	maxSamples      = 20
)

type Incident struct {
	ID          uuid.UUID      `json:"id"`
	Actor       Principal      `json:"actor"`
	Rules       []string       `json:"rules"`
	Status      string         `json:"status"`
	WindowStart time.Time      `json:"window_start"`
	WindowEnd   time.Time      `json:"window_end"`
	Counts      IncidentCounts `json:"counts"`
	Samples     []Sample       `json:"samples"`
	Paused      bool           `json:"paused"`
	// ActorPaused is whether the person's writes are paused right now.
	ActorPaused bool       `json:"actor_paused"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ResolvedAt  *time.Time `json:"resolved_at"`
	ResolvedBy  *UserRef   `json:"resolved_by"`
	Resolution  *string    `json:"resolution"`
}

type IncidentCounts struct {
	Trashed     int `json:"trashed"`
	Purged      int `json:"purged"`
	Overwritten int `json:"overwritten"`
	Renamed     int `json:"renamed"`
	Suspicious  int `json:"suspicious"`
}

// Sample is one change that counted, with why, so an admin can judge.
type Sample struct {
	NodeID *uuid.UUID `json:"node_id"`
	Name   string     `json:"name"`
	Type   string     `json:"type"`
	Why    string     `json:"why"`
	At     time.Time  `json:"at"`
}

type burst struct {
	actor      uuid.UUID
	counts     IncidentCounts
	start, end time.Time
	since      time.Time
	rules      []string
	samples    []Sample
}

// DetectIncidents runs the guard once. Returns how many incidents it
// opened or grew.
func (s *Service) DetectIncidents(ctx context.Context) (int, error) {
	st, err := s.settings(ctx)
	if err != nil || !st.Guard.Enabled {
		return 0, err
	}
	g := st.Guard
	// Changes since the person's last resolved incident only: an admin who
	// resolved a burst isn't told about the same burst again.
	rows, err := s.DB.Query(ctx, `SELECT e.actor_id,
			count(*) FILTER (WHERE e.type = 'node.trashed'),
			count(*) FILTER (WHERE e.type = 'node.purged'),
			count(*) FILTER (WHERE e.type = 'file.updated'),
			count(*) FILTER (WHERE e.type = 'node.renamed'),
			min(e.at), max(e.at), coalesce(r.cutoff, '1970-01-01T00:00:00Z')
		FROM events e
		LEFT JOIN (SELECT actor_id, max(resolved_at) AS cutoff FROM incidents GROUP BY actor_id) r ON r.actor_id = e.actor_id
		WHERE e.at > now() - make_interval(mins => $1) AND e.at > coalesce(r.cutoff, '1970-01-01T00:00:00Z')
		  AND e.actor_id IS NOT NULL AND NOT e.routine AND e.channel <> 'system'
		  AND NOT EXISTS (SELECT 1 FROM users gu WHERE gu.id = e.actor_id AND gu.guard_exempt)
		  AND e.type IN ('node.trashed', 'node.purged', 'file.updated', 'node.renamed')
		  AND NOT (e.type = 'file.updated' AND e.data ? 'restored_from')
		GROUP BY e.actor_id, coalesce(r.cutoff, '1970-01-01T00:00:00Z')
		HAVING count(*) FILTER (WHERE e.type IN ('node.trashed', 'node.purged')) >= $2
		    OR count(*) FILTER (WHERE e.type = 'file.updated') >= $3
		    OR count(*) FILTER (WHERE e.type IN ('file.updated', 'node.renamed')) >= $4`,
		g.WindowMinutes, g.DeleteThreshold, g.OverwriteThreshold, g.SuspiciousThreshold)
	if err != nil {
		return 0, err
	}
	var bursts []*burst
	for rows.Next() {
		b := &burst{}
		if err := rows.Scan(&b.actor, &b.counts.Trashed, &b.counts.Purged, &b.counts.Overwritten, &b.counts.Renamed,
			&b.start, &b.end, &b.since); err != nil {
			rows.Close()
			return 0, err
		}
		bursts = append(bursts, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, b := range bursts {
		if b.counts.Trashed+b.counts.Purged >= g.DeleteThreshold {
			b.rules = append(b.rules, "mass_delete")
		}
		if b.counts.Overwritten >= g.OverwriteThreshold {
			b.rules = append(b.rules, "mass_overwrite")
		}
		if b.counts.Overwritten+b.counts.Renamed >= g.SuspiciousThreshold {
			if err := s.judgeRewrites(ctx, b, g); err != nil {
				return n, err
			}
			if b.counts.Suspicious >= g.SuspiciousThreshold {
				b.rules = append(b.rules, "ransomware")
			}
		}
		if len(b.rules) == 0 {
			continue
		}
		if err := s.addSamples(ctx, b, g); err != nil {
			return n, err
		}
		if err := s.recordIncident(ctx, b, g); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// judgeRewrites counts the person's renames and new versions in the
// window that look like encryption (newest first, at most 200 looked at).
func (s *Service) judgeRewrites(ctx context.Context, b *burst, g GuardSettings) error {
	rows, err := s.DB.Query(ctx, `SELECT e.type, e.node_id, e.data, e.at FROM events e
		WHERE e.actor_id = $1 AND e.at > now() - make_interval(mins => $2) AND e.at > $3 AND e.channel <> 'system'
		  AND e.type IN ('file.updated', 'node.renamed') AND NOT (e.data ? 'restored_from')
		ORDER BY e.seq DESC LIMIT 200`, b.actor, g.WindowMinutes, b.since)
	if err != nil {
		return err
	}
	type ev struct {
		typ  string
		node *uuid.UUID
		data map[string]any
		at   time.Time
	}
	var evs []ev
	for rows.Next() {
		var e ev
		if err := rows.Scan(&e.typ, &e.node, &e.data, &e.at); err != nil {
			rows.Close()
			return err
		}
		evs = append(evs, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range evs {
		if b.counts.Suspicious >= g.SuspiciousThreshold && len(b.samples) >= maxSamples {
			break
		}
		why, name := "", ""
		switch e.typ {
		case "node.renamed":
			from, _ := e.data["from"].(string)
			to, _ := e.data["to"].(string)
			fe, te := strings.ToLower(path.Ext(from)), strings.ToLower(path.Ext(to))
			if fe != "" && te != fe {
				why, name = fmt.Sprintf("renamed %s → %s", from, to), to
			}
		case "file.updated":
			if e.node == nil {
				continue
			}
			name, _ = e.data["name"].(string)
			vid, _ := e.data["version_id"].(string)
			why, err = s.rewriteLooksEncrypted(ctx, *e.node, vid)
			if err != nil {
				return err
			}
		}
		if why == "" {
			continue
		}
		b.counts.Suspicious++
		if len(b.samples) < maxSamples {
			b.samples = append(b.samples, Sample{NodeID: e.node, Name: name, Type: e.typ, Why: why, At: e.at})
		}
	}
	return nil
}

// rewriteLooksEncrypted compares a new version with the one before it.
// Returns why it looks encrypted, or "".
func (s *Service) rewriteLooksEncrypted(ctx context.Context, nodeID uuid.UUID, versionID string) (string, error) {
	vid, err := uuid.Parse(versionID)
	if err != nil {
		return "", nil
	}
	var (
		newKey, newMime, oldKey, oldMime string
		newSize, oldSize                 int64
	)
	err = s.DB.QueryRow(ctx, `SELECT nv.object_key, nv.mime, nv.size, ov.object_key, ov.mime, ov.size
		FROM versions nv JOIN LATERAL (SELECT object_key, mime, size FROM versions
			WHERE node_id = nv.node_id AND number < nv.number AND status = 'ready' ORDER BY number DESC LIMIT 1) ov ON true
		WHERE nv.id = $1 AND nv.node_id = $2 AND nv.status = 'ready'`, vid, nodeID).
		Scan(&newKey, &newMime, &newSize, &oldKey, &oldMime, &oldSize)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil // gone since, or no earlier version
	}
	if err != nil {
		return "", err
	}
	if newMime != oldMime && oldMime != "" {
		return fmt.Sprintf("type changed %s → %s", oldMime, newMime), nil
	}
	if newSize < entropyMinBytes || oldSize < entropyMinBytes || newKey == oldKey {
		return "", nil
	}
	// The earlier version is in deep archive: it can't be sampled, so the
	// comparison is skipped (the type and size checks above still ran).
	if tiers, err := tierRows(ctx, s.DB, []string{oldKey}); err != nil {
		return "", err
	} else if r := tiers[oldKey]; r != nil && r.blocked() {
		return "", nil
	}
	hNew, err := s.sampleEntropy(ctx, newKey)
	if err != nil || hNew < entropyHigh {
		return "", nil // unreadable samples don't count either way
	}
	hOld, err := s.sampleEntropy(ctx, oldKey)
	if err != nil || hOld >= entropyLow {
		return "", nil
	}
	return fmt.Sprintf("content became random-looking (entropy %.1f → %.1f bits/byte)", hOld, hNew), nil
}

// sampleEntropy is the Shannon entropy (bits per byte) of an object's
// first 64 KiB.
func (s *Service) sampleEntropy(ctx context.Context, key string) (float64, error) {
	r, err := s.Blob.OpenRange(ctx, key, fmt.Sprintf("bytes=0-%d", entropySample-1))
	if err != nil {
		return 0, err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, entropySample))
	if err != nil {
		return 0, err
	}
	return shannon(b), nil
}

func shannon(b []byte) float64 {
	if len(b) == 0 {
		return 0
	}
	var counts [256]int
	for _, c := range b {
		counts[c]++
	}
	h := 0.0
	for _, c := range counts {
		if c > 0 {
			p := float64(c) / float64(len(b))
			h -= p * math.Log2(p)
		}
	}
	return h
}

// addSamples fills the sample list with deletes and overwrites when the
// rewrite check didn't (mass_delete / mass_overwrite).
func (s *Service) addSamples(ctx context.Context, b *burst, g GuardSettings) error {
	if len(b.samples) >= maxSamples {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT e.type, e.node_id, coalesce(e.data->>'name', ''), e.at FROM events e
		WHERE e.actor_id = $1 AND e.at > now() - make_interval(mins => $2) AND e.at > $3 AND e.channel <> 'system'
		  AND e.type IN ('node.trashed', 'node.purged', 'file.updated') AND NOT (e.data ? 'restored_from')
		ORDER BY e.seq DESC LIMIT $4`, b.actor, g.WindowMinutes, b.since, maxSamples-len(b.samples))
	if err != nil {
		return err
	}
	defer rows.Close()
	why := map[string]string{"node.trashed": "moved to the trash", "node.purged": "deleted forever", "file.updated": "new version"}
	for rows.Next() {
		var sm Sample
		if err := rows.Scan(&sm.Type, &sm.NodeID, &sm.Name, &sm.At); err != nil {
			return err
		}
		sm.Why = why[sm.Type]
		b.samples = append(b.samples, sm)
	}
	return rows.Err()
}

func (s *Service) recordIncident(ctx context.Context, b *burst, g GuardSettings) error {
	root, err := s.RootID(ctx)
	if err != nil {
		return err
	}
	pause := g.AutoPause == "all" || (g.AutoPause == "suspicious" && slices.Contains(b.rules, "ransomware"))
	sys := Actor{Channel: "system"}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var (
			id       uuid.UUID
			rules    []string
			counts   IncidentCounts
			wasPause bool
		)
		err := tx.QueryRow(ctx, `SELECT id, rules, counts, paused FROM incidents WHERE actor_id = $1 AND status = 'open' FOR UPDATE`, b.actor).
			Scan(&id, &rules, &counts, &wasPause)
		isNew := errors.Is(err, pgx.ErrNoRows)
		if err != nil && !isNew {
			return err
		}
		var name, email string
		if err := tx.QueryRow(ctx, `SELECT name, email FROM users WHERE id = $1`, b.actor).Scan(&name, &email); err != nil {
			return err
		}
		samples, _ := json.Marshal(b.samples)
		data := map[string]any{"actor_id": b.actor, "actor_name": name, "actor_email": email, "rules": b.rules,
			"counts": b.counts, "window_start": b.start, "window_end": b.end}
		if isNew {
			id = newID()
			c, _ := json.Marshal(b.counts)
			if _, err := tx.Exec(ctx, `INSERT INTO incidents (id, actor_id, rules, window_start, window_end, counts, samples, paused)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, b.actor, b.rules, b.start, b.end, c, samples, pause); err != nil {
				return err
			}
			data["incident_id"], data["paused"] = id, pause
			if err := s.emit(ctx, tx, sys, EventIn{Type: "incident.opened", NodeID: &root, Data: data}); err != nil {
				return err
			}
		} else {
			// The burst goes on: grow the incident. A rule it hadn't hit
			// before is news (incident.updated), more of the same isn't.
			grown := false
			for _, r := range b.rules {
				if !slices.Contains(rules, r) {
					rules, grown = append(rules, r), true
				}
			}
			counts = IncidentCounts{Trashed: max(counts.Trashed, b.counts.Trashed), Purged: max(counts.Purged, b.counts.Purged),
				Overwritten: max(counts.Overwritten, b.counts.Overwritten), Renamed: max(counts.Renamed, b.counts.Renamed),
				Suspicious: max(counts.Suspicious, b.counts.Suspicious)}
			c, _ := json.Marshal(counts)
			if _, err := tx.Exec(ctx, `UPDATE incidents SET rules = $2, counts = $3, samples = $4,
				window_start = least(window_start, $5), window_end = greatest(window_end, $6), paused = paused OR $7, updated_at = now()
				WHERE id = $1`, id, rules, c, samples, b.start, b.end, pause); err != nil {
				return err
			}
			if grown || (pause && !wasPause) {
				data["incident_id"], data["rules"], data["counts"], data["paused"] = id, rules, counts, pause || wasPause
				if err := s.emit(ctx, tx, sys, EventIn{Type: "incident.updated", NodeID: &root, Data: data}); err != nil {
					return err
				}
			}
		}
		if !pause {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE users SET writes_paused_at = now(), writes_paused_reason = $2
			WHERE id = $1 AND writes_paused_at IS NULL`, b.actor, "incident "+id.String()+": "+strings.Join(b.rules, ", "))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return s.emit(ctx, tx, sys, EventIn{Type: "user.writes_paused", Data: map[string]any{
			"user_id": b.actor, "email": email, "incident_id": id, "reason": "automatic: " + strings.Join(b.rules, ", ")}})
	})
}

// ---- Incidents (admins) ----

const incidentSelect = `SELECT i.id, i.actor_id, u.name, u.email, u.writes_paused_at IS NOT NULL, i.rules, i.status, i.window_start, i.window_end,
	i.counts, i.samples, i.paused, i.created_at, i.updated_at, i.resolved_at, i.resolved_by, ru.name, i.resolution
FROM incidents i JOIN users u ON u.id = i.actor_id LEFT JOIN users ru ON ru.id = i.resolved_by `

func (s *Service) queryIncidents(ctx context.Context, where string, args ...any) ([]Incident, error) {
	rows, err := s.DB.Query(ctx, incidentSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Incident{}
	for rows.Next() {
		var (
			in    Incident
			rby   *uuid.UUID
			rname *string
		)
		if err := rows.Scan(&in.ID, &in.Actor.ID, &in.Actor.Name, &in.Actor.Email, &in.ActorPaused, &in.Rules, &in.Status,
			&in.WindowStart, &in.WindowEnd, &in.Counts, &in.Samples, &in.Paused, &in.CreatedAt, &in.UpdatedAt,
			&in.ResolvedAt, &rby, &rname, &in.Resolution); err != nil {
			return nil, err
		}
		if rby != nil {
			in.ResolvedBy = &UserRef{ID: *rby, Name: deref(rname)}
		}
		if in.Samples == nil {
			in.Samples = []Sample{}
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// ListIncidents lists incidents, open first, newest first. status may be
// "open", "resolved" or "" (both).
func (s *Service) ListIncidents(ctx context.Context, a Actor, status string) ([]Incident, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	return s.queryIncidents(ctx, `WHERE $1 = '' OR i.status = $1 ORDER BY i.status = 'open' DESC, i.created_at DESC LIMIT 200`, status)
}

func (s *Service) GetIncident(ctx context.Context, a Actor, id uuid.UUID) (*Incident, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	is, err := s.queryIncidents(ctx, `WHERE i.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(is) == 0 {
		return nil, ErrNotFound
	}
	return &is[0], nil
}

// ResolveIncident closes an incident with a note, optionally resuming the
// person's writes. Later bursts open a new incident.
func (s *Service) ResolveIncident(ctx context.Context, a Actor, id uuid.UUID, note string, resume bool) (*Incident, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	in, err := s.GetIncident(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if in.Status != "open" {
		return nil, errf(ErrInvalid, "this incident is already resolved")
	}
	note = strings.TrimSpace(note)
	if note == "" {
		return nil, errf(ErrInvalid, "a note is required: what happened and what was done")
	}
	if resume && in.Actor.ID == a.User.ID {
		return nil, errf(ErrInvalid, "another admin has to resume your own changes")
	}
	root, err := s.RootID(ctx)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE incidents SET status = 'resolved', resolved_at = now(), resolved_by = $2, resolution = $3, updated_at = now()
			WHERE id = $1`, id, a.userID(), note); err != nil {
			return err
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: "incident.resolved", NodeID: &root, Data: map[string]any{
			"incident_id": id, "actor_id": in.Actor.ID, "actor_name": in.Actor.Name, "note": note, "resumed": resume}}); err != nil {
			return err
		}
		if resume {
			return s.setPause(ctx, tx, a, in.Actor.ID, false, "incident "+id.String()+" resolved: "+note)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetIncident(ctx, a, id)
}

// PauseWrites stops a person's changes everywhere (they keep reading);
// ResumeWrites lifts it. Admins can't do either to themselves.
func (s *Service) PauseWrites(ctx context.Context, a Actor, id uuid.UUID, reason string) (*User, error) {
	return s.pauseOrResume(ctx, a, id, true, reason)
}

func (s *Service) ResumeWrites(ctx context.Context, a Actor, id uuid.UUID, reason string) (*User, error) {
	return s.pauseOrResume(ctx, a, id, false, reason)
}

func (s *Service) pauseOrResume(ctx context.Context, a Actor, id uuid.UUID, pause bool, reason string) (*User, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if id == a.User.ID {
		return nil, errf(ErrInvalid, "another admin has to pause or resume your changes")
	}
	reason = strings.TrimSpace(reason)
	if pause && reason == "" {
		return nil, errf(ErrInvalid, "a reason is required")
	}
	if _, err := s.UserByID(ctx, id); err != nil {
		return nil, err
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return s.setPause(ctx, tx, a, id, pause, reason) })
	if err != nil {
		return nil, err
	}
	return s.UserByID(ctx, id)
}

func (s *Service) setPause(ctx context.Context, tx pgx.Tx, a Actor, id uuid.UUID, pause bool, reason string) error {
	q := `UPDATE users SET writes_paused_at = NULL, writes_paused_reason = NULL WHERE id = $1 AND writes_paused_at IS NOT NULL RETURNING email`
	typ := "user.writes_resumed"
	args := []any{id}
	if pause {
		q = `UPDATE users SET writes_paused_at = now(), writes_paused_reason = $2 WHERE id = $1 AND writes_paused_at IS NULL RETURNING email`
		typ = "user.writes_paused"
		args = append(args, reason)
	}
	var email string
	if err := tx.QueryRow(ctx, q, args...).Scan(&email); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // already so
		}
		return err
	}
	return s.emit(ctx, tx, a, EventIn{Type: typ, Data: map[string]any{"user_id": id, "email": email, "reason": reason}})
}

// ---- Bulk restore ----

type BulkRestoreIn struct {
	// Who and when: an incident's person and window, or explicit ones.
	IncidentID *uuid.UUID `json:"incident_id"`
	ActorID    *uuid.UUID `json:"actor_id"`
	From       *time.Time `json:"from"`
	To         *time.Time `json:"to"`
	// What to undo; each defaults to true.
	RestoreTrash     *bool `json:"restore_trash"`
	RollbackVersions *bool `json:"rollback_versions"`
	RevertRenames    *bool `json:"revert_renames"`
	DryRun           bool  `json:"dry_run"`
}

type BulkItem struct {
	NodeID uuid.UUID `json:"node_id"`
	Name   string    `json:"name"`
	Path   string    `json:"path"`
	At     time.Time `json:"at"`
	Detail string    `json:"detail,omitempty"`
	Error  string    `json:"error,omitempty"`
}

type BulkSet struct {
	Count int        `json:"count"`
	Items []BulkItem `json:"items"`
}

type BulkRestoreOut struct {
	DryRun  bool      `json:"dry_run"`
	ActorID uuid.UUID `json:"actor_id"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	// Trash: what the person trashed in the window and is still in the
	// trash. Versions: files whose current version is theirs from the
	// window, rolled back to the newest version from before it. Renames:
	// items they renamed, back to the name before the window.
	Trash    BulkSet `json:"trash"`
	Versions BulkSet `json:"versions"`
	Renames  BulkSet `json:"renames"`
	// Purged were deleted forever in the window and can't come back;
	// Created are files they made in the window (left alone).
	Purged  int `json:"purged"`
	Created int `json:"created"`
	// Failed lists items that couldn't be undone (a run, not a dry run).
	Failed []BulkItem `json:"failed"`
	// Remaining is what's left after this call's batch: call again.
	Remaining int `json:"remaining"`
}

const (
	bulkMaxWindow = 31 * 24 * time.Hour
	bulkBatch     = 500
	bulkListed    = 500
)

// BulkRestore undoes one person's changes in a time window: restores what
// they trashed, reverts their renames and rolls their new versions back.
// It acts as the admin through the system channel (so the guard ignores
// it), is idempotent (undone items no longer match), and a dry run returns
// the same counts and items without changing anything.
func (s *Service) BulkRestore(ctx context.Context, a Actor, in BulkRestoreIn) (*BulkRestoreOut, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	out := &BulkRestoreOut{DryRun: in.DryRun, Failed: []BulkItem{}}
	if in.IncidentID != nil {
		inc, err := s.GetIncident(ctx, a, *in.IncidentID)
		if err != nil {
			return nil, err
		}
		out.ActorID = inc.Actor.ID
		// The incident's window is its first to last counted change; a
		// minute either side catches the edges of the burst.
		out.From, out.To = inc.WindowStart.Add(-time.Minute), inc.WindowEnd.Add(time.Minute)
	}
	if in.ActorID != nil {
		out.ActorID = *in.ActorID
	}
	if in.From != nil {
		out.From = *in.From
	}
	if in.To != nil {
		out.To = *in.To
	}
	switch {
	case out.ActorID == uuid.Nil:
		return nil, errf(ErrInvalid, "actor_id (or incident_id) is required")
	case out.From.IsZero() || out.To.IsZero():
		return nil, errf(ErrInvalid, "from and to (or incident_id) are required")
	case !out.To.After(out.From):
		return nil, errf(ErrInvalid, "to must be after from")
	case out.To.Sub(out.From) > bulkMaxWindow:
		return nil, errf(ErrInvalid, "the window can be at most 31 days")
	}
	if _, err := s.UserByID(ctx, out.ActorID); err != nil {
		return nil, errf(ErrInvalid, "unknown person")
	}
	on := func(b *bool) bool { return b == nil || *b }
	who, from, to := out.ActorID, out.From, out.To

	var trash, renames, versions []BulkItem
	var renameTo map[uuid.UUID]string
	var rollTo map[uuid.UUID]uuid.UUID
	var err error
	if on(in.RestoreTrash) {
		if trash, err = s.bulkTrash(ctx, who, from, to); err != nil {
			return nil, err
		}
	}
	if on(in.RevertRenames) {
		if renames, renameTo, err = s.bulkRenames(ctx, who, from, to); err != nil {
			return nil, err
		}
	}
	if on(in.RollbackVersions) {
		if versions, rollTo, err = s.bulkVersions(ctx, who, from, to); err != nil {
			return nil, err
		}
	}
	if err := s.DB.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM events WHERE actor_id = $1 AND type = 'node.purged' AND at BETWEEN $2 AND $3),
			(SELECT count(*) FROM versions v JOIN nodes n ON n.id = v.node_id
			 WHERE v.created_by = $1 AND v.status = 'ready' AND v.number = 1 AND v.created_at BETWEEN $2 AND $3 AND n.trashed_at IS NULL)`,
		who, from, to).Scan(&out.Purged, &out.Created); err != nil {
		return nil, err
	}
	list := func(xs []BulkItem) BulkSet {
		if xs == nil {
			xs = []BulkItem{}
		}
		return BulkSet{Count: len(xs), Items: xs[:min(len(xs), bulkListed)]}
	}
	if in.DryRun {
		out.Trash, out.Renames, out.Versions = list(trash), list(renames), list(versions)
		return out, nil
	}

	// Trash first (a rename or rollback may be inside a trashed folder),
	// shallowest first (a folder before things trashed inside it earlier).
	// ForceManaged: undoing an attack restores managed files too.
	ra := Actor{User: a.User, Channel: "system", IP: a.IP, Agent: a.Agent, ForceManaged: true}
	budget := bulkBatch
	run := func(xs []BulkItem, do func(BulkItem) (string, error)) []BulkItem {
		var done []BulkItem
		for _, it := range xs {
			if budget == 0 {
				out.Remaining++
				continue
			}
			budget--
			detail, err := do(it)
			if err != nil {
				it.Error = errText(err)
				out.Failed = append(out.Failed, it)
				continue
			}
			if detail != "" {
				it.Detail = detail
			}
			done = append(done, it)
		}
		return done
	}
	restored := run(trash, func(it BulkItem) (string, error) {
		n, err := s.Restore(ctx, ra, it.NodeID)
		if err != nil {
			return "", err
		}
		if n.Name != it.Name {
			return "restored as " + n.Name, nil
		}
		return "", nil
	})
	renamed := run(renames, func(it BulkItem) (string, error) {
		name := renameTo[it.NodeID]
		_, err := s.Update(ctx, ra, it.NodeID, UpdateIn{Name: &name})
		return "", err
	})
	rolled := run(versions, func(it BulkItem) (string, error) {
		_, err := s.RestoreVersion(ctx, ra, it.NodeID, rollTo[it.NodeID])
		return "", err
	})
	out.Trash, out.Renames, out.Versions = list(restored), list(renamed), list(rolled)
	root, err := s.RootID(ctx)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		return s.emit(ctx, tx, a, EventIn{Type: "restore.bulk", NodeID: &root, Data: map[string]any{
			"actor_id": who, "from": from, "to": to, "incident_id": in.IncidentID,
			"restored": len(restored), "renamed": len(renamed), "rolled_back": len(rolled),
			"failed": len(out.Failed), "remaining": out.Remaining}})
	})
	return out, err
}

func errText(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Msg
	}
	return err.Error()
}

// scanBulk reads rows of (id, name, path, at, detail, extra...).
func scanBulk(rows pgx.Rows, extra func() []any) ([]BulkItem, error) {
	defer rows.Close()
	out := []BulkItem{}
	for rows.Next() {
		var it BulkItem
		dest := []any{&it.NodeID, &it.Name, &it.Path, &it.At, &it.Detail}
		if extra != nil {
			dest = append(dest, extra()...)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// bulkTrash: trash roots the person made in the window, still in the trash.
func (s *Service) bulkTrash(ctx context.Context, who uuid.UUID, from, to time.Time) ([]BulkItem, error) {
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.name, `+pathOf("n.id")+`, n.trashed_at, ''
		FROM nodes n WHERE n.trashed_root AND n.trashed_at IS NOT NULL AND n.trashed_by = $1 AND n.trashed_at BETWEEN $2 AND $3
		ORDER BY (SELECT count(*) FROM node_paths WHERE descendant_id = n.id), n.trashed_at`, who, from, to)
	if err != nil {
		return nil, err
	}
	return scanBulk(rows, nil)
}

// trashedInWindow is SQL for "n is live, or in the trash because of this
// person in this window" (so the trash restore brings it back first).
const trashedInWindow = `(n.trashed_at IS NULL OR EXISTS (SELECT 1 FROM node_paths tp JOIN nodes tr ON tr.id = tp.ancestor_id
	WHERE tp.descendant_id = n.id AND tr.trashed_root AND tr.trashed_by = $1 AND tr.trashed_at BETWEEN $2 AND $3))`

// bulkRenames: items the person renamed in the window whose name is still
// the one they gave it, back to the name before their first rename.
func (s *Service) bulkRenames(ctx context.Context, who uuid.UUID, from, to time.Time) ([]BulkItem, map[uuid.UUID]string, error) {
	rows, err := s.DB.Query(ctx, `WITH r AS (
			SELECT e.node_id, (array_agg(e.data->>'from' ORDER BY e.seq))[1] AS first_from,
			       (array_agg(e.data->>'to' ORDER BY e.seq DESC))[1] AS last_to, max(e.at) AS at
			FROM events e WHERE e.actor_id = $1 AND e.type = 'node.renamed' AND e.at BETWEEN $2 AND $3
			  AND e.channel <> 'system' AND e.node_id IS NOT NULL
			GROUP BY e.node_id)
		SELECT n.id, n.name, `+pathOf("n.id")+`, r.at, n.name || ' → ' || r.first_from, r.first_from
		FROM r JOIN nodes n ON n.id = r.node_id
		WHERE n.name = r.last_to AND r.first_from <> r.last_to AND `+trashedInWindow+`
		ORDER BY r.at`, who, from, to)
	if err != nil {
		return nil, nil, err
	}
	var back []string
	items, err := scanBulk(rows, func() []any {
		back = append(back, "")
		return []any{&back[len(back)-1]}
	})
	if err != nil {
		return nil, nil, err
	}
	names := map[uuid.UUID]string{}
	for i, it := range items {
		names[it.NodeID] = back[i]
	}
	return items, names, nil
}

// bulkVersions: files whose current version the person made in the
// window, with the newest version from before it to roll back to.
func (s *Service) bulkVersions(ctx context.Context, who uuid.UUID, from, to time.Time) ([]BulkItem, map[uuid.UUID]uuid.UUID, error) {
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.name, `+pathOf("n.id")+`, cv.created_at,
			'v' || cv.number || ' → v' || pv.number, pv.id
		FROM versions cv JOIN nodes n ON n.current_version_id = cv.id
		JOIN LATERAL (SELECT id, number FROM versions WHERE node_id = n.id AND status = 'ready' AND created_at < $2
			ORDER BY number DESC LIMIT 1) pv ON true
		WHERE cv.created_by = $1 AND cv.status = 'ready' AND cv.created_at BETWEEN $2 AND $3 AND `+trashedInWindow+`
		ORDER BY cv.created_at`, who, from, to)
	if err != nil {
		return nil, nil, err
	}
	var prev []*uuid.UUID
	items, err := scanBulk(rows, func() []any {
		prev = append(prev, new(uuid.UUID))
		return []any{prev[len(prev)-1]}
	})
	if err != nil {
		return nil, nil, err
	}
	target := map[uuid.UUID]uuid.UUID{}
	for i, it := range items {
		target[it.NodeID] = *prev[i]
	}
	return items, target, nil
}
