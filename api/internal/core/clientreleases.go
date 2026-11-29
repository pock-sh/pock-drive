package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// Desktop client releases (migration 0083; docs/api.md "Client releases",
// docs/client-releases.md for operators).
//
// A release is a manifest signed with Ed25519 by the release pipeline. The
// drive holds public keys only (Service.ClientReleaseKeys), checks the
// signature, the manifest's shape, and every artifact's size and SHA-256
// against the bytes in storage, and then serves the manifest byte for byte
// with its signature. Clients verify the signature themselves: the drive is
// a distribution point, not a root of trust. Nothing here reads or reveals
// anything about drive contents or people.

const (
	releaseManifestMax  = 64 << 10
	releaseArtifactMax  = 2 << 30 // one presigned PUT; installers are far smaller
	releaseArtifactsMax = 16
	releaseNotesMax     = 20000
	releaseSkew         = 10 * time.Minute
	releaseObjectPrefix = "client-releases/"
)

// ReleaseChannels are the channels a manifest may name.
var ReleaseChannels = []string{"stable", "beta"}

// ReleasePlatforms are the platforms an artifact may be for.
var ReleasePlatforms = []string{"windows-x64", "windows-arm64", "macos-universal", "macos-arm64", "macos-x64", "linux-x64", "linux-arm64"}

var (
	// ErrReleaseNotNewer: the manifest isn't newer than the channel's current
	// release (by version, unless it is a rollback, and always by published_at).
	ErrReleaseNotNewer = errors.New("release_not_newer")
	// ErrArtifactMismatch: an artifact in storage isn't the size or SHA-256
	// the manifest says (or isn't there).
	ErrArtifactMismatch = errors.New("artifact_mismatch")
)

var (
	semverRE    = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)
	relFileRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	driverRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	dottedRE    = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,9}){0,3}$`)
	sha256HexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	keyIDRE     = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// ReleaseManifest is the signed document. Unknown keys are refused at
// publish, so everything served was checked here.
type ReleaseManifest struct {
	Schema       int               `json:"schema"`
	Product      string            `json:"product"`
	Channel      string            `json:"channel"`
	Version      string            `json:"version"`
	PublishedAt  string            `json:"published_at"`
	Rollback     bool              `json:"rollback"`
	MinSupported string            `json:"min_supported,omitempty"`
	Driver       *ReleaseDriver    `json:"driver,omitempty"`
	Notes        string            `json:"notes"`
	Artifacts    []ReleaseArtifact `json:"artifacts"`
}

type ReleaseDriver struct {
	Name       string `json:"name"`
	MinVersion string `json:"min_version"`
}

type ReleaseArtifact struct {
	Platform string `json:"platform"`
	Role     string `json:"role"` // installer | update
	File     string `json:"file"`
	URL      string `json:"url"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	MinOS    string `json:"min_os,omitempty"`
}

// ReleaseArtifactURL is the one URL an artifact may be served from.
func ReleaseArtifactURL(version, file string) string {
	return "/api/client/v1/artifacts/" + version + "/" + file
}

func releaseObjectKey(version, file string) string { return releaseObjectPrefix + version + "/" + file }

func relInvalid(msg string) error { return errf(ErrInvalid, msg) }

