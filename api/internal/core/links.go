package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

type LinkIn struct {
	Mode      string     `json:"mode"`
	Password  string     `json:"password"`
	ExpiresAt *time.Time `json:"expires_at"`
	MaxUses   *int       `json:"max_uses"`
	// Slug is an optional readable address: /s/<slug> next to /s/<token>.
	Slug string `json:"slug"`
	// Message is optional formatted text shown at the top of the link's page
	// (HTML from the share dialog's editor, cleaned by CleanLinkMessage).
	Message string `json:"message"`
	// Label says who the link is for ("Avengers Tower – structural
	// drawings"); notifications about the link name it by this.
	Label      string `json:"label"`
	CustomHost string `json:"custom_host"`
	ThemeJSON  string `json:"theme_json"`
	// Upload links (notifications on): NotifyMe subscribes the creator
	// (omitted = yes); NotifyAlso adds people who can see the folder.
	NotifyMe   *bool       `json:"notify_me"`
	NotifyAlso []uuid.UUID `json:"notify_also"`
}

// LinkPatch changes a link. Nil fields stay as they are; an empty slug or
// password removes it, and the Clear flags remove the expiry or use limit.
type LinkPatch struct {
	Mode         *string    `json:"mode"`
	Slug         *string    `json:"slug"`
	Password     *string    `json:"password"`
	ExpiresAt    *time.Time `json:"expires_at"`
	ClearExpiry  bool       `json:"clear_expiry"`
	MaxUses      *int       `json:"max_uses"`
	ClearMaxUses bool       `json:"clear_max_uses"`
	// Message replaces the page's message; "" (or one with no words) removes it.
	Message *string `json:"message"`
	// Label replaces who the link is for; "" removes it.
	Label      *string `json:"label"`
	CustomHost *string `json:"custom_host"`
	ThemeJSON  *string `json:"theme_json"`
}

// cleanLinkLabel trims a link label; nil when empty.
func cleanLinkLabel(in string) (*string, error) {
	v := cleanUntrusted(in, 1000)
	if v == "" {
		return nil, nil
	}
	if len([]rune(v)) > 120 {
		return nil, errf(ErrInvalid, "labels are at most 120 characters")
	}
	return &v, nil
}

var slugRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)
var customHostRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)

func normalizeCustomHost(in string) (*string, error) {
	v := strings.ToLower(strings.TrimSpace(in))
	v = strings.TrimPrefix(v, "https://")
	v = strings.TrimPrefix(v, "http://")
	v = strings.TrimSuffix(v, "/")
	if idx := strings.IndexByte(v, '/'); idx >= 0 {
		v = v[:idx]
	}
	if idx := strings.IndexByte(v, ':'); idx >= 0 {
		v = v[:idx]
	}
	if v == "" {
		return nil, nil
	}
	if len(v) < 2 || len(v) > 120 || strings.Contains(v, "..") || !customHostRe.MatchString(v) {
		return nil, errf(ErrInvalid, "custom host must be a valid domain or subdomain (e.g. shanties.example.com)")
	}
	return &v, nil
}

func cleanThemeJSON(in string) (*string, error) {
	v := strings.TrimSpace(in)
	if v == "" {
		return nil, nil
	}
	if len(v) > 32*1024 {
		return nil, errf(ErrInvalid, "share theme JSON exceeds 32 KB limit")
	}
	if !json.Valid([]byte(v)) || !strings.HasPrefix(v, "{") {
		return nil, errf(ErrInvalid, "share theme must be a valid JSON object")
	}
	return &v, nil
}

// normalizeSlug checks a readable address: 3 to 48 lowercase letters, digits
// and hyphens, not starting or ending with a hyphen. 32 characters is a
// token's length, so a slug never is one.
func normalizeSlug(in string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(in))
	if len(v) < 3 || len(v) > 48 || len(v) == 32 || !slugRe.MatchString(v) {
		return "", errf(ErrInvalid, "addresses are 3 to 48 letters, digits and hyphens (not 32 long), starting and ending with a letter or digit")
	}
	return v, nil
}

func checkLinkMode(a Actor, n *Node, mode string) error {
	caps := a.User.Capabilities
	switch mode {
	case "view", "download":
		if !caps.PublicLinks {
			return errf(ErrForbidden, "you can't create share links")
		}
	case "upload":
		if !caps.UploadLinks {
			return errf(ErrForbidden, "you can't create upload links")
		}
		if n.Kind != "folder" {
			return errf(ErrInvalid, "upload links must point at a folder")
		}
	default:
		return errf(ErrInvalid, "mode must be view, download or upload")
	}
	return nil
}

func hashLinkPassword(pw string) (*string, error) {
	if len(pw) < 6 {
		return nil, errf(ErrInvalid, "passwords need at least 6 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	hs := string(h)
	return &hs, nil
}

func (s *Service) linkKey() []byte {
	h := sha256.Sum256(append([]byte("drive-link-token:"), s.Secret...))
	return h[:]
}

func (s *Service) sealToken(tok string) ([]byte, error) {
	block, err := aes.NewCipher(s.linkKey())
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(tok), nil), nil
}

func (s *Service) openToken(b []byte) string {
	block, err := aes.NewCipher(s.linkKey())
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(b) < gcm.NonceSize() {
		return ""
	}
	out, err := gcm.Open(nil, b[:gcm.NonceSize()], b[gcm.NonceSize():], nil)
	if err != nil {
		return ""
	}
	return string(out)
}

func (s *Service) linkURL(tok string) string {
	base := strings.TrimRight(s.WebURL, "/")
	if base == "" {
		base = strings.TrimRight(s.PublicURL, "/")
	}
	return base + "/s/" + tok
}

var errSlugTaken = errf(ErrConflict, "that address is already taken by another link")

// CreateLink makes a share link. Managers only; the creator's capabilities
// decide which modes are allowed. Guests never create links.
func (s *Service) CreateLink(ctx context.Context, a Actor, nodeID uuid.UUID, in LinkIn) (*Link, error) {
	var pw *string
	if in.Password != "" {
		var err error
		if pw, err = hashLinkPassword(in.Password); err != nil {
			return nil, err
		}
	}
	id := newID()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return s.createLinkTx(ctx, tx, a, id, nodeID, in, pw) })
	if err != nil {
		return nil, err
	}
	lookupID := nodeID
	if m, _, ok := s.resolveHostNode(ctx, nodeID); ok {
		lookupID = m.AnchorID
	}
	links, err := s.links(ctx, lookupID)
	if err != nil {
		return nil, err
	}
	if err := s.markNotifyMe(ctx, a, links); err != nil {
		return nil, err
	}
	for _, l := range links {
		if l.ID == id {
			return &l, nil
		}
	}
	return nil, ErrNotFound
}

