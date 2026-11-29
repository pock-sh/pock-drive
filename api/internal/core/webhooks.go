package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type Webhook struct {
	ID                 uuid.UUID `json:"id"`
	NodeID             uuid.UUID `json:"node_id"`
	URL                string    `json:"url"`
	EventTypes         []string  `json:"event_types"`
	IncludeDescendants bool      `json:"include_descendants"`
	CreatedBy          *UserRef  `json:"created_by"`
	CreatedAt          time.Time `json:"created_at"`
	Secret             string    `json:"secret,omitempty"`
}

type WebhookIn struct {
	URL                string   `json:"url"`
	EventTypes         []string `json:"event_types"`
	IncludeDescendants *bool    `json:"include_descendants"`
}

// WebhookPolicy controls where deliveries may go.
type WebhookPolicy struct {
	AllowHTTP     bool // local dev only
	AllowLoopback bool // local dev only
}

func (s *Service) CreateWebhook(ctx context.Context, a Actor, pol WebhookPolicy, nodeID uuid.UUID, in WebhookIn) (*Webhook, error) {
	if a.User == nil || !a.User.Capabilities.Webhooks {
		return nil, errf(ErrForbidden, "webhooks aren't enabled for you")
	}
	// People need Manage. A service (set up by an admin, and never made a
	// manager) may watch any folder it can read: deliveries only ever carry
	// what the subscriber can read anyway.
	n, err := s.require(ctx, s.DB, a, nodeID, func(c Can) bool { return c.Manage || (a.User.IsService() && c.Read) })
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "webhooks watch folders")
	}
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(pol.AllowHTTP && u.Scheme == "http")) {
		return nil, errf(ErrInvalid, "the URL must be https://")
	}
	// An address written into the URL is refused now; a name is checked
	// on every delivery, when it connects (webhookClient).
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && webhookAddrAllowed(ip, pol) != nil {
		return nil, errf(ErrInvalid, "the URL must point at a public address")
	}
	if len(in.EventTypes) == 0 {
		in.EventTypes = []string{"*"}
	}
	desc := true
	if in.IncludeDescendants != nil {
		desc = *in.IncludeDescendants
	}
	w := &Webhook{ID: newID(), NodeID: nodeID, URL: u.String(), EventTypes: in.EventTypes, IncludeDescendants: desc,
		Secret: "whsec_" + randomToken(24), CreatedBy: &UserRef{ID: a.User.ID, Name: a.User.Name}}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO webhooks (id, node_id, url, secret, event_types, include_descendants, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING created_at`, w.ID, nodeID, w.URL, w.Secret, w.EventTypes, desc, a.User.ID).Scan(&w.CreatedAt); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "webhook.created", NodeID: &nodeID, Data: map[string]any{"webhook_id": w.ID, "url": w.URL, "event_types": w.EventTypes}})
	})
	return w, err
}

func (s *Service) ListWebhooks(ctx context.Context, a Actor, nodeID uuid.UUID) ([]Webhook, error) {
	if _, err := s.require(ctx, s.DB, a, nodeID, func(c Can) bool { return c.Manage }); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT w.id, w.node_id, w.url, w.event_types, w.include_descendants, w.created_by, u.name, w.created_at
		FROM webhooks w JOIN users u ON u.id = w.created_by WHERE w.node_id = $1 AND w.disabled_at IS NULL ORDER BY w.created_at`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Webhook{}
	for rows.Next() {
		var (
			w    Webhook
			by   uuid.UUID
			name string
		)
		if err := rows.Scan(&w.ID, &w.NodeID, &w.URL, &w.EventTypes, &w.IncludeDescendants, &by, &name, &w.CreatedAt); err != nil {
			return nil, err
		}
		w.CreatedBy = &UserRef{ID: by, Name: name}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Service) webhookNode(ctx context.Context, id uuid.UUID) (uuid.UUID, error) {
	var nodeID uuid.UUID
	if err := s.DB.QueryRow(ctx, `SELECT node_id FROM webhooks WHERE id = $1 AND disabled_at IS NULL`, id).Scan(&nodeID); err != nil {
		return uuid.Nil, ErrNotFound
	}
	return nodeID, nil
}

func (s *Service) DeleteWebhook(ctx context.Context, a Actor, id uuid.UUID) error {
	nodeID, err := s.webhookNode(ctx, id)
	if err != nil {
		return err
	}
	if _, err := s.require(ctx, s.DB, a, nodeID, func(c Can) bool { return c.Manage }); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE webhooks SET disabled_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "webhook.deleted", NodeID: &nodeID, Data: map[string]any{"webhook_id": id}})
	})
}

