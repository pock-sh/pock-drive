package core

// Subscriptions: who is told about uploads through an upload link. The
// link's creator is subscribed when they make it (unless they untick it);
// whoever may manage the link can add people who can see its folder with
// their own access; anyone can stop their own subscription in one click.
// Every change is recorded (notification.subscribed / .unsubscribed).

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// notifyAlsoMax bounds the people one link notifies.
const notifyAlsoMax = 20

// NotifySubscription is one of the person's subscriptions.
type NotifySubscription struct {
	ID     uuid.UUID   `json:"id"`
	Kind   string      `json:"kind"`
	Link   *NotifyLink `json:"link,omitempty"`
	Folder *FolderRef  `json:"folder"` // nil when they can't see it now
	// AddedBy is who subscribed them (nil: they did).
	AddedBy   *UserRef  `json:"added_by"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
	// Paused: they can't see the folder now, so nothing reaches them.
	Paused bool `json:"paused"`
}

// LinkSubscriber is one person told about a link's uploads, as the link's
// managers see them.
type LinkSubscriber struct {
	SubscriptionID uuid.UUID `json:"subscription_id"`
	User           UserRef   `json:"user"`
	Email          string    `json:"email"`
	AddedBy        *UserRef  `json:"added_by"`
	Reason         string    `json:"reason"`
	CreatedAt      time.Time `json:"created_at"`
	Paused         bool      `json:"paused"`
	You            bool      `json:"you"`
}

func (s *Service) notifyOn() error {
	if !s.Notifications {
		return ErrNotFound
	}
	return nil
}

// uploadLinkFor is linkFor for subscriptions: a live upload link the caller
// may manage (its creator, or whoever may share or manage its folder). It
// also says whether managing it is an admin's override (inside a restricted
// folder without a grant that would allow it): such actions are recorded as
// overrides, reads included (notification.subscribers_viewed), as every
// other override is.
func (s *Service) uploadLinkFor(ctx context.Context, a Actor, linkID uuid.UUID) (*Node, bool, error) {
	if err := notifyPerson(a); err != nil {
		return nil, false, err
	}
	n, err := s.linkFor(ctx, a, linkID)
	if err != nil {
		return nil, false, err
	}
	var (
		mode    string
		creator uuid.UUID
	)
	if err := s.DB.QueryRow(ctx, `SELECT mode, created_by FROM share_links WHERE id = $1`, linkID).Scan(&mode, &creator); err != nil {
		return nil, false, err
	}
	if mode != "upload" {
		return nil, false, errf(ErrInvalid, "only upload links send notifications")
	}
	need := RankManager // linkFor: Share or Manage on the folder
	if creator == a.User.ID {
		need = RankViewer // linkFor: its creator, who can read the folder
	}
	return n, n.overrideFor(need), nil
}

// recordSubscribersViewed records an admin's override read of a link's
// subscribers or the people picker (what: subscribers | candidates).
func (s *Service) recordSubscribersViewed(ctx context.Context, a Actor, folder uuid.UUID, linkID *uuid.UUID, what string) {
	data := map[string]any{"what": what}
	if linkID != nil {
		data["link_id"] = *linkID
	}
	s.emitNow(context.WithoutCancel(ctx), a, EventIn{Type: "notification.subscribers_viewed", NodeID: &folder, Override: true, Data: data})
}

// notifyLinkSubsMax is how many subscriptions one link holds: its creator
// and notifyAlsoMax others.
const notifyLinkSubsMax = notifyAlsoMax + 1

// subscribeTx adds a subscription (no-op when it exists) and records it.
// It returns the subscription id and whether it is new. Every path that
// subscribes someone comes here, so the per-link cap holds on all of them;
// a link's subscriptions change under a per-link lock, so two at once can't
// both pass the count.
func (s *Service) subscribeTx(ctx context.Context, tx pgx.Tx, a Actor, folder, linkID, user uuid.UUID, reason string, addedBy *uuid.UUID, override bool) (uuid.UUID, bool, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('link-subs:' || $1::text, 0))`, linkID); err != nil {
		return uuid.Nil, false, err
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM notification_subscriptions WHERE user_id = $1 AND kind = 'link.upload' AND link_id = $2`, user, linkID).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, err
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM notification_subscriptions WHERE link_id = $1`, linkID).Scan(&count); err != nil {
		return uuid.Nil, false, err
	}
	if count >= notifyLinkSubsMax {
		return uuid.Nil, false, errf(ErrInvalid, "a link can notify at most 20 people")
	}
	id = newID()
	if _, err := tx.Exec(ctx, `INSERT INTO notification_subscriptions (id, user_id, kind, link_id, added_by, reason)
		VALUES ($1,$2,'link.upload',$3,$4,$5)`, id, user, linkID, addedBy, reason); err != nil {
		return uuid.Nil, false, err
	}
	return id, true, s.emit(ctx, tx, a, EventIn{Type: "notification.subscribed", NodeID: &folder, Override: override, Data: map[string]any{
		"kind": "link.upload", "link_id": linkID, "subscriber_id": user, "by": a.userID(), "reason": reason}})
}

