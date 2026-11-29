package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The mount client contract (docs/mount.md): a device is linked by browser approval of a short code, then reads a
// per-person manifest and fetches immutable bytes with range reads.
const (
	MountContract      = "pock-drive/1"
	linkTTL            = 10 * time.Minute
	linkPollSeconds    = 5
	manifestMaxEntries = 200000
	userCodeAlphabet   = "BCDFGHJKLMNPQRSTVWXZ" // no vowels: codes never spell words
)

var errorCodeRE = regexp.MustCompile(`^[a-z0-9_.-]{0,64}$`)

type DeviceLinkIn struct {
	Client     string `json:"client"`  // e.g. "pock-drive-windows"
	Machine    string `json:"machine"` // the computer's name, shown on the approval page
	AppVersion string `json:"app_version"`
	// Platform is the operating system: windows, macos or linux (any
	// other short lowercase name is kept as sent).
	Platform string `json:"platform"`
}

// cleanPlatform keeps a short lowercase platform name, or "".
func cleanPlatform(p string) string {
	p = strings.ToLower(clean(p, 32))
	if !platformRE.MatchString(p) {
		return ""
	}
	return p
}

var platformRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

type DeviceLinkStart struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURL string `json:"verification_url"`
	Interval        int    `json:"interval"`
	ExpiresIn       int    `json:"expires_in"`
}

type DeviceLinkInfo struct {
	UserCode   string    `json:"user_code"`
	Client     string    `json:"client"`
	Machine    string    `json:"machine"`
	AppVersion string    `json:"app_version"`
	Platform   string    `json:"platform"`
	IP         string    `json:"ip"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type DeviceLinkResult struct {
	Token    string    `json:"token"`
	DeviceID uuid.UUID `json:"device_id"`
	User     *User     `json:"user"`
}

type Device struct {
	ID              uuid.UUID  `json:"id"`
	User            *UserRef   `json:"user,omitempty"`
	Client          string     `json:"client"`
	Machine         string     `json:"machine"`
	AppVersion      string     `json:"app_version"`
	Platform        string     `json:"platform"`
	ReadOnly        bool       `json:"read_only"`
	State           string     `json:"state"`
	MountPath       string     `json:"mount_path"`
	ErrorCode       string     `json:"error_code"`
	LastHeartbeatAt *time.Time `json:"last_heartbeat_at"`
	CreatedAt       time.Time  `json:"created_at"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
}

func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > max {
		s = s[:max]
	}
	return s
}

func userCode() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	out := make([]byte, 0, 9)
	for i, x := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, userCodeAlphabet[int(x)%len(userCodeAlphabet)])
	}
	return string(out)
}

func normUserCode(c string) string {
	c = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(c), " ", ""))
	if len(c) == 8 && !strings.Contains(c, "-") {
		c = c[:4] + "-" + c[4:]
	}
	return c
}