// createLinkTx is CreateLink's checks and writes, in tx; pw is the hashed
// password, if any.
func (s *Service) createLinkTx(ctx context.Context, tx pgx.Tx, a Actor, id, nodeID uuid.UUID, in LinkIn, pw *string) error {
	var hostRel *string
	dbNodeID := nodeID
	if m, rel, ok := s.resolveHostNode(ctx, nodeID); ok {
		dbNodeID = m.AnchorID
		if rel != "" {
			r := rel
			hostRel = &r
		}
	}
	n, err := s.require(ctx, tx, a, dbNodeID, func(c Can) bool { return c.Share })
	if err != nil {
		return err
	}
	nodeID = dbNodeID
	if n.Kind == "shortcut" {
		return errf(ErrInvalid, "share the shortcut's target instead")
	}
	if err := checkLinkMode(a, n, in.Mode); err != nil {
		return err
	}
	var slug *string
	if in.Slug != "" {
		v, err := normalizeSlug(in.Slug)
		if err != nil {
			return err
		}
		slug = &v
	}
	msg, err := CleanLinkMessage(in.Message)
	if err != nil {
		return err
	}
	if in.ExpiresAt != nil && in.ExpiresAt.Before(time.Now()) {
		return errf(ErrInvalid, "expiry is in the past")
	}
	if in.MaxUses != nil && *in.MaxUses < 1 {
		return errf(ErrInvalid, "max_uses must be at least 1")
	}
	label, err := cleanLinkLabel(in.Label)
	if err != nil {
		return err
	}
	if len(in.NotifyAlso) > 0 && s.Notifications && in.Mode == "upload" {
		if err := s.checkNotifyTargets(ctx, nodeID, in.NotifyAlso); err != nil { // notify_subs.go
			return err
		}
	}
	tok := randomToken(24)
	enc, err := s.sealToken(tok)
	if err != nil {
		return err
	}
	if in.Mode == "upload" {
		if err := checkUnsealed(ctx, tx, nodeID, false); err != nil {
			return err
		}
		if err := s.refuseUploadLinkInTree(ctx, tx, a, nodeID); err != nil { // managed folders (main, #142)
			return err
		}
	}
	customHost, err := normalizeCustomHost(in.CustomHost)
	if err != nil {
		return err
	}
	themeJSON, err := cleanThemeJSON(in.ThemeJSON)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO share_links (id, node_id, token_hash, token_enc, mode, password_hash, expires_at, max_uses, created_by, slug, message, label, custom_host, theme_json, host_rel)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, id, nodeID, hashToken(tok), enc, in.Mode, pw, in.ExpiresAt, in.MaxUses, a.User.ID, slug, msg, label, customHost, themeJSON, hostRel); err != nil {
		if isUnique(err) {
			return errSlugTaken
		}
		return err
	}
	if err := s.emit(ctx, tx, a, EventIn{Type: "link.created", NodeID: &nodeID, Override: n.overrideFor(RankManager), Data: map[string]any{
		"link_id": id, "mode": in.Mode, "password": pw != nil, "expires_at": in.ExpiresAt, "max_uses": in.MaxUses, "slug": slug, "message": msg != nil,
		"label": label != nil}}); err != nil {
		return err
	}
	return s.subscribeOnCreate(ctx, tx, a, nodeID, id, in, n.overrideFor(RankManager)) // notify_subs.go
}

// rehearseCreateLink is CreateLink's every check for a, none of its writes
// (rehearse.go). No password: a script's link has none.
func (s *Service) rehearseCreateLink(ctx context.Context, a Actor, nodeID uuid.UUID, in LinkIn) error {
	return s.rehearse(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.createLinkTx(ctx, tx, a, newID(), nodeID, in, nil)
	})
}

// rehearseRevokeLink is RevokeLink's every check for a, none of its writes.
func (s *Service) rehearseRevokeLink(ctx context.Context, a Actor, linkID uuid.UUID) error {
	_, err := s.linkFor(ctx, a, linkID)
	return err
}

func (s *Service) links(ctx context.Context, nodeID uuid.UUID) ([]Link, error) {
	return s.queryLinks(ctx, `l.node_id = $1 AND (l.revoked_at IS NULL OR l.revoked_at > now() - interval '30 days')`, nodeID)
}

