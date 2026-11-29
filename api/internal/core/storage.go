package core

import (
	"context"
	"math"
	"time"

	"github.com/google/uuid"
)

// Storage use per project (top-level folder) and what it costs.

// CostRates price storage and downloads for the monthly estimate. Defaults
// are AWS S3 Standard in ap-southeast-2 (Sydney), first pricing tier, USD:
// storage $0.025 per GB-month, data transfer out to the internet $0.114
// per GB. Requests, the free 100 GB of egress and tiers beyond 50 TB
// (storage) or 10 TB (egress) are ignored. AWS's "GB" here is 2^30 bytes.
type CostRates struct {
	Currency       string  `json:"currency"`
	StorageGBMonth float64 `json:"storage_per_gb_month"`
	EgressGB       float64 `json:"egress_per_gb"`
}

func DefaultCostRates() CostRates {
	return CostRates{Currency: "USD", StorageGBMonth: 0.025, EgressGB: 0.114}
}

func (r CostRates) orDefault() CostRates {
	d := DefaultCostRates()
	if r.Currency == "" {
		r.Currency = d.Currency
	}
	if r.StorageGBMonth <= 0 {
		r.StorageGBMonth = d.StorageGBMonth
	}
	if r.EgressGB <= 0 {
		r.EgressGB = d.EgressGB
	}
	return r
}

type ProjectStorage struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	// CurrentBytes: current versions of files not in the trash.
	// VersionsBytes: everything stored, every version, the trash included.
	// TrashBytes: the part of that held by items in the trash.
	CurrentBytes  int64 `json:"current_bytes"`
	VersionsBytes int64 `json:"versions_bytes"`
	TrashBytes    int64 `json:"trash_bytes"`
	Files         int64 `json:"files"`
	TrashedFiles  int64 `json:"trashed_files"`
	// Growth over the last 30 days: bytes of versions stored, and files created.
	AddedBytes30d int64  `json:"added_bytes_30d"`
	AddedFiles30d int64  `json:"added_files_30d"`
	QuotaBytes    *int64 `json:"quota_bytes"`
}

type StorageTotals struct {
	CurrentBytes    int64 `json:"current_bytes"`
	VersionsBytes   int64 `json:"versions_bytes"`
	TrashBytes      int64 `json:"trash_bytes"`
	DerivativeBytes int64 `json:"derivative_bytes"` // thumbnails, previews
	Files           int64 `json:"files"`
	AddedBytes30d   int64 `json:"added_bytes_30d"`
	// Tiers splits what versions hold by storage tier; nil when archive is off.
	Tiers *TierBytes `json:"tiers,omitempty"`
}

// TierBytes: each distinct stored object counted once, in its tier. A tier
// counts what the drive has marked, whether or not storage has moved it yet.
type TierBytes struct {
	StandardBytes int64 `json:"standard_bytes"`
	ArchiveBytes  int64 `json:"archive_bytes"`
	DeepBytes     int64 `json:"deep_bytes"`
}

type CostEstimate struct {
	CostRates
	StoredGB     float64 `json:"stored_gb"`
	StorageCost  float64 `json:"storage_monthly"`
	EgressGB30d  float64 `json:"egress_gb_30d"`
	Downloads30d int64   `json:"downloads_30d"`
	EgressCost   float64 `json:"egress_monthly"`
	TotalMonthly float64 `json:"total_monthly"`
}

type StorageReport struct {
	Projects []ProjectStorage `json:"projects"`
	Totals   StorageTotals    `json:"totals"`
	Cost     CostEstimate     `json:"cost"`
	At       time.Time        `json:"at"`
}

