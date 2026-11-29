package core

// Link upload sessions: one visitor's run of uploads through one upload link
// (docs/guide-notifications.md). The server issues the id on the first
// upload and accepts it back only from the same link and visitor, so a
// session can't be forged into another link's notifications. The upload
// page says when it has finished; otherwise a chore finishes a session after
// 15 quiet minutes. Either way link.upload_session.finished is recorded once.

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// LinkSessionIn is what the upload page may send with an upload.
type LinkSessionIn struct {
	SessionID *uuid.UUID `json:"session_id"`
	// Name is the optional "Your name" the uploader typed.
	Name string `json:"uploader_name"`
}

// cleanUntrusted strips control and bidirectional-override characters and
// caps the length: names typed by visitors and chosen by uploaders end up in
// other people's notifications.
func cleanUntrusted(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			r = ' '
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), r == '\u200b', r == '\ufeff':
			continue
		}
		b.WriteRune(r)
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if rs := []rune(out); len(rs) > max {
		out = string(rs[:max-1]) + "…"
	}
	return out
}

// recordLinkUploadStart puts a started link upload in the visitor's session,
// opening one when the visitor has none (or sent an id that isn't theirs),
// and returns the session id. Two first uploads sent at once share one
// session: sessions of a link are opened under a per-link lock.
func (s *Service) recordLinkUploadStart(ctx context.Context, l *PublicLink, a Actor, in LinkSessionIn, versionID, nodeID uuid.UUID, size int64) (uuid.UUID, error) {
	var sid uuid.UUID
	name := cleanUntrusted(in.Name, 80)
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('link-session:' || $1::text, 0))`, l.ID); err != nil {
			return err
		}
		const open = ` AND link_id = $2 AND visitor = $3 AND finished_at IS NULL AND started_at > now() - interval '24 hours'`
		err := pgx.ErrNoRows
		if in.SessionID != nil {
			err = tx.QueryRow(ctx, `SELECT id FROM link_upload_sessions WHERE id = $1`+open, *in.SessionID, l.ID, a.Visitor).Scan(&sid)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT id FROM link_upload_sessions WHERE $1::uuid IS NULL`+open+
				` AND last_activity_at > now() - interval '15 minutes' ORDER BY started_at DESC LIMIT 1`, nil, l.ID, a.Visitor).Scan(&sid)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			sid = newID()
			var member *uuid.UUID
			if a.Member != nil {
				member = &a.Member.ID
			}
			var given *string
			if name != "" {
				given = &name
			}
			err = tx.QueryRow(ctx, `INSERT INTO link_upload_sessions (id, link_id, node_id, visitor, visitor_no, member_id, given_name, place, agent)
				VALUES ($1,$2,$3,$4, coalesce((SELECT visitor_no FROM link_upload_sessions WHERE link_id = $2 AND visitor = $4 LIMIT 1),
					(SELECT coalesce(max(visitor_no), 0) + 1 FROM link_upload_sessions WHERE link_id = $2)), $5, $6, $7, $8) RETURNING id`,
				sid, l.ID, l.NodeID, a.Visitor, member, given, a.Place, a.Agent).Scan(&sid)
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO link_upload_session_files (version_id, session_id, node_id, size) VALUES ($1,$2,$3,$4)
			ON CONFLICT (version_id) DO NOTHING`, versionID, sid, nodeID, size)
		if err != nil {
			return err
		}
		started := 0
		if tag.RowsAffected() == 1 {
			started = 1 // a resumed upload is already counted
		}
		_, err = tx.Exec(ctx, `UPDATE link_upload_sessions SET files_started = files_started + $2, last_activity_at = now(),
			given_name = coalesce($3, given_name) WHERE id = $1`, sid, started, nilIfEmpty(name))
		return err
	})
	return sid, err
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// linkUploadFileDone counts a published link upload in its session, inside
// the publishing transaction, and returns the session (nil when the upload
// has none: notifications were off when it started).
func linkUploadFileDone(ctx context.Context, tx pgx.Tx, versionID uuid.UUID, size int64) (*uuid.UUID, error) {
	var sid uuid.UUID
	err := tx.QueryRow(ctx, `UPDATE link_upload_session_files SET state = 'done', size = $2 WHERE version_id = $1 AND state = 'pending'
		RETURNING session_id`, versionID, size).Scan(&sid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE link_upload_sessions SET files_done = files_done + 1, bytes_done = bytes_done + $2,
		last_file_at = now(), last_activity_at = now() WHERE id = $1`, sid, size); err != nil {
		return nil, err
	}
	return &sid, nil
}