// checkNotifyTargets refuses people who can't be added to a link's
// notifications: not an enabled person, or unable to see the folder with
// their own access.
func (s *Service) checkNotifyTargets(ctx context.Context, folder uuid.UUID, users []uuid.UUID) error {
	if len(users) == 0 {
		return nil
	}
	if len(users) > notifyAlsoMax {
		return errf(ErrInvalid, "a link can notify at most 20 people")
	}
	ranks, err := ownRanks(ctx, s.DB, users, folder)
	if err != nil {
		return err
	}
	for _, u := range users {
		if ranks[u] < RankViewer {
			return errf(ErrInvalid, "only people who can already see this folder can be notified about its uploads")
		}
	}
	return nil
}

// subscribeOnCreate runs in CreateLink's transaction for an upload link: the
// creator (unless they unticked it) and the people they added.
func (s *Service) subscribeOnCreate(ctx context.Context, tx pgx.Tx, a Actor, folder, linkID uuid.UUID, in LinkIn, override bool) error {
	if !s.Notifications || in.Mode != "upload" {
		return nil
	}
	if in.NotifyMe == nil || *in.NotifyMe {
		if _, _, err := s.subscribeTx(ctx, tx, a, folder, linkID, a.User.ID, "link_creator", nil, override); err != nil {
			return err
		}
	}
	for _, u := range in.NotifyAlso {
		if u == a.User.ID {
			continue
		}
		if err := s.addSubscriberTx(ctx, tx, a, folder, linkID, u, override); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) addSubscriberTx(ctx context.Context, tx pgx.Tx, a Actor, folder, linkID, user uuid.UUID, override bool) error {
	sub, fresh, err := s.subscribeTx(ctx, tx, a, folder, linkID, user, "link_added_by", a.userID(), override)
	if err != nil || !fresh {
		return err
	}
	// The added person hears who added them, with Stop one click away.
	return s.Raise(ctx, tx, RaiseIn{Kind: "link.added", Recipients: []uuid.UUID{user}, ActorID: a.userID(), NodeID: &folder, LinkID: &linkID,
		GroupKey: "sub:" + sub.String(), Reason: "link_added_by", Payload: map[string]any{"subscription_id": sub, "added_by": a.userID()}})
}

// SubscribeMe turns on notifications for the caller on an upload link they
// may manage.
func (s *Service) SubscribeMe(ctx context.Context, a Actor, linkID uuid.UUID) (*LinkSubscriber, error) {
	if err := s.notifyOn(); err != nil {
		return nil, err
	}
	n, override, err := s.uploadLinkFor(ctx, a, linkID)
	if err != nil {
		return nil, err
	}
	var creator uuid.UUID
	if err := s.DB.QueryRow(ctx, `SELECT created_by FROM share_links WHERE id = $1`, linkID).Scan(&creator); err != nil {
		return nil, err
	}
	reason := "link_subscriber"
	if creator == a.User.ID {
		reason = "link_creator"
	}
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		_, _, err := s.subscribeTx(ctx, tx, a, n.ID, linkID, a.User.ID, reason, nil, override)
		return err
	}); err != nil {
		return nil, err
	}
	return s.linkSubscriber(ctx, a, linkID, a.User.ID)
}

