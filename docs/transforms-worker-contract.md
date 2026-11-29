# Transforms: API ↔ worker contract

The Go API plans a run and the Python worker executes it.

## Job

The API inserts the run and one job in the same transaction. Every transform job
has payload `{"run_id":"<uuid>"}` and `max_attempts=3`. A graph takes the
class of its slowest operation (dedicated > job > inline). Choose the queue
kind from the steps in the plan being dispatched. A listing probe dispatches
only its inline subplan.

| Run class | jobs.kind | Worker pool | Notification channel and payload |
| --- | --- | --- | --- |
| inline | `transform.inline` | reserved inline slots | `drive_transform`, run UUID |
| job | `transform.job` | transform slots, `DRIVE_WORKER_TRANSFORM_CONCURRENCY` (default 2) | `drive_transform`, run UUID |
| dedicated | `transform.dedicated.<provider id>` | transform slots on pods configured with that exact id in comma-separated `DRIVE_WORKER_PROVIDERS` | `drive_transform`, run UUID |

Set `DRIVE_WORKER_DEDICATED_PROVIDERS=<id,…>` identically on every worker.
Every non-inline operation of a listed provider advertises class `dedicated`.
At graph save the API rejects graphs containing steps from more than one
dedicated provider. Identify a dedicated provider by a dedicated operation in
its registered manifest and count distinct provider ids across the graph.
Multiple steps from the same dedicated provider are valid. A dedicated plan
uses that provider id. Inline operations retain their class, including listing
probes.

With an empty `DRIVE_WORKER_PROVIDERS`, an ordinary worker serves inline and
job kinds and listens on `drive_jobs` for content jobs. With a nonempty
allow-list it serves and reaps only `transform.dedicated.<id>` for successfully
registered providers in both lists. It can execute inline or job steps of its
other enabled providers as part of that plan. Deploy each dedicated pod with
all providers its plans require.

At startup and every 30 seconds each worker upserts one `transform_workers`
row. Its text primary key `id` identifies the worker (configure a unique
`DRIVE_WORKER_ID` per live process), `kinds text[]` lists its transform queue
kinds, and `providers jsonb` maps enabled provider ids to digests. The heartbeat's
`eager_slots jsonb` maps each kind to its eager-capable concurrency. Use all
inline slots and subtract the reserved foreground slot in each other pool.
Workers without this advertisement count as one slot per served kind. Both
timestamps are timestamptz. `started_at` identifies this worker incarnation,
and `seen_at` is the database heartbeat time. Clean shutdown removes that row.

A kind is served exactly when a worker lists it in `kinds` with
`seen_at >= now() - interval '2 minutes'`. On a cache miss that needs an
unserved kind, return HTTP 503 immediately with
`{"error":"query_timeout","message":"No worker is online for this build. Check the workers assigned to this transform."}` and enqueue
nothing, regardless of wait policy. Cached reads still serve.

The API cancels a queued inline run after 10 minutes from `coalesce(promoted_at, queued_at)`.
For job and dedicated queues cancel only after 10 continuous minutes unserved
while queued, or 24 hours queued even if served. Use
`greatest(promoted_at, handed_off_at, queued_at)` as the start of the job-class wait.
Persist the first observed unserved time for each queued job across housekeeping
passes and API restarts. Clear the observation when service returns or a claim
ends that queued wait. Before cancellation, lock the job and run and recheck
the kind, both states and service availability. Delete the queued job and mark
the run `cancelled` with `finished_at=now()` in one transaction. Leave failure
back-off untouched and notify `drive_transform_done` with the run UUID.

For an eager build add `"priority":"eager"` **inside jobs.payload**. Reads,
probes and explicit builds omit priority (or use `"priority":"read"`).
Within each pool, eligible foreground jobs precede eager jobs, then lowest
job id wins. Slot zero of the job/dedicated transform pool exclusively claims
foreground work, including when configured with a single slot. The remaining
slots can claim either priority. Match a job to its run by `payload->>'run_id'`.
A foreground read joining queued eager work can promote it by removing
`priority` on that job and notifying `drive_transform`. Set `started_by` to the
reader and `promoted_at` to the database time under the actor admission lock.
The same live-run cap applies to promotions and starts.
Hand-off and lease recovery preserve the payload and priority. Cancellation
and stale-queue cleanup must cover all three kinds.

