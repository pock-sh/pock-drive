# API reference: plugins, extensions, workers, federation and accounts

This page covers the routes not described in [API](api.md): plugin bindings and
the routes plugins register, extensions and enrichment, the worker mesh, the
photos timeline and storage tools, server backups, branding, system update,
federation, peer-to-peer transfer, vault folders, local accounts, passkeys and
the desktop sign-in hand-off. Conventions (error shape, the `X-Drive-Request`
header, read-only tokens) are as in [API](api.md).

Who may call a route:

- **Signed in**: routes under `/api/v1` (and `/p/{binding_id}`) take a session
  cookie or a bearer personal token. Cookie requests other than GET and HEAD
  need `X-Drive-Request: 1`; read-only tokens are refused for writes (403
  `forbidden`, "this token is read-only").
- **Admins**: the `/api/v1/admin` routes have no group-wide admin check; each
  handler or the core function it calls checks the caller's role, as noted per
  route. A few non-admin paths check the role the same way.
- **Worker**: `/api/worker/v1` takes the `DRIVE_WORKER_TOKEN` bearer secret
  or the session cookie of an enabled admin (checked as any cookie request is).
- **Anonymous**: routes registered outside those groups; each section says what
  credential, if any, the handler checks itself.

## Plugins and plugin bindings

A plugin is a manifest installed in the drive (`PluginDef`); a binding attaches
it to one folder scope path (`PluginBinding`). Each binding exposes the
plugin's UI actions as quick actions and the plugin's declared routes under
`/api/v1/p/{binding_id}` (kind `api`) and `/p/{binding_id}` (kind `web`).
Running an action records a plugin run (`PluginRun`) and either queues a
worker job (runtime `worker`) or posts to the plugin's `webhook_url`
(runtime `webhook`). Terminology is in [Plugins](plugins.md).

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/plugins/quick-actions` | | `{items: ScopedPluginAction[]}` |
| POST | `/api/v1/plugins/{binding_id}/actions/{action_id}` | action input (JSON object or form) | `PluginRun`: 202 queued or running, 200 done, 422 failed |
| GET, POST, PUT, PATCH, DELETE | `/api/v1/p/{binding_id}` | depends on the plugin route | `PluginRun` (same statuses), or the status document for a `_status` route |
| GET, POST, PUT, PATCH, DELETE | `/api/v1/p/{binding_id}/{path…}` | depends on the plugin route | as above |
| GET, POST, PUT, PATCH, DELETE | `/p/{binding_id}` | form fields | 200 `text/html` page |
| GET, POST, PUT, PATCH, DELETE | `/p/{binding_id}/{path…}` | form fields | 200 `text/html` page |
| PUT | `/api/worker/v1/plugin-uploads/{id}` | raw file bytes | 200 `{node_id, filename, bytes, scope_path, already_existed?}` |

> **Permission:** every route above except the worker upload needs a signed-in
> caller (session cookie or bearer token); a cookie request other than GET or
> HEAD must send `X-Drive-Request: 1`, and a read-only token is refused for
> anything but GET and HEAD (403 "this token is read-only"). Bindings are
> drive-wide, not per person. A binding, its runs and its status document are
> shown only to admins and to people who can open its scope folder (anyone
> else gets 404, or an empty list); for non-admins, config values whose key
> looks secret (containing `secret`, `token`, `passw`, `key`, `cookie`,
> `auth`, `credential`, `private` or `session`) read `"[hidden]"`.
> Running an action needs the right to add files to the scope folder, as an
> upload there would (403 otherwise). Plugin routes that run an action answer
> POST only, and the read-only ones (`_status`, `_web_form`) GET and HEAD
> only (405 `method_not_allowed` with an `Allow` header otherwise), so every
> action goes through the `X-Drive-Request` check. The worker upload is not
> behind any sign-in; its `token` query parameter is the credential.

### Quick actions

`GET /api/v1/plugins/quick-actions` lists one entry per UI action of every
binding that is enabled, whose plugin is enabled, and whose scope path the
caller can open (`scope_valid`). Not paged.

```jsonc
// ScopedPluginAction
{ "binding_id": "memes-downloader", "plugin_id": "pock.media-downloader",
  "plugin_name": "Media Downloader", "action_id": "download",
  "label": "Download", "cmd_k_title": "Download to memes", "description": "…",
  "icon": "download", "placement": "toolbar", "submit_label": "Download",
  "scope_path": "/public/memes", "folder_name": "memes", "target_node_id": "…",
  "fields": [{ "name": "url", "label": "URL", "type": "url", "required": true }],
  "rest_endpoint": "/api/v1/plugins/memes-downloader/actions/download",
  "mcp_tool_name": "…_download" }
```

- `placement` defaults to `toolbar`; `icon` falls back to the plugin's icon;
  `submit_label` falls back to `label`.
- `cmd_k_title` is the action's `cmd_k_template` with `{{folder_name}}` and
  the other binding placeholders filled in (default `<label> ({{folder_name}})`).
  A binding `label` replaces it when the plugin has exactly one UI action.

### Running an action

`POST /api/v1/plugins/{binding_id}/actions/{action_id}` runs one action
against the binding's scope folder.

- **Input:** a JSON object, or `application/x-www-form-urlencoded` /
  `multipart/form-data` fields (a form value `true` or `on` becomes `true`,
  `false` becomes `false`). Query parameters are added for keys the body
  doesn't set. A body that isn't valid JSON is ignored, not refused.
- **`wait`** (query or body): `1`, `true` or `yes` (or body `true`) waits up
  to 120 s for the run to finish; a number of seconds waits that long, at most
  300. Without it the answer comes at once.
- **`trigger`** (query or body): recorded on the run; default `rest`.
- If `action_id` names one of the plugin's `ui_actions`, each `required`
  field must be present and non-blank. An `action_id` that isn't a UI action
  is not refused; it is passed to the worker or webhook as is.
- The answer is the run as it stands when the wait ends: 200 when its
  `status` is `done`, 422 when `failed` (the body is the run, not an error
  envelope), otherwise 202 (`queued` or `running`).

For runtime `worker` the job's parameters are the input plus `_action`,
`_binding_id`, `_scope_path`, `_folder_name` and `_config` (the binding's
`config`), and it needs the plugin's `required_caps` (default
`["psychoscript.v1"]`). For runtime `webhook` the drive posts
`{run_id, binding_id, plugin_id, action_id, scope_path, target_node_id, config, input, upload_url}`
to `webhook_url` with an `X-Pock-Plugin-Signature` header (hex HMAC-SHA256 of
`plugin-webhook:<run id>` under the drive's secret), waits up to 2
minutes, and marks the run failed on a transport error or HTTP 400 and above;
a JSON answer becomes the run's `result` (with `http_status`).

| Error | When |
| --- | --- |
| 403 `forbidden` | The caller may not add files to the scope folder (a reader, a sealed folder, a read-only host mount), or the token is read-only. |
| 404 `not_found` | No binding with that id that the caller can see ("plugin binding not found: …"), or its plugin is gone. |
| 422 `invalid` | "plugin or binding is disabled". |
| 422 `invalid` | "binding scope … is unavailable: …": the scope folder doesn't exist, isn't a folder, or the caller can't open it. |
| 422 `invalid` | "field "…" is required". |

```jsonc
// PluginRun
{ "id": "…", "binding_id": "memes-downloader", "plugin_id": "pock.media-downloader",
  "action_id": "download", "trigger": "rest", "scope_path": "/public/memes",
  "target_node_id": "…", "worker_job_id": "…", "actor_id": "…",
  "status": "queued" | "running" | "done" | "failed", "progress": 3,
  "stage": "Starting…", "display_name": "clip.mp4",
  "input": { "url": "https://…" }, "result": {}, "logs": [], "error": "",
  "created_node_id": "", "created_filename": "", "run_ms": 0,
  "created_at": "…", "finished_at": "" }
