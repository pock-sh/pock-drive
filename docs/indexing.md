# What gets indexed

Every file version is read by the worker into **chunks** (`chunks` table), and
every chunk gets one 768-d EmbeddingGemma 2 vector in a single shared
text/image/audio space. Search embeds the query once and compares it with all
of them, so a file is findable by whatever its chunks hold. `worker/README.md`
has the job-by-job pipeline; this page is the per-type summary.

| Type | Chunks (modality, `locator`) | Found by |
| --- | --- | --- |
| Text, Markdown, CSV, JSON, code | text passages `{char}` | words |
| PDF | page text `{page}`; pages with no text layer but a picture are OCR'd `{page, ocr}` (tesseract, ≤ 100 pages, 10 min a file) | words, incl. scanned pages |
| docx / xlsx / pptx | `{paragraph}` / `{sheet, row}` / `{slide}` | words |
| doc, xls, ppt, odt, ods, odp, rtf | converted by headless LibreOffice, then as above | words |
| Pages, Numbers, Keynote | text of the QuickLook PDF `{page}`; picture chunk from the saved preview | words, look |
| Images (jpeg/png/webp/gif/bmp/tiff/HEIC) | the picture `image`; words in it `{ocr}` when tesseract finds confident lines | look, words on signs/whiteboards/screenshots |
| Camera raw | picture chunk from the preview `{thumbnail}` | look |
| DXF, DWG | title-block attributes, text/MText, dimensions, leaders, layers, block counts `{section}`; picture chunk of the drawn plan | drawing number/title, room names, notes; look |
| IFC | project, site, building + address, storeys, spaces, zones, door/window types with counts, materials, text properties `{section}`; picture chunk | "comms room level 2", materials, fire ratings; look |
| Revit, USD, glTF | rosetta's model description; picture chunk of the render | names, categories, levels; look |
| Point clouds (las/laz/e57) | picture chunk of the top-down view | look |
| SketchUp, Rhino, Blender | picture chunk from the thumbnail the app saved (`.blend` zstd-compressed: name only) | look |
| Video | picture chunk (poster); `video` shots `{start, end, frames, frame}` (keyframes at scene cuts grouped into shots, embedded as several pictures at once); `audio` windows `{start, end}`; transcript passages `{start, end, transcript, lang}` | what's on screen, what's said, sound |
| Audio | `audio` windows (120 s, silence skipped); transcript passages | what's said, sound |
| Anything else | filename `{filename}` | name |

A result's `locator` says where the match is: `start` (seconds) for video and
audio, `frame` names the shot's still (`GET …/derivatives/frame-S`), `ocr`
marks text read from pixels, `section` a CAD/BIM part. Shot and sound chunks
hold only the file name as content, so their search snippets carry no text
(`modality: "video"` / `"audio"`, the time in `locator`); the web shows the
still and "Scene 0:42–0:48" / "Sound 1:00–1:30", opening the player there.

## Measured retrieval (2026-10-28, dev embedder + dev transcriber)

`worker/tests/test_e2e_live.py` uploads files under meaningless names
(`VID_0412.mp4`, `scan_0031.pdf`, `export-7.dxf`, `model-final.ifc`,
`IMG_2291.png`) next to distractors (two text notes, a textured photo,
another scanned PDF), runs every job, and ranks files by their best chunk's
cosine to the query. With a real 76 s narrated clip (bridge / coral / beach /
desert footage): **14/14 first**, e.g.

| Query | Hit via | cos (next file) |
| --- | --- | --- |
| how much did the chiller variation cost | transcript 1–62 s | 0.662 (0.625) |
| when is George Street closed for the crane lift | audio 0–76 s | 0.750 (0.633) |
| coral reef underwater | video shot 31–41 s | 0.793 (0.590) |
| replace the damaged balustrade before handover | OCR of scanned page | 0.841 (0.648) |
| ground floor plan drawing A-101 | DXF title-block attributes | 0.806 (0.613) |
| comms room on level 2 of block A in Pyrmont | IFC spaces | 0.710 (0.664) |
| sign saying wet concrete keep out | the picture / its OCR | 0.805 (0.651) |

Video chunking was chosen on two clips (171 s and 76 s, 14 visual queries):
one vector per shot (frames grouped while cos ≥ 0.85, embedded together)
ranked the right moment first 13/14 (MRR 0.95), as well as per-frame vectors
with a third of the chunks; fixed 30 s windows managed 11–12/14.

## Backfill

Files stored before a type gained coverage keep their old chunks until they
are re-extracted. `python -m drive_worker.backfill` queues `extract` for every
current version that has none of the new chunks and is a video/audio, DXF,
IFC, legacy Office or iWork file, has a preview picture (DWG, models, point
clouds, raw), or is a PDF that only got its name (scanned). Extract then
queues embed/media/transcribe as usual. It skips versions with an extract
already queued, so it is safe to re-run; pictures are opt-in (`--images`, OCR
of every photo).

In production, from the worker pod (it has `DRIVE_DATABASE_URL`):

```sh
CTX="--context pock-edge -n pock-drive"
# 1. what would be queued, by type
kubectl $CTX exec -i deploy/drive-worker -- python -m drive_worker.backfill --dry-run
# 2. queue it, one job every 2 s (≈ 1,800 an hour) so new uploads stay ahead
kubectl $CTX exec -i deploy/drive-worker -- python -m drive_worker.backfill --spread 2
# optional: also OCR existing photos (slow: every image is re-read)
kubectl $CTX exec -i deploy/drive-worker -- python -m drive_worker.backfill --images --spread 3
```

`--limit N` queues only the first N (try `--limit 20` first and watch
drive.example.com/activity). Progress shows on the Activity page's queue table
(Checksum & text / Search index / Video & audio / Transcript). To stop a
backfill, delete its queued jobs:
`DELETE FROM jobs WHERE kind = 'extract' AND status = 'queued' AND run_after > now();`

Cost: a video is roughly one embedder call per 4 keyframes plus one per shot
and per 2 minutes of sound, and Whisper at ~80× real time on the L40S; an
hour of footage takes a few minutes of worker time.
