# Share with people and links

There are two ways to share:

- **Access** gives a person, a group or all staff a role on a folder or
  file. They sign in and see it as part of their drive.
- **A share link** lets anyone with the URL open, download or upload, with
  no account: for clients, consultants and anyone outside the organisation.

Set these once (see [Start here](start-here.md)):

```sh
export DRIVE=https://drive.example.com
export DRIVE_TOKEN=odt_…
```

## Roles

A role given on a folder applies to everything inside it.

| Role | May |
| --- | --- |
| `viewer` | Open, preview and download. |
| `contributor` | As viewer, plus upload and make folders; rename, move and delete only what they created. |
| `editor` | As contributor, for everything: rename, move, delete, tag, new versions. |
| `manager` | As editor, plus give and remove access, make share links, and restrict the folder. |

A few people are capped whatever they are given: guests (people outside
Pock) never get more than `editor`, a service account never gets `manager`,
and someone whose changes an admin has paused can only read. Every item says
what the caller holds in `role` and `can`.

## See who has access

`GET /api/v1/nodes/{id}/access`

```json
{"effective_role": "manager", "restricted": false, "in_restricted": false,
 "direct": [{"id": "01a201b8-fc90-7b71-abb3-9c005cadc464", "node_id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1",
             "principal_type": "user", "role": "manager",
             "principal": {"id": "01a201b3-6907-7480-8b26-61849bd51064", "name": "Ada", "email": "ada@example.com"},
             "created_by": {"id": "01a201b3-6907-7480-8b26-61849bd51064", "name": "Ada"},
             "created_at": "2026-11-22T05:27:10Z", "expires_at": null}],
 "inherited": [{"id": "01a201b3-68f5-7ce4-9b75-328bafa09a99", "node_id": "01a201b3-68ef-717a-89f8-a34755ca2c80",
                "principal_type": "all_staff", "role": "contributor", "principal": null,
                "created_by": null, "created_at": "2026-11-22T05:21:04Z", "expires_at": null,
                "from": {"id": "01a201b3-68ef-717a-89f8-a34755ca2c80", "name": "Drive"}}],
 "links": []}
```

- `direct` are grants on this item, `inherited` come from the folders above
  (`from` says which).
- `links` are its share links, shown to managers only.
- `in_restricted` is true when this item or a folder above it is restricted.

## Give someone access

> **Permission:** the `manager` role on the item.

Find the person or group first. `GET /api/v1/principals?q=` matches names
and email addresses and returns up to 20 of each:

```sh
curl -sS -G -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/principals" --data-urlencode "q=casey"
```

```json
{"users": [{"id": "01a201b3-690b-7c0d-a952-df814e875062", "name": "Casey Contractor",
            "email": "casey@example.com", "kind": "person", "base_role": "guest", "…": "…"}],
 "groups": []}
```

Then grant a role:

`POST /api/v1/nodes/{id}/grants`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FOLDER/grants" \
  -d '{"principal_type": "user", "principal_id": "01a201b3-690b-7c0d-a952-df814e875062",
       "role": "viewer", "expires_at": "2027-03-01T00:00:00Z"}'
```

```js
const res = await fetch(`${DRIVE}/api/v1/nodes/${folder}/grants`, {
  method: 'POST',
  headers: { ...H, 'Content-Type': 'application/json' },
  body: JSON.stringify({ principal_type: 'user', principal_id: personId, role: 'viewer', expires_at: '2027-03-01T00:00:00Z' }),
})
if (!res.ok) throw new Error((await res.json()).message)
const grant = await res.json()
```

```python
r = requests.post(f"{DRIVE}/api/v1/nodes/{folder}/grants", headers=H, json={
    "principal_type": "user", "principal_id": person_id,
    "role": "viewer", "expires_at": "2027-03-01T00:00:00Z"})
r.raise_for_status()
grant = r.json()
```

```json
{"id": "01a201db-1a20-7cb9-b566-8a0b8c54d27f", "node_id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1",
 "principal_type": "user", "role": "viewer",
 "principal": {"id": "01a201b3-690b-7c0d-a952-df814e875062", "name": "Casey Contractor", "email": "casey@example.com"},
 "created_by": {"id": "…", "name": "Ada"}, "created_at": "2026-11-22T06:04:26Z",
 "expires_at": "2027-03-01T00:00:00Z"}
