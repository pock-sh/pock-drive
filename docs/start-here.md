# Start here

Everything a script, a service or an AI agent needs before its first call to
the drive. The [HTTP API reference](api.md) lists every endpoint; the guides
walk through one task each.

## The short version

1. Make a token on the **Tokens** page (or let **Connect an app** make one).
2. Send it on every request: `Authorization: Bearer odt_…`.
3. Call `https://drive.example.com/api/v1/…` with JSON bodies.
4. Branch on the `error` code of any non-2xx answer.

```sh
export DRIVE=https://drive.example.com
export DRIVE_TOKEN=odt_…   # from the Tokens page; never commit it
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/me"
```

```js
// Node 20 or later, saved as me.mjs
const DRIVE = 'https://drive.example.com'
const res = await fetch(`${DRIVE}/api/v1/me`, { headers: { Authorization: `Bearer ${process.env.DRIVE_TOKEN}` } })
console.log(res.status, await res.json())
```

```python
# pip install requests
import os, requests
DRIVE = "https://drive.example.com"
r = requests.get(f"{DRIVE}/api/v1/me", headers={"Authorization": f"Bearer {os.environ['DRIVE_TOKEN']}"})
print(r.status_code, r.json())
```

The answer names you and your top folder:

```json
{"root_id": "01a201b3-68ef-717a-89f8-a34755ca2c80",
 "user": {"id": "01a201b3-6907-7480-8b26-61849bd51064", "email": "ada@example.com", "name": "Ada",
          "is_staff": true, "base_role": "member", "kind": "person",
          "capabilities": {"public_links": true, "upload_links": true, "api_access": true, "webhooks": true,
                           "mount": true, "manage_transforms": false, "access_check": false},
          "last_seen_at": "2026-11-22T05:27:09Z"}}
```

## Base URL

| What | Where |
| --- | --- |
| HTTP API | `https://drive.example.com/api/v1` |
| MCP for the drive | `https://drive.example.com/mcp` ([guide](guide-mcp.md)) |
| WebDAV | `https://drive.example.com/dav/` ([guide](guide-mount.md)) |
| Share links (no account) | `https://drive.example.com/api/public/links/{token}` ([guide](guide-sharing.md)) |
| These docs, raw, for agents | `https://drive.example.com/llms.txt` |

Every item has a stable address, `https://drive.example.com/n/<id>`, that
survives renames and moves. The API accepts it wherever it takes an id from a
person (`GET /api/v1/resolve?uri=`, MCP tools).

## Authenticate

Send an API token as a bearer token:

```http
Authorization: Bearer odt_5KFxNG…
```

- Tokens start with `odt_`. The `Bearer ` prefix is case-sensitive.
- A token acts as its owner, a person or a [service account](guide-services.md),
  and never has more access than they have. If an admin takes a capability
  away, or the person leaves, the token stops working.
- 401 `unauthenticated` means the token is missing, unknown, revoked or
  expired, or its owner may no longer use the API. Make a new one; retrying
  won't help.
- Browsers use the session cookie instead. A cookie request that isn't GET or
  HEAD must also send `X-Drive-Request: 1`; bearer requests never need it.

> **Warning:** a token is a password. Keep it in an environment variable or a
> secret store, never in code, a URL or a chat. These docs only ever show
> `odt_…` or `$DRIVE_TOKEN`.

## Tokens and scopes

