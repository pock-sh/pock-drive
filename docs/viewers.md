# File viewers (web app)

How the web app decides what to draw for a file, and how to add a viewer.
Viewers are code in `web/src/viewers`, registered in one list
(`web/src/viewers/index.ts`). There is no plug-in loading at run time.

## How a viewer is chosen

`ViewerHost` (used by the file preview, share pages and embeds through
`Preview` / `MediaPreview`) describes the file as a
`ViewerFile` (name, extension, MIME type, size, surface, panel or full
preview, features the server has on) and asks the registry which viewers
match:

1. A viewer matches when its `match` rule does (extensions or MIME types,
   then its `test`, then its content `signature` if it names one) and it is
   allowed here: its `surfaces`, `small: 'skip'` in the side panel, a needed
   feature (`capabilities.needs: 'databases'`) that the server has on, and not
   switched off by the operator.
2. Matches are ranked by `priority` (higher first), then registration order.
3. The one shown is the `?viewer=<id>` in the URL if it is a match, else the
   person's remembered choice for this type ("Always open these files this
   way", kept in the browser), else the best match.
4. With more than one match (full preview only), a "View as" switch offers
   the others. A viewer that throws or calls `onUnsupported(reason)` is
   dropped for that file version and the next one is shown with a note;
   with none left, the file card ("Couldn’t show this file: reason").

The side panel never loads a viewer marked `small: 'picture'`: it shows the
file's thumbnail card instead.

### Content signatures

A rule may name a SQLite header signature
(`signature: { format: 'sqlite', app: 'OPRJ', userVersion?: [min, max] }`).
The host reads it only when such a viewer would win: one `Range: bytes=0-99`
read of the file through its signed content URL (what the preview already
uses), cached per file version, 3 s timeout. The header's `application_id`
(offset 68) and `user_version` (offset 60) are read; `app` is the id as four
printable characters. A failed read counts as "not recognised", and the
next match is shown.

## Adding a viewer

One component and one entry.

```ts
// web/src/viewers/defs/hello.ts
import { defineViewer } from '../types'

export default defineViewer({
  id: 'pock.hello',               // vendor.name, unique; used in ?viewer= and the off switch
  label: 'Hello',                  // the "View as" button
  icon: 'doc',                     // an Icon name
  match: { extensions: ['hello'], mimes: ['text/x-hello'] },
  priority: 250,                   // built-ins are 10–200; the project page is 300
  surfaces: ['drive'],             // omit for everywhere
  small: 'skip',                   // 'live' (default), 'picture' (card in the panel), 'skip'
  load: () => import('../hello/HelloViewer'), // or component: for something tiny
})
```

Then add it to the list in `web/src/viewers/index.ts`. The component gets
`ViewerProps`: the `source` (signed URLs, name, size, version), the `node`
on drive surfaces, `large`, the URL `fragment`, `features`, the
`signature` if one was read, `onUnsupported`, and on viewers with
`capabilities.placesSwitcher` the `switcher` to place in their own header.
Use `capabilities.fullStage` for a viewer that fills the preview (no
metadata panel under it).

Rules:

- Fetch only through the drive's existing, permission-checked routes, as the
  signed-in person. A viewer must never show more than the person can open.
- Load heavy code lazily (`load`), never from a definition file.
- Treat file contents as untrusted: validate, cap sizes, render text as text.
- A viewer keeps its own state in the URL fragment (`#…`) with an optional
  `state` codec (`parse`/`serialize`), so links can open it in place.

## Switching a viewer off

`DRIVE_VIEWERS_DISABLED=drive.project,drive.pdf` (comma-separated ids) on
the API. `GET /api/v1/config` returns them as `viewers_disabled`, and the
drive's own surfaces leave them out (the next match is shown).

## Built-in viewers

| id | Shows | Priority |
|----|-------|----------|
| `drive.project` | A project file (SQLite, application id `OPRJ`) as its project page | 300 |
| `drive.archive` | An archive (`.zip`, `.7z`, `.rar`, `.tar`, `.tgz`, `.gz`, or an extensionless archive MIME type) as its contents (drive, share, embed) | 250 |
| `drive.archive-contents` | Zip-based formats (`.docx`, `.usdz`, ...) as an archive, offered second, only where another viewer matched | 1 |
| `drive.database` | A SQLite file's tables (databases on, full preview) | 200 |
| `drive.derived-image` | Images the browser can't draw (HEIC, TIFF, PSD, ...) from their generated picture | 200 |
| `drive.markdown`, `drive.csv` | Markdown, CSV/TSV | 200 |
| `drive.model.gltf`, `drive.model.native` | 3D models in the model viewer (GLB/glTF; USD/Revit and others natively or by their GLB) | 200 |
| `drive.pointcloud` | Point clouds and splats | 200 |
| `drive.image`, `drive.pdf`, `drive.video`, `drive.audio`, `drive.text` | Media and text | 100 |
| `drive.extracted` | Documents by their extracted text | 10 |

Among the built-ins, one classifier (`rendererFor`, in
`viewers/defs/builtinKind.ts`) decides, so exactly one built-in matches any
file; `viewers/parity.test.ts` checks it picks what the preview picked before
the registry.

## Archives