// linkUploadAborted counts a cancelled link upload in its session.
func (s *Service) linkUploadAborted(ctx context.Context, versionID uuid.UUID) {
	if !s.Notifications {
		return
	}
	_, err := s.DB.Exec(ctx, `WITH f AS (UPDATE link_upload_session_files SET state = 'aborted' WHERE version_id = $1 AND state = 'pending' RETURNING session_id)
		UPDATE link_upload_sessions SET files_aborted = files_aborted + 1, last_activity_at = now() WHERE id IN (SELECT session_id FROM f)`, versionID)
	if err != nil {
		s.Log.Error("link upload session abort", "err", err)
	}
}

// FinishLinkUploadSession is the upload page saying it is done: files is
// what it counted as sent. Only the visitor whose session it is may finish
// it (anyone else gets not found); finishing twice changes nothing.
func (s *Service) FinishLinkUploadSession(ctx context.Context, l *PublicLink, id uuid.UUID, files *int, ip, agent string) error {
	if l.Mode != "upload" || !s.Notifications {
		return ErrNotFound
	}
	if files != nil && (*files < 0 || *files > 1_000_000) {
		return errf(ErrInvalid, "files must be a count")
	}
	a := s.linkActor(l, ip, agent)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var finished *time.Time
		err := tx.QueryRow(ctx, `SELECT finished_at FROM link_upload_sessions WHERE id = $1 AND link_id = $2 AND visitor = $3 FOR UPDATE`,
			id, l.ID, a.Visitor).Scan(&finished)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || finished != nil {
			return err
		}
		return s.finishLinkSession(ctx, tx, a, id, "client", files)
	})
}

// finishLinkSession marks the session finished and records the event the
// notifications (and webhooks) follow. Call it with the row locked.
func (s *Service) finishLinkSession(ctx context.Context, tx pgx.Tx, a Actor, id uuid.UUID, endedBy string, claimed *int) error {
	var (
		linkID, nodeID         uuid.UUID
		started, done, aborted int
	)
	if err := tx.QueryRow(ctx, `UPDATE link_upload_sessions SET finished_at = now(), ended_by = $2, client_claimed_files = $3
		WHERE id = $1 RETURNING link_id, node_id, files_started, files_done, files_aborted`, id, endedBy, claimed).
		Scan(&linkID, &nodeID, &started, &done, &aborted); err != nil {
		return err
	}
	stage := linkSessionStage(started, done, aborted, claimed)
	// No file or byte counts: a webhook on the folder receives this, and the
	// counts would include files since moved where its owner can't see (or
	// sent before the webhook existed). Each file was its own file.created;
	// the session page has the counts for those allowed to see them.
	return s.emit(ctx, tx, a, EventIn{Type: "link.upload_session.finished", NodeID: &nodeID, Data: map[string]any{
		"session_id": id, "link_id": linkID, "ended_by": endedBy, "stage": stage}})
}

// linkSessionStage is how a finished session ended: "stopped" when some
// files never arrived, else "finished".
func linkSessionStage(started, done, aborted int, claimed *int) string {
	if done < started-aborted || (claimed != nil && done < *claimed) {
		return "stopped"
	}
	return "finished"
}

