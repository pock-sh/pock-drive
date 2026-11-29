# Browse and search

Three ways to find something: walk the folders, go straight to a path or a
link someone sent, or search by name, content and tags. Everything here only
ever returns items the caller can read.

Set these once (see [Start here](start-here.md)):

```sh
export DRIVE=https://drive.example.com
export DRIVE_TOKEN=odt_…
```

## Browse a folder

Start from your top folder (`root_id` in `GET /api/v1/me`) or any folder id:

`GET /api/v1/nodes/{id}/children`

```sh
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/nodes/$FOLDER/children" \
  --data-urlencode "sort=updated" --data-urlencode "order=desc" --data-urlencode "limit=100"
```

```js
const DRIVE = 'https://drive.example.com'
const H = { Authorization: `Bearer ${process.env.DRIVE_TOKEN}` }

// Every item in a folder, a page at a time.
async function* children(folder) {
  let cursor = ''
  do {
    const q = new URLSearchParams({ limit: '200', ...(cursor && { cursor }) })
    const page = await (await fetch(`${DRIVE}/api/v1/nodes/${folder}/children?${q}`, { headers: H })).json()
    yield* page.items
    cursor = page.next_cursor
  } while (cursor)
}

for await (const item of children(process.argv[2])) console.log(item.kind, item.name)
```

```python
import os, requests
DRIVE = "https://drive.example.com"
H = {"Authorization": f"Bearer {os.environ['DRIVE_TOKEN']}"}

def children(folder):
    params = {"limit": 200}
    while True:
        page = requests.get(f"{DRIVE}/api/v1/nodes/{folder}/children", params=params, headers=H).json()
        yield from page["items"]
        if not page["next_cursor"]:
            return
        params["cursor"] = page["next_cursor"]
```

```json
{"items": [{"id": "01a201b8-fce5-700f-9e21-87f88c861e8c", "kind": "folder", "name": "Sub", "size": 0, "…": "…"},
           {"id": "01a201b8-fffa-7d3a-a0d6-6e3dd872264e", "kind": "file", "name": "big.bin", "size": 41943040, "…": "…"}],
 "next_cursor": "Mg"}
```

| Query | |
| --- | --- |
| `sort` | `name` (default), `updated` or `size`. Folders always come first. |
| `order` | `asc` or `desc`. |
| `limit` | 200 by default, 500 at most. |
| `cursor` | The `next_cursor` of the previous page. |