// ParseReleaseManifest decodes and checks a manifest's shape (not its
// signature, artifacts or ordering).
func ParseReleaseManifest(b []byte) (*ReleaseManifest, error) {
	if len(b) == 0 || len(b) > releaseManifestMax {
		return nil, relInvalid(fmt.Sprintf("the manifest must be 1 to %d bytes", releaseManifestMax))
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var m ReleaseManifest
	if err := dec.Decode(&m); err != nil {
		return nil, relInvalid("the manifest isn't valid: " + err.Error())
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, relInvalid("the manifest has data after its object")
	}
	// A repeated key is read differently by different parsers (Go keeps
	// the last, others the first): the app must see what was checked here.
	if dupKey(b) {
		return nil, relInvalid("the manifest repeats a key")
	}
	switch {
	case m.Schema != 1:
		return nil, relInvalid("schema must be 1")
	case m.Product != "pock-drive":
		return nil, relInvalid(`product must be "pock-drive"`)
	case !slices.Contains(ReleaseChannels, m.Channel):
		return nil, relInvalid("channel must be stable or beta")
	case !semverRE.MatchString(m.Version) || len(m.Version) > 64:
		return nil, relInvalid("version must be semver, such as 1.4.2 or 1.5.0-beta.1")
	case len(m.Notes) > releaseNotesMax:
		return nil, relInvalid(fmt.Sprintf("notes are at most %d bytes", releaseNotesMax))
	}
	at, err := time.Parse(time.RFC3339, m.PublishedAt)
	if err != nil {
		return nil, relInvalid("published_at must be an RFC 3339 time")
	}
	if at.After(time.Now().Add(releaseSkew)) {
		return nil, relInvalid("published_at is in the future")
	}
	if m.MinSupported != "" {
		if !semverRE.MatchString(m.MinSupported) {
			return nil, relInvalid("min_supported must be semver")
		}
		if compareSemver(m.MinSupported, m.Version) > 0 {
			return nil, relInvalid("min_supported can't be above version")
		}
	}
	if d := m.Driver; d != nil && (!driverRE.MatchString(d.Name) || !dottedRE.MatchString(d.MinVersion)) {
		return nil, relInvalid("driver needs a name (lowercase letters, digits, -) and a min_version like 2.0")
	}
	if len(m.Artifacts) == 0 || len(m.Artifacts) > releaseArtifactsMax {
		return nil, relInvalid(fmt.Sprintf("a release has 1 to %d artifacts", releaseArtifactsMax))
	}
	seen := map[string]bool{}
	files := map[string]bool{}
	for _, x := range m.Artifacts {
		switch {
		case !slices.Contains(ReleasePlatforms, x.Platform):
			return nil, relInvalid("unknown platform " + strconv.Quote(x.Platform))
		case x.Role != "installer" && x.Role != "update":
			return nil, relInvalid("role must be installer or update")
		case seen[x.Platform+"/"+x.Role]:
			return nil, relInvalid("one " + x.Role + " per platform")
		case !relFileRE.MatchString(x.File) || strings.Contains(x.File, ".."):
			return nil, relInvalid("file must be a plain file name")
		case files[x.File]:
			return nil, relInvalid("each artifact needs its own file")
		case x.URL != ReleaseArtifactURL(m.Version, x.File):
			return nil, relInvalid("url must be " + ReleaseArtifactURL(m.Version, x.File))
		case x.Size <= 0 || x.Size > releaseArtifactMax:
			return nil, relInvalid("artifact size is out of range")
		case !sha256HexRE.MatchString(x.SHA256):
			return nil, relInvalid("sha256 must be 64 lowercase hex digits")
		case x.MinOS != "" && !dottedRE.MatchString(x.MinOS):
			return nil, relInvalid("min_os must be a dotted version like 10.0.19045")
		}
		seen[x.Platform+"/"+x.Role], files[x.File] = true, true
	}
	return &m, nil
}

// dupKey reports whether any JSON object in b (already known to be valid)
// has the same key twice.
func dupKey(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	type frame struct {
		obj     bool
		keys    map[string]bool
		wantKey bool
	}
	var stack []*frame
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				if top != nil && top.obj {
					top.wantKey = true // this value ends; a key comes next
				}
				stack = append(stack, &frame{obj: t == '{', keys: map[string]bool{}, wantKey: t == '{'})
			case '}', ']':
				stack = stack[:len(stack)-1]
			}
		default:
			if top != nil && top.obj {
				if top.wantKey {
					k := t.(string)
					if top.keys[k] {
						return true
					}
					top.keys[k], top.wantKey = true, false
				} else {
					top.wantKey = true
				}
			}
		}
	}
}

// compareSemver orders two valid semver strings (build metadata isn't
// accepted, so precedence is total).
func compareSemver(a, b string) int {
	ma, mb := semverRE.FindStringSubmatch(a), semverRE.FindStringSubmatch(b)
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return cmpInt(x, y)
		}
	}
	pa, pb := ma[4], mb[4]
	switch {
	case pa == pb:
		return 0
	case pa == "":
		return 1 // a release outranks its pre-releases
	case pb == "":
		return -1
	}
	xa, xb := strings.Split(pa, "."), strings.Split(pb, ".")
	for i := 0; i < len(xa) && i < len(xb); i++ {
		na, ea := strconv.Atoi(xa[i])
		nb, eb := strconv.Atoi(xb[i])
		switch {
		case ea == nil && eb == nil:
			if na != nb {
				return cmpInt(na, nb)
			}
		case ea == nil:
			return -1 // numeric identifiers sort before alphanumeric ones
		case eb == nil:
			return 1
		default:
			if c := strings.Compare(xa[i], xb[i]); c != 0 {
				return c
			}
		}
	}
	return cmpInt(len(xa), len(xb))
}

func cmpInt(x, y int) int {
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	}
	return 0
}