```

### Plugin-registered API routes

`/api/v1/p/{binding_id}` and `/api/v1/p/{binding_id}/{path…}` answer every
method. The drive looks for a route in the plugin's `routes` with `kind: "api"`,
the same method (a route with an empty `method` matches any) and the same
path relative to the binding (leading and trailing slashes ignored; the bare
`/api/v1/p/{binding_id}` is path `/`).

- No matching route: 404 `{"error": "not_found", "message": "no API route <METHOD> <path> registered for binding <id>"}`.
- A route whose `action_id` is `_status` answers GET (and HEAD) with 200
  `{binding: PluginBinding, plugin: {id, name, version, routes}, recent_runs: PluginRun[]}`
  (the newest 15 runs of the binding). It does not check that the binding is
  enabled. Only admins and people who can open the scope folder see it, and
  secret-looking config values are hidden from non-admins as above.
- Any other route runs its `action_id` exactly as
  [Running an action](#running-an-action) does, with trigger `rest` (a
  `trigger` in the request is ignored), the same input and `wait` rules, and
  the same answers and errors. It answers POST only.
- A manifest (`POST /api/v1/plugins`) whose route runs an action with a method
  other than POST, or whose `_status` / `_web_form` route isn't a GET, is 422
  `invalid`; an empty `method` becomes POST (GET for those two). A route's
  `kind` must be `api` or `web`.
- An unknown `binding_id` is 404 `not_found`.

The built-in media downloader registers `/download` (POST, runs `download`)
and `/status` (GET, `_status`).

### Plugin-registered web routes

`/p/{binding_id}` and `/p/{binding_id}/{path…}` match the plugin's routes with
`kind: "web"` the same way and answer HTML.

- No matching route: 404 `text/plain` "404 page not found". An unknown
  binding is a JSON 404 `not_found`.
- A route whose `action_id` is `_web_form` renders a form built from the
  plugin's first UI action, posting to the binding's `/submit` path. The page
  sends the form with `fetch` and `X-Drive-Request: 1` (form-encoded, the
  session cookie included) and shows the status from the page it gets back.
- Any other route runs its action with trigger `web` and waits up to 60 s
  unless `wait` says otherwise, then answers the same page with the run's
  short id, status, saved file name and error. If the run can't be started the
  page shows the error message; the status is 200 either way.
- The usual sign-in rules apply: a plain HTML form post signed in with the
  session cookie (one from another site, say) is refused (403 "missing
  X-Drive-Request header"); the built-in form's own script sends the header.
- Routes that run an action answer POST only; `_web_form` answers GET and
  HEAD only (405 otherwise).

The built-in media downloader registers `/` (GET, `_web_form`) and `/submit`
(POST, runs `download`).

### Worker plugin uploads

`PUT /api/worker/v1/plugin-uploads/{id}` is where a plugin's worker job or
webhook writes its output file. `{id}` is the plugin run id. It is
registered outside the worker route group, so it takes neither a worker token
nor a session; the drive hands out the full URL (as the worker job's output
URL, and as `upload_url` in a webhook payload).

| Parameter | Where | Meaning |
| --- | --- | --- |
| `token` | query | Required. `<expiry>.<signature>`: the expiry in Unix seconds (6 hours after the URL was handed out), and the hex HMAC-SHA256, under the drive's secret, of the run id, the id of the person who started the run and the expiry. It works once, and only while the run is `queued` or `running`. |
| `X-Pock-Filename` | header | The file name, URL-decoded; the `filename` query parameter is used when the header is absent. Only the last path element is kept. Default `download_<first 8 of run id>.mp4`. |
| `Content-Type` | header | The file's type; guessed from the name when empty. |

- The file is saved as the person who started the run, once central access
  control says they may still use the drive, with the checks an upload of
  theirs gets: the right to add files to the run's scope folder, the seal,
  folder quotas, and a limit of 16 GiB per file.
- It goes into the run's scope folder. In a host-mounted folder an existing
  file with the same name and size is kept (`already_existed: true`); a
  different size gets a free ` (1)`…` (99)` name. In a managed folder it is
  saved as a WebDAV PUT would be: a name in use gets a free ` (1)` name, and
  the new file is that person's.
- The run's `created_node_id` and `created_filename` are set, and a
  `file.created` event is emitted.
- A refused or failed save writes nothing and leaves the URL usable (while it
  lasts); a saved file uses it up.

| Error | When |
| --- | --- |
| 401 `unauthenticated` | A missing, wrong or altered `token`, a token for another run, an unknown run, or the person who started the run is disabled or no longer allowed by central access control. |
| 403 `forbidden` / `sealed` | That person may not add files to the folder, or it is sealed. |
| 410 `upload_expired` | The token has expired, the run has finished, or the URL was already used. |
| 413 `quota_exceeded` / `request_too_large` | Over a folder quota, or over the 16 GiB limit. |
| 503 `access_unavailable` | Central access control could not be asked. |

## Extensions and enrichment

Extensions are the built-in per-format enrichment pipelines (stages such as
probing, transcription, OCR, description, faces, music recognition and
embeddings) and the vector spaces they fill. See
[Extensions and search](extensions-and-search.md). Enrichment, entities,
music and the cluster map work on host-mounted folders only, and only on a
SQLite-backed drive; elsewhere the lists are empty and the writes fail (500
`internal`, or 404 for node reads).

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/extensions` | | `ExtensionsOverview` (over the mounts the caller can read) |
| PATCH | `/api/v1/extensions/{id}` | `{stages: {<stage id>: bool}}` | `ExtensionsOverview` (admin) |
| GET | `/api/v1/extensions/runs` | | `{runs: EnrichmentRun[]}`: the newest 20 the caller may see |
| POST | `/api/v1/extensions/runs` | `{folder_id?, tag?, extension_id?, stages?, spaces?, force?, limit?}` | 202 `EnrichmentRun` (admin) |
| GET | `/api/v1/nodes/{id}/enrichment` | | `NodeEnrichment` |
| POST | `/api/v1/nodes/{id}/enrich` | `{stages?, force?}` | `NodeEnrichment` after the run |
| GET | `/api/v1/entities` | `?q=&limit=` | `{items: Entity[]}` (from files the caller can read) |
| PATCH | `/api/v1/entities/{id}` | `{name}` | `{ok: true}` (admin) |
| GET | `/api/v1/entities/{id}/crop` | | a face crop from a file the caller can read |
| GET | `/api/v1/music/tracks` | `?limit=` | `{items: [{title, artist, count}]}` (from files the caller can read) |
| GET | `/api/v1/clusters/map` | `?folder_id=&tag=&space=&k=` | `ClusterMap` |

> **Permission:** all need a signed-in caller, with the usual cookie and
> read-only token rules. The three marked admin check the caller's base role
> is `admin` in the handler (403 `forbidden` "admin required"). Node
> enrichment and the cluster map check that the caller can open the host
> mount. The overview, the run list, entities, crops and music tracks have no
> further check and cover the whole drive.

These handlers read their JSON bodies without the strict decoder: unknown
fields are ignored, and invalid JSON is 422 `invalid` "invalid request"
(`POST …/enrich` ignores a bad or empty body and uses the defaults).

### Overview and stage settings

`GET /api/v1/extensions` answers:

```jsonc
// ExtensionsOverview
{ "extensions": [{ "id": "pock.video", "name": "…", "description": "…",
    "formats": ["mp4"], "capabilities": ["metadata", "embedding"],
    "stages": [{ "id": "transcribe", "label": "…", "provider": "metadata",
                 "backend": "mlserver", "description": "…", "enabled": true }],
    "spaces": [{ "space": "text_semantic", "model": "…", "dim": 768,
                 "modality": "text", "description": "…", "count": 120 }],
    "enriched_count": 42 }],
  "backends": { "ml_server_url": "…", "ml_server_ok": true, "loaded_models": {},
    "gemma_ok": true, "gemma_model": "…", "ollama_url": "…", "ollama_ok": false,
    "vlm_model": "…", "ffmpeg_ok": true, "shazam_ok": false },
  "runs": [/* newest 12 EnrichmentRun */],
  "entities_count": 7, "music_tracks_count": 3 }
```

Every count (`enriched_count`, a space's `count`, `entities_count`,
`music_tracks_count`) is over the host mounts the caller can open, and
`runs` are the runs they may see (below): what was found in files someone
can't open is not counted for them.

`PATCH /api/v1/extensions/{id}` merges `stages` into the stored on/off
settings for that extension and answers the new overview. Neither the
extension id nor the stage ids are checked against the known ones.

### Enrichment runs

`POST /api/v1/extensions/runs` starts a background run over host-mounted
files and answers at once.

- `folder_id`: a host-mounted folder (the caller must be able to open its
  mount). An id that isn't one, or doesn't parse, is ignored and the run
  covers every host mount ("Entire Drive").
- `tag`: only files whose effective tags match.
- `extension_id`: only files that extension handles.
- `stages`: run only these stages. With no `stages`, `spaces` picks them:
  `text_semantic` adds `embed_text`, `visual_clip` adds `embed_visual`.
- `force`: re-run files already enriched. Without `force` and without
  stages, files whose enrichment is `done` are counted as done and skipped.
- `limit`: at most this many files, newest first.

```jsonc
// EnrichmentRun
{ "id": "…", "scope_label": "clips · #promo", "scope_mount": "media",
  "scope_rel": "clips", "scope_tag": "promo", "extension_id": "",
  "stages": [], "spaces": [], "force": false,
  "status": "running" | "done" | "failed", "total": 80, "done": 12,
  "failed": 0, "message": "Processed 12 / 80", "started_at": 1764400000,
  "finished_at": 0 }
```

`started_at` and `finished_at` are Unix seconds. `GET /api/v1/extensions/runs`
lists the newest 20 the caller may see: a run over one host mount (`scope_mount`)
to those who can open that mount, a run over every mount (`scope_mount` empty)
to admins only (not through a folder-scoped token). `GET /api/v1/extensions/queue`
lists its `active_runs` the same way.

### Node enrichment

`GET /api/v1/nodes/{id}/enrichment` reads what enrichment found for one
host-mounted file. A node that isn't a host-mount entry, or whose mount the
caller can't open, is 404 `not_found`; an id that isn't a UUID is 422
`invalid`. A file not enriched yet answers `status: "none"` with empty lists.

```jsonc
// NodeEnrichment
{ "node_id": "…", "extension_id": "pock.video", "status": "done",
  "duration_secs": 31.2, "width": 1080, "height": 1920, "has_audio": true,
  "loudness_lufs": -14.1, "transcript": "…", "transcript_lang": "en",
  "transcript_segments": [{ "start": 0, "end": 4.2, "text": "…" }],
  "ocr_text": "…", "description": "…", "vlm_tags": ["street"],
  "emotion": "…", "template_name": "…",
  "music": { "title": "…", "artist": "…", "album": "…", "genre": "…",
             "cover_url": "…", "source": "…" },
  "entities": [{ "cluster_id": 3, "name": "Person #3", "score": 0.91,
                 "crop_url": "/api/v1/entities/3/crop", "face_count": 14 }],
  "vectors": [{ "space": "text_semantic", "model": "…", "dim": 768,
                "updated_at": 1764400000 }],
  "stages": {}, "updated_at": 1764400000 }
```

`entities` holds at most 16 people, most-seen first. `music` is present only
when a title or artist was found.

`POST /api/v1/nodes/{id}/enrich` enriches that file now, in the request,
and answers its `NodeEnrichment`. `stages` runs only those stages (whatever
the stage settings say); without it the enabled stages run. `force` re-runs
stages already done. The same 404 and 422 apply; a folder, a file type no
extension handles, or a stage failure is 500 `internal`.

### Entities (people)

