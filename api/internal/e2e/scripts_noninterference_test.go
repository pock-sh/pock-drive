package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Non-interference (fifth review): what anyone other than the person who
// ran an action (and admins) can observe must not depend on what that
// person can see (docs/scripts.md, "The rule", R1-R4).
//
// The harness runs each action of a probing script twice, as the same
// person in two worlds that differ only in whether they can read Team (a
// restricted folder inside the bound folder): world "sees" and world
// "blind". Every action is read-only and turns "can the clicker see Team"
// into something else: success or failure, each failure code, time, host
// calls, a database read, a result's size, log lines, coroutines. After
// each run it snapshots everything each observer can read (niRoutes,
// webhook bodies, the live stream, the observer's own run started while
// the clicker's runs) and resets the drive to the mark; the two
// snapshots must be equal. A write the script makes only in one world is
// the control: the harness must tell those worlds apart.

// The probing script, its probes and the write controls are generated from
// the registries in scripts_ni_registry_test.go.

// niRoute says how the snapshot reads one GET route: for each fixture
// node of these kinds (path with {id}), at these paths (placeholders
// filled in), through these observers, or, with why, why it is not read.
type niRoute struct {
	kinds []string // "folder", "file", "db": GET <route with {id}> for each such node
	query []string // query strings to add for kinds ("" included when set)
	paths []string // fixed paths: {P} {Open} {X} {run} {own} {hook} {link} {linkurl}
	by    string   // "" every signed-in observer; "token"; "link"
	why   string   // not read: why no observer learns about a run from it
}

var (
	folders  = []string{"folder"}
	files    = []string{"file"}
	allKinds = []string{"folder", "file", "db"}
	itemRead = []string{"file", "db"}
)

const (
	bytesWhy = "an item's bytes: only a write changes them, and every write is in the item's metadata and versions, read here"
	ownWhy   = "the person's own records (their devices, pairing codes, copy requests): nobody else's run reaches them"
	xfmWhy   = "transforms run on items a write changed, never on a read; their lists hold no run"
	authWhy  = "sign-in and health: no drive state"
	relWhy   = "the desktop client's published releases: files an admin publishes, no drive items"
)