type Delivery struct {
	ID           uuid.UUID  `json:"id"`
	EventID      uuid.UUID  `json:"event_id"`
	EventType    string     `json:"event_type"`
	Status       string     `json:"status"`
	Attempts     int        `json:"attempts"`
	ResponseCode *int       `json:"response_code"`
	LastError    *string    `json:"last_error"`
	CreatedAt    time.Time  `json:"created_at"`
	DeliveredAt  *time.Time `json:"delivered_at"`
}

func (s *Service) Deliveries(ctx context.Context, a Actor, id uuid.UUID) ([]Delivery, error) {
	nodeID, err := s.webhookNode(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.require(ctx, s.DB, a, nodeID, func(c Can) bool { return c.Manage }); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT d.id, d.event_id, e.type, d.status, d.attempts, d.response_code, d.last_error, d.created_at, d.delivered_at
		FROM webhook_deliveries d JOIN events e ON e.id = d.event_id WHERE d.webhook_id = $1 ORDER BY d.created_at DESC, e.seq DESC, d.id LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delivery{}
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.ID, &d.EventID, &d.EventType, &d.Status, &d.Attempts, &d.ResponseCode, &d.LastError, &d.CreatedAt, &d.DeliveredAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DispatchWebhooks turns new significant events into deliveries. It reads the
// event log from a stored cursor, so nothing is missed across restarts.
// Returns how many events it processed.
//
// It reads only up to the event horizon (eventHorizon), so an event whose
// transaction commits after a later one's is still delivered. The horizon
// is checked once, not waited for: this runs on every pass of the job loop,
// which must not stall. While it is unsettled nothing is processed and the
// next pass (or poll) tries again; a candidate kept from an earlier pass
// keeps it moving under steady overlapping writes. It is taken before the
// transaction below, which must not be open while it is checked.
func (s *Service) DispatchWebhooks(ctx context.Context) (int, error) {
	horizon, settled, err := s.eventHorizon(ctx, "webhooks", 0)
	if err != nil || !settled {
		return 0, err
	}
	processed := 0
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO outbox_cursors (name, seq) VALUES ('webhooks', 0) ON CONFLICT DO NOTHING`); err != nil {
			return err
		}
		var cursor int64
		if err := tx.QueryRow(ctx, `SELECT seq FROM outbox_cursors WHERE name = 'webhooks' FOR UPDATE`).Scan(&cursor); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT seq, id, type, node_id, routine OR (type ~ '^script\.[a-z0-9_]+\.[a-z0-9_]+$' AND NOT coalesce(data->'webhook' = 'true'::jsonb, false)) FROM events WHERE seq > $1 AND seq <= $2 ORDER BY seq LIMIT 200`, cursor, horizon) // F2: a script's own event reaches webhooks only when declared webhook = true (S-14)
		if err != nil {
			return err
		}
		type ev struct {
			seq     int64
			id      uuid.UUID
			typ     string
			node    *uuid.UUID
			routine bool
		}
		var evs []ev
		for rows.Next() {
			var e ev
			if err := rows.Scan(&e.seq, &e.id, &e.typ, &e.node, &e.routine); err != nil {
				rows.Close()
				return err
			}
			evs = append(evs, e)
		}
		rows.Close()
		for _, e := range evs {
			cursor = e.seq
			processed++
			if e.node == nil || skipsWebhooks(e.typ, e.routine) || PrivateEventType(e.typ) || strings.HasPrefix(e.typ, "webhook.") {
				continue
			}
			hooks, err := tx.Query(ctx, `SELECT w.id, w.created_by FROM webhooks w
				JOIN node_paths np ON np.ancestor_id = w.node_id AND np.descendant_id = $1
				WHERE w.disabled_at IS NULL AND (w.include_descendants OR np.depth <= 1)
				  AND ($2 = ANY(w.event_types) OR '*' = ANY(w.event_types))`, *e.node, e.typ)
			if err != nil {
				return err
			}
			type target struct{ id, owner uuid.UUID }
			var targets []target
			for hooks.Next() {
				var t target
				if err := hooks.Scan(&t.id, &t.owner); err != nil {
					hooks.Close()
					return err
				}
				targets = append(targets, t)
			}
			hooks.Close()
			var body []byte // rendered once, for the first subscriber allowed it
			for _, t := range targets {
				owner, err := s.UserByID(ctx, t.owner)
				if err != nil || owner.DisabledAt != nil || !owner.Capabilities.Webhooks || !s.CanRead(ctx, owner, *e.node) {
					continue // the subscriber can't see this item (any more)
				}
				if body == nil {
					if body, err = s.renderWebhookBody(ctx, e.seq); err != nil {
						return err
					}
				}
				did := newID()
				tag, err := tx.Exec(ctx, `INSERT INTO webhook_deliveries (id, webhook_id, event_id, status, payload) VALUES ($1,$2,$3,'pending',$4)
					ON CONFLICT DO NOTHING`, did, t.id, e.id, body)
				if err != nil {
					return err
				}
				if tag.RowsAffected() > 0 {
					if err := enqueue(ctx, tx, "webhook.deliver", map[string]any{"delivery_id": did}); err != nil {
						return err
					}
				}
			}
		}
		_, err = tx.Exec(ctx, `UPDATE outbox_cursors SET seq = $1 WHERE name = 'webhooks'`, cursor)
		return err
	})
	return processed, err
}