`GET /api/v1/entities` lists face clusters that appear in at least one file the
caller can read (a host mount they can open), named ones first, then by file
and face count. A cluster also seen in files they can't read is listed with
`face_count` and `node_count` over the files they can read only. `q` matches the name or
automatic name (case-insensitive substring). `limit` defaults to 60; a value
above 200 falls back to 60. Not paged.

```jsonc
// Entity
{ "id": 3, "name": "Person #3", "auto_name": "", "face_count": 14,
  "node_count": 5, "crop_url": "/api/v1/entities/3/crop", "updated_at": 1764400000 }
```

`name` falls back to `auto_name`, then `Person #<id>`.

`PATCH /api/v1/entities/{id}` sets the name (trimmed; empty clears it, so the
fallback shows again). An unknown id still answers `{ok: true}`. A non-numeric
id is 422 `invalid`.

`GET /api/v1/entities/{id}/crop` serves a face crop of the cluster taken from a
file the caller can read: the representative one when it is such a face,
otherwise the first such crop still on disk, with
`Cache-Control: private, max-age=86400`. 404 `not_found` when there is none,
including a cluster seen only in files the caller can't read.

### Music tracks

`GET /api/v1/music/tracks` counts recognised tracks across the enriched files
the caller can read (host mounts they can open), grouped by artist and title (case-insensitive), most frequent first.
`limit` defaults to 40; a value above 100 falls back to 40.

### Cluster map

`GET /api/v1/clusters/map` groups embedded host-mounted files into topics
(e-means) and lays them out in 2D (UMAP).

| Parameter | Meaning |
| --- | --- |
| `folder_id` | A host-mounted folder to limit the map to; 404 when the caller can't open its mount. Any other value (a managed folder, a bad id) is ignored and the map covers every mount the caller can open. |
| `tag` | Only files with this effective tag (a leading `#` is dropped). |
| `space` | `text_semantic` (default) or `visual_clip`. When the chosen space has no files and the other has, the other is used. |
| `k` | Number of clusters, 1 to 20; otherwise chosen from the file count (3 to 10). Never more than the number of files. |

At most 420 files are placed; above that an even sample is taken
(`total_docs` is the count before sampling).

```jsonc
// ClusterMap
{ "algorithm": "e-means", "projection": "UMAP-2D", "space": "text_semantic",
  "available_spaces": ["text_semantic", "visual_clip"],
  "model": "google/embeddinggemma-2", "scope_label": "Entire Drive",
  "total_docs": 380, "k": 6, "epochs": 3, "elapsed_ms": 412,
  "clusters": [{ "id": 0, "label": "…", "count": 51, "cx": 0.2, "cy": -0.4,
                 "top_terms": ["lease", "floor"] }],
  "points": [{ "id": "…", "parent_id": "…", "name": "brief.md",
               "display_title": "…", "location": "…", "mime": "text/markdown",
               "size": 2048, "snippet": "…", "x": 0.21, "y": -0.38,
               "cluster": 0, "tags": ["promo"] }] }
```

## Worker mesh

The worker mesh runs extension thumbnails, ad hoc Psychoscript runs and plugin jobs on registered workers. It is separate from the transforms worker, which uses its own job table.

- **Pull workers** (`kind` `native`, `remote`, `browser`; any kind without an `endpoint_url`) register, heartbeat and long-poll `/claim` for work.
- **Push workers** (`kind` `lambda`, `firecracker` or `webhook` with an `endpoint_url`) are registered by an admin (or by a worker, with the limits under **Register** below). When a job is queued the server waits about 150 ms, then, if no pull worker has taken it, POSTs the job envelope to the first online push worker whose capabilities match and records its answer. Redirects are never followed.

A job needs every capability in its `required_caps` (compared case-insensitively). Jobs are offered by `priority` (higher first: interactive thumbnails 90, ad hoc scripts 80, default 50, bulk thumbnail warming 20), then oldest first. Each job has `max_attempts` 3.

### Worker protocol

Routes under `/api/worker/v1` do not use API tokens. The caller must send either:

- `Authorization: Bearer <DRIVE_WORKER_TOKEN>`, compared in constant time (this path is off when the server has no worker token set), or
- the session cookie of an admin who is not disabled. It is checked as every cookie request is: `X-Drive-Request: 1` is required (403 "missing X-Drive-Request header" without it) and central access control is asked (401 when it refuses, 503 when it can't be reached).

Anything else is 401 `{"error": "unauthorized", "message": "valid worker token or admin session required"}`. Note the code is `unauthorized` here, not the `unauthenticated` used by `/api/v1`. Bodies are JSON (at most 1 MiB, unknown fields 422 `invalid`).

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/worker/v1/register` | `{id?, name?, kind?, capabilities, local_mounts?, slots?, platform?, endpoint_url?, auth_header?}` | 200 WorkerNode |
| POST | `/api/worker/v1/heartbeat` | `{worker_id, active_jobs, cpu_pct, mem_mb, capabilities?}` | 200 `{status}`: `online` or `paused` |
| POST | `/api/worker/v1/claim` | `{worker_id, capabilities?, wait_seconds?}` | 200 JobEnvelope, or 204 when there is nothing to do |
| POST | `/api/worker/v1/jobs/{id}/progress` | `{worker_id, lease_token, progress, stage?, display_name?}` | 204 |
| POST | `/api/worker/v1/jobs/{id}/complete` | `{worker_id, lease_token, result?, logs?, run_ms?}` | 204 |
| POST | `/api/worker/v1/jobs/{id}/suspend` | `{worker_id, lease_token, snapshot_b64, logs?}` | 204 |
| POST | `/api/worker/v1/jobs/{id}/fail` | `{worker_id, lease_token, error, logs?}` | 204 |

**Register** inserts or updates the worker by `id`. Defaults: a new UUID for `id`, `name` `worker-<first 8 of id>`, `kind` `native`, `slots` 2. Re-registering keeps a `paused` worker paused; otherwise the status becomes `online`. `auth_header` is the `Authorization` value the server sends to a push worker; it is held in memory only, so it is gone after a restart until the worker registers again (registering without one drops it). An `endpoint_url` must be an `http://` or `https://` URL with a host (422 `invalid` otherwise). One a worker registers here may not be on a loopback, link-local (169.254.0.0/16, the usual cloud metadata address, fe80::/10), unspecified or multicast address, a known metadata address (100.100.100.200, fd00:ec2::254), or one of this server's own addresses (its interfaces, or what its public URL resolves to): a literal such address is 422 `invalid`, and every push re-checks the address actually dialled after DNS, so a name resolving there fails the job. LAN addresses are allowed. An admin who wants such an endpoint registers it through `POST /api/v1/admin/workers/push`; a worker re-registering that id loses the exemption.

**Heartbeat** stores `active_jobs`, `cpu_pct`, `mem_mb` and, when sent, a new `capabilities` list, then answers the worker's status. A paused worker should stop claiming. An unknown `worker_id` is 404 `not_found`.

**Claim** waits up to `wait_seconds` (1 to 25; anything else means 12) for a job the worker can run, then answers 204. It also answers 204 at once for a paused worker, and when the caller goes away. Without `capabilities` the worker's registered list is used. A claim marks the job `running`, adds one to `attempts` and gives a 120-second lease with a new random `lease_token`, answered in the envelope. The `worker_id` need not be registered.

```jsonc
// JobEnvelope
{ "job_id": "…", "kind": "thumbnail", "extension_id": "…", "op": "…",
  "file_name": "plan.usdz", "mime": "model/vnd.usdz+zip", "size": 1048576,
  "input_url": "https://…",     // presigned GET, 15 minutes
  "output_url": "https://…",    // presigned PUT, 15 minutes
  "output_key": "…", "output_mime": "image/webp",
  "script": "…", "params": { "width": 512, "format": "webp" },
  "snapshot_b64": "…",          // only when resuming a suspended job
  "lease_seconds": 120, "lease_token": "…", "callback_base": "https://drive.example.com" }
```

For plugin jobs `output_url` points at `/api/worker/v1/plugin-uploads/{id}?token=…`, `output_mime` is `application/octet-stream` and the lease is at least 600 seconds. That upload route is registered outside this group: the signed, single-use, expiring token in its URL is its only credential (see [Worker plugin uploads](#worker-plugin-uploads)), and it does not use the worker token.

Progress, complete, suspend and fail are accepted only from the lease holder: the job must be `running`, claimed by `worker_id`, with the `lease_token` of that claim. Anything else (another worker, a missing or old token, a job that is finished, cancelled, or was claimed again after its lease ran out) is 404 `not_found` "no running job with that id is leased to this worker", and changes nothing.

**Progress** clamps `progress` to 0–100 and renews the lease for 120 seconds. `stage` and `display_name` update the matching plugin run.

**Complete** marks the job `done` with `progress` 100, stores `result` and `logs`, and adds to the worker's `jobs_completed` and average run time. When `run_ms` is 0 or missing it is measured from the job's start. **Suspend** marks the job `suspended` and stores `snapshot_b64` for a later resume. **Fail** puts the job back in the queue while `attempts` is below `max_attempts`; it is `failed` at once for plugin jobs and for errors containing "unsupported" or "QuickLook produced no thumbnail".

A `running` job whose lease has passed goes back to `queued` (or to `failed` with `error` "worker lease expired" once attempts are used up) the next time a worker claims or an admin reads the overview.

### Admin worker and job control

These routes are in `/api/v1/admin`, so they take a session cookie or bearer token as usual. Each handler checks that the caller's `base_role` is `admin` (403 `forbidden` otherwise). A read-only admin token may read the overview; its POSTs are refused before the handler (403 "this token is read-only").

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/admin/workers` | | 200 `{summary, workers, jobs}` |
| POST | `/api/v1/admin/workers/push` | `{id?, name?, kind?, capabilities, slots?, platform?, endpoint_url, auth_header?}` | 201 WorkerNode |
| POST | `/api/v1/admin/workers/{id}/pause` | | 204 |
| POST | `/api/v1/admin/workers/{id}/resume` | | 204 |
| POST | `/api/v1/admin/jobs/run-script` | `{name?, script, required_caps?}` | 202 `{job_id, status: "queued"}` |
| POST | `/api/v1/admin/jobs/{id}/retry` | | 204 |
| POST | `/api/v1/admin/jobs/{id}/cancel` | | 204 |

```jsonc
// GET /api/v1/admin/workers
{ "summary": { "online_workers": 2, "total_workers": 3, "total_slots": 4,
               "active_jobs": 1, "queued_jobs": 5, "running_jobs": 1,
               "done_jobs": 812, "failed_jobs": 9, "avg_run_ms": 2140 },
  "workers": [{ "id": "…", "name": "m4-studio", "kind": "native",
                "capabilities": ["psychoscript.v1"], "local_mounts": [], "slots": 2,
                "active_jobs": 1, "status": "online", "cpu_pct": 31.5, "mem_mb": 2048,
                "jobs_completed": 800, "jobs_failed": 4, "avg_run_ms": 2100,
                "endpoint_url": "", "platform": "darwin/arm64",
                "started_at": "…", "seen_at": "…" }],
  "jobs": [{ "id": "…", "kind": "thumbnail", "status": "running", "progress": 40,
             "worker_id": "…", "worker_name": "m4-studio", "attempts": 1, "max_attempts": 3, … }] }
```

- **Overview:** up to 100 workers, most recently seen first, and the 60 newest jobs. A pull worker not seen for 45 seconds is shown `offline` with `active_jobs` 0 (unless paused); push workers stay `online` until paused. Job counts in `summary` cover all jobs. Jobs carry `params`, `result`, `error` and `logs`, not the script source or snapshot.
- **Push:** the body is the register body; `kind` defaults to `lambda` and `endpoint_url` is required (422 `invalid`; it must be http or https). An endpoint an admin registers may be on any address, this machine included. Only kinds `lambda`, `firecracker` and `webhook` are ever dispatched to. The push worker must answer the envelope with a 2xx and `{status, result, error, logs, snapshot_b64}`: `status: "error"` fails the job; `status: "suspend"` suspends it; anything else completes it. Any other answer (a redirect included: none is followed), a body that isn't JSON, or a transport error fails the job; the details are on the job (admins only), while a plugin run the job belongs to says only that the push worker could not be reached or answered HTTP `<code>`.
- **Pause and resume** set the worker's status to `paused` or `online`. An unknown id still answers 204.
- **Run script** queues a `script` job (priority 80) for any worker with `psychoscript.v1`, which is always added to `required_caps`. `name` defaults to `adhoc-script`. An empty `script` is 422 `invalid`.
- **Retry** puts any job back in the queue with `attempts` 0, whatever its status. **Cancel** marks a `queued`, `running` or `suspended` job `cancelled`; a worker already running it is not told. Both answer 204 for an unknown id.

### Folder thumbnail warming

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/v1/nodes/{id}/warm-thumbnails` | | 200 `{queued, already_cached, total_media}` |

Any signed-in caller who can list the folder (managed or host-mounted). Read-only tokens are refused. `?limit=` caps the jobs queued: default 400, max 1000 (a larger value falls back to 400). It walks the folder's direct children (not subfolders) and, for each file with an extension thumbnail recipe that the caller can read (generated files are skipped: warming never builds one), queues a 512-pixel WebP thumbnail job at priority 20 unless one is already stored. A job already queued or running for the same thumbnail is reused and counts as queued. `total_media` and `already_cached` count only the files looked at before the limit was reached. An id that is not a UUID or not readable is 404 `not_found`; a file is 422 `invalid` "not a folder".

## Photos timeline and storage

All three need a signed-in caller and see only files the caller can read. The dedupe POST is refused for read-only tokens.

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/photos` | | 200 `{items: Node[], next_cursor: null}` |
| GET | `/api/v1/storage/insights` | | 200 StorageInsights |
| POST | `/api/v1/storage/dedupe` | `{node_ids: ["…"]}` | 200 `{trashed}` |

**Photos** (`?kind=&limit=`) lists current, untrashed files whose MIME type is `image/*` or `video/*`, newest first by modified time (or update time when there is none). `kind` `image`, `images`, `photo` or `photos` keeps images; `video` or `videos` keeps videos; anything else keeps both. `limit` default 240, max 400 (a larger value falls back to 240). Not paged: `next_cursor` is always null. Items carry their tags.

**Storage insights:**

```jsonc
{ "total_bytes": 98765432100, "total_files": 4210, "reclaimable_bytes": 1048576000,
  "categories": [{ "name": "Videos", "bytes": 52428800000, "count": 120 }],
  "largest": [Node],                       // 20 largest files
  "duplicate_groups": [{ "hash": "9f86d081884c7d65",   // first 16 hex of sha256
                         "size": 52428800, "reclaimable_bytes": 104857600,
                         "nodes": [Node] }] }
```

- `categories` are `Videos`, `Images`, `Audio`, `Docs & Code`, `Archives` and `Other`, by MIME type and file extension, in that order; empty ones are left out.
- `duplicate_groups` are up to 50 exact-duplicate sets from the [Duplicates](api.md#duplicates) query. Admins get the whole drive; a folder-scoped token gets its folder; anyone else gets the drive's oldest top-level folder. A set's `reclaimable_bytes` is `size` × (copies − 1), and `reclaimable_bytes` at the top is their sum.

**Dedupe** moves each listed node to the trash as an ordinary trash by the caller, with the same checks as trashing it one at a time. Ids that are not UUIDs, and nodes that cannot be trashed, are skipped without an error; `trashed` is how many went. A body that is not JSON is 422 `invalid`. Unknown fields are ignored here.

## Server backups

Snapshot backups of the server's own database, kept under `<DRIVE_DATA_DIR>/backups` (default `./data/backups`) with their settings in `config.json` there. These are not the peer-to-peer encrypted backups under `/api/v1/backups`.

Admins only: each handler checks `base_role` `admin` (403 `forbidden` otherwise). A read-only admin token may list; its POSTs are refused before the handler.

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/admin/backups` | | 200 `{config, snapshots, dir, supported, unsupported_reason?}` |
| POST | `/api/v1/admin/backups/config` | `{enabled, interval_hours?, retention?, external_dir?}` | 200 `{config}`; 501 `not_configured` enabling where unsupported |
| POST | `/api/v1/admin/backups/run` | | 200 `{snapshot, config, snapshots}`; 501 `not_configured` where unsupported |

```jsonc
// BackupConfig
{ "enabled": false, "interval_hours": 24, "retention": 14,
  "external_dir": "/mnt/nas/drive-backups", "last_run_at": "…", "last_error": "" }
// BackupSnapshot
{ "name": "pock-snapshot-20261129-031500.db.gz", "size": 73400320,
  "created_at": "2026-11-29T03:15:00Z", "path": "/data/backups/pock-snapshot-20261129-031500.db.gz" }
```

- **Supported:** snapshots are a copy of a local SQLite database. On PostgreSQL (and a remote libSQL database) `supported` is false and `unsupported_reason` says so and how to back the database up instead (`pg_dump`, the provider's backups); there **Run** and enabling the schedule answer 501 `not_configured` with that reason as `message`, and the scheduler does nothing. Saving a disabled schedule still works.
- **List:** `snapshots` are the `*.db.gz` files in the backups folder, newest first; `dir` is that folder's path.
- **Config:** `enabled` is always replaced (left out means false). `interval_hours` and `retention` change only when above 0 (defaults 24 and 14). `external_dir` must be an absolute path without `..` (422 `invalid`) and not under `/etc`, `/System`, `/usr`, `/bin`, `/sbin`, `/private/etc` or `/var/root` (403 `forbidden`); empty or left out clears it. `last_run_at` and `last_error` in the body are ignored. Unknown fields are ignored too. The server does not check that the folder exists or is writable.
- **Run** takes a snapshot now: a consistent copy of the database by SQLite `VACUUM INTO` (never a copy of the live file; a failed `VACUUM INTO` fails the run), gzipped to `pock-snapshot-<UTC yyyymmdd-hhmmss.mmm>.db.gz`. A run and a scheduled backup never run at once. It then copies it to `external_dir` when set (copy errors are not reported), deletes the oldest snapshots beyond `retention` and sets `last_run_at`. A failure is stored in `last_error` and answers 500 `internal`.
- **Schedule:** `drive-api` runs the backup scheduler with its other background loops. A minute after start and then every 30 minutes it takes a snapshot when `enabled` and the last run is at least `interval_hours` old. A failed scheduled run is stored in `last_error` (and counts as the last run, so it is retried an interval later).

## Branding

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| PUT | `/api/v1/admin/branding` | `{name?, tagline?, logo_url?, default_theme?}` | 200 WorkspaceBranding |

Admins only, and not through a read-only token (403 `forbidden`; core checks this). The branding is stored in the database and shown to everyone through `GET /api/v1/config` (`brand.name`, `brand.tagline`, `brand.logo_url` and `default_theme`).

```jsonc
// WorkspaceBranding (empty fields are left out)
{ "name": "Studio Drive", "tagline": "Project files", "logo_url": "/brand/logo.svg",
  "default_theme": { "preset": "PaperWarm", "accent": "Amber" },
  "updated_at": "2026-11-29T03:15:00.123Z" }
```

- The PUT replaces `name`, `tagline` and `logo_url`: one left out is cleared. `default_theme` left out keeps the stored theme; `null` clears it.
- `name` at most 80 bytes, `tagline` at most 160 bytes (after trimming), `logo_url` an `http://` or `https://` URL or a path starting with `/`, `default_theme` valid JSON of at most 8192 bytes. Each failure is 422 `invalid`. `updated_at` is set by the server; one sent in the body is ignored.

## System update

The server updates its own binary from GitHub Releases: the latest release for channel `stable`, the release tagged `nightly` for `nightly`. A stable update is offered when the release's semantic version is newer; a nightly one when the release's commit differs from the running commit.

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/system/update` | | 200 UpdateStatus |
| POST | `/api/v1/system/update` | | 200 `{ok, current_version, latest_version, update_available, restarting, phase, wait_for_idle?}` |
| PUT | `/api/v1/system/update/config` | `{auto_update, channel, wait_for_idle, check_interval_minutes, repo?}` | 200 UpdateStatus |

```jsonc
// UpdateStatus
{ "current_version": "1.8.2", "current_commit": "f531ccb",
  "latest_version": "1.9.0", "latest_commit": "…", "update_available": true,
  "release_url": "https://github.com/…/releases/tag/v1.9.0",
  "asset_name": "pock-drive-linux-amd64", "asset_url": "…", "checksum_url": "…",
  "notes": "…",                  // release notes, first 1200 characters
  "checked_at": "…", "auto_update": true, "channel": "stable", "wait_for_idle": true,
  "check_interval_minutes": 15,
  "phase": "idle",               // idle, checking, downloading, staged_waiting_idle, applying, restarting, error
  "staged_version": "…", "busy_count": 0, "busy_reason": "", "last_error": "",
  "platform": "linux/amd64" }
```

- **Check** (GET): an admin (read-only tokens included) gets the last check, the server running one first when none has been made or with `?force=1` (or `true`). Anyone else gets the state the last check left, never a new check, with `last_error`, `busy_count` and `busy_reason` empty; their `?force=1` is 403 `forbidden`. While an update is under way (`phase` `downloading`, `applying` or `restarting`, or a staged binary waiting for idle within an update cycle) a check runs nothing and answers the current state, so it cannot reset the update's phase. A forced check skips the two-minute release cache. A failed check still answers 200, with `phase: "error"` and `last_error`. `busy_count` and `busy_reason` describe current work (requests, background jobs, plugin runs, worker jobs).
- **Apply** (POST): admins only, and not through a read-only token; otherwise 403 with the plain-text body "admin required" (not the JSON error shape). Checks GitHub first (unless an update is under way, as above); a failed check is 500 `internal`. With no update it answers `update_available: false`. Otherwise it queues an update and answers at once with `phase: "downloading"`: the server downloads `pock-drive-<os>-<arch>` (`.exe` on Windows), checks its SHA-256 against a `<asset>.sha256` file when the release has one, and runs `<staged binary> version` as a self-test. When `wait_for_idle` is on it then waits for five quiet seconds in a row (giving up after 30 minutes), swaps the binary and restarts. `?force=1` skips the wait; `restarting` is true only then. A second apply while one is already queued is dropped.
- **Config** (PUT): admins only, not through a read-only token (403 plain text, as above). `channel` other than `nightly` becomes `stable`. `check_interval_minutes` 0 or less means 15 (stable) or 5 (nightly); the result is held to 1–1440. `repo` (`owner/name`) left out means the server's configured update repository. The settings are saved in the database, applied at once, and answered as the current UpdateStatus. A bad body is 422 `invalid`. Automatic checks run only while `auto_update` is true; a manual apply works either way.

## Federation

Federation links this drive to other Pock Drive servers ("peers"). Each server
has an Ed25519 identity (its signed server document); peers are paired with an
invite, can be given folder grants, and can hold each other's encrypted mutual
backups. The terms are those of [Federation and auth](federation-and-auth.md)
and [Mutual backups and P2P](mutual-backups-and-p2p.md).

The federation tables are created only on a SQLite-backed drive. On any other
database the reads below answer their empty shapes (an empty list, or
`enabled: false`), and the writes fail with 500 `internal` because the table
does not exist.

All routes in this section except the server-to-server notify are under
`/api/v1`: the caller is signed in (session cookie, with
`X-Drive-Request: 1` on anything but GET/HEAD, or a bearer token), and a
read-only token is refused for every POST, PATCH and DELETE (403 "this token is
read-only").

### Overview, peers and grants

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/federation` | | 200 `FederationOverview` |
| PATCH | `/api/v1/peers/{server_id}` | `{trust_level, quota_bytes?}` | 200 `{"ok": true}` (admins) |
| DELETE | `/api/v1/peers/{server_id}` | | 200 `{"ok": true}` (admins) |
| DELETE | `/api/v1/peers/grants/{id}` | | 200 `{"ok": true}` (admins) |

> **Permission:** the overview is for any signed-in person, but only an
> admin (`base_role` `admin`) gets the administration parts; see below. The
> other three need `base_role` `admin` (403 `forbidden` "admin required").

**Overview.** For an admin, one answer with this server's signed document,
the sign-in providers, every peer, every folder grant, every mutual backup,
up to 12 unexpired person invites (with their codes and invite URLs) and up
to 12 of the caller's own unexpired P2P sessions. Anyone else gets the same
shape with `grants`, `backups` and `invites` empty, `peers` holding only
the peers that are not revoked and only their `server_id`, `sign_pubkey`,
`display_name`, `endpoint_url` and `trust_level` (the counters are 0),
and `p2p_sessions` their own. Nobody, admins included, sees another
person's P2P sessions: a session's code is what lets someone take the file.

```jsonc
// FederationOverview
{ "server": { "v": 1, "server_id": "…", "sign_pubkey": "…", "display_name": "Studio",
              "endpoint_url": "https://drive.example.com", "auth_providers": ["local", "federation"],
              "issued_at": 1764400000, "sig": "…" },
  "auth": { "providers": ["local", "federation"], "local": true, "oidc": false, "federation": true,
            "mail": { "provider": "none", "configured": false } },
  "peers": [ { "server_id": "…", "sign_pubkey": "…", "display_name": "Partner", "endpoint_url": "https://…",
               "trust_level": "trusted", "quota_bytes": 0, "used_bytes": 0,
               "last_seen_at": 1764400000, "created_at": 1764300000, "grants_count": 1 } ],
  "grants": [ { "id": "…", "peer_server_id": "…", "peer_name": "Partner", "scope_type": "peer_server",
                "mount": "media", "rel_path": "shared", "folder_id": "…", "folder_label": "media/shared",
                "role": "viewer", "quota_bytes": 0, "created_at": 1764300000 } ],
  "backups": [ { "id": "…", "name": "Backup shared", "source_mount": "media", "source_rel": "shared",
                 "source_folder_id": "…", "peer_server_id": "…", "peer_name": "Partner",
                 "target_subdir": "from-shared", "encrypted": true, "status": "idle",
                 "last_run_at": 0, "files_synced": 0, "bytes_synced": 0, "schedule_interval_mins": 0 } ],
  "invites": [ { "code": "…", "role": "member", "invite_url": "https://…/invite/…", "expires_at": 1764500000 } ],
  "p2p_sessions": [ { "id": "…", "code": "AB3XK9Q", "sender_handle": "ada", "sender_server_id": "…",
                      "file_name": "cut.mov", "file_size": 1048576, "ice_candidates": [],
                      "status": "waiting", "created_at": 1764400000, "expires_at": 1764401800 } ] }
```

Times in this section are Unix seconds unless shown otherwise. `folder_id` and
`source_folder_id` are filled only while the host mount they name is loaded.
Peers, grants and backups are newest first. `mail` never carries secrets
(`provider`, `from_address`, `endpoint`, `configured`).

**Update a peer.** `trust_level` must be `trusted`, `restricted` or
`revoked` (422 `invalid` otherwise). `quota_bytes` is written as sent, so
leaving it out sets it to 0, which is no quota for backups the peer stores
here. A revoked peer can no longer sign server-to-server requests to this drive
and is skipped when this drive sends to peers.

**Delete a peer** removes the peer and all its folder grants. Its mutual
backups are left in place. **Delete a grant** removes one folder grant. Both
answer 200 `{"ok": true}` even when nothing matched; neither answers 404.

### Mutual backups

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/v1/backups` | `{source_folder_id, peer_server_id, name?, target_subdir?, encrypted?}` | 201 `MutualBackupJob` (admins) |

> **Permission:** `base_role` `admin` (403 `forbidden` "admin required").

Creates a backup job; it does not run it (running, verifying, restoring and
scheduling are documented with the other backup routes).

- `source_folder_id`: a host-mount folder (a mount's root or a folder in
  it). 422 `invalid` "invalid source_folder_id" when it is not a UUID; 404
  `not_found` "source folder not found" when it is not a host-mount folder.
- `peer_server_id`: stored as sent. It is not checked here; a run refuses a
  peer that is unknown or revoked.
- `name` defaults to `Backup <folder name>` (`Backup <mount name>` for a
  mount root). `target_subdir` has leading and trailing `/` trimmed and
  defaults to `from-<folder name>` (`from-.` for a mount root).
- `encrypted` defaults to `true`.

The answer is the job with `status: "idle"` and nothing synced yet (the
`MutualBackupJob` shape in the overview above).

### Federated inbox

Notices that peered servers have sent to this drive. Today the only `kind`
is `p2p_drop`: someone on a peer has offered a file by P2P code.

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/federation/inbox` | | 200 `{items: FederatedInboxItem[]}`: the newest 25 |
| POST | `/api/v1/federation/inbox/{id}/read` | | 200 `{"ok": true}` |

> **Permission:** any signed-in person, who sees only the items addressed to
> them (`target_handle` equal to their username, or their name when they
> have none, ignoring case) and the items addressed to no one in particular
> (empty `target_handle`; not shown to guests). Marking read works only on
> an item the caller sees (404 `not_found` "inbox item not found" otherwise).

```jsonc
// FederatedInboxItem
{ "id": "…", "kind": "p2p_drop", "from_server_id": "…", "from_server_name": "Partner",
  "from_handle": "ada", "target_handle": "grace",
  "title": "Incoming PQ P2P Drop from ada@Partner", "detail": "cut.mov (1048576 bytes) · Code AB3XK9Q",
  "payload": { "code": "AB3XK9Q", "file_name": "cut.mov", "file_size": 1048576,
               "source_endpoint": "https://partner.example.com" },
  "read_at": 0, "created_at": 1764400000 }
```

`read_at` is 0 until the item is marked read. Marking read sets it to now.

### Server-to-server P2P notify

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/v1/federation/p2p-notify` | `{from_handle, target_handle, code, file_name, file_size, source_endpoint?}` | 201 `FederatedInboxItem` |

> **Permission:** no sign-in; rate limited per client address like the other
> public routes, and to 30 notices a minute per peer (429 `rate_limited`).
> The request must be signed by a peered server that is not revoked
> (`trusted` and `restricted` both pass).
> A peer's drive calls this when one of its people uses notify-peer
> ([below](#notify-a-person-on-a-peered-server)).

The body is read up to 1 MiB and the request must carry four headers:

| Header | Value |
| --- | --- |
| `X-Pock-Peer-ID` | the sending server's `server_id` |
| `X-Pock-Peer-TS` | Unix seconds; must be within 120 s of this server's clock |
| `X-Pock-Peer-Nonce` | a random string, 8 to 128 characters, new for every request |
| `X-Pock-Peer-Sig` | base64url Ed25519 signature, by the peer's `sign_pubkey`, of `pock-s2s-v1\n<METHOD>\n<request URI>\n<hex SHA-256 of body>\n<ts>\n<nonce>` |

The nonce is remembered (per peer, in the database) for as long as the
timestamp would pass, so a replayed request is refused. This holds for every
signed server-to-server route (the backup routes too). The item is stored
with `kind: "p2p_drop"` and the peer's `server_id` and display name;
`source_endpoint` defaults to the peer's `endpoint_url` and must be an
http(s) URL. `code` is required (at most 64 characters); handles are at
most 128 characters and `file_name` 1024. `target_handle` decides who sees
the item (see the inbox above).

| Status | `error` | When |
| --- | --- | --- |
| 401 | `unauthenticated` | "missing peer signature headers" |
| 403 | `forbidden` | "peer request timestamp expired", "unknown peer server", "peer server revoked", "invalid peer pubkey", "invalid peer signature", "peer request signature verification failed", "invalid peer nonce", "peer request replayed" |
| 422 | `invalid` | "read body failed", "invalid json", "notice field out of range", "source_endpoint must be an http(s) URL" |
| 429 | `rate_limited` | too many requests from this address, or more than 30 notices a minute from this peer |

## Peer-to-peer transfer

Direct file drops between browsers and desktops. The file bytes never pass
through the drive except on the relay routes, and then only as an opaque
encrypted stream. Creating a session is documented with the session routes elsewhere; this
section covers the rest.

### Sessions and signalling

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/p2p/sessions/{id}` | | 200 `P2PSession` |
| POST | `/api/v1/p2p/sessions/{id}/signal` | `{answer_sdp?, kem_ciphertext?, ice_candidate?, status?, receiver_cert?, claim_token?}` | 200 `P2PSession` as updated |
| GET | `/api/v1/p2p/join/{code}` | | 200 `P2PSession` |
| POST | `/api/v1/p2p/join/{code}/signal` | as the session signal | 200 `P2PSession` as updated |

> **Permission:** the two session routes need a sign-in (signalling is a
> write, so not a read-only token) and answer only the session's parties:
> its sender, and the receiver who claimed it while signed in (404
> `not_found` for anyone else). The two join routes are anonymous and rate
> limited per client address: the code is the credential, so anyone holding
> it may read the session and claim it once.

A session is made by its sender (`POST /api/v1/p2p/sessions`) and lives
10 minutes. Its `code` is 10 characters from `A-Z` and `2-9` without
`I` and `O` (50 random bits), matched ignoring case. `{id}` is the
session id or its code; `{code}` is the code only. 404 `not_found` "P2P
session not found" when nothing unexpired matches.

```jsonc
// P2PSession
{ "id": "…", "code": "K7QM2XWD9P", "sender_handle": "ada", "sender_server_id": "…",
  "sender_cert": { …DeviceCertificate }, "receiver_handle": "grace", "receiver_cert": { …DeviceCertificate },
  "file_name": "cut.mov", "file_size": 1048576, "kem_ciphertext": "…",
  "offer_sdp": "v=0…", "answer_sdp": "v=0…", "ice_candidates": ["candidate:…"],
  "status": "waiting" | "answered" | "connected" | "completed" | "failed" | "cancelled",
  "created_at": 1764400000, "expires_at": 1764400600,
  "claim_token": "…" }   // only in the answer to the claiming signal

// DeviceCertificate
{ "v": 1, "iss": "<server_id>", "user_sub": "…", "handle": "ada", "device_id": "…",
  "device_sign_pubkey": "…", "device_kem_pubkey": "…", "iat": 1764400000, "exp": 1764486400, "sig": "…" }
```

`sender_cert`, `receiver_handle`, `receiver_cert`, `kem_ciphertext`,
`offer_sdp`, `answer_sdp` and `claim_token` are left out when empty.
Bodies are capped at 256 KiB; an SDP at 64 KiB, `kem_ciphertext` at 8 KiB,
an ICE candidate at 4 KiB and a session at 64 candidates (422 `invalid`).

**Signal.** Who may send what:

- **Claim.** While nobody has claimed the session, a signal with
  `answer_sdp` claims it: it stores the answer, `kem_ciphertext` and
  `receiver_cert` (as sent; the certificate's signature is not verified
  here), sets `status` to `answered`, and, when signed in, records the
  caller as the receiver (`receiver_handle` is their username, or name).
  The answer carries a `claim_token`, shown only this once. A signal
  without `answer_sdp` before the claim is 422 `invalid` (except from the
  sender). The sender's own account may claim too (sending to another of
  their devices).
- **After the claim** only the sender and the claimant may signal: the
  claimant by the account that claimed, or with `claim_token` in the body.
  Anyone else gets 409 `name_conflict` "this P2P session has already been
  joined"; a second `answer_sdp`, `kem_ciphertext` or `receiver_cert`
  is 409 too.
- `ice_candidate` is appended to `ice_candidates`; `status` is applied
  last and must be `answered`, `connected`, `completed`, `failed` or
  `cancelled` (422 `invalid` otherwise).

422 `invalid` "invalid json" for a malformed body.

### Notify a person on a peered server

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/v1/p2p/notify-peer` | `{peer_server_id, target_handle, code, file_name, file_size}` | 200 `{"ok": true}` |

> **Permission:** any signed-in person (not a read-only token).

Tells a peered server that the caller has a P2P drop waiting: this drive sends
a signed request to the peer's server-to-server notify route
([above](#server-to-server-p2p-notify)) at its `endpoint_url`, with
`from_handle` set to the caller's username (or name), `code` trimmed and
upper-cased, and `source_endpoint` set to this drive's `DRIVE_PUBLIC_URL`
(`http://127.0.0.1:11446` when that is unset). The code must be one of the
caller's own unexpired sessions (404 `not_found` "P2P session not found"
otherwise), since the notice hands it to someone on the peer.

| Status | `error` | When |
| --- | --- | --- |
| 404 | `not_found` | "P2P session not found", "peered server not found or revoked" |
| 422 | `invalid` | "invalid json" |
| 500 | `internal` | the peer could not be reached, or answered other than 2xx |

### Nearby devices

Nearby is an in-memory directory of devices that have the drive open. It lives
in the API process: it is not shared between API replicas and is lost on a
restart. A device stays listed for 18 s after its last heartbeat; an offer
lasts 5 minutes.

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/v1/p2p/nearby/heartbeat` | `{device_id, kind?, name?, os?, browser?, kem_pub_b64?}` | 200 `{self_id, peers: NearbyPeer[], offers: NearbyOffer[]}` |
| POST | `/api/v1/p2p/nearby/offer` | `{to_device_id, code?, session_id?, mode?, from_device_id?, from_name?, kem_ct_b64?, file_name?, file_size?}` | 200 `NearbyOffer` |
| POST | `/api/v1/p2p/nearby/dismiss` | `{offer_id, device_id?}` | 200 `{"ok": true}` |

> **Permission:** any signed-in person (not a read-only token). "Same
> network" below means the same client address (the first
> `X-Forwarded-For` entry, or the connection's address).

**Heartbeat** registers or refreshes the caller's device and lists the others
it may see. Bodies are capped at 24 KiB.

- `device_id` is required, at most 96 characters (422 `invalid`
  otherwise). A listed `device_id` belongs to the person who registered it:
  their heartbeat refreshes it, anyone else's is 409 `name_conflict` "this
  device id is registered by someone else". One person may list at most 16
  devices at once (429 `rate_limited`).
- `kind` is `desktop` or else `web`. `name` defaults to `Device` and is
  cut to 80 characters; `os` and `browser` to 32. A `kem_pub_b64` over
  4096 characters is dropped.
- `peers`: every other listed device on the same network, plus every device
  of the same person. A same-person device also counts as `same_wifi` when
  either side has a private or loopback address. Sorted same-Wi-Fi first, then
  desktops, then by name.
- `offers`: the live offers addressed to `device_id` and to the caller (an
  offer is bound to the person whose device it was made for), newest first.

```jsonc
// NearbyPeer
{ "device_id": "…", "kind": "desktop", "name": "Ada's Mac", "os": "macOS", "browser": "",
  "kem_pub_b64": "…", "user_id": "…", "user_name": "Ada Lovelace", "same_wifi": true }

// NearbyOffer
{ "offer_id": "9f2c…", "mode": "webrtc" | "relay", "from_device_id": "…", "from_name": "Ada's Mac",
  "to_device_id": "…", "code": "AB3XK9Q", "session_id": "", "kem_ct_b64": "…",
  "file_name": "cut.mov", "file_size": 1048576, "created_at": "2026-11-29T01:02:03Z" }
```

**Offer** leaves an offer for a listed device. `to_device_id` and one of
`code` or `session_id` are required (422 `invalid`). `mode` is `relay`
or else `webrtc`; `from_name` defaults to `Nearby Device` (cut to 80
characters) and `file_name` to `file` (cut to 255). `code` and
`session_id` are at most 128 characters, `from_device_id` 96 and
`kem_ct_b64` 8192 (422 `invalid`). 404 `not_found` when the target is not
listed; 403 `forbidden` when it belongs to someone else on another network,
or when `from_device_id` is a listed device of someone else. One person may
have at most 32 live offers (429 `rate_limited`). A `relay` offer whose
`session_id` is one of the caller's relay ids lets the target's owner
download that relay. The answer is the stored offer, with a new `offer_id`.

**Dismiss** deletes an offer, if the caller made it or it was made for them.
With `device_id` it deletes only an offer addressed to that device. It
answers 200 whether or not anything was deleted.

### Relay

For a transfer that can't go browser to browser (for example desktop to
browser), the sender uploads the already-encrypted stream and the receiver
downloads it once.

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| PUT | `/api/v1/p2p/relay/{id}` | raw bytes, at most 512 MiB | 200 `{id, bytes}` |
| GET | `/api/v1/p2p/relay/{id}` | | 200 `application/octet-stream`, the bytes as uploaded |

> **Permission:** any signed-in person (uploading is not open to a read-only
> token). Downloading needs the uploader's own account, or the account of
> someone the uploader sent a `relay` nearby offer for this id (403
> `forbidden` otherwise).

- `{id}` is chosen by the sender: 6 to 64 characters of `A-Z a-z 0-9 - _`
  (422 `invalid` otherwise). An `id` belongs to whoever uploaded to it
  first: they may upload to it again (replacing it), anyone else gets 409
  `name_conflict` "this relay id is in use" (also while an upload to it is
  running).
- One person holds at most 8 relay blobs and 1 GiB at once, and the process
  8 GiB; an upload that would go over, or over 512 MiB, is 413
  `quota_exceeded`.
- The blob is kept in the server's temporary directory and removed when it is
  downloaded, or when a nearby or relay request finds it older than
  10 minutes. Like the nearby directory, relays are per API process.
- The download is single-use: 404 `not_found` once taken, or for an unknown
  or expired `id`. It sends `Cache-Control: no-store` and
  `X-Content-Type-Options: nosniff`.
- An upload over the limit is refused as above, and nothing is kept.

### Public WebSocket relay

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/public/p2p/ws/{room}` | WebSocket upgrade; query `role` (`sender` or `receiver`) | 101, then frames |

> **Permission:** anonymous: the CLI's drops (`pockd send` / `pockd receive
> --relay <this drive>`) need no account, and both ends derive the room from
> the drop code they share. Rate limited per client address like the other
> public routes. A request with an `Origin` header must come from this
> drive's own host or an origin it trusts with credentials (403 otherwise);
> the CLI sends none.

A blind relay for CLI drops: whatever one peer in a room sends (text or
binary, at most 1 MiB a message) is forwarded unchanged to the other.
Nothing is stored. Refusals are plain text, before the upgrade:

- `{room}`: 8 to 128 characters of `A-Z a-z 0-9 - _`; otherwise 400
  `invalid room`. `role` other than `sender` or `receiver` is 400.
- A room is opened by its sender: a receiver for a room with no sender gets
  404. A room holds one sender and one receiver; another of either is 409.
- One client address holds at most 8 relay connections (429); the process
  holds at most 512 rooms and 1024 connections (503).
- When the second peer joins, the first receives the text frame
  `{"type":"peer_joined"}`. There is no notice when a peer leaves; the room is
  removed when its last connection closes.
- The server pings every 30 s; a connection that sends nothing (not even a
  pong) for 2 minutes is closed. A peer left alone in a room for 30 minutes,
  every connection of a room older than 6 hours, and a room that has carried
  16 GiB are closed.
- A message over 1 MiB closes the connection that sent it.

## Vault folders

A vault folder is one whose files the clients encrypt before upload
(`POCKVLT\x01`: Argon2id key derivation, XChaCha20-Poly1305). The drive only
stores the folder's key-derivation salt and a verification token; it never
sees the passphrase or the key. The records are in the migrations on both
PostgreSQL and SQLite/libSQL drives, and go with the folder when it is purged.

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/vaults` | | 200 `{items: VaultFolder[]}`, the vaults the caller can open, newest first, not paged |
| GET | `/api/v1/nodes/{id}/vault` | | 200 `VaultFolder`. Needs read access to the folder |
| POST | `/api/v1/nodes/{id}/vault` | `{salt_b64, verify_token_b64}` | 201 `VaultFolder`. Needs manage access to the folder |
| DELETE | `/api/v1/nodes/{id}/vault` | | 204. Needs manage access to the folder |

> **Permission:** the caller's access to the folder decides, as for any other
> folder route: someone who can't open it gets 404 `not_found` from all four
> (and doesn't see it listed); someone who can open it but not manage it
> (a viewer or contributor) gets 403 `forbidden` from POST and DELETE.
> POST and DELETE are refused to read-only tokens.

```jsonc
// VaultFolder
{ "enabled": true, "folder_id": "…", "salt_b64": "…", "verify_token_b64": "…",
  "kdf": "argon2id", "cipher": "xchacha20poly1305", "created_by": "<user id>", "created_at": 1764400000 }
```

- **Get** answers `{"enabled": false, "folder_id": "<id>"}` (with
  `salt_b64`, `verify_token_b64`, `kdf` and `cipher` empty, and no
  `created_by` or `created_at`) for a folder that is not a vault. An `{id}`
  that isn't a UUID, or no such folder, is 404; a file is 422 `invalid`
  ("only a folder can be a vault").
- **Enable** needs `salt_b64` and `verify_token_b64` (422 `invalid`
  "folder_id, salt_b64, and verify_token_b64 are required"). On a folder that
  is already a vault it replaces the salt and token and keeps the stored
  `created_by` and `created_at`; the answer is the stored record.
- **Delete** answers 204 whether or not the folder was a vault. It removes the
  vault record only; files already encrypted stay encrypted.

## Local accounts and passwords

Passwords are Argon2id hashes on the drive's own account record (see
[Federation and auth](federation-and-auth.md)). A password must be 8 to 1024
characters; anything else is 422 `invalid` with the reason. The routes below sit
in the `/api/v1` group: signed in by session cookie (with `X-Drive-Request: 1`)
or a bearer token that is not read-only (403 `forbidden`, "this token is
read-only", otherwise). The admin routes have no admin middleware; each
handler or core function checks `base_role == "admin"` itself, as noted per row.

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/v1/me/password` | `{current_password, new_password}` (unknown fields are 422) | 204. Changes the caller's own password. `current_password` is checked only when the account already has a password; an account without one (for example a person who signs in through OIDC) sets one without it |
| POST | `/api/v1/admin/users/{id}/password` | `{password}` (unknown fields are 422) | 204. Admins only (handler checks). Sets the account's password without the old one |
| POST | `/api/v1/admin/users/{id}/disabled` | `{disabled: bool}` | 200 `{ok: true, disabled}`. Admins only, not with a read-only token (core checks). `true` sets `disabled_at` and ends the account's sessions, `false` clears it |
| DELETE | `/api/v1/admin/users/{id}` | | 204. Admins only, not with a read-only token (core checks). Deletes the account with its API tokens, sessions and passkeys, in one transaction |

Behaviour worth knowing:

- **Password sign-in** (`POST /auth/login`, local and dev auth modes) is
  throttled per account and per client address: after 10 failed attempts for
  one account (or one name with no account behind it) within 15 minutes, and
  50 from one address, every attempt is 429 `rate_limited` (with
  `Retry-After`) until the window ends, the right password included. An
  unknown name and a wrong password answer alike. With `issue_token: true`
  the answer adds `token` and `token_expires_at`: a bearer token of kind
  `session` (full access, like the cookie) that expires with the session
  lifetime (30 days, as for the cookie). A disabled
  account gets 403 `forbidden` once its password is right.
- **Own password:** the account is the caller's own (by id); a service
  account gets 404 `not_found`. Only a full sign-in may change it: a session
  cookie, or a sign-in token that is not read-only or limited to a folder; a
  personal API token or the drive app's token gets 403 `forbidden`. Wrong
  current passwords count towards the same throttle as sign-in. Sessions and
  tokens stay valid after a change.
- **Admin set password:** works on any account id, an admin's or a service
  account's included. Existing sessions and tokens are not ended. An id that
  isn't a UUID, or no such account, is 404 `not_found`.
- **Disable / enable:** disabling deletes the account's browser sessions; its
  tokens are refused (401 `unauthenticated`) while it stays disabled and work
  again once it is enabled. Every way in refuses a disabled account: password
  and passkey sign-in (403), single sign-on, the dev login, the drive app's
  device link and the desktop hand-off. The central grant is not touched
  (compare `/api/v1/admin/users/{id}/revoke` in [People, groups and audit](api.md#people-groups-and-audit-admins)).
  A body without `disabled` enables the account. An unknown id is 404
  `not_found`. The change is in the audit log (`user.updated`).
- **Delete:** a hard delete, all or nothing. An account that files, links,
  the audit log or other records still refer to can't be deleted: 409
  `name_conflict`, and nothing is removed (disable it or revoke its access
  instead). An unknown id is 404. The delete is in the audit log
  (`user.removed`, reason "account deleted").

| Error | Status | When |
| --- | --- | --- |
| `unauthenticated` | 401 | `/me/password`: "current password is incorrect" |
| `forbidden` | 403 | The caller is not an admin (admin routes); a read-only token; a cookie request without `X-Drive-Request`; `/me/password` with a token that is not a full sign-in |
| `not_found` | 404 | `/me/password` for a non-person; `…/password`, `…/disabled` and `DELETE` with an unknown id; `…/password` with a malformed id |
| `name_conflict` | 409 | `DELETE`: the account still has records on the drive |
| `invalid` | 422 | A password under 8 or over 1024 characters; bad JSON; `…/disabled` and `DELETE`: a malformed id ("invalid user id") or the caller's own id ("cannot disable / delete your own admin account") |
| `rate_limited` | 429 | `/auth/login` and `/me/password` past the failed-attempt limit |

## Passkeys

WebAuthn passkeys (Touch ID, security keys) as a second way to sign in, on
PostgreSQL and SQLite/libSQL drives alike. The relying-party id is the host
of the drive's configured public URL (`DRIVE_PUBLIC_URL`), never the
request's `Host`; a ceremony must run on the drive's public origin, or on
the configured web front end's (`DRIVE_WEB_URL`) when that is the
relying-party id or one of its subdomains. Challenges are single-use and live
5 minutes. Timestamps in a Passkey are Unix seconds, not RFC 3339.

Management routes (`/api/v1` group; read-only tokens may list only):

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/v1/auth/passkeys` | | `{items: Passkey[]}`, the caller's own, newest first (not paged) |
| POST | `/api/v1/auth/passkeys/register/begin` | none | 200: creation options `{challenge, rp: {id, name}, user: {id, name, displayName}, pubKeyCredParams, timeout, attestation: "none", authenticatorSelection}` for the caller |
| POST | `/api/v1/auth/passkeys/register/finish` | `{label?, cred_id_b64?, client_data_b64, attestation_object_b64}` | 201 Passkey |
| DELETE | `/api/v1/auth/passkeys/{id}` | | 204. Deletes only a passkey of the caller's; any other id also answers 204 and changes nothing |

Registering needs a full sign-in: a session cookie, or a sign-in token that is
not read-only or limited to a folder. A personal API token or the drive app's
token gets 403 `forbidden`.

Sign-in routes (no account; rate-limited per IP):

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/v1/auth/passkeys/login/begin` | none (ignored) | 200 `{challenge, rpId, timeout, userVerification: "preferred"}`; no `allowCredentials`, so the authenticator offers a discoverable credential |
| POST | `/api/v1/auth/passkeys/login/finish` | `{cred_id_b64, client_data_b64, auth_data_b64, signature_b64}` | 200 `{user: User, token, token_expires_at, server}` and the `drive_session` cookie |

```jsonc
// Passkey
{ "id": "…", "label": "Mac Touch ID / Desktop Passkey", "cred_id_b64": "…",
  "pubkey_alg": -7, "sign_count": 4, "created_at": 1764400000, "last_used_at": 1764403600 }
```

All binary fields are base64url without padding. `register/begin` offers
ES256 (-7) and Ed25519 (-8); `label` defaults to "Passkey (<month day>)".

**Registration** (`client_data_b64` is the credential's
`response.clientDataJSON`, `attestation_object_b64` its
`response.attestationObject`) checks: client data of type `webauthn.create`,
not cross-origin, from an allowed origin, carrying an unexpired registration
challenge issued to the caller (consumed on lookup, whatever happens next);
then in the attestation's authenticator data the `rpIdHash`, the
user-present flag and an attested credential. The credential id and public
key (ES256 on P-256, or Ed25519) are read from there; `cred_id_b64`, when
sent, must match. The attestation statement is not verified ("none"
attestation): the drive trusts the key the authenticator reports, not who
made it. The older `pubkey_alg` and `pubkey_spki_b64` fields are ignored.

**Sign-in** checks, in order: client data of type `webauthn.get`, not
cross-origin, from an allowed origin, carrying an unexpired sign-in challenge
(consumed on lookup, whatever happens next); the `rpIdHash` and user-present
flag in `auth_data_b64`; a registered `cred_id_b64`; the signature over
`authenticatorData || SHA-256(clientDataJSON)` with the stored key; and the
signature counter, which must go up unless the authenticator keeps none
(zero both times). Then the account: a disabled one is 403 `forbidden` ("this
account has been disabled").

On success the drive does what a password sign-in does: a session (the
cookie) and a bearer token for clients that can't use the cookie, both with
the session lifetime. The token is named "Passkey sign-in", kind `session`,
full access, and expires at `token_expires_at`. `server` is the drive's
signed server document (or null).

| Error | Status | When |
| --- | --- | --- |
| `unauthenticated` | 401 | Sign-in: unknown or expired challenge, unregistered credential or invalid signature ("passkey sign-in failed"), counter not higher |
| `forbidden` | 403 | A ceremony from another origin or embedded cross-origin; another site's `rpIdHash`; no user presence; register: unknown or expired challenge, one issued to someone else, or a token that is not a full sign-in; sign-in: a disabled account |
| `name_conflict` | 409 | Register: the credential is already registered |
| `invalid` | 422 | Bad JSON or base64url; wrong client-data type; malformed authenticator data or attestation object; no attestation object; a key that is not ES256 or Ed25519; `cred_id_b64` not the attested one |
| `rate_limited` | 429 | Sign-in routes |

## Desktop mount token

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| POST | `/api/v1/mount/token` | `{label?}` | 201 `{token, dav_url, sftp_port, expires_at}` |

The bearer token the desktop app mounts `/dav` with. It needs the mount
capability (403 `forbidden` otherwise) and is never more than the
credential that asks for it: from a session cookie it is a full-access token
of kind `session` that expires after the session lifetime; from a token it
keeps that token's read-only flag, folder limit and kind (`api` and `mount`
tokens mint the same kind), and expires no later than it.

## Desktop sign-in hand-off

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/auth/desktop-handoff` | query `callback` or `popup_origin`, `action?`; fragment `#token=` | 200 HTML page (`Cache-Control: no-store`, `frame-ancestors 'none'`) |

No account and no rate limit. The page is how Pock Drive.app (or the hosted
web client) gets a bearer token for this drive: it runs the sign-in in the
browser and hands the result back.

Query parameters:

- `popup_origin`: when set, it must be a trusted origin (the drive's
  `PublicURL`; the configured `WebURL`, its subdomains and every subdomain of
  its last two labels; `https://drive.pock.sh` and `https://pock.sh`; entries in
  `DRIVE_CORS_ORIGINS`, where `*` trusts any; any `localhost`, `127.0.0.1` or `::1`
  origin), else 403 "Untrusted popup_origin". `callback` is then ignored.
- `callback`: otherwise required, and must be `http://127.0.0.1:<port>` or
  `http://localhost:<port>` with an explicit port from 1024 to 65535 and no user
  info (any path and query), else 400. It can't point off the machine.
- `action`: `passkey_register`, or anything else (default `passkey_login`) for
  sign-in.
- `token` (in the URL fragment, `#token=…`): for `passkey_register`, the
  bearer token the page uses to call `/api/v1/auth/passkeys/register/begin`
  and `…/register/finish`. The fragment never reaches the server; the page
  removes it from the address bar. Older clients pass it as a `token` query
  parameter, which still works.

The page starts the passkey ceremony by itself after about 350 ms
(sign-in through `/api/v1/auth/passkeys/login/begin` and `…/login/finish`), and
also offers a username and password form that posts to `/auth/login` with
`issue_token: true` (local and dev auth modes only). On success it hands back:

- with `popup_origin`: `window.opener.postMessage({type: "pock-passkey-handoff", ok: "1", action, token, user}, popup_origin)`
  and closes itself;
- with `callback`: navigates to `callback` with the query parameters `ok=1`,
  `action` (`passkey_login` or `password_login`), `token` and `user` (username or
  email).

Either way the token is a sign-in token that expires with the session
lifetime (see [Local accounts and passwords](#local-accounts-and-passwords)).
After a registration it hands back `ok`, `action=passkey_register` and the
new passkey's `id` instead of a token.

## Public link search

| Method | Path | Body | Response |
| --- | --- | --- | --- |
| GET | `/api/public/links/{token}/search` | query `q`, `mode?` (`exact`, `semantic`, `hybrid`) | `{items: PublicNode[]}` (not paged) |

No account; rate-limited per IP. The share token (or slug) is the credential.
A password link needs its unlock cookie, or a signed-in member who can open
the item. Searching does not count as a use of the link and is not recorded in
its activity.

- An empty `q`, or a link to a file rather than a folder, answers `{items: []}`.
- Drive folders: a case-insensitive substring match on names (`%` and `_` are
  dropped from `q`) anywhere below the shared folder, not the folder itself.
  Trashed items and restricted folders (and everything under them) are left
  out, as are files with no stored version. Folders come first, then by name;
  at most 120. `mode` is ignored.
- Links onto a host folder: full-text and semantic search scoped to that
  folder, at most 60, with `mode` passed through (any other value means the
  default). These results may also carry `display_title`, `snippet`, `match`,
  `rel_path` and `sibling_count`.

PublicNode: `{id, name, kind, size, mime, updated_at, thumbnail, version?}`,
as in the share-link listing.

| Error | Status | When |
| --- | --- | --- |
| `link_password_required` | 401 | A password link that isn't unlocked |
| `forbidden` | 403 | An upload link |
| `not_found` | 404 | Unknown or revoked token; the creator is disabled or can no longer share the item |
| `link_expired` | 410 | Expired, or its use limit is reached |
| `rate_limited` | 429 | Too many requests from this address |