Make tokens on the **Tokens** page, or with `POST /api/v1/tokens` from a
signed-in session ([reference](api.md#tokens)). A token can't make tokens.

| Setting | Effect |
| --- | --- |
| `read_only: true` | GET and HEAD only. Anything else is 403 `forbidden` "this token is read-only". Over MCP every write tool fails. |
| `root_node_id` | Only that folder and what is inside it; it is the token's top level. |
| `expires_at` | It stops working then. Leave it out for no expiry. |

What the token's owner may do at all is set by **capabilities**: `api_access`
to use tokens, `webhooks`, `public_links` and `upload_links` for share links,
`mount` for WebDAV, `manage_transforms`
([all of them](api.md#capabilities)). What they may do to an item is set by
their **role** on it: `viewer`, `contributor`, `editor` or `manager`. Every
item says what the caller can do in `can`:

```json
"role": "editor",
"can": {"read": true, "upload": true, "write": true, "delete": true, "share": false, "manage": false}
```

## Requests and answers

- JSON bodies, UTF-8, at most 1 MiB. Send `Content-Type: application/json`.
- A field the endpoint doesn't know is 422, so a typo can't be silently ignored:

  ```json
  {"error": "invalid", "message": "invalid JSON body: json: unknown field \"colour\""}
  ```

- Timestamps are RFC 3339 in UTC. Ids are UUIDv7 strings.
- Creating something answers 201 with it; deleting answers 204 with no body.

## Errors

Every error is JSON with a stable code and a message for people:

```json
{"error": "name_conflict", "message": "an item with that name already exists"}
```

Branch on `error`, show `message`. The ones you will meet first:

| Status | `error` | What to do |
| --- | --- | --- |
| 401 | `unauthenticated` | Check the token; make a new one. |
| 403 | `forbidden` | Not allowed: a read-only token, a missing capability, or not enough role. The message says which. |
| 404 | `not_found` | It doesn't exist, **or you can't read it**: the drive never says which. |
| 409 | `name_conflict` | The name is taken in that folder. Send `conflict: "rename"` or pick another name. |
| 409 | `version_conflict` | Someone saved the file since you read it. Read it again, redo your change. |
| 422 | `invalid` | The request breaks a rule. The message says which. |
| 423 | `legal_hold`, `retention_period`, `writes_paused`, `managed` | The item is locked. Don't retry. |
| 429 | `rate_limited` | Wait `Retry-After` seconds. |
| 503 | `access_unavailable`, `building`, `query_timeout` | Temporary. Retry with backoff. |

The full list is in the [reference](api.md#error-codes).

## Paging

Lists answer one page and a cursor:

```json
{"items": [{"id": "…", "kind": "folder", "name": "Sub"}, {"id": "…", "kind": "file", "name": "big.bin"}],
 "next_cursor": "Mg"}
```

Pass `cursor=<next_cursor>` to get the next page; stop when `next_cursor` is
`null`. Cursors are opaque: don't build or change them. `limit` sets the page
size up to each endpoint's maximum (folder listings: 200 by default, 500 at
most); a larger value falls back to the default rather than the maximum.

```sh
cursor=""
while :; do
  page=$(curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/nodes/$FOLDER/children" \
    --data-urlencode "limit=200" ${cursor:+--data-urlencode "cursor=$cursor"})
  echo "$page" | jq -r '.items[].name'
  cursor=$(echo "$page" | jq -r '.next_cursor // empty')
  [ -z "$cursor" ] && break
done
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

A few lists (trash, shared with me, recent) are not paged: they return up to
a fixed number of items and `next_cursor: null`. Activity pages can come back
short, even empty, with a cursor: keep going until it is null.

## Rate limits

Signed-in API calls (`/api/v1`) are not rate-limited. These are, per client
IP, at 120 requests a minute:

- share links (`/api/public/links/…`) and `/api/oembed`,
- device linking (`/api/mount/v1/link`, `/api/mount/v1/link/token`),
- the address search (`GET /api/v1/geocode`, per person).

Over the limit the answer is 429 `rate_limited`, usually with
`Retry-After: 60`.

## Conditional writes and retries

**Replace a file only if it hasn't changed.** Every file has a
`current_version.id`. Upload with `conflict: "new_version"` and
`base_version_id` set to the version you read: if anyone saved in between,
the drive refuses with 409 `version_conflict` and keeps both copies apart.
The [upload guide](guide-files.md#replace-a-file-only-if-it-hasn-t-changed)
shows it end to end.

| Where | How |
| --- | --- |
| Uploads | `conflict: "new_version"` + `base_version_id` → 409 `version_conflict` |
| WebDAV `PUT` | `If-Match: "v-<version id>"` → 412 if it changed |

Renames, moves and deletes have no precondition: the last one wins.

**Retrying safely.**

- GET, HEAD, PUT of a part to a signed URL, and completing an upload are safe
  to repeat. Completing twice returns the same file.
- Uploads resume: start again with the same `fingerprint` and the drive hands
  back the unfinished upload (`resumed: true`) and only the missing parts.
- `POST /api/v1/nodes/{id}/copy` takes an `Idempotency-Key` header (up to 200
  characters, kept 24 hours): repeating it returns the first copy with
  `Idempotent-Replayed: true`, and `GET /api/v1/copy-requests/{key}` says
  what became of it.
- Other creates aren't idempotent. After a network error, check before
  retrying: list the folder, or `GET /api/v1/resolve?path=…`.

## Downloads

`GET /api/v1/nodes/{id}/download` streams the bytes with a strong `ETag`
(`"v-<version id>"`), one byte range per request (`Range`, `If-Range`) and
304 for `If-None-Match`, so a long download can resume. `…/content` answers
a 302 to a short-lived signed URL instead, for previews. See
[Upload and download files](guide-files.md).

## Live changes

- **Webhooks** post changes in a folder to your URL, signed
  ([guide](guide-webhooks.md)).
- **`GET /api/v1/stream`** is a Server-Sent Events stream of changes the
  caller can read, for apps that stay open ([reference](api.md#live-updates)).

## Next

| To | Read |
| --- | --- |
| Upload, replace and download files | [Upload and download files](guide-files.md) |
| Find things | [Browse and search](guide-browse-and-search.md) |
| Share with people or by link | [Share with people and links](guide-sharing.md) |
| Run a service against the drive | [Service accounts and access checks](guide-services.md) |
| Read and write a SQLite file in the drive (when enabled) | [Databases: query and write SQLite files](guide-databases.md) |
| Connect an AI agent | [MCP for the drive](guide-mcp.md) |
| Look up an endpoint | [HTTP API reference](api.md) |
