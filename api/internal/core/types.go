// Package core is the drive's domain: the node tree, access, versions,
// uploads, links, events and search. HTTP and MCP are thin layers over it.
package core

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound      = errors.New("not_found")
	ErrForbidden     = errors.New("forbidden")
	ErrConflict      = errors.New("name_conflict")
	ErrInvalid       = errors.New("invalid")
	ErrArchived      = errors.New("archived")
	ErrLinkPassword  = errors.New("link_password_required")
	ErrLinkExpired   = errors.New("link_expired")
	ErrUnauthorized  = errors.New("unauthenticated")
	ErrEmbedderDown  = errors.New("embedder_unavailable")
	ErrRateLimited   = errors.New("rate_limited")
	ErrNotConfigured = errors.New("not_configured")
	ErrAccessDown    = errors.New("access_unavailable")
	ErrLinkPending   = errors.New("authorization_pending")
	ErrStale         = errors.New("version_conflict")
	ErrIncomplete    = errors.New("upload_incomplete")
	ErrGone          = errors.New("upload_expired")
	ErrHeld          = errors.New("legal_hold")
	ErrRetained      = errors.New("retention_period")
	ErrQuota         = errors.New("quota_exceeded")
	ErrPaused        = errors.New("writes_paused")
	ErrManaged       = errors.New("managed")
	// ErrManagedTree is a managed folder's refusal (managed_tree.go). It is
	// ErrManaged to the JSON API (the same 423 "managed"); WebDAV answers it
	// with 403, which Explorer and Finder show as a permission error.
	ErrManagedTree = fmt.Errorf("%w (folder)", ErrManaged)
	// ErrSealed: refused because the item is in (or holds) a sealed folder.
	// It is an ErrForbidden too (403); the body names the sealed folder
	// (sealed_folder) only to a caller who can read it.
	ErrSealed error = &subCode{"sealed", ErrForbidden}
	// ErrName: a name that can't live in a path (ValidateName). An
	// ErrInvalid too (422).
	ErrName error = &subCode{"invalid_name", ErrInvalid}
	// ErrProcessingNotAllowed: an upload asked for processing: "deferred"
	// without the defer_processing capability (deferred.go). An
	// ErrForbidden too (403).
	ErrProcessingNotAllowed error = &subCode{"processing_not_allowed", ErrForbidden}
	// ErrModifiedAt: a client modified time out of range or too precise
	// (modtime.go). The body carries field: "modified_at".
	ErrModifiedAt = errors.New("invalid_modified_at")
	// ErrSimilarTag: a strict tagging request would create a tag that looks
	// like one already in use (tags.go); the hints come with it.
	ErrSimilarTag = errors.New("similar_tag_exists")
	// ErrBusy: a bounded read (bounded.go) ran out of time; the caller can
	// narrow the request or try again.
	ErrBusy = errors.New("query_timeout")
	// Databases (databases.go).
	ErrNotDatabase      = errors.New("not_a_database")
	ErrDatabaseTooLarge = errors.New("database_too_large")
	ErrSQL              = errors.New("sql_error")
	ErrStatementTimeout = errors.New("statement_timeout")
	ErrStatementMemory  = errors.New("statement_memory")
	ErrResultTooLarge   = errors.New("result_too_large")
	ErrOperationReused  = errors.New("operation_id_reused")
)

// Error carries a sentinel code plus a human message.
type Error struct {
	Code error
	Msg  string
	// Extra goes into the error body beside error and message (say the
	// managed_by of a managed file).
	Extra map[string]any
	// node is the item a seal refusal is about (SealedFolder).
	node uuid.UUID
}

func (e *Error) Error() string { return e.Msg }

// subCode is an error code that is also a more general one: errors.Is
// matches both, and the API reports the specific one.
type subCode struct {
	code   string
	parent error
}

func (c *subCode) Error() string { return c.code }
func (c *subCode) Unwrap() error { return c.parent }
func (e *Error) Unwrap() error   { return e.Code }

func errf(code error, msg string) error { return &Error{Code: code, Msg: msg} }

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

// Roles, lowest to highest. Rank 0 means no access.
const (
	RankNone        = 0
	RankViewer      = 1
	RankContributor = 2
	RankEditor      = 3
	RankManager     = 4
)

var roleRank = map[string]int{"viewer": RankViewer, "contributor": RankContributor, "editor": RankEditor, "manager": RankManager}
var rankRole = map[int]string{RankViewer: "viewer", RankContributor: "contributor", RankEditor: "editor", RankManager: "manager"}