// canPublishReleases: an admin, or a service an admin gave
// publish_client_releases; never through a device, a link or a token kept
// to one folder.
func canPublishReleases(a Actor) bool {
	if a.User == nil || a.LinkID != nil || a.User.DisabledAt != nil {
		return false
	}
	if a.Scope != nil && (a.Scope.Kind == "mount" || a.Scope.Root != nil) {
		return false
	}
	return a.User.IsAdmin() || (a.User.IsService() && a.User.Capabilities.PublishClientReleases)
}

// ReleaseArtifactIn asks to upload one artifact before publishing.
type ReleaseArtifactIn struct {
	Version string `json:"version"`
	File    string `json:"file"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"` // optional here; checked against the bytes at publish
}

type ReleaseArtifactUpload struct {
	URL       string            `json:"url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt time.Time         `json:"expires_at"`
}

// StartReleaseArtifact hands out a presigned PUT for an artifact. One that
// a published release names can't be replaced; one that was uploaded but
// never published is cleared for the new upload.
func (s *Service) StartReleaseArtifact(ctx context.Context, a Actor, in ReleaseArtifactIn) (*ReleaseArtifactUpload, error) {
	if !canPublishReleases(a) {
		return nil, ErrForbidden
	}
	switch {
	case !semverRE.MatchString(in.Version) || len(in.Version) > 64:
		return nil, relInvalid("version must be semver")
	case !relFileRE.MatchString(in.File) || strings.Contains(in.File, ".."):
		return nil, relInvalid("file must be a plain file name")
	case in.Size <= 0 || in.Size > releaseArtifactMax:
		return nil, relInvalid("size is out of range")
	case in.SHA256 != "" && !sha256HexRE.MatchString(in.SHA256):
		return nil, relInvalid("sha256 must be 64 lowercase hex digits")
	}
	var published bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT FROM client_release_artifacts WHERE version = $1 AND file = $2)`,
		in.Version, in.File).Scan(&published); err != nil {
		return nil, err
	}
	if published {
		return nil, errf(ErrConflict, "a published release has that file; publish a new version instead")
	}
	key := releaseObjectKey(in.Version, in.File)
	if err := s.Blob.Delete(ctx, key); err != nil && !errors.Is(err, blob.ErrNotFound) {
		return nil, err
	}
	const ttl = time.Hour
	u, err := s.Blob.PresignPut(ctx, key, "application/octet-stream", in.Size, ttl)
	if err != nil {
		return nil, err
	}
	return &ReleaseArtifactUpload{URL: u, Method: "PUT", ExpiresAt: time.Now().Add(ttl).UTC(),
		Headers: map[string]string{"Content-Type": "application/octet-stream", "If-None-Match": "*"}}, nil
}

// ReleasePublishIn is a signed manifest as the release pipeline sends it.
type ReleasePublishIn struct {
	Manifest  string           `json:"manifest"` // base64 of the exact signed bytes
	Signature ReleaseSignature `json:"signature"`
}

type ReleaseSignature struct {
	Alg   string `json:"alg"`
	KeyID string `json:"key_id"`
	Sig   string `json:"sig"` // base64, 64 bytes
}

// ClientRelease is a published release as the admin page lists it.
type ClientRelease struct {
	ID           uuid.UUID               `json:"id"`
	Channel      string                  `json:"channel"`
	Version      string                  `json:"version"`
	PublishedAt  time.Time               `json:"published_at"`
	Rollback     bool                    `json:"rollback"`
	MinSupported string                  `json:"min_supported,omitempty"`
	KeyID        string                  `json:"key_id"`
	Current      bool                    `json:"current"`
	CreatedBy    *UserRef                `json:"created_by"`
	CreatedAt    time.Time               `json:"created_at"`
	Artifacts    []ClientReleaseArtifact `json:"artifacts"`
}