```

| Field | |
| --- | --- |
| `principal_type` | `user` (a person or a service account), `group`, or `all_staff` (everyone in the organisation; no `principal_id`). |
| `principal_id` | The user or group id. |
| `role` | `viewer`, `contributor`, `editor` or `manager`. |
| `expires_at` | Optional, in the future. The grant ends then. |

Granting again to the same person changes their role in place (the same grant
id comes back). Leaving `expires_at` out keeps the expiry they had; `null`
removes it. Remove a grant with `DELETE /api/v1/grants/{id}` (204).

| Answer | Why |
| --- | --- |
| 422 "role must be viewer, contributor, editor or manager" | A misspelt role. |
| 422 "unknown person" / "unknown group" | The id isn't a current user or group. |
| 422 "a service account can be … not a manager" | Service accounts can't manage. |
| 403 `forbidden` | You aren't a manager of the item. |

## Restricted folders

Normally a folder's access flows down into everything inside it. Restricting
a folder stops that: only grants made on the folder itself, or inside it,
count there.

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X PATCH "$DRIVE/api/v1/nodes/$FOLDER" -d '{"restricted": true}'
```

- It needs the `manager` role. Whoever restricts it is kept on as a direct
  manager, so they can't lock themselves out.
- People who had access only through a folder above lose it at once. Give
  back access to those who need it with grants on the folder.
- Admins can still open a restricted folder, and every such action is
  recorded as an override.
- `{"restricted": false}` lets access flow down again.

## Share links

> **Permission:** the `manager` role on the item, plus the `public_links`
> capability for view and download links, or `upload_links` for upload
> links. An admin sets capabilities.

| Mode | A visitor can |
| --- | --- |
| `view` | Open and preview the file, or browse the folder and preview what is in it. No download. |
| `download` | Everything `view` allows, plus download files and a folder as a zip. |
| `upload` | Upload files into the folder. They can't see what is already there. Folders only. |

`POST /api/v1/nodes/{id}/links`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FILE/links" \
  -d '{"mode": "download", "password": "correct horse", "expires_at": "2027-01-01T00:00:00Z"}'
```

```json
{"id": "01a201b9-04dd-7c19-ac7b-6f37a55e2264", "node_id": "01a201b8-fd78-795a-b75d-b37afba8a362",
 "mode": "download", "url": "https://drive.example.com/s/Nm2C…", "token_url": "https://drive.example.com/s/Nm2C…",
 "has_password": true, "expires_at": "2027-01-01T00:00:00Z", "max_uses": null, "uses": 0,
 "created_by": {"id": "…", "name": "Ada"}, "created_at": "2026-11-22T05:27:12Z", "revoked_at": null,
 "slug": null, "message": null, "node_name": "notes.txt", "node_kind": "file", "node_path": "/Docs examples/notes.txt"}
```

Send `url` to the people you are sharing with. Anyone who has it can use
it, so treat it like a password.

| Field | |
| --- | --- |
| `mode` | `view`, `download` or `upload` (required). |
| `password` | At least 6 characters. Visitors type it once per browser; it lasts 12 hours. |
| `expires_at` | In the future. Leave it out for a link that doesn't expire. |
| `max_uses` | At least 1. Each download, and each completed upload, uses one; opening and previewing don't. |
| `slug` | A readable address instead of the random one: `https://drive.example.com/s/q3-report`. 3 to 48 lower-case letters, digits and dashes. |
| `message` | A note shown at the top of the link's page (simple HTML, up to 20,000 characters). |

| Answer | Why |
| --- | --- |
| 422 "passwords need at least 6 characters" | |
| 422 "upload links must point at a folder" | |
| 422 "expiry is in the past" / "max_uses must be at least 1" | |
| 409 `name_conflict` | The `slug` is taken by another live link. |
| 403 "you can't create share links" / "… upload links" | You lack the capability. |

