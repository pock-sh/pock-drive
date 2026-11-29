package core

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Overview is the admin monitoring page: totals, health and activity over a
// window of days (Sydney calendar days).
type Overview struct {
	Totals       *Stats         `json:"totals"`
	Health       Health         `json:"health"`
	Daily        []DayActivity  `json:"daily"`
	Storage      []DayStorage   `json:"storage"`
	Jobs         []JobCount     `json:"jobs"`
	Failures     []JobFailure   `json:"failures"`
	TopFolders   []FolderSize   `json:"top_folders"`
	ActivePeople []ActivePerson `json:"active_people"`
}

type Health struct {
	DB       string     `json:"db"`
	S3       string     `json:"s3"`
	Embedder string     `json:"embedder"`
	Jobs     JobsHealth `json:"jobs"`
}

type JobsHealth struct {
	Queued         int64      `json:"queued"`
	Running        int64      `json:"running"`
	Failed24h      int64      `json:"failed_24h"`
	OldestQueuedS  int64      `json:"oldest_queued_seconds"`
	LastFinishedAt *time.Time `json:"last_finished_at"`
}

type DayActivity struct {
	Date        string `json:"date"`
	Uploads     int64  `json:"uploads"`
	UploadBytes int64  `json:"upload_bytes"`
	Downloads   int64  `json:"downloads"`
	ActiveUsers int64  `json:"active_users"`
	Searches    int64  `json:"searches"`
	LinkUses    int64  `json:"link_uses"`
}

type DayStorage struct {
	Date  string `json:"date"`
	Bytes int64  `json:"bytes"`
}

type JobCount struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Count  int64  `json:"count"`
}

type JobFailure struct {
	ID        int64      `json:"id"`
	Kind      string     `json:"kind"`
	LastError string     `json:"last_error"`
	Attempts  int        `json:"attempts"`
	At        *time.Time `json:"at"`
}

type FolderSize struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Bytes int64     `json:"bytes"`
	Files int64     `json:"files"`
}

type ActivePerson struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Email      string     `json:"email"`
	Events     int64      `json:"events"`
	LastSeenAt *time.Time `json:"last_seen_at"`
}

const overviewTZ = "Australia/Sydney"