func RoleRank(r string) int   { return roleRank[r] }
func RankRole(n int) string   { return rankRole[n] }
func ValidRole(r string) bool { _, ok := roleRank[r]; return ok }

type Capabilities struct {
	PublicLinks bool `json:"public_links"`
	UploadLinks bool `json:"upload_links"`
	APIAccess   bool `json:"api_access"`
	Webhooks    bool `json:"webhooks"`
	Mount       bool `json:"mount"`
	// ManageTransforms lets a member or service save transforms and
	// bindings; admins always may. Off unless an admin turns it on.
	ManageTransforms bool `json:"manage_transforms"`
	// AccessCheck is a stored switch reserved for services (no endpoint in
	// this version uses it). Services only, off unless an admin turns it
	// on; never set on a person.
	AccessCheck bool `json:"access_check"`
	// ManageDatabases gives a service the database-manage right (register
	// statements, migrate, settings, direct row edits) on database files it
	// can write (docs/databases.md). Services only, off unless an admin
	// turns it on; people get that right from the manager role instead.
	ManageDatabases bool `json:"manage_databases"`
	// ManagedFolders lets a service claim a folder's structure
	// (managed_tree.go): below it, only the service adds, renames, moves or
	// removes items. Services only, off unless an admin turns it on.
	ManagedFolders bool `json:"managed_folders"`
	// PublishClientReleases lets a service (the release pipeline) upload
	// and publish desktop client releases (clientreleases.go). Services
	// only, off unless an admin turns it on; admins always may.
	PublishClientReleases bool `json:"publish_client_releases"`
	// DeferProcessing lets a person or service upload with processing:
	// "deferred" (deferred.go): the file is stored and listed at once, its
	// background processing waits behind everything else. Off unless an
	// admin turns it on.
	DeferProcessing bool `json:"defer_processing"`
}

// DefaultCapabilities follow the base role; admins may override per person.
func DefaultCapabilities(baseRole string) Capabilities {
	if baseRole == "guest" {
		return Capabilities{}
	}
	return Capabilities{PublicLinks: true, UploadLinks: true, APIAccess: true, Webhooks: true, Mount: true}
}

type User struct {
	ID           uuid.UUID    `json:"id"`
	Subject      string       `json:"-"`
	Username     string       `json:"username,omitempty"`
	Email        string       `json:"email"`
	Name         string       `json:"name"`
	IsStaff      bool         `json:"is_staff"`
	BaseRole     string       `json:"base_role"`
	Capabilities Capabilities `json:"capabilities"`
	LastSeenAt   *time.Time   `json:"last_seen_at"`
	DisabledAt   *time.Time   `json:"disabled_at,omitempty"`
	// WritesPausedAt is set while an admin (or the mass-delete guard) has
	// paused the person's changes: they can read, nothing else.
	WritesPausedAt *time.Time `json:"writes_paused_at,omitempty"`
	// Kind is "person" or "service": a service account (the render farm, a
	// bot) signs in only with tokens drive admins make for it, isn't staff,
	// and isn't subject to central access control.
	Kind        string `json:"kind"`
	Description string `json:"description,omitempty"`
	// GuardExempt: a service trusted to change many files at once.
	GuardExempt bool `json:"guard_exempt,omitempty"`
}

func (u *User) IsAdmin() bool { return u != nil && u.BaseRole == "admin" }

// IsService is a service account rather than a person.
func (u *User) IsService() bool { return u != nil && u.Kind == "service" }
func (u *User) IsGuest() bool   { return u != nil && u.BaseRole == "guest" }

type UserRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type FolderRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// sealVia is the sealing folder above a node with the caller's grant rank on it.
type sealVia struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Rank int       `json:"rank"`
}