A link stops working when it expires or is used up (410 `link_expired`), is
revoked (404), or when whoever made it is no longer a manager of the item,
loses the capability, or leaves (404). Over MCP, `share_link_create` makes a
link ([MCP for the drive](guide-mcp.md#tools)).

## Open a link without an account

A link's page is `https://drive.example.com/s/{token}`. Programs use the public
API under `/api/public/links/{token}`, where `{token}` is the last part of the
URL (or the slug). These calls take no `Authorization` header, and are
limited to 120 a minute per IP address.

`GET /api/public/links/{token}`

```json
{"mode": "download", "name": "notes.txt", "requires_password": true}
```

A password link says only its name until it is unlocked:

`POST /api/public/links/{token}/unlock`

```sh
LINK=Nm2C…   # the token from the link's URL
curl -sS -c link.cookies -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/public/links/$LINK/unlock" -d '{"password": "correct horse"}'
# 204, and a cookie for this link, valid 12 hours

curl -sS -b link.cookies "$DRIVE/api/public/links/$LINK"
curl -sS -b link.cookies -o notes.txt "$DRIVE/api/public/links/$LINK/download"
```

```json
{"mode": "download", "requires_password": false, "expires_at": "2027-01-01T00:00:00Z", "uses_limited": false,
 "node": {"id": "01a201b8-fd78-795a-b75d-b37afba8a362", "name": "notes.txt", "kind": "file",
          "size": 13, "mime": "text/plain", "updated_at": "2026-11-22T05:27:10Z", "thumbnail": false}}
```

A wrong password is 403 `forbidden` "wrong password" (and shows in the link's
activity). Any other call on a locked link is 401 `link_password_required`.

| To | Call |
| --- | --- |
| List a shared folder (or a folder inside it) | `GET /api/public/links/{token}/children` `?folder_id=` |
| Preview a file | `GET /api/public/links/{token}/content` `?node_id=` → 302 |
| Download a file (resumable) | `GET /api/public/links/{token}/download` `?node_id=` |
| Download a folder as a zip | `GET /api/public/links/{token}/zip` |

`node_id` picks a file inside a shared folder; leave it out for a shared file.
A visitor never sees restricted folders inside a shared folder, nor tags.
`view` links answer 403 to download and zip.

### Upload through a link

An upload link takes the same three steps as an
[ordinary upload](guide-files.md#upload-a-small-file), without a token:

```sh
LINK=c9NV…   # an upload link's token
curl -sS -H "Content-Type: application/json" -X POST "$DRIVE/api/public/links/$LINK/uploads" \
  -d '{"name": "signed.pdf", "size": 52345, "mime": "application/pdf"}'
# PUT the bytes to the "url" it returns, with its "headers", then:
curl -sS -H "Content-Type: application/json" -X POST "$DRIVE/api/public/links/$LINK/uploads/$UPLOAD_ID/complete" -d '{}'
```

```json
{"name": "signed.pdf", "size": 52345}
```

Large files go in parts as usual (`POST /api/public/links/{token}/uploads/{id}/parts`).
With notifications on, the first upload's result has a `session_id`: send it
with each later file (and an optional `uploader_name`) so the batch reaches
the link's subscribers as one notification, then
`POST /api/public/links/{token}/sessions/{id}/finish`. See
[Notifications](guide-notifications.md).
A name already in the folder gets a free one (`signed (1).pdf`), so a visitor
never replaces anything. Empty files are refused.

## Manage links

| To | Call |
| --- | --- |
| List an item's links, revoked ones included | `GET /api/v1/nodes/{id}/links` |
| Change one (password, expiry, uses, slug, message; view ↔ download) | `PATCH /api/v1/links/{id}` |
| Revoke one | `DELETE /api/v1/links/{id}` |
| See who opened, previewed and downloaded | `GET /api/v1/nodes/{id}/share-activity` |

```sh
# Turn a view link into a download link with a readable address:
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X PATCH "$DRIVE/api/v1/links/$LINK_ID" -d '{"mode": "download", "slug": "q3-report"}'
```

Setting a new password signs out everyone who unlocked the old one. An upload
link can't become a view or download link, nor the other way round: make a
new one. Every field and the activity report:
[Share links](api.md#share-links).
