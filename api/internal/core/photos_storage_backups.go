package core

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// Photos returns readable image and video nodes sorted newest-first for the Photos Timeline view.
func (s *Service) Photos(ctx context.Context, a Actor, mediaFilter string, limit int) (*Page[*Node], error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	if limit <= 0 || limit > 400 {
		limit = 240
	}
	uid, staff := userArgs(a)
	mimeClause := `(n.mime LIKE 'image/%' OR n.mime LIKE 'video/%')`
	switch strings.ToLower(strings.TrimSpace(mediaFilter)) {
	case "image", "images", "photo", "photos":
		mimeClause = `n.mime LIKE 'image/%'`
	case "video", "videos":
		mimeClause = `n.mime LIKE 'video/%'`
	}

	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.trashed_at IS NULL AND n.kind = 'file' AND n.current_version_id IS NOT NULL
		AND `+mimeClause+`
		AND ((NOT n.restricted AND n.parent_id IN (SELECT drive_readable($1::uuid, $2::boolean, $3,
				ARRAY(SELECT id FROM nodes WHERE kind = 'folder' AND trashed_at IS NULL))))
			OR ((n.restricted OR EXISTS (SELECT 1 FROM grants g WHERE g.node_id = n.id))
				AND drive_access_rank($1::uuid, $2::boolean, $3, n.id) >= 1))
		ORDER BY COALESCE(n.modified_at, n.updated_at) DESC LIMIT $4`, uid, staff, a.User.IsAdmin(), limit)
	if err != nil {
		return nil, err
	}
	items, err := s.collect(ctx, a, rows)
	if err == nil {
		err = s.addTags(ctx, a, items)
	}
	if items == nil {
		items = make([]*Node, 0)
	}
	return &Page[*Node]{Items: items}, err
}

type StorageCategory struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Count int    `json:"count"`
}

type StorageDupGroup struct {
	Hash             string  `json:"hash"`
	Size             int64   `json:"size"`
	ReclaimableBytes int64   `json:"reclaimable_bytes"`
	Nodes            []*Node `json:"nodes"`
}

type StorageInsightsOut struct {
	TotalBytes       int64             `json:"total_bytes"`
	TotalFiles       int               `json:"total_files"`
	ReclaimableBytes int64             `json:"reclaimable_bytes"`
	Categories       []StorageCategory `json:"categories"`
	Largest          []*Node           `json:"largest"`
	DuplicateGroups  []StorageDupGroup `json:"duplicate_groups"`
}

func classifyMime(mimeStr, name string) string {
	m := strings.ToLower(mimeStr)
	ext := ""
	if i := strings.LastIndex(name, "."); i >= 0 {
		ext = strings.ToLower(name[i+1:])
	}
	switch {
	case strings.HasPrefix(m, "video/") || ext == "mp4" || ext == "mov" || ext == "mkv" || ext == "webm":
		return "Videos"
	case strings.HasPrefix(m, "image/") || ext == "jpg" || ext == "jpeg" || ext == "png" || ext == "webp" || ext == "heic" || ext == "gif":
		return "Images"
	case strings.HasPrefix(m, "audio/") || ext == "mp3" || ext == "wav" || ext == "flac" || ext == "m4a" || ext == "ogg":
		return "Audio"
	case strings.Contains(m, "zip") || strings.Contains(m, "tar") || strings.Contains(m, "gzip") || strings.Contains(m, "7z") || ext == "zip" || ext == "tar" || ext == "gz" || ext == "rar" || ext == "dmg":
		return "Archives"
	case strings.HasPrefix(m, "text/") || strings.Contains(m, "pdf") || strings.Contains(m, "json") || strings.Contains(m, "document") || ext == "md" || ext == "pdf" || ext == "docx" || ext == "rs" || ext == "go" || ext == "ts" || ext == "py":
		return "Docs & Code"
	default:
		return "Other"
	}
}

// StorageInsights computes storage breakdown by category, top 20 largest files, and exact hash duplicate groups.
func (s *Service) StorageInsights(ctx context.Context, a Actor) (*StorageInsightsOut, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	uid, staff := userArgs(a)

	rows, err := s.DB.Query(ctx, `SELECT n.mime, n.name, n.size FROM nodes n
		WHERE n.trashed_at IS NULL AND n.kind = 'file' AND n.current_version_id IS NOT NULL
		AND ((NOT n.restricted AND n.parent_id IN (SELECT drive_readable($1::uuid, $2::boolean, $3,
				ARRAY(SELECT id FROM nodes WHERE kind = 'folder' AND trashed_at IS NULL))))
			OR ((n.restricted OR EXISTS (SELECT 1 FROM grants g WHERE g.node_id = n.id))
				AND drive_access_rank($1::uuid, $2::boolean, $3, n.id) >= 1))`, uid, staff, a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	catMap := map[string]*StorageCategory{}
	order := []string{"Videos", "Images", "Audio", "Docs & Code", "Archives", "Other"}
	for _, k := range order {
		catMap[k] = &StorageCategory{Name: k}
	}
	var totalBytes int64
	var totalFiles int
	for rows.Next() {
		var mimeStr, name string
		var sz int64
		if err := rows.Scan(&mimeStr, &name, &sz); err == nil {
			totalBytes += sz
			totalFiles++
			cat := classifyMime(mimeStr, name)
			catMap[cat].Bytes += sz
			catMap[cat].Count++
		}
	}
	rows.Close()

	cats := make([]StorageCategory, 0, len(order))
	for _, k := range order {
		if catMap[k].Count > 0 {
			cats = append(cats, *catMap[k])
		}
	}

	lRows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.trashed_at IS NULL AND n.kind = 'file' AND n.current_version_id IS NOT NULL
		AND ((NOT n.restricted AND n.parent_id IN (SELECT drive_readable($1::uuid, $2::boolean, $3,
				ARRAY(SELECT id FROM nodes WHERE kind = 'folder' AND trashed_at IS NULL))))
			OR ((n.restricted OR EXISTS (SELECT 1 FROM grants g WHERE g.node_id = n.id))
				AND drive_access_rank($1::uuid, $2::boolean, $3, n.id) >= 1))
		ORDER BY n.size DESC LIMIT 20`, uid, staff, a.User.IsAdmin())
	largest := make([]*Node, 0)
	if err == nil {
		if collected, cErr := s.collect(ctx, a, lRows); cErr == nil && collected != nil {
			largest = collected
		}
	}

	dupGroups := make([]StorageDupGroup, 0)
	var reclaimable int64
	folderScope := scopeRoot(a)
	if !a.User.IsAdmin() && folderScope == nil {
		var rootID uuid.UUID
		if err := s.DB.QueryRow(ctx, `SELECT id FROM nodes WHERE parent_id IS NULL AND trashed_at IS NULL ORDER BY created_at ASC LIMIT 1`).Scan(&rootID); err == nil && rootID != uuid.Nil {
			folderScope = &rootID
		}
	}
	if dRes, err := s.Duplicates(ctx, a, DuplicatesIn{Folder: folderScope, Kind: "exact", Limit: 50}); err == nil && dRes != nil {
		for _, g := range dRes.Groups {
			if len(g.Items) < 2 {
				continue
			}
			nodes := make([]*Node, 0, len(g.Items))
			var itemSz int64
			for _, it := range g.Items {
				if it.Node != nil {
					nodes = append(nodes, it.Node)
					if it.Node.Size > itemSz {
						itemSz = it.Node.Size
					}
				}
			}
			if len(nodes) < 2 {
				continue
			}
			rec := itemSz * int64(len(nodes)-1)
			reclaimable += rec
			hashLabel := ""
			if g.SHA256 != "" {
				hashLabel = g.SHA256
				if len(hashLabel) > 16 {
					hashLabel = hashLabel[:16]
				}
			}
			dupGroups = append(dupGroups, StorageDupGroup{
				Hash:             hashLabel,
				Size:             itemSz,
				ReclaimableBytes: rec,
				Nodes:            nodes,
			})
		}
	}

	return &StorageInsightsOut{
		TotalBytes:       totalBytes,
		TotalFiles:       totalFiles,
		ReclaimableBytes: reclaimable,
		Categories:       cats,
		Largest:          largest,
		DuplicateGroups:  dupGroups,
	}, nil
}

// TrashNodesBulk moves a list of node IDs to trash safely.
func (s *Service) TrashNodesBulk(ctx context.Context, a Actor, ids []uuid.UUID) (int, error) {
	if a.User == nil {
		return 0, ErrUnauthorized
	}
	trashed := 0
	for _, id := range ids {
		if err := s.Trash(ctx, a, id); err == nil {
			trashed++
		}
	}
	return trashed, nil
}