type VersionInfo struct {
	ID        uuid.UUID `json:"id"`
	Number    int       `json:"number"`
	Size      int64     `json:"size"`
	Mime      string    `json:"mime"`
	SHA256    *string   `json:"sha256"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy *UserRef  `json:"created_by,omitempty"`
	// ModifiedAt is the client's own date for this version (modtime.go).
	ModifiedAt *ClientTime `json:"modified_at"`
	// ChecksumState is the fate of a SHA-256 the client sent at complete
	// (checksum.go): verified, claimed (not yet checked) or mismatch; null
	// when none was sent. sha256 above is only ever the server's own.
	ChecksumState *string `json:"checksum_state"`
	// Processing is "deferred" for a version uploaded with processing:
	// "deferred" (deferred.go); absent for normal processing.
	Processing *string `json:"processing,omitempty"`
	// Archive is the storage tier of this version's object (archive.go);
	// absent on Standard and when the archive mode is off.
	Archive *ArchiveInfo `json:"archive,omitempty"`
}

type Can struct {
	Read   bool `json:"read"`
	Upload bool `json:"upload"`
	Write  bool `json:"write"`
	Delete bool `json:"delete"`
	Share  bool `json:"share"`
	Manage bool `json:"manage"`
}

type Node struct {
	Frozen   bool       `json:"frozen,omitempty"`
	FrozenAt *time.Time `json:"frozen_at,omitempty"`
	// SealedAt and SealedBy are set on a folder sealed itself. SealedVia is
	// the nearest folder above that carries a seal, when the caller can
	// open it (also on a folder with a seal of its own).
	SealedAt  *time.Time `json:"sealed_at,omitempty"`
	SealedBy  *UserRef   `json:"sealed_by,omitempty"`
	SealedVia *FolderRef `json:"sealed_via,omitempty"`
	sealedVia *sealVia
	// Publication is the frozen folder this node was requested in
	// (?publication=), so a client keeps passing it while browsing.
	Publication *Publication `json:"publication,omitempty"`
	// PublicationState says why a node asked for with ?publication= shows
	// live results: "building" or "gone".
	PublicationState string `json:"publication_state,omitempty"`
	freezeID         *uuid.UUID
	Sealed           bool       `json:"sealed,omitempty"`
	Generated        *Generated `json:"generated,omitempty"`
	ID               uuid.UUID  `json:"id"`
	ParentID         *uuid.UUID `json:"parent_id"`
	Kind             string     `json:"kind"`
	Name             string     `json:"name"`
	Size             int64      `json:"size"`
	Mime             string     `json:"mime"`
	Restricted       bool       `json:"restricted"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	// ModifiedAt is the client-supplied modified time (modtime.go): a
	// file's current version's, a folder's own; null when none was given.
	ModifiedAt     *ClientTime  `json:"modified_at"`
	CreatedBy      *UserRef     `json:"created_by"`
	CurrentVersion *VersionInfo `json:"current_version"`
	Role           string       `json:"role"`
	Can            Can          `json:"can"`
	URI            string       `json:"uri"`
	Thumbnail      bool         `json:"thumbnail"`
	Indexed        string       `json:"indexed"`
	// IndexState is how far search has got with a file's current version
	// (files only; see indexing.go). IndexPassages is set by Get on indexed
	// files: how many passages of text it holds.
	IndexState    string     `json:"index_state,omitempty"`
	IndexPassages *int       `json:"index_passages,omitempty"`
	TrashedAt     *time.Time `json:"trashed_at"`
	// Preview is set on folders in children listings: up to 4 thumbnails of
	// files directly inside.
	Preview *[]PreviewRef `json:"preview,omitempty"`
	// CoverID is a folder's custom cover image (GET …/cover), or null.
	CoverID *uuid.UUID `json:"cover_id"`
	// AutoThumbnail: a folder lets a thumbnail.png inside stand in for its
	// cover and for its files' missing previews (folders only; default on).
	AutoThumbnail *bool `json:"auto_thumbnail,omitempty"`
	// ThumbnailFrom is the thumbnail.png standing in: for a folder with no
	// custom cover, its cover; for a file with no preview of its own, its
	// thumbnail. Absent when there is none or the caller can't read it.
	ThumbnailFrom *PreviewRef `json:"thumbnail_from,omitempty"`
	// Target is what a shortcut points at, as the caller sees it. It is
	// absent when the shortcut is broken: the target was deleted, is in the
	// trash, or the caller can't read it (which they aren't told apart).
	Target *Node `json:"target,omitempty"`
	// Geo is where a file or folder is (locations.go): the hand-set one,
	// else what the current version says. Never on public links.
	Geo *Geo `json:"geo,omitempty"`
	// Managed is set while an integration manages the file (managed.go):
	// only it may replace, rename, move or trash the file. Never on public
	// links.
	Managed *ManagedBy `json:"managed,omitempty"`
	// ManagedTree is set on a managed folder and everything inside it
	// (managed_tree.go): only its service changes the structure there.
	// Never on public links.
	ManagedTree *ManagedTree `json:"managed_tree,omitempty"`
	// Tags are the node's effective tags, own first (tags.go): set by Get
	// and listings, at most 100. Never on public links.
	Tags []Tag `json:"tags,omitempty"`
	// Archive is the storage tier of the current version (archive.go); absent
	// on Standard, on folders and when the archive mode is off.
	Archive *ArchiveInfo `json:"archive,omitempty"`

	targetID     *uuid.UUID
	rank         int
	rawRank      int
	inRestricted bool
	isAdmin      bool
	createdByID  *uuid.UUID
	// managedUser/managedToken are the lock behind Managed, for Yours.
	managedUser  *uuid.UUID
	managedToken *uuid.UUID
}