## Run row (`transform_runs`)

The API inserts the row `queued` with `plan` set. `plan` is JSON:

```json
{
  "key": "<result key>",
  "steps": [
    {
      "id": "<step id, unique in the plan>",
      "node_id": "<graph node id>",
      "op": "magick.resize",
      "provider_id": "magick",
      "digest": "<provider digest the key was derived with>",
      "key": "<step key>",
      "settings": { "max_px": 512, "format": "jpg", "quality": 85 },
      "element": "source/maps/base.png",
      "inputs": [
        { "port": "in", "name": "base.png", "version_id": "<uuid>", "rel": "source/maps/base.png" },
        { "port": "in", "name": "out", "step_key": "<upstream step key>", "output": "out" }
      ]
    }
  ],
  "outputs": [ { "path": "base.jpg", "step_key": "<step key>", "output": "out", "open": false } ]
}
```

Steps are in an order the worker can run top to bottom. An input has either
`version_id` + `rel` (a source file: read `versions.object_key` for it) or
`step_key` + `output` (an upstream result: look up `transform_results`).
`settings` are fully resolved (defaults applied).

## What the worker does

1. `UPDATE transform_runs SET state='running', started_at=coalesce(started_at,now()), worker=…` (only from `queued`).
2. For each step, in order:
   - If `transform_results` has `key`, mark the step run `done` (cached) and go on.
   - If the worker does not have the step's provider, fail the step and the run
     with error exactly `provider unavailable`; if its digest differs from the
     step's `digest`, with error exactly `provider digest changed`. In both
     cases write NO `transform_failures` row: nothing is wrong with the inputs.
     The API re-plans on the next read (and treats a provider whose
     `transform_providers.seen_at` is older than 5 minutes as unavailable).
   - Insert/Update `transform_step_runs` (`running`, `started_at`), then
     `pg_notify('drive_transform_progress', '<run_id>')`.
   - Stage inputs in a fresh temp directory: a source file at its `rel` path,
     an upstream output at `_in/<port>/<name>`. Run the operation with the
     manifest's time limit; kill the process group on timeout.
   - Before locking the job and run for publication, hash each file and upload to
     `transforms/objects/<aa>/<bb>/<sha256>` unless `transform_objects` already
     has it. Record uploaded hashes for housekeeping even if the run is cancelled,
     superseded or interrupted before publication. Serialize reuse/uploads with
     per-hash deletion. Then lock the job and run, recheck ownership, and publish
     the result and step completion together in a short database transaction.
   - Insert `transform_results(key, provider_id, digest, outputs)` where
     `outputs` is `[{"name","sha256","size","mime"}]` (`ON CONFLICT DO NOTHING`).
     A single-file output uses its port name (for example, `out`). A set has
     one entry per file named `<port>/<relative name>` (for example,
     `pages/chapter1/page1.png`). Upstream inputs and planned output files
     select entries by these same names. A probe publishes a single-file
     port whose content is a JSON array of relative names, such as
     `["chapter1/page1.png"]`.
   - Mark the step run `done` with `finished_at`, `bytes_in`, `bytes_out`.