// AddLinkSubscriber adds someone to an upload link's notifications. Only the
// link's managers may, and only for people who can see its folder.
func (s *Service) AddLinkSubscriber(ctx context.Context, a Actor, linkID, user uuid.UUID) (*LinkSubscriber, error) {
	if err := s.notifyOn(); err != nil {
		return nil, err
	}
	n, override, err := s.uploadLinkFor(ctx, a, linkID)
	if err != nil {
		return nil, err
	}
	if user == a.User.ID {
		return s.SubscribeMe(ctx, a, linkID)
	}
	if err := s.checkNotifyTargets(ctx, n.ID, []uuid.UUID{user}); err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		return s.addSubscriberTx(ctx, tx, a, n.ID, linkID, user, override) // capped in subscribeTx
	})
	if err != nil {
		return nil, err
	}
	return s.linkSubscriber(ctx, a, linkID, user)
}

// RemoveLinkSubscriber stops someone's notifications for a link: the link's
// managers may remove anyone, anyone may remove themselves.
func (s *Service) RemoveLinkSubscriber(ctx context.Context, a Actor, linkID, user uuid.UUID) error {
	if err := s.notifyOn(); err != nil {
		return err
	}
	if err := notifyPerson(a); err != nil {
		return err
	}
	override := false // stopping your own subscription needs no access
	if user != a.User.ID {
		var err error
		if _, override, err = s.uploadLinkFor(ctx, a, linkID); err != nil {
			return err
		}
	}
	var id uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT id FROM notification_subscriptions WHERE user_id = $1 AND kind = 'link.upload' AND link_id = $2`, user, linkID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // already gone
	}
	if err != nil {
		return err
	}
	return s.unsubscribe(ctx, a, id, override)
}

// DeleteMySubscription is the one-click "Stop" on a notification.
func (s *Service) DeleteMySubscription(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := s.notifyOn(); err != nil {
		return err
	}
	if err := notifyPerson(a); err != nil {
		return err
	}
	var owner uuid.UUID
	if err := s.DB.QueryRow(ctx, `SELECT user_id FROM notification_subscriptions WHERE id = $1`, id).Scan(&owner); err != nil || owner != a.User.ID {
		return ErrNotFound
	}
	return s.unsubscribe(ctx, a, id, false)
}

// notifyRestoreWindow is how long after stopping a subscription the person
// may undo it.
const notifyRestoreWindow = 10 * time.Minute

// RestoreMySubscription undoes the person's own Stop: the subscription comes
// back as it was (same id, reason and who added them), so someone a manager
// added doesn't need the manager again. Only within notifyRestoreWindow of
// stopping it themselves, while they can still see the folder and the link
// still takes uploads; otherwise not found.
func (s *Service) RestoreMySubscription(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := s.notifyOn(); err != nil {
		return err
	}
	if err := notifyPerson(a); err != nil {
		return err
	}
	var (
		link, folder uuid.UUID
		reason       string
		addedBy      *uuid.UUID
	)
	err := s.DB.QueryRow(ctx, `SELECT (e.data->>'link_id')::uuid, l.node_id, e.data->>'reason', (e.data->>'added_by')::uuid
		FROM events e JOIN share_links l ON l.id = (e.data->>'link_id')::uuid
		WHERE e.type = 'notification.unsubscribed' AND e.data->>'subscription_id' = $1
			AND e.data->>'subscriber_id' = $2 AND e.data->>'by' = $2 AND e.actor_id = $4
			AND e.at > now() - $3::float8 * interval '1 second'
			AND l.mode = 'upload' AND l.revoked_at IS NULL AND (l.expires_at IS NULL OR l.expires_at > now())
		ORDER BY e.seq DESC LIMIT 1`, id.String(), a.User.ID.String(), notifyRestoreWindow.Seconds(), a.User.ID).Scan(&link, &folder, &reason, &addedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := s.checkNotifyTargets(ctx, folder, []uuid.UUID{a.User.ID}); err != nil {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('link-subs:' || $1::text, 0))`, link); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notification_subscriptions WHERE user_id = $1 AND kind = 'link.upload' AND link_id = $2)`, a.User.ID, link).Scan(&exists); err != nil || exists {
			return err // already back (twice, or subscribed again)
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notification_subscriptions WHERE link_id = $1`, link).Scan(&count); err != nil {
			return err
		}
		if count >= notifyLinkSubsMax {
			return errf(ErrInvalid, "a link can notify at most 20 people")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO notification_subscriptions (id, user_id, kind, link_id, added_by, reason)
			VALUES ($1,$2,'link.upload',$3,$4,$5) ON CONFLICT (id) DO NOTHING`, id, a.User.ID, link, addedBy, reason); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "notification.subscribed", NodeID: &folder, Data: map[string]any{
			"kind": "link.upload", "link_id": link, "subscriber_id": a.User.ID, "by": a.userID(), "reason": reason, "restored": true}})
	})
}

func (s *Service) unsubscribe(ctx context.Context, a Actor, id uuid.UUID, override bool) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var (
			user         uuid.UUID
			kind, reason string
			link, folder *uuid.UUID
			addedBy      *uuid.UUID
		)
		err := tx.QueryRow(ctx, `DELETE FROM notification_subscriptions s WHERE s.id = $1
			RETURNING s.user_id, s.kind, s.link_id, (SELECT node_id FROM share_links WHERE id = s.link_id), s.reason, s.added_by`, id).Scan(&user, &kind, &link, &folder, &reason, &addedBy)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Enough to put it back as it was (RestoreMySubscription: Undo).
		return s.emit(ctx, tx, a, EventIn{Type: "notification.unsubscribed", NodeID: folder, Override: override, Data: map[string]any{
			"kind": kind, "link_id": link, "subscriber_id": user, "by": a.userID(), "subscription_id": id, "reason": reason, "added_by": addedBy}})
	})
}

// ListLinkSubscribers lists who an upload link notifies, for its managers.
func (s *Service) ListLinkSubscribers(ctx context.Context, a Actor, linkID uuid.UUID) ([]LinkSubscriber, error) {
	if err := s.notifyOn(); err != nil {
		return nil, err
	}
	n, override, err := s.uploadLinkFor(ctx, a, linkID)
	if err != nil {
		return nil, err
	}
	if override {
		s.recordSubscribersViewed(ctx, a, n.ID, &linkID, "subscribers")
	}
	return s.listLinkSubs(ctx, a, n.ID, linkID, nil)
}

func (s *Service) linkSubscriber(ctx context.Context, a Actor, linkID, user uuid.UUID) (*LinkSubscriber, error) {
	var folder uuid.UUID
	if err := s.DB.QueryRow(ctx, `SELECT node_id FROM share_links WHERE id = $1`, linkID).Scan(&folder); err != nil {
		return nil, err
	}
	out, err := s.listLinkSubs(ctx, a, folder, linkID, &user)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return &out[0], nil
}

func (s *Service) listLinkSubs(ctx context.Context, a Actor, folder, linkID uuid.UUID, only *uuid.UUID) ([]LinkSubscriber, error) {
	rows, err := s.DB.Query(ctx, `SELECT s.id, u.id, u.name, u.email, b.id, b.name, s.reason, s.created_at, `+ownRankOn("n")+`
		FROM notification_subscriptions s JOIN users u ON u.id = s.user_id LEFT JOIN users b ON b.id = s.added_by
		LEFT JOIN nodes n ON n.id = $2
		WHERE s.link_id = $1 AND s.kind = 'link.upload' AND ($3::uuid IS NULL OR s.user_id = $3) ORDER BY s.created_at`, linkID, folder, only)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkSubscriber{}
	for rows.Next() {
		var (
			ls     LinkSubscriber
			byID   *uuid.UUID
			byName *string
			rank   int
		)
		if err := rows.Scan(&ls.SubscriptionID, &ls.User.ID, &ls.User.Name, &ls.Email, &byID, &byName, &ls.Reason, &ls.CreatedAt, &rank); err != nil {
			return nil, err
		}
		if byID != nil {
			ls.AddedBy = &UserRef{ID: *byID, Name: deref(byName)}
		}
		ls.Paused = rank < RankViewer
		ls.You = ls.User.ID == a.User.ID
		out = append(out, ls)
	}
	return out, rows.Err()
}

// NotifyCandidate is someone the people picker may offer.
type NotifyCandidate struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	Email      string    `json:"email"`
	Subscribed bool      `json:"subscribed"`
}

// LinkSubscriberCandidates searches people by name or email for the "Also
// notify" picker, keeping only those who can see the link's folder with
// their own access (at most 10).
func (s *Service) LinkSubscriberCandidates(ctx context.Context, a Actor, linkID uuid.UUID, q string) ([]NotifyCandidate, error) {
	if err := s.notifyOn(); err != nil {
		return nil, err
	}
	n, override, err := s.uploadLinkFor(ctx, a, linkID)
	if err != nil {
		return nil, err
	}
	if override {
		s.recordSubscribersViewed(ctx, a, n.ID, &linkID, "candidates")
	}
	return s.notifyCandidates(ctx, n.ID, &linkID, q)
}

// NotifyCandidatesForFolder is the picker before the link exists (the create
// form): people who can see the folder, for someone who may share it.
func (s *Service) NotifyCandidatesForFolder(ctx context.Context, a Actor, folder uuid.UUID, q string) ([]NotifyCandidate, error) {
	if err := s.notifyOn(); err != nil {
		return nil, err
	}
	if err := notifyPerson(a); err != nil {
		return nil, err
	}
	n, err := s.require(ctx, s.DB, a, folder, func(c Can) bool { return c.Share })
	if err != nil {
		return nil, err
	}
	if n.overrideFor(RankManager) {
		s.recordSubscribersViewed(ctx, a, folder, nil, "candidates")
	}
	return s.notifyCandidates(ctx, folder, nil, q)
}

func (s *Service) notifyCandidates(ctx context.Context, folder uuid.UUID, linkID *uuid.UUID, q string) ([]NotifyCandidate, error) {
	q = strings.TrimSpace(q)
	if len([]rune(q)) > 100 {
		return nil, errf(ErrInvalid, "search is too long")
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	rows, err := s.DB.Query(ctx, `SELECT u.id, u.name, u.email, EXISTS (SELECT 1 FROM notification_subscriptions s WHERE s.user_id = u.id
			AND s.kind = 'link.upload' AND s.link_id = $3), `+ownRankOn("n")+`
		FROM users u JOIN nodes n ON n.id = $2
		WHERE u.disabled_at IS NULL AND u.kind = 'person' AND (u.name ILIKE $1 OR u.email ILIKE $1) ORDER BY u.name LIMIT 50`, like, folder, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotifyCandidate{}
	for rows.Next() {
		var c NotifyCandidate
		var rank int
		if err := rows.Scan(&c.ID, &c.Name, &c.Email, &c.Subscribed, &rank); err != nil {
			return nil, err
		}
		if rank >= RankViewer && len(out) < 10 {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// MySubscriptions lists the caller's subscriptions; a folder they can't see
// now is not named and the subscription shows as paused.
func (s *Service) MySubscriptions(ctx context.Context, a Actor) ([]NotifySubscription, error) {
	if err := s.notifyOn(); err != nil {
		return nil, err
	}
	if err := notifyPerson(a); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT s.id, s.kind, s.link_id, l.label, n.id, n.name, b.id, b.name, s.reason, s.created_at, `+ownRankOn("n")+`
		FROM notification_subscriptions s JOIN users u ON u.id = s.user_id LEFT JOIN share_links l ON l.id = s.link_id
		LEFT JOIN nodes n ON n.id = coalesce(l.node_id, s.node_id) LEFT JOIN users b ON b.id = s.added_by
		WHERE s.user_id = $1 ORDER BY s.created_at DESC LIMIT 500`, a.User.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotifySubscription{}
	for rows.Next() {
		var (
			ns         NotifySubscription
			link       *uuid.UUID
			label      *string
			folder     *uuid.UUID
			folderName *string
			byID       *uuid.UUID
			byName     *string
			rank       int
		)
		if err := rows.Scan(&ns.ID, &ns.Kind, &link, &label, &folder, &folderName, &byID, &byName, &ns.Reason, &ns.CreatedAt, &rank); err != nil {
			return nil, err
		}
		ns.Paused = rank < RankViewer
		if !ns.Paused && folder != nil {
			ns.Folder = &FolderRef{ID: *folder, Name: deref(folderName)}
			if link != nil {
				ns.Link = &NotifyLink{ID: *link, Label: label}
			}
		}
		if byID != nil {
			ns.AddedBy = &UserRef{ID: *byID, Name: deref(byName)}
		}
		out = append(out, ns)
	}
	return out, rows.Err()
}