// StartLink begins linking a device. Anyone may call it (rate limited by the
// HTTP layer); nothing is granted until a signed-in person approves the code.
func (s *Service) StartLink(ctx context.Context, in DeviceLinkIn, ip string) (*DeviceLinkStart, error) {
	in.Client, in.Machine, in.AppVersion = clean(in.Client, 64), clean(in.Machine, 128), clean(in.AppVersion, 32)
	in.Platform = cleanPlatform(in.Platform)
	if in.Client == "" || in.Machine == "" {
		return nil, errf(ErrInvalid, "client and machine are required")
	}
	device := "odl_" + randomToken(32)
	for range 5 {
		code := userCode()
		_, err := s.DB.Exec(ctx, `INSERT INTO device_links (id, device_code_hash, user_code, client, machine, app_version, ip, expires_at, platform)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, newID(), hashToken(device), code, in.Client, in.Machine, in.AppVersion, clean(ip, 64),
			time.Now().Add(linkTTL), in.Platform)
		if isUnique(err) {
			continue // user code collision; draw again
		}
		if err != nil {
			return nil, err
		}
		_, _ = s.DB.Exec(ctx, `DELETE FROM device_links WHERE expires_at < now() - interval '1 day'`)
		return &DeviceLinkStart{DeviceCode: device, UserCode: code, VerificationURL: s.PublicURL + "/link?code=" + code,
			Interval: linkPollSeconds, ExpiresIn: int(linkTTL.Seconds())}, nil
	}
	return nil, errors.New("could not allocate a link code")
}

// requireMountLinker: only a person in the browser (not a token) who may
// mount can approve or deny a device.
func requireMountLinker(a Actor) error {
	if a.User == nil || a.Scope != nil {
		return errf(ErrForbidden, "approve devices from the drive website")
	}
	if !a.User.Capabilities.Mount {
		return errf(ErrForbidden, "the drive app isn't enabled for you; ask an admin")
	}
	return nil
}

func (s *Service) Link(ctx context.Context, a Actor, code string) (*DeviceLinkInfo, error) {
	if err := requireMountLinker(a); err != nil {
		return nil, err
	}
	var l DeviceLinkInfo
	err := s.DB.QueryRow(ctx, `SELECT user_code, client, machine, app_version, platform, ip, status, created_at, expires_at
		FROM device_links WHERE user_code = $1`, normUserCode(code)).
		Scan(&l.UserCode, &l.Client, &l.Machine, &l.AppVersion, &l.Platform, &l.IP, &l.Status, &l.CreatedAt, &l.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errf(ErrNotFound, "that code isn't valid; check it against the app")
	}
	if err != nil {
		return nil, err
	}
	if l.Status == "pending" && time.Now().After(l.ExpiresAt) {
		l.Status = "expired"
	}
	return &l, nil
}

// DecideLink approves or denies a pending code as the signed-in person.
func (s *Service) DecideLink(ctx context.Context, a Actor, code string, approve, readOnly bool) (*DeviceLinkInfo, error) {
	if err := requireMountLinker(a); err != nil {
		return nil, err
	}
	status := "denied"
	if approve {
		status = "approved"
	}
	tag, err := s.DB.Exec(ctx, `UPDATE device_links SET status = $2, user_id = $3, read_only = $4
		WHERE user_code = $1 AND status = 'pending' AND expires_at > now()`, normUserCode(code), status, a.User.ID, readOnly)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errf(ErrLinkExpired, "that code has expired or was already used; start again in the app")
	}
	return s.Link(ctx, a, code)
}

// ClaimLink is the device polling with its secret device code. Once approved
// it receives its token exactly once.
func (s *Service) ClaimLink(ctx context.Context, deviceCode string) (*DeviceLinkResult, error) {
	if !strings.HasPrefix(deviceCode, "odl_") {
		return nil, ErrNotFound
	}
	var res *DeviceLinkResult
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var (
			id                      uuid.UUID
			status, client, machine string
			appVersion, ip, plat    string
			uid                     *uuid.UUID
			readOnly                bool
			expires                 time.Time
		)
		err := tx.QueryRow(ctx, `SELECT id, status, client, machine, app_version, platform, ip, user_id, read_only, expires_at
			FROM device_links WHERE device_code_hash = $1 FOR UPDATE`, hashToken(deviceCode)).
			Scan(&id, &status, &client, &machine, &appVersion, &plat, &ip, &uid, &readOnly, &expires)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		switch {
		case status == "denied":
			return errf(ErrForbidden, "the link was denied")
		case status == "claimed" || time.Now().After(expires):
			return errf(ErrLinkExpired, "this link code has expired; start again")
		case status == "pending":
			return ErrLinkPending
		}
		u, err := s.UserByID(ctx, *uid)
		if err != nil {
			return err
		}
		if u.DisabledAt != nil || !u.Capabilities.Mount {
			return errf(ErrForbidden, "the drive app isn't enabled for this person")
		}
		raw := "odt_" + randomToken(32)
		tokenID, deviceID := newID(), newID()
		if _, err := tx.Exec(ctx, `INSERT INTO api_tokens (id, user_id, name, token_hash, prefix, read_only, kind)
			VALUES ($1,$2,$3,$4,$5,$6,'mount')`, tokenID, u.ID, "Drive app on "+machine, hashToken(raw), raw[:10], readOnly); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO devices (id, user_id, token_id, client, machine, app_version, platform)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, deviceID, u.ID, tokenID, client, machine, appVersion, plat); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE device_links SET status = 'claimed', device_id = $2 WHERE id = $1`, id, deviceID); err != nil {
			return err
		}
		res = &DeviceLinkResult{Token: raw, DeviceID: deviceID, User: u}
		return s.emit(ctx, tx, Actor{User: u, Channel: "mount", IP: ip}, EventIn{Type: "device.linked", Data: map[string]any{
			"device_id": deviceID, "client": client, "machine": machine, "app_version": appVersion, "platform": plat, "read_only": readOnly}})
	})
	return res, err
}

const deviceSelect = `SELECT d.id, u.id, u.name, d.client, d.machine, d.app_version, d.platform, t.read_only, d.state, d.mount_path,
	d.error_code, d.last_heartbeat_at, d.created_at, d.revoked_at
	FROM devices d JOIN users u ON u.id = d.user_id JOIN api_tokens t ON t.id = d.token_id `