3. On any failure: step run `failed` with `error` (last 2,000 characters of
   stderr or the exception), run `failed` with the same `error`, unprefixed
   (the failing step is in `transform_step_runs` and `transform_failures.step_id`), and upsert
   `transform_failures(key = the FAILED STEP's key, step_id, error, failed_at,
   retry_after)`; `retry_after` doubles from 1 minute to 1 hour per consecutive failure,
   or is 30 days when the provider raised `PermanentFailure` (a failure the
   inputs decide, such as rosetta's `material.package`).
4. On success: run `done`, `finished_at`.
5. On terminal state, deliver at commit: `pg_notify('drive_transform_done', '<run_id>')`.

### Hand-off and lease recovery

A provider manifest may set top-level `inline_budget_seconds` (positive integer,
1 through 120 inclusive, default 20). When building the manifest the worker
rejects the entire provider and logs its id and invalid field for any other
value, including JSON booleans and fractional numbers. Use the smallest
budget among providers in the plan. The inline attempt measures elapsed wall
time from claim processing, including staging and publishing. Check between completed steps only. If more steps remain and the
budget is reached, commit one ownership-checked transaction:

- Keep both ids, the plan, first start time, cached outputs and step history.
- Set `transform_runs.class='job', state='queued', worker=NULL, handed_off_at=now()`. Preserve the original
  `queued_at`. The inline stale-queue rule ends at hand-off.
- Set the same job to `kind='transform.job', status='queued', run_after=now()`,
  clear the lock, and give back this attempt (decrement attempts).
- Notify `drive_transform` and `drive_transform_progress` with the run UUID.
  Completion is signalled only at terminal state. Readers follow their original
  on_miss policy and wait deadline. They can join the same live run.

Inline leases last 120 seconds. Job and dedicated leases last 1800 seconds.
A heartbeat renews locked_at every third of the lease while a step is running.
A cleanly stopping worker kills its converter process group, stops renewing and
atomically returns its unfinished job and run to queued, clears the owner and
lock, sets run_after to now, and returns the consumed attempt. Notify
`drive_transform` and `drive_transform_progress` with the run UUID. A crash
retains the consumed attempt. On expiry the reaper re-queues the same
job and run. A successor skips committed results and retries unfinished steps.
Job kind, a unique claim token in `jobs.locked_by`, attempt number and
running state fence run, step and result writes. `transform_runs.worker`
holds the worker id for display. After three lost attempts the worker fails
the run with `worker lost`, remembers the running (or first unfinished) step
failure and signals completion.

### Percent reporting

Migration 0028 must include this column before the Stage 2 worker starts.

```sql
ALTER TABLE transform_step_runs ADD COLUMN percent smallint CHECK (percent BETWEEN 0 AND 100);
```

NULL means unknown. Return this field in step detail and progress views. A reporting provider advances the integer monotonically across
attempts. Each increase commits with `pg_notify('drive_transform_progress',
'<run_id>')`. Values below 100 describe work in progress. A reported step
reaches 100 in the transaction that publishes its bytes. Cached steps and
operations without a measurable duration may have NULL even when done.

### Listing from a probe

For a graph output `{"probe":{"node":"p","port":"list"},"from":{"node":"n","port":"files"}}`,
a listing with a missing probe result shows no children. It starts or joins one
run for that probe key under the lister's live-run cap. Include only the inline
deterministic probe and its required inline prerequisites in the plan. A listing
never dispatches the set-producing branch.
The API marks the probe step with `probe_port` in the worker plan. The worker
publishes the scalar blob as usual. In the same transaction it writes
`transform_results.probe_names`, a JSON object keyed by port. A value is the
decoded list (up to 10,000 UTF-8 paths from at most 64 MiB) or JSON null for a
malformed list. An empty array is a successful empty result.
The API reads this metadata and checks path safety, uniqueness and length
before expanding a listing. Older results and ports first used as a probe
later get a bounded, one-time backfill from their blob. A missing object row
or failed backfill read invalidates that publication and schedules discovery
again. If its worker or provider is unavailable, listing returns known entries.
Prefix each probe name with the producing port and a slash for a
result lookup. For example, probe name `a.jpg` for set port `files` gives
`output: "files/a.jpg"`, with `step_key` identifying the producer. For open
outputs, list only entries under the requested port and strip that prefix.

## Provider manifests (`transform_providers`)

Each worker refreshes `transform_providers.seen_at` for its providers every 30 s.

At startup the worker upserts one row per provider: `id`, `digest`, and
`manifest` = `{"operations": [{"id","inputs":[{"name","kind","set"}],
"outputs":[…],"settings":<JSON Schema>,"class","timeout_seconds","memory_mb",
"deterministic"}]}` (the JSON tags of `transform.Operation` in
`api/internal/transform/graph.go`). The API finds an operation by its id in
every provider's manifest; an id's prefix need not be its provider's id
(`rosetta.material_export` is served by `rosetta-material`). The `magick`
digest also covers its operations' ids, ports and settings schemas (not
their limits), so workers offering different operation lists never share a
digest.