func (s *Service) Overview(ctx context.Context, a Actor, days int) (*Overview, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	if days <= 0 || days > 365 {
		days = 30
	}
	totals, err := s.Stats(ctx, a)
	if err != nil {
		return nil, err
	}
	o := &Overview{Totals: totals, Daily: []DayActivity{}, Storage: []DayStorage{}, Jobs: []JobCount{},
		Failures: []JobFailure{}, TopFolders: []FolderSize{}, ActivePeople: []ActivePerson{}}

	o.Health = s.health(ctx)

	if s.DB.IsSQLite() {
		return s.overviewSQLite(ctx, o, days)
	}

	rows, err := s.DB.Query(ctx, `WITH d AS (
			SELECT generate_series((now() AT TIME ZONE $2)::date - ($1::int - 1), (now() AT TIME ZONE $2)::date, interval '1 day')::date AS day),
		e AS (
			SELECT (at AT TIME ZONE $2)::date AS day, type, actor_id, data,
				actor_id IN (SELECT id FROM users WHERE kind = 'service') AS service FROM events
			WHERE at >= now() - make_interval(days => $1::int + 1))
		SELECT to_char(d.day, 'YYYY-MM-DD'),
			count(e.*) FILTER (WHERE e.type IN ('file.created', 'file.updated') AND NOT (e.data ? 'restored_from')),
			coalesce(sum((e.data->>'size')::bigint) FILTER (WHERE e.type IN ('file.created', 'file.updated') AND NOT (e.data ? 'restored_from')), 0),
			count(e.*) FILTER (WHERE e.type IN ('file.downloaded', 'download.zip')
				OR (e.type = 'link.used' AND e.data->>'action' = 'download')),
			count(DISTINCT e.actor_id) FILTER (WHERE NOT e.service), -- people, not service accounts
			count(e.*) FILTER (WHERE e.type = 'search.performed'),
			count(e.*) FILTER (WHERE e.type = 'link.used')
		FROM d LEFT JOIN e ON e.day = d.day
		GROUP BY d.day ORDER BY d.day`, days, overviewTZ)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r DayActivity
		if err := rows.Scan(&r.Date, &r.Uploads, &r.UploadBytes, &r.Downloads, &r.ActiveUsers, &r.Searches, &r.LinkUses); err != nil {
			rows.Close()
			return nil, err
		}
		o.Daily = append(o.Daily, r)
	}
	rows.Close()

	// Stored bytes per day: each object counts once, from when it first
	// appeared (restores share objects). Purged objects are gone entirely.
	rows, err = s.DB.Query(ctx, `WITH obj AS (
			SELECT object_key, min(size) AS size, (min(created_at) AT TIME ZONE $2)::date AS day
			FROM versions WHERE status = 'ready' GROUP BY object_key),
		d AS (
			SELECT generate_series((now() AT TIME ZONE $2)::date - ($1::int - 1), (now() AT TIME ZONE $2)::date, interval '1 day')::date AS day)
		SELECT to_char(d.day, 'YYYY-MM-DD'), coalesce((SELECT sum(size) FROM obj WHERE obj.day <= d.day), 0)
		FROM d ORDER BY d.day`, days, overviewTZ)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r DayStorage
		if err := rows.Scan(&r.Date, &r.Bytes); err != nil {
			rows.Close()
			return nil, err
		}
		o.Storage = append(o.Storage, r)
	}
	rows.Close()

	rows, err = s.DB.Query(ctx, `SELECT kind, status, count(*) FROM jobs
		WHERE status IN ('queued', 'running') OR created_at > now() - make_interval(days => $1::int)
		GROUP BY kind, status ORDER BY kind, status`, days)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r JobCount
		if err := rows.Scan(&r.Kind, &r.Status, &r.Count); err != nil {
			rows.Close()
			return nil, err
		}
		o.Jobs = append(o.Jobs, r)
	}
	rows.Close()

	rows, err = s.DB.Query(ctx, `SELECT id, kind, coalesce(last_error, ''), attempts, finished_at FROM jobs
		WHERE status = 'failed' ORDER BY finished_at DESC NULLS LAST LIMIT 20`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r JobFailure
		if err := rows.Scan(&r.ID, &r.Kind, &r.LastError, &r.Attempts, &r.At); err != nil {
			rows.Close()
			return nil, err
		}
		o.Failures = append(o.Failures, r)
	}
	rows.Close()

	rows, err = s.DB.Query(ctx, `SELECT t.id, t.name, coalesce(sum(n.size), 0), count(n.*)
		FROM nodes t
		JOIN nodes root ON root.id = t.parent_id AND root.parent_id IS NULL
		LEFT JOIN node_paths np ON np.ancestor_id = t.id
		LEFT JOIN nodes n ON n.id = np.descendant_id AND n.kind = 'file' AND n.trashed_at IS NULL AND n.current_version_id IS NOT NULL
		WHERE t.kind = 'folder' AND t.trashed_at IS NULL
		GROUP BY t.id, t.name ORDER BY 3 DESC, t.name LIMIT 10`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r FolderSize
		if err := rows.Scan(&r.ID, &r.Name, &r.Bytes, &r.Files); err != nil {
			rows.Close()
			return nil, err
		}
		o.TopFolders = append(o.TopFolders, r)
	}
	rows.Close()

	rows, err = s.DB.Query(ctx, `SELECT u.id, u.name, u.email, count(*), u.last_seen_at
		FROM events e JOIN users u ON u.id = e.actor_id AND u.kind = 'person'
		WHERE e.at >= now() - make_interval(days => $1::int)
		GROUP BY u.id ORDER BY 4 DESC LIMIT 10`, days)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ActivePerson
		if err := rows.Scan(&r.ID, &r.Name, &r.Email, &r.Events, &r.LastSeenAt); err != nil {
			rows.Close()
			return nil, err
		}
		o.ActivePeople = append(o.ActivePeople, r)
	}
	rows.Close()
	return o, rows.Err()
}