type PreviewRef struct {
	ID        uuid.UUID `json:"id"`
	VersionID uuid.UUID `json:"version_id"`
}

type PathSegment struct {
	ID   *uuid.UUID `json:"id"`
	Name string     `json:"name"`
}

type Grant struct {
	ID            uuid.UUID    `json:"id"`
	NodeID        uuid.UUID    `json:"node_id"`
	PrincipalType string       `json:"principal_type"`
	Role          string       `json:"role"`
	Principal     *Principal   `json:"principal"`
	CreatedBy     *UserRef     `json:"created_by"`
	CreatedAt     time.Time    `json:"created_at"`
	ExpiresAt     *time.Time   `json:"expires_at"`
	ReviewedAt    *time.Time   `json:"reviewed_at,omitempty"`
	From          *PathSegment `json:"from,omitempty"`
}

type Principal struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email,omitempty"`
	Kind  string    `json:"kind,omitempty"` // "service" for a service account
	// Script: set when the account is a script's identity, so it is shown
	// as that script, not as a person or an ordinary service.
	Script *PrincipalScript `json:"script,omitempty"`
}

// PrincipalScript names the script behind an identity and, for managers
// of the item, what an admin approved it to do.
type PrincipalScript struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"` // source/path
	Rights []string  `json:"rights,omitempty"`
}

type Link struct {
	ID          uuid.UUID  `json:"id"`
	NodeID      uuid.UUID  `json:"node_id"`
	Mode        string     `json:"mode"`
	URL         string     `json:"url,omitempty"`
	HasPassword bool       `json:"has_password"`
	ExpiresAt   *time.Time `json:"expires_at"`
	MaxUses     *int       `json:"max_uses"`
	Uses        int        `json:"uses"`
	CreatedBy   *UserRef   `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at"`
	// Slug is the readable address (URL is then /s/<slug>); TokenURL is the
	// random-token address, which keeps working too.
	Slug     *string `json:"slug"`
	TokenURL string  `json:"token_url,omitempty"`
	// Message is the formatted text shown at the top of the link's page.
	Message *string `json:"message"`
	// Label says who the link is for; NotifyMe is whether the caller hears
	// about its uploads (upload links, notifications on; else absent).
	Label    *string `json:"label"`
	NotifyMe *bool   `json:"notify_me,omitempty"`
	CustomHost *string `json:"custom_host,omitempty"`
	CustomURL  string  `json:"custom_url,omitempty"`
	ThemeJSON  *string `json:"theme_json,omitempty"`
	HostRel    *string `json:"host_rel,omitempty"`
	NodeName   string  `json:"node_name"`
	NodeKind   string  `json:"node_kind"`
	NodePath   string  `json:"node_path"`
}

type Event struct {
	ID       uuid.UUID      `json:"id"`
	Seq      int64          `json:"seq"`
	Type     string         `json:"type"`
	Routine  bool           `json:"routine"`
	Actor    EventActor     `json:"actor"`
	Channel  string         `json:"channel"`
	NodeID   *uuid.UUID     `json:"node_id"`
	NodeName *string        `json:"node_name"`
	Data     map[string]any `json:"data"`
	Client   map[string]any `json:"client"`
	At       time.Time      `json:"at"`
	// origin: the API token whose write this was (none for sessions, links
	// and the system). Never serialized: GET /api/v1/stream adds it only to
	// the copy it sends that same token (httpapi/stream.go).
	origin *uuid.UUID
}

// originKey holds the writing token's id in an event's stored client.
const originKey = "token"

// Origin is the API token whose write this event records, or nil.
func (e *Event) Origin() *uuid.UUID { return e.origin }

// takeOrigin moves the writing token out of the event's client, so no read
// of an event (activity, the admin log, webhooks) carries it.
func (e *Event) takeOrigin() {
	v, ok := e.Client[originKey]
	if !ok {
		return
	}
	delete(e.Client, originKey)
	if s, _ := v.(string); s != "" {
		if id, err := uuid.Parse(s); err == nil {
			e.origin = &id
		}
	}
}

type EventActor struct {
	Kind string     `json:"kind"`
	ID   *uuid.UUID `json:"id"`
	Name *string    `json:"name"`
}

type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}
