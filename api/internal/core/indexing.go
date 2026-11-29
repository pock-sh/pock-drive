package core

import (
	"context"
)

// What search knows of a file's current version, from what the worker left
// behind: its open jobs, its chunks and their vectors. No bookkeeping of its
// own, so it can't drift from the index.
const (
	IndexPending  = "pending"   // queued, being read or embedded
	IndexDeferred = "deferred"  // waiting for the embedder to come back; retried without using up attempts
	IndexIndexed  = "indexed"   // its contents are embedded (text passages, or what an image shows)
	IndexNameOnly = "name_only" // nothing readable inside (or too big to read): found by its name
	IndexSkipped  = "skipped"   // nothing was read (never queued)
	IndexFailed   = "failed"    // the worker gave up on it
	// Deferred processing (deferred.go). Their legacy indexed value is
	// pending and none, so a client that predates them reads them as a
	// file being worked on and a file with nothing indexed.
	IndexLowPriority  = "low_priority"  // uploaded as deferred: queued behind everything else, done when idle or opened
	IndexNotProcessed = "not_processed" // uploaded as none: nothing queued until someone opens it
)

// indexSQL is the raw state for nodeSelect (n = the node), three index
// lookups per file and none per folder:
//   - the newest open extract/embed/media/transcribe job (jobs_version_open): pending, or
//     deferred when it's an embed waiting out an embedder outage (the
//     worker's RetryLater, which gives the attempt back);
//   - else the first embedded chunk ((version_id, ordinal) index): indexed,
//     or name_only when it's the filename chunk the worker writes for files
//     with nothing readable;
//   - else unembedded (chunks but no vectors: embedding failed) or unread (no
//     chunks: skipped, or failed when its extract job did; see
//     markFailedExtracts).
//
// Deferred processing: a queued job with priority deferred is low_priority
// (running, or promoted, it is pending); a version uploaded as none with
// nothing read yet is not_processed (one primary-key look, only for files
// with no chunks).
const indexSQL = `CASE
	  WHEN n.kind <> 'file' OR n.current_version_id IS NULL THEN ''
	  ELSE coalesce(
	    (SELECT CASE WHEN j.kind = 'embed' AND j.status = 'queued' AND j.last_error LIKE 'RetryLater:%'
	                  AND j.last_error <> 'RetryLater: worker shutting down' THEN 'deferred'
	                 WHEN j.status = 'queued' AND j.payload->>'priority' = 'deferred' THEN 'low_priority' ELSE 'pending' END
	     FROM jobs j WHERE j.payload->>'version_id' = n.current_version_id::text
	       AND j.status IN ('queued', 'running') AND j.kind IN ('extract', 'embed', 'media', 'transcribe')
	     ORDER BY j.id DESC LIMIT 1),
	    (SELECT CASE WHEN c.locator ? 'filename' THEN 'name_only' ELSE 'indexed' END FROM chunks c
	     WHERE c.version_id = n.current_version_id AND c.embedding IS NOT NULL ORDER BY c.ordinal LIMIT 1),
	    CASE WHEN EXISTS (SELECT 1 FROM chunks c WHERE c.version_id = n.current_version_id) THEN 'unembedded'
	         WHEN (SELECT v.processing FROM versions v WHERE v.id = n.current_version_id) = 'none' THEN 'not_processed'
	         ELSE 'unread' END)
	END`

// indexStates turns indexSQL's raw state into the node's index_state and
// the older, coarser indexed (pending | text | semantic | none).
func indexStates(raw string) (state, indexed string) {
	switch raw {
	case IndexPending, IndexDeferred, IndexLowPriority:
		return raw, "pending"
	case IndexNotProcessed:
		return raw, "none"
	case IndexIndexed, IndexNameOnly:
		return raw, "semantic"
	case "unembedded":
		return IndexFailed, "text"
	case "unread":
		return IndexSkipped, "none"
	}
	return "", "none"
}

// markFailedExtracts tells failed from skipped among files with nothing
// extracted: one look at the failed extract jobs for all of them, only when
// there are any (a per-row lookup would scan the failed jobs once per file).
func (s *Service) markFailedExtracts(ctx context.Context, nodes []*Node) error {
	var versions []string
	byVersion := map[string][]*Node{}
	for _, n := range nodes {
		if n.IndexState == IndexSkipped && n.CurrentVersion != nil {
			v := n.CurrentVersion.ID.String()
			if byVersion[v] == nil {
				versions = append(versions, v)
			}
			byVersion[v] = append(byVersion[v], n)
		}
	}
	if len(versions) == 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT payload->>'version_id' FROM jobs
		WHERE status = 'failed' AND kind = 'extract' AND payload->>'version_id' = ANY($1)`, versions)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return err
		}
		for _, n := range byVersion[v] {
			n.IndexState = IndexFailed
		}
	}
	return rows.Err()
}

// addIndexDetail completes one file's index state for the details pane:
// failed extracts, and how many passages an indexed file holds.
func (s *Service) addIndexDetail(ctx context.Context, n *Node) error {
	if err := s.markFailedExtracts(ctx, []*Node{n}); err != nil {
		return err
	}
	if n.IndexState != IndexIndexed {
		return nil
	}
	var passages int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM chunks c WHERE c.version_id = $1 AND `+passageChunk,
		n.CurrentVersion.ID).Scan(&passages); err != nil {
		return err
	}
	n.IndexPassages = &passages
	return nil
}