// queryLinks reads links (l) with their creators (u) and items (n).
func (s *Service) queryLinks(ctx context.Context, where string, args ...any) ([]Link, error) {
	rows, err := s.DB.Query(ctx, `SELECT l.id, l.node_id, l.mode, l.token_enc, l.password_hash IS NOT NULL, l.expires_at, l.max_uses, l.uses,
		l.created_by, u.name, l.created_at, l.revoked_at, l.slug, l.message, l.label, l.custom_host, l.theme_json, l.host_rel, n.name, n.kind, `+pathOf("n.id")+`
		FROM share_links l JOIN users u ON u.id = l.created_by JOIN nodes n ON n.id = l.node_id
		WHERE `+where+` ORDER BY l.created_at DESC LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Link{}
	for rows.Next() {
		var (
			l    Link
			enc  []byte
			by   uuid.UUID
			name string
		)
		if err := rows.Scan(&l.ID, &l.NodeID, &l.Mode, &enc, &l.HasPassword, &l.ExpiresAt, &l.MaxUses, &l.Uses, &by, &name, &l.CreatedAt, &l.RevokedAt,
			&l.Slug, &l.Message, &l.Label, &l.CustomHost, &l.ThemeJSON, &l.HostRel, &l.NodeName, &l.NodeKind, &l.NodePath); err != nil {
			return nil, err
		}
		if l.HostRel != nil && *l.HostRel != "" {
			l.NodeName = path.Base(*l.HostRel)
			l.NodePath = strings.TrimRight(l.NodePath, "/") + "/" + *l.HostRel
		}
		l.CreatedBy = &UserRef{ID: by, Name: name}
		if l.RevokedAt == nil {
			if tok := s.openToken(enc); tok != "" {
				l.TokenURL = s.linkURL(tok)
				l.URL = l.TokenURL
			}
			if l.Slug != nil {
				l.URL = s.linkURL(*l.Slug)
			}
			if l.CustomHost != nil && *l.CustomHost != "" {
				ch := *l.CustomHost
				if strings.Contains(ch, ".") {
					l.CustomURL = "https://" + ch
				}
			}
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ListLinks lists an item's links for those who may share it: whoever can
// make a link to something can see, change and revoke its links.
func (s *Service) ListLinks(ctx context.Context, a Actor, nodeID uuid.UUID) ([]Link, error) {
	dbNodeID := nodeID
	hostRel := ""
	isHostSub := false
	if m, rel, ok := s.resolveHostNode(ctx, nodeID); ok {
		dbNodeID = m.AnchorID
		hostRel = rel
		isHostSub = true
	}
	if _, err := s.require(ctx, s.DB, a, dbNodeID, func(c Can) bool { return c.Share || c.Manage }); err != nil {
		return nil, err
	}
	var (
		ls  []Link
		err error
	)
	if isHostSub {
		ls, err = s.queryLinks(ctx, `l.node_id = $1 AND COALESCE(l.host_rel, '') = $2 AND (l.revoked_at IS NULL OR l.revoked_at > now() - interval '30 days')`, dbNodeID, hostRel)
	} else {
		ls, err = s.links(ctx, dbNodeID)
	}
	if err != nil {
		return nil, err
	}
	return ls, s.markNotifyMe(ctx, a, ls)
}

// linkFor loads a live link for a change: allowed for its creator and for
// whoever may share (or manage) what it points at.
func (s *Service) linkFor(ctx context.Context, a Actor, linkID uuid.UUID) (*Node, error) {
	var nodeID, createdBy uuid.UUID
	if err := s.DB.QueryRow(ctx, `SELECT node_id, created_by FROM share_links WHERE id = $1 AND revoked_at IS NULL`, linkID).Scan(&nodeID, &createdBy); err != nil {
		return nil, ErrNotFound
	}
	if createdBy == a.User.ID {
		return s.loadNode(ctx, s.DB, a, nodeID, false)
	}
	return s.require(ctx, s.DB, a, nodeID, func(c Can) bool { return c.Share || c.Manage })
}

// UpdateLink changes a live link's address, password, expiry, use limit or
// access. A new or removed password locks out everyone who unlocked the old
// one.
func (s *Service) UpdateLink(ctx context.Context, a Actor, linkID uuid.UUID, p LinkPatch) (*Link, error) {
	n, err := s.linkFor(ctx, a, linkID)
	if err != nil {
		return nil, err
	}
	sets, args, changed := []string{}, []any{linkID}, map[string]any{"link_id": linkID}
	set := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, col+" = $"+strconv.Itoa(len(args)))
	}
	if p.Mode != nil {
		if err := checkLinkMode(a, n, *p.Mode); err != nil {
			return nil, err
		}
		var cur string
		if err := s.DB.QueryRow(ctx, `SELECT mode FROM share_links WHERE id = $1`, linkID).Scan(&cur); err != nil {
			return nil, err
		}
		if (cur == "upload") != (*p.Mode == "upload") {
			return nil, errf(ErrInvalid, "an upload link can't become a view or download link (or the other way); make a new link")
		}
		set("mode", *p.Mode)
		changed["mode"] = *p.Mode
	}
	if p.Slug != nil {
		var slug *string
		if *p.Slug != "" {
			v, err := normalizeSlug(*p.Slug)
			if err != nil {
				return nil, err
			}
			slug = &v
		}
		set("slug", slug)
		changed["slug"] = slug
	}
	if p.Password != nil {
		var pw *string
		if *p.Password != "" {
			if pw, err = hashLinkPassword(*p.Password); err != nil {
				return nil, err
			}
		}
		set("password_hash", pw)
		changed["password"] = pw != nil
	}
	switch {
	case p.ClearExpiry:
		set("expires_at", nil)
		changed["expires_at"] = nil
	case p.ExpiresAt != nil:
		if p.ExpiresAt.Before(time.Now()) {
			return nil, errf(ErrInvalid, "expiry is in the past")
		}
		set("expires_at", *p.ExpiresAt)
		changed["expires_at"] = *p.ExpiresAt
	}
	if p.Message != nil {
		msg, err := CleanLinkMessage(*p.Message)
		if err != nil {
			return nil, err
		}
		set("message", msg)
		changed["message"] = msg != nil
	}
	if p.Label != nil {
		label, err := cleanLinkLabel(*p.Label)
		if err != nil {
			return nil, err
		}
		set("label", label)
		changed["label"] = label != nil
	}
	if p.CustomHost != nil {
		ch, err := normalizeCustomHost(*p.CustomHost)
		if err != nil {
			return nil, err
		}
		set("custom_host", ch)
		changed["custom_host"] = ch
	}
	if p.ThemeJSON != nil {
		tj, err := cleanThemeJSON(*p.ThemeJSON)
		if err != nil {
			return nil, err
		}
		set("theme_json", tj)
		changed["theme_json"] = tj != nil
	}
	switch {
	case p.ClearMaxUses:
		set("max_uses", nil)
		changed["max_uses"] = nil
	case p.MaxUses != nil:
		if *p.MaxUses < 1 {
			return nil, errf(ErrInvalid, "max_uses must be at least 1")
		}
		set("max_uses", *p.MaxUses)
		changed["max_uses"] = *p.MaxUses
	}
	if len(sets) > 0 {
		err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			var upload bool
			if err := tx.QueryRow(ctx, `SELECT mode = 'upload' FROM share_links WHERE id = $1`, linkID).Scan(&upload); err != nil {
				return err
			}
			if upload {
				if err := checkUnsealed(ctx, tx, n.ID, false); err != nil {
					return err
				}
				if err := s.refuseUploadLinkInTree(ctx, tx, a, n.ID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE share_links SET `+strings.Join(sets, ", ")+` WHERE id = $1 AND revoked_at IS NULL`, args...); err != nil {
				if isUnique(err) {
					return errSlugTaken
				}
				return err
			}
			return s.emit(ctx, tx, a, EventIn{Type: "link.updated", NodeID: &n.ID, Data: changed})
		})
		if err != nil {
			return nil, err
		}
	}
	ls, err := s.queryLinks(ctx, `l.id = $1`, linkID)
	if err != nil {
		return nil, err
	}
	if len(ls) == 0 {
		return nil, ErrNotFound
	}
	return &ls[0], s.markNotifyMe(ctx, a, ls)
}