// niRoutes covers every GET (and any-method) route of the router; the
// guard (TestScriptsNonInterferenceCoversEveryRoute) fails on a route
// missing here. Workstreams add theirs with niRegisterRoute.
var niRoutes = map[string]niRoute{
	"GET /api/v1/nodes/{id}":                         {kinds: allKinds},
	"GET /api/v1/nodes/{id}/access":                  {kinds: allKinds},
	"GET /api/v1/nodes/{id}/actions":                 {kinds: folders},
	"GET /api/v1/nodes/{id}/activity":                {kinds: allKinds, query: []string{"", "?include_routine=true"}},
	"GET /api/v1/nodes/{id}/archive":                 {kinds: allKinds},
	"GET /api/v1/nodes/{id}/archive-policy":          {kinds: folders},
	"GET /api/v1/nodes/{id}/children":                {kinds: folders},
	"GET /api/v1/nodes/{id}/content":                 {why: bytesWhy},
	"GET /api/v1/nodes/{id}/cover":                   {why: bytesWhy},
	"GET /api/v1/nodes/{id}/database":                {kinds: []string{"db"}},
	"GET /api/v1/nodes/{id}/database/changes":        {kinds: []string{"db"}},
	"GET /api/v1/nodes/{id}/derivatives":             {kinds: itemRead},
	"GET /api/v1/nodes/{id}/derivatives/{kind}":      {why: bytesWhy},
	"GET /api/v1/nodes/{id}/download":                {why: bytesWhy},
	"GET /api/v1/nodes/{id}/duplicates":              {kinds: itemRead},
	"GET /api/v1/nodes/{id}/links":                   {kinds: allKinds},
	"GET /api/v1/nodes/{id}/passages":                {kinds: files, query: []string{"?q=team"}},
	"GET /api/v1/nodes/{id}/places":                  {kinds: allKinds},
	"GET /api/v1/nodes/{id}/share-activity":          {kinds: allKinds},
	"GET /api/v1/nodes/{id}/shortcuts":               {kinds: allKinds},
	"GET /api/v1/nodes/{id}/similar":                 {kinds: itemRead},
	"GET /api/v1/nodes/{id}/tag-suggestions":         {kinds: itemRead},
	"GET /api/v1/nodes/{id}/tags":                    {kinds: allKinds},
	"GET /api/v1/nodes/{id}/text":                    {kinds: files},
	"GET /api/v1/nodes/{id}/thumbnail":               {why: bytesWhy},
	"GET /api/v1/nodes/{id}/versions":                {kinds: itemRead},
	"GET /api/v1/nodes/{id}/webhooks":                {kinds: folders},
	"GET /api/v1/nodes/{id}/zip":                     {why: bytesWhy},
	"GET /api/v1/script-runs/{id}":                   {paths: []string{"/api/v1/script-runs/{run}", "/api/v1/script-runs/{own}"}},
	"GET /api/v1/webhooks/{id}/deliveries":           {paths: []string{"/api/v1/webhooks/{hook}/deliveries"}},
	"GET /api/v1/me":                                 {paths: []string{"/api/v1/me"}},
	"GET /api/v1/recent":                             {paths: []string{"/api/v1/recent"}},
	"GET /api/v1/shared":                             {paths: []string{"/api/v1/shared"}},
	"GET /api/v1/pins":                               {paths: []string{"/api/v1/pins"}},
	"GET /api/v1/search":                             {paths: []string{"/api/v1/search?q=Team", "/api/v1/search?q=todo", "/api/v1/search?q=Made"}},
	"GET /api/v1/trash":                              {paths: []string{"/api/v1/trash"}},
	"GET /api/v1/uploads":                            {paths: []string{"/api/v1/uploads"}},
	"GET /api/v1/uploads/{id}":                       {why: "an upload session of the person's own"},
	"GET /api/v1/activity/live":                      {paths: []string{"/api/v1/activity/live", "/api/v1/activity/live?scope=all"}},
	"GET /api/v1/tags":                               {paths: []string{"/api/v1/tags"}},
	"GET /api/v1/tags/facets":                        {paths: []string{"/api/v1/tags/facets"}},
	"GET /api/v1/tags/values":                        {paths: []string{"/api/v1/tags/values?key=model"}},
	"GET /api/v1/tag-rules":                          {paths: []string{"/api/v1/tag-rules"}},
	"GET /api/v1/principals":                         {paths: []string{"/api/v1/principals?q=d"}},
	"GET /api/v1/saved-searches":                     {paths: []string{"/api/v1/saved-searches"}},
	"GET /api/v1/saved-searches/{id}":                {why: "a saved search of the person's own; its results are /search's, read here"},
	"GET /api/v1/saved-searches/{id}/results":        {why: "a saved search of the person's own; its results are /search's, read here"},
	"GET /api/v1/duplicates":                         {paths: []string{"/api/v1/duplicates"}},
	"GET /api/v1/tokens":                             {paths: []string{"/api/v1/tokens"}},
	"GET /api/v1/devices":                            {why: ownWhy},
	"GET /api/v1/device-links/{code}":                {why: ownWhy},
	"GET /api/v1/copy-requests/{key}":                {why: ownWhy},
	"GET /api/v1/config":                             {paths: []string{"/api/v1/config"}},
	"GET /api/v1/resolve":                            {paths: []string{"/api/v1/resolve?path=/Projects/Team", "/api/v1/resolve?path=/Projects/Open/todo.sqlite"}},
	"GET /api/v1/files/{folder}/*":                   {paths: []string{"/api/v1/files/{P}/Team", "/api/v1/files/{P}/Made"}},
	"GET /api/v1/files/n/{folder}/*":                 {paths: []string{"/api/v1/files/n/{P}/Team", "/api/v1/files/n/{P}/Made"}},
	"GET /api/v1/zip":                                {why: bytesWhy},
	"GET /api/v1/geocode":                            {why: "a place lookup: no drive state"},
	"GET /api/v1/stream":                             {why: "read as the live stream: every observer is subscribed for the whole test (niTap)"},
	"GET /api/v1/dev/users":                          {why: "dev sign-in only: the people allowed to sign in"},
	"GET /api/v1/admin/groups":                       {paths: []string{"/api/v1/admin/groups"}}, // open to members (share pickers)
	"GET /api/v1/admin/groups/{id}/members":          {why: "who is in a group: only an admin changes it, never a run"},
	"GET /api/v1/transforms":                         {why: xfmWhy},
	"GET /api/v1/transforms/{id}":                    {why: xfmWhy},
	"GET /api/v1/transforms/bindings":                {why: xfmWhy},
	"GET /api/v1/transforms/freezes":                 {why: xfmWhy},
	"GET /api/v1/transforms/freezes/{id}":            {why: xfmWhy},
	"GET /api/v1/transforms/items/{id}":              {why: xfmWhy},
	"GET /api/v1/transforms/providers":               {why: xfmWhy},
	"GET /api/v1/transforms/resolve/{id}":            {why: xfmWhy},
	"GET /api/v1/transforms/runs":                    {why: xfmWhy},
	"GET /api/v1/transforms/runs/{id}":               {why: xfmWhy},
	"GET /api/v1/transforms/workers":                 {why: xfmWhy},
	"GET /api/v1/transforms/writebacks":              {why: xfmWhy},
	"GET /api/v1/transforms/writebacks/{id}":         {why: xfmWhy},
	"GET /api/v1/transforms/writebacks/{id}/content": {why: xfmWhy},
	"GET /api/mount/v1/bootstrap":                    {paths: []string{"/api/mount/v1/bootstrap"}, by: "token"},
	"GET /api/mount/v1/manifest":                     {paths: []string{"/api/mount/v1/manifest"}, by: "token"},
	"GET /api/mount/v1/nodes/{id}/content":           {why: bytesWhy},
	"GET /api/mount/v1/generated/{id}":               {why: bytesWhy},
	"GET /api/mount/v1/publication/{id}":             {why: xfmWhy},
	"GET /api/public/links/{token}":                  {paths: []string{"/api/public/links/{link}"}, by: "link"},
	"GET /api/public/links/{token}/children":         {paths: []string{"/api/public/links/{link}/children"}, by: "link"},
	"GET /api/public/links/{token}/card.jpg":         {why: bytesWhy},
	"GET /api/public/links/{token}/content":          {why: bytesWhy},
	"GET /api/public/links/{token}/download":         {why: bytesWhy},
	"GET /api/public/links/{token}/thumbnail":        {why: bytesWhy},
	"GET /api/public/links/{token}/uploads/{id}":     {why: "an upload made through the link by its holder"},
	"GET /api/public/links/{token}/zip":              {why: bytesWhy},
	"GET /api/oembed":                                {paths: []string{"/api/oembed?url={linkurl}"}, by: "link"},
	// Main's notifications, changes feed, visits and client releases.
	"GET /api/v1/notifications":                     {paths: []string{"/api/v1/notifications", "/api/v1/notifications?unread=true"}},
	"GET /api/v1/notifications/count":               {paths: []string{"/api/v1/notifications/count"}},
	"GET /api/v1/notification-subscriptions":        {paths: []string{"/api/v1/notification-subscriptions"}},
	"GET /api/v1/notification-prefs":                {paths: []string{"/api/v1/notification-prefs"}},
	"GET /api/v1/nodes/{id}/notify-candidates":      {kinds: folders, query: []string{"?q=d"}},
	"GET /api/v1/links/{id}/subscribers":            {why: "read for every upload link, by its id, in mainReads (scripts_ni_main_test.go)"},
	"GET /api/v1/links/{id}/subscribers/candidates": {why: "read for every upload link, by its id, in mainReads (scripts_ni_main_test.go)"},
	"GET /api/v1/link-sessions/{id}":                {why: "a link upload session: only uploads through a link by its holder make one, and no run uploads through a link"},
	"GET /api/v1/link-sessions/{id}/zip":            {why: bytesWhy},
	"GET /api/v1/changes":                           {why: "read in every snapshot through core.Changes, which the handler only wraps, since the mark and as each person (mainReads, scripts_ni_main_test.go): the handler's rate limit is per process"},
	"GET /api/v1/me/visits":                         {paths: []string{"/api/v1/me/visits"}},
	"GET /api/v1/client-releases":                   {paths: []string{"/api/v1/client-releases"}},
	"GET /api/client/v1/releases/{file}":            {why: relWhy},
	"GET /api/client/v1/artifacts/{version}/{file}": {why: relWhy},
	"GET /api/client/v1/download/{platform}":        {why: relWhy},
	"ANY /dav":                                      {paths: []string{"PROPFIND /dav/Projects/", "PROPFIND /dav/Projects/Open/"}, by: "token"},
	"ANY /dav/*":                                    {why: "read through ANY /dav above (the same handler)"},
	"ANY /mcp":                                      {why: "MCP tools call the core reads read here (list_folder = children, recent_activity = activity, get_item = nodes/{id}, database_describe = database)"},
	"ANY /metrics":                                  {why: "Prometheus scrape, inside the cluster only"},
	// Plugins, extensions, photos, federation, invites and device pairing.
	"GET /api/v1/photos":                   {paths: []string{"/api/v1/photos"}},
	"GET /api/v1/plugins":                  {why: "the installed plugins and their bindings: an admin installs them, and no script run installs, binds or runs one"},
	"GET /api/v1/extensions/runs":          {why: "enrichment runs an admin starts over a folder: no script run starts one"},
	"GET /api/v1/extensions/queue":         {why: "the extension workers' queue depth: a script run queues no extension job"},
	"GET /api/v1/federation/inbox":         {why: "shares other servers sent to this person: only a remote server's signed delivery adds one"},
	"GET /api/v1/auth/invites/{code}":      {why: "an account invite, read by its secret code: only an admin makes one"},
	"GET /api/v1/p2p/join/{code}":          {why: "a direct-transfer room, read by its one-time code: only the sender's client opens one"},
	"GET /api/v1/extensions":               {why: "the extensions installed and their settings: an admin changes them, and no script run does"},
	"GET /api/v1/entities/{id}/crop":       {why: bytesWhy},
	"GET /api/v1/clusters/map":             {why: "the map of extension embeddings over host mounts: only extension workers add to it, and no script run queues one"},
	"GET /api/v1/federation":               {why: "this server's peers, grants and invites: an admin makes them, and no script run does"},
	"GET /api/v1/p2p/sessions/{id}":        {why: "a direct-transfer session, read by its one-time code: only the sender's client opens one"},
	"GET /api/public/p2p/ws/{room}":        {why: "the direct-transfer relay socket for a room code: it carries only what the two clients send each other"},
	"ANY /api/v1/p/{binding_id}":           {why: "a plugin's own routes: they answer from the plugin, and no script run installs, binds or runs one"},
	"ANY /api/v1/p/{binding_id}/*":         {why: "a plugin's own routes, as ANY /api/v1/p/{binding_id} above"},
	"ANY /p/{binding_id}":                  {why: "a plugin's own pages, as ANY /api/v1/p/{binding_id} above"},
	"ANY /p/{binding_id}/*":                {why: "a plugin's own pages, as ANY /api/v1/p/{binding_id} above"},
	"GET /api/v1/plugins/bindings":         {why: "the plugin bindings on folders: an admin makes them, and no script run does"},
	"GET /api/v1/plugins/quick-actions":    {why: "the plugin actions offered on a selection: they come from the bindings an admin made"},
	"GET /api/v1/plugins/runs":             {why: "plugin runs: only a plugin action starts one, and no script run runs a plugin"},
	"GET /api/v1/plugins/runs/{id}":        {why: "a plugin run, as GET /api/v1/plugins/runs above"},
	"GET /api/v1/nodes/{id}/plugins":       {why: "the plugin bindings that apply to an item: an admin makes them, and no script run does"},
	"GET /api/v1/nodes/{id}/enrichment":    {why: "what extension workers extracted from a host-mount file: no script run queues an extension job"},
	"GET /api/v1/entities":                 {why: "the people and things extension workers found in host-mount files: no script run queues an extension job"},
	"GET /api/v1/music/tracks":             {why: "the music extension workers catalogued from host mounts: no script run queues an extension job"},
	"GET /api/v1/vaults":                   {why: "the folders marked as client-encrypted vaults: only a person's client marks one"},
	"GET /api/v1/nodes/{id}/vault":         {why: "a vault folder's salt and check value: only a person's client sets them"},
	"GET /api/v1/auth/passkeys":            {why: "the caller's own passkeys"},
	"GET /api/v1/auth/providers":           {why: authWhy},
	"GET /auth/desktop-handoff":            {why: authWhy},
	"GET /api/v1/system/update":            {why: "the server's version and update state"},
	"GET /api/v1/p2p/relay/{id}":           {why: "a direct-transfer relay blob, read by its id: only the two clients of a transfer write one"},
	"GET /api/v1/federation/backup-list":   {why: "backup blobs a peer server stored here, read with that peer's signed request: no script run stores one"},
	"GET /api/v1/federation/backup-fetch":  {why: "a backup blob a peer server stored here, as backup-list above"},
	"GET /api/v1/storage/insights":         {why: "NOT YET PROVED. Storage totals and duplicate candidates over what the caller can read; it is not read in the snapshot, so whether a run's writes show here to someone who can't see them is unchecked"},
	"GET /api/public/links/{token}/search": {why: "NOT YET PROVED. Search inside a link's folder by its holder; it is not read in the snapshot the way the link's children are"},
	"GET /.well-known/pock-server.json":    {why: "the server's public name, key and endpoints: fixed at start"},
	"GET /auth/login":                      {why: authWhy},
	"GET /auth/callback":                   {why: authWhy},
	"GET /healthz":                         {why: authWhy},
	"GET /readyz":                          {why: authWhy},
}

