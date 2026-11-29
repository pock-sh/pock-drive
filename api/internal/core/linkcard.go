package core

import (
	"context"
	"encoding/json"
	"io"
)

// LinkCard is what a share link's preview shows where it's pasted (Slack,
// iMessage, Teams, an oEmbed consumer): never more than the link's own page
// shows before it is opened. A password-protected link gives its name only;
// an upload link its folder's name.
type LinkCard struct {
	Mode     string
	Password bool
	Node     PublicNode
	Items    int // a folder's visible items
	// ImageKey is the best still for the card: a video's poster, a
	// drawing's preview, else the thumbnail. Empty when there's none.
	ImageKey string
	// Width, Height and Duration come from the worker's metadata: a video's
	// size as shown and length in seconds; zero when unknown.
	Width, Height int
	Duration      float64
}

// LinkCard describes the link's own item for a preview.
func (s *Service) LinkCard(ctx context.Context, l *PublicLink) (*LinkCard, error) {
	n, err := s.LinkNode(ctx, l)
	if err != nil {
		return nil, err
	}
	c := &LinkCard{Mode: l.Mode, Password: l.HasPassword, Node: *n}
	if l.HasPassword {
		c.Node = PublicNode{Name: n.Name, Kind: n.Kind}
		return c, nil
	}
	if n.Kind == "folder" {
		if l.Mode != "upload" {
			err = s.DB.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE parent_id = $1 AND trashed_at IS NULL AND NOT restricted
				AND (kind = 'folder' OR current_version_id IS NOT NULL)`, n.ID).Scan(&c.Items)
		}
		return c, err
	}
	rows, err := s.DB.Query(ctx, `SELECT d.kind, d.object_key FROM nodes n JOIN derivatives d ON d.version_id = n.current_version_id
		WHERE n.id = $1 AND d.kind IN ('poster', 'preview', 'thumbnail', 'metadata')`, n.ID)
	if err != nil {
		return nil, err
	}
	keys := map[string]string{}
	for rows.Next() {
		var kind, key string
		if err := rows.Scan(&kind, &key); err != nil {
			rows.Close()
			return nil, err
		}
		keys[kind] = key
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, k := range []string{"poster", "preview", "thumbnail"} {
		if keys[k] != "" {
			c.ImageKey = keys[k]
			break
		}
	}
	if key := keys["metadata"]; key != "" {
		// Best effort: a card without the size is still a card.
		if body, err := s.Blob.Open(ctx, key); err == nil {
			var meta struct {
				Width    int     `json:"width"`
				Height   int     `json:"height"`
				Duration float64 `json:"duration_s"`
			}
			if json.NewDecoder(io.LimitReader(body, 64<<10)).Decode(&meta) == nil {
				c.Width, c.Height, c.Duration = meta.Width, meta.Height, meta.Duration
			}
			body.Close()
		}
	}
	return c, nil
}
