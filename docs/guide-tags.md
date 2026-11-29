# Tags

Tags are labels on files and folders, for classifying and filtering:
`status:draft`, `client:Acme`, `model.category.furniture.chair`. There is no
list to set up first: a tag exists once something carries it. Nothing is
tagged automatically.

Set these once (see [Start here](start-here.md)):

```sh
export DRIVE=https://drive.example.com
export DRIVE_TOKEN=odt_…
```

## What a tag looks like

A tag is a **label**, `name`, or a **property**, `name:value`.

| Tag | Kind | Reads as |
| --- | --- | --- |
| `urgent` | label | it is urgent |
| `model.category.furniture.chair` | label | a chair, in the category tree |
| `status:draft` | property | its status is draft |
| `maker:Herman Miller` | property | its maker is Herman Miller |
| `model.width:120` | property | its width is 120 (a number) |

- **Names** are lower case: 1 to 8 parts joined by dots, each part letters,
  digits, `_` and `-`, starting with a letter or digit (at most 40 characters
  a part, 120 in all). What you send is lower-cased and trimmed.
- **Values** come after the first colon: up to 200 characters, kept as typed
  and compared ignoring case. A value that is a number is also stored as one,
  for ranges and sorting.
- Use dots for a category you drill into, a colon to pick one value of many.
- An item holds up to 100 tags of its own. Shortcuts can't be tagged.

A malformed tag is 422:

```json
{"error": "invalid", "message": "“Bad Tag!”: tag name segments use a-z, 0-9, _ and - and start with a letter or digit"}
```

## Tag an item

> **Permission:** edit rights on the item (the same as renaming it). A
> read-only token can't tag.

`POST /api/v1/nodes/{id}/tags`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FILE/tags" -d '{"add": ["status:draft", "project.docs"]}'
```

```js
const res = await fetch(`${DRIVE}/api/v1/nodes/${file}/tags`, {
  method: 'POST',
  headers: { ...H, 'Content-Type': 'application/json' },
  body: JSON.stringify({ add: ['status:draft', 'project.docs'] }),
})
const { tags, hints } = await res.json()
```

```python
r = requests.post(f"{DRIVE}/api/v1/nodes/{file}/tags", headers=H,
                  json={"add": ["status:draft", "project.docs"]})
r.raise_for_status()
tags, hints = r.json()["tags"], r.json()["hints"]
```

The answer is the item's tags after the change:

```json
{"tags": [{"tag": "project.docs", "name": "project.docs", "source": "integration",
           "set_by": {"id": "01a201b3-6907-7480-8b26-61849bd51064", "name": "Ada"}, "at": "2026-11-22T05:27:12Z"},
          {"tag": "status:draft", "name": "status", "value": "draft", "source": "integration",
           "set_by": {"id": "01a201b3-6907-7480-8b26-61849bd51064", "name": "Ada"}, "at": "2026-11-22T05:27:12Z"}],
 "hints": []}
```

One request can do three things, applied in this order:

| Verb | Does |
| --- | --- |
| `remove` | Takes off exactly those tags. Removing one the item doesn't have is fine. |
| `set` | For each property, replaces all its values: `{"set": ["status:review"]}` swaps `status:draft` for `status:review`. |
| `add` | Adds tags and keeps the rest. A property can hold several values (`material:oak` and `material:leather`). |

`source` records how a tag was written: `integration` from an API token,
`model` over MCP, `person` from the web app or a mounted drive.

Read an item's tags with `GET /api/v1/nodes/{id}/tags`. Every item the API
returns also carries them in `tags`.

### Many items at once

`POST /api/v1/tags/apply` takes the same verbs and 1 to 500 `ids`:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/tags/apply" \
  -d '{"ids": ["01a201bb-85f3-7860-97e8-685e4fd051e0", "01a201bb-b285-7a0a-a4cd-e6c5b3935991"], "add": ["model.width:120"]}'
```

```json
{"items": [{"id": "01a201bb-85f3-7860-97e8-685e4fd051e0", "tags": [{"tag": "model.width:120", "name": "model.width", "value": "120", "num": 120, "…": "…"}, "…"]},
           {"id": "01a201bb-b285-7a0a-a4cd-e6c5b3935991", "tags": ["…"]}],
 "hints": []}
```

It is all or nothing: if any item can't be tagged (missing, a shortcut, no
edit rights), nothing is written and the error names that item.

## Folder tags apply inside

A folder's tags count for everything in it. Nothing is copied, so moving a
file changes what it inherits. Tagging a folder `client:Acme` and reading a
file inside:

```json
{"tags": [{"tag": "status:review", "name": "status", "value": "review", "source": "integration", "…": "…"},
          {"tag": "client:Acme", "name": "client", "value": "Acme", "source": "integration", "…": "…",
           "inherited_from": {"id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1", "name": "Docs examples"}},
          {"tag": "project.docs", "name": "project.docs", "source": "integration", "…": "…",
           "inherited_from": {"id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1", "name": "Docs examples"}}]}
```