// Storage reports bytes and growth per top-level folder, totals, and a
// monthly cost estimate from what is stored now plus the last 30 days of
// downloads. One pass over the tree: ~0.5 s at 120k files.
func (s *Service) Storage(ctx context.Context, a Actor) (*StorageReport, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	out := &StorageReport{Projects: []ProjectStorage{}, At: time.Now().UTC()}
	// f: every file under each project. obj: each stored object once per
	// project (restored versions share one).
	rows, err := s.DB.Query(ctx, `WITH top AS (
			SELECT t.id, t.name FROM nodes t JOIN nodes r ON r.id = t.parent_id AND r.parent_id IS NULL
			WHERE t.kind = 'folder' AND t.trashed_at IS NULL),
		f AS MATERIALIZED (
			SELECT np.ancestor_id AS top, n.id, n.size, n.trashed_at IS NOT NULL AS trashed, n.current_version_id, n.created_at
			FROM top JOIN node_paths np ON np.ancestor_id = top.id JOIN nodes n ON n.id = np.descendant_id
			WHERE n.kind = 'file'),
		fa AS (
			SELECT top,
				coalesce(sum(size) FILTER (WHERE NOT trashed AND current_version_id IS NOT NULL), 0) AS cur,
				count(*) FILTER (WHERE NOT trashed AND current_version_id IS NOT NULL) AS files,
				count(*) FILTER (WHERE trashed AND current_version_id IS NOT NULL) AS tfiles,
				count(*) FILTER (WHERE NOT trashed AND current_version_id IS NOT NULL AND created_at > now() - interval '30 days') AS added
			FROM f GROUP BY top),
		obj AS (
			SELECT f.top, v.object_key, min(v.size) AS size, bool_or(f.trashed) AS trashed, min(v.created_at) AS at
			FROM f JOIN versions v ON v.node_id = f.id AND v.status = 'ready'
			GROUP BY f.top, v.object_key),
		oa AS (
			SELECT top, sum(size) AS stored, coalesce(sum(size) FILTER (WHERE trashed), 0) AS trash,
				coalesce(sum(size) FILTER (WHERE at > now() - interval '30 days'), 0) AS added
			FROM obj GROUP BY top)
		SELECT top.id, top.name, coalesce(fa.cur, 0), coalesce(oa.stored, 0), coalesce(oa.trash, 0),
			coalesce(fa.files, 0), coalesce(fa.tfiles, 0), coalesce(oa.added, 0), coalesce(fa.added, 0), p.quota_bytes
		FROM top LEFT JOIN fa ON fa.top = top.id LEFT JOIN oa ON oa.top = top.id
		LEFT JOIN folder_policies p ON p.node_id = top.id
		ORDER BY 4 DESC, top.name`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p ProjectStorage
		if err := rows.Scan(&p.ID, &p.Name, &p.CurrentBytes, &p.VersionsBytes, &p.TrashBytes, &p.Files, &p.TrashedFiles,
			&p.AddedBytes30d, &p.AddedFiles30d, &p.QuotaBytes); err != nil {
			rows.Close()
			return nil, err
		}
		out.Projects = append(out.Projects, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	t := &out.Totals
	var arch, deep int64
	if err := s.DB.QueryRow(ctx, `WITH obj AS (
			SELECT v.object_key, min(v.size) AS size, bool_and(n.trashed_at IS NOT NULL) AS trashed, min(v.created_at) AS at,
				-- a watch row (untagged, kept in case storage moves it) counts where storage last saw it
				min(CASE WHEN ot.release_after IS NULL THEN ot.tier
				         WHEN ot.confirmed_class = 'DEEP_ARCHIVE' THEN 'deep'
				         WHEN ot.confirmed_class = 'GLACIER_IR' THEN 'archive' END) AS tier
			FROM versions v JOIN nodes n ON n.id = v.node_id LEFT JOIN object_tiers ot ON ot.object_key = v.object_key
			WHERE v.status = 'ready' GROUP BY v.object_key)
		SELECT
			(SELECT coalesce(sum(size), 0) FROM nodes WHERE kind = 'file' AND trashed_at IS NULL AND current_version_id IS NOT NULL),
			(SELECT count(*) FROM nodes WHERE kind = 'file' AND trashed_at IS NULL AND current_version_id IS NOT NULL),
			coalesce(sum(size), 0), coalesce(sum(size) FILTER (WHERE trashed), 0),
			coalesce(sum(size) FILTER (WHERE at > now() - interval '30 days'), 0),
			(SELECT coalesce(sum(size), 0) FROM derivatives),
			coalesce(sum(size) FILTER (WHERE tier = 'archive'), 0), coalesce(sum(size) FILTER (WHERE tier = 'deep'), 0)
		FROM obj`).Scan(&t.CurrentBytes, &t.Files, &t.VersionsBytes, &t.TrashBytes, &t.AddedBytes30d, &t.DerivativeBytes, &arch, &deep); err != nil {
		return nil, err
	}
	if s.archiveOn() {
		t.Tiers = &TierBytes{StandardBytes: t.VersionsBytes - arch - deep, ArchiveBytes: arch, DeepBytes: deep}
	}

	// Egress: each audited download counts the whole file once (resumed
	// ranges aren't audited); zips record their bytes; a link download is
	// costed at the file's current size. Inline previews aren't counted.
	c := &out.Cost
	c.CostRates = s.Costs.orDefault()
	var egress int64
	if err := s.DB.QueryRow(ctx, `SELECT count(*), coalesce(sum(CASE
			WHEN e.type = 'download.zip' THEN (e.data->>'bytes')::bigint
			WHEN e.type = 'file.downloaded' THEN coalesce(v.size,(e.data->>'bytes')::bigint)
			ELSE n.size END), 0)
		FROM events e
		LEFT JOIN versions v ON e.type = 'file.downloaded' AND v.id = (e.data->>'version_id')::uuid
		LEFT JOIN nodes n ON e.type = 'link.used' AND n.id = e.node_id
		WHERE e.at > now() - interval '30 days'
		  AND (e.type IN ('file.downloaded', 'download.zip') OR (e.type = 'link.used' AND e.data->>'action' = 'download'))`).
		Scan(&c.Downloads30d, &egress); err != nil {
		return nil, err
	}
	const gb = 1 << 30
	c.StoredGB = round2(float64(t.VersionsBytes+t.DerivativeBytes) / gb)
	c.EgressGB30d = round2(float64(egress) / gb)
	c.StorageCost = round2(float64(t.VersionsBytes+t.DerivativeBytes) / gb * c.StorageGBMonth)
	c.EgressCost = round2(float64(egress) / gb * c.EgressGB)
	c.TotalMonthly = round2(c.StorageCost + c.EgressCost)
	return out, nil
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