**Who owns a row.** Workers share one row per provider id, and the API plans
every step with the row's digest. The rules (`manifest.register`):

- A worker always refreshes a row with its own digest, and takes over a row
  nobody has refreshed for 5 minutes.
- Otherwise only a *claim* replaces the row: the worker's startup or
  reconnect registration, or a heartbeat's first registration of a (worker,
  provider, digest) the process has not tried before (rosetta-material once
  the component answers). A claim loses to any other live worker (seen
  within 2 minutes) that started later and advertises the row's digest in
  `transform_workers.providers`: **the newest worker incarnation wins.**
  Once tried, won or lost, plain 30-second heartbeats never claim it again.
  A worker that loses logs `provider <id>: not registered from this worker`
  once. A worker restarted in place (same worker id, new process) claims at
  its startup like any new worker: its own earlier row never blocks it.
  Several pools or workers of one image share each digest, so they only
  refresh.
- A worker never writes a degraded manifest: a provider it could not
  discover (for rosetta-material, a capabilities call that failed) is left
  out of its registration entirely, and the row keeps whatever a healthy
  worker wrote.

Rolling deploy between two images that both run these rules (old digest A,
new digest B, both running for a minute): each new pod's startup claim wins,
since no live worker started after it, so the row becomes B at the first new
pod; old pods' heartbeats and reconnects then leave B alone.

The first rollout of these rules differs only a little. The old pods run
main's `register`: its heartbeats are conditional too (they write only when
`digest=excluded.digest` or the row is unseen for 5 minutes); only its
startup and reconnect registrations write unconditionally. A provider whose
digest changes in that rollout (`magick`, for its new operations) normally
becomes B at the first new pod's startup claim and stays B: old heartbeats
carry A and leave a fresh B row alone. Only if an old pod reconnects while
both are running does it write A back; its heartbeats then keep A fresh and
a new pod's heartbeat does not claim it back, so the row sits on A until
about 5 minutes after the last old pod stops (the "unseen for 5 minutes"
rule), when a new pod's heartbeat takes it. In that window steps fail with
`provider digest changed` on whichever side does not match; it corrects
itself. `rosetta-material` is new, so old pods never write it; `rosetta`
keeps main's digest. Runs planned with A before the switch and
claimed by a new pod (or planned with B and claimed by an old one) fail that
attempt with `provider digest changed`, which writes no back-off; the next
read re-plans with B. A step already running finishes and stores its result
under A's key, which no longer matches any plan. If the new image is rolled
back the same rule applies the other way round. Pods of one image share one
digest (each provider's digest depends only on its program files, recipe and,
for rosetta-material, the component's answer), so they never fight over a
row; if one cannot ask its component it registers no rosetta-material at all.

### ffmpeg

All operations have a single input `in`. The default output port is `out`. The registry
supplies their settings schemas and limits. Video and audio are accepted through
an `any` port where both kinds are valid.

| Operation | Class | Input → output | Settings |
| --- | --- | --- | --- |
| `ffmpeg.transcode` | job | video → video | `container` mp4/webm, `video_codec` h264/hevc/vp9/av1, `max_height` pixels, `crf`, `audio_codec` aac/opus, `fps` |
| `ffmpeg.poster` | inline | video → image | `at_seconds`, `max_px` (longest side), `format` jpg/png |
| `ffmpeg.audio` | job | any → audio | `codec` aac/opus/flac, `bitrate` in kbit/s (lossy codecs) |
| `ffmpeg.frame_list` | inline | video → any, single port `list` | `every_seconds` number 0.1–3600 (default 1), `format` jpg/png (default jpg) |
| `ffmpeg.frames` | job | video → image, set port `frames` | same plus `max_px` integer 2–8192 (default 1280, longest side) |
| `ffmpeg.probe` | inline | any → any | none |

Defaults for MP4 are H.264 and AAC, and for WebM VP9 and Opus. WebM accepts
VP9 or AV1 with Opus. Transcode preserves the source frame rate unless `fps`
is given, caps height at 1080 by default and uses CRF 23. Poster defaults to
the first frame, JPEG, 1280 px. Audio defaults to AAC at 128 kbit/s. The
ffmpeg and ffprobe children have a 2048 MiB address-space limit where supported
and a per-file size limit of `DRIVE_WORKER_MAX_FETCH_BYTES`. Inline operations
have a 30 s deadline. Job operations use `DRIVE_WORKER_MEDIA_TIMEOUT` (1800 s
by default). Encodes report percent when duration is known.

`ffmpeg.probe` produces an `application/json` metadata object on `out`, with
ffprobe's `format` (format_name, duration when known) and `streams` (index,
codec_type, codec_name, width/height when present). A folder listing probe
uses the separate list-port contract above.