// SettleLinkSessions finishes sessions with no activity for 15 minutes and
// no upload still in flight (or any open past 24 hours), as "idle", or as
// "revoked" when their link was revoked. Chore.
func (s *Service) SettleLinkSessions(ctx context.Context) (int, error) {
	if !s.Notifications {
		return 0, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT s.id FROM link_upload_sessions s WHERE s.finished_at IS NULL
		AND (s.started_at < now() - $2::float8 * interval '1 second' OR (s.last_activity_at < now() - $1::float8 * interval '1 second'
			AND NOT EXISTS (SELECT 1 FROM link_upload_session_files f JOIN versions v ON v.id = f.version_id AND v.status = 'pending'
				WHERE f.session_id = s.id AND f.state = 'pending')))
		ORDER BY s.last_activity_at LIMIT 200`, notifySessionIdle.Seconds(), notifySessionMax.Seconds())
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			var linkID uuid.UUID
			var revoked bool
			err := tx.QueryRow(ctx, `SELECT s.link_id, l.revoked_at IS NOT NULL FROM link_upload_sessions s JOIN share_links l ON l.id = s.link_id
				WHERE s.id = $1 AND s.finished_at IS NULL FOR UPDATE OF s`, id).Scan(&linkID, &revoked)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // finished meanwhile
			}
			if err != nil {
				return err
			}
			endedBy := "idle"
			if revoked {
				endedBy = "revoked"
			}
			n++
			return s.finishLinkSession(ctx, tx, Actor{LinkID: &linkID, Channel: "system"}, id, endedBy, nil)
		})
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// ---- Reading a session (the "Review files" page) ----

// LinkSession is one upload session as its reviewers see it.
type LinkSession struct {
	ID           uuid.UUID      `json:"id"`
	Link         NotifyLink     `json:"link"`
	Folder       FolderRef      `json:"folder"`
	Who          NotifyActor    `json:"who"`
	Stage        string         `json:"stage"` // open | finished | stopped
	FilesStarted int            `json:"files_started"`
	FilesDone    int            `json:"files_done"`
	Bytes        int64          `json:"bytes"`
	StartedAt    time.Time      `json:"started_at"`
	LastFileAt   *time.Time     `json:"last_file_at"`
	FinishedAt   *time.Time     `json:"finished_at"`
	EndedBy      *string        `json:"ended_by"`
	Items        []NotifiedItem `json:"items"`
	// Hidden counts files of the session the reader can't see now (moved
	// into a restricted folder, trashed): they are left out of items.
	Hidden int `json:"hidden"`
}

type sessionRow struct {
	linkID, nodeID         uuid.UUID
	visitorNo              int
	member                 *uuid.UUID
	given                  *string
	place                  *GeoPlace
	agent                  string
	started, done, aborted int
	claimed                *int
	bytes                  int64
	startedAt              time.Time
	lastFile, finished     *time.Time
	endedBy                *string
}

// GetLinkSession returns a session to someone who can share or manage its
// link's folder with their own access, with the files they can read now
// under their current names. Anyone else gets not found.
func (s *Service) GetLinkSession(ctx context.Context, a Actor, id uuid.UUID) (*LinkSession, error) {
	if err := notifyPerson(a); err != nil {
		return nil, err
	}
	var r sessionRow
	err := s.DB.QueryRow(ctx, `SELECT link_id, node_id, visitor_no, member_id, given_name, place, agent, files_started, files_done, files_aborted,
		client_claimed_files, bytes_done, started_at, last_file_at, finished_at, ended_by FROM link_upload_sessions WHERE id = $1`, id).
		Scan(&r.linkID, &r.nodeID, &r.visitorNo, &r.member, &r.given, &r.place, &r.agent, &r.started, &r.done, &r.aborted,
			&r.claimed, &r.bytes, &r.startedAt, &r.lastFile, &r.finished, &r.endedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// Managers of the folder, and people told about the link who can still
	// read the folder (own access both ways); visitor details for managers.
	rank, err := ownRank(ctx, s.DB, a.User.ID, r.nodeID)
	if err != nil {
		return nil, err
	}
	if rank < RankManager {
		var subscribed bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notification_subscriptions WHERE user_id = $1 AND kind = 'link.upload' AND link_id = $2)`,
			a.User.ID, r.linkID).Scan(&subscribed); err != nil {
			return nil, err
		}
		if rank < RankViewer || !subscribed {
			return nil, ErrNotFound
		}
	}
	out := &LinkSession{ID: id, FilesStarted: r.started, FilesDone: r.done, StartedAt: r.startedAt, LastFileAt: r.lastFile,
		FinishedAt: r.finished, EndedBy: r.endedBy, Items: []NotifiedItem{}}
	out.Stage = sessionStage(r)
	var label *string
	var folderName string
	if err := s.DB.QueryRow(ctx, `SELECT l.label, n.name FROM share_links l JOIN nodes n ON n.id = $2 WHERE l.id = $1`, r.linkID, r.nodeID).
		Scan(&label, &folderName); err != nil {
		return nil, err
	}
	out.Link = NotifyLink{ID: r.linkID, Label: label}
	out.Folder = FolderRef{ID: r.nodeID, Name: folderName}
	out.Who = s.sessionWho(ctx, r, rank >= RankManager)
	items, err := s.readableSessionFiles(ctx, a, id, 1000)
	if err != nil {
		return nil, err
	}
	out.Items = items
	for _, it := range items {
		out.Bytes += it.Size
	}
	out.Hidden = max(r.done-len(items), 0)
	return out, nil
}

