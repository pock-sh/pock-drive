# Transforms: generated folders

Engine, API and admin guide. worker wire contract: `docs/transforms-worker-contract.md`; routes, field lists and status codes: `docs/api.md` ("Transforms (management)", "Generated files and runs", "Publication freezes", "Sealed folders").

## 1. What it is

A transform makes files from other files. A binding (a **rule** in the admin screens) applies it to every folder a pattern matches (an **item**), which then shows a read-only generated folder beside its real children. Its files are made on open or by an eager policy and cached. A new source version, setting or provider version gives a new result on the next read.

Generated entries are not rows in `nodes` but computed at listing time, so binding 6,000 items writes one row.

```
Sandbox/library/                anchor of both bindings, pattern "*"
  oak-chair/                    an item
    source/chair.usda
    source/textures/base.png
    source/textures/normal.png
    preview/                    generated (magick.resize, 512 px JPEG)
      base.jpg
      normal.jpg
    glb/                        generated (rosetta.convert)
      chair.glb
```

## 2. The pieces

- **Provider**: a program on the worker (`magick`, `rosetta`, `ffmpeg`) that registers its operations and a digest that changes whenever its output could.
- **Operation**: one thing a provider does (`magick.resize`): typed ports, a settings schema, a class (`inline`, `job` or `dedicated`), time and memory limits.
- **Transform**: a named graph of operations with an input contract (which files of the item it reads) and an output contract (which files it makes). Its `class` is its slowest step's.
- **Selector**: an anchor folder, held by id, plus a glob below it.
- **Binding** (rule): "apply transform T to selector S as folder N", with setting overrides, folder name parameters, a build policy and a read policy.
- **Item**: a matched folder whose files meet the input contract. Others get no generated folder.
- **Run**: one execution of the steps a read, "Generate now" or an eager build needs, with step runs.
- **Seal** and **freeze**: a seal stops writes to a real folder tree; a freeze pins the generated results under a folder (section 11).

## 3. Worked example

Use an admin account or one with `manage_transforms` (Admin → People, or `PATCH /api/v1/admin/users/{id}` `{"capabilities":{"manage_transforms":true}}`), and a token that is not read-only or folder-scoped. The admin screens (section 9) do the same; section 12 has recipes saved through them.

```sh
export DRIVE=https://drive.example.com TOKEN=odt_...
api() { curl -sS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; }
api "$DRIVE/api/v1/transforms/providers"      # {"items":[{"available":true,"id":"magick","digest":"…","operations":[…]},…]}
ANCHOR=$(api "$DRIVE/api/v1/resolve?path=/Sandbox/library" | jq -r .id)
```

Resize every image under `source/`, one step per image:

```sh
api -X POST "$DRIVE/api/v1/transforms" -d '{
  "name": "Preview 512",
  "graph": {
    "inputs": {"images": {"match": "source/**/*.{png,jpg,jpeg,tif,tiff,webp,exr}", "min": 1, "kind": "image"}},
    "nodes": [{"id": "resize", "op": "magick.resize", "each": "images",
               "settings": {"max_px": 512, "format": "jpg"},
               "in": {"in": {"input": "images"}}}],
    "outputs": [{"path": "{images.stem}.jpg", "from": {"node": "resize", "port": "out"}}]}}'
```

A GLB transform is built the same way from `rosetta.convert` (ports `in`, the model, and `deps`, a set of files it may reference; output `out`).

Each returns 201 with the transform (`id`, `name`, `graph`, `class`, …), or 422 with `problems`. Check a graph without saving:

```sh
api -X POST "$DRIVE/api/v1/transforms/validate" -d '{"graph": {…}}'
# {"problems":[{"path":"nodes[0].settings.max_px","message":"The maximum value is 8192."}]}
```

Preview a binding, then create it:

```sh
B='{"anchor_id":"'$ANCHOR'","pattern":"*","transform_id":"<preview id>","folder_name":"preview"}'
api -X POST "$DRIVE/api/v1/transforms/bindings/preview?limit=100" -d "$B"
# {"matches":[{"item_id":"…","path":"oak-chair","folders":["preview"]}],"failures":[{"item_id":"…","path":"empty",
#   "problems":[{"path":"inputs.images","message":"matched 0 files, minimum is 1"}]}],"truncated":false}
api -X POST "$DRIVE/api/v1/transforms/bindings" -d "$B"
```

Outputs, build now, read, runs:

```sh
ITEM=$(api "$DRIVE/api/v1/resolve?path=/Sandbox/library/oak-chair" | jq -r .id)
api "$DRIVE/api/v1/transforms/items/$ITEM"
# {"items":[{"id":"<binding>","folder_name":"glb","labels":{},"clash":false,"outputs":[{"id":"<generated id>",
#   "name":"chair.glb","size":48213,"generated":{"path":"glb/chair.glb","state":"not_built","size_exact":false,…}}]},…]}
api -X POST "$DRIVE/api/v1/transforms/items/$ITEM/build"               # 202 {"started":3,"remaining":0,"failed":0}
api -X POST "$DRIVE/api/v1/transforms/items/$ITEM/build?path=preview"  # one folder, or preview/base.jpg
api -o base.jpg "$DRIVE/api/v1/nodes/<generated id>/download"
api "$DRIVE/api/v1/transforms/runs?state=failed&provider=rosetta&limit=20"
api -X POST "$DRIVE/api/v1/transforms/runs/<run id>/retry"   # 204: clears the back-off, rebuilds from current sources
api "$DRIVE/api/v1/transforms/workers"                       # which queue kinds live workers serve, queued and running per kind
```

## 4. Graph reference

| Field | Meaning |
| --- | --- |
| `inputs.<name>.match` | Glob relative to the item: `*` within a segment, `**` any depth, `{a,b}` within a segment. No `..`, leading `/`, `?` or `[]`. |
| `inputs.<name>.min`, `max` | Files that must match. No `max`, or `max` > 1, makes a **set**. |
| `inputs.<name>.kind` | Optional: `image`, `image-set`, `usd`, `glb`, `video`, `audio`, `json`, `any`. Omitted or `any` fits any port. |
| `nodes[].id`, `op` | Unique id; an operation id. |
| `nodes[].settings` | Checked against the schema; defaults filled in. |
| `nodes[].in` | Every input port, each `{"input": name}` or `{"node": id, "port": name}`. |
| `nodes[].each` | A set input or an upstream set port such as `extract.files`. Each member gets its own step key. |
| `outputs[].path` | A template, or `"*"`. |
| `outputs[].from` | `{"node", "port"}`. |
| `outputs[].probe` | Optional `{"node", "port"}`: an inline step whose JSON list names the files. |

A set reaches a single-file port only through `each`; two different `each` sets can't meet. No cycles; no repeated output paths. A graph may mix inline, job and dedicated steps but use at most one dedicated provider (section 9).

**Declared outputs** use `{<input>.stem}`, `{<input>.name}`, `{<input>.ext}` (no dot), only when the output fans out over that input, and a fanned-out output must use one. They list before anything runs. If two files expand to one name (`a/base.png`, `b/base.jpg`), the folder stays visible with no children and `state: "failed"`. Readers see "This folder's rule doesn't fit these files". Transform managers see the planning error on the folder and in the item's binding entry. Preview lists the item under `failures` with a `plan` problem.

**Open outputs** list the published members of the selected port after a build. A scalar port lists its port name. Use `"*"` for an unfanned producer. A producer fanned over `src` uses a directory template such as `"{src.stem}/"`. Reading or listing the directory starts no full build. A step stores set members as `<port>/<name>` (`frames/frame_000001.jpg`); a listing drops the port when the operation has one set port and keeps it when it has several.

**Probed outputs** get their names from an inline deterministic operation. `ffmpeg.frame_list` publishes a JSON list on `list`, and `ffmpeg.frames` produces the matching bytes on its set port `frames`. Wire both steps to the same input:

```json
{"path":"{src.stem}/","probe":{"node":"names","port":"list"},"from":{"node":"frames","port":"frames"}}
```

