package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// LiveUpload is an upload someone started and hasn't finished.
type LiveUpload struct {
	UploadID      uuid.UUID  `json:"upload_id"`
	Name          string     `json:"name"`
	Size          int64      `json:"size"`
	UploadedBytes *int64     `json:"uploaded_bytes"`
	ParentID      *uuid.UUID `json:"parent_id"`
	ParentName    string     `json:"parent_name"`
	User          *LiveUser  `json:"user"`
	ViaLink       bool       `json:"via_link"`
	CreatedAt     time.Time  `json:"created_at"`

	p pendingVersion
}

type LiveUser struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}

// LiveJob is worker processing of one file version.
type LiveJob struct {
	NodeID    uuid.UUID `json:"node_id"`
	VersionID uuid.UUID `json:"version_id"`
	Name      string    `json:"name"`
	Stage     string    `json:"stage"`  // extract | embed | media | transcribe
	Status    string    `json:"status"` // queued | running | retrying | failed
	Attempts  int       `json:"attempts"`
	Since     time.Time `json:"since"`
	Error     string    `json:"error,omitempty"`
}

type QueueCounts struct {
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Failed24h int `json:"failed_24h"`
}

type LiveActivity struct {
	Uploads    []LiveUpload            `json:"uploads"`
	Processing []LiveJob               `json:"processing"`
	Queue      map[string]*QueueCounts `json:"queue"`
	// Deferred is the low-priority backlog (deferred.go), admins' view
	// only; its queued jobs are not in Queue or Processing.
	Deferred *DeferredQueue `json:"deferred,omitempty"`
}

const (
	liveProgressLookups = 20
	restrictedLabel     = "(restricted area)"
)