// markNotifyMe sets each upload link's notify_me for the caller.
func (s *Service) markNotifyMe(ctx context.Context, a Actor, links []Link) error {
	if !s.Notifications || a.User == nil || len(links) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(links))
	for _, l := range links {
		if l.Mode == "upload" {
			ids = append(ids, l.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT link_id FROM notification_subscriptions WHERE user_id = $1 AND kind = 'link.upload' AND link_id = ANY($2)`, a.User.ID, ids)
	if err != nil {
		return err
	}
	on, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	set := map[uuid.UUID]bool{}
	for _, id := range on {
		set[id] = true
	}
	for i := range links {
		if links[i].Mode == "upload" {
			v := set[links[i].ID]
			links[i].NotifyMe = &v
		}
	}
	return nil
}

// ---- Preferences ----

// NotifyPrefs is the person's delivery preferences: per kind, which channels
// are on (absent = the channel's default), plus the time zone later
// channels and digests need. Today the only channel is "inapp", which
// can't be switched off (stop a subscription instead).
type NotifyPrefs struct {
	TZ       *string                    `json:"tz"`
	Matrix   map[string]map[string]bool `json:"matrix"`
	Channels []string                   `json:"channels"`
	Kinds    map[string]string          `json:"kinds"`
}

func (s *Service) GetNotifyPrefs(ctx context.Context, a Actor) (*NotifyPrefs, error) {
	if err := s.notifyOn(); err != nil {
		return nil, err
	}
	if err := notifyPerson(a); err != nil {
		return nil, err
	}
	p := &NotifyPrefs{Matrix: map[string]map[string]bool{}, Kinds: NotifyKinds()}
	for _, pr := range notifyProviders {
		p.Channels = append(p.Channels, pr.ID())
	}
	err := s.DB.QueryRow(ctx, `SELECT tz, matrix FROM notification_prefs WHERE user_id = $1`, a.User.ID).Scan(&p.TZ, &p.Matrix)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if p.Matrix == nil {
		p.Matrix = map[string]map[string]bool{}
	}
	return p, nil
}

// NotifyPrefsIn changes preferences; nil fields stay as they are.
type NotifyPrefsIn struct {
	TZ     *string                    `json:"tz"`
	Matrix map[string]map[string]bool `json:"matrix"`
}

func (s *Service) SetNotifyPrefs(ctx context.Context, a Actor, in NotifyPrefsIn) (*NotifyPrefs, error) {
	if err := s.notifyOn(); err != nil {
		return nil, err
	}
	if err := notifyPerson(a); err != nil {
		return nil, err
	}
	if in.TZ != nil {
		if _, err := time.LoadLocation(*in.TZ); err != nil || len(*in.TZ) > 64 || *in.TZ == "" {
			return nil, errf(ErrInvalid, "tz must be an IANA time zone name")
		}
	}
	for kind, chans := range in.Matrix {
		if notifyKinds[kind] == nil {
			return nil, errf(ErrInvalid, "unknown notification kind "+kind)
		}
		for ch, on := range chans {
			if notifyProvider(ch) == nil {
				return nil, errf(ErrInvalid, "unknown channel "+ch)
			}
			if ch == "inapp" && !on {
				return nil, errf(ErrInvalid, "the bell can't be switched off; stop the subscription instead")
			}
		}
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO notification_prefs (user_id, tz, matrix) VALUES ($1, $2, coalesce($3::jsonb, '{}'))
		ON CONFLICT (user_id) DO UPDATE SET tz = coalesce($2, notification_prefs.tz),
			matrix = CASE WHEN $3::jsonb IS NULL THEN notification_prefs.matrix ELSE $3::jsonb END, updated_at = now()`,
		a.User.ID, in.TZ, matrixOrNil(in.Matrix)); err != nil {
		return nil, err
	}
	return s.GetNotifyPrefs(ctx, a)
}

func matrixOrNil(m map[string]map[string]bool) any {
	if m == nil {
		return nil
	}
	return m
}