func sessionStage(r sessionRow) string {
	switch {
	case r.finished == nil:
		return "open"
	case r.done < r.started-r.aborted || (r.claimed != nil && r.done < *r.claimed):
		return "stopped"
	}
	return "finished"
}

// sessionWho names the uploader, best first: a signed-in member, the name
// they typed, the stable "Visitor N". Place and browser only when details
// is true (the reader may manage the link's folder).
func (s *Service) sessionWho(ctx context.Context, r sessionRow, details bool) NotifyActor {
	w := NotifyActor{Kind: "link", VisitorNo: r.visitorNo}
	if r.member != nil {
		var name string
		if s.DB.QueryRow(ctx, `SELECT name FROM users WHERE id = $1`, *r.member).Scan(&name) == nil {
			w.Kind, w.Name = "user", name
		}
	}
	if r.given != nil && w.Name == "" {
		w.Given = cleanUntrusted(*r.given, 80)
	}
	if details {
		if r.place != nil {
			w.Place = strings.Trim(strings.Join([]string{r.place.City, r.place.Country}, ", "), ", ")
		}
		if c := ParseUserAgent(r.agent); c.Browser != "" {
			w.Browser = strings.TrimSpace(c.Browser + " on " + c.OS)
			w.Browser = strings.TrimSuffix(w.Browser, " on")
		}
	}
	return w
}

// readableSessionFiles lists a session's published files the reader can read
// now with their own access, oldest first.
func (s *Service) readableSessionFiles(ctx context.Context, a Actor, id uuid.UUID, limit int) ([]NotifiedItem, error) {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `WITH f AS (SELECT node_id, at FROM link_upload_session_files WHERE session_id = $1 AND state = 'done'),
			r AS (SELECT drive_readable($2::uuid, $3::boolean, $4, ARRAY(SELECT node_id FROM f)) AS id)
		SELECT n.id, n.name, n.kind, n.size, n.mime, n.current_version_id, n.parent_id,
			EXISTS (SELECT 1 FROM derivatives d WHERE d.version_id = n.current_version_id AND d.kind = 'thumbnail')
		FROM f JOIN nodes n ON n.id = f.node_id AND n.trashed_at IS NULL AND n.current_version_id IS NOT NULL
		WHERE n.id IN (SELECT id FROM r) ORDER BY f.at LIMIT $5`, id, uid, staff, a.User.IsAdmin(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotifiedItem{}
	for rows.Next() {
		var it NotifiedItem
		if err := rows.Scan(&it.ID, &it.Name, &it.Kind, &it.Size, &it.Mime, &it.VersionID, &it.ParentID, &it.Thumbnail); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// LinkSessionZip plans "Download all": the session's files the reader can
// read, named after the link's label (or folder) and the session's day.
func (s *Service) LinkSessionZip(ctx context.Context, a Actor, id uuid.UUID) (*ZipPlan, error) {
	sess, err := s.GetLinkSession(ctx, a, id)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(sess.Items))
	for _, it := range sess.Items {
		ids = append(ids, it.ID)
	}
	if len(ids) == 0 {
		return nil, errf(ErrInvalid, "none of these files can be downloaded now")
	}
	name := sess.Folder.Name
	if sess.Link.Label != nil && *sess.Link.Label != "" {
		name = *sess.Link.Label
	}
	return s.PlanZip(ctx, a, ids, cleanUntrusted(name, 80)+" "+sess.StartedAt.Format("2006-01-02"))
}