// RevokeLink is allowed for the link's creator and whoever may share the item.
func (s *Service) RevokeLink(ctx context.Context, a Actor, linkID uuid.UUID) error {
	n, err := s.linkFor(ctx, a, linkID)
	if err != nil {
		return err
	}
	nodeID := n.ID
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE share_links SET revoked_at = now(), revoked_by = $2 WHERE id = $1`, linkID, a.User.ID); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "link.revoked", NodeID: &nodeID, Data: map[string]any{"link_id": linkID}})
	})
}

// ---- Public side ----

// PublicLink is a resolved, currently valid link.
type PublicLink struct {
	ID          uuid.UUID
	NodeID      uuid.UUID
	Mode        string
	HasPassword bool
	ExpiresAt   *time.Time
	// MaxUses is the link's use limit (nil: unlimited). The share page only
	// learns whether there is one (uses_limited), not the numbers.
	MaxUses *int
	Slug       *string
	Message    *string
	Label      *string
	CustomHost *string
	ThemeJSON  *string
	HostRel    string
	pwHash     *string
	creator    *User
	// Set per request by the HTTP layer: a signed-in member who can open the
	// item anyway (no password asked, recorded as them) and the visitor
	// cookie that tells one visitor's opens from another's.
	Member    *User
	CanManage bool
	Visitor   string
	HostMount string
}

type PublicNode struct {
	ID           uuid.UUID `json:"id"`
	Name         string    `json:"name"`
	Kind         string    `json:"kind"`
	DisplayTitle string    `json:"display_title,omitempty"`
	Snippet      string    `json:"snippet,omitempty"`
	Match        string    `json:"match,omitempty"`
	RelPath      string    `json:"rel_path,omitempty"`
	SiblingCount int       `json:"sibling_count,omitempty"`
	Size      int64     `json:"size"`
	Mime      string    `json:"mime"`
	UpdatedAt time.Time `json:"updated_at"`
	Thumbnail bool      `json:"thumbnail"`
	// Version: the file's current version (absent for a folder). A page that
	// keeps what it learned from a file's bytes keys it by this, so a new
	// version is never read with an old one's offsets.
	Version *uuid.UUID `json:"version,omitempty"`
	// Archived: the original is in deep archive and not restored (only when
	// archive tiers are on); the page says to ask whoever shared it.
	Archived bool `json:"archived,omitempty"`
}

// blockedSQL is true for a node whose current object is deep-archived and not
// restored (the SQL twin of tierRow.blocked).
var blockedSQL = `EXISTS (SELECT 1 FROM versions bv JOIN object_tiers bt ON bt.object_key = bv.object_key
	WHERE bv.id = n.current_version_id AND ` + tierBlockedSQL("bt") + `)`

// ResolveLink checks the token, expiry, use limit, and that the creator still
// has the access the link relies on. Links die with their creator's access.
func (s *Service) ResolveLink(ctx context.Context, tok string) (*PublicLink, error) {
	if hl, ok := s.hostResolvePublicLink(tok); ok {
		return hl, nil
	}
	var (
		l       PublicLink
		revoked *time.Time
		maxUses *int
		uses    int
		creator uuid.UUID
	)
	const cols = `SELECT id, node_id, mode, password_hash, expires_at, max_uses, uses, created_by, revoked_at, slug, message, label, custom_host, theme_json, COALESCE(host_rel, '') FROM share_links `
	scan := func(row pgx.Row) error {
		return row.Scan(&l.ID, &l.NodeID, &l.Mode, &l.pwHash, &l.ExpiresAt, &maxUses, &uses, &creator, &revoked, &l.Slug, &l.Message, &l.Label, &l.CustomHost, &l.ThemeJSON, &l.HostRel)
	}
	err := scan(s.DB.QueryRow(ctx, cols+`WHERE token_hash = $1`, hashToken(tok)))
	if err != nil {
		// A readable address (/s/<slug>): only live links hold one.
		if slug, serr := normalizeSlug(tok); serr == nil {
			err = scan(s.DB.QueryRow(ctx, cols+`WHERE lower(slug) = $1 AND revoked_at IS NULL`, slug))
		}
	}
	if err != nil {
		return nil, ErrNotFound
	}
	l.HasPassword = l.pwHash != nil
	if revoked != nil {
		return nil, ErrNotFound
	}
	if l.ExpiresAt != nil && l.ExpiresAt.Before(time.Now()) {
		return nil, errf(ErrLinkExpired, "this link has expired")
	}
	if maxUses != nil && uses >= *maxUses {
		return nil, errf(ErrLinkExpired, "this link has been used up")
	}
	l.MaxUses = maxUses
	u, err := s.UserByID(ctx, creator)
	if err != nil || u.DisabledAt != nil {
		return nil, ErrNotFound
	}
	if l.Mode != "upload" {
		// Paused writes stop the creator's upload links, not what they
		// shared for reading.
		u.WritesPausedAt = nil
	}
	l.creator = u
	// A script's identity shares where it can edit while its approved
	// version still holds links.create (Actor.LinkShare; review A, High):
	// its links live as long as that standing, as a person's do with theirs.
	ca := Actor{User: u}
	if u.IsService() {
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scripts sc JOIN script_grants g ON g.version_id = sc.approved_version_id
			WHERE sc.principal_id = $1 AND g.right_name = 'links.create')`, u.ID).Scan(&ca.LinkShare); err != nil {
			return nil, err
		}
	}
	n, err := s.loadNode(ctx, s.DB, ca, l.NodeID, false)
	if err != nil || !n.Can.Share {
		return nil, ErrNotFound
	}
	if (l.Mode == "upload" && !u.Capabilities.UploadLinks) || (l.Mode != "upload" && !u.Capabilities.PublicLinks) {
		return nil, ErrNotFound
	}
	return &l, nil
}