// skipsWebhooks: routine events are not delivered. For script events the
// event's routine flag decides (fourth review L). For the older types the
// fixed list still decides, and it disagrees with their flag in these cases,
// left for a separate decision (docs/scripts.md, "Events"):
//   - link.opened (always routine) and link.used for a view (routine) are
//     delivered;
//   - file.previewed under an override (not routine, so shown in activity)
//     is not delivered;
//   - file.indexed is listed but no longer emitted.
func skipsWebhooks(typ string, routine bool) bool {
	if strings.HasPrefix(typ, "script.") {
		return routine
	}
	return isRoutineType(typ)
}

func isRoutineType(t string) bool {
	switch t {
	case "folder.listed", "file.previewed", "search.performed", "file.indexed":
		return true
	}
	return false
}

// PrivateEventType reports event types about who is told what (link
// subscriptions): they concern the people involved and the link's managers,
// so they are never sent to webhooks, never streamed, and left out of item
// and folder activity unless they record an admin's override (every
// override shows there). The admin audit log keeps them.
func PrivateEventType(t string) bool {
	switch t {
	case "notification.subscribed", "notification.unsubscribed", "notification.subscribers_viewed":
		return true
	}
	return false
}

// privateEventTypes is PrivateEventType's list, for SQL.
var privateEventTypes = []string{"notification.subscribed", "notification.unsubscribed", "notification.subscribers_viewed"}

