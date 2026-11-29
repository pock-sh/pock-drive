# Drive point clouds

Browser-only E57, LAS, LAZ, COPC and PLY, with bounded Gaussian splats through
`loadSplats`. Static HTTP with single Range support is enough. No drive Python
worker, server decoder or precomputation is needed. This localhost bench reads
corpus files in place; no source files or client screenshots enter commits.

## Reproduce

From this worktree root, with Node 26 and the installed Playwright browser:

```sh
npm ci --prefix web
export PC_CORPUS="$HOME/pock-pointcloud-corpus"
export CARGO_BUILD_JOBS=4
npm run typecheck --prefix web
NODE_OPTIONS=--no-experimental-webstorage npm test --prefix web -- --maxWorkers=1
npm run build --prefix web
npm run bench:pointcloud --prefix web -- --smoke --backend=webgpu
npm run bench:pointcloud --prefix web -- --smoke --backend=webgl2
npm run bench:pointcloud --prefix web -- --io-smoke --backend=webgpu
npm run bench:pointcloud --prefix web -- --measure --backend=webgl2
```

Bench commands build an isolated entry using
the actual PointCloudViewer, start localhost Vite preview with Range support, print
JSON, and close the browser/server. `--dev` exercises development asset URLs;
`--serve` leaves the page open for manual inspection. `--offscreen` is an optional
render-target diagnostic, not the normal canvas smoke. `--orbit=1000` adds orbit
FPS to a measurement; smoke always checks pixels, orbit, controls and disposal.

The default launch uses Playwright's **headless shell**, with explicit SwiftShader:
`--use-angle=swiftshader --use-webgpu-adapter=swiftshader --enable-unsafe-swiftshader
--enable-features=Vulkan --disable-vulkan-surface --use-vulkan=swiftshader`.
`--shell` remains accepted for older commands; `--fullChrome` explicitly selects
full headless Chromium for launch diagnostics. `CHROMIUM_EXECUTABLE` overrides the
binary. Each opening records the actual selected device/ANGLE adapter in its run.

The coordinator can use the AMD Radeon 890M, with the Vulkan loader pinned to RADV:

```sh
VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json npm run bench:pointcloud --prefix web -- --smoke --backend=webgpu --hardware
VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json npm run bench:pointcloud --prefix web -- --measure --backend=webgpu --hardware --canvas=1280x720
```

`--hardware` uses the headless shell and `--enable-unsafe-webgpu
--enable-features=Vulkan --use-angle=vulkan --ignore-gpu-blocklist
--disable-gpu-vsync --disable-frame-rate-limit`, matching pointcloud-web's bench.
The sandbox has no `/dev/dri`; this agent's measurements use SwiftShader. The RTX
remains reserved for the VM.

## Canvas diagnosis (coordinator review)

The earlier claim that the failure was specific to SwiftShader was incorrect.
The failing launch omitted Vulkan flags for hardware and defaulted to full
Chromium. Controlled software comparisons with the instrumented viewer found:

- Headless shell with the Vulkan flags: actual WebGPU canvas pixels pass, with
  on-demand rendering and no early effect cleanup or renderer disposal.
- Full Chromium with the same software flags: zero foreground pixels.
- Headless shell without the Vulkan flags: device lost, `reason: unknown`,
  `A valid external Instance reference no longer exists`, before any cleanup.
- Restoring the old requestDevice wrapper still passes with the correct launch;
  it was not the cause. It has been removed; adapter data now comes from the
  renderer's actual device, without intercepting device creation.

No adapter-name or device-loss WebGL2 retry remains in PointCloudViewer. The normal
three WebGL2 fallback when WebGPU initialization is unavailable remains. Explicit
WebGPU smokes reject that fallback. Every run records lifecycle events and
`deviceLost: { reason, message, atMs, afterDispose }`; an unexpected loss also
appears in `failure.message` and the console. Intentional teardown is distinguished.

## Counts, viewport and timings