// CheckLinkPassword verifies the password and returns an unlock cookie value.
// A wrong password is recorded, for the link's activity.
func (s *Service) CheckLinkPassword(ctx context.Context, l *PublicLink, password, ip, agent string) (string, error) {
	if l.pwHash != nil && bcrypt.CompareHashAndPassword([]byte(*l.pwHash), []byte(password)) != nil {
		a := s.linkActor(l, ip, agent)
		s.emitNow(ctx, a, EventIn{Type: "link.password_failed", NodeID: &l.NodeID, Data: map[string]any{"link_id": l.ID}})
		return "", errf(ErrForbidden, "wrong password")
	}
	return s.unlockValue(l, time.Now().Add(12*time.Hour)), nil
}

// MemberUnlock is the unlock cookie for a signed-in member who skipped the
// password (LinkMember): their later requests go through like anyone's.
func (s *Service) MemberUnlock(l *PublicLink) string {
	return s.unlockValue(l, time.Now().Add(12*time.Hour))
}

// unlockValue signs the link, the expiry and the password it was unlocked
// with: changing or removing the password ends every earlier unlock.
func (s *Service) unlockValue(l *PublicLink, exp time.Time) string {
	msg := l.ID.String() + "|" + strconv.FormatInt(exp.Unix(), 10)
	pw := ""
	if l.pwHash != nil {
		h := sha256.Sum256([]byte(*l.pwHash))
		pw = hex.EncodeToString(h[:8])
	}
	m := hmac.New(sha256.New, s.Secret)
	m.Write([]byte("link-unlock:" + msg + "|" + pw))
	return base64.RawURLEncoding.EncodeToString([]byte(msg)) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Unlocked reports whether a password-protected link was unlocked by cookie.
func (s *Service) Unlocked(l *PublicLink, cookie string) bool {
	if !l.HasPassword {
		return true
	}
	parts := strings.SplitN(cookie, ".", 2)
	if len(parts) != 2 {
		return false
	}
	msg, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	fields := strings.SplitN(string(msg), "|", 2)
	if len(fields) != 2 || fields[0] != l.ID.String() {
		return false
	}
	exp, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	expect := s.unlockValue(l, time.Unix(exp, 0))
	return hmac.Equal([]byte(expect), []byte(cookie))
}

func (s *Service) linkActor(l *PublicLink, ip, agent string) Actor {
	id := l.ID
	a := Actor{LinkID: &id, Channel: "link", IP: ip, Agent: agent, Member: l.Member, Visitor: visitorKey(l.Visitor, ip, agent), Place: s.locate(ip)}
	if l.creator != nil {
		owner := l.creator.ID
		a.LinkOwner = &owner
	}
	return a
}

// visitorKey tells visitors apart: their cookie, or (cookies off) a hash of
// address and browser.
func visitorKey(cookie, ip, agent string) string {
	if cookie != "" {
		return cookie
	}
	h := sha256.Sum256([]byte(ip + "|" + agent))
	return "h" + hex.EncodeToString(h[:8])
}

// LinkMember says whether a signed-in person can open the link's item
// without it (they skip the password) and may manage its links.
func (s *Service) LinkMember(ctx context.Context, l *PublicLink, u *User) (member, manage bool) {
	if u == nil || u.DisabledAt != nil {
		return false, false
	}
	n, err := s.loadNode(ctx, s.DB, Actor{User: u, Channel: "web"}, l.NodeID, false)
	if err != nil || !n.Can.Read {
		return false, false
	}
	return true, n.Can.Share || n.Can.Manage
}

// RecordLinkOpen notes that someone opened the link's page: once per visitor
// every 30 minutes, so reloads don't count.
func (s *Service) RecordLinkOpen(ctx context.Context, l *PublicLink, ip, agent string) {
	if l.HostMount != "" {
		return
	}
	a := s.linkActor(l, ip, agent)
	if s.seenRecently(ctx, l.ID, "link.opened", a.Visitor, nil, 30*time.Minute) {
		return
	}
	s.emitNow(ctx, a, EventIn{Type: "link.opened", Routine: true, NodeID: &l.NodeID, Data: map[string]any{"link_id": l.ID}})
}

// seenRecently reports whether the visitor already has this kind of event on
// the link (for the node, when given) within the window.
func (s *Service) seenRecently(ctx context.Context, linkID uuid.UUID, typ, visitor string, node *uuid.UUID, within time.Duration) bool {
	var seen bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM events WHERE link_id = $1 AND type = $2 AND at > now() - $3::interval
		AND client->>'visitor' = $4 AND ($5::uuid IS NULL OR node_id = $5))`,
		linkID, typ, strconv.Itoa(int(within.Seconds()))+" seconds", visitor, node).Scan(&seen)
	return err == nil && seen
}

// takeLinkUse counts one use of the link inside the transaction that records
// what it was used for, and refuses a use past max_uses: the cap holds
// however many requests passed ResolveLink's check at once.
func takeLinkUse(ctx context.Context, tx pgx.Tx, linkID uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE share_links SET uses = uses + 1 WHERE id = $1 AND (max_uses IS NULL OR uses < max_uses)`, linkID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errf(ErrLinkExpired, "this link has been used up")
	}
	return nil
}