Opening the generated directory starts or joins a missing probe under the reader's live-run cap. The first listing can be empty. Later listings expand the names stored with the probe's result in Postgres (up to 10,000 per probe). If the probe worker or provider is unavailable, the listing still returns known entries. A malformed list marks that element's folder failed with "Couldn't be generated"; the other elements remain available. Names may include safe relative subdirectories.

**Binding overrides**: `settings: {"<node id>": {"<setting>": value}}`, merged one level deep before defaults and validation. Save and preview return 422 with `problems`: every bad key, each at `settings.<node id>.<key>` (an unknown node, or a value that isn't an object, at `settings.<node id>`), together with any folder name problems. Object schemas accept extra keys when they omit `properties` or set `additionalProperties` to true. Node settings follow the same rules.

**Keys.** A step key is sha256 over the operation id, resolved settings, provider digest, and each input's port, name and identity (`v:<version id>|<path in item>` or `s:<upstream key>|<port>`). A file is served only if every key it depends on has a stored result.

- Changes a key: a new source version, a source renamed or moved inside the item, any setting (including a folder name parameter), a provider digest, wiring, any upstream key.
- Doesn't: node ids, transform or binding name, folder name, labels, `on_miss`, the item's name or place. Identical first steps in two transforms share a result. Identical bytes under a new version still rebuild.

**Case.** `match` ignores case and keeps the file's spelling. A binding `pattern` is case-sensitive. Folder names compare without case.

## 5. Binding reference

Fields, defaults and limits are in `docs/api.md` ("Transforms (management)"). In short: `build` defaults to `["on_read"]`, `on_miss` to `wait` with `wait_seconds` 30 (at most 120), `keep_days` to null (keep while the binding is on), and `outputs_public` is admins only. `state: "off"` switches a broader binding with the same folder name off where it matches; `never_archive` keeps matched source versions out of automatic archive; `labels` are free strings for clients. PUT replaces the whole binding. Unknown JSON fields get 422.

**Parameterised names.** For `preview-{size}`: `"params":{"size":{"setting":"resize.max_px","min":64,"max":2048,"step":64,"presets":[256,1024]}}`. Use `values` for an enumeration. Listings and binding preview show presets. Other allowed values open by path in HTTP and WebDAV, acquire stable ids, and use their concrete settings in cache keys. A value outside the domain (`preview-650`, `preview-4096`, or `preview-0064` with a leading zero) is absent: 404. The domain must fit the operation schema, and a binding setting that supplies the same field is rejected at save. Problems come back at `folder_name` (the template) and under `params.<name>` (see `docs/api.md`).

**Eager builds.** Source changes debounce for 30 seconds after the latest matching change to an item, including changes to a file reached by a shortcut. `on_binding_change` schedules matching items when the binding is enabled or its recipe, parameters, settings, selector, folder name or state changes; metadata-only edits don't. Eager builds target presets at lower queue priority. Admission: at most 500 eager runs per binding per rolling minute, and four live eager jobs per eager-capable worker slot. Unfinished items survive cancellation, failure and outages; an unserved binding backs off from five seconds to ten minutes. Switching off or deleting a binding cancels its outstanding eager work. A reader who needs queued eager work promotes it: the run counts toward that reader's live-run cap from then on (`promoted_at`) and gets a fresh stale-queue window.

**Specificity.** When rules give an item the same folder name, a literal name beats a parameterised one, then the nearest anchor wins, then more wholly literal segments; an `off` winner means no folder. Saving a rule that would tie, or whose presets collide with another rule's names at the same or nested anchors, gives 409.

Archive protection follows the winning binding for each folder name. It covers versions of files that match any of its input patterns, even while the item waits for another required input.

**Clash.** A real child with that name wins; the items route reports `"clash": true` with no outputs.

**Deleting** a binding removes its folders from every item at once; links to their files stop working. Making the rule again gives the files new ids.

## 6. What readers see

**Access.** A reader sees a generated folder only if they can read the item and every file any input matched (shortcuts inside the item count, with their targets), unless `outputs_public`. Otherwise it is absent from listings, by id, by path and over WebDAV. Restricting one source folder hides the item's generated folders from people who lose access to it. Admins reading by override see it in the web app (audited as an override), not over WebDAV.

**Web app.** A sparkle mark and "Generated by <transform>"; no write actions (no rename, move, trash, upload or zip download). States: **Ready** (no mark), **Made when opened** (estimated size `~1.2 MB`), **Generating** (a bar, "step 2 of 3", or a percentage for job steps that report one), **Couldn't be generated** (the step and the error; "Try again" for managers). The details panel offers "Generate now" on a file and "Generate all" on a generated folder. Opening an unbuilt file in the preview starts it and shows progress. Changes arrive as `transform.run` on `/api/v1/stream`; nothing polls.

**WebDAV.** PROPFIND never builds: unbuilt files have an estimated `getcontentlength` and no ETag. GET builds (per `on_miss`) and sends the exact length; HEAD never builds. Busy is 503 with `Retry-After`, failed is 502. PUT, MKCOL, DELETE, MOVE, COPY and LOCK get 403, unless the rule takes write-backs from this person (section 13).

**Sizes.** Unbuilt, with `size_exact: false`, a file shows, in order: the last built size at that path in this item; the median of this item's built or remembered sizes for the same extension under that binding; the median for that extension over a sample of up to 2,000 remembered sizes across the binding's items; else the sum of its sources' sizes, capped at 2 MB for an image output (the producing port's kind is `image` or `image-set`, or the name has an image extension). Estimates can still be far off. The web app shows an estimate to two significant figures (`~1.2 MB`). Trust the read, not the listing.

**Ids.** UUIDv5 of item id, binding id and path, recorded in `generated_refs` when first handed out. Item renames keep it; recreating the binding changes it. A frozen publication has its own ids for the same files. `/n/<id>`, `GET /api/v1/nodes/{id}`, `/resolve?path=` and breadcrumbs work; `GET /api/v1/transforms/resolve/{id}` gives the item, the binding with labels, and sibling bindings. `generated.binding_name` is the transform's name (the folder name when it has none).

**Modified** is the latest of the binding update, the inputs' modification times and, once built, the result's publication time. Small built images get grid thumbnails (`docs/api.md`).

**Not supported:** share links, tags, pins, versions, search, copy, move.

## 7. Reading and errors

`GET /api/v1/nodes/{id}/download` (and the signed `/content`) builds if needed. Built: 200, or 206 for one range, with ETag `"r-<sha256 of the bytes>"` and `Cache-Control: private, no-cache` (`If-None-Match` gives 304). Not ready: 503 with `Retry-After` (building, or the wait ran out), 503 `query_timeout` (no worker serves the queue kind, or a provider is offline), 502 with `step` and `error` (failed, in back-off), 429 at the live-run cap, 409 for a deep-archived source, 404 when not visible. The full table is in `docs/api.md`. HEAD has ETag and length only once built.

Redaction: a reader of `outputs_public` files who can't read every source sees "Couldn't be generated" without the error. Managers see runs on readable anchors, with unreadable inputs shown as `[redacted]` unless they are admins.

A read waits at most 120 s. A build request dispatches up to 200 outputs, subject to the account's live-run cap (32 by default; `PATCH /api/v1/admin/settings` `{"transform_live_run_limit": 64}`). Joining foreground work shares the existing run. Build returns 202 with excess outputs in `remaining`; call it again as capacity frees. `failed` counts outputs skipped in active back-off plus one per generated folder whose plan failed.

Each read is audited as `file.downloaded` on the **item**, with `generated_id`, `binding_id` and `bytes`.

## 8. Providers

Operation settings use a JSON Schema subset: `type`, `properties`, `additionalProperties` (boolean), `required`, `enum`, `minimum`, `maximum`, `default`, `title`, `description`. The admin form is generated from it.

**`magick`** (ImageMagick 7): ports `in` → `out`, kind `image`, inline, 30 s, 4096 MB.