type ClientReleaseArtifact struct {
	Platform string `json:"platform"`
	Role     string `json:"role"`
	File     string `json:"file"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

// PublishClientRelease checks a signed manifest and its artifacts and makes
// it its channel's current release.
func (s *Service) PublishClientRelease(ctx context.Context, a Actor, in ReleasePublishIn) (*ClientRelease, error) {
	if !canPublishReleases(a) {
		return nil, ErrForbidden
	}
	if len(s.ClientReleaseKeys) == 0 {
		return nil, errf(ErrNotConfigured, "no client release keys are configured (DRIVE_CLIENT_RELEASE_KEYS)")
	}
	raw, err := base64.StdEncoding.DecodeString(in.Manifest)
	if err != nil {
		return nil, relInvalid("manifest must be base64")
	}
	if in.Signature.Alg != "" && in.Signature.Alg != "ed25519" {
		return nil, relInvalid("signature alg must be ed25519")
	}
	pub, ok := s.ClientReleaseKeys[in.Signature.KeyID]
	if !ok {
		return nil, relInvalid("signature key_id isn't one of this drive's release keys")
	}
	sig, err := base64.StdEncoding.DecodeString(in.Signature.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, raw, sig) {
		return nil, &Error{Code: ErrInvalid, Msg: "the signature doesn't verify for that key", Extra: map[string]any{"field": "signature"}}
	}
	m, err := ParseReleaseManifest(raw)
	if err != nil {
		return nil, err
	}
	at, _ := time.Parse(time.RFC3339, m.PublishedAt)
	// Every artifact's bytes, hashed here: the manifest is only published
	// when storage holds exactly what it promises.
	for _, x := range m.Artifacts {
		got, ok, err := s.objectSHA256(ctx, releaseObjectKey(m.Version, x.File), x.Size)
		if err != nil {
			return nil, err
		}
		if !ok || got != x.SHA256 {
			return nil, &Error{Code: ErrArtifactMismatch, Msg: fmt.Sprintf("%s isn't uploaded with that size and sha256", x.File),
				Extra: map[string]any{"file": x.File, "platform": x.Platform, "role": x.Role}}
		}
	}
	id := newID()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('client_release:' || $1))`, m.Channel); err != nil {
			return err
		}
		var curVersion string
		var curAt time.Time
		err := tx.QueryRow(ctx, `SELECT r.version, r.published_at FROM client_release_channels c
			JOIN client_releases r ON r.id = c.release_id WHERE c.channel = $1`, m.Channel).Scan(&curVersion, &curAt)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		case !at.After(curAt):
			return errf(ErrReleaseNotNewer, "published_at must be after the current release's ("+curAt.UTC().Format(time.RFC3339)+")")
		case !m.Rollback && compareSemver(m.Version, curVersion) <= 0:
			return errf(ErrReleaseNotNewer, "version must be above the current "+curVersion+" (or the manifest must say rollback: true)")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO client_releases (id, channel, version, manifest, key_id, signature, published_at, rollback, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, m.Channel, m.Version, raw, in.Signature.KeyID, sig, at, m.Rollback, a.User.ID); err != nil {
			return err
		}
		for _, x := range m.Artifacts {
			if _, err := tx.Exec(ctx, `INSERT INTO client_release_artifacts (release_id, platform, role, version, file, object_key, size, sha256)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, x.Platform, x.Role, m.Version, x.File, releaseObjectKey(m.Version, x.File), x.Size, x.SHA256); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO client_release_channels (channel, release_id, updated_by) VALUES ($1,$2,$3)
			ON CONFLICT (channel) DO UPDATE SET release_id = excluded.release_id, updated_by = excluded.updated_by, updated_at = now()`,
			m.Channel, id, a.User.ID); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "client_release.published", Data: map[string]any{
			"release_id": id, "channel": m.Channel, "version": m.Version, "rollback": m.Rollback, "key_id": in.Signature.KeyID}})
	})
	if err != nil {
		return nil, err
	}
	rs, err := s.listReleases(ctx, `WHERE r.id = $1`, id)
	if err != nil || len(rs) == 0 {
		return nil, cmpErr(err)
	}
	return &rs[0], nil
}

func cmpErr(err error) error {
	if err == nil {
		return ErrNotFound
	}
	return err
}

// SetReleaseChannel points a channel at one of its earlier releases (an
// emergency stop). Clients already on a newer version keep it, since what
// they now get is older; a true downgrade is a new rollback manifest.
func (s *Service) SetReleaseChannel(ctx context.Context, a Actor, channel string, releaseID uuid.UUID) error {
	if !canPublishReleases(a) {
		return ErrForbidden
	}
	if !slices.Contains(ReleaseChannels, channel) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('client_release:' || $1))`, channel); err != nil {
			return err
		}
		var version string
		if err := tx.QueryRow(ctx, `SELECT version FROM client_releases WHERE id = $1 AND channel = $2`, releaseID, channel).Scan(&version); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errf(ErrNotFound, "no release with that id on this channel")
			}
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO client_release_channels (channel, release_id, updated_by) VALUES ($1,$2,$3)
			ON CONFLICT (channel) DO UPDATE SET release_id = excluded.release_id, updated_by = excluded.updated_by, updated_at = now()`,
			channel, releaseID, a.User.ID); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "client_release.current_set", Data: map[string]any{
			"release_id": releaseID, "channel": channel, "version": version}})
	})
}