// linkTarget returns a node inside the link's subtree, refusing anything
// under a restricted folder below the link (restriction stops the link too).
func (s *Service) linkTarget(ctx context.Context, l *PublicLink, id *uuid.UUID) (*PublicNode, error) {
	target := l.NodeID
	if id != nil {
		target = *id
	}
	var pn PublicNode
	var depth int
	var blocked bool
	err := s.DB.QueryRow(ctx, `SELECT n.id, n.name, n.kind, n.size, n.mime, n.updated_at, n.current_version_id,
			EXISTS (SELECT 1 FROM derivatives d WHERE d.version_id = n.current_version_id AND d.kind = 'thumbnail'), np.depth, `+blockedSQL+`
		FROM nodes n JOIN node_paths np ON np.descendant_id = n.id AND np.ancestor_id = $1
		WHERE n.id = $2 AND n.trashed_at IS NULL AND (n.kind = 'folder' OR n.current_version_id IS NOT NULL)`, l.NodeID, target).
		Scan(&pn.ID, &pn.Name, &pn.Kind, &pn.Size, &pn.Mime, &pn.UpdatedAt, &pn.Version, &pn.Thumbnail, &depth, &blocked)
	if err != nil {
		return nil, ErrNotFound
	}
	pn.Archived = blocked && s.archiveOn()
	if depth > 0 {
		var blocked bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
			WHERE np.descendant_id = $1 AND np.depth < $2 AND n.restricted)`, target, depth).Scan(&blocked); err != nil || blocked {
			return nil, ErrNotFound
		}
	}
	return &pn, nil
}

func (s *Service) LinkNode(ctx context.Context, l *PublicLink) (*PublicNode, error) {
	if _, _, pn, isHost, err := s.hostLinkTarget(ctx, l, nil); isHost {
		return pn, err
	}
	if l.Mode == "upload" {
		if err := checkUnsealed(ctx, s.DB, l.NodeID, false); err != nil {
			return nil, err
		}
		// An upload link made before the folder was claimed: say so before
		// the visitor picks files, without naming who manages it.
		if r, err := treeRootOf(ctx, s.DB, l.NodeID); err != nil {
			return nil, err
		} else if r != nil {
			return nil, errTreeVisitor
		}
	}
	return s.linkTarget(ctx, l, nil)
}

func (s *Service) LinkChildren(ctx context.Context, l *PublicLink, folder *uuid.UUID) ([]PublicNode, error) {
	if items, isHost, err := s.hostLinkChildren(ctx, l, folder); isHost {
		return items, err
	}
	if l.Mode == "upload" {
		return nil, ErrForbidden
	}
	f, err := s.linkTarget(ctx, l, folder)
	if err != nil {
		return nil, err
	}
	if f.Kind != "folder" {
		return nil, errf(ErrInvalid, "not a folder")
	}
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.name, n.kind, n.size, n.mime, n.updated_at, n.current_version_id,
			EXISTS (SELECT 1 FROM derivatives d WHERE d.version_id = n.current_version_id AND d.kind = 'thumbnail'), `+blockedSQL+`
		FROM nodes n WHERE n.parent_id = $1 AND n.trashed_at IS NULL AND NOT n.restricted
		AND (n.kind = 'folder' OR n.current_version_id IS NOT NULL)
		ORDER BY (n.kind = 'folder') DESC, lower(n.name) LIMIT 2000`, f.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicNode{}
	for rows.Next() {
		var p PublicNode
		var blocked bool
		if err := rows.Scan(&p.ID, &p.Name, &p.Kind, &p.Size, &p.Mime, &p.UpdatedAt, &p.Version, &p.Thumbnail, &blocked); err != nil {
			return nil, err
		}
		p.Archived = blocked && s.archiveOn()
		out = append(out, p)
	}
	return out, rows.Err()
}

// LinkContentURL signs a download through a link and counts the use.
// LinkDownload is Download for a share link (download mode only). Recording
// it counts a link use.
func (s *Service) LinkDownload(ctx context.Context, l *PublicLink, node *uuid.UUID, ip, agent string) (*Content, error) {
	if c, isHost, err := s.hostLinkDownload(ctx, l, node); isHost {
		return c, err
	}
	if l.Mode != "download" {
		return nil, ErrForbidden
	}
	pn, err := s.linkTarget(ctx, l, node)
	if err != nil {
		return nil, err
	}
	if pn.Kind != "file" {
		return nil, errf(ErrInvalid, "folders have no content")
	}
	c := &Content{Name: pn.Name}
	if err := s.DB.QueryRow(ctx, `SELECT v.id, v.object_key, v.mime, v.size, v.sha256 FROM nodes n JOIN versions v ON v.id = n.current_version_id WHERE n.id = $1`,
		pn.ID).Scan(&c.VersionID, &c.Key, &c.Mime, &c.Size, &c.SHA256); err != nil {
		return nil, ErrNotFound
	}
	a := s.linkActor(l, ip, agent)
	if err := s.readableOriginal(ctx, a, pn.ID, c.Key); err != nil {
		return nil, err
	}
	c.record = func(ctx context.Context) error {
		return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if err := takeLinkUse(ctx, tx, l.ID); err != nil {
				return err
			}
			return s.emit(ctx, tx, a, EventIn{Type: "link.used", NodeID: &pn.ID, Data: map[string]any{"link_id": l.ID, "action": "download"}})
		})
	}
	return c, nil
}