Each item is a [Node](api.md#core-shapes): its `role` and `can` say what you
may do with it, `uri` is its stable link, and `index_state` says whether
search can read it yet ([Index state](api.md#index-state)).

One item, with the folders above it:

`GET /api/v1/nodes/{id}`

```json
{"node": {"id": "01a201b8-fd78-795a-b75d-b37afba8a362", "kind": "file", "name": "notes.txt", "…": "…"},
 "path": [{"id": "01a201b3-68ef-717a-89f8-a34755ca2c80", "name": "Drive"},
          {"id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1", "name": "Docs examples"}]}
```

`path` runs from the top down to the item's folder. A folder you can't open
on the way shows as `{"id": null, "name": "…"}`.

## Go straight to a path or a link

`GET /api/v1/resolve` turns a path or a link someone pasted into the item:

```sh
# A path from the top of the drive:
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/resolve" \
  --data-urlencode "path=/Docs examples/notes.txt"

# A drive link (https://drive.example.com/n/<id>):
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/resolve" \
  --data-urlencode "uri=https://drive.example.com/n/01a201b8-fd78-795a-b75d-b37afba8a362"
```

The answer is the Node. Folder shortcuts along a path are followed; a path
that ends at a shortcut returns the shortcut itself. Anything missing, or
that you can't read, is 404 `not_found`.

To fetch a file's bytes by its path below a folder, without looking up its id
first:

`GET /api/v1/files/{folder}/{path…}`

```sh
curl -sS -L -H "Authorization: Bearer $DRIVE_TOKEN" -o notes.txt \
  "$DRIVE/api/v1/files/$FOLDER/notes.txt"
```

It answers 302 to a short-lived signed URL (hence `-L`). One URL-encoded name
per path segment; `.`, `..`, folders and anything unreadable are all 404. It
exists so programs that resolve relative references inside a file (a USD
stage's `../props/chair.usd`) can follow them.

## Recent, shared with you, and the trash

| To list | Call | How many |
| --- | --- | --- |
| Files changed recently that you can read | `GET /api/v1/recent` | newest 50 |
| Items shared with you directly, whose folder you can't open | `GET /api/v1/shared` | up to 500 |
| Trashed items you manage | `GET /api/v1/trash` | newest 500 |

These aren't paged: `next_cursor` is always `null`. Restore from the trash
with `POST /api/v1/nodes/{id}/restore`; `DELETE /api/v1/trash/{id}` deletes
for good.

## Pinned folders and what you opened

Both are yours alone: nobody else, admins included, can see them.

- **Pinned folders** are the sidebar's quick list. Pin a folder from its menu
  (Pin to sidebar), its Pin button, or press Shift+P in a folder. Drag pins,
  or press Alt+↑/↓ on one, to reorder. Pins follow a folder when it is
  renamed or moved. One that is trashed or no longer shared with you is set
  aside (the sidebar counts them, and offers to remove them) and comes back
  if the folder does. Move and copy dialogs offer your pinned folders and
  the last folders you picked. Through the API: `GET /api/v1/pins`.
- **Recent › Recently opened** lists folders you went to and files you
  previewed in the web app, newest first. It started with your own last 90
  days. Remove an item from its menu, pause it, or clear it on that page.
  It exists only in the web app; tokens can't read it.

Both are in [Pins and live activity](api.md#pins-and-live-activity).

## Search

`GET /api/v1/search?q=…` searches filenames, the text inside files (PDFs,
Office documents, transcripts, image descriptions) and their meaning, and
returns the best matches first.

```sh
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/search" \
  --data-urlencode "q=fire stair width" --data-urlencode "type=pdf,document" \
  --data-urlencode "folder_id=$FOLDER"
```

```js
const q = new URLSearchParams({ q: 'fire stair width', type: 'pdf,document' })
const res = await fetch(`${DRIVE}/api/v1/search?${q}`, { headers: H })
const { items, semantic } = await res.json()
if (!semantic) console.warn('meaning search is unavailable: keyword matches only')
for (const hit of items) console.log(hit.relevance.toFixed(2), hit.node.name, hit.snippets[0]?.text ?? '')
```

```python
r = requests.get(f"{DRIVE}/api/v1/search", headers=H,
                 params={"q": "fire stair width", "type": "pdf,document"})
r.raise_for_status()
for hit in r.json()["items"]:
    print(f"{hit['relevance']:.2f}", hit["node"]["name"], (hit["snippets"] or [{}])[0].get("text", ""))
```

```json
{"semantic": true, "reranked": true, "hidden": 0,
 "items": [{"node": {"id": "…", "name": "Spec.pdf", "…": "…"},
            "score": 1, "relevance": 0.88, "match": "both",
            "snippets": [{"text": "Fire-isolated stairs shall have a clear width of at least 1000 mm…",
                          "modality": "text", "locator": {"page": 12}}],
            "location": {"id": "…", "name": "Project Alpha"}}],
 "next_cursor": null}
```

| Field | Means |
| --- | --- |
| `semantic` | `false` when meaning search was unavailable and only words matched. Results are still valid; try again later for better ones. |
| `reranked` | `true` when a second model put the hits in order. |
| `hidden` | Weak matches held back. `all=1` returns them after the strong ones. A search about nothing in the drive returns no items and `hidden` > 0. |
| `score` | Relative to the first hit (1 is the first); never rises down the list. |
| `relevance` | Absolute, 0 to 1: 0.7 and up is strong, 0.4 and up good. Use this, not `score`, to decide whether a hit is worth showing. |
| `match` | `keyword`, `semantic`, `both`, or `filter` (no words, see below). |
| `name_match` | How the name matched: `exact`, `prefix`, `words` (every word starts a word of the name, any order), `contains`, `partial`, `typo` or `tag`. Absent when it didn't. |
| `snippets` | Up to two places where it matched, with a `locator` (page, slide, or seconds into a video). |
| `location` | The folder the item is in, when you can open it. |
| `path` | The folders above it, from the top, as breadcrumbs: a folder you can't open reads `…` with no id. |

**Names come first.** When a folder or file's name is what you typed, starts
with it, or holds every word you typed at the start of a word (in any
order), it ranks above files that only mention those words inside, folders
before files. Case, accents, punctuation and a file's extension don't count:
`avengers tower` finds the folder `Avengers Tower` first, `cafe` finds
`Café`, `stark residences` finds `stark-residences`.

Add `group=folders` to get matching folders separately, as `folders` (up to
5, each with its `path` and `pinned` when you pinned it) and `more_folders`;
they are then left out of `items`.

### Filters

Filters narrow a search, and on their own (no `q`) they list everything that
matches, newest first:

| Query | |
| --- | --- |
| `folder_id` | Only inside this folder. |
| `type` | Comma list of `folder image pdf document spreadsheet presentation drawing model video audio archive`. |
| `modified_after`, `modified_before` | `YYYY-MM-DD` or RFC 3339. |
| `owner` | `me`, or a user id: who created it. |
| `tag` | A [tag filter](guide-tags.md#find-items-by-tag), repeatable. |
| `limit` | 30 by default, 100 at most; 200 when there is no `q`. |

```sh
# Every document tagged client:acme in a folder, newest first, 50 a page:
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/search" \
  --data-urlencode "folder_id=$FOLDER" --data-urlencode "type=document" \
  --data-urlencode "tag=client:acme" --data-urlencode "limit=50"
```

```json
{"semantic": false, "reranked": false, "hidden": 0,
 "items": [{"node": {"name": "out.txt", "…": "…"}, "match": "filter", "…": "…"},
           {"node": {"name": "notes.txt", "…": "…"}, "match": "filter", "…": "…"}],
 "next_cursor": "Mg"}
```

A search with words is one page: ask for a bigger `limit` rather than a next
page. A search without words pages by `cursor` like a folder listing, and
says `capped: true` if it looked at only the newest 20,000 matches.

| Answer | Why |
| --- | --- |
| 422 "query is empty" | No `q` and no filter. |
| 422 "type must be one of …" | An unknown `type`. |
| 422 "cursor pages a browse (no q)" | A `cursor` sent with `q`. |
| 404 `not_found` | A `folder_id` you can't read, or outside a folder-limited token's folder. |

### Search as you type

`quick=1` matches filenames only (every word must appear), returns the best 8
(`limit` up to 20) in milliseconds, and isn't recorded. Use it for a search
box, debounced; run the full search when the person presses Enter. Once
typing pauses, `lite=1` looks inside files too and returns the best 3 (it
waits at most 400 ms for meaning search, and isn't recorded either).

```sh
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/search" \
  --data-urlencode "q=notes" --data-urlencode "quick=1"
```

## Saved searches

A saved search keeps a question, not its answers: whoever opens it gets the
results they themselves may read.

`POST /api/v1/saved-searches`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/saved-searches" -d '{
    "name": "Acme drafts", "type": ["document"], "modified_within_days": 30,
    "folder_id": "'"$FOLDER"'", "tags": ["client:acme"], "pinned": true}'
```

```json
{"id": "01a201db-213b-7b94-bb1b-a67bf22f880e", "name": "Acme drafts", "q": "", "type": ["document"],
 "modified_within_days": 30, "owner": null,
 "folder": {"id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1", "name": "Docs examples"},
 "tags": ["client:acme"], "columns": [], "group_by": "", "pinned": true, "mine": true,
 "created_by": {"id": "…", "name": "Ada"}, "created_at": "2026-11-22T06:04:27Z", "updated_at": "2026-11-22T06:04:27Z"}
```

Run it with `GET /api/v1/saved-searches/{id}/results`: the same shape as a
search, plus the definition in `search`. `modified_within_days` is relative,
so the results stay current. List yours and those shared with you with
`GET /api/v1/saved-searches`. Sharing, pinning and every field:
[Saved searches](api.md#saved-searches-smart-folders).

## Ask a folder

To answer a question from the files in a folder (or one file), fetch the
passages that answer it best and give them to your own model:

`GET /api/v1/nodes/{id}/passages`

```sh
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/nodes/$FOLDER/passages" \
  --data-urlencode "q=What is the minimum stair width?" --data-urlencode "k=8"
```

```json
{"semantic": true, "reranked": true, "scope": {"id": "…", "name": "CBUS"},
 "passages": [{"node_id": "…", "name": "Spec.pdf", "path": "/Projects/CBUS/Spec.pdf",
               "version_id": "…", "version": 3, "page": 12, "locator": {"page": 12},
               "text": "Fire-isolated stairs shall have a clear width of at least 1000 mm…",
               "score": 1.0, "relevance": 0.88, "match": "both",
               "link": "https://drive.example.com/n/…?page=12"}]}
```

`k` is 8 by default, 30 at most, with no more than 3 passages per file. Cite
`name`, `page` and `link` so a person can check the answer. An empty
`passages` list means nothing in the folder answers it. Over MCP this is the
`find_passages` tool ([MCP for the drive](guide-mcp.md#tools)).

## Related files and duplicates

| To find | Call |
| --- | --- |
| Files about the same thing as this one | `GET /api/v1/nodes/{id}/similar` |
| Copies of this file (exact, and near: a re-export, a light edit) | `GET /api/v1/nodes/{id}/duplicates` |
| Every set of duplicates in a folder | `GET /api/v1/duplicates` `?folder_id=…&kind=exact` or `kind=near` |

Related and near-duplicate results need the file's contents to be indexed:
until then they answer `semantic: false` and no items. Without `folder_id`,
`GET /api/v1/duplicates` covers the whole drive and is for admins only (403
"pick a folder" otherwise). Details: [Related files](api.md#related-files),
[Duplicates](api.md#duplicates).

## When search can't find a file

- Just uploaded? It is searchable by name at once and by content once
  `index_state` is `indexed`; while it is `pending` the drive is still
  reading it.
- `name_only`: nothing readable was found inside (a scan, a drawing);
  `skipped`: a kind of file search doesn't read (video, archives). Search
  finds these by name and tags only.
- Not visible to you? Search never returns what you can't read, and never
  says it exists.