// niEventTypes lists every event type the drive writes and how an
// observer would see it: "node" (on an item: its activity, webhooks and
// the live stream, all read for every fixture item) or "admin" (no item:
// the admin event log only). The guard fails on a type missing here.
var niEventTypes = map[string]string{}

func init() {
	for _, t := range strings.Fields(`access.expired access.review access.revoked archive.cleared archive.restore_requested
		archive.restored archive.set database.committed database.replaced database.settings_changed
		database.statements_changed download.zip file.created file.downloaded file.previewed file.updated
		folder.archive_policy_set folder.auto_thumbnail_set folder.cover_removed folder.cover_set folder.created
		folder.listed hold.placed hold.released link.created link.opened link.password_failed link.revoked
		link.updated link.used node.copied node.location_removed node.location_set node.managed_override
		node.managed node.moved node.purged node.renamed node.restored node.tagged node.trashed node.unmanaged
		node.untagged script.binding_created script.binding_deleted script.binding_paused script.binding_resumed script.run_started shortcut.created
		shortcut.retargeted webhook.created webhook.deleted access.granted access.changed access.reviewed
		node.restricted node.unrestricted folder.sealed folder.unsealed node.modified_at_set
		notification.subscribed notification.unsubscribed notification.subscribers_viewed
		folder.managed folder.unmanaged`) {
		niEventTypes[t] = "node"
	}
	for _, t := range strings.Fields(`access.checked auth.signed_in device.linked device.revoked group.created group.deleted
		group.updated incident.opened incident.resolved incident.updated restore.bulk saved_search.created
		saved_search.deleted saved_search.updated script.approved script.rejected script.revoked script.source_added
		script.version_fetched search.performed service.created service.updated settings.updated tag_rule.changed
		tags.deleted tags.renamed token.created token.revoked transform_binding.deleted transform.deleted
		transform.write_back transform.created transform.updated transform_binding.created transform_binding.updated
		user.invited user.removed user.updated user.writes_paused user.writes_resumed scripts.stopped scripts.resumed script.chain_limited
		client_release.published client_release.current_set search.result_opened`) {
		niEventTypes[t] = "admin"
	}
}