func (s *Service) LinkContentURL(ctx context.Context, l *PublicLink, node *uuid.UUID, disposition, ip, agent string) (string, error) {
	if c, isHost, err := s.hostLinkDownload(ctx, l, node); isHost {
		if err != nil {
			return "", err
		}
		return s.Blob.PresignGet(ctx, c.Key, c.Name, c.Mime, disposition, s.URLTTL)
	}
	if l.Mode == "upload" {
		return "", ErrForbidden
	}
	if l.Mode == "view" {
		disposition = "inline"
	}
	pn, err := s.linkTarget(ctx, l, node)
	if err != nil {
		return "", err
	}
	if pn.Kind != "file" {
		return "", errf(ErrInvalid, "folders have no content")
	}
	var key, mime string
	if err := s.DB.QueryRow(ctx, `SELECT v.object_key, v.mime FROM nodes n JOIN versions v ON v.id = n.current_version_id WHERE n.id = $1`, pn.ID).Scan(&key, &mime); err != nil {
		return "", ErrNotFound
	}
	a := s.linkActor(l, ip, agent)
	if err := s.readableOriginal(ctx, a, pn.ID, key); err != nil {
		return "", err
	}
	url, err := s.Blob.PresignGet(ctx, key, pn.Name, mime, disposition, s.URLTTL)
	if err != nil {
		return "", err
	}
	if disposition != "attachment" && s.seenRecently(ctx, l.ID, "link.used", a.Visitor, &pn.ID, 10*time.Minute) {
		// The same visitor looking at the same file again (a reopened
		// preview, a fresh signed URL): one preview, not several.
		return url, nil
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if disposition == "attachment" {
			if err := takeLinkUse(ctx, tx, l.ID); err != nil {
				return err
			}
		}
		return s.emit(ctx, tx, a, EventIn{Type: "link.used", NodeID: &pn.ID, Routine: disposition != "attachment",
			Data: map[string]any{"link_id": l.ID, "action": map[bool]string{true: "download", false: "view"}[disposition == "attachment"]}})
	})
	if err != nil {
		return "", err // refused (used up): no signed URL leaves
	}
	return url, nil
}

func (s *Service) LinkThumbnailURL(ctx context.Context, l *PublicLink, node *uuid.UUID) (string, error) {
	if l.Mode == "upload" {
		return "", ErrForbidden // an upload link shows nothing of the folder
	}
	pn, err := s.linkTarget(ctx, l, node)
	if err != nil {
		return "", err
	}
	var key string
	if err := s.DB.QueryRow(ctx, `SELECT d.object_key FROM nodes n JOIN derivatives d ON d.version_id = n.current_version_id AND d.kind = 'thumbnail' WHERE n.id = $1`, pn.ID).Scan(&key); err != nil {
		return "", ErrNotFound
	}
	return s.Blob.PresignGet(ctx, key, "thumbnail.webp", "image/webp", "inline", time.Hour)
}

// StartLinkUpload lets someone without an account send a file into the
// link's folder. Names never collide: a clash gets "name (1).ext".
func (s *Service) StartLinkUpload(ctx context.Context, l *PublicLink, in UploadIn, sess LinkSessionIn, ip, agent string) (*UploadTicket, error) {
	if l.Mode != "upload" {
		return nil, ErrForbidden
	}
	name, err := ValidateName(in.Name)
	if err != nil {
		return nil, err
	}
	// Same cap as signed-in uploads: a per-file cap doesn't bound abuse of a
	// leaked link anyway (expiry, revocation and use counts do).
	if in.Size <= 0 {
		return nil, errf(ErrInvalid, "empty files can't be sent by link")
	}
	if err := checkUploadSize(in.Size); err != nil {
		return nil, err
	}
	if len(in.Fingerprint) > 200 {
		return nil, errf(ErrInvalid, "fingerprint is too long")
	}
	parent, err := s.loadNode(ctx, s.DB, Actor{User: l.creator}, l.NodeID, false)
	if err != nil {
		return nil, err
	}
	in.Name, in.Conflict, in.BaseVersionID = name, "rename", nil
	a := s.linkActor(l, ip, agent)
	t, err := s.startUpload(ctx, a, parent, in)
	if err != nil {
		return nil, err
	}
	if s.Notifications && t.VersionID != uuid.Nil {
		// The visitor's upload session (link_sessions.go); best effort: a
		// failure here never stops the upload.
		if sid, err := s.recordLinkUploadStart(ctx, l, a, sess, t.VersionID, t.NodeID, in.Size); err != nil {
			s.Log.Error("link upload session", "err", err)
		} else {
			t.SessionID = &sid
		}
	}
	return t, nil
}

func (s *Service) CompleteLinkUpload(ctx context.Context, l *PublicLink, id uuid.UUID, parts []blobPart, ip, agent string) (*PublicNode, error) {
	if l.Mode != "upload" {
		return nil, ErrForbidden
	}
	// The use is counted when the file publishes (CompleteUpload), once: a
	// retried complete counts nothing more.
	nodeID, err := s.CompleteUpload(ctx, s.linkActor(l, ip, agent), id, parts)
	if err != nil {
		return nil, err
	}
	var pn PublicNode
	if err := s.DB.QueryRow(ctx, `SELECT id, name, kind, size, mime, updated_at, false FROM nodes WHERE id = $1`, nodeID).
		Scan(&pn.ID, &pn.Name, &pn.Kind, &pn.Size, &pn.Mime, &pn.UpdatedAt, &pn.Thumbnail); err != nil {
		return nil, err
	}
	return &pn, nil
}

