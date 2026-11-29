# Upload and download files

Files go straight to storage: the drive hands out signed URLs, the client PUTs
the bytes there, then tells the drive it has finished. The drive never relays
the upload, so a file can be up to 5 TiB and an interrupted upload resumes.

Set these once (see [Start here](start-here.md)):

```sh
export DRIVE=https://drive.example.com
export DRIVE_TOKEN=odt_…
export FOLDER=01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1   # a folder you can upload to
```

> **Permission:** uploading needs a token that isn't read-only and at least
> the `contributor` role on the folder (`can.upload: true`).

## Find or make the folder

```sh
# By path, from your top level:
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/resolve" \
  --data-urlencode "path=/Projects/435 Bourke/Drawings"

# Or make one (conflict "rename" picks "Drawings (1)" if the name is taken):
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FOLDER/folders" -d '{"name": "Drawings", "conflict": "rename"}'
```

## Upload a small file

Three calls: start, PUT the bytes, complete. Files up to 32 MiB go in one PUT.

**1. Start.** Say where, what and how big:

`POST /api/v1/uploads`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/uploads" \
  -d "{\"parent_id\": \"$FOLDER\", \"name\": \"notes.txt\", \"size\": $(wc -c < notes.txt), \"mime\": \"text/plain\"}"
```

The drive answers 201 with a ticket:

```json
{"upload_id": "01a201b8-fd76-7cd9-93d5-beb698d5b290", "node_id": "01a201b8-fd78-795a-b75d-b37afba8a362",
 "version_id": "01a201b8-fd76-7cd9-93d5-beb698d5b290", "method": "single", "name": "notes.txt",
 "url": "https://drive-s3.example.com/…/objects/01a201b8-fd76-…?X-Amz-Signature=…",
 "headers": {"Content-Type": "text/plain", "If-None-Match": "*"},
 "resumed": false, "expires_at": "2026-11-29T05:27:10Z"}
```

`name` is the name the file will get (with `conflict: "rename"` it may differ
from what you asked for).

**2. PUT the bytes** to `url`, sending every header in `headers` exactly. No
`Authorization` header: the URL is signed.

```sh
curl -sS -X PUT -H "Content-Type: text/plain" -H "If-None-Match: *" --data-binary @notes.txt "$URL"
```

A 412 on a retry means the object is already stored: go on to complete.

**3. Complete.**

`POST /api/v1/uploads/{id}/complete`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/uploads/$UPLOAD_ID/complete" -d '{}'
```

The answer is the file (a [Node](api.md#core-shapes)):

```json
{"id": "01a201b8-fd78-795a-b75d-b37afba8a362", "parent_id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1",
 "kind": "file", "name": "notes.txt", "size": 21, "mime": "text/plain",
 "current_version": {"id": "01a201b8-fd76-7cd9-93d5-beb698d5b290", "number": 1, "size": 21,
                     "mime": "text/plain", "sha256": null, "created_at": "2026-11-22T05:27:10Z"},
 "role": "manager", "uri": "https://drive.example.com/n/01a201b8-fd78-795a-b75d-b37afba8a362",
 "indexed": "pending", "index_state": "pending", "…": "…"}
```

`sha256` fills in shortly after, when the worker has checksummed the file, and
the file becomes searchable once it is indexed.

The same three steps in code:

```js
// Node 20+, saved as upload.mjs: node upload.mjs notes.txt <folder id>
import { readFile } from 'node:fs/promises'
const DRIVE = 'https://drive.example.com'
const auth = { Authorization: `Bearer ${process.env.DRIVE_TOKEN}` }
const [path, folder] = process.argv.slice(2)
const body = await readFile(path)

const call = async (method, url, json) => {
  const res = await fetch(`${DRIVE}${url}`, { method, headers: { ...auth, 'Content-Type': 'application/json' }, body: JSON.stringify(json) })
  const out = await res.json()
  if (!res.ok) throw new Error(`${res.status} ${out.error}: ${out.message}`)
  return out
}

const ticket = await call('POST', '/api/v1/uploads', { parent_id: folder, name: path.split('/').pop(), size: body.length, mime: 'text/plain' })
if (ticket.method !== 'single') throw new Error('over 32 MiB: use the multipart flow')
const put = await fetch(ticket.url, { method: 'PUT', headers: ticket.headers, body })
if (!put.ok && put.status !== 412) throw new Error(`storage said ${put.status}`)
const file = await call('POST', `/api/v1/uploads/${ticket.upload_id}/complete`, {})
console.log(file.id, file.uri)
```

```python
# pip install requests; python upload.py notes.txt <folder id>
import os, sys, requests
DRIVE = "https://drive.example.com"
H = {"Authorization": f"Bearer {os.environ['DRIVE_TOKEN']}"}
path, folder = sys.argv[1], sys.argv[2]
data = open(path, "rb").read()

def call(method, url, json):
    r = requests.request(method, DRIVE + url, headers=H, json=json)
    if not r.ok:
        e = r.json()
        raise SystemExit(f"{r.status_code} {e['error']}: {e['message']}")
    return r.json()

ticket = call("POST", "/api/v1/uploads", {"parent_id": folder, "name": os.path.basename(path), "size": len(data), "mime": "text/plain"})
assert ticket["method"] == "single", "over 32 MiB: use the multipart flow"
put = requests.put(ticket["url"], headers=ticket["headers"], data=data)
assert put.ok or put.status_code == 412, put.text
file = call("POST", f"/api/v1/uploads/{ticket['upload_id']}/complete", {})
print(file["id"], file["uri"])
```

## Upload a large file in parts

Over 32 MiB the ticket says `"method": "multipart"` and gives a fixed
`part_size` and the first part URLs:

```json
{"upload_id": "01a201b8-ffeb-7f03-b4fa-301887719e31", "node_id": "01a201b8-fffa-7d3a-a0d6-6e3dd872264e",
 "version_id": "01a201b8-ffeb-7f03-b4fa-301887719e31", "method": "multipart", "name": "big.bin",
 "part_size": 16777216, "part_count": 3,
 "parts": [{"number": 1, "url": "https://drive-s3…"}, {"number": 2, "url": "…"}, {"number": 3, "url": "…"}],
 "resumed": false, "expires_at": "2026-11-29T05:27:11Z"}
```

- Part `n` is bytes `(n-1) × part_size` up to `n × part_size`; the last part is
  the rest. Always use the `part_size` you are given: 16 MiB, or more for
  files over about 156 GiB (at most 10,000 parts).
- `parts` lists up to 32 missing parts. Ask for more, or for fresh URLs (they
  last an hour; storage answers 403 when one has expired), with
  `POST /api/v1/uploads/{id}/parts` `{"numbers": [33, 34, …]}` (1 to 100 numbers).
- PUT each part to its URL with no extra headers, in any order, several at once
  if you like.
- Complete with `{}`. The drive checks storage's own list of parts; sending
  `{"parts": [{"number": 1, "etag": "…"}]}` is optional and only cross-checked.
  A missing or short part is 409 `upload_incomplete`, naming the first missing
  parts: send them and complete again.

```python
# pip install requests; python upload_big.py big.bin <folder id>
import os, sys, requests
from concurrent.futures import ThreadPoolExecutor
DRIVE = "https://drive.example.com"
H = {"Authorization": f"Bearer {os.environ['DRIVE_TOKEN']}"}
path, folder = sys.argv[1], sys.argv[2]
size = os.path.getsize(path)

def call(method, url, json):
    r = requests.request(method, DRIVE + url, headers=H, json=json)
    if not r.ok:
        e = r.json()
        raise SystemExit(f"{r.status_code} {e['error']}: {e['message']}")
    return r.json()

# fingerprint lets a rerun of this script pick up where it stopped.
fp = f"v1|{os.path.basename(path)}|{size}|{int(os.path.getmtime(path) * 1000)}"
t = call("POST", "/api/v1/uploads", {"parent_id": folder, "name": os.path.basename(path), "size": size,
                                     "mime": "application/octet-stream", "fingerprint": fp})
if t["method"] == "multipart":
    done = {p["number"] for p in t.get("uploaded", [])}          # parts kept from an earlier try
    todo = [n for n in range(1, t["part_count"] + 1) if n not in done]

    def put(n, url):
        with open(path, "rb") as f:
            f.seek((n - 1) * t["part_size"])
            r = requests.put(url, data=f.read(t["part_size"]))
        r.raise_for_status()

    while todo:
        batch, todo = todo[:100], todo[100:]
        urls = call("POST", f"/api/v1/uploads/{t['upload_id']}/parts", {"numbers": batch})["parts"]
        with ThreadPoolExecutor(4) as pool:
            list(pool.map(lambda p: put(p["number"], p["url"]), urls))
else:
    with open(path, "rb") as f:
        requests.put(t["url"], headers=t["headers"], data=f).raise_for_status()

file = call("POST", f"/api/v1/uploads/{t['upload_id']}/complete", {})
print(file["id"], file["size"])
```

Check on an upload with `GET /api/v1/uploads/{id}` (what is stored so far, in
`uploaded` and `uploaded_bytes`), list your unfinished ones with
`GET /api/v1/uploads`, and give one up with `DELETE /api/v1/uploads/{id}`.
Unfinished uploads are removed after 7 days (410 `upload_expired` after that).

## Resume an interrupted upload

Send a `fingerprint` (up to 200 characters, your choice; the web app uses
`v1|name|size|lastModified`). Starting again with the same folder, size and
fingerprint returns your unfinished upload with `"resumed": true`, the parts
already stored in `uploaded`, and URLs only for the missing ones. The Python
script above resumes this way when run again.

Only one process should drive an upload at a time. If a part `PUT` answers
404 (`NoSuchUpload`), the upload was finished or abandoned elsewhere: call
`…/complete` once; it returns the file if it was finished, and 404/410
means start again (a new `POST /api/v1/uploads`).

## Skip files that are already there

Before sending a batch again (an upload that stopped half-way, or the same
folder dropped twice), ask which files are already in place:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H 'Content-Type: application/json' \
  -X POST "$DRIVE/api/v1/uploads/check" \
  -d '{"files": [{"parent_id": "'$FOLDER'", "name": "notes.txt", "size": 5, "fingerprint": "v1|notes.txt|5|1732400000000"}]}'
```

```json
{"items": [{"state": "present", "id": "01a201b8-fd78-795a-b75d-b37afba8a362"}]}
```

`present`: a file by that name whose current version is this file (same
size and the same `fingerprint` it was uploaded with, or the same `sha256`
if you send one). Skip it. `different`: something by that name that isn't
known to be this file (`same_size: true` when only the size matches);
uploading it gets the usual 409 `name_conflict`. `absent`: send it. Up to
1,000 files per call, in at most 200 different folders (split a deep tree
into several calls), each a folder you can upload to. Each person may make
120 calls a minute; past that the answer is 429 with `Retry-After`: wait and
ask again rather than sending everything. Identical bytes
under another name or folder are not reported, and items you can't read
count as `absent`.

## Replace a file only if it hasn't changed

To save a new version of `notes.txt` without overwriting someone else's
newer save, upload with `conflict: "new_version"` and the version you started
from:

```sh
# 1. Read the version you are editing.
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/nodes/$FILE" | jq -r .current_version.id
# → 01a201b8-fd76-7cd9-93d5-beb698d5b290

# 2. Start the upload conditionally on it.
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" -X POST "$DRIVE/api/v1/uploads" -d '{
  "parent_id": "'"$FOLDER"'", "name": "notes.txt", "size": 13, "mime": "text/plain",
  "conflict": "new_version", "base_version_id": "01a201b8-fd76-7cd9-93d5-beb698d5b290"}'
```

Then PUT and complete as usual. If anyone saved `notes.txt` in between, the
drive refuses, at the start or at completion:

```json
{"error": "version_conflict", "message": "the file changed since you opened it; your copy was not saved over it"}
```

(409). Nothing is overwritten. Read the new version, redo your change, and
upload again; abandon the stale upload with `DELETE /api/v1/uploads/{id}`.

`conflict` takes:

| Value | When the name is taken |
| --- | --- |
| `fail` (default) | 409 `name_conflict` |
| `rename` | a free name, like `notes (1).txt`; the ticket's `name` says which |
| `new_version` | a new version of that file; with `base_version_id`, only if it is still that version |

## Small text files from an agent

An MCP client doesn't need the upload flow: the drive's `write_text_file`
tool writes up to 32 MiB of text in one call ([MCP for the drive](guide-mcp.md)).

## Download

`GET /api/v1/nodes/{id}/download` streams the file through the drive, with
`Content-Disposition: attachment`:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -o notes.txt "$DRIVE/api/v1/nodes/$FILE/download"
```

- The URL never expires, and every request is checked against your access.
- `ETag: "v-<version id>"` is fixed for the version. One byte range per
  request: `Range: bytes=0-1048575` answers 206, and with `If-Range` set to
  the ETag a resumed download can't mix two versions. `curl -C -` resumes.
- `?version=<version id>` downloads an older version
  (`GET /api/v1/nodes/{id}/versions` lists them).

```http
HTTP/2 206
content-type: text/plain
content-range: bytes 0-4/13
etag: "v-01a201b8-fec9-749b-be49-13f3dd03c2ef"
content-disposition: attachment; filename="notes.txt"; filename*=UTF-8''notes.txt
x-content-type-options: nosniff
```

For a preview, or to hand a URL to another program, `GET …/content` answers
302 to a signed storage URL that lasts a few minutes (`?redirect=0` answers
`{"url": …}` instead). To read a file by its path below a folder,
`GET /api/v1/files/{folder}/{path…}` does the same, so relative references
inside a file (a USD stage's `../props/chair.usd`) resolve.

## Download a folder as a zip

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -o Drawings.zip "$DRIVE/api/v1/nodes/$FOLDER/zip"
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" -o pick.zip "$DRIVE/api/v1/zip" \
  --data-urlencode "ids=$FILE_A,$FILE_B" --data-urlencode "name=pick"
```

Zips stream as they are built, up to 20,000 files and 1 TiB; items you can't
read are left out. See [Zip download](api.md#zip-download).

## Looking inside an archive

Open a `.zip`, `.7z`, `.rar`, `.tar`, `.tar.gz` (`.tgz`) or `.gz` in the web
app and its preview lists what is inside without downloading the archive:
folders (open and close them, or filter by name), each file's size, packed
size and date, the totals and the format at the top. Click a file (or press
Enter) to preview it; "All entries" goes back. The format is told by the
file's first bytes, then by its name.

| Format | Listing | Opening one file |
| --- | --- | --- |
| zip | the end of the file and its directory: one or two requests, even for many GB | that file's bytes only |
| tar | header to header (about one small request per file, never the file contents) | that file's bytes only |
| tar.gz | reads the whole archive once (above 256 MB it asks first: "Listing this archive means reading all of it"); kept for the session | reads the archive again up to that file (slow far in: the preview says so) |
| gz (one compressed file) | the first and last bytes | reads the whole file |
| 7z | the header at the start and the list at the end: two or three requests | the file's block (a solid archive: its block up to the file) |
| RAR (4 and 5) | header to header | the file's data (a solid archive: from the start of its solid run) |

- **How:** the browser reads with byte-range requests to the same
  `GET …/content` URL a preview uses. Nothing is unpacked on the server, and
  nothing is kept after you close the preview (a .tar.gz listing is kept until
  the page is reloaded). 7z and RAR are unpacked by 7-Zip compiled to
  WebAssembly (1.2 MB, about 450 KB compressed), loaded the first time you open
  one, in a background worker that has no network access and is stopped after
  each file.
- **Previews** use the drive's own image, text, Markdown, CSV, audio and
  video viewers, up to 200 MB unpacked. Web pages, SVG and scripts are shown
  as text, never run. PDFs inside an archive are offered as a download (the
  browser's PDF viewer can't run in the safe frame archive files open in). Office documents, HEIC/TIFF, 3D models, point clouds
  and databases need the file to be in the drive: download them, or upload
  them on their own. An archive inside the archive is never opened.
- **Download** saves one file under its own name (folders inside the archive
  aren't downloadable on their own: download the whole archive). Above
  200 MB, Chrome and Edge ask where to save and write straight to disk;
  other browsers unpack up to 512 MB in memory and say so beyond that. 7z and
  RAR files over 512 MB aren't unpacked in the browser.
- **Share links:** anyone who can open the archive sees the listing and
  previews. Single files can be downloaded only where the link allows
  downloading and has no use limit. On a link with a limit, download the
  archive to save its files (that download counts as one use).
- **Activity:** opening an entry is recorded as a preview of the archive;
  saving an entry is recorded as a download of it.
- **Listed, never opened:** symbolic and hard links (shown with their target),
  devices and pipes, and tar sparse files.
- **Refused, with a reason:** encrypted entries, and archives whose names are
  encrypted (there is no password prompt); split and multi-volume archives
  (`.7z.001`, `.part1.rar`, multi-volume tar); zip compression other than
  deflate; entries whose checksum or size doesn't match, that unpack to more
  than they declare, or whose offsets overlap or point outside the file; 7z
  and RAR entries needing more than 256 MB of dictionary, more than 1 GB of
  decoder memory, or more than 512 MB of the archive held at once; unpacking
  that runs past its time limit. `.tar.bz2`, `.tar.xz`, `.tar.zst` and other
  compressed tars are recognised and named but not opened. Names with `..`,
  absolute paths or control characters are marked, and repeated names are
  flagged; downloads use only the last part of the name. More than 250,000
  entries is too many to list.
- Files built on zip (`.docx`, `.xlsx`, `.usdz`, ...) keep their usual
  preview; where they have one, "Archive" next to it shows them as a zip.

## Versions and the trash

| To | Call |
| --- | --- |
| List versions | `GET /api/v1/nodes/{id}/versions` |
| Make an old version current again | `POST /api/v1/nodes/{id}/versions/{version_id}/restore` |
| Rename or move | `PATCH /api/v1/nodes/{id}` `{"name": "…"}` or `{"parent_id": "…"}` |
| Trash (restorable) | `DELETE /api/v1/nodes/{id}` |
| Restore from the trash | `POST /api/v1/nodes/{id}/restore` |

All the fields and errors: [Uploads](api.md#uploads-browser-s3-directly),
[Downloads](api.md#downloads-resumable), [Nodes](api.md#nodes).

## Folders a service manages

Some folders are kept in order by a service: a library service that files
every new material as `Materials/<category>/<name>/`, say. In such a folder,
and anywhere inside it, only the service adds, renames, moves or removes
items. You can still open, download, tag and share what is there, and save a
new version of a file you could edit before.

The web app shows a *Managed by …* badge on the folder and on everything
inside, with the service's note on where to put things instead. Its New and
Upload buttons are off there, and a drop onto it is refused with that note.
From the API, those changes answer 423 `managed`:

```json
{"error": "managed",
 "message": "“Board.pdf” can't be added here: “Materials” is managed by the service “Library service”, and only it adds, renames, moves or removes items there. Drop new materials in Avengers Tower/ingest instead.",
 "managed_by": {"kind": "service", "name": "Library service", …},
 "managed_tree": {"folder": {"id": "…", "name": "Materials"}, "root": false, "yours": false, "can_force": false, …},
 "item": "Board.pdf", "action": "added here"}
```

Put the file where the message says. If the change really has to be made by
hand, someone who manages the folder (or an admin) can confirm it once
(`can_force: true`; they send `force: true`); the service may undo it on its
next run. In Finder or Explorer the same changes say you don't have
permission ([Mount](guide-mount.md#what-each-method-does)). Some apps save
by writing a temporary file and renaming it over the original; in such a
folder that save fails (nothing is changed), so save a copy elsewhere and
upload it over the file in the web app. The rules in full:
[Managed folders](api.md#managed-folders).