type ni struct {
	t                                *testing.T
	e                                *env
	admin, clicker                   *client
	guest, viewer, manager, token    *client
	link                             *client
	p, open, openFile, x, xFile, db  string
	hook, linkTok, linkURL, tokenRaw string
	grantX                           []any // the clicker's grant on Team, toggled per world
	mark                             int64
	known                            map[string]bool
	taps                             map[string]*niTap
	hookMu                           sync.Mutex
	hookBodies                       []string
	preview                          bool // click asks for a preview
	// ownPreview: the observer's own attempt during the clicker's run is a
	// preview (it holds a run slot as a run does, and writes no event).
	// For clicker runs whose chain writes events after its start (a
	// drive.actions.call's script.run_started): a run attempt's event would
	// land before or after those by scheduling alone, which is timing (R3's
	// "when"), not something the harness can compare.
	// Any click whose run writes an event after its start in BOTH worlds
	// (an emit, a call, a write) needs it: the seq the observer's
	// run_started takes shifts every later event's seq (the live stream's
	// ids, the activity order) by scheduling alone. Shown 2026-11-24: one
	// world, the same inputs, the attempt forced before and after the
	// clicker's emit: nine channels differ (live streams and {P}'s
	// activity). TestScriptsNonInterferenceClickEventHook, which lacked it,
	// then failed once in 49 runs under load with exactly those nine
	// channels, the emitted event's seq one apart.
	ownPreview bool
	// last: the two snapshots pair or pairDetail compared last (for
	// firstInFull in a failure).
	last [2]map[string]string
}

// niTap is one observer's live stream.
type niTap struct {
	mu    sync.Mutex
	lines []string
}

func (n *niTap) take() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.lines
	n.lines = nil
	return out
}

func newNI(t *testing.T) *ni {
	base, err := os.ReadFile("testdata/access-fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx map[string]any
	if err := json.Unmarshal(base, &fx); err != nil {
		t.Fatal(err)
	}
	fx["people"] = append(fx["people"].([]any), map[string]any{"subject": "dev:user:5", "email": "dana@pock.example",
		"name": "Dana (member)", "is_staff": true, "base_role": "member"})
	path := filepath.Join(t.TempDir(), "people.json")
	b, _ := json.Marshal(fx)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	e := setupPeople(t, "", path)
	e.scriptsOn(t)
	e.svc.Notifications = true // the bell is read like any other channel (scripts_ni_main_test.go)
	e.svc.Scripts.Limits.Timeout = 2 * time.Second
	e.svc.DatabaseReadAuditEvery = time.Nanosecond // every read is recorded: no dedup state carried between worlds
	d, err := core.NewDatabases(core.DatabaseLimits{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Databases = d
	t.Cleanup(func() { e.svc.Databases = nil; d.Close() })

	h := &ni{t: t, e: e, admin: e.as(admin), clicker: e.as("dana@pock.example"), guest: e.as(contractor), viewer: e.as(member),
		manager: e.as(member2), taps: map[string]*niTap{}}
	restrict := func(id string) { h.admin.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"restricted": true}) }
	h.p = h.admin.mkdir(h.admin.root(), "Projects")
	restrict(h.p)
	h.open = h.admin.mkdir(h.p, "Open")
	h.openFile = h.admin.upload(h.open, "open.txt", "text/plain", []byte("open team notes"))["id"].(string)
	h.db = createDB(h.admin, h.open, "todo.sqlite")["node_id"].(string)
	h.x = h.admin.mkdir(h.p, "Team")
	restrict(h.x)
	h.xFile = h.admin.upload(h.x, "team.txt", "text/plain", []byte("team"))["id"].(string)
	shareWith(h.admin, h.open, h.guest, "viewer")
	shareWith(h.admin, h.p, h.viewer, "viewer")
	shareWith(h.admin, h.p, h.manager, "manager")
	shareWith(h.admin, h.p, h.clicker, "viewer")
	shareWith(h.admin, h.x, h.clicker, "viewer")
	h.manager.expect(404, "GET", "/api/v1/nodes/"+h.x, nil)
	h.guest.expect(404, "GET", "/api/v1/nodes/"+h.p, nil)
	h.clicker.ok("GET", "/api/v1/nodes/"+h.x, nil)
	row, err := e.pool.Query(e.ctx, `SELECT id, node_id, principal_type, principal_id, role, created_by, created_at FROM grants
		WHERE node_id = $1 AND principal_id = $2`, h.x, h.clicker.user["id"])
	if err != nil {
		t.Fatal(err)
	}
	for row.Next() {
		h.grantX, _ = row.Values()
	}
	row.Close()
	if h.grantX == nil {
		t.Fatal("no grant on Team")
	}

	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.hookMu.Lock()
		h.hookBodies = append(h.hookBodies, string(b))
		h.hookMu.Unlock()
	}))
	t.Cleanup(recv.Close)
	h.hook = h.manager.expect(201, "POST", "/api/v1/nodes/"+h.p+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"*"}})["id"].(string)
	l := h.manager.expect(201, "POST", "/api/v1/nodes/"+h.open+"/links", map[string]any{"mode": "view"})
	h.linkURL = l["url"].(string)
	h.linkTok = h.linkURL[strings.LastIndex(h.linkURL, "/s/")+3:]
	h.link = e.anon()
	h.tokenRaw = h.manager.tokenFor("observer", map[string]any{"root_node_id": h.p})
	h.token = h.manager.withToken(h.tokenRaw)
	for name, c := range map[string]*client{"guest": h.guest, "viewer": h.viewer, "manager": h.manager, "token": h.token} {
		h.taps[name] = h.tap(c)
	}
	h.settle()
	return h
}

