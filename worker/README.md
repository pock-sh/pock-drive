# drive-worker

The Python content worker for pock-drive. It serves no HTTP traffic; the Go API
owns all of that. It claims `extract` and `embed` jobs from the Postgres `jobs`
table, reads file contents from S3, and writes back `chunks`, `derivatives`,
`versions.sha256` and `file.indexed` events.

## Pipeline

1. **extract** `{"version_id"}`: skipped (job marked done) if the version isn't
   `ready` or the node is trashed. Otherwise it streams `versions.object_key`
   from S3, computing sha256 as it reads (written if `versions.sha256` is NULL),
   and replaces the version's `chunks` (so re-runs are idempotent):
   - text, markdown, csv, json, source code: ~1,200-char passages with 150-char overlap, `locator {"char": n}`
   - PDF: page text, `locator {"page": n}` (plus `"char"` when one page needs several passages)
   - docx paragraphs and tables `{"paragraph": i}`, xlsx `{"sheet", "row"}` (passage starts with `Sheet: <name>`), pptx text + notes `{"slide": n}`
   - images (jpeg/png/webp/gif/bmp/tiff/HEIC): one `modality='image'` chunk whose content is the filename, plus the words in it (tesseract) as a text chunk `{"ocr": true}` when it has some
   - scanned PDF pages (under 80 characters of text, with a picture): OCR text `{"page": n, "ocr": true}`
   - DXF (and DWG, after conversion, in the preview step): title-block attributes, text, dimensions, layers and block counts `{"section": …}`; IFC: project/site/building and address, storeys, spaces, zones, door/window types with counts, materials, text properties `{"section": …}`
   - legacy and open Office (doc/xls/ppt, odt/ods/odp, rtf): converted to OOXML by headless LibreOffice, then read as docx/xlsx/pptx; Pages/Numbers/Keynote: the QuickLook PDF's text
   - files whose picture is a derivative (DXF/DWG, IFC, Revit, USD, glTF, point clouds, camera raw, a video's poster, SketchUp/Rhino/Blender saved thumbnails, iWork): a picture chunk `{"thumbnail": true}` embedded from the preview/poster/thumbnail, so "plan with a curved stair" finds them by look
   - audio/video: a filename chunk; the vectors come from the **media** and **transcribe** jobs below
   - anything else, and files that fail to parse: one filename chunk `{"filename": true}`
   - caps: 2,000,000 chars and 2,000 chunks per file; objects over 512 MB are hashed but not parsed

   Previewable files get derivatives under `derived/{version_id}/` (see
   **Previews** below). In one transaction it writes chunks, the `derivatives`
   rows, a deduplicated `embed` job (+ `NOTIFY drive_jobs`) and a `file.indexed`
   event (`stage: "extracted"`, + `pg_notify('drive_events', seq)`).
2. **pages** `{"version_id", "first", "last"}`: PDF page thumbnails past the
   first 24, queued by the API when someone asks for `page-N`. At most
   `DRIVE_WORKER_PREVIEW_PAGES` pages per job.
3. **embed** `{"version_id"}`: embeds the version's chunks that have no
   `embedding` yet, 16 text chunks per request (4 for images), writing L2-normalized
   768-d vectors and `model_version`. Progress is committed batch by batch.
   Text uses the EmbeddingGemma 2 document prompt `title: {node name} | text: {content}`.
   Images go in as pixels (the original, downscaled to 896 px JPEG) with no prefix.
   If the server refuses an image, its filename is embedded as text instead.
   Emits `file.indexed` with `stage: "embedded"`.
4. **media** `{"version_id"}` (queued by extract for audio/video): ffmpeg reads
   the object over a presigned URL. Video: keyframes at scene changes (at least
   5 s apart, at most 15 s, spread so 300 cover the first 3 h), each embedded,
   consecutive frames grouped into shots while their vectors stay similar
   (cos ≥ 0.85, ≤ 8 frames / 60 s), each shot embedded natively as one
   multi-picture input → `modality='video'` chunks `{"start", "end", "frames",
   "frame"}` plus a `frame-S` still (320 px WebP). Audio (and a video's
   soundtrack): 120 s 16 kHz windows embedded as sound (`input_audio`), silence
   skipped → `modality='audio'` chunks `{"start", "end"}`. Queues
   **transcribe** when there is sound and a transcriber is configured.
5. **transcribe** `{"version_id"}`: 10-minute FLAC windows to the
   OpenAI-compatible Whisper server, segments with no speech or very low
   confidence dropped, merged into ~1,200-char passages `{"start", "end",
   "transcript": true, "lang"}`, then **embed** as text.

The embedder or transcriber being down requeues media/transcribe jobs without
using an attempt (`DRIVE_EMBED_RETRY_SECONDS`, `DRIVE_TRANSCRIBE_RETRY_SECONDS`).
`python -m drive_worker.backfill` re-indexes files stored before a type gained
coverage (`docs/indexing.md`).

### Image embedding request (llama.cpp b11870 with `--mmproj`)

```json
POST /v1/embeddings
{"input": [{"content": [{"type": "image_url",
                         "image_url": {"url": "data:image/jpeg;base64,..."}}]}],
 "encoding_format": "float"}
```

Each object in `input` returns one embedding. You can mix plain strings in the same `input`.

## Previews

`drive_worker.preview` picks a format by extension, then MIME type, then magic
bytes (a `.dwg` uploaded as `application/octet-stream` still counts), and runs
the converter in a child process (`python -m drive_worker.preview`) with a
wall-clock limit (`DRIVE_WORKER_PREVIEW_TIMEOUT`, killed with its process
group) and an address-space limit (`DRIVE_WORKER_PREVIEW_MEMORY_MB`,
`RLIMIT_AS`; Linux only). The child checkpoints after each image, so a timeout
keeps what was finished. A failure never fails the job: the `metadata`
derivative records `preview: "none"` and a `note`.

| Format | Derivatives | Needs |
| --- | --- | --- |
| jpeg/png/webp/gif/bmp | thumbnail | Pillow |
| HEIC/HEIF, TIFF | thumbnail, preview (2048 px), metadata (size, camera, lens, taken_at); EXIF orientation applied | pillow-heif |
| camera raw (CR2/CR3/NEF/ARW/DNG/RAF/ORF/RW2/PEF) | same; the embedded JPEG, else a half-size development; sensor flip applied | rawpy |
| PDF | thumbnail, `page-1`..`page-24`, metadata (page count, sheet size, title); later pages via the `pages` job | PyMuPDF |
| DXF | thumbnail, preview (plan on white), metadata (version, units, layers, layouts, extents) | ezdxf (drawn into PyMuPDF, no matplotlib) |
| DWG | as DXF, after conversion | `dwg2dxf` (LibreDWG) or ODA File Converter (`DRIVE_WORKER_ODA_CONVERTER`); **image only** |
| IFC | metadata (schema, project, storeys, element counts) from a streaming text scan; thumbnail (axonometric) | thumbnail: ifcopenshell, **image only** |
| LAS/LAZ | thumbnail + preview (top-down, colour or height), metadata (points, bounds, CRS) | laspy, lazrs |
| video (mp4/mov/mkv/webm/avi/mpeg/…) | thumbnail, poster (1280 px, a second in), metadata (width, height, codec, duration); read from a presigned URL, so only what ffmpeg needs is fetched | ffmpeg, **image only** |
| E57 | metadata from the XML section (scans, points, bounds, CRS); thumbnail + preview | points: pye57, **image only** |
| Revit (RVT/RFA), USD (usd/usda/usdc/usdz), glTF (glb/gltf) | thumbnail + preview (isometric render; a big Revit project's stored picture), metadata (title, size, levels, materials, counts; family category and parameters; project info), search text, and `model`: a GLB copy of USD files and Revit families and projects (quantized; projects up to 1,500 elements, one node per element) for the 3D viewer | rosetta's WASI component, run by wasmtime (`DRIVE_WORKER_ROSETTA_WASM`; the image copies it from `ghcr.io/geyervalmont/olsyn-rosetta-wasm`, `scripts/rosetta.sh` locally) |

"Image only" converters are installed by `worker/Dockerfile` (`uv sync --extra aec`,
LibreDWG built from source), not in a laptop `uv sync`. Without them those
files get metadata and `note: "… needs …"`.

Models go through [rosetta](https://github.com/Nano112/olsyn-rosetta)
(`preview/model.py`, host vendored as `preview/rosetta_host.py`) in two calls,
so a slow file still gets its pictures: first the images and quick metadata,
then full metadata, the search text and the GLB. That child has no `RLIMIT_AS`
(wasmtime reserves ~4 GiB of address space): the store's memory limit
(`DRIVE_WORKER_MODEL_MEMORY_MB`) and the pod's cgroup bound it, and every
preview child raises its `oom_score_adj`, so the kernel kills a preview before
the worker. rosetta's own budgets (400 elements / 1M triangles for a Revit
project render) refuse in seconds; full metadata of a big Revit project can
take most of a minute, hence `DRIVE_WORKER_MODEL_TIMEOUT`.

Big inputs stay bounded: PDFs draw one page at a time and stop at the time
budget; point clouds are read as a ~3M-point sample (windows spread through a
LAS/LAZ file, every k-th point of an E57); IFC keeps at most 150k triangles,
thinned evenly; DXF drawing skips the entities left when time runs out. Point
clouds, IFC and CAD files are fetched up to `DRIVE_WORKER_PREVIEW_MAX_BYTES`
(they aren't parsed for text, so the 512 MB text cap doesn't apply). So are
models, though rosetta refuses sources over 1 GiB.

## Queue semantics

- Claim: `UPDATE jobs ... WHERE id = (SELECT ... FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING *`.
- `LISTEN drive_jobs` wakes idle workers at once; they also poll every `DRIVE_WORKER_POLL_SECONDS`.
- Success: `status='done', finished_at=now()`. Error: back to `queued` with
  `run_after = now() + 10s * 2^(attempts-1)` (±20%, capped at 1 h) and `last_error`.
  Once `attempts >= max_attempts`, or on a bad payload, the job becomes `failed`.
- If the embedder is unreachable (connection error, timeout, 401/403/404/502/503/504),
  the job is requeued after `DRIVE_EMBED_RETRY_SECONDS` and **does not use up an
  attempt**. Keyword search keeps working in the meantime.
- If a job is `running` with `locked_at` older than `DRIVE_WORKER_LEASE_SECONDS`
  (the worker died), it is requeued, or failed if it has no attempts left.
  Embed jobs refresh `locked_at` after every batch.
- SIGTERM/SIGINT: stop claiming and let in-flight jobs finish (60 s grace).
  An embed job stops between batches and requeues itself.

## Environment

| Var | Default | |
| --- | --- | --- |
| `DRIVE_DATABASE_URL` | required | Postgres |
| `DRIVE_S3_ENDPOINT`, `DRIVE_S3_BUCKET`, `DRIVE_S3_ACCESS_KEY`, `DRIVE_S3_SECRET_KEY` | required | TLS trusts the OS store (truststore), so the local CA works |
| `DRIVE_S3_REGION` | `us-east-1` | |
| `DRIVE_EMBED_URL` | unset | llama-server base URL. If unset, only `extract` jobs are claimed |
| `DRIVE_EMBED_KEY` | unset | sent as `Authorization: Bearer` |
| `DRIVE_EMBED_MODEL` | `embeddinggemma-2-Q8_0` | stored in `chunks.model_version` |
| `DRIVE_EMBED_BATCH` / `DRIVE_EMBED_TIMEOUT` / `DRIVE_EMBED_RETRY_SECONDS` | 16 / 120 / 60 | |
| `DRIVE_WORKER_CONCURRENCY` | 2 | job threads |
| `DRIVE_WORKER_DEFERRED_CONCURRENCY` | 1 | K: deferred jobs (uploads with `processing: "deferred"`) running at once, drive-wide; kept below `DRIVE_WORKER_CONCURRENCY` when that is above 1; 0 pauses them |
| `DRIVE_WORKER_POLL_SECONDS` | 5 | polling fallback |
| `DRIVE_WORKER_LEASE_SECONDS` | 1800 | orphaned-job timeout |
| `DRIVE_WORKER_METRICS_PORT` | unset | Prometheus `/metrics` |
| `DRIVE_WORKER_MAX_TEXT_CHARS` / `_MAX_CHUNKS` / `_MAX_FETCH_BYTES` | 2,000,000 / 2000 / 512 MiB | per-file caps |
| `DRIVE_WORKER_PREVIEW_PX` / `_PREVIEW_PAGES` | 2048 / 24 | preview size; PDF pages drawn per job |
| `DRIVE_WORKER_PREVIEW_TIMEOUT` / `_PREVIEW_MEMORY_MB` | 120 / 2048 | per-conversion limits (child process) |
| `DRIVE_WORKER_PREVIEW_MAX_BYTES` | 4 GiB | largest point cloud / IFC / CAD / model file fetched for a preview |
| `DRIVE_WORKER_ROSETTA_WASM` | `/opt/rosetta/rosetta_component.wasm` | rosetta's component: a `.wasm` is precompiled once per worker into the temp dir (for this CPU), a `.cwasm` is used as is; missing means no model previews |
| `DRIVE_WORKER_MODEL_TIMEOUT` / `_MODEL_MEMORY_MB` | 240 / 2048 | per-model limits |
| `DRIVE_WORKER_MODEL_MAX_BYTES` | 200 MB | largest GLB copy kept for the 3D viewer |
| `DRIVE_WORKER_ODA_CONVERTER` | unset | path to ODA File Converter, if LibreDWG isn't enough |
| `DRIVE_WORKER_VIDEO_FRAME_GAP` / `_FRAME_MAX_GAP` / `_SCENE` / `_MAX_FRAMES` | 5 / 15 / 0.3 / 300 | keyframe spacing (s), ffmpeg scene threshold, frames per video |
| `DRIVE_WORKER_VIDEO_SHOT_SIMILARITY` / `_SEGMENT_SECONDS` / `_SEGMENT_FRAMES` | 0.85 / 60 / 8 | shot grouping: cosine between neighbouring frames, longest shot |
| `DRIVE_WORKER_AUDIO_WINDOW` / `_AUDIO_MAX_SECONDS` | 120 (max 300) / 10800 | sound windows; how much of a file is read |
| `DRIVE_WORKER_MEDIA_TIMEOUT` | 1800 | per media job |
| `DRIVE_TRANSCRIBE_URL` / `_KEY` / `_MODEL` | unset / unset / `deepdml/faster-whisper-large-v3-turbo-ct2` | Whisper server (speaches); unset = no transcripts |
| `DRIVE_TRANSCRIBE_WINDOW` / `_TIMEOUT` / `_MAX_SECONDS` / `_RETRY_SECONDS` | 600 / 300 / 10800 / 300 | |
| `DRIVE_WORKER_OCR` / `_OCR_LANG` / `_OCR_MAX_PAGES` / `_OCR_TIMEOUT` | true / `eng` / 100 / 60 | tesseract; pages per PDF, seconds per page |
| `DRIVE_WORKER_OFFICE_TIMEOUT` / `_OFFICE_MAX_BYTES` | 120 / 100 MB | LibreOffice conversion |
| `DRIVE_WORKER_TMPDIR`, `DRIVE_WORKER_LOG_LEVEL`, `DRIVE_WORKER_ID` | system tmp, INFO, host:pid | |

## Metrics and logs

Metrics: `drive_worker_jobs_total{kind,outcome}`, `drive_worker_job_duration_seconds{kind,outcome}`,
`drive_worker_bytes_read_total{kind}`, `drive_worker_chunks_written_total{modality}`,
`drive_worker_embeddings_written_total{modality}`, `drive_worker_embed_skipped_total{modality}`,
`drive_worker_embed_request_seconds{outcome}`, `drive_worker_thumbnails_total{source}`,
`drive_worker_queue_depth{kind}` (sampled every 15 s), `drive_embed_backlog` (chunks with no vector, sampled every 60 s) and `drive_worker_busy`.
Labels never carry paths, file names or ids.

Logs are JSON lines on stdout (`ts, level, msg, job_id, kind, duration_ms, outcome, ...`).
File names appear only at DEBUG.

## Run

```sh
scripts/embedder-tunnel.sh &      # port-forward the dev embedder (pock-edge context)
scripts/run-worker.sh             # sources env.sh, then: cd worker && uv run drive-worker
```

## Test

```sh
cd worker && uv run pytest        # real Postgres + RustFS, stub embedder
DRIVE_EMBED_LIVE=1 uv run pytest tests/test_live.py   # also hits the real embedder (tunnel up)
DRIVE_TRANSCRIBE_LIVE=1 DRIVE_TRANSCRIBE_URL=… DRIVE_TRANSCRIBE_KEY=… uv run pytest tests/test_live.py
DRIVE_E2E_LIVE=1 DRIVE_EMBED_URL=… DRIVE_TRANSCRIBE_URL=… uv run pytest -s tests/test_e2e_live.py  # retrieval table
```

The tests load `scripts/env.sh` themselves if it isn't sourced. Each session
creates a throwaway database `drive_worker_test_<hex>`, applies
`api/migrations/*.sql` in order, and drops it at the end. Test objects go under
`test-worker/` in the bucket and are deleted afterwards. Fixtures (PDF, docx,
xlsx, pptx, images) are generated in code.

Note: PyMuPDF is AGPL-3.0 (or commercially licensed). `pypdfium2` (Apache/BSD)
can replace it if that matters.