| Operation | Settings |
| --- | --- |
| `magick.resize` | `max_px` 16 to 8192, `format` `jpg`/`png`/`webp` (both required), `quality` 1 to 100 (85). Shrinks only, keeps aspect. |
| `magick.convert` | `format` (required), `quality` (85). |
| `magick.negate` | Inverts (roughness → glossiness). `channel` `all` (default: the colour channels, alpha kept) or `luminance`/`r`/`g`/`b`/`a` (that one channel, inverted, as greyscale), `format` (required), `quality` (85), `max_px` optional (as resize; omitted keeps the size). |
| `magick.grayscale` | One greyscale channel, no alpha. `channel` `luminance` (default: Rec. 709 luma of the stored values, Y' = 0.2126 R' + 0.7152 G' + 0.0722 B', alpha ignored), `r`, `g`, `b` or `a` (an image without alpha gives white); `format` (required), `quality`, `max_px` optional. |

`negate` and `grayscale` read CMYK and greyscale inputs as sRGB first; a greyscale result is written as greyscale (8- or 16-bit, as the source). The channel step comes before the resize. First frame only, metadata stripped; decodes PNG, JPEG, WebP, TIFF, EXR up to 16,384 px a side and 256 MP; inputs capped by `DRIVE_WORKER_MAX_FETCH_BYTES` (512 MiB). The shipped `policy.xml` allows only those five coders and caps memory, disk, threads and time. The worker registers `magick` only when `magick -version` is 7.x, only that policy loads and hostile reads (`msl:`, `text:`, `label:`, `url:`, SVG, PostScript, PDF) are refused; otherwise it logs `magick transform provider unavailable: …`.

**`rosetta`**: `rosetta.convert`, ports `in` (any) and `deps` (any, set) → `out`; `target` `glb` or `usdz` (required). Input must be USD or GLB; references resolve only against staged inputs. Limits: `DRIVE_WORKER_MODEL_TIMEOUT` (240 s), `DRIVE_WORKER_MODEL_MEMORY_MB` (2048), `DRIVE_WORKER_MODEL_MAX_BYTES` (200 MiB in and out). Registers only if `DRIVE_WORKER_ROSETTA_WASM` exists; a `.cwasm` also needs the `.sha256` that `scripts/rosetta.sh` writes, else the log says `rosetta skipped`.