// LinkUploadPartURLs, LinkUploadState and AbortLinkUpload let a link
// uploader resume, refresh and cancel their own unfinished uploads.
func (s *Service) LinkUploadPartURLs(ctx context.Context, l *PublicLink, id uuid.UUID, numbers []int32, ip, agent string) ([]UploadPart, error) {
	if l.Mode != "upload" {
		return nil, ErrForbidden
	}
	return s.UploadPartURLs(ctx, s.linkActor(l, ip, agent), id, numbers)
}

func (s *Service) LinkUploadState(ctx context.Context, l *PublicLink, id uuid.UUID, ip, agent string) (*UploadStatus, error) {
	if l.Mode != "upload" {
		return nil, ErrForbidden
	}
	st, err := s.UploadState(ctx, s.linkActor(l, ip, agent), id)
	if err != nil {
		return nil, err
	}
	st.NodeID, st.ParentID = uuid.Nil, uuid.Nil // the uploader never sees the drive's ids
	return st, nil
}

func (s *Service) AbortLinkUpload(ctx context.Context, l *PublicLink, id uuid.UUID, ip, agent string) error {
	if l.Mode != "upload" {
		return ErrForbidden
	}
	if err := s.AbortUpload(ctx, s.linkActor(l, ip, agent), id); err != nil {
		return err
	}
	s.linkUploadAborted(ctx, id)
	return nil
}


// ResolveHostShareToken maps an incoming custom subdomain/hostname (e.g.
// shanties.harrison-lisa.com) to an active share link's slug or raw token.
func (s *Service) ResolveHostShareToken(ctx context.Context, reqHost, rootDomain string) (string, bool) {
	host := strings.ToLower(strings.TrimSpace(reqHost))
	if host == "" {
		return "", false
	}
	sub := ""
	if rootDomain != "" && strings.HasSuffix(host, "."+rootDomain) {
		cand := strings.TrimSuffix(host, "."+rootDomain)
		if cand != "" && !strings.Contains(cand, ".") {
			sub = cand
		}
	}
	var (
		slug      *string
		enc       []byte
		expiresAt *time.Time
		maxUses   *int
		uses      int
	)
	checkRow := func(q string, arg string) (string, bool) {
		if arg == "" {
			return "", false
		}
		err := s.DB.QueryRow(ctx, q, arg).Scan(&slug, &enc, &expiresAt, &maxUses, &uses)
		if err != nil {
			return "", false
		}
		if expiresAt != nil && expiresAt.Before(time.Now()) {
			return "", false
		}
		if maxUses != nil && uses >= *maxUses {
			return "", false
		}
		if slug != nil && *slug != "" {
			return *slug, true
		}
		if tok := s.openToken(enc); tok != "" {
			return tok, true
		}
		return "", false
	}
	if tok, ok := checkRow(`SELECT slug, token_enc, expires_at, max_uses, uses FROM share_links WHERE lower(custom_host) = $1 AND revoked_at IS NULL LIMIT 1`, host); ok {
		return tok, true
	}
	if sub != "" {
		if tok, ok := checkRow(`SELECT slug, token_enc, expires_at, max_uses, uses FROM share_links WHERE (lower(custom_host) = $1 OR lower(slug) = $1) AND revoked_at IS NULL LIMIT 1`, sub); ok {
			return tok, true
		}
		if hl, ok := s.hostResolvePublicLink(sub); ok && hl.Slug != nil {
			return *hl.Slug, true
		}
	}
	return "", false
}

// LinkSearch searches strictly inside a public share link's folder subtree.
// It never returns any node outside the shared folder.
func (s *Service) LinkSearch(ctx context.Context, l *PublicLink, rawQuery, mode string) ([]PublicNode, error) {
	if l.Mode == "upload" {
		return nil, ErrForbidden
	}
	q := strings.TrimSpace(rawQuery)
	if q == "" {
		return []PublicNode{}, nil
	}
	if items, isHost, err := s.hostLinkSearch(ctx, l, q, mode); isHost {
		return items, err
	}
	f, err := s.linkTarget(ctx, l, nil)
	if err != nil {
		return nil, err
	}
	if f.Kind != "folder" {
		return []PublicNode{}, nil
	}
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(q), "%", ""), "_", "") + "%"
	rows, err := s.DB.Query(ctx, `WITH RECURSIVE sub AS (
			SELECT id FROM nodes WHERE id = $1 AND trashed_at IS NULL AND NOT restricted
			UNION ALL
			SELECT n.id FROM nodes n JOIN sub ON n.parent_id = sub.id
			WHERE n.trashed_at IS NULL AND NOT n.restricted
		)
		SELECT n.id, n.name, n.kind, n.size, n.mime, n.updated_at, n.current_version_id,
			EXISTS (SELECT 1 FROM derivatives d WHERE d.version_id = n.current_version_id AND d.kind = 'thumbnail')
		FROM nodes n JOIN sub ON n.id = sub.id
		WHERE n.id <> $1 AND lower(n.name) LIKE $2
			AND (n.kind = 'folder' OR n.current_version_id IS NOT NULL)
		ORDER BY (n.kind = 'folder') DESC, lower(n.name)
		LIMIT 120`, f.ID, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicNode{}
	for rows.Next() {
		var p PublicNode
		if err := rows.Scan(&p.ID, &p.Name, &p.Kind, &p.Size, &p.Mime, &p.UpdatedAt, &p.Version, &p.Thumbnail); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