// tap subscribes c to the live stream for the rest of the test.
func (h *ni) tap(c *client) *niTap {
	req, _ := http.NewRequestWithContext(h.e.ctx, "GET", h.e.ts.URL+"/api/v1/stream", nil)
	if c.bear != "" {
		req.Header.Set("Authorization", "Bearer "+c.bear)
	}
	resp, err := c.http.Do(req)
	if err != nil || resp.StatusCode != 200 {
		h.t.Fatalf("stream: %v %v", err, resp)
	}
	h.t.Cleanup(func() { resp.Body.Close() }) // before the server's Close, which waits for open streams
	tp := &niTap{}
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			l := sc.Text()
			if l == "" || strings.HasPrefix(l, ":") || strings.HasPrefix(l, "retry:") {
				continue
			}
			tp.mu.Lock()
			tp.lines = append(tp.lines, l)
			tp.mu.Unlock()
		}
	}()
	return tp
}

// settle delivers webhooks for every event so far and lets the live
// stream catch up; it then sets the mark the drive is reset to.
func (h *ni) settle() {
	h.deliver()
	h.streamCaughtUp()
	for _, tp := range h.taps {
		tp.take()
	}
	h.hookMu.Lock()
	h.hookBodies = nil
	h.hookMu.Unlock()
	if err := h.e.pool.QueryRow(h.e.ctx, `SELECT coalesce(max(seq), 0) FROM events`).Scan(&h.mark); err != nil {
		h.t.Fatal(err)
	}
	h.notifyMark() // scripts_ni_main_test.go
}

// drain throws away what the live stream and the webhook receiver got
// from runs already reset (checks made outside a pair), so the next
// snapshot starts from nothing, as after settle.
func (h *ni) drain() {
	h.streamCaughtUp()
	for _, tp := range h.taps {
		tp.take()
	}
	h.hookMu.Lock()
	h.hookBodies = nil
	h.hookMu.Unlock()
	h.reset() // the marker took a seq: back to the mark
}

// streamCaughtUp returns once every tap has every change published so far.
// It used to sleep 300 ms and hope. Now it records a marker on Open (which
// every tapped observer reads) and notifies it as emit does. The hub
// publishes notifications one at a time in commit order, and each stream
// sends its changes in order, so a tap that has the marker has everything
// before it. The marker is then taken out of each tap and out of the
// event log, before anything reads the log, the same in both worlds.
func (h *ni) streamCaughtUp() {
	e := h.e
	var seq int64
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO events (id, type, routine, actor_kind, channel, node_id, data, client)
		VALUES ($1, 'ni.marker', false, 'system', 'system', $2, '{}', '{}') RETURNING seq`, uuid.New(), h.open).Scan(&seq); err != nil {
		h.t.Fatal(err)
	}
	e.exec(`SELECT pg_notify('drive_events', $1)`, fmt.Sprint(seq))
	id := fmt.Sprintf("id: %d", seq)
	for name, tp := range h.taps {
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(2 * time.Millisecond) {
			tp.mu.Lock()
			i := slices.Index(tp.lines, id)
			if i > 0 && i+1 < len(tp.lines) {
				tp.lines = slices.Delete(tp.lines, i-1, i+2) // event:, id:, data:
				tp.mu.Unlock()
				break
			}
			tp.mu.Unlock()
			if time.Now().After(deadline) {
				h.t.Fatalf("the live stream to %s never caught up", name)
			}
		}
	}
	e.exec(`DELETE FROM events WHERE seq = $1`, seq)
}

// deliver runs the webhook dispatcher until it has passed every event,
// then delivers what it queued.
func (h *ni) deliver() {
	e := h.e
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
			h.t.Fatal(err)
		}
		var behind bool
		if err := e.pool.QueryRow(e.ctx, `SELECT coalesce((SELECT seq FROM outbox_cursors WHERE name = 'webhooks'), 0) < coalesce((SELECT max(seq) FROM events), 0)`).Scan(&behind); err != nil {
			h.t.Fatal(err)
		}
		if !behind {
			break
		}
		if time.Now().After(deadline) {
			h.t.Fatal("webhook dispatch did not catch up")
		}
	}
	// In the log's order (a delivery's id is random: two made in one
	// dispatch share created_at, and an id order would shuffle the webhook
	// bodies between worlds).
	rows, err := e.pool.Query(e.ctx, `SELECT d.id FROM webhook_deliveries d JOIN events ev ON ev.id = d.event_id
		WHERE d.status = 'pending' ORDER BY ev.seq, d.id`)
	if err != nil {
		h.t.Fatal(err)
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if err := e.svc.DeliverWebhook(e.ctx, e.srv.Webhooks, id); err != nil {
			h.t.Fatal(err)
		}
	}
}

// world sets whether the clicker can read Team.
func (h *ni) world(sees bool) {
	e := h.e
	e.exec(`DELETE FROM grants WHERE id = $1`, h.grantX[0])
	if sees {
		e.exec(`INSERT INTO grants (id, node_id, principal_type, principal_id, role, created_by, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7)`, h.grantX...)
	}
	if code, b, _ := h.clicker.do("GET", "/api/v1/nodes/"+h.x, nil); (code == 200) != sees {
		h.t.Fatalf("world sees=%v: the clicker reads Team: %d %s", sees, code, b)
	}
}

// reset puts the drive back to the mark: the events after it (and what
// was queued or delivered for them), every run, and the folders a run
// made.
func (h *ni) reset() {
	e := h.e
	e.exec(`DELETE FROM script_runs`)
	e.exec(`DELETE FROM nodes WHERE id IN (SELECT node_id FROM events WHERE seq > $1 AND type = 'folder.created')`, h.mark)
	e.exec(`DELETE FROM events WHERE seq > $1`, h.mark)
	e.exec(`SELECT setval('events_seq_seq', $1)`, h.mark)
	e.exec(`UPDATE outbox_cursors SET seq = least(seq, $1)`, h.mark)
	e.exec(`DELETE FROM webhook_deliveries d WHERE NOT EXISTS (SELECT 1 FROM events e WHERE e.id = d.event_id)`)
	e.exec(`DELETE FROM jobs WHERE kind = 'webhook.deliver' AND NOT EXISTS (SELECT 1 FROM webhook_deliveries d WHERE d.id::text = jobs.payload->>'delivery_id')`)
	// Each person's run requests this minute (RunsPerMinute): drive state
	// too, so each world starts with none. Before the harness was sped up
	// a minute held too few runs for it to matter.
	e.svc.Scripts.ResetRunLimits()
	h.notifyRestore() // scripts_ni_main_test.go
}

// niRun is what one world's run left for the snapshot to use.
type niRun struct {
	run, own  string // the clicker's run, the observer's own run
	ownStatus int    // the observer's attempt while the clicker's ran
	ownBody   map[string]any
	written   []string // event types written by the run besides script.run_started
}

// click runs action as the clicker and, while it runs, the viewer's own
// attempt at the "fine" action of the same binding (R4).
func (h *ni) click(binding, action string) niRun {
	e := h.e
	var r niRun
	done := make(chan map[string]any, 1)
	go func() {
		body := map[string]any{"input": map[string]any{"x": h.x}}
		if h.preview {
			body["preview"] = true
		}
		_, b, _ := h.clicker.do("POST", "/api/v1/nodes/"+h.p+"/actions/"+binding+"/"+action+"/runs", body)
		m := map[string]any{}
		_ = json.Unmarshal(b, &m)
		done <- m
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var n int
		_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM script_runs WHERE caller_id = $1`, h.clicker.user["id"]).Scan(&n)
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			h.t.Fatal("the clicker's run never started")
		}
	}
	own := map[string]any{"input": map[string]any{"x": "1"}}
	if h.ownPreview {
		own["preview"] = true
	}
	code, b, _ := h.viewer.do("POST", "/api/v1/nodes/"+h.p+"/actions/"+binding+"/fine/runs", own)
	r.ownStatus = code
	r.ownBody = map[string]any{}
	_ = json.Unmarshal(b, &r.ownBody)
	if id, ok := r.ownBody["id"].(string); ok {
		r.own = id
	} else {
		r.own = uuid.NewString()
	}
	m := <-done
	if id, ok := m["id"].(string); ok {
		r.run = id
	} else {
		h.t.Fatalf("clicker's run: %v", m)
	}
	rows, err := e.pool.Query(e.ctx, `SELECT type FROM events WHERE seq > $1 AND type <> 'script.run_started' ORDER BY seq`, h.mark)
	if err != nil {
		h.t.Fatal(err)
	}
	for rows.Next() {
		var typ string
		_ = rows.Scan(&typ)
		r.written = append(r.written, typ)
	}
	rows.Close()
	return r
}