// Live reports what's running: unfinished uploads and the worker's jobs.
// scope "mine" is the caller's own; "all" (admins) is everyone's. Names
// inside restricted areas the admin can't read themselves are masked: this
// view never works as an override.
func (s *Service) Live(ctx context.Context, a Actor, scope string) (*LiveActivity, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	all := scope == "all"
	if all {
		if err := requireAdmin(a); err != nil {
			return nil, err
		}
	}
	out := &LiveActivity{Uploads: []LiveUpload{}, Processing: []LiveJob{}}

	rows, err := s.DB.Query(ctx, `SELECT v.id, `+pendingCols+`, coalesce(p.name, ''), u.id, u.name, u.email,
			drive_access_rank($1, $2, $6, n.id) >= $5
		FROM versions v JOIN nodes n ON n.id = v.node_id
		LEFT JOIN nodes p ON p.id = n.parent_id
		LEFT JOIN users u ON u.id = v.created_by
		WHERE v.status = 'pending' AND v.created_at > now() - make_interval(secs => $3)
		  AND ($4 OR (v.created_by = $1 AND v.link_id IS NULL))
		ORDER BY v.created_at DESC LIMIT 100`, a.User.ID, a.User.IsStaff, uploadMaxAge.Seconds(), all, RankViewer, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var (
			lu            LiveUpload
			status        string
			uid           *uuid.UUID
			uname, uemail *string
			readable      bool
		)
		dest := append([]any{&lu.UploadID}, lu.p.dest(&status)...)
		dest = append(dest, &lu.ParentName, &uid, &uname, &uemail, &readable)
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return nil, err
		}
		lu.Name, lu.Size, lu.CreatedAt, lu.ViaLink = lu.p.name, lu.p.size, lu.p.createdAt, lu.p.linkID != nil
		pid := lu.p.parentID
		lu.ParentID = &pid
		if !readable {
			lu.Name, lu.ParentName, lu.ParentID = restrictedLabel, restrictedLabel, nil
		}
		if uid != nil && lu.p.linkID == nil {
			lu.User = &LiveUser{ID: *uid, Name: deref(uname), Email: deref(uemail)}
		}
		out.Uploads = append(out.Uploads, lu)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.uploadProgress(ctx, out.Uploads[:min(len(out.Uploads), liveProgressLookups)])

	jrows, err := s.DB.Query(ctx, `SELECT j.kind, j.status, j.attempts, coalesce(j.locked_at, j.finished_at, j.created_at), coalesce(j.last_error, ''),
			v.id, n.id, n.name, drive_access_rank($1, $2, $5, n.id) >= $4
		FROM jobs j
		JOIN versions v ON v.id::text = j.payload->>'version_id'
		JOIN nodes n ON n.id = v.node_id
		WHERE j.kind IN ('extract', 'embed', 'media', 'transcribe')
		  AND (j.status IN ('queued', 'running') OR (j.status = 'failed' AND j.finished_at > now() - interval '24 hours'))
		  AND NOT (j.status = 'queued' AND coalesce(j.payload->>'priority', '') = 'deferred') -- counted in deferred, not listed one by one (coalesce: NOT of NULL would drop every normal job)
		  AND ($3 OR v.created_by = $1)
		ORDER BY j.id DESC LIMIT 50`, a.User.ID, a.User.IsStaff, all, RankViewer, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	for jrows.Next() {
		var j LiveJob
		var readable bool
		if err := jrows.Scan(&j.Stage, &j.Status, &j.Attempts, &j.Since, &j.Error, &j.VersionID, &j.NodeID, &j.Name, &readable); err != nil {
			jrows.Close()
			return nil, err
		}
		if j.Status == "queued" && j.Attempts > 0 {
			j.Status = "retrying"
		}
		if j.Status != "retrying" && j.Status != "failed" {
			j.Error = ""
		}
		if !readable {
			j.Name, j.Error = restrictedLabel, ""
		}
		out.Processing = append(out.Processing, j)
	}
	jrows.Close()
	if err := jrows.Err(); err != nil {
		return nil, err
	}

	if all {
		out.Queue = map[string]*QueueCounts{"extract": {}, "embed": {}, "media": {}, "transcribe": {}}
		qrows, err := s.DB.Query(ctx, `SELECT kind,
				count(*) FILTER (WHERE status = 'queued' AND payload->>'priority' IS DISTINCT FROM 'deferred'),
				count(*) FILTER (WHERE status = 'running'),
				count(*) FILTER (WHERE status = 'failed' AND finished_at > now() - interval '24 hours')
			FROM jobs WHERE kind IN ('extract', 'embed', 'media', 'transcribe') AND status IN ('queued', 'running', 'failed') GROUP BY kind`)
		if err != nil {
			return nil, err
		}
		for qrows.Next() {
			var kind string
			var c QueueCounts
			if err := qrows.Scan(&kind, &c.Queued, &c.Running, &c.Failed24h); err != nil {
				qrows.Close()
				return nil, err
			}
			out.Queue[kind] = &c
		}
		qrows.Close()
		if err := qrows.Err(); err != nil {
			return nil, err
		}
		if out.Deferred, err = s.deferredQueue(ctx); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// uploadProgress asks storage how far each upload has got, a few at a time.
// A lookup that fails just leaves uploaded_bytes null.
func (s *Service) uploadProgress(ctx context.Context, us []LiveUpload) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i := range us {
		wg.Add(1)
		sem <- struct{}{}
		go func(u *LiveUpload) {
			defer wg.Done()
			defer func() { <-sem }()
			var n int64
			if u.p.multipartID != nil {
				have, err := s.Blob.ListParts(ctx, u.p.key, *u.p.multipartID)
				if err != nil {
					return
				}
				for _, x := range u.p.goodParts(have) {
					n += x.Size
				}
			} else if size, err := s.Blob.Size(ctx, u.p.key); err == nil {
				n = size
			} else if !errors.Is(err, blob.ErrNotFound) {
				return
			}
			u.UploadedBytes = &n
		}(&us[i])
	}
	wg.Wait()
}