**`rosetta-material`**: two more operations from the same component, as their own provider so that nothing about them changes a `rosetta.convert` key. They appear only for the targets the component advertises as `materialExport.<target>` (`supported` or `partial`) in its `capabilities` for a USD format. The worker asks in the background after startup (0.1 s on this Mac), never on the heartbeat; if it cannot ask (timeout, crash), it registers no `rosetta-material` at all, logs an error after 3 tries and keeps asking every 30 s. The worker image pins rosetta 519ec66, which advertises `revit` and `preview`; rosetta 278eab3 adds `maps` (capability `materialExport.maps`). `maps` is offered only by a component that advertises it: with one that doesn't, `maps` is not in the `target` enum and both operations refuse it (`target must be one of the component's: revit, preview`) without asking the component. Both are inline with the `rosetta.convert` limits, ports `in` (usd) and `deps` (any, set):

| Operation | Output | Settings |
| --- | --- | --- |
| `rosetta.material_export` | set `files`: for `revit`, `base_color.jpg` and `revit-material.json` always, plus `glossiness.png`, `bump.png`, `cutout.png` when roughness, height or normal, opacity are textured; for `preview`, `preview.jpg` (a lit sphere, `min(max_px, 1024)` square), `swatch.jpg` (flat base colour, longest edge at most `max_px`), `preview-material.json`; for `maps`, each textured slot's highest tier copied unmodified as `<slot>.<ext>` (`base_color.jpg`, `roughness.png`, `normal.png`, `height.png`, `opacity.png`, `ambient_occlusion.png`…, the extension the package stores) and `maps.json` (`max_px` is ignored) | `target`: the advertised ones of `revit`, `preview`, `maps` (first is the default), `max_px` 64 to 2048 (512) |
| `rosetta.material_files` | `list`: JSON names `material_export` will write, without writing them (a probe) | `target` |

The files' names come from the component: a name or one folder level (`maps/a.png`), no `..`, absolute paths, backslashes, colons or control characters, unique ignoring case, at most 256 files and `DRIVE_WORKER_MODEL_MAX_BYTES` in all. The component must write exactly the files it lists, all regular files with one link each, each matching the `bytes` and `sha256` it reports, in an answer under 1 MiB; anything else fails the step. Input must be a usd-toolbox material package: a usdz (as usd-toolbox writes them), or a usda whose `customLayerData` holds `olsyn_manifestJson` (rosetta 519ec66 reads a loose usda's textures as empty, so use the usdz). Three failures are the file's own and get a 30-day back-off on that step's key, not a retry in minutes: a file that is not a package (`this file is not a material package`), a package missing a texture (`this material package can't be read: missing required input …`), and a package holding several materials. Anything else rosetta answers (including a loose usda's `texture bytes cannot be empty`) fails with the ordinary back-off and rosetta's own text. `max_px` is at most 2048: the export's memory grows with it (see "First listing cost"). `maps` memory follows the package size instead (rosetta 278eab3, the component's peak linear memory, equal for the export and its `listOnly` probe): 123 MiB for a 30 MB package with four 2500 px maps (about the same as `revit` at 512), 537 MiB for a 134 MB synthetic package with five incompressible 4096 px maps (host child peak RSS 285 MiB and 855 MiB). That is about 4 MiB per MB of package, so `DRIVE_WORKER_MODEL_MEMORY_MB=1024` holds packages up to roughly 250 MB, past the 200 MiB `DRIVE_WORKER_MODEL_MAX_BYTES` input limit. MIME types come from the extension (`jpg`, `png`, `webp`, `tif`, `exr`, `json`, `txt`; else `application/octet-stream`). The component contract is in `docs/transforms-worker-contract.md` ("rosetta").

**`ffmpeg`** (ffmpeg and ffprobe): one input `in`; 2048 MB; inline steps 30 s, job steps `DRIVE_WORKER_MEDIA_TIMEOUT` (1800 s).

| Operation | Class | Ports | Settings |
| --- | --- | --- | --- |
| `ffmpeg.transcode` | job | video → `out` video | `container` `mp4`/`webm` (mp4), `video_codec` `h264`/`hevc`/`vp9`/`av1` and `audio_codec` `aac`/`opus` (by container: H.264 and AAC, or VP9 and Opus), `max_height` 2 to 8192 (1080), `crf` 0 to 51 (23), `fps` 1 to 120 (the source's) |
| `ffmpeg.poster` | inline | video → `out` image | `at_seconds` (0), `max_px` 2 to 8192 (1280), `format` `jpg`/`png` (jpg) |
| `ffmpeg.frame_list` | inline | video → `list` (JSON names) | `every_seconds` 0.1 to 3600 (1), `format` (jpg) |
| `ffmpeg.frames` | job | video → set `frames` | as `frame_list`, plus `max_px` (1280) |
| `ffmpeg.audio` | job | any → `out` audio | `codec` `aac`/`opus`/`flac` (aac), `bitrate` 8 to 512 kbit/s (128) |
| `ffmpeg.probe` | inline | any → `out` JSON | none |

Frames are named `frame_000001.jpg` onward, `min(10000, ceil(duration / every_seconds))` of them: a 20 s clip every 5 s gives four. Encodes report a percentage when the duration is known. The contract has the codec and thread details.

**Digests.** `magick`: version output, policy file, loaded policy list, arguments, recipe version (`magick.convert/2` since `negate` and `grayscale`: every magick result rebuilds once). `rosetta`: the portable component's hash, request options and recipe version, as before material export (so `rosetta.convert` keys change only with the component). `rosetta-material`: the component's hash, the material requests, the offered targets and `MATERIAL_RECIPE_VERSION`. `ffmpeg`: recipe, allowed formats, ffmpeg and ffprobe versions and the libraries they load. Changing any of them changes every key of that provider; files rebuild on next read.

**Adding a provider.**

1. Add `worker/src/drive_worker/transforms/<name>.py` with `execute(step, paths, root, out, ctx, timeout)` (the contract has the staging layout). Write into `out`, return `{"<port>": [(path, mime), …]}`, kill the process group on `timeout`, raise to fail (the last 2,000 characters become the error), report progress with `ctx.report_percent`.
2. Register it in `manifest.py` `providers()` as `{"digest", "manifest": {"operations": [...]}, "execute"}`, skipping it when the tool is missing or unsafe. The manifest may set `inline_budget_seconds` (1 to 120, default 20).
3. Operation: `{"id": "<provider>.<op>", "inputs": [{"name","kind","set"}], "outputs": [...], "settings": <schema>, "class", "timeout_seconds", "memory_mb", "deterministic"}`. Ids are unique across providers.
4. The digest must cover everything that can change output, including a recipe version you bump.
5. Install the tool in `worker/Dockerfile`; test in `worker/tests/test_transforms.py`. The API needs no change.

## 9. Operating it

**Admin screens** (Admin → Transforms, for admins and `manage_transforms`; others see no Transforms menu and get 403 from every route):

- **Transforms**: a form editor generated from the operation schemas, a JSON tab, live problems.
- **Rules**: folder picker, pattern, transform, folder name and parameters, per-step settings, build policy and a live preview of matched folders.
- **Runs**: live counts and workers online; newest, slowest or failing first; filters; step detail with Retry and Cancel.
- **Providers**: availability, digests, operations with ports, limits, settings and class.
- **Freezes**: state and counts, and "Freeze a folder…". A folder's details panel also offers Freeze…, Seal… and (admins) Unseal….

**Classes and pools.** `inline` steps are made while the reader waits, `job` steps by a queued job that can take minutes, `dedicated` steps on a worker set up only for that provider. A read dispatches the slowest class among the steps it still needs. A worker has three pools, each sized by its own setting and off at 0: ordinary jobs (`DRIVE_WORKER_CONCURRENCY`, default 2), inline transforms (`DRIVE_WORKER_INLINE_CONCURRENCY`, default 0) and queued transforms (`DRIVE_WORKER_TRANSFORM_CONCURRENCY`, default 0). Both transform pools are off by default, so a worker runs no transforms unless told to; `scripts/env.sh` turns them on for local development, and production runs them in a separate `drive-worker-transforms` Deployment (`deploy/prod/README.md`, "Rolling this out") so a heavy transform cannot take ordinary jobs down with it. The first job or dedicated slot takes foreground work exclusively. Dedicated pods serve `transform.dedicated.<provider>`. Workers advertise every non-inline operation of a provider listed in `DRIVE_WORKER_DEDICATED_PROVIDERS` as dedicated. A graph may depend on one dedicated provider: one with any dedicated operation counts, even when the graph uses only its inline steps (422 at `nodes`). Workers refresh their registrations every 30 seconds. `GET /api/v1/transforms/workers` shows which kinds live workers serve and what is queued and running per kind.

**Hand-off.** An inline run past its budget (the smallest `inline_budget_seconds` among its providers) moves to the job pool between steps, keeping finished steps and the reader's deadline (`handed_off_at`).

**No worker.** A miss needs a worker heartbeat for the queue kind within two minutes and a provider registration within five; cached files still serve. Housekeeping cancels an inline job after ten minutes queued. A job or dedicated run can queue for 24 hours, or ten continuously observed minutes without service (`unserved_since`).

**Lost worker.** The lease (120 seconds for inline, 30 minutes for job and dedicated) expires and another slot repeats the run, skipping stored steps. After 3 attempts the run fails with `worker lost` and that step goes into back-off.

**Back-off.** A failed step key waits 1 minute, doubling to 1 hour; reads meanwhile get 502 and start nothing, and the file shows "Couldn't be generated". When the back-off ends the state is `not_built` again and the next read tries again, but the file keeps `last_error_step`, `last_error` (redacted like `error`) and `last_failed_at` until a build succeeds, a Retry, or housekeeping drops the record; the web app says "Couldn't be generated last time · opens will try again". Success or Retry clears it. `provider unavailable` and `provider digest changed` are not remembered. A failure the provider marks as decided by the inputs (`PermanentFailure` in the worker; today only the three rosetta-material package errors above) waits 30 days instead.

**Housekeeping** runs every ten minutes: it cancels stale queued runs, deletes finished history after 30 days, drops expired back-offs after 7 days and evicts unread results by `keep_days` (the longest among the active bindings that used them; frozen results are kept).

**Metrics** are listed in `docs/api.md` ("Ops").

**"Couldn't be generated".** Read the details panel, then Admin → Runs (Failing) or `GET /transforms/runs?state=failed&binding_id=…` and `/runs/{id}` for each step's error, then the worker log (`transform failed`). For a missing folder, check the binding preview, the folder name for clashes and the reader's access to every source. For an empty failed folder, check the item's planning error.

## 10. Local development

`make dev` runs the worker on the host:

- Install ImageMagick 7 and ffmpeg (`brew install imagemagick ffmpeg`). Homebrew's ImageMagick also loads its own policy; `scripts/env.sh` sets `DRIVE_WORKER_MAGICK_EXTRA_POLICY=allow` to permit that in dev. The hostile-read checks still run and the extra policy enters the digest. Production loads the shipped policy alone.
- Re-run `scripts/rosetta.sh path/to/rosetta_component.wasm` once so `.local/rosetta.sha256` exists.
- Admin → Providers (or `GET /api/v1/transforms/providers`) should show all three available.

For UI work without a backend, open `/demo/generated/` on the SPA dev server (fake API, every state, slow fake runs).

## 11. Publications

A publication folder holds real items or shortcuts to items elsewhere. A path through a folder shortcut resolves the same generated ids and bytes as a path through its target; traversal checks the reader's own target access and stops on cycles or after 32 hops. A path that ends at a shortcut names the shortcut itself. For references that survive a rename, start at the publication's id: `GET /api/v1/files/n/{folder_id}/{relative_path}` or `/dav/_id/{folder_id}/{relative_path}`. WebDAV follows folder shortcuts inside a frozen folder (`docs/api.md`, WebDAV).

**Sealing** (`POST /api/v1/nodes/{id}/seal`, admins or folder managers with `manage_transforms`) refuses every structural write inside the folder: new folders, uploads, new versions, rename, move, trash. Unsealing (`DELETE`) needs an admin in the web app. A sealed node reports `sealed: true`; the sealed folder adds `sealed_at` and `sealed_by` and its descendants `sealed_via` (`docs/api.md`, "Sealed folders"). In the web app the folder shows a lock and "Sealed <date> by <name>", and New folder, Upload, Rename, Move, Trash and version upload are absent.

**The manager's sequence.** Keep each publication of an item as its own folder (`chair/v1/`); a variant unchanged since the previous publication is a shortcut to that publication's variant folder; `current` is a shortcut to one publication. To publish:

1. create the publication folder and its contents;
2. seal it, so nothing is added while it is captured;
3. freeze it (`POST /api/v1/transforms/freezes` `{"folder_id":"…"}`), or both at once with "Seal and freeze" in the web app;
4. wait until the freeze is `ready` (`GET /api/v1/transforms/freezes/{id}`, or Admin → Freezes);
5. point `current` at it in place: `PUT /api/v1/nodes/{current}/target` `{"target_id":"…"}` (or "Change target…" on the shortcut in the web app). The shortcut keeps its id and name, and a reader of `current/…` gets the old publication or the new one, never nothing. The first time, create it (`POST /api/v1/nodes/{parent}/shortcuts` `{"target_id":"…","name":"current"}`). A `current` inside a sealed folder can't be re-pointed, so keep it in the unsealed folder above the publications.

To start the next publication from the last one, copy it (`POST /api/v1/nodes/{v2}/copy` `{"parent_id":"…","name":"v3"}`, or "Copy to…" in the web app): the copy is neither sealed nor frozen, shortcuts in it keep their targets, and generated folders and rules anchored inside aren't copied (`docs/api.md`, "Copy").

**Freezes.** Creating one needs Manager rank on the folder (or admin). `require_sealed` defaults to true (422 for an unsealed folder); "Freeze without sealing" in the web app passes false. It returns at once in `building`. Background work records every path to a folder below it (at most 100,000) and each item's source versions, settings and provider digests, including presets, concrete folder names already built and names found by probes; then missing outputs build. A freeze holds at most 50,000 outputs. Until it is `ready` the folder shows live results everywhere (HTTP, WebDAV, the mount, the web app), so move `current` only then. A second freeze of a folder with a building or ready one gives 409.

A freeze fails when an output can't be built, it passes a ceiling, it makes no progress for 24 hours (with the reason each unfinished folder waited) or its creator was removed. A failed freeze releases everything it holds, so the folder shows live results again; the record stays with its reasons and counts. The folder's managers can retry it (captured again from the start, with the retrier's access) or delete it; only an admin deletes a freeze that hasn't failed.

**Reading a publication.** Reads through a ready frozen folder use its captured results whatever later happens to sources, providers, bindings or the cache; reads through the live target use current inputs. A shortcut to a frozen folder (`current` → `v2`) serves that folder's frozen bytes. Access is still checked at read time on the frozen folder, the item and every recorded source, even after a source is trashed or purged; outputs made from a source purged out of a restricted folder are **locked**: only the frozen folder's managers and admins read them. The outermost ready frozen folder on the path that the reader can see applies; someone given only a folder below it gets an inner frozen folder they can see, or else live results, on every surface. The full rules are in `docs/api.md`, "Publication freezes".

**In the web app** a frozen folder shows a clock mark. Browsing into a shortcut-reached item keeps the publication in the address (`?publication=<frozen folder id>`), so its generated folders show frozen results, and the header says "Frozen copy from <publication>", dated by when the capture completed. While the freeze builds, the node carries `publication_state: "building"` and the page says "Freezing…" with live results; for a failed or deleted freeze, `"gone"`, and the page notes the frozen copy is no longer available. The mount follows the same rules (`docs/mount.md`, "Publications").

## 12. Recipes

Saved in the admin screens on the review copy and read back from the API (ids and timestamps left out). Each binding body works as `BindingIn` with `anchor_id` and `transform_id` added.

**Parameterised previews.** `Sandbox/examples/chairs/<chair>/source/maps/*.png` gets `preview-256` and `preview-1024`; `preview-640` opens by path; `preview-650` and `preview-4096` don't exist. Transform "Map previews":

```json
{"inputs":{"maps":{"match":"source/maps/*.png","min":1,"kind":"image"}},
 "nodes":[{"id":"resize","op":"magick.resize","settings":{"format":"jpg","max_px":1024},"in":{"in":{"input":"maps"}},"each":"maps"}],
 "outputs":[{"path":"{maps.stem}.jpg","from":{"node":"resize","port":"out"}}]}
```

Rule on `/Sandbox/examples/chairs`:

```json
{"pattern":"*","folder_name":"preview-{size}",
 "params":{"size":{"setting":"resize.max_px","min":64,"max":2048,"step":64,"presets":[256,1024]}},
 "build":["on_read"],"settings":{},"on_miss":"wait","wait_seconds":30,"keep_days":null,
 "outputs_public":false,"never_archive":false,"labels":{},"state":"on"}
```

**Video transcode and frames.** `Sandbox/examples/videos/clip/source/clip.mp4` gets `web-480/clip.mp4`, a job-class run with a percentage while it encodes. Transform "Web 480":

```json
{"inputs":{"video":{"match":"source/*.{mp4,mov,mkv,webm}","min":1,"kind":"video"}},
 "nodes":[{"id":"transcode","op":"ffmpeg.transcode","settings":{"crf":28,"container":"mp4","max_height":480,"audio_codec":"aac","video_codec":"h264"},"in":{"in":{"input":"video"}},"each":"video"}],
 "outputs":[{"path":"{video.stem}.mp4","from":{"node":"transcode","port":"out"}}]}
```

Its rule on `/Sandbox/examples/videos` is `{"pattern":"*","folder_name":"web-480"}` with the defaults above. `Sandbox/examples/frames/clip` uses a probed output: after one read its `frames/clip/` lists `frame_000001.jpg` to `frame_000004.jpg` for the 20 s clip. Its rule is `{"pattern":"*","folder_name":"frames"}`. Transform "Frames every 5 s":

```json
{"inputs":{"src":{"match":"source/*.{mp4,mov,mkv,webm}","min":1,"kind":"video"}},
 "nodes":[{"id":"names","op":"ffmpeg.frame_list","each":"src","settings":{"every_seconds":5,"format":"jpg"},"in":{"in":{"input":"src"}}},
          {"id":"frames","op":"ffmpeg.frames","each":"src","settings":{"every_seconds":5,"format":"jpg","max_px":640},"in":{"in":{"input":"src"}}}],
 "outputs":[{"path":"{src.stem}/","probe":{"node":"names","port":"list"},"from":{"node":"frames","port":"frames"}}]}
```

**Material library (Revit textures and a preview).** Not yet on the review copy: it needs a worker image with rosetta 519ec66 (section 8); the API side is covered by `TestGeneratedMaterialExportFolder` and `TestGeneratedMaterialFolderClash` with a stand-in provider. A library folder holds `<category>/<material>/<variant>/source/<name>.usdz`, one usd-toolbox material package per variant (its textures are inside it; `maps` below stays empty for those and only matters for a usda with loose maps). Each variant gets `revit-512/` and `revit-2048/` holding the files the component names (`base_color.jpg`, `revit-material.json`, and `glossiness.png`, `bump.png`, `cutout.png` when the material has those maps), any other size from 64 to 2048 in steps of 64 opens by path, and `preview/` holds `preview.jpg`, `swatch.jpg`, `preview-material.json`. Transform "Revit textures":

```json
{"inputs":{"pkg":{"match":"source/*.usdz","min":1,"max":1},"maps":{"match":"source/maps/*","min":0}},
 "nodes":[{"id":"names","op":"rosetta.material_files","settings":{"target":"revit"},
           "in":{"in":{"input":"pkg"},"deps":{"input":"maps"}}},
          {"id":"export","op":"rosetta.material_export","settings":{"target":"revit","max_px":512},
           "in":{"in":{"input":"pkg"},"deps":{"input":"maps"}}}],
 "outputs":[{"path":"","probe":{"node":"names","port":"list"},"from":{"node":"export","port":"files"}}]}
```

Rule on the library folder, bound three levels down:

```json
{"pattern":"*/*/*","folder_name":"revit-{size}",
 "params":{"size":{"setting":"export.max_px","min":64,"max":2048,"step":64,"presets":[512,2048]}},
 "build":["on_read"],"settings":{},"on_miss":"wait","wait_seconds":30,"keep_days":null,
 "outputs_public":false,"never_archive":false,"labels":{},"state":"on"}
```

Beside it, transform "Material preview" is the same graph with `"target":"preview"` on both nodes (only while the component advertises `materialExport.preview`), bound by a second rule on the library folder:

```json
{"pattern":"*/*/*","folder_name":"preview","params":{},
 "build":["on_read"],"settings":{},"on_miss":"wait","wait_seconds":30,"keep_days":null,
 "outputs_public":false,"never_archive":false,"labels":{},"state":"on"}
```

`preview.jpg` is a lit sphere capped at 1024 px whatever `max_px` is; `swatch.jpg` follows `max_px` (512 here). A `size` param works here too if swatch sizes are wanted.

**Editable maps.** Each variant's `maps/` holds the package's own texture maps, the highest tier of each textured slot byte for byte (`base_color.jpg`, `roughness.png`, `normal.png`, …, as stored), and `maps.json`, so people can open a map, edit it and save it back (section 13). It needs a component that advertises `materialExport.maps` (rosetta 278eab3 or later); against 519ec66 the transform is refused, since `maps` is not in the operations' `target` enum. Transform "Editable maps" is the "Revit textures" graph with `"target":"maps"` on both nodes and no `max_px` (the component ignores it, so a size would only make identical copies under other keys):

```json
{"inputs":{"pkg":{"match":"source/*.usdz","min":1,"max":1},"maps":{"match":"source/maps/*","min":0}},
 "nodes":[{"id":"names","op":"rosetta.material_files","settings":{"target":"maps"},
           "in":{"in":{"input":"pkg"},"deps":{"input":"maps"}}},
          {"id":"export","op":"rosetta.material_export","settings":{"target":"maps"},
           "in":{"in":{"input":"pkg"},"deps":{"input":"maps"}}}],
 "outputs":[{"path":"","probe":{"node":"names","port":"list"},"from":{"node":"export","port":"files"}}]}
```

Rule on the library folder, capturing saved images for the service that applies them (`<service>`: its service account id):

```json
{"pattern":"*/*/*","folder_name":"maps","params":{},
 "build":["on_read"],"settings":{},"on_miss":"wait","wait_seconds":30,"keep_days":null,
 "outputs_public":false,"never_archive":false,"labels":{},"state":"on",
 "write_back":{"mode":"capture","accept":["*.png","*.jpg","*.jpeg","*.exr","*.tif","*.tiff"],"service_id":"<service>"}}
```

`accept` takes images only: a save of `maps.json` is refused as before, and nothing is recorded for it. The default `max_bytes` (16 MiB a write) is below a large map (a 2500 px normal PNG is about 12 MB, an incompressible 4096 px one about 50 MB), so raise `max_bytes` (up to 256 MiB) and `quota_bytes` for libraries with 4K maps; an upload-API capture stays one PUT of at most 32 MiB, so big maps go back through WebDAV or the mount. The listing probe is a `listOnly` export (about 0.7 s, no files written); the export copies bytes, so it costs about the same as the probe plus the write (0.8 s for 22 MB of maps on this Mac).

**Revit material write-back.** The same `revit-{size}` rule as above, capturing a changed `revit-material.json` from the Revit add-in (the example in section 13):

```json
{"pattern":"*/*/*","folder_name":"revit-{size}",
 "params":{"size":{"setting":"export.max_px","min":64,"max":2048,"step":64,"presets":[512,2048]}},
 "build":["on_read"],"settings":{},"on_miss":"wait","wait_seconds":30,"keep_days":null,
 "outputs_public":false,"never_archive":false,"labels":{},"state":"on",
 "write_back":{"mode":"capture","accept":["revit-material.json"],"service_id":"<service>"}}
```

Writes of the textures (`base_color.jpg`, `bump.png`, …) are refused as before: they are resized derivatives, and the editable originals are under `maps/`.

The output is probed because the files exist only after the export runs and depend on the material (no `bump.png` without a bump map), so they can't be declared: a set port only takes a probed or open path, and declared paths have no "optional". Opening `revit-512/` runs only `material_files` (inline, reads the package); the first listing can be empty, later ones show the names. Reading a file runs the export at that size; reading one by path before anything listed the folder (`/files/n/{variant}/revit-512/base_color.jpg`, WebDAV) runs the probe first and waits for it per `on_miss`, then reads (a lookup such as `PROPFIND` or `resolve` waits at most 3 s, then says 404 until the probe is done). Once every file in it is built, the folder itself says `built`. The probe's key has `target` but no `max_px`, so every size shares one probe per variant and target. A file that is not a material package, a package with several materials, or one missing a texture fails that variant's folder with a 30-day back-off rather than retrying every few minutes; replacing the package, or Retry, tries again.

**Clash: existing plain folders win.** A real folder with the same name as a generated one wins and hides it. A library that already has plain `revit-512/` folders (made by hand) keeps showing those, and only `revit-2048/` and other sizes are generated; the generated `revit-512/` appears once the plain folder is deleted or renamed. Remove the old `revit-512` (and `preview`) folders before relying on the generated ones (`TestGeneratedMaterialFolderClash`).

**First listing cost.** Listing a variant's generated folder starts one inline probe (`rosetta.material_files`, a listOnly export: about 0.5 s on this Mac for the Claystone sample) for each target not yet probed; sizes share it. A client that walks every folder (WebDAV, the mount) starts one probe per variant per target on the first walk. Probes count against the reader's live-run cap like any read (`transform_live_run_limit`, 32 by default, checked in `checkReadBudget` for every new run a read starts, probes included): past 32 queued or running, further listings show the folder empty without starting anything, and a later listing tries again. A full revit export at 512 px took 0.7 to 1.1 s, at 2048 px 4.4 to 5.9 s, the preview 2.0 s. Memory grows with `max_px` (host child peak RSS, revit, this Mac, rosetta 519ec66, 30 MB Claystone sample): 254 MiB at 512, 528 MiB at 2048, 1472 MiB at 4096 uncapped; the preview stays near 585 MiB at any size (its sphere is at most 1024 px). With `DRIVE_WORKER_MODEL_MEMORY_MB=1024` (the 1 GiB a provider process gets in production; the default is 2048), revit exports at 2560 px and above abort (an ordinary failure that would retry and abort again), so the operation schema stops at 2048. Without the probe, `{"path":"*","from":{"node":"export","port":"files"}}` (an open output, drop the `names` node) also validates: nothing runs on listing, and the folder stays empty until a build ("Generate all", or `"build":["on_read","on_source_change","on_binding_change"]` to build the presets in the background). A plain `"path":""` without a probe is refused ("a set output requires a probed or open member path").

**Material library, ImageMagick only.** Base colour at 512 px JPEG and glossiness as inverted roughness, no bump, for a library whose maps are `source/maps/base_color.*` and `source/maps/roughness.*`:

```json
{"inputs":{"base":{"match":"source/maps/base_color.*","min":1,"max":1,"kind":"image"},
           "rough_png":{"match":"source/maps/roughness.png","min":0,"kind":"image"},
           "rough_jpg":{"match":"source/maps/roughness.{jpg,jpeg}","min":0,"kind":"image"}},
 "nodes":[{"id":"base","op":"magick.resize","settings":{"format":"jpg","max_px":512},"in":{"in":{"input":"base"}}},
          {"id":"gloss_png","op":"magick.negate","each":"rough_png","settings":{"format":"png","max_px":512},"in":{"in":{"input":"rough_png"}}},
          {"id":"gloss_jpg","op":"magick.negate","each":"rough_jpg","settings":{"format":"jpg","max_px":512},"in":{"in":{"input":"rough_jpg"}}}],
 "outputs":[{"path":"base_color.jpg","from":{"node":"base","port":"out"}},
            {"path":"glossiness.{rough_png.ext}","from":{"node":"gloss_png","port":"out"}},
            {"path":"glossiness.{rough_jpg.ext}","from":{"node":"gloss_jpg","port":"out"}}]}
```

A variant without a roughness map gets `base_color.jpg` alone; one with `roughness.jpg` gets `glossiness.jpg`. What the engine does when a map a node needs is absent:

- Input with `min: 1` (a required map): the variant isn't an item for that rule, so its **whole generated folder is absent**, base colour included (binding preview lists it under `failures`: "matched 0 files, minimum is 1"). This is the case to avoid for a map most variants lack.
- Input with `min: 0, max: 1` wired straight to a node: the variant is an item but its plan fails, so the folder is listed **empty and failed** ("This folder's rule doesn't fit these files"; managers see "requires one file, got 0").
- Input as a set (`min: 0`, no `max`) with `each`: the step and its output **simply don't exist** for that variant, which is what the recipe above uses. The cost: a fanned-out output must name a variable of that input, so a fixed `glossiness.png` is written as `glossiness.{rough_png.ext}` over a match that pins the extension (one input per extension; an extension's case is kept, so `roughness.PNG` gives `glossiness.PNG`).

The smallest engine change for a fixed name would let `each` take an input with `max: 1` (probe.go refuses it: "each requires an input set") and not require a template variable for such an input (validate.go, the `required` loop); planning already handles zero or one element. The web app's port (`web/src/lib/transformValidate.ts`) and `testdata/canvas_parity.json` would change with it. Not built.

**Publication with a freeze.** `Sandbox/examples/publications/chair` holds `v1/` (variants `red/` and `blue/`), `v2/` (`blue/` changed, `red` a shortcut to `v1/red`) and `current`, a shortcut to `v2`. Both versions are sealed and frozen. Rule on `/Sandbox/examples/publications/chair`, reusing "Map previews" at 512 px:

```json
{"pattern":"*/*","folder_name":"preview","params":{},"build":["on_read"],
 "settings":{"resize":{"max_px":512}},"on_miss":"wait","wait_seconds":30,"keep_days":null,
 "outputs_public":false,"never_archive":false,"labels":{},"state":"on"}
```

```sh
V2=$(api "$DRIVE/api/v1/resolve?path=/Sandbox/examples/publications/chair/v2" | jq -r .id)
api -X POST "$DRIVE/api/v1/nodes/$V2/seal"
api -X POST "$DRIVE/api/v1/transforms/freezes" -d '{"folder_id":"'$V2'","require_sealed":true}'
api "$DRIVE/api/v1/transforms/freezes/<freeze id>"
# {"id":"…","folder_id":"…","state":"ready","folder_path":"/Sandbox/examples/publications/chair/v2",
#  "created_by":{"id":"…","name":"Harrison (admin)"},"created_at":"…","captured":true,"captured_at":"…",
#  "built":3,"total":3,"failed":0,"failures":[]}
CUR=$(api "$DRIVE/api/v1/resolve?path=/Sandbox/examples/publications/chair/current" | jq -r .id)
api -X PUT "$DRIVE/api/v1/nodes/$CUR/target" -d '{"target_id":"'$V2'"}'
```

`current/blue/preview/base2.jpg` then serves `v2`'s frozen bytes, `v1/blue/preview/base2.jpg` keeps `v1`'s, and changing the rule's `max_px` changes neither.

## 13. Write-backs

A generated folder can catch writes and pass them on as signals. The material library's `revit-2048/` is the example. The Revit add-in saves a changed `revit-material.json` there. The drive records it, and the library service reads the record and updates the USD source. The next build then carries the change.

**Model.** The generated folder never changes. A write never makes a row in `nodes`, and the next read still returns the generated file. The source stays the only truth. The drive never interprets a write: it records who wrote what, where and how, keeps the bytes if the rule asks, and leaves the rest to a consumer.

**Policy.** `write_back` on a binding (PUT/POST `/api/v1/transforms/bindings`):

| Field | Default | Meaning |
| --- | --- | --- |
| `mode` | `refuse` | `refuse`: today's behaviour; nothing is recorded. `signal`: still refused, but recorded without bytes (size and sha256 only). `capture`: the bytes go to a holding area and the write is recorded. |
| `accept` | `["**"]` | Globs relative to the generated folder (`*` within a name, `**` any depth, `{a,b}`). At most 32, each up to 256 bytes. Other paths are refused as before. |
| `max_bytes` | 16 MiB | Per write. 1 B to 256 MiB. |
| `keep_days` | 30 | 1 to 365. When unhandled events expire, and how long handled ones (and their bytes) are kept. |
| `quota_bytes` | 1 GiB | Captured bytes the rule may hold. At least `max_bytes`, at most 64 GiB. |
| `service_id` | null | A service account whose tokens may read and resolve this rule's write-backs. Only admins can set or change it. It must be a service account (422 `write_back.service_id` otherwise). |

Problems come back at `write_back.<field>` (422). A rule stored before write-backs reads as `refuse`. A PUT without `write_back` keeps the rule's policy. Changing the policy never rebuilds anything.

**Who may write back.** Only someone who can add files to the item (contributor or above; not when sealed) and can see the generated folder. The rule must be on. Share links, read-only tokens, frozen copies, people whose writes are paused, and a trashed item never qualify. The generated folder itself can't be renamed, deleted or replaced. Everyone else gets today's 403, and nothing is recorded.

**Events** (`transform_writebacks`): `op` is `put`, `delete`, `mkdir` or `move` (with `destination`). Each also has `surface` (`api`, `upload`, `webdav`, `mount`), the actor, `size`, `sha256`, `mime`, `base_sha256` (the built generated file's hash, when there was one) and `has_content`. States:

- `new`, then `claimed` (by a consumer, for a while), then `applied` or `rejected`.
- `expired`: unhandled for `keep_days`.
- `superseded`: replaced by a newer write (below).

Each recorded write also adds `transform.write_back` to the item's activity. Its data is `write_back_id`, `binding_id`, `generated_id` (the folder), `op`, `surface`, `mode` and `bytes`. It names no path, and it shows only to people who can see the item's activity.

**Noise.**

- **Junk is never recorded.** The OS and app junk list (`.DS_Store`, `._*`, `Thumbs.db`, `desktop.ini`, `$RECYCLE.BIN`, `.Trash-*` and the rest) lives in one place: `api/internal/core/writeback_noise.go`. WebDAV answers junk as if it were stored. The API refuses it as before.
- **Temporary names are never recorded.** These are `~$x`, `.~lock.*`, `*.tmp`, `*.swp`, `*.part`, `.goutputstream-*`, macOS `*.sb-xxxxxxxx-xxxxxx`, macOS's `(A Document Being Saved By …)` folder and everything inside it, and the like (same file). WebDAV holds them for their writer. Renaming one to a real name records one put with its bytes.
- **Unchanged writes are dropped.** A put whose bytes equal the built generated file records nothing.
- **Repeats collapse.** The same person writing the same path, operation and bytes within 2 minutes adds one to the first event's `repeats`.
- **Newer writes supersede.** A newer write by the same person to the same path supersedes their older `new` events there. That includes a delete after a move. The superseded bytes are deleted at once.
- **Limits.** 60 writes per person per minute (recorded writes and bodies started), and 600 recorded per rule, give 429. So does a fifth body on its way in from one person at once, across all rules (WebDAV PUTs being read, and upload tickets started in the last 10 minutes and not yet completed or cancelled: an abandoned ticket stops blocking its person then, though its bytes hold quota until its URL expires). A rule holding 10,000 unhandled (`new` or `claimed`) events, or a write past `quota_bytes` or `max_bytes`, gives 413 over the API and 507 over WebDAV. Each comes with a plain message.
- **Bodies in flight count.** A body is admitted before its first byte is read, and from then on counts against `quota_bytes` at its declared length (`max_bytes` when unknown) until its bytes are in. Admission and the quota check are one step per rule, so concurrent writers can't overshoot. `max_bytes` is enforced as the body arrives (`Content-Length` up front when sent): a longer body is refused, never recorded, with a signal as with a capture. Bodies are streamed to storage a part at a time, at most six at once per API process, so a flood of writes costs at most ~192 MiB of memory and never holds up ordinary saves. A WebDAV body that sends nothing for 30 seconds, or takes longer than 2 minutes (or `max_bytes` at 64 KiB/s, if longer), is cut off with 408 and its slot and reservation given back. Ordinary saves keep their own timeouts.

**What each client sees.** The header `X-Drive-Write-Back: signal|capture` marks an answer that write-backs handled.

| Client | `signal` | `capture` |
| --- | --- | --- |
| Web app | Today's read-only folder. | The open folder offers "Suggest a change" and takes drops, worded as suggested changes sent for processing; the files shown stay the generated ones. Files only: dropped folders are skipped, and an existing name goes as a new version. The folder note adds "takes suggested changes". |
| Upload API (`/api/v1/uploads`) | 403 `generated_write_recorded` at the ticket. | A single signed PUT (at most 32 MiB, or `max_bytes` if lower). The ticket holds its room for as long as its URL lasts (1 hour); cancelling it (`DELETE /uploads/{id}`) gives the room back, and completing it later answers 410. Complete answers 200 with the entry written to and a `write_back` marker. An empty file is refused as before (403), with any mode. |
| JSON API: new folder, rename/move within the folder, trash | 403 `generated_write_recorded`, with `write_back` in the body. | 202 `{"write_back": {...}}`. |
| Finder (WebDAV) | The save fails with 403. Locks, empty files and temporary files succeed and are not recorded. | The save succeeds; its writer sees what they saved for a while ("What a writer sees" below). |
| Office / Explorer (WebDAV) | The final rename or PUT fails with 403. | The save succeeds as one recorded put; as Finder. |
| Drive mount app | Saving uses the upload API: 403 as above. | As the upload API, with `surface: "mount"`. |

The mount's listings carry the `write_back` hint (`docs/mount.md`). Entries stay `writable: false`.

With `refuse`, every client gets exactly what it got before write-backs.

**WebDAV save sequences.** Each of these records exactly one event (tested in `api/internal/e2e/transforms_writeback_test.go` and `transforms_writeback_clients_test.go`):

- **Finder copy:** `._x` PUT (discarded), then LOCK (201, a placeholder), PROPFIND, a zero-byte PUT, PROPPATCH, the real chunked PUT, PROPPATCH, a LOCK refresh, UNLOCK.
- **macOS safe-save:** a PUT of `a.txt.sb-…`, then a MOVE over `a.txt`.
- **macOS file coordination** (TextEdit and other document apps on a WebDAV volume): MKCOL `(A Document Being Saved By TextEdit)`, PUT `a.txt` inside it, MOVE it over `a.txt`, DELETE the folder. Only the put of `a.txt` is recorded.
- **Office:** LOCK and PUT of `~$a.txt`, then PUT `~WRD0001.tmp` and PROPPATCH. Then MOVE `a.txt` → `~WRL0002.tmp` (held, nothing recorded; `a.txt` is now free for the writer) and MOVE `~WRD0001.tmp` → `a.txt`, with `Overwrite: T` or `F` (201, recorded). Finally DELETE both temporaries.
- **Explorer new file:** a zero-byte PUT, then the real PUT.

The per-method table is in `docs/api.md` ("WebDAV").

**What a writer sees.** For a while after a write, its writer's WebDAV client (and no one else's) sees the folder as a normal server would show it, so that it neither loses what it saved nor decides someone else changed the file:

| After | They see, by name and in listings | For |
| --- | --- | --- |
| A captured put (new name or over a generated file) | The bytes they saved, with their length and one ETag `"wb-…"` everywhere: the PUT or MOVE answer, PROPFIND, GET and HEAD, `If-None-Match` (304) and `If-Match` on the next save (412 when stale). A save over it replaces it. | 10 minutes, kept alive by the client's LOCK refreshes (an open document) up to 8 hours |
| A LOCK or empty PUT of a new name | An empty file | 10 minutes |
| A temporary file | The file (its bytes for a capture, empty for a signal) | 15 minutes |
| A new folder (also a temporary one) | The folder, listing what they put in it | 15 minutes |
| A recorded rename or delete of a generated name | The name missing (404) | 10 minutes |
| Moving a generated name to a temporary name (an app's save under way) | The name missing, so the rename onto it that follows works even with `Overwrite: F`. Shown again at once if that rename fails, or when the temporary is renamed back | 2 minutes |

This is `capture` only. Under `signal` nothing is ever accepted, so nothing is hidden or shown changed: the original stays in place throughout a save that ends refused. Only folders whose rule takes the reader's write-backs ever look for held entries; others cost no query. Then the generated folder shows through again. What isn't handled:

- When that time runs out the generated file is back, with its own length and ETag. An editor still holding the document open after 8 hours, or one that doesn't refresh its lock, may then report that the file changed on the server, which is true: the save was sent, not kept.
- A renamed generated file reads as empty to its writer under its new name (the rename is recorded; the bytes stay at the old name for everyone).
- The temporary name a generated file was moved to (Office's `~WRL0002.tmp`) reads as empty, not as the original.
- A held folder's contents don't follow it when it is renamed (they expire).
- None of this is checked against a real Finder, Word or Explorer: only against the request sequences above, recorded from those clients.

**Storage and reaping.** Captured bytes are stored under `writebacks/<id>` in the object store. A held row is recorded before any byte is written, so a crash leaves something the reaper can find. The job runner's housekeeping:

- puts claims that ran out back to `new`;
- deletes held entries past their time, aborting the multipart upload of a body whose process stopped mid-way (its id is kept on the row);
- deletes the bytes of superseded events, and of events past their `expires_at`;
- makes unhandled events past `keep_days` `expired`, and keeps them `keep_days` more as a record;
- deletes terminal rows once they are due (superseded rows after a day);
- touches nothing of an event under a live claim (its consumer may be reading the bytes) until the claim ends.

Resolving sets `expires_at` to now + `keep_days`. Deleting a rule leaves its events without a binding, and the next pass deletes their bytes and rows. A trashed item keeps its events until they are due. A purged item's events and bytes go on the next pass.

**Consumer loop** (a service token named in `service_id`; the API is in `docs/api.md`):

```sh
after=0
while :; do
  page=$(api "$DRIVE/api/v1/transforms/writebacks?binding_id=$RULE&state=open&after=$after&wait=25")
  after=$(jq -r .next <<<"$page")
  for id in $(jq -r '.items[] | select(.state=="new") | .id' <<<"$page"); do
    api -X POST "$DRIVE/api/v1/transforms/writebacks/$id/claim" -d '{"seconds":300}' || continue  # 409: someone else has it
    api "$DRIVE/api/v1/transforms/writebacks/$id/content" -o change.json                        # capture only
    if apply_to_usd change.json; then
      api -X POST "$DRIVE/api/v1/transforms/writebacks/$id/resolve" -d '{"state":"applied","note":"USD updated","result":{"commit":"…"}}'
    else
      api -X POST "$DRIVE/api/v1/transforms/writebacks/$id/resolve" -d '{"state":"rejected","note":"not a material file"}'
    fi
  done
done
```

The feed is ordered by `seq`; its guarantee is in `docs/api.md` ("Write-backs", "The feed"): a consumer following `next` sees every event at least once, and again whenever it becomes `new` again. A consumer that stops mid-claim loses nothing: the claim runs out, the event is `new` again, and it comes back later in the feed.

**Calls made** (decided while building; check these):

- Two states the brief didn't name: `superseded` (with `superseded_by`) for a write replaced by a newer one, and the `repeats` counter.
- `quota_bytes` is a policy field, so the 1 GiB per-rule quota can change per rule.
- The JSON API answers a captured mkdir, rename or trash with 202, not 201 or 204: nothing was created or changed.
- A signal whose bytes equal the generated file answers the plain refusal (no `generated_write_recorded`), since nothing was recorded.
- Zero-byte files are never recorded. Clients write them before the real bytes.
- Superseding is by path: a later delete supersedes an earlier move or put of the same path by the same person.
- `item_path` in the feed appears only for readers who can read the item. A service sees the ids.
- Upload-API capture is one signed PUT of at most 32 MiB. WebDAV streams up to `max_bytes`.
- Temporary names over the JSON API are refused as before. Only WebDAV holds them.
- A transform manager sees nothing of an event on an item they can't read (not hidden fields: the whole event, and its bytes), even under an anchor they can read. Admins and the rule's service see every event of the rule.

## 14. Not built

- Write-backs: Windows Explorer and Office over WebDAV are checked against the request sequences in the e2e tests, not on Windows. The mount clients don't send write-backs yet. The web pieces (rule form section, "Changes people sent" list, suggest-a-change drop) are covered by unit tests only, not tried in a browser.

- Material export from a loose `material.usda` with its `textures/` beside it: rosetta 519ec66 reads those textures as empty; a usdz works (`tests/test_material_component.py`, run against a real component given in `DRIVE_TEST_ROSETTA_MATERIAL_WASM`).
- A node editor (a drawn graph); the transform editor is a form and a JSON tab.
- The desktop mount clients (Windows and macOS); the mount surface is built (`docs/mount.md`).
- Verification of generated folders and estimated sizes on Windows (WebDAV and the mount); macOS Finder over WebDAV is checked.
- Matching source versions by content hash: identical bytes under a new version rebuild.
- Search, share links, tags, copy and move on generated entries.
- The design lets anyone who reads all inputs and manages the binding set `outputs_public`; the code allows admins only.