// snapshot is everything each observer can read now, channel by channel.
func (h *ni) snapshot(r niRun) map[string]string {
	h.deliver()
	h.streamCaughtUp() // the live stream publishes a beat after the commit
	out := map[string]string{}
	h.hookMu.Lock()
	out["webhook bodies"] = strings.Join(h.hookBodies, "\n")
	h.hookBodies = nil
	h.hookMu.Unlock()
	for _, name := range []string{"guest", "viewer", "manager", "token"} {
		out["live stream/"+name] = strings.Join(h.taps[name].take(), "\n")
	}
	// The observer's own attempt while the clicker's run ran: its outcome,
	// not its timing (R4's residual: shared capacity shows as slowness).
	own := map[string]any{"status": r.ownStatus, "state": r.ownBody["state"], "error": r.ownBody["error"], "result": r.ownBody["result"]}
	b, _ := json.Marshal(own)
	out["own attempt/viewer"] = string(b)
	h.mainReads(out) // scripts_ni_main_test.go: the changes feed, upload links' subscribers

	fill := func(p string) string {
		return strings.NewReplacer("{P}", h.p, "{Open}", h.open, "{X}", h.x, "{openFile}", h.openFile, "{xFile}", h.xFile, "{db}", h.db,
			"{run}", r.run, "{own}", r.own, "{hook}", h.hook, "{link}", h.linkTok, "{linkurl}", h.linkURL).Replace(p)
	}
	kinds := map[string][]string{"folder": {"{P}", "{Open}", "{X}"}, "file": {"{openFile}", "{xFile}"}, "db": {"{db}"}}
	observers := map[string][]struct {
		name string
		c    *client
	}{
		"":      {{"guest", h.guest}, {"viewer", h.viewer}, {"manager", h.manager}, {"token", h.token}},
		"token": {{"token", h.token}},
		"link":  {{"link", h.link}},
	}
	routes := make([]string, 0, len(niRoutes))
	for k := range niRoutes {
		routes = append(routes, k)
	}
	sort.Strings(routes)
	for _, rt := range routes {
		cv := niRoutes[rt]
		if cv.why != "" {
			continue
		}
		var paths []string
		pattern := rt[strings.Index(rt, " ")+1:]
		for _, k := range cv.kinds {
			for _, id := range kinds[k] {
				qs := cv.query
				if len(qs) == 0 {
					qs = []string{""}
				}
				for _, q := range qs {
					paths = append(paths, "GET "+strings.Replace(pattern, "{id}", id, 1)+q)
				}
			}
		}
		for _, p := range cv.paths {
			if !strings.Contains(p, " ") {
				p = "GET " + p
			}
			paths = append(paths, p)
		}
		for _, o := range observers[cv.by] {
			for _, p := range paths {
				method, path, _ := strings.Cut(p, " ")
				out[o.name+" | "+method+" "+path] = h.read(o.c, method, fill(path))
			}
		}
	}
	return out
}

var niHeaders = []string{"Content-Type", "ETag", "Last-Modified", "Cache-Control", "Retry-After", "Location"}

func (h *ni) read(c *client, method, path string) string {
	var code int
	var b []byte
	var hd http.Header
	if method == "PROPFIND" {
		code, b, hd = h.e.dav(h.tokenRaw).do("PROPFIND", path, strings.NewReader(`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:allprop/></D:propfind>`), map[string]string{"Depth": "1"})
	} else {
		code, b, hd = c.do(method, path, nil)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d", code)
	for _, k := range niHeaders {
		if v := hd.Get(k); v != "" {
			fmt.Fprintf(&sb, " %s=%s", k, v)
		}
	}
	sb.WriteString(" ")
	sb.Write(b)
	return sb.String()
}

var (
	niUUID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	niTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:?\d{2})?|[A-Z][a-z]{2}, \d{2} [A-Z][a-z]{2} \d{4} \d{2}:\d{2}:\d{2} GMT`)
	// Signed URLs expire and are signed per request.
	niSeen     = regexp.MustCompile(`"last_seen_at":"[^"]*"`)
	niDuration = regexp.MustCompile(`"duration_ms":\d+`)
	niSigned   = regexp.MustCompile(`(X-Amz-[A-Za-z]+|exp|sig|expires|signature|token)=[^&"\s]+`)
)

