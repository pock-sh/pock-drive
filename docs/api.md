# HTTP API reference

Every endpoint of the drive, grouped by what it acts on. New here? Read
[Start here](start-here.md) first (base URL, tokens, errors, paging, limits,
with examples you can paste), then the guide for your task.

- JSON in and out, UTF-8. Timestamps are RFC 3339 in UTC; ids are UUIDv7 strings.
- The API is at `https://drive.example.com/api/v1`. MCP is at `/mcp`, WebDAV at
  `/dav`, the drive app's mount protocol at `/api/mount/v1`.
- Paths are written in full. `{id}` is a node (file, folder or shortcut) id
  unless the row says otherwise.

The Go service in `api/` implements this contract, and the web app, the
worker, both MCP servers and the mount client build against it.
`api/internal/httpapi/docs_coverage_test.go` fails when a route has no entry
in these docs, or an entry names a route that doesn't exist.

## Conventions

- **Auth:** `Authorization: Bearer odt_…`, an API token (a person's or a
  service account's), or the web app's session cookie `drive_session`
  (HttpOnly, Secure, SameSite=Lax). A bearer token wins over a cookie. See
  [Start here › Authenticate](start-here.md#authenticate).
- **CSRF:** a cookie-authenticated request other than GET or HEAD must send
  `X-Drive-Request: 1` (403 without it). Bearer requests don't need it.
- **Bodies:** JSON, at most 1 MiB. A field the endpoint doesn't know is 422
  `invalid`, so a typo fails loudly instead of being ignored.
- **Paging:** `?cursor=<opaque>&limit=<n>` → `{"items": [...], "next_cursor": "…" | null}`.
  Call again with `cursor` set to `next_cursor` until it is null. A `limit`
  above an endpoint's maximum falls back to that endpoint's default; it is not
  clamped to the maximum. A few lists aren't paged (they say so) and always
  answer `next_cursor: null`.
- **Errors:** `{"error": "<code>", "message": "<text for people>"}` with the
  HTTP status and `Cache-Control: no-store`. Branch on `error`; show
  `message`. Some add fields: `managed_by`, `managed_tree`, `item`, `action`,
  `managed_files`, `managed_folders`, `hints`, `did_you_mean`.
- **Not found means not yours:** an item the caller can't read answers 404
  `not_found`, exactly like one that doesn't exist, so existence never leaks.
- **Rate limits** and **conditional writes:** see
  [Start here › Rate limits](start-here.md#rate-limits) and
  [Start here › Conditional writes and retries](start-here.md#conditional-writes-and-retries).

### Error codes

| Code | Status | Means |
| --- | --- | --- |
| `unauthenticated` | 401 | No credentials, or a token that is unknown, revoked, expired, or whose owner can no longer use the API. |
| `forbidden` | 403 | Signed in, but not allowed: a read-only token writing, a missing capability, not enough role on the item, a missing `X-Drive-Request` header. |
| `sealed` | 403 | The item is in (or, for a move or trash, holds) a sealed folder. A `forbidden` too: older clients that only check the status are unaffected. `sealed_folder: {id, name}` names it when the caller can read it, and is absent otherwise. |
| `not_found` | 404 | It doesn't exist, or the caller can't read it. |
| `name_conflict` | 409 | The name is taken in that folder (see `conflict` on creates and uploads). |
| `release_not_newer` | 409 | A client release isn't newer than its channel's current one ([Client releases](#client-releases)). |
| `version_conflict` | 409 | A conditional save lost: the file's current version is no longer the `base_version_id` sent. |
| `upload_incomplete` | 409 | Completing an upload whose parts aren't all stored at their exact length; the message names the first missing parts. |
| `similar_tag_exists` | 409 | A `strict` tag write met a near-duplicate tag; see `did_you_mean`. |
| `archived` | 409 | The original is in deep archive and not restored ([Archive tiers](#archive-tiers)). |
| `transform_in_use` | 409 | A transform is still bound to folders. |
| `link_password_required` | 401 | A share link needs its password first (`POST …/unlock`). |
| `link_expired` | 410 | A share link has expired or is used up. |
| `upload_expired` | 410 | The upload was reaped (7 days); start again. |
| `invalid` | 422 | The request is malformed or breaks a rule; the message says which. |
| `checksum_mismatch` | 422 | The uploaded bytes don't have the `sha256` sent at complete; nothing was published ([Client checksum](#client-checksum-at-complete)). |
| `artifact_mismatch` | 422 | A client release names a file storage doesn't hold with that size and SHA-256. |
| `invalid_name` | 422 | A name that can't live in a path: empty, `.`/`..`, over 255 bytes, `/` or `\`, or a control character. |
| `invalid_modified_at` | 422 | A [client modified time](#client-modified-time) out of range or finer than a millisecond; `field: "modified_at"`. |
| `quota_exceeded` | 413 | A folder quota would be exceeded ([Governance](#governance-holds-retention-the-guard-access-reviews-storage)). |
| `invalid_range` | 416 | More than one byte range in one request. |
| `legal_hold`, `retention_period`, `writes_paused`, `managed` | 423 | Locked by a legal hold, a retention period, a paused account, a managed file's owner, or the service that manages a folder ([Managed folders](#managed-folders)). |
| `authorization_pending` | 428 | Mount linking: the person hasn't approved the code yet. |
| `rate_limited` | 429 | Too many requests; wait for `Retry-After` seconds when it is sent. |
| `internal` | 500 | A bug or an outage. Safe to retry reads; check a write's result before retrying it. |
| `not_configured`, `not_implemented` | 501 | The feature is off on this drive ([Managed files](#managed-files), governance settings), or the oEmbed `format` isn't JSON. |
| `access_unavailable` | 503 | the access decider (or the address search) can't be reached; try again. |
| `embedder_unavailable` | 503 | The search embedder is down for an operation that needs it. |
| `query_timeout` | 503 | A heavy tag read ran out of time: narrow it or try again ([Tags](#time-limits)). |
| `building` | 503 | A generated file is still being built; retry after `Retry-After`. |
| `publication_too_large` | 507 | A publication freeze would hold too many entries. |

Other shapes: `generated_write_recorded` (403) is a write into a generated
folder that was kept as a write-back ([Write-backs](#write-backs)); a
failed transform build is
502 `{"step": …, "error": "<text>"}`, without `message`. The databases
routes add `operation_id_reused` (409), `database_too_large` (413),
`not_a_database`, `sql_error`, `statement_timeout`, `statement_memory` and
`result_too_large` (422) ([Databases](#databases)).

### Errors a sync client should not retry

A desktop or sync client sees these for a reason that retrying the same
request won't change. Show the message, keep the local copy, and move on;
try again only after the change named in the last column (the [changes
feed](#changes-feed) or a listing shows it).

| Code | Status | Retry when |
| --- | --- | --- |
| `forbidden` | 403 | Your role changes (an `access_changed` reset, or the item's `can{}`). A read-only token never. |
| `sealed` | 403 | An admin unseals the folder (`sealed_folder`, when you can read it, says which). |
| `processing_not_allowed` | 403 | An admin gives the account `defer_processing` ([Deferred processing](#deferred-processing)), or you upload with `processing` normal. |
| `generated_write_recorded` | 403 | Never: the write was kept as a write-back for the integration. |
| `generated_no_versions` | 422 | Never with a `version`: a generated file has none. Read it without `version` and validate with its result ETag ([Generated files and runs](#generated-files-and-runs)). |
| `not_found` | 404 | Never for that id: the item is gone or no longer readable. Resync its folder. |
| `name_conflict` | 409 | You choose another name, or send `conflict: "rename"` / `"new_version"`. |
| `version_conflict` | 409 | You have merged with the current version and send its id as `base_version_id`. |
| `archived` | 409 | The original is restored from deep archive. |
| `upload_expired` | 410 | Never for that upload: start a new one. |
| `quota_exceeded` | 413 | Space is freed in that folder or the quota is raised. |
| `invalid`, `invalid_name`, `invalid_modified_at` | 422 | The request is changed (another name; without `modified_at` or within range). |
| `checksum_mismatch` | 422 | Never for that upload: delete it and upload the file again. |
| `legal_hold`, `retention_period` | 423 | The hold is released or the period ends. |
| `writes_paused` | 423 | An admin resumes your changes (`GET /api/v1/me`, `writes_paused_at`). |
| `managed` | 423 | The integration managing the file releases it. |
| `managed` with `managed_tree` | 423 (WebDAV 403) | The service managing the folder releases it, or someone who can manage the folder makes the change with `force` ([Managed folders](#managed-folders)). New versions of existing files are not refused. |

Do retry, with backoff: 409
`upload_incomplete` (send the missing parts), 429 `rate_limited`
(`Retry-After`), 500, and 503 (`access_unavailable`, `building`,
`query_timeout`, `embedder_unavailable`).

## Core shapes

```jsonc
// User
{ "id": "…", "email": "a@example.com", "name": "Ada", "is_staff": true,
  "base_role": "admin" | "member" | "guest",
  "capabilities": { "public_links": true, "upload_links": true, "api_access": true,
                    "webhooks": true, "mount": true, "manage_transforms": false,
                    "access_check": false,     // reserved for services (see Capabilities)
                    "manage_databases": false, // services only, see docs/databases.md
                    "managed_folders": false,  // services only, see "Managed folders"
                    "publish_client_releases": false },  // services only, see "Client releases"
  "last_seen_at": "…",
  "kind": "person" | "service",                // service: a service account
  "disabled_at": "…",                          // only when removed
  "writes_paused_at": "…",                     // only while changes are paused (read-only)
  "description": "…",                          // services only
  "guard_exempt": true }                       // services only, when trusted with bulk changes

// Node (folder, file or shortcut)
{ "id": "…", "parent_id": "…" | null, "kind": "folder" | "file" | "shortcut", "name": "Plans.pdf",
  "size": 12345, "mime": "application/pdf", "restricted": false,
  "created_at": "…", "updated_at": "…",
  "modified_at": "2026-11-24T03:15:07.123Z" | null,         // the client's own date (Client modified time)
  "created_by": { "id": "…", "name": "Ada" } | null,
  "current_version": { "id": "…", "number": 2, "size": 12345, "mime": "…",
                       "sha256": "…" | null, "created_at": "…",
                       "modified_at": "…" | null,
                       "checksum_state": "verified" | "claimed" | "mismatch" | null,
                       "processing": "deferred" | "none" } | null,  // absent for normal (Deferred processing)
  "role": "viewer" | "contributor" | "editor" | "manager",   // caller's effective role
  "can": { "read": true, "upload": true, "write": true, "delete": true,
           "share": true, "manage": true },
  "uri": "https://drive.example.com/n/<id>",                  // stable, survives rename/move
  "thumbnail": true,                                         // GET …/thumbnail will succeed
  "indexed": "pending" | "text" | "semantic" | "none",       // search status (coarse; older clients)
  "index_state": "pending" | "deferred" | "indexed" | "name_only" | "skipped" | "failed"
                 | "low_priority" | "not_processed",       // files only (Index state)
  "index_passages": 14,                                      // GET /nodes/{id} only: passages search can quote
  "trashed_at": "…" | null,
  "cover_id": "…" | null }                                   // a folder's custom cover (Folder covers)
// Present only when they apply: "auto_thumbnail", "thumbnail_from", "preview"
// (folders in listings), "target" (shortcuts), "geo", "managed",
// "tags" (at most 100), "archive", "sealed"/"sealed_at"/"sealed_by"/"sealed_via",
// "frozen"/"frozen_at", "publication"/"publication_state", "generated".
```

### Client modified time

`modified_at` is the date a client gives for a file or folder: the file's
own date on the machine it came from. `updated_at` stays the server's clock.

- **Format.** RFC 3339 in UTC with exactly three fractional digits,
  `"2026-11-24T03:15:07.123Z"`. Reads return exactly what was set. Input may
  carry an offset (the same instant is kept, written back in UTC) and at most
  three fractional digits: more is refused, never rounded. `null` = none.
- **Range.** Any time from `1601-01-01T00:00:00.000Z` to 10 minutes past the
  server's clock. Otherwise 422 `invalid_modified_at` with
  `field: "modified_at"`. On `POST /api/v1/uploads` that refusal comes before
  anything is created: retry without the field for a clean start.
- **Set** at upload start and at complete (`modified_at` in either body;
  complete's wins; it belongs to that version), on folder create
  (`POST /nodes/{id}/folders`), and by `PATCH /nodes/{id}` (whoever may rename
  it; `null` clears; refused in a sealed folder or on a managed file; emits
  `node.modified_at_set`; `updated_at` is unchanged). Files keep it per
  version: a node shows its current version's, `GET /nodes/{id}/versions`
  shows each one's, restoring a version brings its date back. Copies keep it.
- **WebDAV.** `getlastmodified` is `modified_at` when set (else
  `updated_at`), in whole seconds as that property is. Kept from what clients
  send: `PUT` with `X-OC-Mtime: <Unix seconds>` (answered
  `X-OC-MTime: accepted`), `PROPPATCH` of Windows' `Win32LastModifiedTime`
  (`urn:schemas-microsoft-com:`) or of `DAV:getlastmodified`. A time that
  can't be kept (out of range, or you may not edit the item) is dropped and
  the request still succeeds.
- **Not** used for ordering by server time, the changes feed, retention,
  legal holds, trash expiry or any access decision. It is the client's claim.

```jsonc

// Event (activity / audit)
{ "id": "…", "seq": 123, "type": "file.created", "routine": false,
  "actor": { "kind": "user" | "link" | "system" | "admin_override",
             "id": "…" | null, "name": "Ada" | null },
  "channel": "web" | "api" | "mcp" | "dav" | "link" | "mount" | "system",
  "node_id": "…" | null, "node_name": "Plans.pdf" | null,
  "data": { … type specific … },
  "client": { "ip": "…", "user_agent": "…" },
  "at": "…" }
```

Event types, by what they are about:

- **Files and folders:** `folder.created`, `file.created`, `file.updated` (new
  version), `file.downloaded`, `file.indexed`, `node.renamed`, `node.moved`,
  `node.copied`, `node.trashed`, `node.restored`, `node.purged`,
  `node.restricted`, `node.unrestricted`, `node.tagged`, `node.untagged`,
  `node.location_set`, `node.location_removed`, `node.managed`,
  `node.unmanaged`, `node.managed_override`, `folder.managed`,
  `folder.unmanaged`, `node.modified_at_set`,
  `file.checksum_verified`, `file.checksum_mismatch`, `shortcut.created`,
  `shortcut.retargeted`, `folder.sealed`, `folder.unsealed`,
  `folder.cover_set`, `folder.cover_removed`, `folder.auto_thumbnail_set`.
- **Sharing:** `access.granted`, `access.changed`, `access.revoked`,
  `access.expired`, `link.created`, `link.updated`, `link.revoked`,
  `link.used`, `link.password_failed`.
- **Tags and searches:** `tags.renamed`, `tags.deleted`,
  `saved_search.created`, `saved_search.updated`, `saved_search.deleted`.
- **Downloads:** `download.zip` (once per zip, `{files, bytes}`).
- **Integrations:** `webhook.created`, `webhook.deleted`, `token.created`,
  `token.revoked`, `device.linked`, `device.revoked`, `service.created`,
  `service.updated`, `transform.created`, `transform.updated`,
  `transform.deleted`, `transform.write_back`.
- **People and governance:** `auth.signed_in`, `user.invited`, `user.updated`,
  `user.removed`, `user.writes_paused`, `user.writes_resumed`,
  `group.created`, `group.updated`, `group.deleted`, `hold.placed`,
  `hold.released`, `folder.retention_set`, `folder.quota_set`,
  `folder.indexing_set`, `folder.archive_policy_set`, `archive.set`,
  `archive.cleared`, `archive.restore_requested`, `archive.restored`,
  `settings.updated`, `incident.opened`, `incident.updated`,
  `incident.resolved`, `access.reviewed`.

Routine events (stored, counted, hidden unless `include_routine=1`):
`folder.listed`, `file.previewed`, `search.performed`, `link.opened`, `link.used` for a view
rather than a download, and `script.run_started` (an action was run on the
folder, by the actor: `{run, script_id, version, action, binding_id}`, the
same however the run ends). Webhooks never send `folder.listed`,
`file.previewed`, `search.performed`, `file.indexed` or a routine
`script.*` event.

## Session

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/api/v1/config` | `{auth_mode: "dev"\|"oidc", public_base_url, embedder: bool, map: {style, style_dark, address_search: bool}, archive?: true, notifications?: true, viewers_disabled?: [string]}`; no auth (`archive` only when archive tiers are on; `notifications` only when [notifications](#notifications) are on; `viewers_disabled` lists the web app's file viewers the operator switched off with `DRIVE_VIEWERS_DISABLED`, comma-separated viewer ids such as `drive.project`) |
| GET | `/api/v1/me` | `{user: User, root_id}`: the caller's own account, with every capability it has (`user.capabilities`, names and booleans; a service sees what an admin granted it, from any of its tokens) and `root_id`, the token's folder when it is limited to one. Nothing about any other account |
| GET | `/api/v1/dev/users` | dev mode only: seeded people to sign in as |
| POST | `/api/v1/dev/login` | dev mode only: `{user_id}` → sets cookie |
| GET | `/auth/login` | OIDC mode: redirect to the configured OpenID Connect provider |
| GET | `/auth/callback` | OIDC mode: the redirect URI to register with the provider |
| POST | `/api/v1/logout` | |

## Nodes

| Method | Path | Body / query | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/nodes/{id}` | `publication?` | `{node, path: [{id,name}]}` — `path` is root→parent, only segments the caller may read (others shown as `{id:null,name:"…"}`) |
| GET | `/api/v1/nodes/{id}/children` | `sort=name\|updated\|size`, `order=asc\|desc`, `cursor`, `limit` (default 200, at most 500; above that, 200), `publication?` | page of Node; folders first |
| POST | `/api/v1/nodes/{id}/folders` | `{name, conflict?, modified_at?}` (`fail` or `rename`; also `?conflict=`; [modified_at](#client-modified-time)) | Node (201); 409 `name_conflict` when taken and `conflict` isn't `rename` |
| PATCH | `/api/v1/nodes/{id}` | `{name?, parent_id?, restricted?, managed?, managed_tree?, managed_tree_message?, force?, modified_at?}` | Node. `modified_at` sets or (`null`) clears the [client modified time](#client-modified-time) (contents, not structure: allowed inside a managed folder); `managed` claims or releases a file for the calling token ([Managed files](#managed-files)); `managed_tree` claims or releases a folder's structure for the calling service, `managed_tree_message` sets its note ([Managed folders](#managed-folders)); `force: true` overrides the integration or service that manages it |
| PUT | `/api/v1/nodes/{id}/target` | `{target_id}` | Node — re-point a shortcut in place (see Shortcuts) |
| POST | `/api/v1/nodes/{id}/copy` | `{parent_id, name?, conflict?}` | 201 `{node, folders, files, shortcuts, bytes}` — copy a file, shortcut or folder with its contents; `Idempotency-Key` header; streamed with `Accept: application/x-ndjson` (see Copy) |
| GET | `/api/v1/copy-requests/{key}` | | `{state, result}` — what became of the caller's copy sent with that `Idempotency-Key`: `done` (with the copy's result), `running` or `none`; never starts a copy (see Copy) |
| DELETE | `/api/v1/nodes/{id}` | | 204, moves subtree to trash |
| POST | `/api/v1/nodes/{id}/restore` | | Node |
| POST | `/api/v1/nodes/{id}/seal` | | 204, seal a folder |
| DELETE | `/api/v1/nodes/{id}/seal` | | 204, interactive admin cookie session, remove this folder’s seal |
| GET | `/api/v1/trash` | | trashed Node the caller can manage, newest 500, not paged |
| DELETE | `/api/v1/trash/{id}` | | 204, permanent (manager or admin) |
| GET | `/api/v1/nodes/{id}/content` | `version`, `disposition=inline\|attachment`, `publication?`, `redirect=0` | 302 → short-lived signed S3 URL; with `redirect=0`, 200 `{url}` instead. HEAD answers like `…/download` (headers, no redirect) |
| GET | `/api/v1/nodes/{id}/thumbnail` | `redirect=0` | 302 → signed URL (or `{url}`), or 404 |
| GET | `/api/v1/nodes/{id}/derivatives` | `version?` | `{version_id, items, pages, metadata}`, see Previews |
| GET | `/api/v1/nodes/{id}/derivatives/{kind}` | `version?` | 302 → signed URL; 202 while a PDF page is drawn; 404 |
| GET | `/api/v1/nodes/{id}/versions` | | `{items: Version[]}` |
| GET | `/api/v1/nodes/{id}/text` | `version` | `{chunks: [{ordinal, modality, locator, content}]}` |
| GET | `/api/v1/nodes/{id}/activity` | `cursor`, `include_routine`, `limit` | page of Event (needs read). On a folder, only events on items the caller can read themselves (an admin reads all); each page looks at no more than the newest `limit` × 10 events (at most 2,000), so a page can come back short, even empty, with a `next_cursor`: keep paging until it is null |
| GET | `/api/v1/shared` | | Node shared directly with the caller whose parent they can't read, up to 500, not paged |
| GET | `/api/v1/recent` | | the 50 most recently changed files the caller can read, not paged |
| GET | `/api/v1/resolve` | `uri` or `path` | Node — resolves a stable URI or a `/a/b/c` path. Folder shortcuts on the way are followed; a path that ends at a shortcut returns the shortcut itself, never its target (continue the path to reach what is inside) |
| POST | `/api/v1/index-states` | body `{ids: [file id…]}`, at most 500 | `{items: [{id, index_state, indexed}]}` for the files among `ids` the caller can read (others, folders and trashed items are left out). What a listing polls for its rows still being read (`pending`, `deferred`) instead of listing the folder again; read-only tokens may send it |
| GET | `/api/v1/files/{folder}/{path…}` | — | 302 to the file's bytes (as `/nodes/{id}/content`: presigned, Range works, audited as `file.previewed`), found by path below a readable folder, one URL-encoded name per segment. For readers that compose relative references onto URLs (a USD stage's `../props/x.usd`). Missing, unreadable, a folder, trashed, `.`/`..` or an encoded `/` are all 404 `not_found`. No HEAD: probe with `Range: bytes=0-0` |
| GET | `/api/v1/files/n/{folder_id}/{relative_path…}` | — | Same file response below a readable folder id. Paths can traverse folder shortcuts and generated directories. A shortcut requires the reader's own access to its target. |

Name conflicts: uploads take `conflict=fail|rename|new_version` and folder
creates take `fail|rename` (default `fail` → 409 `name_conflict`). `rename`
produces `name (1).ext`.

### Copy

`POST /api/v1/nodes/{id}/copy` `{parent_id, name?, conflict?}` copies a file, a
shortcut, or a folder with everything in it into the folder `parent_id`, as
new items owned by the caller. `name` defaults to the original's; `conflict`
is `fail` (default, 409 when the name is taken there) or `rename` (`name (1)`).
The answer is 201 `{node, folders, files, shortcuts, bytes}`: the new top item
and what was made, the top item included. One `node.copied` event is logged on
the new top item (`from_id`, `parent_id`, the counts); the items inside get no
events of their own.

- **Streamed progress.** With `Accept: application/x-ndjson`, refusals found
  while checking are still ordinary error answers, but once the copy starts
  the answer is 200 with JSON lines: `{"type":"start","items","files","bytes"}`,
  then `{"type":"progress","files","bytes"}` as files finish (at least one
  line every 15 s, so proxies keep the request open), and last either
  `{"type":"done","result":{node, folders, files, shortcuts, bytes}}` or
  `{"type":"error","status","error","message"}` with what the plain answer's
  status and body would have been. Closing the request while the bytes are
  copying stops the copy and undoes it; once they are copied the rows are
  written whether or not the request is still open (a stop then is too
  late, and the copy is made). The web app always uses this form, and API
  clients should send `Accept: application/x-ndjson` for anything large:
  without it nothing is sent until the copy is done, which can be longer
  than a proxy waits.
- **Idempotency.** An `Idempotency-Key` header (up to 200 characters, one per
  user action) is remembered for a day with the copy's result: a repeat by
  the same person with the same key gets the first result (201, header
  `Idempotent-Replayed: true`, or a `done` line) instead of a second copy. The
  same key with a different copy (another source, destination, name or
  conflict) is 422; while the first is still running, 409. A request that
  fails leaves its key free to retry. A running copy keeps its key alive
  every 5 s; one whose process died (a crash, a deploy) stops doing so and
  after 30 s a retry with the key starts a fresh copy, the dead one's
  objects going to the chore below. `GET /api/v1/copy-requests/{key}` says
  what became of a copy without starting one: the web app asks it after
  Stop, to say whether the copy had already been made.
- **Names.** With `conflict: rename` the top item's free name is settled in
  the transaction that writes the rows; when another writer takes that name
  first, the next free one is used, so a rename copy never answers 409 for a
  name after copying. With `fail`, a name taken while the bytes copied is 409
  and nothing is left behind.

- **What is copied.** Real files and folders, walked through the drive's own
  tree. Generated (transform) folders and files are computed when listed and
  are never copied; a copy placed under a transform rule gets its own
  generated folders from that rule. Each file gets its current bytes only,
  as version 1, copied inside storage (no bytes pass through the API) to an
  object of its own, so purging the original never affects the copy. Each
  copied file is queued for previews and search like an upload. Shortcuts
  are copied as shortcuts to the same targets and never followed, so a
  folder holding a shortcut back to an enclosing folder copies and ends (a
  shortcut pointing inside the copied folder still points at the original
  item); a shortcut whose target was deleted forever is copied broken. Uploads still in flight are left out.
- **What is not copied.** Older versions, tags (as WebDAV COPY: inherited
  folder tags still apply at the destination), direct grants and the
  `restricted` flag (the copy takes the access of its destination), share and
  upload links, pins, covers, locations, managed-file ownership, seals and
  freezes (the copy is neither sealed nor frozen), and transform rules
  anchored inside the folder. A person copying a folder into a folder they
  don't manage becomes the copy's manager, as when creating a folder (a
  service account never does).
- **Permission.** Read, with the caller's own access, on everything copied:
  if anything in the folder is unreadable to them the whole copy is refused
  (403), and an admin's override of a restricted area doesn't count, as with
  zip downloads. The access has to last: read that comes only from
  grants with an expiry refuses the copy (403, naming the item), so lent
  access never becomes a permanent copy. This errs on refusing: a person
  whose read comes from both a lasting and an expiring grant can copy, but
  one whose lasting grant gives no read can't, whatever the expiring one
  says. A shortcut inside whose target the caller can't open, or whose
  target is in the trash, also refuses the copy (403, naming the shortcut).
  The caller needs add rights (`can.upload`) on `parent_id` with their own
  access.
- **Refusals.** `parent_id` missing, not a folder, the folder itself or a
  folder inside it, or the drive root as the source: 422. A destination inside
  a sealed folder: 403. A generated source or destination: 403. Deep-archived
  files: 409 `archived` with `archived_files`. Destination quotas count the
  copied bytes (413). Shortcuts are never checked for loops: what they point
  at decides nothing (see Shortcuts).
- **Checked again on commit.** The objects are copied before the rows are
  written. The transaction that writes them first share-locks every row the
  access checks read: the items copied, the destination, each shortcut's
  target and every folder above them (in the order sealing uses: folders
  from the top down, then the rest), the caller's group memberships, the
  grants on those folders that could apply to the caller, and the copied
  versions. It writes the rows, and last, just before COMMIT, checks again
  the destination (still a folder the caller may add to, not sealed, not in
  the trash), every item (still there, out of the trash, readable with
  lasting own access, its copied version still there) and every shortcut
  target. A restriction, revoke, group removal, trash, purge, move or seal
  made while the bytes copied fails the copy (403, 404 or 409) and the
  copied objects are deleted; one made while the transaction runs waits for
  it to commit. What is not locked: the caller's staff status and admin role
  are as at the start of the request, as for every request, and a grant
  added meanwhile can only widen access. A deadlock or serialization failure
  writes the rows again (up to three times; the bytes aren't copied again).
- **Size.** One request copies at most 1,000 items and 20 GiB (422 beyond
  either; the message states both caps). The objects are copied first, eight
  at a time, then the rows are written in one transaction of a handful of
  statements whatever the size (about 0.2 s for 1,000 items on a laptop),
  bounded at 2 minutes. If it surely rolled back the copied objects are
  deleted, except any a version uses; if COMMIT's answer is lost the drive
  looks for the copy, and when it can't tell, leaves the objects to the
  chore. Each destination key is recorded before storage writes it and
  forgotten in the commit, so objects left by a process that stopped
  mid-copy are deleted by a chore after 6 hours (never one a version
  holds). The drive has no background job for copies.

### Sealed folders

An admin or a folder manager with `manage_transforms` can seal a folder, including through a writable token scoped to that folder. Attempting to seal a parentless folder, including the drive root, returns 422. Unsealing requires an admin signed in with an interactive cookie session. API, MCP and mount-device bearer tokens receive 403, including tokens belonging to admins. Both endpoints honor paused writes.

Each change records one audit event, `folder.sealed` or `folder.unsealed`, with the actor and the folder’s then-current `name` and absolute `path`. Unseal also records the original sealer’s user ID (`sealed_by`) and timestamp (`sealed_at`). Repeating either request is idempotent. Removing one seal preserves any independent ancestor or descendant seal.

Drive nodes and MCP items return `"sealed": true` when the node itself or any ancestor is sealed. A drive node for a folder sealed itself adds `sealed_at` and `sealed_by` (`{id, name}`). A node below a sealed folder (including one with a seal of its own) adds `sealed_via: {id, name}`, the nearest sealed folder above it, when the caller can open that folder (not to someone whose grant or token starts below it, nor on share links). They come from the same query as the node; a folder listing looks up its parent's seal once per page. Mount entries in the subtree advertise `writable: false` and `can_upload: false`. Sealed nodes report `can.upload: false` and `can.delete: false`. Drive clients use `sealed` to hide structural actions. Editors retain `can.write` for metadata such as tags and locations.

| Operation | Effect of a seal |
| --- | --- |
| Folder and shortcut creation, and copies | Refused anywhere inside, as is copying anything into the seal (copying a sealed folder elsewhere is allowed; the copy isn't sealed). A shortcut in a writable folder may point to a sealed item. The seal protects the shortcut’s stored target when the shortcut is inside the seal: re-pointing it (`PUT /api/v1/nodes/{id}/target`) is refused. |
| Rename and move | Refused on the sealed folder and its descendants, and for moves into it. An ancestor can move or be renamed, carrying the seal to its new path. Moving or restricting an ancestor can hide sealed content from readers without changing that content. |
| Trash, restore from trash, purge and automatic purge | Refused inside the seal. A recursive operation on an ancestor that would trash, restore or remove a sealed subtree is also refused. The error names the blocking folder when the caller can read it. Bulk restore applies the same checks per item. |
| Uploads, replacement and version restore | Refused, including resumed uploads, fresh part URLs, and completion of transfers started before sealing. A pending upload can still be inspected, cancelled or reaped. A retry of an already published completion returns its existing result. |
| Mount uploads and MCP writes | Mount clients use the ordinary upload endpoints. MCP `create_folder`, `write_text_file`, `move_item`, `rename_item` and `trash_item` enforce the same rules. |
| WebDAV | PUT, MKCOL, DELETE, MOVE in or out, COPY into the seal, PROPPATCH and write-lock creation or refresh are refused. UNLOCK can release a prior lock. Reading or copying a file out to a writable folder is allowed. |
| Covers and automatic thumbnails | Setting, replacing or removing a folder cover and changing its automatic-thumbnail setting are refused. |
| Share links | View and download links can be created, edited or revoked. An upload link cannot be created or edited, and an existing upload link stops accepting files while sealed. It can still be revoked. |
| Other metadata | Tags (including bulk and inherited tags), pins and locations keep their usual permissions. Comments are permitted by the seal policy. This API version has no comment endpoint. Grants, access restrictions, managed-file ownership, webhooks, legal holds, archive tier changes and storage policies keep their usual permissions. |

A refused structural write returns 403. Managed-file force and admin override cannot bypass a seal. Seal events and refused writes do not count as new versions, renames or deletes for the mass-change guard. Sealing protects the real drive tree. A transform freeze is a separate operation.

During upgrade, sealing returns 409 if a small pre-upgrade version in the subtree completed within the last hour and could still have an outstanding unconditional storage PUT. Retry after the ticket window closes. New single-file tickets use create-only PUTs and support immediate sealing. Upload clients must send all headers returned in the ticket, including `If-None-Match: *` for create-only uploads. Third-party clients that drop those headers will fail.

Archive policies can still move sealed bytes to archive storage. To keep the bytes online, configure the folder’s storage policy or a matching transform binding’s `never_archive` setting.

### Version restore

`POST /api/v1/nodes/{id}/versions/{version_id}/restore` → Node. Needs write on the
file. Makes a **new** current version whose bytes are the chosen old version's
(no copy: versions share the stored object). History stays linear; emits
`file.updated` with `data.restored_from: {version_id, number}`. Re-indexes.

Old versions download with the existing `GET /api/v1/nodes/{id}/content?version=<version_id|number>`.

### Shortcuts (symlinks)

A node of `kind: "shortcut"` points at another file or folder. It grants
nothing: following it needs the caller's own access to the target.

| | |
|---|---|
| `POST /api/v1/nodes/{parent}/shortcuts` `{target_id, name?, conflict?}` | 201 node. Needs upload rights on `parent` and the caller's own read access to the target (an admin override doesn't count). `name` defaults to the target's; `conflict: "rename"` picks a free name. A shortcut to a shortcut points at its final target, so chains can't form. The drive root can't be a target (422), nor a broken shortcut (422). A folder holding the new shortcut can be (a way back to an enclosing folder): readers stop on shortcut loops, so no loop check is made, and what other shortcuts point at never decides an answer. |
| `PUT /api/v1/nodes/{id}/target` `{target_id}` | 200 node: **re-point** the shortcut `id` in place. Same node id, name and folder, changed in one transaction, so a path through it reaches the old target or the new one and never nothing (moving a publication's `current`). Needs what creating the shortcut in its folder needs (upload rights on the folder, the caller's own read access to the new target) plus edit rights on the shortcut (`can.write`: a contributor only on their own). A shortcut as the target means its final target. 422 for: not a shortcut, a broken shortcut as the target, the shortcut itself, the drive root, or a target in the trash. A folder holding the shortcut is fine, as when creating one: there is no loop check. 404 for a target the caller can't read. 403 inside a sealed folder (a shortcut outside a seal may point into one). Pointing at the current target again changes nothing. Logged as `shortcut.retargeted` with `from_target_id` and `to_target_id`; activity, the audit log and MCP add `from_name` / `to_name` only for a viewer who can open that target with their own access, and webhooks carry the ids only. |
| `GET /api/v1/nodes/{id}/shortcuts` | `{items: Node[], next_cursor: null}`: the live shortcuts pointing at `id` that the caller can read, by name, at most 500 (not paged). Needs read access to `id`. |

On a shortcut node, `target` is the full target node as the caller sees it
(with `can`, `current_version`, `thumbnail`, `cover_id`, and `preview` for
folders in listings). `target` is **absent** when the shortcut is broken: the
target is in the trash, was deleted forever, or the caller can't read it.
These cases look the same on purpose. A target reachable only through an
admin's restricted-area override also counts as absent.

- Listings sort folder shortcuts with the folders.
- Shortcuts rename, move, trash, restore and purge like any node, and can be
  re-pointed (`PUT …/target`, above). Trashing
  the target breaks the shortcut and restoring it mends it; deleting the
  target forever breaks it for good (`target_id` set to null).
- They have no content (download/content/zip → 422 for a lone shortcut) and
  can't be shared, linked, pinned or restricted (422). Zips, search, public
  links and "Shared with me" skip them, so nothing follows a shortcut
  recursively.
- Mount manifest: an entry with `kind: "shortcut"` and `target` set to the
  target's path in the same manifest; the client makes a symlink. Shortcuts
  whose target isn't mounted are left out.

### Folder covers

| | |
|---|---|
| `GET /api/v1/nodes/{id}/cover` | 302 to a signed URL (`?redirect=0` → JSON). 404 when none. Anyone who can see the folder can see its cover. |
| `PUT /api/v1/nodes/{id}/cover` (image body) | Sets the cover from the request body: JPEG, PNG, WebP or GIF, judged by its bytes (SVG refused), at most 8 MB. The web app scales images to 1024 px first. Returns the node. |
| `PUT /api/v1/nodes/{id}/cover` `{"from_id": file}` | Uses an image file's thumbnail (512 px) as the cover. The bytes are copied, so the cover outlives the file. Needs the caller's own access to the file. 422 when it has no thumbnail yet. |
| `DELETE /api/v1/nodes/{id}/cover` | 204. Back to the automatic preview mosaic. |

Changing a cover needs the same right as renaming the folder (`can.write`).
Every folder node has `cover_id` (null when none). It changes with each new
cover, so use it to bust caches: `…/cover?c=<cover_id>`. Events:
`folder.cover_set`, `folder.cover_removed`, `shortcut.created`.

**thumbnail.png.** A folder with no custom cover uses a `thumbnail.png` inside
it (else `thumbnail.jpg`, `.jpeg`, `.webp`; any letter case) once that file has
a thumbnail of its own. The same picture stands in for files in that folder
that have no preview (a USD, a DWG, a video still processing). Nodes carry
`thumbnail_from: {id, version_id}` when this applies and the caller can read
the picture: fetch it with `GET /api/v1/nodes/{id}/thumbnail?v=<version_id>`.
Folders carry `auto_thumbnail` (default `true`);
`PUT /api/v1/nodes/{id}/auto-thumbnail {"enabled": false}` turns it off for
that folder (`can.write`; event `folder.auto_thumbnail_set`).

### Folder previews

Folders in children listings (`GET /api/v1/nodes/{id}/children`) carry
`preview: [{id, version_id}]`: up to 4 files directly inside that have a
thumbnail and that the caller can read, newest first (`[]` when none). Render
each with `/api/v1/nodes/{id}/thumbnail?v={version_id}`. Other listings omit it.

## Uploads (browser → S3 directly)

Files up to **5 TiB** (S3's per-object limit). Uploads are resumable: after a
failure, a retry, a page reload or a closed laptop, choosing the same file
again carries on from the parts storage already holds.

1. `POST /api/v1/uploads` `{parent_id, name, size, mime, conflict?, base_version_id?, fingerprint?, modified_at?, processing?}` → 201
   ```jsonc
   { "upload_id": "…", "node_id": "…", "version_id": "…",
     "name": "a (2).txt",                  // the name the file will get (differs after conflict: rename)
     "method": "single" | "multipart",
     "url": "https://drive-s3…",          // single: PUT the whole body here
     "headers": { "Content-Type": "…", "If-None-Match": "*" },
     "part_size": 16777216,                 // multipart: fixed for this upload
     "part_count": 3,
     "parts": [{ "number": 1, "url": "…" }, …], // the first ≤32 MISSING parts
     "uploaded": [{ "number": 2, "etag": "…", "size": 16777216 }], // a resume
     "resumed": false,
     "processing": "normal" | "deferred" | "none", // what was asked (a resume keeps the first start's)
     "expires_at": "…" }                    // resumable until (7 days)
   ```
   - Files ≤ 32 MiB are `single`. Larger are multipart with parts of
     `max(16 MiB, size/10,000 rounded up to a MiB)`: 16 MiB up to ~156 GiB,
     525 MiB at 5 TiB. Clients must use the `part_size` they're given.
   - `fingerprint` (≤ 200 chars, opaque; the web app sends
     `v1|name|size|lastModified`): starting again with the same parent, size and
     fingerprint returns the caller's unfinished upload with `resumed: true`.
   - For a single PUT send every returned header. Storage creates the object once. A retry returning 412 means the object already exists and the client can proceed to completion, which verifies its size.
   - `conflict`: `fail` (the default: 409 when the name is taken), `rename`
     (a free name like `a (2).txt`), or `new_version` (a new version of the
     file with that name). With `new_version`, `base_version_id` makes the
     save conditional ("replace only if the current version is still X"):
     409 `version_conflict` when the file's current version is another one,
     checked when the upload starts and again when it completes, so a save
     that finished in between is never overwritten (the stale upload stays
     unfinished: delete it, or start again from the new version). Any token
     that can write the file may use it (personal, service, folder-scoped);
     the drive app's saves do.
   - `processing` (`normal`, the default, `deferred` or `none`): how soon the
     drive previews and indexes the file. Needs the `defer_processing`
     capability; see [Deferred processing](#deferred-processing).
2. Client PUTs the missing parts. Signed URLs last 1 h; for more parts or a
   refused/expired URL (403):
   `POST /api/v1/uploads/{id}/parts` `{numbers: [1..100 part numbers]}` → `{parts: [{number, url}]}`.
3. `POST /api/v1/uploads/{id}/complete` `{parts?: [{number, etag}], modified_at?, sha256?}` → Node.
   `modified_at` ([client modified time](#client-modified-time)) wins over the start's;
   `sha256`: see [Client checksum at complete](#client-checksum-at-complete).
   Storage's own part list is the source of truth: `parts` is optional and only
   cross-checked. Every part must be present at its exact length, else
   `409 upload_incomplete` (message names the first missing parts: send them and
   complete again). A single upload whose object isn't stored, or is a
   different size, is `422 invalid` ("the file hasn't been uploaded yet",
   "uploaded N bytes, expected M"). `409 version_conflict` as above.
   `410 upload_expired` means start again. Completing twice is
   safe (returns the same node). Tags sent at the start that a rule or the cap
   refuses now leave the file untagged and add `tags_refused` (see
   [Tags › Uploads](#uploads)). Then the version is ready, `file.created` /
   `file.updated` is emitted and the worker checksums (sha256 + crc32) and indexes it.
4. `DELETE /api/v1/uploads/{id}` aborts (204).

| Method | Path | Result |
| --- | --- | --- |
| GET | `/api/v1/uploads` | the caller's unfinished uploads `{items: [UploadStatus]}` (newest first) |
| POST | `/api/v1/uploads/check` | body `{files: [{parent_id, name, size, fingerprint?, sha256?, modified_at?}], mtime_hint?}`, at most 1,000 files in at most 200 distinct folders (422 beyond either), and at most `PublicRatePerMin` (120) calls a minute per person (429 with `Retry-After` beyond) → `{items: [{state, id?, same_size?, evidence?, probable?}]}` in the order asked. `present`: a readable file by that name whose current version has this size and the same fingerprint (as sent to `POST /uploads`) or SHA-256 (`evidence`: `fingerprint` or `sha256`; a SHA-256 counts only once the server has it from the bytes or verified it at complete, never a mere claim): nothing to send. With `mtime_hint: true`, a `different` file of the same size whose [client modified time](#client-modified-time) equals the one sent also says `probable: true`: a hint, not proof (identical means a checksum). `different`: a readable item by that name not known to be this file (`same_size` when only the size matches). `absent`: nothing readable by that name. Every `parent_id` must allow the caller to upload (else 403/404 for the whole call). Identical bytes elsewhere are not reported. See [guide](guide-files.md#skip-files-that-are-already-there) |
| GET | `/api/v1/uploads/{id}` | `UploadStatus`: `{upload_id, node_id, parent_id, name, size, mime, method, part_size, part_count, uploaded: [{number, etag, size}], uploaded_bytes, fingerprint, processing, created_at, expires_at}` (`processing` only when not normal) |

Unfinished uploads are reaped after 7 days; the bucket's
`AbortIncompleteMultipartUpload` rule (8 days) is the backstop.

### Client checksum at complete

`POST /api/v1/uploads/{id}/complete` takes an optional `sha256` (64 hex
digits, any case) of the bytes the client sent. Its fate is the version's
`checksum_state`:

| `checksum_state` | When |
| --- | --- |
| `null` | No `sha256` was sent. `sha256` is then the server's own, once the worker has read the file. |
| `verified` | The stored bytes have that SHA-256. A single-PUT upload (up to 32 MiB) is read back in full before it is published; a multipart one when the worker reads it (`file.checksum_verified`). |
| `claimed` | Multipart, not yet read by the worker. The claim is not `sha256` and is never evidence. |
| `mismatch` | The bytes differ. A single-PUT upload is refused before publishing: 422 `checksum_mismatch` with `field: "sha256"` and `stored_sha256` (the hash of what storage holds); the upload stays unfinished, and the object can't be overwritten, so delete it and start again. A multipart upload was already published: the worker sets `mismatch` and emits `file.checksum_mismatch` (not routine). Completing anyway without `sha256` publishes with `mismatch`. |

**From `claimed` to `verified` or `mismatch`.** Complete queues a `checksum`
job for a claimed upload, and the worker takes it before anything else
waiting in its queue (indexing, previews, transcripts), so it doesn't wait
behind a backlog: it starts once a worker thread is free (at most the job
running there now; production runs two threads) and then reads the whole
object, about a minute per 10 GB at the storage's usual speed. It settles the
claim in the trash too. The state and its event change together, once (a
retried job settles nothing again), and the [changes feed](#changes-feed)
shows the file again with its new `current_version.checksum_state`:

- `verified`: the drive holds exactly what you sent. A client keeping a
  local copy until then may free it.
- `mismatch`: the drive holds other bytes than you sent. Do **not** free your
  copy: upload the file again (a new upload makes a new version), and keep
  the copy until that one is `verified`.
- Still `claimed`: keep your copy. It stays `claimed` only while the job
  waits or retries, or when the original was archived to deep storage before
  it ran (it is settled once readable again).

Storage can't vouch for a checksum itself here (uploads are presigned PUTs
without checksum headers), so the drive reads the bytes. `sha256` on a
version is only ever the server's own or a verified claim, and the upload
pre-check counts only that.

A part `PUT` answered 404 `NoSuchUpload` means the upload was completed or
aborted by another client: `…/complete` returns the file when it was
completed, and 404/410 when it is gone (start again).

### Deferred processing

After an upload completes, the drive's worker reads the file: checksum,
thumbnail and previews, text and metadata, then search vectors, video frames
and transcripts. One worker serves the whole drive, so thousands of files
landing at once (rendered frames, a scan export) would hold up everyone
else's previews for hours. An uploader can say, per upload, how soon that
work should happen:

| `processing` | What the drive does |
| --- | --- |
| `normal` (default) | Queued at once, as before. |
| `deferred` | Queued at low priority: done only when nothing else is waiting, a few at a time, and only once uploads into the same folder have been quiet for a while (default 15 minutes), so a batch of frames is processed together after it lands. If uploads into a folder never stop, its oldest waiting file is processed after at most 6 hours anyway, still a few at a time. The file's `index_state` is `low_priority` meanwhile. |
| `none` | Nothing is queued. The file is processed when a person opens it, or when someone who can edit it asks (below), once, at normal priority. `index_state` is `not_processed` until then. |

Either way the file is stored, listed, downloadable, shareable, versioned and
found by its name at once; only its previews, text and search inside it wait.
The choice belongs to the version: `current_version.processing` says
`deferred` or `none` (absent for normal), a later version takes its own
upload's value, and a copy keeps its source's. Restoring an old version and
WebDAV or mount writes are normal.

**Who may.** `deferred` and `none` need the `defer_processing`
[capability](#capabilities) (people or services; admins turn it on).
Without it the upload start is refused with 403 `processing_not_allowed`, so
an integration learns at once that its hint isn't honoured; it is never
silently treated as normal. Any other value is 422 `invalid` with
`field: "processing"`.

**Opening moves it up.** When a signed-in person asks for a waiting file's
pictures (`GET …/derivatives`, `…/derivatives/{kind}`, `…/thumbnail`), its
work moves to normal priority at once. Services, share-link visitors and
listings trigger nothing, so a script or a folder view of thousands of frames
can't refill the queue. At most 32 such requests wait at once, drive-wide;
beyond that a view simply shows the placeholder and tries again later.

| Method | Path | Result |
| --- | --- | --- |
| POST | `/api/v1/nodes/{id}/process` | Has a file's deferred or skipped processing done now (editors and above). → `{id, index_state, indexed}`. Nothing waiting is not an error (the same answer). 422 for a folder or shortcut; 429 `rate_limited` while 32 on-request jobs already wait. |

**Checksums and duplicates.** A `sha256` sent at complete is settled exactly
as for a normal upload ([above](#client-checksum-at-complete)): verified
before publishing for a single PUT (up to 32 MiB, no worker job at all), or
by its own checksum job that goes ahead of everything else for a multipart
upload, whatever `processing` says. A `none` file uploaded without a
`sha256` has no server hash until it is processed, so
[duplicate checks](guide-files.md#skip-files-that-are-already-there) and similar-file search
find it only then.

**What else waits.** Search finds a waiting file by name only; transforms
read the file itself, so a generated folder builds from a `none` file as from
any other (building doesn't process it). Notifications, the
[changes feed](#changes-feed), trash, restore and share links behave as for
any file; moving a file up makes no change event.

## Downloads (resumable)

| Method | Path | Result |
| --- | --- | --- |
| GET/HEAD | `/api/v1/nodes/{id}/download?version=&publication=` | the bytes, through the API, `Content-Disposition: attachment` |
| GET/HEAD | `/api/public/links/{token}/download?node_id=` | download-mode links |

A stable URL (no signature to expire), access-checked on every request. One
byte range per request (`206`; more than one is `416 invalid_range`), a
strong `ETag` fixed for the version (`"v-<version id>"`; the sha256 arrives
later as `Repr-Digest`), `If-None-Match` with that ETag answers `304`, and
`If-Range`, so browsers resume an
interrupted download however long it takes. Only the first request of a
download (no range, or from byte 0) is audited (`file.downloaded`, or
`link.used` + a link use). `GET …/content` remains for inline previews
(302 to a short-lived signed URL).

`Content-Type` is the file's own type when it is passive (images other than
SVG, audio, video, PDF, plain text, JSON) and `application/octet-stream`
otherwise (HTML, SVG, scripts, anything unknown), always with
`X-Content-Type-Options: nosniff`, the sandbox CSP and the attachment.
Generated files say the type their provider declared, or, when it declared
none (or octet-stream), the type of their name's extension; the same type
is their `mime` in listings and is what `/files/n/…`, `…/content` and
WebDAV serve.

### Zip download

| Method | Path | Result |
| --- | --- | --- |
| GET | `/api/v1/nodes/{id}/zip?name=<zip name>` | folder → streamed `application/zip`, `Content-Disposition: attachment; filename="<name>.zip"` (the folder's name unless `name` is given) |
| GET | `/api/v1/zip?ids=<id>,<id>…&name=<zip name>` | several items (files and/or folders) in one zip |
| GET | `/api/public/links/{token}/zip?folder_id=` | download-mode folder links only |

- Only items the caller can read are included, at their current version; a
  subtree under a folder the caller can't open is left out entirely (names never
  leak). Trashed items are excluded.
- Limits: 20,000 files and 1 TiB per zip → `422 invalid` *before* streaming starts.
- Entries are stored (no compression); Zip64 when needed; times are the items'
  own (the same folder zips to the same bytes).
- **Exact and resumable** once every file's crc32 is known (the worker computes
  it shortly after upload): exact `Content-Length`, `Accept-Ranges: bytes`, an
  `ETag` over the archive's contents, one range per request and `If-Range` (a
  changed folder is sent whole). Until then the zip streams with no length and
  can't resume.
- Emits `download.zip` (significant) with `{files, bytes}`, once per download
  (not for resumed ranges).
- Browsers should navigate to the URL (a plain `<a href download>`), not fetch it.

## Previews and file metadata

The worker makes more than thumbnails (`worker/README.md` has the formats):

| kind | mime | what |
| --- | --- | --- |
| `thumbnail` | image/webp | max 512 px; also behind `GET …/thumbnail` |
| `preview` | image/webp | max 2048 px, for files the browser can't show: HEIC/HEIF, TIFF, camera raw, DXF/DWG plans, point clouds (top-down), Revit, USD and glTF models (an isometric render; a big Revit project's stored picture) |
| `poster` | image/webp | videos: a frame about a second in, max 1280 px; the player's still and the link card's image |
| `page-N` | image/webp | PDF page N, max 512 px. The first 24 are drawn at upload |
| `frame-S` | image/webp | videos: the still of the shot starting S seconds in, max 320 px; a video search passage's `locator.frame` names it |
| `model` | model/gltf-binary | a GLB copy for the browser's 3D viewer, of USD files and Revit families and projects (quantized with KHR_mesh_quantization; a project keeps one node per element, up to 1,500 elements), up to 200 MB. glTF files are viewed as they are |
| `metadata` | application/json | what the worker read from the file, plus `preview: "ready" \| "none"` and a `note` saying why not |

`GET /api/v1/nodes/{id}/derivatives?version=` (current version by default):

```jsonc
{ "version_id": "…",
  "items": [{ "kind": "metadata", "mime": "application/json", "size": 312 },
            { "kind": "thumbnail", "mime": "image/webp", "size": 20481 }],
  "pages": [1, 2, …, 24],          // PDF pages with a page-N image so far
  "frames": [0, 12, 31],           // video shots with a frame-S still
  "metadata": { "format": "pdf", "page_count": 500, "page_thumbnails": 24,
                "page_size_mm": [841, 594], "title": "…", "preview": "ready" } }
```

`metadata` is null when the worker wrote none (plain images, text, office
files). By format, besides `format`, `preview` and `note`:

- pdf: `page_count`, `page_thumbnails`, `page_size_mm`, `title`, `author`, `creator`
- photo / raw: `width`, `height` (as displayed), `camera`, `lens`, `taken_at`
- video: `width`, `height` (as displayed, rotation applied), `codec`, `duration_s`
- dxf / dwg: `version` (e.g. `R2018`), `units`, `entities`, `layer_count`, `layers` (first 200), `layouts`, `drawn`, `extents {min, max}`; dwg adds `converter`
- ifc: `schema`, `project`, `site`, `building`, `application`, `length_unit`, `storeys [{name, elevation}]` (by elevation), `elements {IfcWall: n, …}`, `entities`
- las / laz / e57: `point_count`, `bounds {min, max}`, `crs {epsg | wkt, name}`, `has_color`, `sampled_points`; las adds `version`, `point_format`, `software`, `created`; e57 adds `scans`, `scan_names`, `has_intensity`, `images`
- rvt / rfa / usd / usda / usdc / usdz / glb / gltf (read by [rosetta](https://github.com/Nano112/olsyn-rosetta)): `kind` (`project`, `family` or `model`), `title`, `application`, `build`, `units`, `up_axis`, `size_m [x, y, z]`, `counts {families, types, instances, views, levels, meshes, nodes, materials, triangles, …}`, `triangles`, `levels`, `materials`, `converter`, `partial` (some elements couldn't be decoded), `picture` (`rendered`, or `stored`: the small one Revit saved), `families` (nested/loaded family names); Revit families add `category`, `omniclass`, `types`, `updated`, `parameters [{name, value}]` (saved type values, lengths in mm, first 40) or, when the values can't be read, `parameter_names`; `geometry: "unsupported"` marks a Revit build whose geometry rosetta can't read yet; projects with a `model` add `model_coverage {included, refused, missing, complete}` (elements in the GLB, refused by the reader, over the element budget; `complete: false` when some element detail isn't decoded); projects add `project_name`, `project_number`, `project_client`, `project_address`, `project_status`. `viewer` says whether the browser can show it in 3D: `ready` (glTF itself, or the `model` copy), `too_large` or `unsupported`. Their search text is rosetta's description of the model (title, category, levels, materials, names), not the bytes. A USD scene assembled from other files (sublayers, references, payloads, textures, as in Pixar's Kitchen_set) is composed from the files at those paths in its own folder and the folders below it, none restricted: `gathered_files` counts them. References outside the folder, or into a restricted folder, stay missing (the note says how many)

`GET /api/v1/nodes/{id}/derivatives/{kind}` redirects to the signed object
(`?redirect=0` returns `{url}`). Asking for `page-N` past the drawn pages but
within `page_count` queues the worker to draw that block of 24 and answers
`202 {"status": "pending"}` with `Retry-After: 3`; ask again. A block the worker
already tried and that still lacks the page answers 404, as does a page past
the end. Unknown kinds are 422.

## Locations and the map

A file or folder can say where it is (WGS 84 degrees). It has up to two
locations, and the hand-set one wins wherever one is shown:

- **Set by hand** by anyone who can edit the item (folders and files; a
  shortcut has none of its own).
- **Read from the file** by the worker, from the current version: a photo's GPS
  (JPEG, HEIC, TIFF, camera raw), a video's location tag (phones write ISO 6709
  in `com.apple.quicktime.location.ISO6709` or `location`), an IFC model's
  `IfcSite` RefLatitude/RefLongitude/RefElevation. A new version replaces it
  (or removes it when the new one says nothing). (0, 0) and other "not set"
  defaults are ignored.

Nodes carry it as `geo` (absent when none):

```json
"geo": {"lat": -33.8688, "lon": 151.1956, "alt": 12.5, "label": "100 Harris St, Pyrmont",
        "source": "manual", "updated_at": "2026-11-02T03:00:00Z"}
```

`source` is `manual`, `photo`, `video`, `ifc` or `usd` (a USD scene's Cesium
georeference: `anchor` is `origin`, as the scene's own origin stands there). Locations stay inside the
drive: public share links never include them (a photo's GPS can be someone's
home), and neither do their derivatives.

**3D models.** A file whose current version has a GLB copy (the worker's
`model` derivative: USD, Revit, glTF) carries `"model_size"` (its bytes) in
`geo` (`"model_file": true` when that is the `.glb` file itself, which
has no copy), and the web map stands it on its pin at true size. A hand-set location
can place it: `heading` (degrees clockwise from north that the model's front,
glTF -Z, turns to), `scale` (multiplies its own units, e.g. 0.001 for a model
drawn in millimetres; 1 when absent), `alt` (metres above the ground) and
`anchor` (`center`: the pin is the middle of its base, the default; `origin`:
its own 0,0,0). Set by hand, except that a USD with a Cesium georeference
places itself (by its origin, unturned).

| Call | |
|---|---|
| `PUT /api/v1/nodes/{id}/geo {"lat", "lon", "label"?, "alt"?, "heading"?, "scale"?, "anchor"?}` | Set by hand (label ≤ 200 characters; alt -12000 to 100000; heading any degrees, kept as 0–360; scale above 0, at most 1000). Replaces the whole hand-set location: send the placement again to keep it. Event `node.location_set`. Returns the node. |
| `DELETE /api/v1/nodes/{id}/geo` | Remove the hand-set one; the file's own (if any) shows again. Event `node.location_removed`. Returns the node. |
| `GET /api/v1/nodes/{folder}/places?bbox=south,west,north,east` | Located files and folders inside a folder (any depth, the folder included), newest first, up to 2000: `{"items": [{"node", "geo"}], "truncated"}`. `truncated` means more matched: ask again with a smaller `bbox`. West > east crosses the antimeridian. Only what the caller can read on their own account (admin overrides don't reach in). |
| `GET /api/v1/geocode?q=` | Address search for setting a location or a wizard's address field (signed-in people only): `{"results": [{"label", "lat", "lon", "bbox"?, "address"?: {"line1", "locality", "region", "postcode", "country"}}]}`, at most 6 (also as `items`, the older name). Goes through the drive's Nominatim server, one request a second for the whole drive and per person, cached a day for the person who searched; `501 not_configured` when it's off, `503 access_unavailable` when it isn't answering. |

MCP: `set_location {id, lat, lon, label?, heading?, scale?, height?}` (or
`{id, clear: true}`; a placement left out keeps what was set); items
from the other tools include `location` when known.

Settings: `DRIVE_MAP_STYLE_URL` / `DRIVE_MAP_STYLE_DARK_URL` (MapLibre styles;
OpenFreeMap's liberty and dark by default) and `DRIVE_GEOCODER_URL`
(`https://nominatim.openstreetmap.org` by default, `off` to turn address
search off). `GET /api/v1/config` reports them as
`"map": {"style", "style_dark", "address_search"}`.

## Access

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/nodes/{id}/access` | | `{effective_role, restricted, in_restricted, direct: Grant[], inherited: [Grant & {from: {id,name}}], links: Link[]}` (manager sees all; others see direct+inherited only). `in_restricted`: the item is inside a restricted folder |
| POST | `/api/v1/nodes/{id}/grants` | `{principal_type: "user"\|"group"\|"all_staff", principal_id?, role, expires_at?}` | 200 Grant (upsert; needs manager). `expires_at` must be in the future; leaving it out keeps the grant's expiry, `null` clears it. 422 for: an unknown role, person or group, a missing `principal_id`, a shortcut, an expiry in the past, or a service account as `manager` |
| DELETE | `/api/v1/grants/{id}` | | 204 |
| GET | `/api/v1/principals` | `q` | `{users: User[], groups: [{id,name,member_count}]}` |

```jsonc
// Grant
{ "id": "…", "node_id": "…", "principal_type": "user", "role": "editor",
  "principal": { "id": "…", "name": "Ada", "email": "…" } | null,   // null for all_staff
  "created_by": { "id": "…", "name": "…" }, "created_at": "…",
  "expires_at": "…" | null, "reviewed_at": "…" | null }
```

## Share links

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| POST | `/api/v1/nodes/{id}/links` | `{mode: "view"\|"download"\|"upload", password?, expires_at?, max_uses?, slug?, message?, label?, notify_me?, notify_also?}` | Link (201). `label` (up to 120 characters) says who the link is for. Upload links with [notifications](#notifications) on: `notify_me` (default true) subscribes you, `notify_also` (up to 20 user ids) subscribes people who can already see the folder (422 for anyone else). Needs `can.share` on the item, and the `public_links` capability (`upload_links` for `upload`); 403 otherwise. 409 if the slug is taken; 422 for a malformed slug, a password under 6 characters, an expiry in the past, `max_uses` < 1, an upload link on a file, or a shortcut |
| GET | `/api/v1/nodes/{id}/links` | | `{items: Link[]}` (share or manage permission): live links, and links revoked in the last 30 days (with `revoked_at`) |
| PATCH | `/api/v1/links/{id}` | `{mode?, slug?, password?, expires_at?, clear_expiry?, max_uses?, clear_max_uses?, message?, label?}` — `slug: ""`, `password: ""`, `message: ""` and `label: ""` clear them; mode can't cross upload ↔ view/download | Link. A new password locks out everyone who unlocked the old one |
| DELETE | `/api/v1/links/{id}` | | 204 (revoke; frees the slug) |
| GET | `/api/v1/nodes/{id}/share-activity` | `days?` (30, max 365), `link_id?` | ShareActivity for links on the node and everything inside it (share or manage permission). Only links on items the caller can read count: links inside a restricted folder they can't open, and those links' visits, are left out of every list and total. A file opened through a listed link that the caller can't read shows no id or name |
| GET | `/api/v1/admin/share-activity` | `days?`, `link_id?` | ShareActivity for every link (admins) |

Slugs: 3–48 characters, lower-case letters, digits and dashes, not starting or ending with a dash, not 32 long (a token's length). Unique among live links; `/s/<slug>` and `/s/<token>` both work.

Messages: optional HTML shown at the top of the link's page, up to 20,000 characters. Saved cleaned: only `p br strong em u s ul ol li h2 h3 blockquote a` are kept, with no attributes except an `http(s)`/`mailto` link's `href` (links open in a new tab, `rel="noopener noreferrer nofollow"`). Loose lines become paragraphs, empty ones are dropped, and a message with no words in it is no message (`null`).

ShareActivity counts outside visitors only (a signed-in member's visits are listed in `events` with `member`, never counted): `totals` (opens, visitors, previews, downloads, uploads, failed_passwords, countries, last_at/place/client), `links` (each Link plus its own counts), `daily`, `places` (city points from DB-IP City Lite, CC BY 4.0, baked into the image; `geo: false` without it), `countries`, `files`, `browsers`/`systems`/`devices` (per visitor), and the latest 300 `events` (`kind`: open, preview, download, upload, failed_password; with ip, visitor, place, client). Opens are counted once per visitor per 30 minutes and previews once per visitor and file per 10 minutes.

```jsonc
// Link — url is shown to the item's managers and the creator
{ "id": "…", "node_id": "…", "mode": "download", "url": "https://drive.example.com/s/<token>",
  "has_password": true, "expires_at": "…" | null, "max_uses": 10 | null, "uses": 2,
  "created_by": { "id": "…", "name": "…" }, "created_at": "…", "revoked_at": null,
  "slug": "soc2-audit" | null, "message": "<p>…</p>" | null, "label": "Avengers Tower – structural drawings" | null,
  "notify_me": true,  // upload links with notifications on: whether you are told about its uploads
  "token_url": "https://drive.example.com/s/<token>",  // url uses the slug when set
  "node_name": "…", "node_kind": "folder", "node_path": "/Compliance/SOC 2" }
```

Public side (no account; SPA route `/s/{token}`):

| Method | Path | Result |
| --- | --- | --- |
| GET | `/api/public/links/{token}` | `{mode, requires_password, node: {id, name, kind, size, mime, updated_at, thumbnail, version?, archived?}, expires_at, uses_limited, message?, member?}` (`uses_limited`: the link has a use limit, so downloads are counted; the numbers aren't shown; `version`: the file's current version, which changes when a new one is uploaded, for pages that key what they keep about a file's bytes) — if locked, only `{mode, requires_password: true, name}` (the message waits until it is unlocked). `{token}` may be the slug. A signed-in person who can open the item skips the password and gets `member: {name, node_id, can_manage, skipped_password, link_id?}` |
| POST | `/api/public/links/{token}/unlock` | `{password}` → 204 and a link cookie (12 h); a wrong password is 403 `forbidden` (and counted in the link's activity) |
| GET | `/api/public/links/{token}/children` | `folder_id?` → `{items}`, the listing inside a shared folder |
| GET | `/api/public/links/{token}/content` | `node_id?`, `disposition` → 302 |
| GET | `/api/public/links/{token}/thumbnail` | `node_id?` → 302 / 404; 403 for upload links |
| GET | `/api/public/links/{token}/card.jpg` | the link's own file as a JPEG still (poster, else preview, else thumbnail; max 1200 wide); 404 for password and upload links |
| GET | `/api/public/links/{token}/download` | `node_id?` → the bytes, resumable (see Downloads) |
| POST | `/api/public/links/{token}/uploads` | upload links: `{name, size, mime, fingerprint?, session_id?, uploader_name?}` → 201, same shape as `/api/v1/uploads`; with notifications on it also has `session_id`: send it back with the next file so the batch is one notification. `uploader_name` (optional, up to 80 characters) is the "Your name" field |
| POST | `/api/public/links/{token}/sessions/{id}/finish` | `{files?}` → 204: the visitor's batch is done (the upload page sends it once every file has been sent, failed or been cancelled, with `files` the number that arrived; a batch with files that started but never arrived is `stopped`). Idempotent; 404 for a session that isn't this visitor's. A quiet session finishes by itself after 15 minutes |
| GET | `/api/public/links/{token}/uploads/{id}` | the uploader's own upload status (no drive ids) |
| POST | `/api/public/links/{token}/uploads/{id}/parts` | `{numbers}` → `{parts}` |
| POST | `/api/public/links/{token}/uploads/{id}/complete` | `{parts?}` → `{name, size}` |
| DELETE | `/api/public/links/{token}/uploads/{id}` | abort (204) |

### Link previews (unfurls and embeds)

A share link pasted into Slack, Teams, iMessage, Discord, LinkedIn, X or
Notion shows a card, because the API writes the card into `/s/{token}`
before the SPA loads it:

- `og:title`/`og:description` (`Video · 12.7 MB · 0:42 · 1920×1080 · Pock Drive`;
  a folder's item count; "Upload files to this folder"),
- `og:image` → `card.jpg` (a video's poster frame, a drawing's preview),
- for videos `og:video` (the inline content URL) and a `twitter:player` card
  pointing at `/embed/{token}`,
- an oEmbed discovery `<link>`.

A card never shows more than the link's page does before it's opened: a
password link gives its name and "Password protected" only (no image, size or
player), and a dead link says "Link unavailable". Share pages answer with
`X-Robots-Tag: noindex, nofollow`.

`GET /api/oembed?url=…&maxwidth=&maxheight=` (rate-limited, no account) answers
for this site's `/s/{token}` URLs only (404 otherwise): `type: "video"` (videos)
or `"rich"` (other files) with an `<iframe>` of `/embed/{token}` sized to the
file's aspect (960 wide by default), `"link"` for folders, upload and password
links.

`/embed/{token}` is the SPA's chromeless player: the file full-bleed with its
name and a link back to the share page; folders, password and upload links
show a note with "Open in Pock Drive". It is the only page that other sites
may frame; everything else sends `Content-Security-Policy: frame-ancestors 'self'`.

## Search

`GET /api/v1/search?q=…` →
```jsonc
{ "semantic": true,        // false when the embedder is unreachable (keyword only)
  "reranked": true,        // order and relevance from the reranker (false: fusion order)
  "hidden": 4,             // weak matches held back (all=1 shows them); 0 when none
  "items": [{ "node": Node,
              "score": 0.83,       // relative to the first hit (1 = the first); never rises down the list
              "relevance": 0.91,   // absolute 0-1: ≥ 0.7 strong, ≥ 0.4 good, below partial; 0 for browse/quick
              "match": "semantic" | "keyword" | "both" | "filter",
              "name_match": "exact", // how the name matched (below); absent when it didn't
              "snippets": [{ "text": "…", "modality": "text", "locator": { "page": 3 } }],
              "location": { "id": "…", "name": "Project Alpha" },  // absent if you can't open it
              "path": [ { "id": "…", "name": "Drive" }, { "id": null, "name": "…" },
                        { "id": "…", "name": "Project Alpha" } ] }],  // the folders above it; absent at the top
  "folders": [ { …the fields of an item…, "pinned": true } ],  // only with group=folders, when any match
  "more_folders": 2,          // only with group=folders: matching folders the group left out
  "next_cursor": "…" | null,  // always present; only a browse (no q) ever has a next page
  "capped": true }            // only when true: a browse looked at the newest 20,000 matches only
```
**Names rank first.** A folder or file whose name *is* what was typed
(`name_match: "exact"`), *starts with* it (`prefix`), or holds every telling
word at the start of a word in any order (`words`) ranks above everything
found only inside files, in that order, folders before files within each.
Names are compared folded: case, accents (`cafe` is `Café`), a file's
extension and punctuation (`stark residences` is the folder
`stark-residences`; `890 fif` starts `890 Fifth Avenue`) don't count.
Other name matches (`contains`: every word somewhere inside the name;
`partial`, `typo`, `tag`) rank by fusion with everything else. `relevance`
agrees: exact 1, prefix 0.95, words 0.9, contains 0.8 (or the meaning's
score, if higher).

`path` lists the folders above each hit from the top (`Drive`), the way
breadcrumbs do: a folder you can't open has `id: null` and reads `…`, and a
token scoped to a folder sees paths from that folder.

**Folders group** (`group=folders`, ranked searches only): up to 5 folders whose
name matches, best name class first; within a class your own pins, then the
folders you open most (your "Recently opened"), then the shallower, the
shorter name, the newer. They are left out of `items`. Folders that only
partly match are offered only when none matches better. Ignored with
`quick` or `lite`; absent when a `type` filter leaves out folders.
A snippet is where the hit matched, at most two per item. `modality` is
`text` (an excerpt of the passage), or `video` / `audio` for a shot or a
sound window found by meaning: those have `text: ""` and say *when* instead,
`locator: { "start": 42, "end": 48, "frame": 42 }` (seconds; `frame` names the
shot's still, `GET /api/v1/nodes/{id}/derivatives/frame-42`). A picture matched by
how it looks gives no snippet (its thumbnail is the match), nor does a shot or
sound window that only matched the file's name.
Only items the caller can read are ever returned. Search is hybrid: literal
and English (stemmed) full text, filenames, and meaning (EmbeddingGemma 2
vectors), fused by reciprocal rank; then, when a reranker is configured, a
cross-encoder judges the best 30 and its score orders them. Weak matches are
held back, so a query about nothing in the drive returns no items (with
`hidden` > 0).

| Param | |
|---|---|
| `q` | Words or a question. Text matches when a passage holds every word as written (codes such as `RFI-042` stay literal) or at least half of the query's telling words in any form ("reports" finds "report"; stop words like "the" and question words like "where" don't count). Filenames likewise (any order, case-insensitive; `%` and `_` are literal). Meaning is searched too. |
| `quick=1` | The live search box: filenames only, every word must appear (case and accents aside), best name class first then folders, best 8 (`limit` up to 20), no embedding call, no reranking, no audit event. Runs in milliseconds, so call it on each keystroke (debounced). |
| `lite=1` | The search box looking inside files once typing pauses: the ranked search, best 3 (`limit` up to 5), no reranker; audited as a routine `search.performed` with `lite: true`, once per distinct query and at most 30 a minute per person (per API replica); the query's embedding waits at most 400 ms (then words and names alone, `semantic: false`). |
| `group=folders` | Return matching folders as the Folders group (`folders`, `more_folders`) instead of in `items`. Any other value is 422. |
| `all=1` | Include the weak matches the relevance floor holds back (after the strong ones). Literal matches of every word are never held back. |
| `folder_id` | Only inside this folder. |
| `type` | Comma list, any of: `folder image pdf document spreadsheet presentation drawing model video audio archive`. Files match by MIME type or extension (CAD/3D often upload as octet-stream). |
| `modified_after`, `modified_before` | `YYYY-MM-DD` (UTC midnight) or RFC 3339. |
| `owner` | `me` or a user id (who created it). |
| `tag` | Tag filter, repeatable (see [Tags](#tags)); also `tag:<filter>` tokens inside `q`. |
| `sort`, `order` | Browse only: `sort=tag:<name>` orders by that property (numbers numerically, nodes without it last), `order=asc` (default) or `desc`. |
| `cursor` | Browse only: `next_cursor` of the previous page. With `q` it is 422. |
| `limit` | Default 30, max 100; a browse (no `q`) allows up to 200. A value out of range falls back to the default (30; 8 for `quick`). |

With no `q`, filters alone list matching items newest first (`match: "filter"`);
a browse returns `next_cursor` (null on the last page) and `capped: true` when
it looked at only the newest 20,000 matches.

422 `invalid` for: `q` and filters both empty; `q` over 500 characters; an
unknown `type` (the message names the valid ones); `sort` other than
`tag:<name>`, or `sort` or `cursor` together with `q` (ranked results are one
page); `order` other than `asc` or `desc`; more than 20 tag filters.

Performance (120k files, 1k folders, `TestScale` with `DRIVE_TEST_SCALE=1`):
quick search 5-95 ms, full search 80-145 ms, a 20k-item folder page ~120 ms,
recent ~40 ms, including for a contractor who can see one project. The
reranker adds ~250 ms (30 candidates); if it
is slower than `DRIVE_RERANK_TIMEOUT_MS` (1500) or down, results come back in
fusion order with `reranked: false`.

macOS bookkeeping files (`._name`, `.DS_Store` and the like) are never search
results.

### Search box: opened results (click log)

`POST /api/v1/search/opened` `{ "q": "avengers", "node_id": "…", "rank": 1,
"section": "folders", "surface": "box" }` → 204. The web app sends it when a
person opens a result, so ranking changes can be judged on what people
actually open. `section` is `recent`, `pinned`, `folders`, `files`,
`content` or `results`; `surface` is `box` or `page`; `rank` counts from 1.
It records a routine `search.result_opened` event (data `{q, node, kind,
rank, section, surface}`) in the person's own audit trail; the item is in the
data, not the event's node, so it never shows in the item's activity or
reaches webhooks. At most 60 are recorded per person a minute (per API
replica); more still answer 204. Nothing is recorded for an item the caller can't read, and
the answer is 204 alike. 422 for an empty or over-long `q`, a `rank` outside
1-1000, or an unknown `section` or `surface`.

### Saved searches (smart folders)

A saved search is a named search definition. Running it searches **as whoever
opens it**, with their own access: sharing one shares the question, never the
answers. Only its creator can change, share or delete it.

```jsonc
// SavedSearch
{ "id": "…", "name": "CBUS drawings this week",
  "q": "",                          // words, as in /search (may be empty)
  "type": ["drawing"],              // /search type filters, any of
  "modified_within_days": 7,        // relative, so it stays live; null = any time
  "owner": "me" | "<user id>" | null,   // "me" = whoever runs it
  "owner_user": { "id": "…", "name": "…" },  // when owner is a user id
  "folder": { "id": "…", "name": "CBUS" } | null,  // null = everywhere; { id: null, name: "…" } if you can't open it
  "tags": ["status:draft"],         // tag filters (see Tags › Saved searches)
  "columns": ["model.maker"],       // tag names shown as columns, up to 12
  "group_by": "status",             // a tag name to group by, "" for none
  "pinned": true,                   // in *your* sidebar (pins are per person)
  "mine": true,                     // you created it
  "created_by": { "id": "…", "name": "…" },
  "shared_with": [{ "principal_type": "user" | "group" | "all_staff", "principal_id": "…" | null,
                    "principal": { "id", "name", "email" } }],   // creator only
  "created_at": "…", "updated_at": "…" }
```

| | |
|---|---|
| `GET /api/v1/saved-searches` | `{items: [SavedSearch]}`: yours and those shared with you (directly, via a group, or all staff). Pinned first in your order, then by name. |
| `POST /api/v1/saved-searches` `{name, q?, type?, modified_within_days?, owner?, folder_id?, tags?, columns?, group_by?, shared_with?, pinned?}` | 201 SavedSearch. Needs words or at least one filter (422). `folder_id` must be a folder you can open. Up to 100 per person, shared with up to 100 principals. |
| `GET /api/v1/saved-searches/{id}` | SavedSearch. 404 unless it's yours or shared with you. |
| `PATCH /api/v1/saved-searches/{id}` | Same fields, absent = unchanged; `owner: ""`, `folder_id: ""`, `modified_within_days: 0` clear; `shared_with` replaces the list. Creator only (403 for others). |
| `DELETE /api/v1/saved-searches/{id}` | 204. Creator only. |
| `GET /api/v1/saved-searches/{id}/results?limit=&cursor=&sort=&order=` | `{search: SavedSearch, semantic, reranked, hidden, items: [SearchHit], next_cursor, capped?}`, exactly the shape of `/search` (browse order, newest first, when there are no words). The filters are the saved ones: the run takes no `q`, `type` or `tag`. |
| `PUT / DELETE /api/v1/saved-searches/{id}/pin` | 204. Pin to (unpin from) your own sidebar; up to 50. |
| `PUT /api/v1/saved-searches/pins` `{ids}` | 204. New order, like `PUT /api/v1/pins`. |

Events: `saved_search.created`, `saved_search.updated`, `saved_search.deleted`.
Running one is the routine `search.performed`. Deleting the folder forever
deletes searches scoped to it.

### Duplicates

`GET /api/v1/duplicates?kind=exact|near&folder_id=&min_similarity=&cursor=&limit=` →
```jsonc
{ "kind": "exact",
  "groups": [{ "sha256": "…", "size": 52428800,          // exact: bytes per copy
               "reclaimable": 104857600,                  // size × (copies − 1)
               "similarity": 0.987,                       // near: weakest link in the set
               "items": [{ "node": Node, "location": { "id", "name" } }] }],  // oldest first
  "total_groups": 412, "total_files": 1290, "total_reclaimable": 98765432100,
  "min_similarity": 0.96,                                 // near only
  "next_cursor": "…" | null }
```
- **exact**: current versions with the same sha256 (empty files ignored), biggest saving first.
- **near**: files whose content vectors are almost the same (a revised spec, a
  re-exported drawing), most similar first. Exact copies are left out.
  `min_similarity` 0.92–1, default 0.96 (for EmbeddingGemma 2 mean vectors a
  lightly edited revision scores ~0.99, two invoices off one template ~0.94,
  two different specs ~0.84).
- Only files the caller can read are counted or shown, so a set never reveals
  a copy they couldn't open. `folder_id` limits it to that folder's subtree;
  without one the whole drive is **admins only** (403 otherwise; a folder-scoped
  token uses its folder). `limit` default 50, max 200 sets.

`GET /api/v1/nodes/{id}/duplicates?min_similarity=` (the preview pane) →
`{exact: [{node, location}], reclaimable, near: [{node, location, similarity}], semantic, min_similarity}`:
copies of one file anywhere the caller can read (up to 100 exact, 20 near).
`semantic: false` when the file has no content vector (not embedded yet, or
nothing but its name to go on). 422 for folders.

How it works: each current version gets one vector, the normalised mean of its
chunk vectors (filename-only chunks excluded), built by the API from the
worker's `file.indexed` "embedded" events. A background step looks up each new
vector's 20 nearest neighbours once (HNSW) and keeps pairs ≥ 0.92, so listing
near duplicates is a join over stored pairs plus a union-find, never an
all-pairs comparison. A new version replaces its file's vector and pairs.

### Ask a folder (passages with citations)

`GET /api/v1/nodes/{id}/passages?q=<question>&k=` → the passages under a folder
(or in one file) that best answer a question, for the caller's own model to
answer from. `{id}` = the drive root means everything the caller can read
(as search does), even for people who can't open the root.
```jsonc
{ "semantic": true,                 // false: embedder unreachable, keyword ranking only
  "reranked": true,                 // order and relevance from the reranker
  "scope": { "id": "…", "name": "CBUS" },
  "passages": [{
    "node_id": "…", "name": "Spec.pdf", "path": "/Drive/Projects/CBUS/Spec.pdf",  // unopenable folders read "…"
    "version_id": "…", "version": 3,
    "page": 12,                     // PDF page or slide number, when the format has pages
    "locator": { "page": 12 },      // position as extracted: page, slide, sheet+row, paragraph, char
    "text": "Fire-isolated stairs shall have a clear width of at least 1000 mm…",
    "score": 1.0,                   // relative to the best passage
    "relevance": 0.88,              // absolute 0-1, as in search
    "match": "semantic" | "keyword" | "both",
    "link": "https://drive…/n/<id>?page=12" }] }  // opens the file at that page
```
Ranked like search: meaning (query embedding vs chunk vectors) and keywords
(every word as written, or at least half of the question's telling words,
stemmed) fused by reciprocal rank, then reranked when a reranker is
configured; weak passages are left out the same way. At most 3 passages per
file across a folder. `k` default 8, max 30. Only files the
caller can read are looked at. Empty `q` → 422. Recorded as a routine
`search.performed` with `passages: true`.

MCP: `find_passages {question, folder_id?, k?}` returns the same passages
(`folder_id` defaults to the token's folder or the top level). Its description
tells the model to answer only from the passages and cite file and page
(or position) with the link.

Performance (`TestScale`, 120k files, 20k content vectors in ~6k near-copy
sets, 10k embedded chunks): exact duplicates drive-wide ~280 ms, in a 100k-file
folder ~190 ms; near duplicates drive-wide ~170 ms, in that folder ~230 ms, in a
project ~6 ms; duplicates of one file ~2 ms; passages ~90 ms keyword, ~185 ms
semantic across 100k files, ~15 ms in a project, ~85 ms for a contractor asking
at the top. Pairing runs in the background at ~500-800 vectors/s.

### Related files

`GET /api/v1/nodes/{id}/similar?k=` →
`{semantic, min_similarity, items: [{node, location, path, similarity}]}`: files
about the same thing as this one (by content vector), most alike first, only
ones the caller can read. `path` is as in passages (unopenable folders read
"…"). Leaves out the file itself, trashed files, exact copies (same sha256) and
anything ≥ 0.96 (those are near duplicates, above); keeps ≥ 0.80. `k` default
8, max 30. `semantic: false` (and no items) when the file has no content
vector. 422 for folders, 404 if the caller can't read the file.

MCP: `find_similar {id, k?}` returns the same items with their paths and a
note when the file isn't indexed by content.

### Index state

Every file carries `index_state`, worked out from its current version's jobs
and chunks when it's listed (no stored column, no migration):

| State | Meaning |
| --- | --- |
| `pending` | An extract or embed job for this version is queued or running. |
| `deferred` | The embed job is queued but the embedder was unreachable (it retries; nothing to do). |
| `indexed` | Its contents have vectors: search finds it by meaning, passages can quote it. |
| `name_only` | Only its filename was embedded (a scan, a drawing, or too large to read). |
| `skipped` | Nothing was extracted: a kind search doesn't read (video, audio, archives). |
| `failed` | Extraction failed, or text was extracted but never embedded. |
| `low_priority` | Uploaded with `processing: "deferred"`: queued behind everything else ([Deferred processing](#deferred-processing)). |
| `not_processed` | Uploaded with `processing: "none"`: nothing queued until someone opens it. |

The older `indexed` field is kept and derived from it (`pending`/`deferred`/`low_priority` →
`pending`, `indexed`/`name_only` → `semantic`, failed-with-text → `text`, else
`none`, `not_processed` included). `GET /api/v1/nodes/{id}` also gives `index_passages`. Indexing events are
routine, so they don't reach the live stream; the web app re-reads a folder
listing (and a file's details) every 5 s while a file in it is `pending`, every
60 s while one is `deferred` or `low_priority`.

Performance (`TestScale`, as above plus 10k failed extract jobs): a folder's
first page with index states ~57 ms (was ~52 ms without), one file with its
index state ~2 ms, related files of one file ~3 ms (k=30 ~5 ms).

## Tags

Free-form, namespaced labels on files and folders, for classifying and
filtering ("model.category.furniture.chair", "model.constructor:vitra"). A tag
exists once it is used; there is no list to define first. Nothing is tagged
automatically. Public share links never show tags: share-link visitors reach
only `/api/public/links/…`, which never returns them, and every `/api/v1`
tags endpoint needs a signed-in person or a token. (Inside the service a
share-link actor is refused by the vocabulary reads and every write with 403,
and `GET /api/v1/nodes/{id}/tags` would give it an empty list; no route lets one call
it.)

### Syntax

A tag is `name` or `name:value`.

- **Name:** 1 to 8 segments joined by dots; a segment is `[a-z0-9][a-z0-9_-]*`,
  at most 40 characters, the whole name at most 120. Input is lower-cased and
  trimmed; anything else is 422 `invalid`.
- **Value** (after the **first** colon only): 1 to 200 characters, trimmed, no
  control characters. Kept as typed (`maker:Herman Miller`, `ref:a:b`,
  `model.size:1.5`) and compared case-insensitively. A value that is a finite
  decimal number is also stored as a number, for ranges and sorting.
- No colon is a **label**, with a colon a **property**. By convention, dots
  drill into a category and a colon picks one value from many (maker, size,
  year, status). Both forms are valid; "did you mean" (below) flags the
  second when the first exists.
- A node holds at most 100 tags of its own. Shortcuts cannot be tagged (422).

### Writing

Three verbs, all in one request and one transaction (applied in the order
remove, set, add):

| Verb | |
|---|---|
| `add` | Adds tags, keeping the others. A property may hold several values (`model.material:oak` and `model.material:leather`). |
| `remove` | Removes exactly that tag (a label, or one value of a property, case-insensitively). Removing something the node does not have is not an error. |
| `set` | For each property given, replaces every value of that name on the node with the given ones. For a label it is `add`. |

A namespace rule can mark a name **single**: `add` then behaves as `set`, and
two different values of it in one request are 422. Tagging needs write access
to the node (the same right as rename); a read-only token cannot tag. A
managed file can still be tagged. Tags stay when a node is moved, renamed or
gets a new version.

### Inheritance

A node's **effective** tags are its own plus those of every ancestor folder.
Nothing is copied: moving a node changes what it inherits. Filters, facets,
columns and sorting all use effective tags.

- **Labels** accumulate from every level.
- **Properties:** the nearest level that sets a name wins entirely. A file with
  its own `status:done` shows only that, not its folder's `status:draft`; a
  file with no `status` shows the folder's. An inherited tag cannot be removed
  on the file, only on the folder it comes from.
- Reads return each tag with `inherited_from: {id, name}` when it is not the
  node's own. If the caller cannot open that folder, `inherited_from` is
  present and empty (`{}`): the tag still shows, because the file's
  classification is the file's, but the folder is not named.

### Reads

Every node the API returns to a signed-in caller (reads, listings, search
hits, resolve, create, rename, move, restore, upload completion, MCP items)
carries `tags`; a shortcut has none of its own, but its `target` carries the target's, the effective tags (up to 100 per node), own first:

```json
"tags": [{
  "tag": "model.constructor:vitra",     // canonical string
  "name": "model.constructor", "value": "vitra",   // value absent on a label
  "num": 12.5,                          // only when the value is a number
  "source": "person",                   // person | model | integration | auto
  "set_by": {"id": "…", "name": "Ben"},
  "at": "2026-11-11T02:00:00Z",
  "inherited_from": {"id": "…", "name": "Furniture"}   // absent when the node's own
}]
```

`source` is set when the tag is written: a tag written over MCP is `model`; a
service account, or an API token on the API, is `integration`; everything else
(the web app, WebDAV) is `person`. `auto` is reserved.

### Filters

One string per filter, used in `?tag=` (repeatable), in saved searches, in MCP
`tags`, and as `tag:<filter>` tokens typed in the search box (tokens are split
on whitespace, so a value with spaces needs `?tag=`).

| Filter | Matches nodes whose effective tags include |
|---|---|
| `model.category.furniture` | that label, or any name below it (labels or properties) |
| `model.constructor:vitra` | that property with that value (case-insensitive; the value may hold dots, colons and spaces) |
| `model.constructor:*` | that property with any value (a bare label of the same name does not count) |
| `model.width:>100`, `:>=`, `:<`, `:<=` | a numeric value in range |
| `model.width:50..120` | a numeric value between, inclusive |
| `model.width:=>100` | exactly the value after `=`, verbatim (`>100`): `=` escapes a value that would otherwise read as `*`, a comparison or a range |
| `-<any of the above>` | none matching |

Each filter belongs to a group: a label filter's group is its parent name
(`model.category` for `model.category.furniture`; a top-level label is its own
group), a property filter's group is its name. **Positive filters in one group
are OR-ed, groups are AND-ed, negations are AND-ed.** So
`tag=model.category.furniture&tag=model.category.lighting` is "furniture or
lighting", and adding `tag=model.constructor:vitra` narrows it. `_` and `%` in
a name match literally. At most 20 filters per request (422 beyond).

`GET /api/v1/search` and `GET /api/v1/tags/facets` take `tag` (a saved search
stores its own `tags` instead; see [Saved searches](#saved-searches)). With tag
filters and no `q` a search **browses**: newest first, or by `sort`, paged by
`cursor` (see [Search](#search)). With `q`, a query that equals a tag's value
or last name segment (`vitra`, `chair`, `Herman Miller`) counts as an exact
name match. A query of several words also finds a node whose effective tags
hold every word, as words of a value or a name's last segment (`vitra chair`
finds `model.maker:vitra` with `model.category.furniture.chair`); tags holding
only some of the words add nothing.

### Endpoints

All under `/api/v1`, with the usual auth and scopes.

| Request | |
|---|---|
| `GET /api/v1/nodes/{id}/tags` | `{tags: [Tag]}`, effective, own first. `?format=sidecar` gives `{"olsyn:tags": ["…"]}`, see below. Any other `format` is 422. |
| `POST /api/v1/nodes/{id}/tags` `{add?, remove?, set?, strict?}` | 200 `{tags: [Tag], hints: [Hint]}`: the node's tags after the change. At least one verb is required (422). `?strict=true` works as `strict: true`. |
| `POST /api/v1/tags/apply` `{ids, add?, remove?, set?, strict?}` | The same for 1 to 500 nodes: `{items: [{id, tags}], hints}` in request order. **All or nothing:** the first node that is unreadable (404), a shortcut (422) or not writable (403) refuses the whole request, naming it, and nothing is written. |
| `GET /api/v1/tags?prefix=&folder_id=&limit=` | `{items: [{name, segment, count, has_children, has_values, rule?}]}`: the names directly below `prefix` (the top level when empty), most used first. `count` is the nodes at or under the name; `rule` is the namespace rule that governs it. Counting is bounded: each name is counted over at most 1,000 nodes, so a count of 1000 with `more: true` is a lower bound ("at least 1,000"). Default `limit` 100, max 500. |
| `GET /api/v1/tags?q=&folder_id=&limit=` | `{matches: [{tag, count, more?}]}`: matches across names and values, for autocomplete, best first (exact, then starting with `q`, then most used). A name matches when `q` is a prefix of the full name, or appears anywhere in its last segment, or (from 3 characters) is a near miss by trigram similarity; a value matches when it contains `q`. `name:val` looks for values of the property `name` (its full name or last segment) that contain `val`. Counts are bounded like `GET /api/v1/tags` (`more: true` is a lower bound of 1,000). `q` is required (422 when empty, or over 200 characters). Default `limit` 20, max 100. |
| `GET /api/v1/tags/values?name=&q=&folder_id=&limit=` | A property's values: `{name, count, values: [{value, count}], numeric, min?, max?}`. `min` and `max` cover every value of an all-numeric property; `q` narrows only the list. An unknown or unreadable name gives an empty list. Only the 500 most used values are counted, each over at most 1,000 nodes: a value count of 1000 with `more: true` is a lower bound. Default `limit` 100, max 500. |
| `GET /api/v1/tags/facets?…` | Takes the parameters of `/search` (`q`, `folder_id`, `type`, `tag`, …). `{properties: [{name, count, values: [{value, count}], numeric, min?, max?}], labels: [{name, segment, count, has_children, …}], total, capped}`: every property with its top 20 values and the label tree two levels deep, for the set that search would return. A facet group's own filters are left out when counting it, so its other values stay selectable (for the first 6 filter groups only: each costs one more result set, with `q` a ranked search; later groups count over the fully filtered set and list only the values chosen). Without `q` the set is the 5,000 most recently updated matches; with `q` it is the hits (at most 100). `capped` is true when any set counted over was cut at that size; `total_capped` is true when the fully filtered set (what `total` counts) was. Facet counts are exact over that set (they carry no `more`; the 5,000 and 100 bounds are what `capped` reports). |
| `GET /api/v1/nodes/{id}/tag-suggestions` | `{items: [{tag, support, of, from}]}`: tags the file probably wants, from its similar files and its siblings. A tag is offered when at least 2 of that evidence and at least 40% of it carry it, the file does not already have it, and its namespace rule lets the caller write it. `from` is `similar` or `folder`. Never applied automatically. |
| `GET /api/v1/tag-rules` | `{items: [Rule]}`: the namespace rules. Readable by every signed-in person, guests included: a deliberate choice, so the UI can explain a refusal before it happens. |
| `PUT /api/v1/admin/tag-rules` `{prefix, write?, service_id?, single?, description?}` | Admin. Creates or replaces a rule: 200 Rule. |
| `DELETE /api/v1/admin/tag-rules?prefix=` | Admin. 204. |
| `POST /api/v1/admin/tags/rename` `{from, to}` | Admin. Renames a tag name and everything below it, on every node, merging into names already in use (a node that had both keeps one). Namespace rules on the name and below move with it in the same transaction, so a protected namespace stays protected; a rule whose new prefix already has a rule stays where it was (the existing rule wins). `{changed: n, rules_moved: n}`; the `tags.renamed` event carries both. |
| `POST /api/v1/admin/tags/rename` `{name, from_value, to_value}` | Admin. Renames one value of a property; a spelling-only change keeps the number. `{changed: n}`. |
| `POST /api/v1/admin/tags/delete` `{name, value?}` | Admin. Deletes a name and everything below it, or only one value. `{changed: n}`. |

Counts, values, facets and suggestions cover only nodes the caller can read,
so they never reveal a file or a tag value from a folder the caller cannot
open.

**Bounded counts.** The vocabulary reads run while people type, so a count is
never walked past 1,000 nodes per tag (or per value). When there are more, the
count is 1000 and the entry carries `more: true`: treat it as "1,000 or more".

**Token scope.** A token limited to a folder gets 404 `not_found` from
`/search`, `/tags`, `/tags/values` and `/tags/facets` when `folder_id` is
outside its root, as if the folder did not exist. Without `folder_id` they run
inside its root.

Examples:

```
POST /api/v1/nodes/3f2a…/tags
{"add": ["model.category.furniture.chair", "model.constructor:Vitra"],
 "set": ["model.status:draft"]}

200 {"tags": [{"tag": "model.category.furniture.chair", "name": "model.category.furniture.chair",
               "source": "person", "at": "…"}, …],
     "hints": []}

POST /api/v1/tags/apply
{"ids": ["3f2a…", "9c1d…"], "add": ["project.cbus"]}
200 {"items": [{"id": "3f2a…", "tags": […]}, {"id": "9c1d…", "tags": […]}], "hints": []}

GET /api/v1/tags?prefix=model
200 {"items": [{"name": "model.category", "segment": "category", "count": 41,
                "has_children": true, "has_values": false},
               {"name": "model.constructor", "segment": "constructor", "count": 38,
                "has_children": false, "has_values": true}]}

GET /api/v1/tags?q=vitra
200 {"matches": [{"tag": "model.constructor:Vitra", "count": 12}]}

GET /api/v1/tags/values?name=model.width
200 {"name": "model.width", "count": 30, "values": [{"value": "80", "count": 6}, …],
     "numeric": true, "min": 40, "max": 220}

GET /api/v1/tags/facets?folder_id=…&tag=model.category.furniture
200 {"properties": [{"name": "model.constructor", "count": 38,
                     "values": [{"value": "Vitra", "count": 12}, …], "numeric": false}],
     "labels": [{"name": "model", "segment": "model", "count": 41, "has_children": true, …}],
     "total": 41, "capped": false, "total_capped": false}

GET /api/v1/nodes/3f2a…/tag-suggestions
200 {"items": [{"tag": "model.category.furniture", "support": 5, "of": 8, "from": "similar"}]}

GET /api/v1/search?tag=model.constructor:vitra&tag=-model.status:draft&sort=tag:model.width&order=asc&limit=50
```

### Hints and strict

Writing a tag that is new (not in use on anything the caller can read) and
looks like one that is returns a **hint** beside the result:

```json
{"tag": "model.category.furniture.chairs",
 "did_you_mean": ["model.category.furniture.chair"],
 "reason": "similar_name"}      // or similar_value, or label_or_property
```

`similar_name` is an existing name of the same kind and depth that differs by
one segment (trigram similarity of at least 0.6); `similar_value` a value of
the same property that is that close (never for numbers); `label_or_property`
the same words as a label where a property exists, or the reverse. The tag is
written anyway. With `strict: true` (or `?strict=true`) the request is
instead refused, 409 `similar_tag_exists`, writing nothing, with the hints in
the body:

```json
{"error": "similar_tag_exists", "message": "“model.category.furniture.chairs” looks like …",
 "hints": [{"tag": "…", "did_you_mean": ["…"], "reason": "similar_name"}]}
```

### Rules

A **namespace rule** covers a name and everything below it (`model.constructor`
covers `model.constructor.vitra`, not `model.constructors`); the longest
covering prefix applies, and with no rule anyone with write access may write.

```json
{"prefix": "asset.pipeline", "write": "service",   // anyone | admins | service
 "service_id": "…",         // with write = "service": that service account's tokens
 "single": true,            // a node holds one value of the name; add acts as set
 "description": "Set by the converter", "updated_at": "…"}
```

Admins may always write. A write (or removal) the rule does not allow is 403
`forbidden`, naming the rule's prefix. Admin rename, merge and delete act on
every node, whatever the admin can read, in one transaction. Because they
reach the whole drive, rules and admin rename, merge and delete are refused
(403 `forbidden`) for an admin's token that is limited to a folder
(`root_node_id`). A rename that merges into a **single** name and would leave
a node with several values of it is refused, 409 `name_conflict` with `name`
and `nodes` (how many items) beside the message, and nothing changes: make
the values agree first.

**Rules cover inheritance too.** A folder's tags apply to everything inside
it, so putting an item into a folder counts as writing the tags it newly
inherits there. Where the folder carries (itself or from a folder above it) a
tag the caller may not write, these are refused with the same 403 `forbidden`
(`{"error": "forbidden", "message": "this folder carries “compliance.status”,
which only Vetting may set, …", "prefix": "compliance", "tag":
"compliance.status"}`): moving an item in, creating a folder, starting an
upload of a new file **and completing it** (the folder may have been tagged
since the start; the upload keeps its bytes and can be completed once the tag
is gone, or aborted), restoring an item from the trash when its folder was
given the tag after the item was trashed (or the folder was moved under the
tagged one meanwhile), and the WebDAV
and MCP forms of each (MKCOL, PUT of a new file, COPY, MOVE, `create_folder`,
`write_text_file`, `move_item`), and uploads through a share link. Not
refused: restoring an item that was trashed while it already carried the tag
(trashing inside a protected folder can be undone by whoever trashed it), a
new version of a file already there, renames, moves that stay
inside the tagged folder or go out of it, moving an item that already carries
the same tag and value itself (or sets its own value for the property, which
shadows the folder's), and shortcuts, which carry no tags. When the tag is
set on a folder the caller can't open, the message names neither the tag nor
the rule. With no rule that restricts the caller nothing is checked.

### Time limits

The reads here that can be heavy on a large drive run with a time limit, so
one request can't tie the database up: `GET /api/v1/tags` (tree and `q`),
`/tags/values`, `/tags/facets`, `/nodes/{id}/tag-suggestions`, and
`GET /api/v1/search?sort=tag:<name>`. Each statement gets 5 seconds and a request
made of several (facets, the vocabulary) 15 seconds in all. Out of time, the
answer is 503 `{"error": "query_timeout", "message": "that took too long to
work out; narrow it (a folder, fewer filters) or try again in a moment"}`;
it is safe to retry.

The "did you mean" check of a tagging request has the same limit and scans
for similar names for at most 20 new names per request. When it can't finish,
the tags are written and `hints` is empty. With `strict` nothing is written
instead: 503 `query_timeout` when it ran out of time (retry), 422 `invalid`
when the request has more than 20 new names to check (send fewer at once).

Facets re-count at most 6 filter groups, with or without words; a group
past those is counted over the fully filtered set, so it lists only the
values already chosen. Suggestions take their folder evidence from the 500
most recently updated siblings.

### Uploads

`POST /api/v1/uploads` accepts `tags: ["…"]`. They are validated at the start (422
before any bytes move; not allowed with a share-link upload) and applied as
`add` when the upload completes, for a new file and for a new version. A
new version is also checked against the 100-tag cap at the start, counting the
file's current own tags. A restart of the same upload replaces the stored tags.

If a rule or the cap refuses the tags at completion (a rule tightened since
the start, say), the upload still completes without them: the response (the
Node) carries `tags_refused: "<message>"`, absent when every tag applied.

### Saved searches

A saved search carries `tags` (filters, stored in canonical form, up to 20 with
any `tag:` tokens in `q`), `columns` (up to 12 tag names to show as columns)
and `group_by` (a tag name; `""` clears it). Running it applies the filters
for whoever opens it, like the rest of the definition, and its results page
and sort like `/search` (`limit`, `cursor`, `sort`, `order`).

### Events

`seq` orders the log, but it is taken when an event is written, not when the
change commits: an event can appear after events with a larger `seq`. Lists
paged by `cursor` (node activity, `/admin/events`) run newest first, so one
that commits late, into a page already read, is not on a later page: read the
first page again to catch up.

`node.tagged` and `node.untagged` (data `{name, tags, via}`; one event per node
per request) are ordinary events: they show in node activity, the live stream
and node webhooks. Admin actions record `tags.renamed` (`{from, to, changed}`
or the value form), `tags.deleted` (`{name, value, changed}`) and
`tag_rule.changed` (`{prefix, …}`). None is routine.

### Tags that travel with a file (`olsyn:tags`)

A file's effective tags as an ordered list of canonical strings under the key
`olsyn:tags` is the contract for carrying them with the file:
`GET /api/v1/nodes/{id}/tags?format=sidecar` returns `{"olsyn:tags": ["model.category.furniture.chair", "model.constructor:vitra"]}`.
Rosetta (9afa7ad and later) takes that list as `metadata` on a conversion and
writes it into the output (USD `customData`, GLB scene `extras`, the RFA
`Pock Tags` parameter). The drive does not send it: its only conversion is
the 3D preview copy, which people on a public link can open, and public
visitors never see tags. For the same reason it sends an empty list, so tags
already written inside an uploaded file are left out of its preview copy. The
original file is untouched and still carries them.

### Tags over MCP

- `list_tags` `{prefix?, q?, folder_id?}`: the tags in use. With `prefix` (or
  nothing, for the top level) it answers `{items: [{name, segment, count, more?,
  has_children, has_values, rule?, top_values?}]}`: the names directly below the
  prefix, most used first. A property (`has_values`) also carries `top_values`,
  its 5 most used `{value, count, more?}`. With `q` it answers
  `{matches: [{tag, count, more?}]}` instead, as `GET /api/v1/tags?q=` does (`q` wins
  over `prefix`). `folder_id` (id or URI) counts only inside that folder; a
  folder outside the token's root is a not-found error. Counts are bounded as
  in the API (`more: true` is a lower bound).
- `tag_items` `{ids, add?, remove?, set?, strict?}`: hints come back, and a
  strict refusal is a tool error whose text carries the `did_you_mean` hints.
- `suggest_tags` `{id}`: tags the file probably wants; nothing is applied.
- `search` and `list_folder` take `tags` filters. `search` with `tags` and no
  `query` is a **browse**: newest first, `next_cursor` in the answer, and
  `cursor` passes it back for the next page (a cursor with a `query` is an
  error). `search` `limit` defaults to 20; a value above 50 is replaced by 20,
  not clamped. `list_folder` with `tags` searches the folder all the way down
  and also pages by `cursor`.
- `search` ranks names first as `/search` does, takes `types` (the `type`
  list, e.g. `["folder"]`), and each result adds `relevance` (absolute, 0-1)
  and `name_match` (absent when the name didn't match), next to its `path`.
- Every item carries `tags` as canonical strings, inherited ones included.

## Pins and live activity

### Pinned folders (per person, shown in the sidebar)

| Method | Path | Result |
| --- | --- | --- |
| GET | `/api/v1/pins` | `{items: [Node & {path, location}], hidden}` in the person's order; folders they can no longer read, or that are trashed, are left out and counted in `hidden` |
| PUT | `/api/v1/pins/{id}` | pin a folder (added at the end; pinning again is a no-op) → 204. `422` for a file or past 50 pins, `404` if unreadable |
| DELETE | `/api/v1/pins/{id}` | unpin → 204 (idempotent) |
| PUT | `/api/v1/pins` | `{ids: [...]}` the new order → 204. Pins not listed keep their place after the listed ones; unknown ids are ignored |
| DELETE | `/api/v1/pins?hidden=1` | remove the pins counted in `hidden` → `{removed: n}`. `422` without `hidden=1`. Through a folder-limited token, only the hidden pins inside its folder |

Pins are private: nobody else, admins included, can list them. They are by
id, so a pinned folder that is renamed or moved keeps its pin and lists
under its current name and place.

- `path` is the folders above the pinned one, from the top (`[{id, name}]`,
  like breadcrumbs). A folder you can't open yourself shows as
  `{id: null, name: "…"}`; an admin override names nothing here.
- `location` is the folder it is in, or `null` when you can't open that.
- `thumbnail_from` is set as in a folder listing, when a `thumbnail.png`
  stands in for the folder's cover.
- `hidden` counts pins kept but not listed: the folder is in the trash, or
  you can no longer open it. They come back when it does. They don't count
  toward the 50, and nothing else about them is shown.

### Recently opened by me (per person, web app only)

What you opened in the drive's web app: folder pages you went to and files
you previewed. It is yours alone: nobody else, admins included, can read it,
and it emits no events. These routes answer only the web app's own session;
a token (any kind) gets `403`.

| Method | Path | Result |
| --- | --- | --- |
| GET | `/api/v1/me/visits` | `?kind=folder\|file\|all&limit=` (default 20, at most 100) → `{items: [Node & {path, location, visited_at, visits, frecency}], paused}`, newest first. Only items you can open now are listed. Folders carry `preview` as in a listing |
| POST | `/api/v1/me/visits` | `{node_id}` → 204, always: the answer never says whether the item exists or was recorded |
| DELETE | `/api/v1/me/visits` | clear it all → 204. `?node_id=` removes one item |
| PUT | `/api/v1/me/visits/pause` | stop recording → 204. What is there stays until you clear it |
| DELETE | `/api/v1/me/visits/pause` | start recording again → 204 |

- The first time it is used it is filled once from your own last 90 days in
  the web app (folders listed, files previewed). Clearing it doesn't bring
  that back.
- Opens closer than 30 minutes count as one visit. `frecency` is the visit
  count, each visit counting half as much a week later. It keeps your 200
  items with the highest frecency.
- Nothing is recorded for an item you can't open, one you reach only through
  an admin override, the drive's top folder, generated folders or shortcuts.
- `path` and `location` follow the same rules as for pins.

### Live activity (running tasks)

`GET /api/v1/activity/live?scope=mine|all`. `all` is admins only (403 otherwise).
Poll every ~4 s while visible.

```jsonc
{
  "uploads": [{                    // unfinished uploads (started, not completed)
    "upload_id": "…", "name": "Survey.e57", "size": 65498251264,
    "uploaded_bytes": 1073741824,  // null when not looked up (only the 20 newest are)
    "parent_id": "…", "parent_name": "Site",
    "user": { "id": "…", "name": "…", "email": "…" },  // null for a share-link upload
    "via_link": false, "created_at": "…" }],
  "processing": [{                 // worker jobs on files: newest first, max 50
    "node_id": "…", "version_id": "…", "name": "Plans.pdf",
    "stage": "extract" | "embed",  // extract = checksum + text + thumbnail; embed = search vectors
    "status": "queued" | "running" | "retrying" | "failed",  // failed: last 24 h only
    "attempts": 1, "since": "…", "error": "…" }],        // error only for retrying/failed
  "queue": {                       // admins with scope=all, else null
    "extract": { "queued": 0, "running": 1, "failed_24h": 0 },
    "embed":   { "queued": 3, "running": 0, "failed_24h": 0 } },  // queued leaves out deferred jobs
  "deferred": {                    // admins with scope=all, else absent (Deferred processing)
    "waiting": 5000, "running": 1,
    "folders_waiting_for_uploads": 2, "folders_ready": 1,
    "quiet_minutes": 15, "ceiling_hours": 6 }
}
```

`processing` leaves out deferred jobs still waiting (they are counted in
`deferred`); one the worker has started shows as usual.

`mine` covers the caller's own uploads and the processing of versions they
uploaded; `all` covers everyone's.

## Live updates

`GET /api/v1/stream` (Server-Sent Events). Event name `change`, data:
`{"type": "file.created", "node_id": "…", "parent_id": "…", "seq": 123}`.
An `archive.restored` change also has `"for": "<user id>"`, the person who asked
for the restore (see "Archive tiers").
A change caused by a write through an API token has `"origin": "<token id>"`
(the `id` of that token, as `POST /api/v1/tokens` and the token list give it)
only on that same token's own stream, so a client can ignore its own echoes.
Another token of the same person, a web session and other people get the
change without it, and no other read of the event (activity, the admin log,
webhooks) carries it. Writes from a web session have no origin.
Only for nodes the caller can read. Clients refetch the affected folder.

- The stream opens with `retry: 3000` (reconnect after 3 s) and sends a
  `: ping` comment every 25 seconds. `change` events carry `id: <seq>`, but a
  reconnect with `Last-Event-ID` doesn't replay what was missed: refetch
  after reconnecting.
- `event: transform.run` reports a generated file being built:
  `{item_id, binding_id, path, state, progress?, run_id?, error_step?, error?, size?}`
  ([Generated files and runs](#generated-files-and-runs)).
- `event: change` with `{"type": "folder.changed"}` and nothing else means
  "refetch what you are showing" (generated listings changed).
- `event: notification` (empty data) means your notifications changed:
  refetch the count and, if open, the list ([Notifications](#notifications)).
  Not sent to tokens limited to one folder.
- A slow client may miss events; the stream ends when the person loses
  access (checked every minute).
- The stream is a wake-up, not a log: sync clients that keep a local index
  call [`GET /api/v1/changes`](#changes-feed) after every reconnect (and on
  each `change`), never rely on having seen every event.

### Changes feed

`GET /api/v1/changes?since=<cursor>&limit=<1..500>&folder=<id>` brings a
local index (a sync client's, a desktop drive's) up to date: every node that
changed since the cursor, each once, with its **current** state as you see
it now. Session, API token or device (mount) token; a token limited to one
folder sees that folder only. Not for upload-link visitors.

```json
{"changes": [
   {"seq": 812, "op": "upsert",  "node": {"id": "…", "parent_id": "…", "name": "plan.pdf", "…": "…"}},
   {"seq": 813, "op": "upsert",  "node": {"…": "…", "kind": "folder"}, "resync": "subtree"},
   {"seq": 815, "op": "trashed", "node": {"…": "…", "trashed_at": "…"}},
   {"seq": 816, "op": "removed", "id": "…"},
   {"seq": 820, "op": "resync",  "folder_id": "…"}],
 "next": 820, "has_more": true, "reset": null}
```

- **Cursor.** Pass `next` as `since` next time. It is an integer that never
  goes back; a page that found nothing for you still moves it on. Changes are
  at least once and idempotent (state, not deltas): apply them in order and a
  replay is harmless. Several changes to one node within a page come as one
  entry, at its last `seq`, with the node's current state and `resync:
  "subtree"` if any of them asked for it (a folder shared with you and then
  renamed is still listed whole).
- **`node`** is the same JSON as a listing: `id`, `parent_id`, `kind`,
  `name`, `size`, `current_version` (`id`, `number`, `sha256`, …),
  `updated_at`, `can{}` and the rest. `parent_id` is null when you can't read
  the parent: a folder shared with you directly is a root for you.
- **`upsert`**: created, new version, renamed, moved, restored, sealed,
  managed, its checksum settled (`current_version.checksum_state` from
  `claimed` to `verified` or `mismatch`: see
  [Client checksum](#client-checksum-at-complete)), … Put it where
  `parent_id` says. `resync: "subtree"` marks a folder
  that came into view whole (moved in from where you couldn't see, restored,
  shared with you, unrestricted): list its subtree.
- **`trashed`**: in the trash (you still hold access to it): drop it from the
  live tree.
- **`removed`**: deleted for good, said only about a node you held a grant on
  and, for a token limited to a folder or a `folder=` feed, only when it was
  inside that folder.
- **`resync`**: something in `folder_id`, a folder you can read, left your
  view (moved out, restricted, trashed, deleted) and is not named, since it may
  never have been yours to see. List that folder's children again and drop
  what is gone.
- **Privacy.** A node you can't read never appears, neither its id nor its
  name, nor as a `parent_id`. Moving something out of your view looks like a
  `resync` of the folder it left. Visibility is what listings show you now.
- **`reset`** (non-null; `changes` empty; `next` is the current position):
  discard the index (for `folder=`, that subtree), list again, then carry on
  from `next`. `reason`: `no_cursor` (no `since`: this is how a client gets
  its first cursor, BEFORE its first full listing), `cursor_invalid` (not a
  cursor this drive handed out), `cursor_expired` (older than the history
  kept, or the next change after it is more than 90 days old: the feed reads
  no further back), `access_changed` (your access may have shrunk anywhere: a grant to
  you or your group revoked or expired, by its manager or in an access
  review; your groups, base role or staff standing changed, including by an
  invite; your writes paused or resumed; a group of yours deleted; only the
  people affected are reset), `scope_lost` (`folder` is no longer yours to read;
  the same answer for one that never existed).
- **When access changes.** Gained: an `upsert` with `resync: "subtree"`.
  Lost: a `reset` when it was a grant naming you (or your group, or all
  staff), a `resync` of the parent you can still read when a folder was
  restricted above you or moved away. Clients must handle both.
- **Horizon.** Only committed history is read: while an open transaction
  holds the event log back, the answer is `changes: []`, `next = since`,
  `has_more: false` with `Retry-After: 1`. Without `since` it is the same
  with `next: 0` and no `reset`: that is not a cursor; ask again. A page
  can also end short of the newest writes (`has_more: false`); poll again
  on the next wake-up rather than treating one answer as "everything so far".
- **`folder=`** narrows to that subtree (404 `not_found` without `since` when
  you can't read it). Something moved out of it is a `resync` of the folder
  it left.
- **Limits.** `limit` defaults to 200 (at most 500, else 422); a page looks
  at most 2,000 events. 60 requests a minute per credential (each device or
  API token; browser sessions together), 240 a minute per person across all
  of them: 429 `rate_limited` with `Retry-After`. Poll on stream wake-ups, else
  every 30–60 s.

## Notifications

The bell: a per-person inbox. Off unless the operator turns it on;
`GET /api/v1/config` then has `notifications: true`, and every route here
answers 404 while it is off. Each person reads and changes only their own
notifications (another person's id is 404). Tokens limited to one folder get
403; read-only tokens may list but not mark.

What makes a notification:

- `link.upload`: files sent through an upload link you're subscribed to.
  One visitor's batch is one notification that grows ("12 files uploaded to
  …") and says when they finish. The link's creator is subscribed unless
  they untick it; its managers may add people who can see the folder.
- `share.received`: someone gave you access to an item directly (not
  through a group or everyone). What one person shares with you within 15
  minutes is one notification that grows ("Carl shared 3 items with
  you", `items` the first few; `href` their folder when they share one you
  can open, otherwise `/shared`); one item shared twice is one item.
- `link.added`: someone added you to an upload link's notifications. It
  names who, and its `subscription_id` stops it (no `subscription_id` once
  stopped; the new one if you subscribe again).

Privacy: rows are checked against your own access when you read them. A
notification about something you can't open now is left out of the list
and the counts, and file names are today's names, never the names at the
time. An admin's override inside restricted folders never counts.

| Method | Path | Body / query | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/notifications` | `view?` (`inbox` default: not done; `unread`; `done`), `kind?`, `cursor?`, `limit?` (30, at most 50) | `{items: Notification[], next_cursor, unseen, unread}`, newest activity first |
| GET | `/api/v1/notifications/count` | | `{unseen, unread}` (each at most 100; the badge shows `unseen`) |
| POST | `/api/v1/notifications/seen` | `{through?}` | `{unseen: 0}`: the bell was opened (clears the badge, not unread) |
| POST | `/api/v1/notifications/read` | `{ids}` (1–100) or `{all: true}` | `{unread}` |
| PATCH | `/api/v1/notifications/{id}` | `{read?, done?}` | Notification. Done moves it out of the inbox into Done, kept 90 days |
| GET | `/api/v1/notification-subscriptions` | | `{items}`: your subscriptions, `{id, kind, link, folder, added_by, reason, created_at, paused}`. `paused` (and no folder) when you can't see the folder now |
| DELETE | `/api/v1/notification-subscriptions/{id}` | | 204: stop one (the "Stop" button) |
| POST | `/api/v1/notification-subscriptions/{id}/restore` | | 204: undo your own Stop within 10 minutes; it comes back as it was (same id, reason, who added you). 404 after that, or once you can't see the folder or the link no longer takes uploads |
| GET | `/api/v1/notification-prefs` | | `{tz, matrix, channels, kinds}` |
| PUT | `/api/v1/notification-prefs` | `{tz?, matrix?}` | Preferences. `matrix` is `{kind: {channel: bool}}`; today the only channel is `inapp`, which can't be switched off (422) |
| PUT | `/api/v1/links/{id}/subscription` | | LinkSubscriber: tell me about this upload link's uploads (its managers). 422 when the link already notifies its creator and 20 people |
| DELETE | `/api/v1/links/{id}/subscription` | | 204: stop telling me (anyone subscribed) |
| GET | `/api/v1/links/{id}/subscribers` | | `{items: LinkSubscriber[]}` (the link's managers) |
| POST | `/api/v1/links/{id}/subscribers` | `{user_id}` | LinkSubscriber (201). The link's managers; 422 unless the person can see the folder with their own access; at most 20 per link besides its creator (checked under a per-link lock) |
| DELETE | `/api/v1/links/{id}/subscribers/{user_id}` | | 204 (the link's managers, or that person) |
| GET | `/api/v1/links/{id}/subscribers/candidates` | `q` | `{items: [{id, name, email, subscribed}]}`: up to 10 people matching `q` who can see the folder (the "Also notify" picker) |
| GET | `/api/v1/nodes/{id}/notify-candidates` | `q` | The same picker before the link exists (share permission on the folder) |
| GET | `/api/v1/link-sessions/{id}` | | One visitor's batch: `{id, stage, who, link, folder, files_started, files_done, bytes, hidden, items, started_at, last_file_at, finished_at, ended_by}`. For the folder's managers, and subscribers who can see it; visitor place and browser only for managers |
| GET, HEAD | `/api/v1/link-sessions/{id}/zip` | | The batch's files you can read, as one zip |

```jsonc
// Notification
{ "id": "…", "kind": "link.upload", "stage": "open" | "finished" | "stopped",
  "text": "Sam (via 'Avengers Tower – structural drawings') is uploading to Avengers Tower",
  "segments": [{"t": "actor", "v": "Sam …"}, {"t": "text", "v": " is uploading to "}, {"t": "subject", "v": "Avengers Tower"}],
  "body": "3 files so far · name given by the uploader",
  "href": "/uploads/<session id>", "secondary_href": "/f/<folder id>?sel=<file id>",
  "subject": {"id": "…", "name": "Avengers Tower", "kind": "folder"},
  "actor": {"kind": "user" | "link" | "system", "name": "…", "given": "Sam", "visitor_no": 1, "place": "Sydney, AU", "browser": "Safari on macOS"},
  "link": {"id": "…", "label": "…"}, "session_id": "…",
  "item_count": 3, "new_since_read": 0, "total_bytes": 52345,
  "items": [{"id": "…", "name": "plan.pdf", "kind": "file", "size": 123, "mime": "application/pdf", "parent_id": "…"}],  // up to 5
  "reason": "link_creator", "why": "You made this upload link.", "subscription_id": "…",
  "first_at": "…", "last_at": "…", "seen": false, "read": false, "done": false }
```

Text is plain: render it as text, never as HTML. Names typed by visitors,
and the file and folder names a notification shows (an uploader chose them),
are cleaned of control and direction-changing characters; the stored names
are not changed. `place` and
`browser` appear only for the folder's managers.

Limits: a link makes at most 20 new notifications per person an hour (after
that one "Many uploads through …" row grows instead); a notification lists
at most 1,000 files; each person keeps at most 2,000; Done and read rows go
after 90 days. When 50,000 notifications are waiting to be worked out (a
flood), new ones are dropped rather than queued: the upload, grant or other
action itself always goes through, and each drop is counted and logged.

Events: `link.upload_session.finished` (`node_id` the link's folder; data
`{session_id, link_id, ended_by: "client"|"idle"|"revoked", stage}`; no
file or byte counts, which could include files since moved where a webhook's
owner can't see: each file had its own `file.created`). It is delivered to
webhooks. `notification.subscribed` and `notification.unsubscribed`
(`node_id` the link's folder; data `{kind, link_id, subscriber_id, by}`) are
private to the people involved and the link's managers: never sent to
webhooks or the live stream, and left out of item and folder activity
(`include_routine` too) unless the actor is `admin_override`. The admin
audit log (`GET /api/v1/admin/events`) keeps them. An admin managing a link's
notifications inside a restricted folder without a grant does so by override:
adds and removals are recorded with actor `admin_override`, and so are reads
of the subscribers (with their emails) or of the picker, as
`notification.subscribers_viewed` (data `{what: "subscribers"|"candidates",
link_id?}`).

## Tokens

An API token acts as the person (or service account) it belongs to, never
with more access than they have. People make and revoke their own on the
Tokens page or here; admins make service accounts' tokens
([Service accounts](#service-accounts)).

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/tokens` | | `{items: Token[]}`: the caller's live tokens, API and mount (`kind`) |
| POST | `/api/v1/tokens` | `{name, read_only, root_node_id?, expires_at?}` | 201 `{token: "odt_…", …Token}`. The secret is in this answer only. |
| DELETE | `/api/v1/tokens/{id}` | | 204. Anything using the token stops at once. |

> **Permission:** making a token needs the `api_access` capability and a
> signed-in session. A token can't make tokens (403).

- `read_only: true`: the token can only GET and HEAD. Anything else is 403
  "this token is read-only", except `POST /api/v1/index-states`, which only
  reads.
- `root_node_id`: the token reaches only that folder and what is inside it.
- `expires_at`: RFC 3339; `null` or left out means it never expires.

```jsonc
// Token (the secret `token` appears only in the create answer)
{ "id": "…", "name": "CI", "prefix": "odt_AbC123", "kind": "api",
  "read_only": true, "root_node_id": null,
  "expires_at": "2027-01-01T00:00:00Z", "last_used_at": null, "created_at": "…" }
```

## Webhooks

A webhook posts each change in a folder (and, by default, everything below
it) to a URL. The walkthrough, including signature checks in curl, JavaScript
and Python, is [Webhooks](guide-webhooks.md).

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/nodes/{id}/webhooks` | | `{items: Webhook[]}` on that folder (Manage) |
| POST | `/api/v1/nodes/{id}/webhooks` | `{url, event_types?, include_descendants?}` | 201 `{secret: "whsec_…", …Webhook}`. The secret is in this answer only. |
| DELETE | `/api/v1/webhooks/{id}` | | 204 (Manage on its folder) |
| GET | `/api/v1/webhooks/{id}/deliveries` | | `{items: Delivery[]}`: the newest 100 (Manage on its folder) |

> **Permission:** the `webhooks` capability, and Manage on the folder for a
> person. A service account may watch any folder it can read. Listing,
> deleting and reading deliveries need Manage, which a service never has:
> today an admin does those for it.

- `url` must be `https` and reach a public internet address: private,
  internal and local addresses are refused (422 when the URL names one;
  otherwise the delivery fails). Redirects aren't followed. The item must be
  a folder (422 otherwise).
- `event_types` defaults to `["*"]`, every significant event (the event types
  in [Core shapes](#core-shapes)). Routine events are never delivered, nor
  link subscription changes (`notification.subscribed`/`.unsubscribed`).
- `include_descendants` defaults to `true`.
- Deliveries carry only events on items the subscriber can read.

```jsonc
// Webhook
{ "id": "…", "node_id": "…", "url": "https://encoder.example/hook",
  "event_types": ["file.created"], "include_descendants": true,
  "created_by": { "id": "…", "name": "Encoder" }, "created_at": "…" }

// Delivery
{ "id": "…", "event_id": "…", "event_type": "file.created",
  "status": "pending" | "delivered" | "failed", "attempts": 1,
  "response_code": 200 | null, "last_error": "" , "created_at": "…", "delivered_at": "…" | null }
```

**What the drive sends.** `POST <url>` with:

```http
Content-Type: application/json
User-Agent: pock-drive-webhooks/1
X-Drive-Event: file.created
X-Drive-Delivery: 0193…        (the same on every retry of this delivery)
X-Drive-Signature: sha256=5f1c…

{"id": "<event id>", "type": "file.created", "at": "2026-11-22T01:02:03Z",
 "actor": {"kind": "user" | "service" | "link" | "system", "id": "…", "name": "…"},
 "data": {…},
 "node": {"id": "…", "name": "f0001.exr", "kind": "file", "parent_id": "…",
          "path": "/Projects/Renders/job-42/f0001.exr", "uri": "https://drive.example.com/n/<id>"}}
```

The body is fixed when the event is matched to the webhook: `node` is the
item as it was then, and is left out when it no longer existed.

**Signature.** `X-Drive-Signature` is `sha256=` and the lower-case hex
HMAC-SHA256 of the raw request body, keyed with the whole secret (including
`whsec_`). Compare in constant time. There is no timestamp in the signature:
drop repeats by `X-Drive-Delivery`.

**Retries.** Only a 2xx answer within 10 s counts. Otherwise the delivery is
retried with backoff, starting at 10 s and doubling up to 30 min between
tries, for 24 h; then it is `failed`. Every try sends the same body. A
delivery whose subscriber can no longer read the item (or has lost the
`webhooks` capability) is not sent again and is `failed` at once.

**Every event.** Each matching event gets one delivery, including an event
whose transaction committed after a later event's. A delivery is made once
no transaction that could still add an earlier event is open, so while a
long transaction is open anywhere on the database server new deliveries
wait for it to end (the API logs a warning after 30 s).

## Devices

A device is a computer linked to the drive by the Finder mount (the drive
app). Linking is the device-code flow in
[Mount and WebDAV](guide-mount.md#the-drive-app-and-device-linking).

| Method | Path | Result |
| --- | --- | --- |
| GET | `/api/v1/devices` | `{items: Device[]}`: the caller's linked devices |
| DELETE | `/api/v1/devices/{id}` | 204: unlinks it and revokes its mount token |
| GET | `/api/v1/device-links/{code}` | what a device asking to link says about itself, for the approval page |
| POST | `/api/v1/device-links/{code}/approve` | 200 with the link as `GET` shows it: the device's next poll gets its token (needs the `mount` capability) |
| POST | `/api/v1/device-links/{code}/deny` | 200 with the link |
| GET | `/api/v1/admin/devices` | `{items: Device[]}` with `user`, for every person, including devices revoked in the last 30 days (admins) |

`platform` is what the app sends with `POST /api/mount/v1/link` and each
heartbeat: `windows`, `macos` or `linux` (any short lowercase name is kept;
anything else is ignored). `""` when it never said.

```jsonc
// Device
{ "id": "…", "client": "pock-drive", "machine": "Ada's MacBook Pro",
  "app_version": "1.4.0", "platform": "macos", "read_only": false, "state": "mounted",
  "mount_path": "/Volumes/Pock Drive", "error_code": "",
  "last_heartbeat_at": "…" | null, "created_at": "…" }
```

## Client releases

The desktop drive app updates itself from the drive. Each release is a
manifest signed with Ed25519 by the release pipeline; the drive keeps only
public keys, checks the signature, the manifest and every file's size and
SHA-256 before publishing, and serves the manifest byte for byte. **Clients
must verify the signature themselves**, with keys built into the app: the
drive is where releases are found, not why they are trusted.

### Public routes (no sign-in)

Rate limited per IP like every unauthenticated route. They carry nothing
but the release: no people, no drive contents.

| Method | Path | Result |
| --- | --- | --- |
| GET | `/api/client/v1/releases/{channel}.json` | `stable` or `beta`: `{channel, manifest, signature: {alg: "ed25519", key_id, sig}}`. `manifest` is the base64 of the exact signed bytes, `sig` the base64 signature over them. `Cache-Control: public, max-age=60` and an `ETag` (`If-None-Match` answers 304). 404 when the channel has nothing published |
| GET | `/api/client/v1/artifacts/{version}/{file}` | 302 to a 5-minute download URL, `Cache-Control: no-store`. Any file of any published release (a rollback needs older ones); 404 otherwise |
| GET | `/api/client/v1/download/{platform}` | 302 to the current stable `installer` for that platform (the artifacts route). 404 for an unknown platform or none published |

A client verifies `sig` over the decoded `manifest` bytes with the key
named by `key_id`, then parses only those bytes:

```jsonc
{ "schema": 1, "product": "pock-drive", "channel": "stable",
  "version": "1.4.2",                       // semver; build metadata not allowed
  "published_at": "2026-11-24T03:00:00Z",
  "rollback": false,
  "min_supported": "1.3.0",                 // optional: older apps must update before mounting
  "driver": { "name": "winfsp", "min_version": "2.0" },  // optional
  "notes": "…",
  "artifacts": [
    { "platform": "windows-x64", "role": "installer", "file": "PockDriveSetup-1.4.2-x64.exe",
      "url": "/api/client/v1/artifacts/1.4.2/PockDriveSetup-1.4.2-x64.exe",
      "size": 48213504, "sha256": "…", "min_os": "10.0.19045" },   // min_os optional
    { "platform": "windows-x64", "role": "update", "file": "pock-drive-1.4.2-x64.exe", … } ] }
```

- `role`: `installer` (a first install) or `update` (what the app's
  self-updater swaps in); at most one of each per platform. File types are
  the pipeline's choice.
- Platforms: `windows-x64`, `windows-arm64`, `macos-universal`,
  `macos-arm64`, `macos-x64`, `linux-x64`, `linux-arm64`.
- After a download, check `size` and `sha256` against the manifest.
- Ignore a manifest whose `published_at` is older than the newest you have
  accepted (a replayed old manifest). Ignore keys you don't know: every key
  served was checked at publish, and unknown ones are refused there.

### Publishing

Admins, or a service account with the `publish_client_releases`
capability (Admin › People › Services). Not through a device's token or a
token limited to a folder. 30 writes an hour per account.

| Method | Path | Body → Result |
| --- | --- | --- |
| POST | `/api/v1/client-releases/artifacts` | `{version, file, size, sha256?}` → 201 `{url, method: "PUT", headers, expires_at}`: PUT the bytes there within an hour, sending every header. 409 when a published release already has that file |
| POST | `/api/v1/client-releases` | `{manifest: "<base64>", signature: {alg?: "ed25519", key_id, sig}}` → 201 the release (below) |
| GET | `/api/v1/client-releases` | `{items: [release], channels, platforms}`: every release, newest first (200 at most) |
| POST | `/api/v1/client-releases/{channel}/current` | `{release_id}` → 204: point the channel at one of its earlier releases |

Publishing checks, in order: a key is configured (else 501
`not_configured`); `key_id` is one of them and the signature verifies (422
`invalid`); the manifest's shape as above, with unknown keys refused and
each `url` exactly `/api/client/v1/artifacts/{version}/{file}` (422
`invalid`); every file is in storage with that size and SHA-256, hashed by
the drive (422 `artifact_mismatch`, naming the file); then, against the
channel's current release, `published_at` must be later and `version`
higher unless the manifest says `rollback: true` (409 `release_not_newer`).
The new release becomes the channel's current one. History is kept.

Pointing a channel back at an earlier release (`…/current`) is an
emergency stop: apps already on a newer version keep it, since what they
now fetch is older. A real downgrade is a new manifest with
`rollback: true` and a later `published_at`.

```jsonc
// release (GET /api/v1/client-releases)
{ "id": "…", "channel": "stable", "version": "1.4.2", "published_at": "…",
  "rollback": false, "min_supported": "1.3.0", "key_id": "…", "current": true,
  "created_by": { "id": "…", "name": "Release pipeline" }, "created_at": "…",
  "artifacts": [{ "platform": "windows-x64", "role": "installer", "file": "…", "size": 48213504, "sha256": "…" }] }
```

Events (audit): `client_release.published`, `client_release.current_set`.

## Service accounts

A service account is a principal that isn't a person: the render farm writing
frames, an encoder turning them into video, a bot. It belongs to the drive,
not to whoever set it up, so it keeps working when they leave. Admins manage
them under Admin → People → Services.

- It **never signs in**; it works only with tokens an admin makes for it.
- It **reaches only folders shared with it**, like a guest: it isn't staff, so
  "All staff" access doesn't apply. Share a folder with it from the folder's
  Share dialog (it shows with a *Service* badge). It can be Viewer, Contributor
  or Editor, never Manager (it couldn't reshare). Folders it creates or copies
  are its own to change, but it doesn't become their manager.
- **No external identity provider decides about it**: the drive's own
  records are the whole story. Turning a service off stops all its tokens at once.
- It may watch any folder it can read with a webhook (people need Manage).
  Deliveries only ever carry items the subscriber can read.
- New services may use the API and webhooks; share links, upload links and the
  Finder mount are off until an admin turns them on.
- `access_check: true` is a stored switch reserved for services (only
  services can have it); no endpoint in this version uses it.
- `guard_exempt: true` trusts it with bulk changes: the mass-delete and
  ransomware guard doesn't pause it. Use it for render farms and encoders that
  overwrite thousands of files, nothing else.
- In audit events and webhooks its actor is `{"kind": "service", id, name}`.
  It has no email address (the API leaves it empty).

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/admin/services` | | `{items: Service[]}`, turned-off ones last |
| POST | `/api/v1/admin/services` | `{name, description?, capabilities?, guard_exempt?}` | 201 `Service`. 409 when the name is taken. `capabilities`, when sent, is the whole set (keys left out are off); without it the service gets `api_access` and `webhooks`. |
| GET | `/api/v1/admin/services/{id}` | | `Service` |
| PATCH | `/api/v1/admin/services/{id}` | any of `{name, description, capabilities, guard_exempt, disabled}` | `Service`. `capabilities` may be partial: only the keys sent change. 422 for a key that is not a capability. |
| GET | `/api/v1/admin/services/{id}/tokens` | | `{items: Token[]}` |
| POST | `/api/v1/admin/services/{id}/tokens` | `{name, read_only, root_node_id?, expires_at?}` | 201 `{token: "odt_…" (shown once), …Token}`. `root_node_id` must be a folder shared with the service (else 422). |
| DELETE | `/api/v1/admin/services/{id}/tokens/{token_id}` | | 204 |
| GET | `/api/v1/admin/managed-folders` | | `{items: [{id, name, path, managed_by, since, message?, trashed}]}`, every managed folder by path ([Managed folders](#managed-folders)) |

`Service` is a `User` (`kind: "service"`, `description`, `capabilities`,
`guard_exempt`, `disabled_at`) plus `created_at`, `created_by`, `tokens` (live),
`folders` (shared with it, not ones it made) and `last_used_at`. What it can
reach: `GET /api/v1/admin/access-review/people/{id}`. Events:
`service.created`, `service.updated`, and `token.created`/`token.revoked`
with `service_id` and `service_name`.

**Example: render farm → encoder.** Make two services. Share `Projects/Renders`
with *Render farm* (Editor) and with *Encoder* (Editor); give each a token and
turn on *Trusted with bulk changes* for the farm.

1. The farm creates `Renders/job-42/` (`POST /api/v1/nodes/{renders}/folders`)
   and uploads each frame with the upload flow above
   (`POST /api/v1/uploads` → PUT to the URL(s) → `…/complete`), or, with the
   Finder mount turned on for it, a plain WebDAV `PUT`.
2. The encoder subscribes once:
   `POST /api/v1/nodes/{renders}/webhooks {"url": "https://encoder…/hook", "event_types": ["file.created"], "include_descendants": true}`,
   checks `X-Drive-Signature` on each delivery, and when a job's last frame
   arrives reads the frames (`GET /api/v1/nodes/{id}/content`) and uploads the
   video next to them.

## People, groups and audit (admins)

Everything here needs an admin (403 otherwise). People are accounts the drive
keeps itself ([Identity and access](#identity-and-access)).

| Method | Path | Body / query | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/admin/users` | `q?` | `{items: User[], next_cursor: null}`: people (service accounts are under [Service accounts](#service-accounts)), at most 500, not paged; narrow with `q` |
| PATCH | `/api/v1/admin/users/{id}` | `{base_role?, capabilities?}` | User. `capabilities` may be partial: only the keys sent change. 422 for a key that is not a capability and for `access_check: true` on a person. With staff domains configured, only staff can be members or admins (422); you can't remove your own admin role (422). |
| POST | `/api/v1/admin/invites` | `{email, username?, password?, name, base_role?: "guest" \| "member" \| "admin", expires_at?, reason?}` | 201 User. Creates the person's account (or re-enables and updates an existing one with that email); `base_role` defaults to `guest`. With `password` they can sign in with it at once; otherwise they sign in through the identity provider (OIDC mode). With staff domains configured, `member` is only for staff addresses (422). No email is sent. |
| POST | `/api/v1/admin/users/{id}/revoke` | `{reason}` | User with `disabled_at`. Turns the account off and ends their sessions; files and folder grants stay, and an admin can invite them again. You can't revoke yourself (422). |
| GET | `/api/v1/admin/access` | | `{central, items: [{email, name, role, permissions, enabled, expires_at, updated_at}]}`: the grant list kept by an external access service, when the deployment plugs one in (including invited people who haven't signed in). With the built-in local accounts (local, OIDC and dev modes) it is `central: false` and no items. |
| GET | `/api/v1/admin/groups` | | `{items: [{id, name, member_count}]}` |
| POST | `/api/v1/admin/groups` | `{name}` | 201 Group |
| PATCH | `/api/v1/admin/groups/{id}` | `{name}` | 204 |
| DELETE | `/api/v1/admin/groups/{id}` | | 204 |
| GET | `/api/v1/admin/groups/{id}/members` | | `{items: User[]}` |
| POST | `/api/v1/admin/groups/{id}/members` | `{user_id}` | 204 |
| DELETE | `/api/v1/admin/groups/{id}/members/{user_id}` | | 204 |
| GET | `/api/v1/admin/events` | `type`, `actor_id`, `node_id`, `include_routine`, `cursor`, `limit` (100, max 200) | page of Event |
| GET | `/api/v1/admin/stats` | | `{storage_bytes, files, folders, users, guests, active_links, jobs_queued, embed_backlog, jobs_deferred, deferred_folders_waiting}`: `jobs_deferred` are the low-priority jobs waiting (included in `jobs_queued`), `deferred_folders_waiting` the folders whose deferred work still waits for their uploads to go quiet |

Pausing a person's writes (`/api/v1/admin/users/{id}/pause`) is part of the
[mass-delete guard](#mass-delete-and-ransomware-guard).

### Capabilities

A capability is a switch on a person or service, set by admins. Members start
with the first five on; guests start with none, and a guest's
`public_links`, `upload_links`, `webhooks` and `manage_transforms` stay off
whatever is stored.

| Capability | Lets them |
| --- | --- |
| `public_links` | make view and download share links |
| `upload_links` | make upload links |
| `api_access` | make and use API tokens (and so MCP) |
| `webhooks` | make webhooks, and receive deliveries |
| `mount` | link devices (the Finder mount), use WebDAV, approve device links |
| `manage_transforms` | manage transforms; seal folders they manage |
| `access_check` | reserved for services (setting it on a person is 422); no endpoint in this version uses it |
| `manage_databases` | where the service can edit a database, also register its statements, migrate it and edit rows (services only; setting it on a person is 422; [Databases](#databases)) |
| `managed_folders` | claim a folder it can edit, so that only it changes the folder's structure (services only; setting it on a person is 422; [Managed folders](#managed-folders)) |
| `defer_processing` | upload with `processing` `deferred` or `none` ([Deferred processing](#deferred-processing)); off by default for everyone |

### Admin overview

`GET /api/v1/admin/overview?days=30` (admins; `days` 1 to 365, default 30,
and any other value also means 30) →

```jsonc
{
  "totals": { …same as /admin/stats… },
  "health": {
    "db": "ok", "s3": "ok" | "unreachable",
    "embedder": "ok" | "unreachable" | "disabled",
    "jobs": { "queued": 3, "running": 1, "failed_24h": 0,     // queued and oldest leave out deferred jobs
              "oldest_queued_seconds": 12, "last_finished_at": "…" | null }
  },
  "daily": [ { "date": "2026-10-01", "uploads": 12, "upload_bytes": 123, "downloads": 40,
               "active_users": 5, "searches": 18, "link_uses": 2 } ],   // one row per day, oldest first, zero-filled
  "storage": [ { "date": "2026-10-01", "bytes": 1234567 } ],             // cumulative stored bytes (all versions, not purged)
  "jobs":    [ { "kind": "extract", "status": "done", "count": 120 } ],
  "failures":[ { "id": 7, "kind": "embed", "last_error": "…", "attempts": 8, "at": "…" } ], // last 20 failed jobs
  "top_folders": [ { "id": "…", "name": "Projects", "bytes": 123, "files": 40 } ],  // top-level folders by size, top 10
  "active_people": [ { "id": "…", "name": "Ada", "email": "…", "events": 120, "last_seen_at": "…" } ] // top 10 in window
}
```

### Identity and access

Who may use the drive is decided by an access decider, asked on every
authenticated request; it fails closed. The built-in one reads the drive's
own records: a person an admin revoked can't sign in, and base roles are set
by drive admins (the rows above). Sign-in is a local username and password,
or, in OIDC mode, the configured OpenID Connect provider; either way the
account itself lives in the drive.

A deployment can plug in an external decider that also assigns base roles.
Then a role it assigns applies on the person's next request, and the invite,
base-role, revoke and access rows above go through it. Its refusals pass
through: 403 (`forbidden`), 422, and 503 `access_unavailable` when it can't
be reached.

## Governance: holds, retention, the guard, access reviews, storage

Everything here is under `/api/v1/admin` and admin-only (403 otherwise).
Every change is an event in the admin audit log.

### Legal holds

| | |
|---|---|
| `GET /api/v1/admin/holds` `?active=1` | `{items: Hold[]}`, newest first; `active=1` leaves out released ones. |
| `POST /api/v1/admin/holds` `{node_id, reason}` | 201 Hold. Folders only; `reason` is required (≤ 2000 chars). A folder can carry several holds. |
| `POST /api/v1/admin/holds/{id}/release` `{reason}` | Hold, released. 404 when already released. |

```jsonc
// Hold
{ "id": "…", "node": { "id": "…", "name": "Contracts", "path": "/Matter/Contracts" },
  "reason": "…", "created_by": UserRef, "created_at": "…",
  "released_at": "…" | null, "released_by": UserRef | null, "release_reason": "…" | null }
```

While a folder is held, nothing at or under it can be trashed, deleted
forever (also items already in the trash), or moved out, and the folder
itself (or a folder above it) can't be trashed or moved: 423 `legal_hold`.
The message names the folder, never the reason. Renames, moves within the
folder, restores from the trash and new versions are allowed, since the
old versions are kept: no stored version under a hold can be deleted, which
the database enforces too. Events: `hold.placed`, `hold.released`.

### Folder policies: retention, quota and indexing

| | |
|---|---|
| `GET /api/v1/admin/policies` | `{items: FolderPolicy[]}`: folders with a retention period, quota or indexing mode. |
| `GET /api/v1/admin/folders/{id}/policy` | FolderPolicy for any folder, with what it inherits. |
| `PUT /api/v1/admin/folders/{id}/retention` `{days}` | FolderPolicy. `days` 1–36500, `null` clears. |
| `PUT /api/v1/admin/folders/{id}/quota` `{bytes}` | FolderPolicy. `bytes` > 0, `null` clears. |
| `PUT /api/v1/admin/folders/{id}/indexing` `{mode}` | FolderPolicy. `mode` `"light"`, `"full"`, or `null` to inherit. |

```jsonc
// FolderPolicy
{ "node": { "id", "name", "path" }, "retention_days": 30 | null,
  "effective_retention_days": 30 | null,   // the longest here or above
  "quota_bytes": 1073741824 | null, "used_bytes": 1234,   // used_bytes: what the quota counts
  "indexing": "light" | "full" | null,     // set on this folder
  "effective_indexing": "light" | "full",  // the nearest set here or above, else "full"
  "holds": Hold[],                          // active holds here or above
  "updated_by": UserRef | null, "updated_at": "…" | null }
```

- **Retention:** content under the folder can be trashed at any time, but is
  deleted forever (by a person or by trash auto-purge) only once it is
  `days` old: 423 `retention_period` until then. Age is from the newest of the
  item's creation and its newest version. The longest period above an item
  applies. Event: `folder.retention_set`.
- **Indexing:** `light` is for render output and image sequences. Pictures
  and other binaries under the folder get their thumbnail and preview only:
  no OCR, no passages, no embedding (`index_state` `skipped`; search finds
  them by name). Documents and video/audio are still read in full, so a
  render's `master.mp4` keeps its frames, sound and transcript. The nearest
  folder at or above a file that sets a mode decides, so `full` below a
  `light` folder undoes it there. Applies to files extracted after the
  change (new uploads, new versions, re-extracts). Event:
  `folder.indexing_set`.
- **Quota:** counts every stored version, the trash and uploads in flight
  under the folder. An upload start, or a move in, that wouldn't fit is
  refused with 413 `quota_exceeded` and a message such as "“Alpha” has a quota
  of 1.0 GiB and holds 980 MiB, so 50 MiB more doesn't fit. Empty its trash,
  or ask an admin to raise the quota." Nested quotas all apply. Uploads
  already started finish. Event: `folder.quota_set`.

### Settings

| | |
|---|---|
| `GET /api/v1/admin/settings` | Settings. |
| `PATCH /api/v1/admin/settings` | Settings. Send only what changes, e.g. `{"guard": {"delete_threshold": 100}}`. Event: `settings.updated`. |

```jsonc
// Settings (defaults shown)
{ "trash_purge_days": 0,          // 0 = off; else items trashed this long ago are deleted forever
  "guard": { "enabled": true, "window_minutes": 10, "delete_threshold": 200,
             "overwrite_threshold": 200, "suspicious_threshold": 20,
             "auto_pause": "suspicious" } }   // "suspicious" | "all" | "off"
```

**Trash auto-purge** runs every minute while on, at most 200 items a run. It
skips anything under a hold or still in a retention period, deletes the
objects, and records `node.purged` with `data.auto: true` from the system.

### Mass-delete and ransomware guard

Every minute the guard looks at each person's changes in the last
`window_minutes` (not counting bulk restores) and opens an incident when:

- `mass_delete`: trashed + deleted forever ≥ `delete_threshold`;
- `mass_overwrite`: new versions ≥ `overwrite_threshold`;
- `ransomware`: suspicious changes ≥ `suspicious_threshold`. Suspicious: a
  rename that changes the extension (`a.dwg` → `a.dwg.locked`), or a new
  version whose type changed, or whose first 64 KiB went from ordinary
  (entropy < 7.0 bits/byte) to random-looking (≥ 7.5).

A person has at most one open incident; a later burst updates it. Once
resolved, changes before the resolution aren't reported again. Each opened
incident is an `incident.opened` event on the drive root (so webhooks on the
root receive it), with `data` `{incident_id, actor_id, actor_email, actor_name,
rules, counts, window_start, window_end, paused}`; growth is `incident.updated`.

With `auto_pause: "suspicious"` (default) a ransomware incident also pauses
the person's writes; `"all"` pauses on any incident. Paused people can still
read and download everything they could; every change is refused with 423
`writes_paused`. `GET /api/v1/me` shows `user.writes_paused_at`.

| | |
|---|---|
| `GET /api/v1/admin/incidents` `?status=open\|resolved` | `{items: Incident[]}`, newest first. |
| `GET /api/v1/admin/incidents/{id}` | Incident. |
| `POST /api/v1/admin/incidents/{id}/resolve` `{note, resume_writes?}` | Incident. `note` required. `resume_writes: true` also resumes the person. Event: `incident.resolved`. |
| `POST /api/v1/admin/users/{id}/pause` `{reason}` | User. Pause by hand (`reason` required). |
| `POST /api/v1/admin/users/{id}/resume` `{reason?}` | User. |

Admins can't pause or resume themselves (422). Events: `user.writes_paused`,
`user.writes_resumed`.

```jsonc
// Incident
{ "id": "…", "actor": { "id", "name", "email" }, "rules": ["ransomware"],
  "status": "open" | "resolved", "window_start": "…", "window_end": "…",
  "counts": { "trashed": 0, "purged": 0, "overwritten": 6, "renamed": 1, "suspicious": 7 },
  "samples": [{ "node_id", "name", "type": "file.updated", "why": "content became random-looking (entropy 4.1 → 8.0 bits/byte)", "at" }],
  "paused": true,          // the guard paused them for this incident
  "actor_paused": true,    // they are paused now
  "created_at", "updated_at", "resolved_at", "resolved_by", "resolution" }
```

### Bulk restore

`POST /api/v1/admin/bulk-restore` undoes one person's changes in a window:

```jsonc
{ "incident_id": "…" }                                   // its person and window, or
{ "actor_id": "…", "from": "…", "to": "…" }              // at most 31 days
// optional: "restore_trash": true, "rollback_versions": true, "revert_renames": true, "dry_run": false
```

- `restore_trash`: items they trashed in the window and are still in the trash.
- `rollback_versions`: files whose current version is theirs from the
  window go back to the newest version from before it (as a new version,
  nothing lost).
- `revert_renames`: names go back to what they were before the window.

`dry_run: true` returns the same report without changing anything, so the
UI can show it first. Runs are idempotent: what's already back is skipped.
Each run makes at most 500 changes; `remaining` > 0 means run again.
Changes are made by the admin through the `system` channel, so they never
trip the guard. Event: `restore.bulk`.

```jsonc
{ "dry_run": false, "actor_id", "from", "to",
  "trash":    { "count": 12, "items": [{ "node_id", "name", "path", "at", "detail"?, "error"? }] },
  "versions": { "count": 6, "items": [...] },
  "renames":  { "count": 1, "items": [{ ..., "detail": "a.dwg.locked → a.dwg" }] },
  "purged": 0,          // count deleted forever in the window: can't come back
  "created": 0,         // count of new files they made in the window, left alone
  "failed": [...],      // items with "error", e.g. a name now taken
  "remaining": 0 }
```

### Access reviews

| | |
|---|---|
| `GET /api/v1/admin/access-review/people` | `{items: [{user, direct_grants, group_grants, active_links, devices, next_expiry}]}`. |
| `GET /api/v1/admin/access-review/people/{id}` | `{user, groups, grants, links, devices, tokens}`: everything a person can reach. Each grant has `node {id,name,path}`, `via` (`direct`, `group` or `all_staff`) and `last_access_at` (their last read or change under it, within 90 days, else null). `links` are the share links they made. |
| `GET /api/v1/admin/access-review/stale` `?days=30` | `{items: Grant[]}`: grants to guests older than `days` that the guest hasn't used in `days`, with `user`, `node`, `last_seen_at`. |
| `GET /api/v1/admin/access-review/expiring` `?days=14` | `{grants: Grant[], links: Link[]}` that expire within `days`. |
| `POST /api/v1/admin/access-review` | Bulk confirm/revoke, below. |

```jsonc
{ "note": "Q4 review",
  "items": [{ "type": "grant" | "link", "id": "…", "action": "confirm" | "revoke",
              "expires_at": "…" }] }        // expires_at: optional, on confirm
// → { "confirmed": 1, "revoked": 3, "missing": ["…"] }   // missing: already gone
```

All items apply in one transaction. Confirming stamps `reviewed_at` /
`reviewed_by` (and the new expiry). Events: `access.reviewed` per confirm,
`access.revoked` / `link.revoked` with `data.review: true` per revoke, and
one `access.review` summary.

**Grant expiry:** an expired grant stops granting the moment it expires (it
no longer counts in access checks, listings or search). A chore then deletes
it and records `access.expired`. Share links already had `expires_at`.

### Storage and cost

`GET /api/v1/admin/storage` →

```jsonc
{ "projects": [{ "id", "name",               // one row per top-level folder
    "current_bytes", "versions_bytes",          // current versions; every stored version
    "trash_bytes", "files", "trashed_files",
    "added_bytes_30d", "added_files_30d", "quota_bytes" }],
  "totals": { "current_bytes", "versions_bytes", "trash_bytes", "derivative_bytes", "files", "added_bytes_30d" },
  "cost": { "currency": "USD", "storage_per_gb_month": 0.025, "egress_per_gb": 0.114,
            "stored_gb", "storage_monthly", "egress_gb_30d", "downloads_30d", "egress_monthly", "total_monthly" },
  "at": "…" }
```

Versions with the same stored object count once. Growth is bytes added in
30 days, not net of deletes. Egress is downloads, zips and share-link
downloads in the last 30 days. The estimate is a guide, not a bill: rates
default to S3 Standard in ap-southeast-2 (Sydney), first 50 TB tier, USD per
GiB, and internet egress after the free allowance; previews, requests and
the database aren't included. Set the rates for your deal with
`DRIVE_COST_CURRENCY`, `DRIVE_COST_STORAGE_GB_MONTH` and `DRIVE_COST_EGRESS_GB`.

## Archive tiers

Files can move to cheaper storage. There are three tiers: Standard (no mark),
Archive (S3 Glacier Instant Retrieval, opens as usual) and Deep archive (S3
Glacier Deep Archive, cannot be opened until restored, which takes hours).

**With `DRIVE_ARCHIVE=off` the `archive` fields, `totals.tiers` and the
settings `archive` block are absent, and the archive, restore and move-back
routes and `PATCH /api/v1/admin/settings` with `archive` answer 501 `not_configured`.**
Nothing moves. The folder setting routes still work (nothing acts on the
values until the mode is on). The read guard also still runs: a file the drive
had already marked deep is refused with 409 `archived`.
`GET /api/v1/config` carries `archive: true` when the mode is `emulated` or `s3`.

### The `archive` field

Files (and shortcuts to files) carry `archive` when their **current** version is
not in Standard; the key is absent for Standard files, for folders, and when the
mode is off. Each entry of `GET /api/v1/nodes/{id}/versions` carries its own `archive`
the same way.

```jsonc
"archive": {
  "tier": "archive" | "deep",
  "state": "archiving" | "archived" | "restoring" | "restored",
  "since": "…",                          // when the drive marked it
  "restore_expires_at": "…" | null       // set while state is "restored"
}
```

- `archiving`: the drive has marked the file and storage has not moved it yet
  (S3 moves objects about once a day, so this can last up to about two days).
  A file marked deep is already refused as `archived` in this state.
- `archived`: storage reports the matching class.
- `restoring`: a restore was requested and the copy is not ready (deep only).
- `restored`: a readable copy exists until `restore_expires_at` (deep only).

Files under 128 KB are never marked. All versions of a due file are marked
together; a new upload lands in Standard and the older versions stay as they were.

### Archive endpoints

| | |
|---|---|
| `GET /api/v1/nodes/{id}/archive` | Summary: where the file's versions, or a folder's files, are. A file: anyone who can read it. A folder: managers and admins (403 otherwise). |
| `POST /api/v1/nodes/{id}/archive` `{tier}` | Archive now. `tier` is `"archive"` or `"deep"`. Manager or admin, on a file or a folder. Answers `{files, bytes}`. |
| `POST /api/v1/nodes/{id}/archive/restore` `{days?, speed?, version?}` | Ask for deep files back. Answers `{files, bytes}`. |
| `DELETE /api/v1/nodes/{id}/archive` (`?version=`) | Move one file back to Standard. Manager or admin. Answers the Node. |
| `GET /api/v1/nodes/{id}/archive-policy` | The folder's archive setting (below). Anyone who can read the folder. |
| `PUT /api/v1/nodes/{id}/archive-policy` `{archive_after_days, deep_archive_after_days}` | Set it. Managers and admins. Answers the setting. |

```jsonc
// GET /nodes/{id}/archive: a folder counts current versions, a file counts its versions
{ "standard":  { "files": 120, "bytes": 5400000 },
  "archive":   { "files": 40,  "bytes": 9100000 },
  "deep":      { "files": 3,   "bytes": 7000000 },   // deep and not readable
  "restoring": { "files": 0,   "bytes": 0 },
  "restored":  { "files": 1,   "bytes": 2000000 } }
```

`POST /api/v1/nodes/{id}/archive`: files under 128 KB and objects that are not stored
as `objects/…` are skipped. An archive mark is raised to deep; a deep mark is
never lowered. `files` and `bytes` count what changed. Writes `archive.set`
only when something changed.

`POST /api/v1/nodes/{id}/archive/restore`: `days` is 1 to 30 (default 7); `speed` is
`"standard"` (about 12 hours, the default) or `"bulk"` (about 48 hours,
cheaper).

- On a file: anyone who can read it (not through a share link) may restore it.
  With `DRIVE_ARCHIVE_RESTORE_BY=managers` only its managers may; others get `403`.
  It restores the current version unless `version` (a version id) names one.
  The file must be in deep archive, else 422. If S3 has not moved the file yet,
  the file is readable at once: the drive removes the tag and keeps the row
  for 48 hours as a watch (no `archive` field while S3 reports Standard; deep
  again if S3 moves it anyway).
- On a folder: manager or admin. It covers **current versions** only, and skips
  files inside a restricted subfolder the caller does not manage.
- Files already requested or readable are left alone (a restore whose days
  ran out can be asked for again). `files: 0` means nothing needed asking.

```jsonc
// POST /nodes/{id}/archive/restore  {"days": 7, "speed": "standard"}
{ "files": 1, "bytes": 2000000 }
```

`DELETE /api/v1/nodes/{id}/archive`: one file, per file only (a folder gets 422 "Move
files back one at a time"). From Archive it happens at once. From Deep archive
it works only after a restore; before that it is 409 `archived`. It acts on the
current version unless `?version=` names one. It counts as a read, so the folder
clock restarts, and it writes `archive.cleared`. A file that is not archived is
422.

### The `archived` refusal

Every read of an original that is deep and not restored answers 409:

```json
{ "error": "archived",
  "message": "“render-0001.exr” is in deep archive. Restore it to open the original.",
  "tier": "deep", "restore_status": null, "restore_expires_at": null }
```

`restore_status` is `null`, `"requested"` or `"ready"`; `restore_expires_at` is
a time or `null`. It covers `GET /api/v1/nodes/{id}/content` (also `?version=` of an
old version), downloads, share-link content and downloads, WebDAV `GET` and
`COPY`, the mount content route, and `POST /api/v1/nodes/{id}/versions/{version_id}/restore`
for an old version that is deep and not restored (once restored it is allowed
and the object goes back to Standard as part of it).

A zip or a copy is refused up front, before anything is sent, if
any file in them is deep and not restored. The body has a count instead of the
three fields:

```json
{ "error": "archived", "message": "3 files in this download are in deep archive. Restore them first.", "archived_files": 3 }
```

The public link page lists a deep file with `archived: true` (on the node and on
each listed item) and gives no way to restore it from there.

### What keeps working for a deep-archived file

Listing, search, tags, renaming, moving, sharing, trashing and purging;
thumbnail, stored preview and converted 3D copy; extracted text. Reading the
original does not. Derived files and extracted text are never archived. The
worker's `extract`, `pages`, `embed`, `media` and `transcribe` jobs finish as
`skipped` for a deep file that is not restored, and `backfill` does not queue
it; USD `gather` treats such a dependency as missing.

### Folder setting

```jsonc
// GET or PUT /nodes/{id}/archive-policy
{ "node": { "id": "…", "name": "Renders", "path": "" },
  "archive_after_days": 7 | 0 | null,        // set on this folder; null inherits; 0 = never
  "deep_archive_after_days": null,
  "effective_archive_after_days": 7,         // what applies here; 0 = never
  "effective_deep_archive_after_days": 0,
  "archive_from": { "id": "…", "name": "Renders" } | null,   // folder that sets it; null = the site default
  "deep_archive_from": null }
```

- `PUT` replaces both values; a missing field means `null`. Each is 0 to 36500
  (else 422). A folder only: a file gets 422.
- `null` inherits from the nearest folder above that sets a value, then the
  site default. `0` means never and stops inheritance.
- When both apply, `effective_deep_archive_after_days` must be at least
  `effective_archive_after_days + 90`, else 422. Deep alone is allowed.
- `archive_from` / `deep_archive_from` is `{}` (no id or name) when the folder
  that sets it is one the caller cannot read.
- `node.path` is empty here. The admin routes below (`GET /api/v1/admin/policies`,
  `GET /api/v1/admin/folders/{id}/policy`) fill it and carry the same object as `archive`
  on a FolderPolicy (only when the mode is on).
- Event: `folder.archive_policy_set` (data `{name, archive_after_days,
  deep_archive_after_days, previous}`). Policy moves themselves write no events.

Admins set the site defaults in Settings:

```jsonc
// GET /settings (only when the mode is on)
{ …, "archive": { "archive_after_days": 0, "deep_archive_after_days": 0 } }
// PATCH /settings
{ "archive": { "archive_after_days": 14 } }   // either field
```

Both are 0 (never) on a new install, so switching the feature on moves
nothing until an admin picks a number (rollout sets archive to 30). The same
range and 90-day rules apply. `PATCH` with `archive` while the mode is off is 501.

### When files move

A folder is due as a unit. Its clock is the latest, over the files directly in
it (not subfolders, not trashed), of a version becoming ready and of a person
reading an original (download, open, zip, WebDAV, mount, share link; the worker
and moves or renames do not count). Reads are recorded at most once a day per
file. Once that is older than the folder's effective days, every eligible file
in it is marked. A chore runs this once a minute while the mode is on (every
tenth minute-tick when nothing is waiting) and marks at most 500 objects a run.
Deep goes first. A deep stage comes at `max(deep days, archive days + 90)`
when both apply.

### Storage report

`GET /api/v1/admin/storage` has `totals.tiers` when the mode is on:

```json
"tiers": { "standard_bytes": 1000, "archive_bytes": 200, "deep_bytes": 300 }
```

Each stored object counts once, in the tier the drive has marked, whether or
not S3 has moved it yet. `standard_bytes` is `versions_bytes` minus the other
two. Cost estimates still use the Standard rate.

### Archive events

| Type | When | Data |
|---|---|---|
| `archive.set` | Archive now / Deep archive now | `{name, tier, files, bytes}` |
| `archive.restore_requested` | A restore was asked for | `{name, files, bytes, days, speed}` |
| `archive.restored` | A restored copy became readable (system actor) | `{name, requested_by, restore_expires_at}` |
| `archive.cleared` | A file was moved back to Standard | `{name, tier}` |
| `folder.archive_policy_set` | A folder setting changed | see above |

`archive.restored` is one event per file, on every node that has a version of
that object. On `GET /api/v1/stream` it carries `for`, the user id of the person
who asked, so a client can tell them: `{"type": "archive.restored", "node_id":
"…", "parent_id": "…", "seq": 124, "for": "<user id>"}`. Other change events
have no `for`. After `restore_expires_at` the restore clears and the file is
blocked again, with no event. The policy chore writes no events.

### Errors

| Status | Code | When |
|---|---|---|
| 409 | `archived` | A read of a deep original that is not restored (fields above); a zip or copy with such files (`archived_files`); move back of such a file |
| 422 | `invalid` | `tier` not `archive` or `deep`; `days` outside 1–30; `speed` not `standard` or `bulk`; restore of a file not in deep archive; move back of a file not archived, or of a folder; a setting outside 0–36500 or breaking the 90-day gap; a setting on a file; a shortcut |
| 403 | `forbidden` | Not enough rights (see the endpoint table); any restore or move back through a share link |
| 501 | `not_configured` | `DRIVE_ARCHIVE=off`: the summary, archive now, restore and move-back routes, and `PATCH /api/v1/admin/settings` with an `archive` block. The folder setting routes do not answer 501. |

### Over MCP

`get_item` carries `archive` as above. `read_text` reads the extracted text,
which stays in the drive's database, so it works for a deep-archived file too.
No MCP tool archives or restores.

## Managed files

Generated output that one integration keeps up to date, like the compliance
repo's SOC 2 PDFs, which its CI rebuilds and uploads on every push. People
change the source, never the file, so while a file is managed **only its
manager** may replace it, rename it, move it, restore an old version over it
or move it to the trash. Everyone else is refused: the browser, drag-replace,
WebDAV (Finder sees it as locked), MCP agents and other tokens, including the
same person's.

**The manager** is decided by the token that claims the file, and is keyed on
the token's record, never its secret:

- A **service account** token (recommended for CI): the service manages the
  file, so any of its tokens may write it. Rotating or adding tokens changes
  nothing.
- A **personal API token**: that token manages the file. Another token of the
  same person takes over only by claiming it again (`managed: true`), which is
  how a rotated CI token carries on. Its plain writes are refused like anyone
  else's.

Only an API token can make a file managed; only files can be managed.

| Request | |
|---|---|
| `POST /api/v1/uploads` `{…, managed: true}` | Uploads and makes the token the manager (new file or `conflict: "new_version"` over one). Over a file someone else manages it is refused unless it's a takeover (above) or forced. The manager's later uploads go through with or without the flag. A browser session or mount token sending `managed: true` gets 422 `invalid`. |
| `PATCH /api/v1/nodes/{id}` `{managed: true}` | Claims an existing file for the calling token. Needs write access. |
| `PATCH /api/v1/nodes/{id}` `{managed: false}` | Stops it being managed: by its manager, or by anyone who can manage the file (403 otherwise). |
| `…?force=true`, or `force: true` in an upload or PATCH body | Overrides the lock for this one request: someone who can manage the file (an admin, the folder's manager) after confirming. Anyone else gets 403 `forbidden`. The lock stays: the next run overwrites the change. WebDAV can't force. |

Every node read (`GET /api/v1/nodes/{id}`, listings, search, MCP `get_item` and
`list_folder`) carries who manages it:

```json
"managed": {
  "kind": "service",              // or "token"
  "name": "Compliance publisher", // the service, or the token's name
  "owner": {"id": "…", "name": "Compliance publisher"}, // the service account, or the token's person
  "token_id": "…",                // "token" kind only
  "since": "2026-11-09T05:00:00Z",
  "yours": false                  // true when the caller is the manager
}
```

The field is absent for unmanaged files and never shown to share-link
visitors.

**The refusal** is 423:

```json
{"error": "managed",
 "message": "“SOC 2.pdf” is managed by the service “Compliance publisher”: it is generated by automation and can't be replaced by hand. …",
 "managed_by": { …as above… },
 "item": "SOC 2.pdf"}
```

Trashing a folder that holds managed files (other than the caller's own) is
refused the same way, naming the folder in `item` and adding
`managed_files: <count>`; force applies to the folder. Moving a folder that
holds them is allowed.

**Activity:** `node.managed` (`{name, token_id, previous?}`; `previous` is the
manager taken over from), `node.unmanaged` (`{name, managed_by}`) and
`node.managed_override` (`{name, action, managed_by, managed_files?}`) for
every forced change.

## Managed folders

A folder whose **structure** one service owns: a library service that files
every new material into `Materials/<category>/<name>/`, say. People keep
working with what is there (they open, download, tag and share it, and save
new versions of files), but only the service adds, renames, moves or removes
items anywhere inside. A person who drops a folder in by hand would break the
service's layout, so the drive refuses it and says where things go instead.

**Claiming.** A service account with the `managed_folders` capability claims
a folder it can edit (or manage) with its own API token:

| Request | |
|---|---|
| `PATCH /api/v1/nodes/{id}` `{managed_tree: true, managed_tree_message?}` | Claims the folder for the calling service. 403 for a person, a token that isn't an API token, or a service without the capability; 403 without edit rights; 422 for a file or the drive itself; 409 `name_conflict` when another service manages the folder, a folder above it or one inside it (one service per tree). Claiming again sets the message. |
| `PATCH /api/v1/nodes/{id}` `{managed_tree_message}` | The service sets its note: one line of plain text, at most 300 characters, shown with every refusal (`""` clears it). |
| `PATCH /api/v1/nodes/{id}` `{managed_tree: false}` | Releases it: the service, or an admin with `force: true` (423 without, 403 for anyone else). |
| `GET /api/v1/admin/managed-folders` | Admins: every managed folder, its path, service, message and since when. |

The same service may claim a folder inside one it already manages (the
nearest message is shown). Claiming changes no file: managed files stay as
they are, and nothing is migrated. A service's writes, through any of its
tokens (a folder-limited one too), are unaffected.

Claims and releases take turns with each other and with every move, trash,
restore and new item a managed folder could refuse, so two services claiming
nested folders at once, or a claim racing a move or trash that changes what
is above or below it, end with one of them refused (409, 423, or 404 for a
folder that went to the trash meanwhile), never with one service's tree
inside another's or a managed folder in the trash.

**The marker.** A node in a managed folder, and the folder itself, carry it
on every node read and listing (never for share-link visitors):

```json
"managed_tree": {
  "folder": {"id": "…", "name": "Materials"}, // only when the caller can open it
  "root": false,          // true on the managed folder itself
  "managed_by": {"kind": "service", "name": "Library service", …}, // as for managed files
  "message": "Drop new materials in Avengers Tower/ingest instead.",
  "yours": false,         // true for the service
  "can_force": true       // the caller can manage the folder (an admin, its manager)
}
```

**What is refused.** For everyone but the service, at any depth, including
the managed folder itself where it applies. Tests mirror this table
(`api/internal/e2e/managed_folders_test.go`).

| Operation | API (not forced) | WebDAV |
|---|---|---|
| New folder (`POST …/folders`) | 423 `managed` | MKCOL 403 |
| Upload of a new name (`POST /api/v1/uploads`) | 423 | PUT 403 |
| Shortcut | 423 | |
| New database | 423 | |
| Copy into (`POST …/copy`) | 423 | COPY 403 |
| Rename an item, or the managed folder | 423 | MOVE 403 |
| Move in, out of or within; move the managed folder | 423 | MOVE 403 |
| Move to the trash, or trash the managed folder | 423 | DELETE 403 |
| Restore from the trash into it | 423 | |
| Re-point a shortcut inside (`PUT …/target`) | 423 | |
| Make or change an upload link on or inside it | 423, the service too | |
| Save or delete a transform binding anchored on or inside it, or move one out (`POST`/`PUT`/`DELETE /api/v1/transforms/bindings`) | 423 | |
| Read, download, zip, preview, search | allowed | allowed |
| A new version of an existing file | allowed (a [managed file](#managed-files) keeps its own rule) | PUT 204 |
| Tags, covers, locations, pins | allowed | |
| Grants, restricting, view and download links | allowed | |
| Purge from the trash | allowed | |

The refusal:

```json
{"error": "managed",
 "message": "“Board.pdf” can't be added here: “Materials” is managed by the service “Library service”, and only it adds, renames, moves or removes items there. Drop new materials in Avengers Tower/ingest instead.",
 "managed_by": { … }, "managed_tree": { …the marker… },
 "item": "Board.pdf", "action": "added here"}
```

`action` is one of `added here`, `renamed`, `moved`, `moved here`,
`moved to the trash`, `restored here`, `re-pointed`, `released`, and for a
transform binding (`item` is its `folder_name`) `added by a transform
binding`, `changed by a transform binding`, `moved away by its transform
binding`, `removed with its transform binding`. The folder
is named only when the caller can open it.

**Force.** `force: true` in the body or `?force=true`, by someone who can
manage the managed folder (an admin, or its manager), lets one change
through and records `node.managed_override`. Anyone else who forces gets 403
`forbidden`. The folder stays managed. WebDAV can't force.

**WebDAV** answers 403, not 423: Windows Explorer reads 423 as a file in use
and offers to try again, while 403 gives its "You need permission to perform
this action" dialog, and Finder says it can't complete the operation because
the person doesn't have permission. The body names the service and its
message. Browsing shows no errors: Finder's noise files (`.DS_Store`, `._*`)
are accepted and discarded, as everywhere over WebDAV, and inside a managed
folder the other systems' bookkeeping names (`desktop.ini`, `Thumbs.db`,
`$RECYCLE.BIN`, … the same list a generated folder drops) are answered as
stored (PUT and MKCOL 201, LOCK 200) and never kept, as in a generated folder
that takes write-backs. Outside managed and generated folders those Windows
names are stored like any file. The service itself stores them normally. The drive app's manifest lists folders inside as
`can_upload: false`, so it doesn't offer what would be refused.

**Safe saves don't work inside, for anyone but the service.** Elsewhere a
WebDAV client's "safe save" (write a temporary name, then MOVE it over the
original, or delete the original first) becomes a new version of the
original. Inside a managed folder its first step, a new name, is structure:
it is refused (403 naming the service) and the save stops there with
nothing changed, no temporary left behind. The app reports that it couldn't
save; the person's copy is still open in it. Apps that save in place (PUT
over the file, under a LOCK or not: Office over WebDAV, Finder's copy) save
a new version as usual. Workaround: save elsewhere and upload over the file
in the web app, or ask the service. Holding temporaries for their writer,
as a generated folder that takes write-backs does, isn't done here.
(`api/internal/e2e/managed_folders_safesave_test.go`.)

**How it meets the rest of the drive:**

- **Seals win.** Inside a sealed folder the seal's 403 comes first, for the
  service too, and force doesn't pass it.
- **Restricted folders.** An admin's override reads a restricted managed
  folder but changes nothing without `force`. A refusal names a folder the
  caller can't open as "this folder".
- **Legal holds and retention** refuse the service like anyone else.
- **The trash.** Purging what is already in the trash is allowed. Restoring
  into the tree is refused; restoring the managed folder itself brings it
  back still managed.
- **The folder above.** Renaming or moving a folder that holds a managed
  folder is allowed; the claim moves with it. Trashing it is refused (423,
  `managed_folders: <count>`) unless every managed folder inside is the
  caller's, or someone who can manage the folder forces it. A move or restore
  that would put one service's tree inside another's is 409.
- **Shortcuts.** A shortcut inside is part of the structure; one elsewhere
  that points in is not, and writes through it follow the target's rules.
- **Copies** out are ordinary folders and files, not managed.
- **Databases** inside keep their rows editable by their usual rules; only
  creating one is refused.
- **Scripts** run as their own identity, not as the service, so they are
  refused like anyone else.
- **Upload links** can't be made on or inside a managed folder, by the
  service either; one made before the claim answers 423 "This folder doesn't
  take new items through a share link." without naming the service.
- **Generated items** (transforms) aren't stored in the folder: they stay
  listed and readable for everyone who could read them, and are rebuilt when
  the service saves a new source version. The transforms worker never writes
  drive items (only run results and stored outputs), so the claim doesn't
  apply to it. A real folder with a generated folder's name is a new item and
  refused like one.
- **Transform bindings** add a generated folder to every item below their
  anchor, so saving one on or inside a managed folder, changing one there, or
  moving one out is structure: only the service (with `manage_transforms`) or
  someone who can manage the folder and forces it (`?force=true`, recorded as
  `node.managed_override`). Bindings saved before the claim keep running and
  serving their outputs; only saving or deleting them is guarded.
- **Uploads in flight**: one started before the claim can still finish.

**Activity:** `folder.managed` (`{name, message, updated?}`),
`folder.unmanaged` (`{name, managed_by}`; an admin's forced release is
marked as an override) and `node.managed_override`
(`{name, action, managed_by, managed_folder, managed_folders?}`, the managed
folder's id) for every forced change. Webhooks deliver them like the
managed-file events.

## Transforms (management)

Generated folders (guide: [Transforms and write-backs](guide-transforms.md)).
A **provider** (registered by the worker) offers typed operations; a
**transform** is a named, loop-free graph of them with an input contract; a
**binding** applies a transform to the folders a pattern matches below an
anchor folder, as a generated folder named `folder_name`. Every route here is
for admins and for accounts an admin gave the `manage_transforms` capability
(people under Admin → People, services through `PATCH /api/v1/admin/services/{id}`);
everyone else gets 403, and read-only or folder-scoped tokens always do.
While an account's writes are paused it can still read and preview, but
changes get 423.

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/transforms/providers` | | `{items: Provider[]}` |
| GET | `/api/v1/transforms/workers` | | `{served, workers, kinds}`: the queue kinds a live worker serves (heartbeat within two minutes), each live worker as `{id, kinds, providers: [{id, digest}], started_at, seen_at}`, and `kinds: [{kind, served, queued, running}]` for every kind that is served or has live runs. Run counts are drive-wide (not limited to readable anchors). |
| GET | `/api/v1/transforms` | | `{items: Transform[]}` by name, including the actor-visible `binding_count` |
| POST | `/api/v1/transforms` | `{name, graph}` | 201 `Transform`. 422 `{problems}` when the graph doesn't validate; 409 when the name is taken. |
| GET | `/api/v1/transforms/{id}` | | `Transform` |
| PUT | `/api/v1/transforms/{id}` | `{name, graph}` | `Transform` (same checks). 422 `{bindings: [id…]}` when the new graph drops a bound node or invalidates an existing override. |
| DELETE | `/api/v1/transforms/{id}` | | 204. While a rule uses the transform, 409 `transform_in_use` includes the visible `bindings` with `id`, `anchor_path` and `folder_name`. |
| POST | `/api/v1/transforms/validate` | `{graph}` | `{problems: [{path, message}]}` (empty when valid). Problems identify missing nodes or outputs, unknown step fields and individual `nodes[i].settings.<key>` values. A graph that isn't valid JSON of the right shape is 422 `invalid` with `problems: [{path: "graph", …}]`. |
| GET | `/api/v1/transforms/bindings?anchor_id=` | | `{items: Binding[]}`, all or one anchor's, on readable anchors, with the caller-visible `anchor_path` |
| POST | `/api/v1/transforms/bindings` | `BindingIn` | 201 `Binding` |
| PUT | `/api/v1/transforms/bindings/{id}` | `BindingIn` | `Binding` (a full replacement) |
| DELETE | `/api/v1/transforms/bindings/{id}` | | 204 |
| POST | `/api/v1/transforms/bindings/preview?limit=100` | `BindingIn` | `{matches: [{item_id, path, folders, via_shortcut}], failures: [{item_id, path, problems, via_shortcut}], truncated}`. Folders include listed presets. An item reached through a folder shortcut under the anchor is listed again at that path with `via_shortcut: true` and its target's `item_id`, when the reader reaches the target on its own path too. Invalid patterns return 422 with a problem at `pattern`. |

```jsonc
// Provider (manifest format the worker registers; settings is a JSON Schema subset)
{ "id": "magick", "digest": "sha256…",
  "operations": [{ "id": "magick.resize", "class": "inline", "deterministic": true,
                   "timeout_seconds": 30, "memory_mb": 4096, "settings": { "type": "object", … },
                   "inputs": [{ "name": "in", "kind": "image" }],
                   "outputs": [{ "name": "out", "kind": "image" }] }] }
// Transform
{ "id": "…", "name": "Preview", "class": "inline", "created_by": "…", "created_at": "…", "updated_at": "…",
  "graph": { "inputs": { "src": { "match": "source/*.png", "min": 1, "kind": "image" } },
             "nodes": [{ "id": "resize", "op": "magick.resize", "each": "src",
                         "settings": { "max_px": 512 }, "in": { "in": { "input": "src" } } }],
             "outputs": [{ "path": "{src.stem}.jpg", "from": { "node": "resize", "port": "out" } }] } }
// BindingIn (Binding adds id, created_by, created_at, updated_at)
{ "anchor_id": "…", "pattern": "library/*/*", "transform_id": "…", "folder_name": "preview",
  "settings": { "resize": { "max_px": 1024 } },   // per node, merged one level deep
  "params": {}, "build": ["on_read"],
  "on_miss": "wait" | "fail", "wait_seconds": 30, "keep_days": null,
  "outputs_public": false, "never_archive": false,
  "labels": { "consumer": "revit" }, "state": "on" | "off" }
```

BindingIn fields:

| Field | Default | Rules |
| --- | --- | --- |
| `anchor_id` | required | A folder the caller can read. Renames and moves keep it; purging it deletes its bindings. |
| `pattern` | required | Glob below the anchor; at most 512 bytes, 8 `{}` groups, 64 alternatives per segment. |
| `transform_id` | required | |
| `folder_name` | required | Drive name or parameter template such as `preview-{size}`. |
| `params` | `{}` | Binds each placeholder to one node setting and its allowed values. |
| `build` | `["on_read"]` | A set including any of `on_read`, `on_source_change`, `on_binding_change`. Reading is always implied. |
| `settings` | `{}` | Per-node overrides checked against the operation's settings schema. |
| `on_miss` | `wait` | `fail`: answer 503 at once, build anyway. |
| `wait_seconds` | 30 | 0 to 120; larger is stored as 120; 0 acts like `fail`. |
| `keep_days` | null | Days to keep an unread step result (at least 1). Null keeps it indefinitely while the binding is on. |
| `outputs_public` | false | Admins only (403). Readers of the item see outputs without access to the sources. |
| `never_archive` | false | Excludes versions of matching input files, including shortcut targets, from automatic archive and deep archive. |
| `labels` | `{}` | Free strings, ignored by the engine; returned by items and resolve. |
| `state` | `on` | `off` switches a less specific binding of the same folder name off where it matches. |
| `write_back` | `{"mode":"refuse"}` | What writes into the folders do: `{mode, accept, max_bytes, keep_days, quota_bytes, service_id}`. Responses always carry the full policy with defaults. Omitted on PUT, the rule keeps its policy. Setting or changing `service_id` is for admins (403), and it must be a service account. Problems come back at `write_back.<field>` (422). |

- `pattern` is relative to the anchor: `*` one path segment, `**` any depth,
  `{a,b}` alternatives. `..`, a leading `/` and other glob syntax are refused
  (422). The anchor must be a folder the caller can read; it is held by id, so
  renaming or moving it keeps the binding, and deleting it for good (purge,
  not trash) removes its bindings.
- `pattern` is at most 512 bytes with at most 8 `{…}` groups, and no segment
  may expand to more than 64 alternatives (else 422).
- `folder_name` follows the drive's name rules (no `/`). `settings` may only
  name nodes of the transform, each with an object. Binding saves and previews validate the merged settings against each operation's schema. Invalid values return 422 with `problems`, one per bad key at `settings.<node id>.<key>` (all of them, with any folder name problems in the same response); an unknown node or a node value that isn't an object is at `settings.<node id>`. An object rejects unknown keys only when its schema declares `properties` and `additionalProperties` is absent or false. The same schema applies to graph node settings.
- A folder template such as `preview-{size}` takes `params` such as `{"size":{"setting":"resize.max_px","values":[512,1024,2048],"presets":[512,2048]}}`. Integer ranges use `min`, `max` and `step`. Each preset is listed in the item's children and in the preview match’s `folders` array. Other permitted names resolve by path. Invalid values return 404. Invalid parameters and conflicting binding settings return 422 with `problems`: the template itself (bad characters, an unmatched brace) at `folder_name`, everything about a parameter under `params.<name>` (`params.<name>.setting`, `.values`, `.min`, `.max`, `.step`, `.presets`; an unknown or unused placeholder at `params.<name>`), and a binding setting the parameter supplies at `settings.<node id>.<key>`. A literal name takes precedence during resolution. Detectable template collisions return 409 when selectors overlap at the same or nested anchors. Moving or renaming a folder can bring previously disjoint selectors together.
- `build` accepts an array containing `on_read` (implied), `on_source_change` and/or `on_binding_change`. System builds target presets and have lower queue priority. The debounce for source changes is 30 seconds per item. The limit is 500 eager runs per binding in a rolling minute.
- Graphs may mix inline, job and dedicated steps. Using multiple dedicated providers returns 422. An output’s `probe: {"node":"…","port":"list"}` identifies the inline JSON list of names for its producer’s set port. A fanned producer uses a directory template such as `"{src.stem}/"`. A listing starts only a missing probe. Other files can remain visible when one element fails. A content read by path (`/files/n/…`, WebDAV `GET`) of a name in a folder whose probe hasn't run yet runs that probe and waits for it as a read waits for a file (`on_miss: wait`, up to `wait_seconds`; `on_miss: fail` answers 503 `building` at once, and so does a wait that runs out), then answers as a listing would: the file, or 404 for a name the probe doesn't give. A lookup (`/resolve?path=`, WebDAV `PROPFIND`, a write's check for an existing name) starts the probe too but waits at most 3 seconds, and only under `on_miss: wait`; otherwise it answers 404 as before. A probe that can't start (the live-run limit, no worker or provider online) leaves the old answer, never 429 or 503. Names operating systems and Office look for (dotfiles such as `.hidden`, `._x`, `.DS_Store`; `~$x`, `Thumbs.db`, `desktop.ini`, …) never wait.
- `wait_seconds` defaults to 30; values above 120 are stored as 120; 0 means
  don't wait (like `on_miss: fail`); negative is 422.
- `keep_days` is a positive number of days or null for indefinite retention. Shared step results use the longest period among active bindings recorded at dispatch or read. A live run protects each result it needs. Age is measured from the last read or, if unread, creation. Reads refresh each dependency’s last-read timestamp at most once per hour and skip locked rows. Every ten minutes, housekeeping marks objects that have lost their last result reference. Their bytes remain available for at least one hour or the configured presigned URL lifetime, whichever is longer. Publishing a new reference clears the mark.
- `never_archive` excludes versions of matched input files, including shortcut targets, from automatic tiering.
- `outputs_public: true` is for admins only (403 otherwise): it shows
  generated files to people who can't read their sources.
- Changing or deleting a binding needs read access to its current anchor (and
  to a new one); otherwise 404. A binding saved while its transform is being
  deleted gets 409.
- For bindings with the same kind of folder name, the deeper anchor wins,
  then the pattern with more literal segments. A binding that would tie with
  another (same anchor, same folder name, as many literal segments, and
  patterns that can match the same folder) is refused with 409. An `off`
  binding, more specific than an `on` one, switches it off below it.
- Preview lists the matched folders the caller can reach (it and every folder
  between it and the anchor readable). An item whose files don't meet the
  input contract is a failure with the problem, e.g.
  `{"path": "inputs.src", "message": "matched 0 files, minimum is 1"}`; for
  non-admins only files they can read count. Planning failures also appear here with `path: "plan"` and the diagnostic. It looks at most 20,000 folders
  below the anchor (`truncated: true` beyond, or beyond `limit` items) and
  5,000 files per item (beyond: a "too many files" problem).
- Events: `transform.created|updated|deleted`, `transform_binding.created|updated|deleted`.

## Generated files and runs

The item, resolve and build routes use the same access checks as the folder listing.
A reader needs access to the item and every matched input unless its binding
sets `outputs_public`. A read-only token can warm the same outputs it can open.

| Method | Path | Result |
| --- | --- | --- |
| GET | `/api/v1/transforms/items/{item_id}` | `{items: [{id, folder_name, labels, clash, error?, outputs: DriveNode[]}]}`. A real child that occupies the folder name produces a clash and an empty output list. |
| GET | `/api/v1/transforms/resolve/{generated_id}` | `{item_id, path, binding, siblings}`. Each binding summary includes its id, folder name and labels. |
| POST | `/api/v1/transforms/items/{item_id}/build?path=…` | 202 `{started, remaining, failed}` after dispatching up to 200 outputs. Repeat while `remaining` is positive. A live discovery counts once until its result reveals downstream outputs. Omit the path for the whole item, or give the item-relative path to one generated folder or file (404 when it names nothing). `failed` counts outputs skipped in active failure back-off plus one per folder whose plan failed. At the live-run cap, the response is 202 with excess outputs in `remaining`. An unavailable provider returns 503. |
| GET | `/api/v1/transforms/runs` | Managers receive `{items: Run[]}` (`id, item_id, item_path, binding_id, binding_folder_name, transform_name, concrete_folder, key, class, state, failed_step_op, error, worker, queued_at, started_at, finished_at, eager, started_by, promoted_at, handed_off_at, unserved_since`), newest first, for bindings with readable anchors. Admins also see runs whose binding was deleted. Filters are `binding_id`, `provider`, `state` and `limit` (default 100, maximum 1000). |
| GET | `/api/v1/transforms/runs/{id}` | Managers receive the run (the same fields), its plan and step records. Step IDs use the node name and optional element in both views. Unreadable item paths are omitted. For an unreadable source, non-admin managers see `[redacted]` in the input name and path and receive no `version_id`. A run outside their list visibility returns 404. |
| POST | `/api/v1/transforms/runs/{id}/cancel` | 204 cancels a visible queued or running job of any class. A terminal run returns 409. Requires transform write access. |
| POST | `/api/v1/transforms/runs/{id}/retry` | 204 for a visible failed run, 404 outside the same anchor visibility. Retrying a deleted binding returns 409 and preserves back-off. A manager clears its failed step's back-off and dispatches the current plan for the affected output paths. |

Run fields: `eager` is background work started by a rule's `build` policy;
`started_by` is `{id, name}` of the person whose read or build queued it, or
null for the system (background work) and removed accounts. `promoted_at` is
when a reader joined queued background work (it then counts toward their
live-run cap), `handed_off_at` when an inline run moved to the job pool, and
`unserved_since` when housekeeping first found no live worker for its queue
kind (job and dedicated runs; cleared when one returns). Each is null when it
didn't happen. The same visibility and redaction rules apply.

### Write-backs

Writes sent into generated folders whose rule records them.

**Who may call.** Admins see every rule's write-backs. Transform managers see those of rules whose anchor they can read, as for runs, on items they can read: an event on an item they can't read is 404 to them, bytes and all, and left out of the feed. A service account sees the write-backs of rules whose `write_back.service_id` names it. It can use any of its tokens, and needs no `manage_transforms`. A service's token limited to a folder sees only the write-backs of those rules whose anchor is inside that folder, on items inside it (a catalog token limited to `Library` consumes a rule anchored at `Library/materials`); everything else is left out of the feed and 404. Anyone else's folder-scoped token (an admin's or a transform manager's) gets 403. Read-only tokens can read but can't claim or resolve (403); an account whose writes are paused gets 423 `writes_paused` instead. Anyone else gets 403. An event they can't see is 404.

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/v1/transforms/writebacks?binding_id=&item_id=&state=&after=&limit=&wait=&order=` | | `{items: WriteBack[], next}`, by `seq`. `state` is one state or `open` (`new` and `claimed`). `after` is a `seq` cursor: pass back `next`, which is the last `seq` returned (or `after` when nothing was). `limit` defaults to 100, at most 500. `wait` (seconds, at most 25) holds the request until an event arrives after the cursor. `order=desc` lists newest first and doesn't wait. |
| GET | `/api/v1/transforms/writebacks/{id}` | | `WriteBack` |
| GET | `/api/v1/transforms/writebacks/{id}/content` | | The captured bytes as an attachment, with one range per request (206). ETag is `"r-<sha256>"`. 404 when there are none (a signal, an operation without bytes, or bytes already reaped). |
| POST | `/api/v1/transforms/writebacks/{id}/claim` | `{seconds?}` | `WriteBack`, now `claimed` by the caller for `seconds` (default 300, at most 3600; more is 422). Claiming your own claim again extends it. 409 (with `write_back`) when someone else's claim is live, or the event is no longer `new` or `claimed`. A claim that runs out goes back to `new` with a new `seq`. While a claim is live nothing of the event is reaped. |
| POST | `/api/v1/transforms/writebacks/{id}/resolve` | `{state, note?, result?}` | `WriteBack` with `state` `applied` or `rejected` (else 422). `note` is at most 2000 bytes. `result` is any JSON of at most 16 KiB, kept for the record. 409 when someone else holds the claim, or the event is already resolved, expired or superseded. The same resolution sent again by the same account answers the event unchanged. Resolving doesn't need a claim. |

**The feed.** What a consumer that follows the cursor (`after` = the last `next`) can rely on:

- **At least once.** Every event reaches it. `seq` is taken under a lock held until the event commits, so events become visible in `seq` order: once a page has shown a `seq`, no event with a smaller one can appear later.
- **Again whenever it is `new` again.** An event takes a new, larger `seq` when it becomes `new` again (its claim ran out), so a follower sees it again. Other changes (claimed, resolved, superseded, expired, `repeats`) keep its `seq`: read the event by id to see them.
- **Ordered.** By `seq` across all rules, and so in the order each rule's events were recorded or re-opened. `seq` has gaps.
- **A consumer that crashes** after reading a page sees the same events again if it restarts from an older cursor; one that crashes mid-claim loses nothing: the claim runs out, the event is `new` again with a new `seq`, and the next page brings it. Resolving is idempotent, so handling an event twice is safe.

```jsonc
// WriteBack
{ "id": "…", "seq": 42, "binding_id": "…", "item_id": "…", "item_path": "/Library/oak-chair", // item_path only when the caller can read the item
  "folder_name": "revit-2048", "path": "revit-material.json", "generated_id": "…",            // generated_id: the id that path has (or would have)
  "op": "put" | "delete" | "mkdir" | "move", "destination": null,                             // move: the new path in the folder
  "actor": { "id": "…", "name": "…" }, "surface": "api" | "upload" | "webdav" | "mount", "mode": "signal" | "capture",
  "size": 1234, "sha256": "…", "mime": "application/json", "has_content": true, "base_sha256": "…", // base: the built generated file's hash
  "state": "new" | "claimed" | "applied" | "rejected" | "expired" | "superseded",
  "repeats": 0, "superseded_by": null, "claimed_by": null, "claimed_at": null, "claim_expires_at": null,
  "resolved_by": null, "resolved_at": null, "note": null, "result": null,
  "created_at": "…", "last_seen_at": "…", "updated_at": "…", "expires_at": "…" }
```

**Writing back.** These apply when the rule's mode is `signal` or `capture` and the caller may write to the item. Otherwise every route answers exactly as before.

- **Upload API.** `POST /api/v1/uploads` into a generated folder, or a new version of a generated file (`conflict: "new_version"`; an existing name without it is 409):
  - `signal`: 403 `generated_write_recorded`.
  - `capture`: the ticket has `write_back: {mode, state: "uploading"}`, `method: "single"` with headers `Content-Type` and `If-None-Match: *`, and `node_id` set to the generated id of the path. At most 32 MiB, or `max_bytes` if lower; more is 413 `quota_exceeded`. Its `size` counts against the rule's quota from the start until it completes, is aborted, or expires with its URL (`expires_at`, 1 hour); completing after that is 410. A person may have 4 bodies on their way in at once, across rules: WebDAV PUTs being read, and tickets started in the last 10 minutes and not completed or aborted; more is 429.
  - An empty file (`size: 0`) is refused as before, with any mode: empty files are never recorded.
  - Complete returns the generated file, or for a new name `{id, name, parent_id, kind, size, mime}`, plus `write_back: {id, mode, recorded, state, reason?}`. Completing again returns the same event. Abort drops the bytes.
- **JSON API.** `POST /api/v1/nodes/{generated_folder}/folders`, `PATCH /api/v1/nodes/{generated_id}` (only `name` and/or `parent_id`, staying inside the same generated folder) and `DELETE /api/v1/nodes/{generated_id}` record `mkdir`, `move` and `delete`:
  - `capture`: 202 `{"write_back": {...}}`.
  - `signal`: 403 `generated_write_recorded`, with `write_back` in the body.
- **Outcome.** `reason` is `unchanged` (the bytes are the generated file's; nothing recorded), `repeat` (the same write moments ago; `id` is that event) or `held` (WebDAV: a temporary name; nothing recorded).
- **Header.** Answers that write-backs handled carry `X-Drive-Write-Back: signal|capture`.
- **Errors.** 429 `rate_limited` past 60 writes per person (recorded, or bodies started) or 600 recorded per rule per minute, or past 4 bodies on their way in from one person (across rules). 413 `quota_exceeded` past `max_bytes` (whether or not the length was declared; never recorded), `quota_bytes` (counting bodies still arriving) or 10,000 unhandled events per rule.
- **Activity.** Each recorded write adds `transform.write_back` on the item: `{write_back_id, binding_id, generated_id (the folder), op, surface, mode, bytes?}`. It names no path.
- **Listings.** A generated entry's `generated.write_back` is `signal` or `capture` when the reader may write back there. It is absent otherwise.

### Publication freezes

| Method | Path | Result |
| --- | --- | --- |
| POST | `/api/v1/transforms/freezes` with `{"folder_id":"…","require_sealed":true}` | 201 with the freeze in `building`, `captured: false`, at once. Requires transform write access and Manager rank on the folder (or admin), as sealing does; 422 without `folder_id`. `require_sealed` (default `true`) gives 422 unless the folder is sealed, so nothing is added while it is captured; pass `false` only on an explicit choice. A building or ready freeze on the folder gives 409; a failed one doesn't block a new freeze. |
| GET | `/api/v1/transforms/freezes?folder_id=…` | Managers receive `{items: Freeze[]}` for readable folders. Omit the filter to see all accessible freezes. No side effects. |
| GET | `/api/v1/transforms/freezes/{id}` | A freeze includes `id`, `folder_id`, `folder_path` (as the caller sees it, `…` for a folder they can't open), `created_at`, `created_by` (`{id, name}`, null when the person was removed), `state` (`building`, `ready` or `failed`), `captured`, `captured_at` (when the capture completed), `built`, `total`, `failed`, `failures` with `item_id`, `path` and `error`, `error` (the last background error, or why it failed as a whole) and `problem` (something wrong with a ready freeze, such as the mount reaching more paths than a freeze records). Discovery can increase the total as output names become known. Failure details include only entries visible to the caller (`failed` counts them all). A failed freeze reports the counts and failures it had when it failed, listing a failure only to a caller who can read its item and may use what its sources made (a source purged since: the frozen folder's managers). No side effects: it never advances the freeze. |
| POST | `/api/v1/transforms/freezes/{id}/retry` | 200 with the freeze back in `building`. Only a failed freeze; the folder's managers (or an admin). It is the same freeze record captured again from the start, with the access of the person retrying (who becomes `created_by`) and the `require_sealed` it was created with. 409 if the folder has another building or ready freeze. |
| DELETE | `/api/v1/transforms/freezes/{id}` | 204. Admins delete any freeze; the folder's managers delete a failed one. Records `transform.freeze.deleted` with the folder and freeze ids. Subsequent path reads use the live bindings. |

Background work captures a freeze after it is created: every path from it to
a folder (through real folders and folder shortcuts, never visiting a folder
twice; at most 100,000 paths), then its items in batches of 200 (`captured`
turns true when done). It then builds missing outputs, advancing each freeze
at most every 10 seconds. A rule that errors backs off (10 s, doubling, at
most an hour) while the others go on. **Until the freeze is `ready` its
folder shows live results everywhere.** A freeze holds at most 50,000
outputs, counted as capture expands them. A freeze that fails, at any stage
(an output that couldn't be built, the output or path ceiling, no progress
for 24 hours, its creator removed), releases everything it holds: its folder
shows live results again, and the record stays with `error`, the failures and
counts at the time; retry it or delete it. One freeze failing never delays
another or the eager builds. Purging a frozen folder (or a folder holding
one) records `transform.freeze.deleted` with `reason: "folder purged"`, the
purger as actor.

The real folder's node has `frozen_at` (when the capture completed) once the
freeze is ready. A generated node resolved through that folder, or opened by
id under it (the outermost ready frozen folder on its real path), has
`frozen: true` and a publication-specific id. Its download and listing use
the captured recipe and results. A path through a second publication may
serve different bytes for the same item.

Frozen reads keep working after a source is trashed or purged. A reader
needs the frozen folder, the item and every recorded source: a source that
still exists, trashed or not, is judged where it is now. Purging a source, or
a folder above it, moves the decision to the nearest folder above that
survives; if anything purged on the way was restricted, the outputs made
from that source are locked: only the frozen folder's managers and admins
read them, and they are absent from everyone else's listings. Unreadable
outputs are absent (404) and their errors redacted by the same rule. A
frozen id is served when one of the paths recorded at capture still leads to
it for the reader (each shortcut on it in place, live and readable); a path
lookup checks the path it walked.

**Browsing a publication by id.** Navigating by node id loses the path, so
`GET /api/v1/nodes/{id}`, `/nodes/{id}/children`, `/nodes/{id}/content` and
`/nodes/{id}/download` take `?publication=<frozen folder id>`. When that
folder's freeze is ready, the node is reachable from it (directly, or through
the recorded shortcuts) and the folder readable, listings and reads use that
publication's frozen results, and every node returned carries
`publication: {id, name, frozen_at}` (the frozen folder, and when its
capture completed) so a client keeps passing it. The parameter
never turns a readable node into a 404: otherwise results are live and the
node says why, `publication_state: "building"` (the freeze isn't ready yet)
or `"gone"` (the freeze failed or was deleted, the folder isn't readable, or
the node isn't in it). When another ready frozen folder applies to the node
anyway (it sits under one the reader can see), the node carries that
publication instead and no `publication_state`. A real subfolder of a frozen
folder needs no parameter; a folder reached only through a shortcut does.
Without the parameter the frozen folder applies only to readers who can see
it: one given only a folder below it gets an inner frozen folder they can
see, or else live results.

Reading a generated file (`GET /api/v1/nodes/{id}/download`, the signed `/content`, WebDAV GET, the mount's content route):

| Status | When | Body |
| --- | --- | --- |
| 200 / 206 | Built; one range per request | bytes |
| 503 + `Retry-After` | Building, `on_miss: fail`, or the wait ran out (1 to 10 s, growing with run age) | `{"error":"building",…}` |
| 503 | No worker heartbeat within two minutes serves the required queue kind | `{"error":"query_timeout","message":"No worker is online for this build. …"}` |
| 503 | A needed provider has missed five minutes of heartbeats | `{"error":"query_timeout","message":"A provider required by this transform is offline. …"}` |
| 502 | A step failed and is in back-off | `{"step":"magick.resize","error":"…"}` |
| 429 + `Retry-After` | A single-file read needs a new run at the caller's live-run cap | `rate_limited` |
| 409 | A needed source is in deep archive | `{"error":"archived",…}` |
| 404 | Not visible to this reader, or a parameter value outside the rule's allowed values | |

`GET /api/v1/nodes/{id}/download` opens the current result, with exact
`Content-Length`, strong ETag `"r-<object sha256>"` and
`Cache-Control: private, no-cache`. A single byte range returns 206.

**Generated files have no versions.** Listings (`/children` and node reads)
give them `current_version: null`. Read them by id with no
`version` (`/download`, `/content`, or the mount's
`/api/mount/v1/nodes/{id}/content`); a `version` is 422
`generated_no_versions`. The validator is the result ETag: a built entry's
`generated.etag`, equal to what a read answers, so a client can send it as
`If-Range` without probing first. An `If-Range` that doesn't match (a
`"v-…"` tag, an old `"r-…"`) ignores the range and answers 200 with the whole
file, its `Content-Length` and the current ETag. `size` is exact only when
`size_exact` is true; until then take the size from the first read. Not built
yet, a read answers 503 `building` (retry after `Retry-After`), 502
`{step, error}` while a failed step is in back-off, or 429 at the live-run
cap (table above).

The content URL endpoint also resolves the result before signing its object. HEAD on the content or download route returns metadata without building. An unbuilt file has no ETag or Content-Length.
The download event (`file.downloaded`, also for a signed inline `/content`
URL) records the reader on the item with `generated_id`, `binding_id` and the
exact `bytes` counted toward egress.

A `DriveNode` for a generated entry is read-only (only `can.read` is true;
renaming, moving, copying, trashing or adding into one is 403 `forbidden`,
"generated items are read-only") and carries `generated`:

```jsonc
{ "item_id": "…", "binding_id": "…", "path": "preview/base.jpg",   // path inside the item
  "result_key": "…", "built": false, "size_exact": false,
  "etag": "\"r-<sha256>\"",                                        // built only: the ETag reads answer
  "state": "built" | "not_built" | "building" | "failed",
  "progress": { "run_id": "…", "step": 1, "steps": 2, "label": "magick.resize", "percent": 40 },  // building; percent only when the provider reports it
  "run_id": "…", "error_step": "magick.resize", "error": "…",                      // failed
  "last_error_step": "magick.resize", "last_error": "…", "last_failed_at": "…",    // not_built after a failure's back-off ended; redacted like error
  "can_retry": true, "binding_name": "Preview", "labels": {},              // binding_name: the transform's name, else the folder name
  "sources": [{ "id": "…", "name": "base.png" }], "built_at": "…", "build_ms": 840 } // single file only
```

If planning fails for a matched item, its generated folder stays visible with an empty listing and `generated.state` set to `failed`. The node's `generated.error` and the item binding's `error` give readers "This folder's rule doesn't fit these files". Transform managers receive the planning diagnostic in those fields.

A generated folder's `state` is that of what it holds: `built` once every file in it is built (and, for a folder of probed names, its probe has run), `building` while a run makes any of it, `failed` while a step of it is failed (its files still listed), else `not_built`; `failed` as above too. Folders inside a generated folder say the same of the files under them. `GET /api/v1/transforms/items/{id}` gives each binding entry the same `state` beside its `outputs`.

The generated file’s `updated_at` is the current result publication time, or the latest binding/input modification time before publication. Grid listings and node details expose `thumbnail: true` for built PNG, GIF, JPEG and WebP files under 200,000 bytes and at most 512 pixels on their longer side. Use `GET /api/v1/nodes/{id}/thumbnail` to read the thumbnail without a download audit event.

Concurrent misses for the same result share one run. Its pruned plan selects the inline, job or dedicated queue. An unserved queue returns 503 `{"error":"query_timeout","message":"No worker is online for this build. Check the workers assigned to this transform."}` immediately. Inline hand-off keeps the run id and sets `handed_off_at` in run detail. A binding with
`on_miss: fail` returns 503 `{"error":"building","message":"The generated file is being built."}`
with `Retry-After` immediately after dispatch.
A waiting read returns the same response when its time budget expires.
The retry interval grows with run age from 1 to 10 seconds. Binding saves cap
`wait_seconds` at 120. The admin settings field `transform_live_run_limit`
defaults to 32 queued or running builds per actor. A single-file read that needs a new run above
the cap returns 429 with `Retry-After`. Readers can still join
existing work. If a needed provider has missed five minutes of heartbeats,
a cache miss returns 503 `{"error":"query_timeout","message":"A provider required by this transform is offline. Check its status under Providers."}` (no `Retry-After`). The management
provider list includes `available` for each registered provider. An
active step failure returns 502 with `{"step":"<operation id>","error":"<worker message>"}`.
Back-off starts at one minute and doubles to one hour. A required archived
source returns the existing 409 archived response.

`/api/v1/stream` emits `transform.run` to readers of the affected entry.
The message includes `item_id`, `binding_id`, `path` and the current listing
`state`. A running step adds `progress` with `run_id`, one-based `step`,
`steps` and the operation id in `label`. When the provider reports it, `percent` is an integer from 0 through 100. Unknown percentages are omitted from progress and appear as null in step detail. A completed file includes exact `size`.
A failed file includes `run_id`, `error_step` and `error`. Readers of public
outputs who cannot read every input see the operation and `Couldn't be generated`.
Transform managers can inspect the original failure. A generated file fetched
singly includes readable `sources` with ids and names and, once built,
`built_at` and the recorded `build_ms` when known. Under heavy load a single
`change` event of type `folder.changed` asks clients to refetch active views.

## MCP

The MCP server speaks streamable HTTP. It takes a bearer token only; there is
no OAuth, so clients that insist on OAuth (Claude Desktop's built-in
connectors) need a bridge such as `mcp-remote`.

| Endpoint | Token | Acts as | Guide |
| --- | --- | --- | --- |
| `POST /mcp` | a drive API token, `Authorization: Bearer odt_…` | the token's owner, narrowed by its scope | [MCP for the drive](guide-mcp.md) |

The guides list every tool with its parameters, limits and errors. A test
fails when a tool exists that they don't name.

## WebDAV

`/dav/` is the drive as a WebDAV share (class 1 and 2), so macOS Finder (Go >
Connect to Server, `https://drive.example.com/dav/`), Windows and other clients
mount it with nothing installed. It runs in the API process; code is in
`api/internal/dav`.

| Method | Path | Does |
| --- | --- | --- |
| OPTIONS | `/dav/` | the DAV headers (`DAV: 1, 2`); no credentials needed |
| PROPFIND | `/dav/{path…}` | list a folder (`Depth: 0` or `1`) or describe a file |
| GET / HEAD | `/dav/{path…}` | a file's bytes, one byte range per request |
| PUT | `/dav/{path…}` | write a file; `If-Match: "v-<version id>"` makes it conditional |
| MKCOL | `/dav/{path…}` | make a folder |
| MOVE / COPY | `/dav/{path…}` | rename, move or copy (`Destination` header) |
| DELETE | `/dav/{path…}` | move to the trash |
| LOCK / UNLOCK / PROPPATCH | `/dav/{path…}` | what Finder and Windows send around writes |

The walkthrough for Finder, Windows and scripts is [Mount and WebDAV](guide-mount.md).

**Signing in.** Basic auth: any user name, an API token (Tokens page) as the
password. `Authorization: Bearer` works too. The token's owner needs the
`api_access` and `mount` capabilities; a read-only token can read but every write method
(including LOCK and PROPPATCH) answers 403. Without credentials, or with bad
ones, the answer is 401 with `WWW-Authenticate: Basic realm="Pock Drive"`.
`OPTIONS` needs no credentials. A verified token is cached for 15 s per
replica, so revoking one takes up to 15 s to bite. Finder only sends Basic
over HTTPS. Windows' client asks the site root whether it speaks WebDAV
before it maps `/dav`, so `OPTIONS /` sends the DAV headers and `PROPFIND /`
answers an empty collection; everything else at `/` is the web app. Windows 10
refuses files over 50 MB until `FileSizeLimitInBytes` is raised (the web
app's Connect apps page has the command); Windows 11 allows 4 GB.

**What the share shows.** The same tree as the mount manifest:
a readable drive root is `/`, with items shared from
elsewhere in a virtual `Shared with me` folder (`Shared with me (1)` when a
real item has that name; absent when empty); guests see their shared items as
the top level; a token scoped to a folder sees that folder as `/`. Items
readable only through an admin's restricted-area override aren't listed or
reachable. Shortcuts appear as their target, like followed symlinks; broken
ones are hidden. Folder traversal stops on a repeated ancestor or after 32
shortcut hops. A saved path can start at `/dav/_id/{folder_id}/{relative_path}`;
a real top-level item named `_id` wins, and the id root is then unavailable
to that person. Outside frozen folders, a folder reached through a shortcut
hides its own folder shortcuts, so folders that link each other can't
multiply paths for crawlers; inside a frozen folder they are followed, as
publications need.
The id namespace has no directory listing. Names match case- and
Unicode-normalisation-insensitively and are stored NFC.

**Methods.**

| Method | Does |
|---|---|
| `PROPFIND` | Depth 0 or 1 (default 1); `infinity` is 403 `propfind-finite-depth`. Live properties: creationdate, displayname, getcontentlength, getcontenttype, getetag (`"v-<version id>"`), getlastmodified, resourcetype, supportedlock; lockdiscovery when asked for. Listings stream a page (500) at a time. |
| `GET`, `HEAD` | File contents with Range, `If-None-Match`/`If-Modified-Since` (304), `Cache-Control: private, no-cache`. A folder is 405. |
| `PUT` | Creates a file (201) or saves a new version (204), with `ETag`. Streams the body to storage: `Content-Length`, chunked, or `X-Expected-Entity-Length` (Finder). `If-Match: "v-…"` makes it conditional (412 when stale), `If-None-Match: *` refuses to overwrite. The same bytes as the current version (by SHA-256) are a no-op: 204, the same ETag, no new version. |
| `MKCOL` | New folder; 405 when the name exists, 409 when the parent doesn't. |
| `DELETE` | Moves to the trash (restorable as from the web). |
| `MOVE` | Rename and/or move (case-only renames work). Onto an existing file (an editor's safe save) it becomes a new version of the destination and the source goes to the trash, so history is kept. Everything that could refuse the move (locks, rights, a legal hold on the source) is checked first, so a refused MOVE changes neither end. `Overwrite: F` gives 412. |
| `COPY` | Files only; a folder is 501. |
| `LOCK`, `UNLOCK` | Exclusive or shared write locks, Timeout 1 min to 1 h (default 10 min), refresh with an `If` token. LOCK on an unmapped name creates an empty file (201). |
| `PROPPATCH` | Accepted and ignored (no dead properties are kept). |

Errors map to: 403 forbidden, paused account or a managed folder's
structure ([Managed folders](#managed-folders)), 404, 409 conflict, 412
stale, 423 held / under retention / locked by someone else, 507 over quota,
400 invalid name.

**Locks** live in `dav_locks` (migration 0011), so they hold across
replicas. Another user's lock blocks PUT, MOVE, DELETE and LOCK (423); the
holder's own locks never block them, so a user's other machines aren't
locked out. Locks bind WebDAV only: the web app and API ignore them. A lock
taken through a shortcut is on the item it points to. Locking a file needs
write rights; a folder at Depth 0 needs upload rights, and at Depth
infinity (which holds the whole subtree) write rights.

**Mac clutter.** AppleDouble `._*` files, `.DS_Store`, `.localized`,
`.Spotlight-V100`, `.Trashes`, `.fseventsd`, `.metadata_never_index*`,
`.ql_disable*`, `.VolumeIcon.icns` and the Time Machine marker are never
stored: writes succeed and are discarded, reads are 404, and existing items
with those names aren't listed. So extended attributes, Finder tags and
resource forks are dropped. `.TemporaryItems` is kept (apps save through
it).

**Saves.** Finder creates a file as an empty PUT and then PUTs the content.
When the second PUT comes from the same user within 10 minutes onto a file
whose only version is that empty one, the content replaces it: one
`file.created` event (with `replaced_empty_version`), version 1. Activity
from WebDAV is recorded with channel `dav`. A PUT holds one part in memory
(16 MiB, up to 32 MiB for long or large bodies), allocated as bytes arrive,
and each API process streams at most 4 PUTs at once (others wait), so
memory stays near 200 MiB whatever sizes clients claim. A WebDAV file can
be up to about 335 GB (10,000 × 32 MiB; about 300 GB when the length isn't
sent); larger files go through the web app's upload. Quota is checked up
front when the size is known, and again before publishing. If access
control can't be reached, requests get 503, not 401, so Finder doesn't ask
for a new password.

**Write-backs**. Inside a generated folder whose rule is `signal` or `capture`, for someone who may write to the item, writes are answered as below. Everyone else, and every `refuse` rule, gets the 403s of generated folders as before, and sees the folder unchanged. Its writer, for a while, sees held entries by name and in listings: what they saved (over a generated file too, with one ETag `"wb-…"` on the PUT or MOVE answer, PROPFIND, GET, HEAD, `If-None-Match` and `If-Match`; 10 min, kept by LOCK refreshes up to 8 h), a placeholder (10 min), a temporary file (15 min), a folder and what is in it (15 min), and, under `capture` only, generated names they deleted or renamed missing (10 min), or moved to a temporary name mid-save (2 min, or until that save fails).

| Method | Write-back answer |
|---|---|
| `PUT` with bytes | `capture`: recorded and kept, 204 (201 for a new name); the name serves the bytes back to its writer. `signal`: 403 with the change recorded. Over `max_bytes` (declared or not) or the quota: 507, nothing recorded. A fifth body in flight from one person: 429. A body that sends nothing for 30 s, or runs past 2 min (or `max_bytes` at 64 KiB/s): 408, nothing recorded. `If-Match` / `If-None-Match: *` are checked against the ETag its writer sees: 412. |
| `PUT` zero bytes | 201, or 204 over a generated file. A placeholder; never recorded. |
| `PUT` temporary name (`~$x`, `*.tmp`, `*.sb-…`, anything in `(A Document Being Saved By …)/`, …) | Held (`capture` keeps the bytes; `signal` only their hash), 201/204. Never recorded. |
| `PUT`/`MKCOL`/`LOCK` of junk (`Thumbs.db`, `desktop.ini`, …) | 201 (LOCK 200), discarded. |
| `MKCOL` | Records `mkdir`, then 201 and a held folder that takes PUTs (`capture`). `signal`: 403. Of `(A Document Being Saved By …)`: a held folder, not recorded. |
| `DELETE` | Of a held entry: dropped, 204. Of a generated entry (also one showing its writer's saved bytes): records `delete`, 204, and the name is missing for its writer (`signal`: 403). |
| `MOVE` temporary → real name | Records one `put` with the temporary file's bytes (an app's save), 201/204. |
| `MOVE` generated → temporary name | Held, with nothing in it (Office renaming the original away), 201. Not recorded. `capture`: the original's name is then missing for its writer (2 min, or until the save fails), so the rename onto it that follows succeeds with `Overwrite: F` too (201). `signal`: nothing is hidden. |
| `MOVE` generated → new real name in the same folder | Records `move`, 201, with a held placeholder at the new name and the old name missing for its writer. |
| `MOVE` held → other name | The held entry is renamed. |
| `LOCK`, `UNLOCK`, `PROPPATCH` | Answered as if they worked: a lock token that holds nothing but refreshes and unlocks; a new name gets a placeholder (201). |
| `MOVE` out of the folder, `COPY`, a drive file into the folder | 403, as before. |

## Databases

> **Note:** off unless the operator runs the API with `DRIVE_DATABASES=1`.
> Off, every route below answers `404 {"error": "not_found", "message":
> "databases are not enabled"}`, the admin routes included, `/api/v1/config`
> has no `databases`, and MCP doesn't list the `database_*` tools. It is also
> off when the worker sandbox can't be put in place (Linux): `GET
> /api/v1/config` then carries `databases_off` and the admin page says which
> layer is missing. Check `GET /api/v1/config` for `databases` before relying
> on them.

A SQLite file in the drive can be read with read-only SQL
(`POST /api/v1/nodes/{id}/database/query`, `/rows`) and written through named
statements and registered operations (named, ordered groups of statements
run only whole, each with who may call it) committed as new versions by
compare-and-swap (`POST /api/v1/nodes/{id}/database/transactions`, `/edits`,
`/migrate`), with a `database.committed` event per commit, a
`database.replaced` event when the file is replaced outside a transaction,
and `GET /api/v1/nodes/{id}/database/changes` listing both.
Admins have the monitor routes under `/api/v1/admin/databases`; MCP has `database_*` tools. A
*protected* database (one with registered statements, or switched on) can't be
replaced through an upload of a new version, WebDAV or a version restore,
nor renamed, moved or trashed, except by someone who can manage it: those
answer `403` with `"protected": true`. Everything
(shapes, permissions, limits, errors, safety) is in
[`docs/databases.md`](databases.md); the walkthrough is
[Databases: query and write SQLite files](guide-databases.md).

| Method | Path | Who | Result |
| --- | --- | --- | --- |
| POST | `/api/v1/nodes/{folder}/databases` | upload right on the folder | 201 with the description; 200 and `"replayed": true` when the same `operation_id` repeats the same create. 409 `name_conflict`, 409 `operation_id_reused`, 422 for a name not ending `.sqlite`/`.sqlite3`/`.db`/`.db3` or a target that isn't a folder ([Create](databases.md#create)) |
| GET | `/api/v1/nodes/{id}/database` | read | Tables, columns, keys, row counts, statements, `protected`, `editors_edit_rows`, `can`, `limits`, `seq`, `head_version_id`; `?version_id=` for an older version, always read-only ([Describe](databases.md#describe)) |
| POST | `/api/v1/nodes/{id}/database/query` | read; read-only tokens too | `{sql, params?, version_id?, limit?, blobs?}` → `{version_id, limit, columns, rows, truncated}` (`limit` 1000 by default and at most). One read-only statement, named parameters only; refused SQL is 422 `sql_error` ([Query](databases.md#query-read-only)) |
| POST | `/api/v1/nodes/{id}/database/rows` | read; read-only tokens too | `{table, order_by?, desc?, offset?, limit?}` → one page of a table (100 by default, 500 at most; a larger value means 500) with `keys`, `total` and `truncated` (the page stopped at the result size limit) ([Rows](databases.md#rows-the-grid)) |
| POST | `/api/v1/nodes/{id}/database/transactions` | edit; an operation's grant may narrow it | `{operation_id, base_version_id?, statements: [call]}`, a call being `{name, params}`, `{name, param_sets: [...]}` or `{operation, params}` → 200 with the commit (`version_id`, `seq`, `attempts`, `replayed`, each call's `changes`, `RETURNING` rows and an operation's `steps`). 403 for an `internal` statement or an operation the caller may not call, 409 `version_conflict`, 409 `operation_id_reused`, 422 `invalid` naming the call ([Transactions](databases.md#transactions-statements-and-operations)) |
| POST | `/api/v1/nodes/{id}/database/edits` | `can.edit_rows` | `{operation_id, base_version_id, edits: [{op, table, key?, values?}]}` (up to 500) → the commit; `base_version_id` is required ([Direct edits](databases.md#direct-edits)) |
| POST | `/api/v1/nodes/{id}/database/migrate` | manage right | `{operation_id, base_version_id?, sql}` → the commit, one statement named `migrate` ([Migrate](databases.md#migrate-manage-right)) |
| PUT | `/api/v1/nodes/{id}/database/statements` | manage right | `{statements: [{name, sql, description?, internal?}], operations?: [{name, params, steps: [{statement, each?}], min_role?, principals?}]}`, the full set of each (at most 200; leaving `operations` out keeps them) → `{items, operations}` ([Statements](databases.md#statements-manage-right), [Registered operations](databases.md#registered-operations)) |
| PATCH | `/api/v1/nodes/{id}/database/settings` | manage right | `{editors_edit_rows?, protected?}` → the description. `protected: false` while statements are registered is 422 ([Settings](databases.md#settings-manage-right)) |
| GET | `/api/v1/nodes/{id}/database/changes` | read | `?after=<seq>&limit=` (100 by default, 1000 at most; a larger value means 1000) → `{items, next_cursor, more, seq, head_version_id, head_committed}`, oldest first, at most 1 MiB a page (`more: true`: the log goes on); each item is `kind: commit` or `kind: replaced` (with `how`: `upload`, `webdav`, `restore`) ([Changes](databases.md#changes-since-a-cursor)) |
| GET | `/api/v1/admin/databases` | admin | Every database with size, versions, commits, reads, conflicts, errors; `q`, `sort`, `limit` (200 by default, 500 at most), `cursor` ([Admin monitor](databases.md#admin-monitor)) |
| GET | `/api/v1/admin/databases/inflight` | admin | Writes queued or running on each API replica, against the cap; `limit` (200 by default, 500 at most), `cursor` |
| GET | `/api/v1/admin/databases/operations` | admin | The operations log; `node_id`, `actor_id`, `kind`, `outcome`, `since`, `until`, `before`, `limit` (100 by default, 500 at most), `cursor` |
| GET | `/api/v1/admin/databases/{id}` | admin | One database: operations, changes, statements and `database.committed` deliveries, each a page of at most 50 with its own cursor (`operations_cursor`, `changes_cursor`, `statements_cursor`, `deliveries_cursor`) |

Errors specific to databases: 409 `version_conflict` and `operation_id_reused`,
413 `database_too_large`, 413 `request_too_large` (a body over 1 MiB),
422 `not_a_database`, `sql_error`, `statement_timeout`, `statement_memory`,
`result_too_large`, and 429 `rate_limited` with `Retry-After: 2` when no
slot frees up in time or the caller (a person, service or link, across all
its tokens) already holds its share, fewer than half of them
([all of them](databases.md#errors)). Renaming,
moving or trashing a protected database, or a folder holding one, without the
manage right is 403 with `"protected": true` and the database's `node_id`.
Events: `database.committed` per commit, `database.replaced` when the file is
replaced outside a transaction.

## Scripts

Off unless `DRIVE_SCRIPTS=1`; off, every script route answers 404. The
routes are documented beside the feature, not repeated here:

- People's routes (the actions on a folder, running one, reading a run):
  [Using actions](guide-scripts.md#using-actions).
- Admin routes (bundles, versions and their review and approval, bindings,
  the stop switch): for drive admins, under `/api/v1/admin/`, documented
  with the drive's operations rather than here.
- Hooks, schedules, deliveries and chains (admin): [Admin
  routes](scripts-automation.md#admin-routes).
- What a script may call, and what each call answers: [Host
  calls](guide-scripts.md#host-calls), generated from the operation table.

## Ops

`GET /healthz` (process up), `GET /readyz` (DB + S3 reachable), `GET /metrics` (Prometheus).
Transform completions increment `drive_transform_runs_total{state}`. Each timed run contributes one observation to `drive_transform_run_seconds`, and each executed, timed step contributes one to `drive_transform_step_seconds{provider,op,state}`. A worker step served from cache increments `drive_transform_step_cache_hits_total{provider,op}`. The `drive_transform_stuck_deletions` gauge counts queued object deletions with at least one failed attempt. `drive_transform_wait_seconds` observes how long readers waited for a build and `drive_transform_cache_hits_total` counts generated opens served from a stored result. The worker exports `drive_worker_inline_busy`, and `drive_worker_jobs_total`, `drive_worker_job_duration_seconds` and `drive_worker_bytes_read_total` labelled by job kind (`transform.inline`, `transform.job`, …).