// DeliverWebhook performs one delivery attempt. A non-nil error means retry.
// Every attempt sends the body fixed when the delivery was made, and only
// while the subscriber may still receive it.
func (s *Service) DeliverWebhook(ctx context.Context, pol WebhookPolicy, deliveryID uuid.UUID) error {
	var (
		url, secret, status, eventType string
		eventSeq                       int64
		owner                          uuid.UUID
		node                           *uuid.UUID
		body                           []byte
	)
	err := s.DB.QueryRow(ctx, `SELECT w.url, w.secret, d.status, d.payload, e.type, e.seq, e.node_id, w.created_by FROM webhook_deliveries d
		JOIN webhooks w ON w.id = d.webhook_id JOIN events e ON e.id = d.event_id
		WHERE d.id = $1 AND w.disabled_at IS NULL`, deliveryID).Scan(&url, &secret, &status, &body, &eventType, &eventSeq, &node, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != "pending" {
		return nil
	}
	if why := s.webhookRefused(ctx, owner, node); why != "" {
		_, err := s.DB.Exec(ctx, `UPDATE webhook_deliveries SET status = 'failed', last_error = $2 WHERE id = $1`, deliveryID, why)
		return err
	}
	if body == nil {
		// Made before deliveries kept their body: fix it now, once.
		if body, err = s.renderWebhookBody(ctx, eventSeq); err != nil {
			return err
		}
		if err := s.DB.QueryRow(ctx, `UPDATE webhook_deliveries SET payload = coalesce(payload, $2) WHERE id = $1 RETURNING payload`,
			deliveryID, body).Scan(&body); err != nil {
			return err
		}
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "pock-drive-webhooks/1")
	req.Header.Set("X-Drive-Event", eventType)
	req.Header.Set("X-Drive-Delivery", deliveryID.String())
	req.Header.Set("X-Drive-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := webhookClient(pol).Do(req)
	code := 0
	if err == nil {
		code = resp.StatusCode
		resp.Body.Close()
		if code >= 200 && code < 300 {
			_, err = s.DB.Exec(ctx, `UPDATE webhook_deliveries SET status = 'delivered', attempts = attempts + 1, response_code = $2, delivered_at = now(), last_error = NULL WHERE id = $1`, deliveryID, code)
			return err
		}
		err = fmt.Errorf("HTTP %d", code)
	}
	var codePtr *int
	if code != 0 {
		codePtr = &code
	}
	_, _ = s.DB.Exec(ctx, `UPDATE webhook_deliveries SET attempts = attempts + 1, response_code = $2, last_error = $3 WHERE id = $1`, deliveryID, codePtr, err.Error())
	return err
}

// MarkDeliveryFailed is called when a delivery job runs out of attempts.
func (s *Service) MarkDeliveryFailed(ctx context.Context, deliveryID uuid.UUID) {
	_, _ = s.DB.Exec(ctx, `UPDATE webhook_deliveries SET status = 'failed' WHERE id = $1`, deliveryID)
}

// webhookRefused says why the subscriber may no longer receive a delivery
// on this item ("" when it may): it was disabled, lost the capability, or
// can no longer read the item. An item since purged has nothing newer to
// tell, so the body fixed earlier still goes.
func (s *Service) webhookRefused(ctx context.Context, ownerID uuid.UUID, node *uuid.UUID) string {
	owner, err := s.UserByID(ctx, ownerID)
	if err != nil || owner.DisabledAt != nil || !owner.Capabilities.Webhooks {
		return "the subscriber can no longer receive webhooks"
	}
	if node != nil {
		var exists bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE id = $1)`, *node).Scan(&exists); err == nil && exists && !s.CanRead(ctx, owner, *node) {
			return "the subscriber can no longer read this item"
		}
	}
	return ""
}

// renderWebhookBody is the body of a delivery of the event with this seq.
func (s *Service) renderWebhookBody(ctx context.Context, seq int64) ([]byte, error) {
	e, _, err := s.EventBySeq(ctx, seq)
	if err != nil {
		return nil, err
	}
	return s.webhookBody(ctx, e)
}

func (s *Service) webhookBody(ctx context.Context, e *Event) ([]byte, error) {
	payload := map[string]any{"id": e.ID, "type": e.Type, "at": e.At, "actor": e.Actor, "data": e.Data}
	if e.NodeID != nil {
		var (
			name, kind string
			parent     *uuid.UUID
		)
		if err := s.DB.QueryRow(ctx, `SELECT name, kind, parent_id FROM nodes WHERE id = $1`, *e.NodeID).Scan(&name, &kind, &parent); err == nil {
			payload["node"] = map[string]any{"id": e.NodeID, "name": name, "kind": kind, "parent_id": parent,
				"path": s.namePath(ctx, *e.NodeID), "uri": s.nodeURI(*e.NodeID)}
		}
	}
	return json.Marshal(payload)
}

func (s *Service) namePath(ctx context.Context, id uuid.UUID) string {
	rows, err := s.DB.Query(ctx, `SELECT n.name FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
		WHERE np.descendant_id = $1 AND n.parent_id IS NOT NULL ORDER BY np.depth DESC`, id)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var parts []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			parts = append(parts, n)
		}
	}
	return "/" + strings.Join(parts, "/")
}

// webhookBlocked are the addresses a delivery may never reach: private,
// shared (CGNAT, which the cluster uses), link-local (cloud metadata),
// loopback, unspecified, multicast and reserved ranges, and the IPv6
// prefixes that embed or route to IPv4 ones. Loopback is checked apart, for
// local dev.
var webhookBlocked = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:db8::/32",
		"2002::/16", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// webhookAddrAllowed says whether a delivery may connect to ip.
func webhookAddrAllowed(ip netip.Addr, pol WebhookPolicy) error {
	ip = ip.Unmap()
	if ip.IsLoopback() {
		if pol.AllowLoopback {
			return nil
		}
		return fmt.Errorf("webhook target %s is not allowed", ip)
	}
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return fmt.Errorf("webhook target %s is not allowed", ip)
	}
	for _, p := range webhookBlocked {
		if p.Contains(ip) {
			return fmt.Errorf("webhook target %s is not allowed", ip)
		}
	}
	return nil
}

// webhookClient refuses every internal target (webhookAddrAllowed), checked
// on the address actually dialled: a name that resolves, or re-resolves
// between checks, to an internal address is refused when it connects.
// Redirects are never followed.
// webhookClient is defined in os_native.go / os_js.go.