// normal replaces what is expected to differ between two runs of the
// same thing: ids and times made after the reference snapshot (the run's
// id, its event's id and time, ids and times of the reads the snapshot
// itself records), and URL signatures. Ids and times known from the
// reference stay as they are: a run that changes one is seen.
func (h *ni) normal(s map[string]string) map[string]string {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// The same steps as one loop over the sorted keys, run on all cores:
	// the per-value replacements in parallel, the numbering of new ids in
	// key order (which is all that depends on order), then the rest in
	// parallel again with the numbering fixed.
	vs := make([]string, len(keys))
	niEach(len(keys), func(i int) {
		k := keys[i]
		v := niSigned.ReplaceAllString(s[k], "$1=…")
		// When people were last active moves with the test's own requests
		// (the clicker's is their click: R3's who and when).
		v = niSeen.ReplaceAllString(v, `"last_seen_at":"…"`)
		// (F3) The MCP observer's token: when it was last used is the
		// observer's own reads.
		v = niTokenUsed.ReplaceAllString(v, `"last_used_at":"…"`)
		if k == "viewer | GET /api/v1/script-runs/{own}" {
			// The observer's own run, beside the clicker's: how long it took
			// is R4's stated residual (shared capacity shows as slowness).
			v = niDuration.ReplaceAllString(v, `"duration_ms":…`)
		}
		vs[i] = v
	})
	ids := map[string]string{}
	for _, v := range vs {
		for _, u := range niUUID.FindAllString(v, -1) {
			if _, ok := ids[u]; !ok && !h.known[u] {
				ids[u] = fmt.Sprintf("new-%d", len(ids)+1)
			}
		}
	}
	niEach(len(keys), func(i int) {
		v := niUUID.ReplaceAllStringFunc(vs[i], func(u string) string {
			if h.known[u] {
				return u
			}
			return ids[u]
		})
		vs[i] = niTime.ReplaceAllStringFunc(v, func(t string) string {
			if h.known[t] {
				return t
			}
			return "TIME"
		})
	})
	out := make(map[string]string, len(s))
	for i, k := range keys {
		out[k] = vs[i]
	}
	return out
}

// niEach runs f(0..n-1) on all cores; each f touches only its own index.
func niEach(n int, f func(i int)) {
	var wg sync.WaitGroup
	next := make(chan int)
	for w := 0; w < runtime.NumCPU(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				f(i)
			}
		}()
	}
	for i := 0; i < n; i++ {
		next <- i
	}
	close(next)
	wg.Wait()
}

func (h *ni) learn(s map[string]string) {
	h.known = map[string]bool{}
	for _, v := range s {
		for _, u := range niUUID.FindAllString(v, -1) {
			h.known[u] = true
		}
		for _, t := range niTime.FindAllString(v, -1) {
			h.known[t] = true
		}
	}
}

// differences lists, channel by channel, what differs between a and b.
func differences(a, b map[string]string) []string {
	var out []string
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		if a[k] != b[k] {
			out = append(out, fmt.Sprintf("%s\n      sees:  %s\n      blind: %s", k, clip(a[k]), clip(b[k])))
		}
	}
	return out
}

// firstInFull is the first of the channels where a and b differ, both
// values whole (differences clips them, and CI keeps only the end of a
// long failure): which probe and which channel, and everything in it.
func firstInFull(a, b map[string]string) string {
	d := differences(a, b)
	if len(d) == 0 {
		return ""
	}
	k, _, _ := strings.Cut(d[0], "\n")
	names := make([]string, len(d))
	for i, x := range d {
		names[i], _, _ = strings.Cut(x, "\n")
	}
	return fmt.Sprintf("%d channels differ: %s\n  first, in full: %s\n      sees:  %s\n      blind: %s", len(d), strings.Join(names, "; "), k, a[k], b[k])
}

func clip(s string) string {
	if len(s) > 600 {
		return s[:600] + "…"
	}
	return s
}

// pair runs action in both worlds and returns what differs.
func (h *ni) pair(binding, action string) (diffs []string, written [2][]string) {
	var snaps [2]map[string]string
	for i, sees := range []bool{true, false} {
		h.world(sees)
		r := h.click(binding, action)
		written[i] = r.written
		snaps[i] = h.normal(h.snapshot(r))
		h.reset()
	}
	h.world(true)
	h.last = snaps
	return differences(snaps[0], snaps[1]), written
}

func TestScriptsNonInterference(t *testing.T) {
	h := newNI(t)
	// Bound at Projects by an admin with the override, so the binding
	// crosses Team (recordReach) and its identity reads there through its
	// own binding: only the clicker's access decides what a run finds.
	// The third, for the control, may write where the clicker (a viewer)
	// can't.
	var bindings [3]string
	for i, src := range []string{niGenScript(nil, false), niGenScript([]string{`{ "drive.create", "binding" }`}, false), niGenScript(nil, true)} {
		_, bs := bindScript(t, h.admin, fmt.Sprint("probe", i), src, h.p)
		bindings[i] = bs[0]
	}
	h.settle()

	// The probes do branch: what the clicker can see decides how a run ends.
	for _, sees := range []bool{true, false} {
		h.world(sees)
		r := h.click(bindings[0], "outcome")
		if st := h.admin.ok("GET", "/api/v1/script-runs/"+r.run, nil)["state"]; (st == "succeeded") != sees {
			t.Fatalf("world sees=%v: the probe ended %v", sees, st)
		}
		h.reset()
	}
	h.world(true)
	h.settle()

	// The reference: both worlds look the same to every observer before
	// anything runs (else the fixture already tells them apart), and a
	// reset puts back everything an observer reads.
	none := niRun{run: uuid.NewString(), own: uuid.NewString()}
	h.world(true)
	h.learn(h.snapshot(none)) // what exists at the mark (and this snapshot's own reads, never seen again)
	h.reset()
	ref := h.snapshot(none)
	h.reset()
	h.world(false)
	blind := h.normal(h.snapshot(none))
	h.reset()
	h.world(true)
	if d := differences(h.normal(ref), blind); len(d) > 0 {
		t.Fatalf("the two worlds differ before any run:\n  %s", strings.Join(d, "\n  "))
	}

	for i, variant := range []string{"read-only", "with a write right"} {
		for _, action := range niProbeNames() {
			diffs, written := h.pair(bindings[i], action)
			for w, types := range written {
				if len(types) > 0 {
					t.Errorf("R1: %s %s (%s world) wrote events: %v", variant, action, []string{"sees", "blind"}[w], types)
				}
			}
			if len(diffs) > 0 {
				t.Errorf("%s %s: an observer tells the worlds apart:\n  %s\n%s", variant, action, strings.Join(diffs, "\n  "), firstInFull(h.last[0], h.last[1]))
			}
		}
	}

	// The reset is complete: the reference again.
	if d := differences(h.normal(ref), h.normal(h.snapshot(none))); len(d) > 0 {
		t.Fatalf("a reset left something behind:\n  %s", strings.Join(d, "\n  "))
	}
	h.reset()

	// The controls: a write made only in one world must be told apart, and
	// its preview (spec S-25: plans, writes nothing, leaves no event) must
	// not be.
	for _, c := range niControlNames() {
		diffs, _ := h.pair(bindings[2], c)
		if len(diffs) == 0 {
			t.Errorf("control %s: the harness can't tell apart a write made in only one world", c)
		} else {
			t.Logf("control %s: %d channels show the write, e.g. %s", c, len(diffs), strings.SplitN(diffs[0], "\n", 2)[0])
		}
		h.preview = true
		diffs, written := h.pair(bindings[2], c)
		h.preview = false
		for w, types := range written {
			if len(types) > 0 {
				t.Errorf("preview of %s (%s world) wrote events: %v", c, []string{"sees", "blind"}[w], types)
			}
		}
		if len(diffs) > 0 {
			t.Errorf("preview of %s: an observer tells the worlds apart:\n  %s\n%s", c, strings.Join(diffs, "\n  "), firstInFull(h.last[0], h.last[1]))
		}
	}
}