`frame_list` writes a UTF-8 JSON array on port `list`. For a video with finite
positive container duration D seconds and interval S, the count is
`min(10000, ceil(D/S))`. Names in order are `frame_000001.<format>` through
the six-digit count. Missing video or unknown/nonpositive duration fails the
step. `frames` samples starting at zero with spacing S, repeating the last
video frame when container duration exceeds the video stream. It publishes
exactly the probe's names under `frames/` or fails the step.

Converter input decoding, encoding and filter thread settings are explicitly
limited to 4 threads each. The x265 pool and SVT-AV1 logical-processor setting
are both 2. The child CPU limit is `ceil(remaining wall seconds × 4) + 30`
seconds. The parent enforces the shared probe/encode wall deadline. On Linux the child also restricts its CPU affinity
to at most four CPUs from its inherited affinity mask. After stdout EOF the
parent waits for process exit with bounded waits so shutdown and timeout remain responsive.

The ffmpeg digest is computed once per process from the recipe, allowed
formats, ffmpeg/ffprobe versions and the sorted resolved ffmpeg library paths
and SHA-256 fingerprints. Linux uses `ldd`. macOS follows `otool -L` through
the dependency tree to include indirect encoder libraries. For macOS system
images supplied only by the dyld shared cache, hash the per-image UUID and
immutable code section emitted by `dyld_info -uuid -section_bytes __TEXT __text`.
The UUID also identifies changes to the system image's data. Runtime-fixed
pointers in shared-cache data sections vary between processes. Restart workers
after a library upgrade.

### rosetta

`rosetta.convert` is unchanged, and so is its provider `rosetta` and its
digest (component hash, convert request, `RECIPE_VERSION`): nothing about
material export moves a conversion key. `rosetta.material_export` (set port
`files`) and `rosetta.material_files` (probe port `list`) belong to a second
provider, `rosetta-material`, with its own digest: the component hash, the
material requests, the offered targets, `MATERIAL_RECIPE_VERSION` and
`HOST_RECIPE` (bumped when the worker changes how it stages the input or
reads and checks the output, so a host fix makes new keys). A bump of either
or a new target changes only material keys. A worker
limited by `DRIVE_WORKER_PROVIDERS` serves `rosetta-material` when the list
names `rosetta` (or `rosetta-material`).

`rosetta-material` is offered per target. The worker asks the component's
`capabilities(fmt)` for `usda`, `usdc` and `usdz` in a child process
(`CAPABILITIES_TIMEOUT` 60 s) and offers each target `T` of `revit`,
`preview`, `maps` (in that order) whose `materialExport.T` is `supported` or
`partial` in an available format; rosetta 519ec66 advertises `revit` and
`preview` as `partial`, 278eab3 adds `maps`. The `target` setting of both
operations is an enum of the offered targets, defaulting to the first; a
target the component does not advertise (`maps` on 519ec66) is refused by
the worker before the component is asked (`target must be one of the
component's: …`), and a component without `maps` keeps the digest it had
before `maps` existed. There are three outcomes:

- **Answered with targets**: `rosetta-material` is registered.
- **Answered without** (no `materialExport.<target>`, a bare
  `materialExport`, or only targets the worker does not know): no
  `rosetta-material`; logged once at info.