- Labels add up from every level.
- For a property the nearest level wins: a file's own `status:done` hides its
  folder's `status:draft`.
- An inherited tag can only be removed from the folder it comes from.
- `inherited_from` is `{}` when you can't open that folder.

## "Did you mean"

A new tag that looks like one already in use comes back with a **hint**. The
tag is still written:

```json
"hints": [{"tag": "client.acme", "did_you_mean": ["client:Acme"], "reason": "label_or_property"}]
```

`reason` is `similar_name` (a near-identical name), `similar_value` (a
near-identical value of the same property) or `label_or_property` (the same
words written the other way). To refuse instead, send `"strict": true`:
nothing is written and the answer is 409:

```json
{"error": "similar_tag_exists",
 "message": "“client.acme” looks like “client:Acme”, which is already in use. Use that, or send it again without strict to make a new tag.",
 "hints": [{"tag": "client.acme", "did_you_mean": ["client:Acme"], "reason": "label_or_property"}]}
```

An agent or an import should send `strict` and ask a person when it gets a
409, so the vocabulary doesn't fill with near-duplicates.

## See which tags are in use

| To | Call |
| --- | --- |
| The top of the tree, most used first | `GET /api/v1/tags` |
| The names below one | `GET /api/v1/tags?prefix=project` |
| Autocomplete across names and values | `GET /api/v1/tags?q=acm` |
| A property's values (and its range, if numeric) | `GET /api/v1/tags/values?name=model.width` |
| Counts of every tag across a search's results | `GET /api/v1/tags/facets` (takes the search parameters) |

```jsonc
// GET /api/v1/tags
{"items": [{"name": "client", "segment": "client", "count": 13, "has_children": false, "has_values": true},
           {"name": "project", "segment": "project", "count": 13, "has_children": true, "has_values": false},
           {"name": "status", "segment": "status", "count": 1, "has_children": false, "has_values": true}]}

// GET /api/v1/tags?q=acm
{"matches": [{"tag": "client:Acme", "count": 13}]}

// GET /api/v1/tags/values?name=model.width
{"name": "model.width", "count": 2, "values": [{"value": "120", "count": 2}], "numeric": true, "min": 120, "max": 120}
```

`folder_id` limits any of these to one folder. Counts include only items you
can read, inherited tags included, and stop at 1,000: a count of 1000 with
`more: true` means "1,000 or more".

## Find items by tag

Pass tag filters to search as `tag`, repeated:

```sh
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/search" \
  --data-urlencode "tag=client:acme" --data-urlencode "tag=-status:done" \
  --data-urlencode "tag=model.width:>100"
```

| Filter | Matches |
| --- | --- |
| `model.category.furniture` | that label, or anything below it |
| `client:acme` | that value (ignoring case) |
| `client:*` | any value of the property |
| `model.width:>100`, `:>=`, `:<`, `:<=` | a number in range |
| `model.width:50..120` | a number between, inclusive |
| `-status:done` | not matching (any filter, negated) |

Filters on the same property, or on labels with the same parent, are OR-ed;
the rest are AND-ed: `tag=category.chair&tag=category.table&tag=client:acme`
is "chairs or tables, for Acme". Up to 20 filters. With no `q` it lists every match, newest first
(or `sort=tag:model.width` to order by a property), paged by `next_cursor`.
In a search box, type them as `tag:client:acme`. The full rules:
[Filters](api.md#filters).

## Suggested tags

`GET /api/v1/nodes/{id}/tag-suggestions` offers tags that similar files and
the file's neighbours carry:

```json
{"items": [{"tag": "model.category.furniture", "support": 5, "of": 8, "from": "similar"}]}
```

`support` of `of` is how much of the evidence carries the tag; `from` is
`similar` or `folder`. Nothing is applied: tag the ones you accept.

## Who may write which tags

Anyone who can edit an item may tag it, unless an admin has set a
**namespace rule**: a prefix such as `compliance` that only admins, or only
one service account, may write. A write a rule doesn't allow is 403
`forbidden`, naming the prefix. Because folder tags apply inside, a rule also
stops someone putting files into a folder that carries a protected tag.
`GET /api/v1/tag-rules` lists the rules; see [Rules](api.md#rules).

## Tags elsewhere

- **Uploads** take `tags` at the start and apply them when the upload
  completes ([Upload and download files](guide-files.md)).
- **MCP** has `list_tags`, `tag_items` and `suggest_tags`, and `search` and
  `list_folder` take tag filters ([MCP for the drive](guide-mcp.md#tools)).
- **Webhooks and activity** record `node.tagged` and `node.untagged`.
- **Share links** never show tags to visitors.

Everything else, including admin renames and merges:
[Tags](api.md#tags).