func (s *Service) health(ctx context.Context) Health {
	h := Health{DB: "ok", S3: "ok", Embedder: "disabled"}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.DB.Ping(cctx); err != nil {
		h.DB = "unreachable"
	}
	if err := s.Blob.Ping(cctx); err != nil {
		h.S3 = "unreachable"
	}
	if s.Embed.Enabled() {
		h.Embedder = "ok"
		if err := s.Embed.Health(cctx); err != nil {
			h.Embedder = "unreachable"
		}
	}
	// Deferred jobs wait on purpose (deferred.go): not counted as queued or
	// as the oldest waiting, so a backlog of them never looks like a stuck
	// worker. Admins see them apart (totals.jobs_deferred).
	_ = s.DB.QueryRow(cctx, `SELECT
		count(*) FILTER (WHERE status = 'queued' AND payload->>'priority' IS DISTINCT FROM 'deferred'),
		count(*) FILTER (WHERE status = 'running'),
		count(*) FILTER (WHERE status = 'failed' AND finished_at > now() - interval '24 hours'),
		coalesce(extract(epoch FROM now() - min(created_at) FILTER (WHERE status = 'queued' AND run_after <= now()
			AND payload->>'priority' IS DISTINCT FROM 'deferred'))::bigint, 0),
		max(finished_at) FILTER (WHERE status = 'done')
		FROM jobs`).Scan(&h.Jobs.Queued, &h.Jobs.Running, &h.Jobs.Failed24h, &h.Jobs.OldestQueuedS, &h.Jobs.LastFinishedAt)
	return h
}

func (s *Service) overviewSQLite(ctx context.Context, o *Overview, days int) (*Overview, error) {
	now := time.Now().UTC()
	dayIdx := make(map[string]int, days)
	for i := days - 1; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format("2006-01-02")
		dayIdx[d] = len(o.Daily)
		o.Daily = append(o.Daily, DayActivity{Date: d})
		o.Storage = append(o.Storage, DayStorage{Date: d})
	}

	cutoff := now.AddDate(0, 0, -days).Format(time.RFC3339)
	if rows, err := s.DB.Query(ctx, `SELECT substr(at, 1, 10), type FROM events WHERE at >= $1`, cutoff); err == nil {
		for rows.Next() {
			var d, typ string
			if rows.Scan(&d, &typ) == nil {
				if idx, ok := dayIdx[d]; ok {
					switch typ {
					case "file.created", "file.updated":
						o.Daily[idx].Uploads++
					case "file.downloaded", "file.viewed", "link.downloaded":
						o.Daily[idx].Downloads++
					case "search":
						o.Daily[idx].Searches++
					}
				}
			}
		}
		rows.Close()
	}

	if o.Totals != nil && len(o.Storage) > 0 {
		o.Storage[len(o.Storage)-1].Bytes = o.Totals.StorageBytes
	}

	if rows, err := s.DB.Query(ctx, `
		SELECT n.id, n.name,
			coalesce((SELECT sum(c.size) FROM nodes c WHERE c.parent_id = n.id AND c.deleted_at IS NULL), 0),
			coalesce((SELECT count(*) FROM nodes c WHERE c.parent_id = n.id AND c.kind = 'file' AND c.deleted_at IS NULL), 0)
		FROM nodes n
		WHERE n.kind = 'folder' AND n.deleted_at IS NULL AND n.parent_id IS NOT NULL
		ORDER BY 3 DESC, n.name ASC
		LIMIT 6`); err == nil {
		for rows.Next() {
			var f FolderSize
			if rows.Scan(&f.ID, &f.Name, &f.Bytes, &f.Files) == nil {
				o.TopFolders = append(o.TopFolders, f)
			}
		}
		rows.Close()
	}
	return o, nil
}