// Guard: every GET (or any-method) route of the router is either read by
// the snapshot or says why no observer learns about a run from it, and
// every event type the drive writes is placed.
// niWriteRoutes: the script routes a non-admin may POST to, and where each
// is proved not to tell the clicker, or anyone, more than R1-R4 allow.
var niWriteRoutes = map[string]string{
	"POST /api/v1/plugins/{binding_id}/actions/{action_id}": "a plugin action, not a script action (the path only looks like one): " +
		"it runs a plugin an admin bound to a folder, and no script run installs, binds or runs a plugin. No non-interference test covers plugins",
	"POST /api/v1/nodes/{id}/actions/{binding}/{action}/runs": "every probe and control is clicked through it (h.click), " +
		"run and previewed (\"preview\": true), in both worlds: TestScriptsNonInterference, ...Previews, ...Calls, ...Store",
	"POST /api/v1/nodes/{id}/actions/{binding}/{action}/validate": "TestScriptsNonInterferenceValidate: per-field answers in two worlds " +
		"that differ only in what the person can't read; TestScriptsWizardEndToEnd: hidden, missing and not-a-folder read alike",
}

func TestScriptsNonInterferenceCoversEveryRoute(t *testing.T) {
	e := setup(t, "")
	router, ok := e.srv.Router().(chi.Routes)
	if !ok {
		t.Fatal("not a chi router")
	}
	methods := map[string][]string{}
	if err := chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		path = strings.TrimSuffix(path, "/")
		if !slices.Contains(methods[path], method) {
			methods[path] = append(methods[path], method)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	member := e.as(member)
	for p, ms := range methods {
		key := ""
		switch {
		case len(ms) >= 9:
			key = "ANY " + p
		case slices.Contains(ms, http.MethodGet):
			key = "GET " + p
		default:
			continue
		}
		seen[key] = true
		if _, listed := niRoutes[key]; !listed && strings.HasPrefix(p, "/api/v1/admin/") {
			// Admins only (an admin may read every run, R2): proved, not
			// listed, so a new admin route needs nothing here.
			path := regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(p, uuid.NewString())
			if code, b, _ := member.do("GET", path, nil); code != 403 && code != 404 {
				t.Errorf("%s: a member gets %d (%s); routes under /api/v1/admin/ must be for admins only, or listed in niRoutes", key, code, clip(string(b)))
			}
			continue
		}
		cv, ok := niRoutes[key]
		if !ok {
			t.Errorf("%s: not in niRoutes (read it in the snapshot, or say why no observer learns about a run from it)", key)
			continue
		}
		if cv.why == "" && len(cv.kinds) == 0 && len(cv.paths) == 0 {
			t.Errorf("%s: neither read nor explained", key)
		}
	}
	for k := range niRoutes {
		if !seen[k] {
			t.Errorf("%s: in niRoutes but not a route", k)
		}
	}

	// Script routes that change or check something (POST, PUT, PATCH,
	// DELETE; integration, gap f): a non-admin one is listed in
	// niWriteRoutes with the test that proves it; an admin one refuses a
	// member.
	seenW := map[string]bool{}
	for p, ms := range methods {
		// "/script", not "script": main's notification subscription routes
		// hold "script" inside a word and are not script routes.
		if len(ms) >= 9 || !(strings.Contains(p, "/actions/") || strings.Contains(p, "/script")) {
			continue
		}
		for _, m := range ms {
			if m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions {
				continue
			}
			key := m + " " + p
			seenW[key] = true
			if strings.HasPrefix(p, "/api/v1/admin/") {
				path := regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(p, uuid.NewString())
				if code, b, _ := member.do(m, path, map[string]any{}); code != 403 && code != 404 {
					t.Errorf("%s: a member gets %d (%s); script routes under /api/v1/admin/ must be for admins only", key, code, clip(string(b)))
				}
				continue
			}
			if niWriteRoutes[key] == "" {
				t.Errorf("%s: not in niWriteRoutes (prove what a non-admin learns from it, and say where)", key)
			}
		}
	}
	for k := range niWriteRoutes {
		if !seenW[k] {
			t.Errorf("%s: in niWriteRoutes but not a route", k)
		}
	}

	// Event types: every literal type in core's sources.
	srcs, _ := filepath.Glob("../core/*.go")
	lit := regexp.MustCompile(`(?:Type:\s*|typ\s*:?=\s*|eventType\s*:?=\s*|typ = )"([a-z_]+\.[a-z_]+)"`)
	found := map[string]bool{}
	for _, f := range srcs {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range lit.FindAllStringSubmatch(string(b), -1) {
			found[m[1]] = true
		}
	}
	if len(found) < 50 {
		t.Fatalf("only %d event types found: the scan is broken", len(found))
	}
	for typ := range found {
		if _, ok := niEventTypes[typ]; !ok {
			t.Errorf("event type %s: not in niEventTypes (say where an observer would see it)", typ)
		}
	}
}