The default browser viewport is **900×700**, with an actual **884×455** canvas
at DPR 1. `--canvas=1280x720` makes the canvas exactly 1280×720; the browser viewport
is 1280×880 to leave room for bench controls. Both sizes are recorded separately.

For Union Station (6,356,395 source points), desktop `planPointCloud` selects
`sample`, **maxPoints 3,000,000**. The 384 MiB decode allowance divided by 128
estimated bytes/point allows 3,145,728, so the desktop default of 3M is the tighter
limit. The pinned E57 decoder uses stride `ceil(6,356,395 / 3,000,000) = 3` and
retains **2,118,799** points. This is verified by summing the already-decoded flat
source's additive octree metadata, without fetching point buffers.

**158,900 is the visible LOD at 884×455, not the retained sample.** Selection stops
when projected node spacing is at most two pixels (pointcloud-three's default).
Viewport, framing, camera angle and the sampled octree therefore affect visible
counts. The library's bench may also use an unsampled source unless `maxPoints`
is supplied. COPC metadata is never walked for a total retained count: doing so
would defeat its on-demand hierarchy loading.

`window.__driveViewer.runs` stores live openings:

- `pointBudget` / `plan.maxPoints`: decode/resident limit; `retainedPoints`: flat
  source points after sampling; `points`: currently drawn LOD;
  `summary.pointCount`: original source total.
- `probeMs`: header sniff and metadata probe. `firstPointsMs`: first frame submission
  with points, including progressive previews. `openMs`: source ready.
- `completeMs`: initial framed view has points and empty queues for five frames;
  this is not a full COPC download or a GPU fence completion time.
- `bytesFetched`: consumed source-body bytes, including sniffing and rejected
  reads, excluding JS and WASM assets. Cancelled responses may send more than
  the browser consumes. `serverAtComplete` independently counts served data bodies.
- `peakWasmBytes`: WASM capacity, not browser RSS. `orbit(ms)` returns submitted FPS.

Default measurement paths are `~/pointcloud-samples/autzen-copc/autzen-classified.copc.laz`
and `~/pointcloud-samples/union-station-e57/Union_Station.e57`; `PC_AUTZEN` / `PC_E57`
override them. `--start=1 --limit=2` selects just Union Station.

## Integration and limits

Unmodified default tarballs are SHA-256 pinned in `web/vendor/pointcloud-web/PROVENANCE.json`,
with MIT/Apache-2.0 notices inside. G-PCC stays disabled. The progressive view is
adapted from the library React example. Original content URLs retain version
parameters. Drive's resolver uses `signedFetch` to obtain one signed URL per open,
renewing on 403 or expiry. Node reads go straight to that URL. A 206 with a
CORS-hidden Content-Range is accepted only when its body matches the requested
length (or the final remaining length from drive metadata). An invalid range or
200 response is cancelled, then fetched whole once if it fits the 384 MiB byte
budget. Otherwise the worker picture remains, with a reason. Runs record
`rangeMode`: `range`, `range-unverified`, `whole`, or `refused`.

`--io-smoke` covers a real 302 to a second localhost origin exposing only ETag,
plus Range-disabled responses under and over budget. It checks one signing/audit
request per opening, points drawn for both readable paths, and no reader/whole
GET for the oversized refusal. No library IO validation has been weakened.

The 1 GiB target uses a 384 MiB decoded allowance, 128 estimated bytes per point,
3M desktop / 1M small-device resident points, one worker, two concurrent node loads,
and one upload per frame. This is not a measured 1 GiB RSS guarantee. Flat files
above 1M points ask if they fit or sample if they exceed the limit. COPC is not
rejected by total file bytes when ranges work. The small details pane retains its
worker preview image, falling back to its thumbnail/icon. Large Preview opens
natively without waiting for a worker; failures restore the worker image and
reason. PLY headers declaring nonzero faces select the existing worker GLB/model
path; zero-face and vertex-only PLY remain point clouds.

Settings rebuilds are debounced for 200 ms. Known probe bounds are framed once;
unknown bounds may be reframed after decoding only before the user moves the
camera. EDL is allocated only for points. Animation callbacks stop when settled,
and wake on controls, resize, settings, progress or source completion. Smoke
asserts stable `animationTicks` while idle, then exercises orbit and settings.

Splats have no LOD sampler: over 32 MiB or 250K splats remains a download, with a
reason. Expanded gzip SPZ is capped before loading. Smoke fixtures cover SH0,
SPZ v2 and KSPLAT v0.1, not large/high-SH performance.

`results-software.json` preserves the original full-Chromium results from ed47c30.
Its WebGPU canvas diagnosis is superseded by the controlled comparisons above.

## Review validation after rebase

Rebased only the point-cloud commits onto `origin/main` (`e66aec8`); the older
rosetta/MDL commits are already included in merged #62 and were not replayed.
Post-rebase typecheck passed, Vitest passed **551 tests / 57 files** with one worker
(47.37 s), and the production build passed (1m 1s). Vite reported the existing
large chunks and absent optional, disabled G-PCC URL.

Actual-canvas smoke passes **9/9 WebGPU and 9/9 WebGL2** in the headless shell on
SwiftShader, covering public COPC/LAS/LAZ/E57/PLY and four splat encodings. Every
case closes its workers; WebGPU additionally asserts that the device is destroyed
only after unmount. The normal WebGPU path is enabled, without an adapter-name gate.

The E57 viewport comparison, both on **ANGLE SwiftShader / WebGL2**, is:

| Canvas, DPR 1 | Plan limit | Retained | Visible LOD | Probe ms | First points ms | Complete ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 884×455 | 3,000,000 | 2,118,799 | 158,900 | 138.9 | 597.9 | 5,456.3 |
| 1280×720 | 3,000,000 | 2,118,799 | 973,937 | 181.3 | 803.4 | 7,225.6 |

Both fetched 122,813,536 bytes and used a WASM high-water capacity of 189,726,720
bytes. The viewport change alone crosses several octree refinement thresholds;
the visible count is not a linear fraction of the retained count. Upstream's
initial camera orientation also differs from this viewer's, so a matched canvas
size alone does not make its ~515k reference count directly comparable.

[Review evidence and run records](results-review.json) includes adapter, launch
flags, canvas/browser dimensions, plan, retained and visible counts, failures,
and worker/device teardown. Measurements are software-only, not Radeon timings.

## Shared-file audit against origin/main

Every changed line in the coordinator-owned files, using post-rebase numbering:

- `src/components/Preview.tsx`: 25 lazy import; 116 comment; 117 derivative bypass;
  155 dispatch case; 156 point-cloud preview wrapper (details, native and fallback).
- `src/lib/format.ts`: 98 pointcloud kind; 114 extension kinds; 150 kind label;
  157 format labels; 174 preview type; 180 routing.
- `src/lib/viewer.ts`: 118 native-run comment; 135 point-field documentation;
  136 format; 137 points; 138 pointBudget; 139 sampled; 140 firstPointsMs;
  141 probeMs; 142 bytesFetched.
- `src/lib/preview.ts`: 8 Renderer union.
- `package.json`: 13 comma; 14 bench script; 25 pointcloud-three dependency;
  26 pointcloud-web dependency; 43 Playwright dev dependency.

`ModelViewer.tsx` is unchanged against main. Additional existing-file changes are
the generated dependency lock, `vite.config.ts:191` (dependency exclusions),
`FileIcon.tsx:19` (point-cloud glyph), and the point-cloud pin tests in `Places.test.tsx`.


The final normal automatic Preview smoke also selects **WebGPU**, draws the public
COPC, and closes its device/workers. Additional headless-shell **SwiftShader WebGPU**
measurements at a 1280×720 canvas (browser 1280×880, DPR 1; no orbit) completed:

| Source | Probe ms | First points ms | Complete ms | Visible points | Retained points | Fetched bytes |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| autzen-classified.copc.laz | 54.2 | 394.8 | 67,395.3 | 577,637 | streamed | 7,160,906 |
| Union_Station.e57 | 72.7 | 382.4 | 261,457.2 | 973,937 | 2118799 | 122,813,536 |

Both runs terminated two workers and destroyed the device after unmount. These
large software WebGPU views settled much more slowly than the WebGL2 comparison;
use the documented RADV command for Radeon performance. No hardware speed is
claimed from these measurements.


## PR #75 review fixes

All ten review items are addressed on `viewer/pointclouds`; no push is performed
by this agent. The prod workaround belongs to drive's IO, not the vendored library.

| Item | Commit | Regression coverage |
| --- | --- | --- |
| 1. CORS / no Range | `7b5721a`, `a8e55cb` | `pointcloudIO.test.ts`: hidden/final ranges, mismatches, bounded whole reads, refusal, stale metadata and concurrent reads; `--io-smoke`: actual cross-origin 302 with ETag-only CORS, under/over-budget 200 hosts |
| 2. Signed URL reuse | `943a1dd` | `pointcloudIO.test.ts`: 12 node reads resolve once; 403 re-signs; bench asserts one signing/audit request |
| 3. Derived images | `42ef074` | `PointCloudPreview.test.tsx`: details image, native failure image/reason, worker-independent native open; `PointCloudViewer.test.tsx`: renderer and decode failure callbacks |
| 4. Settings debounce | `e7e95d3` | `PointCloudViewer.test.tsx`: slider/colour coalescing and unmount cancellation; smoke changes settings then draws again |
| 5. Camera preservation | `2716b0a` | `PointCloudViewer.test.tsx`: known/unknown bounds × user interaction |
| 6. Mesh PLY | `0f5ef11` | `pointcloud.test.ts`: positive and zero face counts; `PointCloudPreview.test.tsx`: worker GLB handoff |
| 7. Independent file kind | `d0ebacb` | `Places.test.tsx`: seven point-cloud extensions do not query model derivatives or show model placement controls |
| 8. Points-only EDL | `42d9818` | `PointCloudViewer.test.tsx`: EDL/pipeline allocation for LAS versus splats; splat canvas smokes on both backends |
| 9. Idle scheduler | `230f486` | `PointCloudViewer.test.tsx`: idle stop, controls/settings/progress/completion wake; smoke asserts stable animation callbacks while idle |
| 10. Renderer guard | `fae1702` | `PointCloudViewer.test.tsx`: await initialization, unmount during initialization without render and with disposal |

The only model-kind consumers are the format mapping, the exhaustive FileIcon
map, and Places' `useModelCopy` gate. The latter now rejects point clouds naturally;
no Places production-code change is needed. Derivative records with `kind: model`
remain GLB records and are unchanged.


Final review validation at `5b523de`: typecheck passed; **586 tests in 59 files**
passed with `--maxWorkers=1` (52.89 s); production build passed (1m 34s).
Build warnings remain the existing large chunks and absent optional, disabled
G-PCC URL. Actual-canvas smoke passed **9/9 WebGPU and 9/9 WebGL2**, and IO smoke
passed **4/4 on each backend** (normal Range, ETag-only CORS, whole, refused).
All used **SwiftShader software**, Chromium headless shell **156.0.8078.4**.
Worker counts return to zero; WebGPU devices are destroyed only after unmount.
Idle callbacks stop, and controls/settings restart drawing. Refused opens create
no worker and perform no whole-file GET. The IO-only final rerun and normal
smokes include the stale-metadata/concurrent-range follow-up.

[PR #75 validation records](results-pr75.json) contain the commands, adapter,
viewport, points, range modes, request counts, pixels and teardown evidence.
Run the commands under Reproduce; `--io-smoke` accepts either backend just like
`--smoke`. The earlier large-file timing tables remain historical measurements;
these review checks use public corpus files and synthetic splats only.