`web/src/viewers/archive` reads archives in the browser (guide:
[Looking inside an archive](guide-files.md#looking-inside-an-archive)). Range
requests go through the source's signed URL (`resolveSrc`, refreshed on
401/403 and after 4 minutes); a storage answer of the whole file to a partial
request is refused.

Every format sits behind one handle (`types.ts`: an index of entries, and
`extract(entry, sink)`), so the tree, filter, previews, downloads, share-link
rules and refusals (`entryRefusal` in `extract.ts`) are the same for all.
`open.ts` reads the first 4 KiB, tells the format by its magic bytes
(`detect.ts`; the name only as a fallback) and lists it:

- **zip** (`zip.ts`): one read of the last 65 KiB (end record, comment,
  ZIP64 records), then the central directory (16 MiB chunks; at most 64 MiB
  and 250,000 entries). Every offset and size is checked against the file;
  overlapping, out-of-range and impossible-size entries are listed but not
  opened. An entry is read as its 30-byte local header plus exactly its
  compressed bytes, inflated with `DecompressionStream('deflate-raw')`,
  stopped at the first byte past its declared size, and checked against its
  size and CRC-32.
- **tar** (`tar.ts`, no dependency): ustar and v7 headers (checksums
  checked), GNU long names and links, PAX records, base-256 sizes. Listing
  hops from header to header (`window.ts`: windows of 64 KiB growing to 8 MiB
  while headers are dense, at most 4,096 requests). Sparse files, links,
  devices and pipes are listed and refused; multi-volume parts are refused.
- **tar.gz and .gz** (`gzip.ts`): one streaming request through
  `DecompressionStream('gzip')` with constant memory. The standard decoder
  takes one gzip member, so members are split here: at each possible member
  start the decoder has been fed exactly up to it and the bytes before it are
  checked as the trailer (CRC-32 and size) of what it produced. The search
  is bounded (`SCAN_LIMITS`): 1024 look-alike member headers, 10 s spent
  ruling them out, a million members; past any of them the listing stops
  with a "download it" message. Above 256 MiB the viewer asks before
  listing; listings are kept per file version (`id:version`, share pages
  included; reused only for bytes of the same size) for the session (4 at
  most). An entry is reached by streaming again to it.
  A lone .gz is one entry sized from its trailer (modulo 4 GiB), capped at
  16 GiB.
- **7z and RAR** (`sevenzip/`): 7-Zip 26.06 as WebAssembly (npm
  `sevenzip-wasm@26.6.0`, LGPL 2.1 + unRAR restriction,
  `web/THIRD_PARTY_NOTICES.md`), lazily imported, one module worker per job
  (`host.ts`, `worker.ts`). The worker compiles the wasm from this origin
  without credentials, then removes `fetch`, XHR, sockets, `importScripts`
  and storage before 7-Zip runs. The archive is a sparse file in 7-Zip's
  memory file system holding only the byte ranges the page sent; a read
  outside them stops the run, the page fetches that range and the run starts
  again (`core.ts`). Listing sends the 7z start header and its end header
  block, or the RAR headers found by hopping (`rar.ts`, which also refuses
  volumes and encrypted headers). Unpacking sends the entry's span (its 7z
  block, or its RAR solid run) in one request. Output goes straight to the
  page and stops past the declared size; the heap can't grow past 1 GiB;
  entries whose method declares more than 256 MiB of dictionary are refused
  from the listing; a watchdog terminates the worker past its time budget
  (60 s to list; 30 s plus 1 s per 2 MiB to unpack, at most 20 minutes).
  The build emits the wasm unmodified with .br and .gz copies
  (`vite.config.ts`), which the API serves by `Accept-Encoding`.
  CSP: app pages send only `frame-ancestors`; a future `script-src` would
  need `'wasm-unsafe-eval'` and `worker-src 'self'`.

Previews hand a Blob of a fixed type to `drive.image`, `drive.text`,
`drive.markdown`, `drive.csv`, `drive.audio` or `drive.video` (`plan.ts`);
HTML, SVG and scripts go to `drive.text`. PDFs are offered as a download: an
entry's `blob:` URL has the drive's origin, so it could only be framed
sandboxed, and browsers' PDF viewers don't run in a sandboxed frame
(Chromium blocks its viewer as a plugin there, with no token to allow it);
`drive.pdf` refuses `blob:` and `data:` URLs outright. Entry downloads are
offered only when the source has a `downloadHref` (view-only share links have
none).

## The project page

`drive.project` reads a project file with the single statement in
`web/src/viewers/project/project.sql` through
`POST /api/v1/nodes/{id}/database/query` on the version on screen (so it needs
databases on). The same text is run by
`api/internal/sqlitedb/projectview_test.go` against schema 1.0
(`testdata/project-schema-1.0.sql`, a copy of pock-projects
`schema/create.sql`); update both when the schema changes.

- Schema level is the file's `user_version` (`MAJOR*10000 + MINOR*100`). A
  newer minor of major 1 is shown with what 1.0 has and a note; another
  major is not read, and the page offers the database view.
- The overview model is the drive file and version the project pins, shown
  in the drive's existing model viewer. Not set, stored outside the drive, or
  not readable by the person: the page says so, without the file's name.
- Referenced files are listed by the name the project gives them; each drive
  reference is looked up as the person, and one they can't read shows as
  "Not available to you" with no link.
- `#floor=<id>&space=<id>` in the URL opens a floor or space; "Copy link"
  copies it.
- The page refreshes when the file gets a new version.

## Testing a viewer

`web/src/viewers/testing.ts` has `fileFor(name, overrides)` (a `ViewerFile`),
`assertViewer(def, { matches, ignores })` and `sqliteHead(appId, userVersion)`
(a SQLite header for signature tests).