- **Could not ask** (timeout, crash, memory cap, unreadable answer): no
  `rosetta-material` from this worker either, and never a manifest without
  its operations. The worker retries 3 times 2 s then 4 s apart, logs an
  error, then asks again every 30 s until it gets an answer, and registers
  the provider at the next heartbeat after it does (a claim; see "Who owns a
  row"). Until then this worker's material steps fail with `provider
  unavailable` (no back-off).

The call runs in a background thread started by the first `providers()`
call, never on the heartbeat path. On this Mac (M-series, rosetta 519ec66)
it takes 0.1 s once the component is precompiled; discovering `rosetta`
itself (hashing and precompiling the 47 MB component) takes about 5 s, as
before, and does not wait for it.

The probe's settings are `target` alone, so its step key changes with the
target (the names differ) and not with `max_px` (they don't): every size
shares one probe per target.

The component contract (rosetta d24d71a, unchanged in 519ec66). `derive-file` gets the package
under `/in` with `deps` staged beside it, as for convert, and a fresh empty
writable `/out`:

```json
{"open": {"resolveDependencies": true},
 "tasks": [{"op": "materialExport", "request": {"target": "revit", "maxPx": 512}}]}
```

`maxPx` bounds the longest side of each written image; the component takes
16 to 8192, the operation schema 64 to 2048 (`MATERIAL_MAX_PX`). The host's
memory grows with it: on the 30 MB Claystone sample (revit, rosetta 519ec66,
peak RSS of the host child) 254 MiB at 512, 528 MiB at 2048 and 1472 MiB at
4096; with `DRIVE_WORKER_MODEL_MEMORY_MB=1024` (the 1 GiB production gives a provider
process; the default is 2048) the component aborts at 2560 and above, an
ordinary failure that would only retry. With `"listOnly": true` added to
`request` the component writes nothing (not even the directory) and reports
the names. The `rosetta.derive.v1` manifest has one output for the task:

```json
{"task": "materialExport", "ok": true, "directory": "00-materialExport",
 "file": "00-materialExport/revit-material.json", "mime": "application/json", "bytes": 32921,
 "report": {"schema": "rosetta.revit-material.v1", "target": "revit", "maxPx": 512,
   "material": {}, "textureScaleMm": [0, 0], "repeat": {}, "slots": {}, "values": {}, "diagnostics": [],
   "files": [{"path": "base_color.jpg", "bytes": 31948, "sha256": "d704…"},
             {"path": "revit-material.json"}]}}
```

and for `listOnly`:

```json
{"task": "materialExport", "ok": true, "directory": "01-materialExport",
 "file": "01-materialExport/revit-material.json", "mime": "application/json", "bytes": 0,
 "report": {"schema": "rosetta.revit-material.v1", "target": "revit", "listOnly": true,
   "material": {"id": "", "name": ""}, "files": [{"path": "base_color.jpg"}, {"path": "revit-material.json"}]}}
```

What the worker reads, and nothing else:

- `directory`: required, one path segment under `/out`, taken from the entry
  (its `NN-` prefix is the task's index; never assumed).
- `report.files[].path`: the file names, relative to `directory`. The entry's
  own `file`, `mime` and `bytes` are ignored (a `listOnly` entry keeps
  `file`, the path a full export would write, with `bytes` 0; the worker would
  also accept it without), as are the other report fields.
- `report.files[].bytes` / `.sha256`: optional per file. When present the
  written file must match them, or the step fails.

Names by target, as rosetta documents them:

| target | files |
|---|---|
| `revit` | `base_color.jpg` always; `glossiness.png` when roughness is textured; `bump.png` when height or normal is; `cutout.png` when opacity is; `revit-material.json` always |
| `preview` | `preview.jpg` (lit sphere, `min(maxPx, 1024)` square), `swatch.jpg` (flat base colour, longest edge at most `maxPx`; a constant colour gives a `min(maxPx, 256)` square), `preview-material.json` |
| `maps` (278eab3) | `<slot>.<ext>` for each textured slot (`base_color`, `roughness`, `normal`, `height`, `opacity`, `ambient_occlusion`…): its highest tier, the package's bytes unmodified, with the extension it is stored with; `maps.json` always (listed without `bytes`/`sha256`). `maxPx` is ignored and the report carries none; `listOnly` works as for the other targets. Peak linear memory follows the package size, not `maxPx`: 123 MiB for a 30 MB package with 2500 px maps, 537 MiB for a 134 MB one with five 4096 px maps, the same for `listOnly` |

- The names are the generated folder's file names, so they must be stable for
  the same inputs and `target`, and `listOnly` must give exactly the names a
  full export writes, at every `maxPx`: the listing shows the probe's names
  and each read looks its name up in the export's result, and the worker can't
  compare the two. A name is a file or one folder level (`maps/a.png`), at most
  255 bytes a segment and 1024 in all, no `.`/`..`/empty segments, `\`, `:` or
  control characters, unique ignoring case, at most 256 names.
- With `listOnly` false, `/out` holds only `directory`, and it holds exactly
  the listed files, all regular files with one link each (no symbolic or
  hard links); together at most
  `DRIVE_WORKER_MODEL_MAX_BYTES`. The worker takes each file's MIME type from
  its extension.
- A failure is `{"ok": false, "error": <rosetta.error.v1>}` for the task.
  Three failures are the file's own, matched by code *and* message as
  rosetta 519ec66 words them, and fail the step with a 30-day back-off on its
  key instead of 1 minute doubling to an hour (`PermanentFailure`):

  | rosetta answer | the run's error |
  |---|---|
  | `operation.unsupported`: ``materialExport reads usd-toolbox material packages (…): missing required input `customLayerData` `` | `this file is not a material package` |
  | the same with `` `textures/<sha256>.<ext>` `` | ``this material package can't be read: missing required input `textures/…` `` |
  | `request.invalid`: `the package holds several materials; …` | rosetta's text |

  A new source or map version, other settings or a new provider digest is a
  new key, and Retry on the failed build clears the back-off. Everything
  else fails with the ordinary back-off and rosetta's own text: other
  `operation.unsupported` or `request.invalid` messages (a request the host
  got wrong, a target the component does not offer), every `material.*` code
  (rosetta documents them; 519ec66 did not return them for the cases above),
  `texture bytes cannot be empty` (a loose usda with its textures beside it,
  which 519ec66 cannot read yet), a malformed entry, a name, size or hash
  mismatch, a host answer over 1 MiB (the host child is replaced) and a trap
  or kill from the memory cap or deadline.

The worker publishes the files as `files/<name>` and the probe's sorted names
as a JSON array on `list`.

## API scheduling and discovery details

The API charges a new foreground run to the initiating actor. For eager work
it stores a null `started_by`, marks the run `eager` for rolling rate
accounting, and sets the job payload priority to `eager`. Promotion removes
the payload marker and charges the promoting reader one live run. The original
`queued_at` and eager rate charge remain available for rolling accounting. A run stores the
concrete folder name so a retry can plan the same parameter value. Hand-off
keeps the reader's original wait deadline.

The API records continuous unavailability in `transform_runs.unserved_since`.
A new service heartbeat for the kind, or a run leaving queued state, clears
the observation. Housekeeping starts a new observation on its first unserved
pass. Queue cancellation removes the job under the same locks used for
publication. Explicit cancellation also marks any running step cancelled.

Recipe, selector, folder name, parameter, setting or enablement changes can
enqueue a durable binding scan. Source changes coalesce on binding and item,
due 30 seconds after the latest change. Each chore takes one scan and at most
50 due items. A dispatch transaction handles up to eight output keys.
Across replicas each binding starts at most 500 eager runs in a rolling
minute. For each kind, live eager jobs are limited to four times the total
eager-capable slots on workers with current heartbeats. Rate and capacity
are checked before admission. A binding blocked on unavailable capacity
backs off from five seconds to ten minutes, checking service before planning.
The durable item tracks its dispatched runs. Completion retires the finished
work. Cancellation and failure leave it available for a delayed retry.
Switching off or deleting the binding fences unpromoted work, including a
running publisher, by locking the job before the run and removing the job.

Only listed presets build eagerly. A listing at the actor's cap leaves a
missing probe pending. A build includes unadmitted promotions and each live
discovery in `remaining`. Repeat after the current wave to build the rest.

For a parameterised binding, the API checks literal names and preset
expansions against the other binding's allowed domain. It compares selectors
at their common anchor, including the current folder names between nested
anchors. An item move or rename can introduce a new overlap. Literal names
take precedence on subsequent lookups.