// ClientReleases lists every channel's releases, newest first (at most 200).
func (s *Service) ClientReleases(ctx context.Context, a Actor) ([]ClientRelease, error) {
	if !canPublishReleases(a) {
		return nil, ErrForbidden
	}
	return s.listReleases(ctx, ``)
}

func (s *Service) listReleases(ctx context.Context, where string, args ...any) ([]ClientRelease, error) {
	rows, err := s.DB.Query(ctx, `SELECT r.id, r.channel, r.version, r.published_at, r.rollback, r.key_id, r.manifest,
		c.release_id IS NOT NULL, u.id, u.name, r.created_at,
		coalesce((SELECT json_agg(json_build_object('platform', x.platform, 'role', x.role, 'file', x.file, 'size', x.size, 'sha256', x.sha256)
			ORDER BY x.platform, x.role) FROM client_release_artifacts x WHERE x.release_id = r.id), '[]')
		FROM client_releases r LEFT JOIN client_release_channels c ON c.release_id = r.id
		LEFT JOIN users u ON u.id = r.created_by `+where+` ORDER BY r.created_at DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ClientRelease{}
	for rows.Next() {
		var r ClientRelease
		var manifest, arts []byte
		var uid *uuid.UUID
		var uname *string
		if err := rows.Scan(&r.ID, &r.Channel, &r.Version, &r.PublishedAt, &r.Rollback, &r.KeyID, &manifest,
			&r.Current, &uid, &uname, &r.CreatedAt, &arts); err != nil {
			return nil, err
		}
		if uid != nil {
			r.CreatedBy = &UserRef{ID: *uid, Name: deref(uname)}
		}
		var m ReleaseManifest
		if json.Unmarshal(manifest, &m) == nil {
			r.MinSupported = m.MinSupported
		}
		if err := json.Unmarshal(arts, &r.Artifacts); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PublicRelease is a channel's current release as clients fetch it.
type PublicRelease struct {
	ID        uuid.UUID
	Channel   string
	Manifest  []byte
	KeyID     string
	Signature []byte
}

// CurrentRelease is a channel's current signed manifest (public).
func (s *Service) CurrentRelease(ctx context.Context, channel string) (*PublicRelease, error) {
	if !slices.Contains(ReleaseChannels, channel) {
		return nil, ErrNotFound
	}
	r := PublicRelease{Channel: channel}
	err := s.DB.QueryRow(ctx, `SELECT r.id, r.manifest, r.key_id, r.signature FROM client_release_channels c
		JOIN client_releases r ON r.id = c.release_id WHERE c.channel = $1`, channel).Scan(&r.ID, &r.Manifest, &r.KeyID, &r.Signature)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ReleaseArtifactLink is a short-lived download URL for an artifact of any
// published release (public; rollbacks need older ones).
func (s *Service) ReleaseArtifactLink(ctx context.Context, version, file string) (string, error) {
	if !semverRE.MatchString(version) || !relFileRE.MatchString(file) {
		return "", ErrNotFound
	}
	var key string
	err := s.DB.QueryRow(ctx, `SELECT object_key FROM client_release_artifacts WHERE version = $1 AND file = $2 LIMIT 1`, version, file).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return s.Blob.PresignGet(ctx, key, file, "application/octet-stream", "attachment", 5*time.Minute)
}

// StableInstaller is the artifact URL of the current stable installer for a
// platform (public).
func (s *Service) StableInstaller(ctx context.Context, platform string) (string, error) {
	if !slices.Contains(ReleasePlatforms, platform) {
		return "", ErrNotFound
	}
	var version, file string
	err := s.DB.QueryRow(ctx, `SELECT x.version, x.file FROM client_release_channels c
		JOIN client_release_artifacts x ON x.release_id = c.release_id
		WHERE c.channel = 'stable' AND x.platform = $1 AND x.role = 'installer'`, platform).Scan(&version, &file)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errf(ErrNotFound, "no stable installer for that platform")
	}
	if err != nil {
		return "", err
	}
	return ReleaseArtifactURL(version, file), nil
}

// ParseReleaseKeys reads DRIVE_CLIENT_RELEASE_KEYS: "id:base64-public-key"
// pairs separated by commas or spaces.
func ParseReleaseKeys(v string) (map[string]ed25519.PublicKey, error) {
	out := map[string]ed25519.PublicKey{}
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		id, b64, ok := strings.Cut(f, ":")
		if !ok || !keyIDRE.MatchString(id) {
			return nil, fmt.Errorf("client release key %q: want id:base64", f)
		}
		k, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(k) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("client release key %q: not a base64 Ed25519 public key", id)
		}
		out[id] = ed25519.PublicKey(k)
	}
	return out, nil
}