func (s *Service) queryDevices(ctx context.Context, where string, args ...any) ([]Device, error) {
	rows, err := s.DB.Query(ctx, deviceSelect+where+` ORDER BY d.last_heartbeat_at DESC NULLS LAST, d.created_at DESC LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		var u UserRef
		if err := rows.Scan(&d.ID, &u.ID, &u.Name, &d.Client, &d.Machine, &d.AppVersion, &d.Platform, &d.ReadOnly, &d.State, &d.MountPath,
			&d.ErrorCode, &d.LastHeartbeatAt, &d.CreatedAt, &d.RevokedAt); err != nil {
			return nil, err
		}
		d.User = &u
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Service) ListDevices(ctx context.Context, a Actor) ([]Device, error) {
	return s.queryDevices(ctx, `WHERE d.user_id = $1 AND d.revoked_at IS NULL`, a.User.ID)
}

// AdminDevices lists every linked device, newest heartbeat first, including
// those revoked in the last 30 days.
func (s *Service) AdminDevices(ctx context.Context, a Actor) ([]Device, error) {
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	return s.queryDevices(ctx, `WHERE d.revoked_at IS NULL OR d.revoked_at > now() - interval '30 days'`)
}

// RevokeDevice unlinks a device: its token stops working immediately. The
// owner or an admin may do it.
func (s *Service) RevokeDevice(ctx context.Context, a Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var owner, token uuid.UUID
		var machine string
		err := tx.QueryRow(ctx, `UPDATE devices SET revoked_at = now(), state = 'revoked'
			WHERE id = $1 AND revoked_at IS NULL AND (user_id = $2 OR $3) RETURNING user_id, token_id, machine`,
			id, a.User.ID, a.User.IsAdmin() && (a.Scope == nil || !a.Scope.ReadOnly)).Scan(&owner, &token, &machine)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, token); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "device.revoked", Data: map[string]any{"device_id": id, "user_id": owner, "machine": machine}})
	})
}

type HeartbeatIn struct {
	State      string `json:"state"` // mounted | syncing | paused | error | …
	MountPath  string `json:"mount_path"`
	ErrorCode  string `json:"error_code"` // allow-listed codes only, never free text
	AppVersion string `json:"app_version"`
	Platform   string `json:"platform"`
}

func (s *Service) Heartbeat(ctx context.Context, a Actor, in HeartbeatIn) error {
	if a.Scope == nil || a.Scope.Kind != "mount" {
		return errf(ErrForbidden, "only the drive app sends heartbeats")
	}
	in.ErrorCode = strings.ToLower(clean(in.ErrorCode, 64))
	if !errorCodeRE.MatchString(in.ErrorCode) {
		return errf(ErrInvalid, "error_code must be a short code like dokan_mount_failed")
	}
	tag, err := s.DB.Exec(ctx, `UPDATE devices SET state = $2, mount_path = $3, error_code = $4,
		app_version = coalesce(nullif($5, ''), app_version), platform = coalesce(nullif($6, ''), platform), last_heartbeat_at = now()
		WHERE token_id = $1 AND revoked_at IS NULL`,
		a.Scope.TokenID, clean(in.State, 32), clean(in.MountPath, 260), in.ErrorCode, clean(in.AppVersion, 32), cleanPlatform(in.Platform))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrUnauthorized
	}
	return nil
}

// ---- Manifest ----

type ManifestEntry struct {
	ID        uuid.UUID  `json:"id"`
	ParentID  *uuid.UUID `json:"parent_id"` // nil at the top of the mount
	Path      string     `json:"path"`      // "/Projects/435 Bourke/plan.pdf"
	Kind      string     `json:"kind"`
	Size      int64      `json:"size"`
	SHA256    *string    `json:"sha256"`
	VersionID *uuid.UUID `json:"version_id"`
	Version   int        `json:"version"`
	Modified  time.Time  `json:"modified"`
	Writable  bool       `json:"writable"`   // files: may save a new version
	CanUpload bool       `json:"can_upload"` // folders: may add files
	// Target is a shortcut's target as a path in this manifest; the client
	// makes it a symlink. Shortcuts whose target isn't mounted are left out.
	Target *string `json:"target,omitempty"`
	// Generated marks a generated folder (docs/transforms.md): read-only, its
	// files listed by GET /api/mount/v1/generated/{id}, never here.
	Generated bool `json:"generated,omitempty"`
	// Publication and ViaShortcut mark a folder shortcut inside a frozen
	// folder, shown as a directory of that publication: read-only, listed by
	// GET /api/mount/v1/publication/{id}, never here.
	Publication *uuid.UUID `json:"publication,omitempty"`
	ViaShortcut bool       `json:"via_shortcut,omitempty"`

	targetID *uuid.UUID
}

type Manifest struct {
	Contract string          `json:"contract"`
	ETag     string          `json:"-"`
	Entries  []ManifestEntry `json:"entries"`
}

// sharedFolder is where items shared directly with someone appear when they
// can also see the drive root.
const sharedFolder = "Shared with me"

// BuildManifest lists everything the caller can read, as a tree of paths.
// It uses only their own access: an admin's override of restricted folders is
// deliberate and web-only, so a mount never enumerates restricted areas.
func (s *Service) BuildManifest(ctx context.Context, a Actor) (*Manifest, error) {
	m := &Manifest{Contract: MountContract, Entries: []ManifestEntry{}}
	uid, staff := userArgs(a)
	seen := map[uuid.UUID]bool{}
	root, err := s.RootID(ctx)
	if err != nil {
		return nil, err
	}
	var rootRank int
	if err := s.DB.QueryRow(ctx, `SELECT drive_access_rank($1::uuid, $2, false, $3)`, uid, staff, root).Scan(&rootRank); err != nil {
		return nil, err
	}
	sharedPrefix := "/"
	if rootRank >= RankViewer {
		if err := s.walkManifest(ctx, m, seen, root, nil, "/", uid, staff, false); err != nil {
			return nil, err
		}
		sharedPrefix = "/" + sharedFolder + "/"
	}
	shared, err := s.Shared(ctx, Actor{User: a.User, Scope: a.Scope})
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	if rootRank >= RankViewer {
		for _, e := range m.Entries {
			if e.ParentID != nil && *e.ParentID == root {
				used[strings.ToLower(strings.TrimPrefix(e.Path, "/"))] = true
			}
		}
		if len(shared.Items) > 0 && used[strings.ToLower(sharedFolder)] {
			sharedPrefix = "/" + uniqueName(used, sharedFolder) + "/"
		}
		used = map[string]bool{}
	}
	for _, n := range shared.Items {
		if seen[n.ID] || n.overrideFor(RankViewer) {
			continue
		}
		path := sharedPrefix + uniqueName(used, n.Name)
		e := ManifestEntry{ID: n.ID, Path: path, Kind: n.Kind, Size: n.Size, Modified: n.UpdatedAt,
			Writable: !n.Sealed && n.Kind == "file" && n.Can.Write, CanUpload: n.Can.Upload && (n.ManagedTree == nil || n.ManagedTree.Yours)}
		if n.CurrentVersion != nil {
			e.VersionID, e.Version, e.SHA256, e.Size = &n.CurrentVersion.ID, n.CurrentVersion.Number, n.CurrentVersion.SHA256, n.CurrentVersion.Size
		}
		seen[n.ID] = true
		m.Entries = append(m.Entries, e)
		if n.Kind == "folder" {
			if err := s.walkManifest(ctx, m, seen, n.ID, &n.ID, path+"/", uid, staff, n.Sealed); err != nil {
				return nil, err
			}
		}
	}
	if len(m.Entries) <= manifestMaxEntries {
		if err := s.manifestGenerated(ctx, a, m); err != nil {
			return nil, err
		}
	}
	if len(m.Entries) > manifestMaxEntries {
		return nil, errf(ErrInvalid, "too many items to mount; ask an admin to scope the drive app to a folder")
	}
	linkShortcuts(m)
	b, _ := json.Marshal(m.Entries)
	sum := sha256.Sum256(b)
	m.ETag = `"m-` + hex.EncodeToString(sum[:12]) + `"`
	return m, nil
}

// linkShortcuts points each shortcut at its target's path, dropping those
// whose target isn't in the manifest (unreadable, trashed, or outside it).
func linkShortcuts(m *Manifest) {
	paths := map[uuid.UUID]string{}
	for _, e := range m.Entries {
		if e.Kind != "shortcut" {
			paths[e.ID] = e.Path
		}
	}
	out := m.Entries[:0]
	for _, e := range m.Entries {
		if e.Kind == "shortcut" {
			p, ok := "", false
			if e.targetID != nil {
				p, ok = paths[*e.targetID]
			}
			if !ok {
				continue
			}
			e.Target = &p
		}
		out = append(out, e)
	}
	m.Entries = out
}

// walkManifest adds a folder's readable subtree. top is the parent_id given
// to its direct children (nil when the folder itself is the mount root).
func (s *Service) walkManifest(ctx context.Context, m *Manifest, seen map[uuid.UUID]bool, folder uuid.UUID, top *uuid.UUID,
	prefix string, uid any, staff, folderSealed bool) error {
	// A managed folder (managed_tree.go) takes no new items from anyone but
	// its service: folders in it are can_upload: false, like a seal, while
	// files stay writable (new versions follow the usual rules).
	topRoot, err := treeRootOf(ctx, s.DB, folder)
	if err != nil {
		return err
	}
	topManaged := topRoot != nil && (uid == nil || topRoot.owner != uid.(uuid.UUID))
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.parent_id, n.kind, n.name, n.updated_at, n.created_by, n.target_id,
			v.id, coalesce(v.number, 0), coalesce(v.size, 0), v.sha256, n.sealed_at IS NOT NULL,
			CASE WHEN $2::uuid IS NULL THEN 0 ELSE drive_access_rank($2::uuid, $3, false, n.id) END,
			n.managed_tree_by IS NOT NULL AND n.managed_tree_by IS DISTINCT FROM $2::uuid
		FROM node_paths np JOIN nodes n ON n.id = np.descendant_id
		LEFT JOIN versions v ON v.id = n.current_version_id
		WHERE np.ancestor_id = $1 AND np.depth > 0 AND n.trashed_at IS NULL
		ORDER BY np.depth, lower(n.name)`, folder, uid, staff)
	if err != nil {
		return err
	}
	defer rows.Close()
	paths := map[uuid.UUID]string{folder: prefix}
	sealedFolders := map[uuid.UUID]bool{folder: folderSealed}
	managedFolders := map[uuid.UUID]bool{folder: topManaged}
	for rows.Next() {
		var (
			e         ManifestEntry
			parent    uuid.UUID
			name      string
			createdBy *uuid.UUID
			sealed    bool
			rank      int
			managed   bool
		)
		if err := rows.Scan(&e.ID, &parent, &e.Kind, &name, &e.Modified, &createdBy, &e.targetID, &e.VersionID, &e.Version, &e.Size, &e.SHA256, &sealed, &rank, &managed); err != nil {
			return err
		}
		managed = managed || managedFolders[parent]
		base, ok := paths[parent]
		if !ok || rank < RankViewer || seen[e.ID] {
			continue // parent excluded, or unreadable from here
		}
		if e.Kind == "file" && e.VersionID == nil {
			continue // upload still in flight
		}
		sealed = sealed || sealedFolders[parent]
		own := uid != nil && createdBy != nil && *createdBy == uid.(uuid.UUID)
		e.Path = base + name
		if parent != folder || top != nil {
			p := parent
			e.ParentID = &p
		}
		if e.Kind == "folder" {
			paths[e.ID] = e.Path + "/"
			if sealed {
				sealedFolders[e.ID] = true
			}
			if managed {
				managedFolders[e.ID] = true
			}
			e.CanUpload = !sealed && !managed && rank >= RankContributor
		} else if e.Kind == "file" {
			e.Writable = !sealed && (rank >= RankEditor || (rank == RankContributor && own))
		}
		seen[e.ID] = true
		m.Entries = append(m.Entries, e)
		if len(m.Entries) > manifestMaxEntries {
			break
		}
	}
	return rows.Err()
}

// MountContent resolves one file version for a range read, checking access on
// every request (here it is per read, not only every few seconds).
// A generated file is built on a miss, following its binding's on_miss.
func (s *Service) MountContent(ctx context.Context, a Actor, id uuid.UUID, version *uuid.UUID) (*Content, error) {
	if c, ok, err := s.mountGeneratedContent(ctx, a, id, version); ok || err != nil {
		return c, err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" || n.overrideFor(RankViewer) {
		return nil, ErrNotFound
	}
	vid := version
	if vid == nil {
		if n.CurrentVersion == nil {
			return nil, ErrNotFound
		}
		vid = &n.CurrentVersion.ID
	}
	c := &Content{Name: n.Name, VersionID: *vid}
	err = s.DB.QueryRow(ctx, `SELECT object_key, mime, size, sha256 FROM versions WHERE id = $1 AND node_id = $2 AND status = 'ready'`,
		*vid, id).Scan(&c.Key, &c.Mime, &c.Size, &c.SHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.readableOriginal(ctx, a, id, c.Key); err != nil {
		return nil, err
	}
	return c, nil
}
