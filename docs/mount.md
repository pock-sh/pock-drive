# Mount client: `pock-drive/1`

The drive app mounts the drive as a disk. The model:
- a per-person manifest, refreshed by ETag;
- immutable bytes fetched through the API with range reads into a verified
  local cache;
- linking by browser approval of a short code;
- heartbeats for diagnostics.

It covers only what maps onto a filesystem; sharing, links, versions, search
and admin stay in the web app.

The server half is built and tested (`api/internal/e2e/mount_test.go`).
The native clients are not built yet.

## Linking (device-code flow)

1. The app calls `POST /api/mount/v1/link` with `{client, machine, app_version, platform}` (`platform`: `windows`, `macos` or `linux`). This needs no auth and is rate limited per IP (429 `rate_limited`). It answers 201, `Cache-Control: no-store`, with `{device_code, user_code: "BCDF-GHJK", verification_url, interval: 5, expires_in: 600}`. `device_code` starts with `odl_` and is the app's secret: never show or log it.
2. The app opens `verification_url` (`https://drive.example.com/link?code=…`) and shows the code. The person signs in and checks the machine name. Their browser then calls `GET /api/v1/device-links/{code}` (404 for a code that doesn't exist; otherwise the request with its `status`: `pending`, `approved`, `denied`, `expired`…), then `POST …/approve` with optional `{read_only}`, or `…/deny`. Approving needs the **mount** capability: members have it, guests only when an admin turns it on. A token can't approve anything.
3. The app polls `POST /api/mount/v1/link/token` with `{device_code}`:
   - 428 `authorization_pending` while it waits;
   - 200 `{token, device_id, user}` exactly once;
   - 403 if denied;
   - 410 if expired or already claimed;
   - 404 for a device code that isn't one.

The token is an `odt_…` bearer token of kind **mount**. It needs the mount capability, never appears in the API-token list, and is revoked by unlinking the device (`DELETE /api/v1/devices/{id}`, by its owner or an admin). Linking and unlinking are audited as `device.linked` and `device.revoked`.

A mount token also works on the rest of `/api/v1` (that is how the app saves, through the upload API), recorded with channel `mount`, except that it can't create tokens and every `/api/v1/transforms` write answers 403. A read-only device's token is read-only there too.

## Mount surface (mount tokens only)

| Method | Path | Notes |
|---|---|---|
| GET | `/api/mount/v1/bootstrap` | Returns `contract`, `user`, `read_only`, `web_url` (the drive's site, for "open in browser"), `capabilities` (`write`, `range_reads`, `conditional_saves`, `generated`), `limits` (`max_range_bytes` 64 MiB, `max_file_bytes` 5 TiB), `refresh` (manifest 30 s, heartbeat 30 s, access recheck 15 s) and `endpoints`. |
| GET | `/api/mount/v1/manifest` | `{contract, entries: [{id, parent_id, path, kind, size, sha256, version_id, version, modified, writable, can_upload, generated, publication, via_shortcut}]}`. Has a strong `ETag`; `If-None-Match` gives 304. |
| GET/HEAD | `/api/mount/v1/nodes/{id}/content?version=` | One byte range per request (206/416). `ETag` is `"v-<version id>"`, fixed for the version; `Repr-Digest: sha-256=:…:` once the worker has hashed it. Access is checked on every read. Bytes are never served from a presigned URL. Also takes a generated file's id (below). |
| GET | `/api/mount/v1/generated/{id}` | One generated folder's direct entries (below). Has a strong `ETag`; `If-None-Match` gives 304. |
| GET | `/api/mount/v1/publication/{id}` | One publication directory's direct entries (below, "Publications"). Has a strong `ETag`; `If-None-Match` gives 304. |
| POST | `/api/mount/v1/heartbeat` | Takes `{state, mount_path, error_code, app_version, platform}` and answers 204. `error_code` must match `[a-z0-9_.-]{0,64}`, never free text. Read-only devices send heartbeats too. |

**What the manifest contains:** everything the person can read with their own access.
- Readable drive root: their tree sits at `/` and items shared with them from elsewhere are under `/Shared with me/`.
- No readable root (guests): the shared items are the top level.
- Restricted folders appear only to people who hold a grant inside them. An admin's override is web-only and audited, so a mount never lists restricted areas.

**Saving:** the app uses the normal upload API (`/api/v1/uploads`) with `conflict: "new_version"` and `base_version_id` set to the version it opened. If someone saved in between, the result is 409 `version_conflict`, and the app keeps the local copy as a conflict file rather than overwriting. New files use `conflict: "fail"`. Read-only devices can't write.

**Sealed folders** (`docs/api.md`, "Sealed folders"): every entry in a sealed subtree has `writable: false` and `can_upload: false`, and the upload API refuses new files and new versions there (403). Reads are unchanged.

**Managed folders** (`docs/api.md`, "Managed folders"): folder entries at and below a folder a service manages have `can_upload: false` unless the device's person is that service (never, in practice: services don't link devices). Files keep their usual `writable`. Renames, moves, deletes and new items there are refused over WebDAV with 403 (`core.ErrManagedTree`, mapped before `ErrManaged`'s 423 in `dav.statusFor`), so the client should surface it as a permission error, not a lock. There is no force over WebDAV.

**Generated folders** (`docs/transforms.md`; bootstrap capability `generated`). They are computed, not stored, and their files are made when first read, so the manifest lists only each item's top generated folder per binding, never what is inside:
- Manifest entry: `generated: true`, `kind: "folder"`, `writable: false`, `can_upload: false`, `size: 0`, no version; `parent_id` is the item. Its id is stable while the item and binding exist. Folders inside it are not in the manifest. Adding, changing or turning off a binding changes the manifest `ETag`.
- `GET /api/mount/v1/generated/{id}` lists a generated folder or sub-folder: `{entries: [{id, name, kind, size, size_exact, result_key, etag?, state, offline, modified, write_back?}]}` (`etag`: a built file's result ETag, as reads answer it). Listing a probed folder may enqueue its name probe. File content builds on open. `offline: true` marks a file not built yet; its `size` is an estimate (`size_exact: false`). `state` is `not_built`, `building`, `built` or `failed`. Sub-folders are listed the same way. Any other id is 404.
- Content by generated file id: built, it serves bytes with one range per request, `ETag: "r-<sha256 of the bytes>"` and `Cache-Control: private, no-cache` (the bytes change when a source, setting or provider does: revalidate). Not built, it follows the binding's `on_miss` as the HTTP API does: waits and streams, or 503 with `Retry-After`; 502 when a step failed or is in back-off; 429 with `Retry-After` at the person's live-run cap. HEAD never builds: it has the ETag and length only once built. `?version=` is refused (422 `generated_no_versions`, GET and HEAD).
- **Reading generated files listed by `/api/v1/nodes/{id}/children`** (a client that lists folders with the HTTP API instead of this manifest; the desktop app does). A generated folder's children are ordinary-looking `DriveNode`s with UUID-v5 ids, `current_version: null` and a `generated` object (`docs/api.md`, "Generated files and runs"). They have no versions, so a client must not key them by version id:
  - Read with `GET /api/mount/v1/nodes/{id}/content` and **no `version` parameter**. A `version` (even the node's own id) is 422 `generated_no_versions`. An empty `version=` counts as none.
  - Validate with the result ETag. A built entry's listing gives it as `generated.etag` (`"r-<sha256>"`), exactly as the read answers it, so no probe is needed; send it as `If-Range` with ranged reads. An entry not built yet has no `etag`: read without `If-Range` (the first read builds), then use the ETag that read answered. `generated.etag` changes when the bytes do (`result_key` too).
  - `size` is exact only when `generated.size_exact` is true (built). Before that it is an estimate: size ranges from the first read's `Content-Range` total (or a 200's `Content-Length`), never from the listing.
  - An `If-Range` that is not the current result ETag (`"v-…"`, an old `"r-…"`) is answered as HTTP says: 200 with the whole file, its `Content-Length` and its current ETag; the range is ignored. A client that pins with `If-Range` sees the other ETag and starts again from the new bytes.
  - Not built yet: 503 `building` with `Retry-After` (retry, do not fail the read at once), 502 `{step, error}` while a failed step is in back-off (an error for that file until it ends), 429 with `Retry-After` at the person's live-run cap.
  - Keeping them current: builds, rebuilds and rule changes write nothing to the changes feed (generated entries are computed, not stored). A changed **source** is a real node: `/changes` sends its `upsert`, and the client re-lists the generated folders of the item that holds it (the folder beside which they are listed). Other changes (a rule or its settings changed, a provider updated, someone else's build finished, a failed build recovered) show only in the listing. To pick them up cheaply, revalidate a generated folder the person is looking at with `GET /api/mount/v1/generated/{id}` and `If-None-Match` set to its last `ETag`: 304 means no entry changed (the ETag is a hash of every entry, `result_key`, `etag`, `size`, `size_exact` and `state` included).
- A generated file is shown offline until opened; scanners should skip `offline` files rather than open them all.
- Read-only devices read generated files too (and so start builds, under the same per-person limits). No mount token may start "build all" or change transforms: `/api/v1/transforms` writes answer 403.
- Access is checked on every request with the same rule as everywhere: the reader must read the item and every source file the folder's inputs matched, unless the binding's outputs are public. Otherwise the folder is absent from the manifest and its ids are 404.
- Uploads into a generated folder or under a generated file are refused as read-only (403), unless the folder's rule takes write-backs (`docs/transforms.md` section 13).
- **Write-backs.** A generated listing entry carries `write_back: "signal" | "capture"` when this person may send writes there. It is absent otherwise, so listings of `refuse` rules are unchanged. Entries stay `writable: false` and `can_upload: false`: the mount itself never writes there.
  - A client that wants to offer it saves through the upload API as usual. `capture` keeps the bytes and the generated file stays as built; the ticket and the completion carry `write_back`, and the event's `surface` is `mount`. `signal` refuses with 403 `generated_write_recorded`.
  - Mount tokens can't claim or resolve write-backs: `/api/v1/transforms` writes answer 403.

Parameterized bindings contribute one manifest entry per winning preset.
The manifest uses the HTTP listing's binding precedence, real-name clash
rules and source access checks. An allowed non-preset name becomes reachable
on the mount through the generated listing and content endpoints **by id**
after an HTTP or WebDAV path lookup records the id. It stays out of the manifest.

**Publications** (frozen folders, `docs/transforms.md` section 11). Only a
freeze that is `ready` counts: until then, and after a failure, the folder
and its shortcuts appear as they would unfrozen. A frozen folder applies only
to people who can see it: someone given only a folder below it gets an inner
frozen folder they can see, or else live results. Real directory paths through
a ready frozen folder carry its frozen generated folder ids. Outside frozen
folders a shortcut is a symlink to the target's manifest path
(`kind: "shortcut"`, `target`), so a `current` shortcut to a frozen folder
serves that folder's frozen results.

Inside a frozen folder a folder shortcut is not a symlink: following it to
the target's path would show the target's own results, while HTTP and WebDAV
serve this publication's. It is a directory of the publication instead:
- Manifest entry: `kind: "folder"`, `publication: <frozen folder id>`,
  `via_shortcut: true`, `writable` and `can_upload` false, no `target`. Its
  `id` is the shortcut's own id (each publication has its own shortcut
  nodes, so two publications sharing a variant have different ids for it).
  It is not expanded in the manifest, which stays bounded, and the manifest
  writes nothing.
- `GET /api/mount/v1/publication/{id}` lists it:
  `{entries: [{id, name, kind, size, sha256, version_id, version, modified,
  writable, can_upload, generated?, publication?, via_shortcut?}]}`. Real
  folders and folder shortcuts below are directories of the same publication
  (`publication` set; list them the same way), with ids of the publication's
  own, recorded when a listing returns them. A path never revisits a folder
  already on it (a real folder or a shortcut target), and nested folder
  shortcuts are followed up to 32 hops. A freeze records at most 100,000 of
  these directories; a listing that would pass that answers 507
  (`publication_too_large`, with a message) and the freeze's `problem` says
  so. Generated folders (`generated: true`) are the publication's frozen
  ones: list them with `/generated/{id}` and read their files by id as usual,
  which serves the publication's frozen bytes, as HTTP and WebDAV do for the
  same path. Real files, and files reached by file shortcuts, keep their own
  ids and versions (their bytes don't depend on the publication) and are read
  through `/nodes/{id}/content`.
- Everything inside is read-only on the mount; edit at the real path.
- Access is checked on every listing, on the nodes of the path only: the
  frozen folder, then each shortcut, its target and each folder down to the
  directory must still be in place, live and readable by the person. Else 404.

**Live changes:** `GET /api/v1/stream` (SSE, bearer works) signals a refetch sooner than the 30 s poll.

## Clients (next)

| OS | Plan | Reuse |
|---|---|---|
| Windows (first: Revit users) | .NET 10 tray app with a Dokany mount, read-write | A content cache, drive tree, session and telemetry core, a Dokany adapter, CI mount tests, signing (`signtool` plus Inno Setup), and the save rules above. |
| macOS | Decide: **File Provider** (no kext, files on demand, needs a Developer ID, notarization and an app extension) or **fuse-t** (kext-less, mount-style, closest to the Windows model) | A Swift menu-bar shell with Keychain storage. Don't use the rclone/WebDAV stack. |

Not in v1:
- offline use;
- file locking for Revit central models (needs a lease API: future `POST /nodes/{id}/lock`);
- Linux.
