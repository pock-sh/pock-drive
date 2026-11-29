# Mount the drive and WebDAV

The drive is also a WebDAV share at `/dav/`, so macOS Finder, Windows File
Explorer, rclone and scripts can open it like a disk, with nothing to
install. You see what you can see in the web app: your top level, with items
others shared with you in **Shared with me**.

> **Permission:** a token whose owner has the `api_access` and `mount`
> capabilities. Members have both; guests have `mount` only when an admin
> turns it on. A read-only token can browse and open files, and every write
> answers 403.

## The address and signing in

| | |
| --- | --- |
| Address | `https://drive.example.com/dav/` |
| User name | anything (your email is fine) |
| Password | an API token, `odt_…` ([make one](start-here.md#tokens-and-scopes)) |

The easiest way is **Connect an app** in the drive's menu: it makes a token
for the computer and shows these steps with your address filled in.
`Authorization: Bearer odt_…` works too, for scripts. Without credentials, or
with a bad token, the answer is 401 with
`WWW-Authenticate: Basic realm="Pock Drive"`. A revoked token stops working
within 15 seconds.

## macOS Finder

1. In Finder choose **Go → Connect to Server** (⌘K).
2. Enter `https://drive.example.com/dav/` and click **Connect**.
3. Choose **Registered User**, enter any name and paste the token as the
   password. Tick **Remember this password in my keychain**.

The drive then stays in the sidebar under **Locations**. Finder's own files
(`.DS_Store`, `._*` and the like) are never stored, so Finder tags and other
extended attributes don't survive.

## Windows

In File Explorer, right-click **This PC**, choose **Map network drive…**,
enter `https://drive.example.com/dav/` as the folder, tick **Connect using
different credentials**, and sign in with any name and the token. Or, in
Command Prompt or PowerShell:

```sh
net use W: https://drive.example.com/dav/ /user:pock "odt_…" /persistent:yes
```

- Windows' WebDAV client refuses files over its `FileSizeLimitInBytes`,
  50,000,000 bytes (50 MB) by default, with "The file size exceeds the limit
  allowed and cannot be saved". Don't assume a newer Windows raised it: check
  with `reg query HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`.
  It also refuses a folder listing larger than `FileAttributesLimitInBytes`
  (1,000,000 bytes by default, about 1,500 items here): the folder looks
  empty or "not accessible". To raise both, in an administrator Command
  Prompt (this disconnects the mapped drive, so stop any copy first):

  ```sh
  reg add HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters /v FileSizeLimitInBytes /t REG_DWORD /d 4294967295 /f
  reg add HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters /v FileAttributesLimitInBytes /t REG_DWORD /d 50000000 /f
  net stop webclient
  net start webclient
  ```

  4,294,967,295 bytes (just under 4 GB) is the most Windows allows: copy
  anything bigger, and large folder trees, through the web app (drag the
  folder in) or the [upload API](guide-files.md#upload-a-large-file-in-parts),
  or use rclone (below).
- "The folder you entered does not appear to be valid" means the WebClient
  service is off: `sc config webclient start= auto` then `net start webclient`,
  as administrator.

## rclone

```sh
rclone config create pock webdav url=https://drive.example.com/dav/ vendor=other user=pock pass="$DRIVE_TOKEN" --obscure
rclone lsd pock:
rclone copy ./renders "pock:Projects/435 Bourke/Renders" --progress
```

## From a script

WebDAV is plain HTTP: list with `PROPFIND`, read with `GET`, write with
`PUT`. Paths are the names you see, URL-encoded.

```sh
DAV=https://drive.example.com/dav
# List a folder (Depth 1 = the folder and its children):
curl -sS -u "me:$DRIVE_TOKEN" -X PROPFIND -H "Depth: 1" "$DAV/Docs%20examples/"
# Read and write a file:
curl -sS -u "me:$DRIVE_TOKEN" -o notes.txt "$DAV/Docs%20examples/notes.txt"
curl -sS -u "me:$DRIVE_TOKEN" -T notes.txt "$DAV/Docs%20examples/notes.txt"   # 201 new, 204 new version
```

```js
// Node 20+: save only if nobody changed the file since we read it.
const DAV = 'https://drive.example.com/dav'
const auth = { Authorization: `Bearer ${process.env.DRIVE_TOKEN}` }
const url = `${DAV}/Docs%20examples/notes.txt`

const got = await fetch(url, { headers: auth })
const etag = got.headers.get('etag') // "v-<version id>"
const text = (await got.text()) + 'one more line\n'

const put = await fetch(url, { method: 'PUT', headers: { ...auth, 'If-Match': etag }, body: text })
if (put.status === 412) console.log('someone saved it first: read it again and redo the change')
else console.log(put.status, put.headers.get('etag'))
```

```python
# pip install requests: save only if nobody changed the file since we read it.
import os, requests
DAV = "https://drive.example.com/dav"
auth = ("me", os.environ["DRIVE_TOKEN"])
url = f"{DAV}/Docs%20examples/notes.txt"

got = requests.get(url, auth=auth)
etag = got.headers["ETag"]  # "v-<version id>"
put = requests.put(url, auth=auth, headers={"If-Match": etag}, data=got.content + b"one more line\n")
if put.status_code == 412:
    print("someone saved it first: read it again and redo the change")
else:
    print(put.status_code, put.headers["ETag"])
```

A `PROPFIND` answer (207) describes each entry; a file's `getetag` is the
same `"v-<version id>"` the API uses:

```xml
<D:response><D:href>/dav/Docs%20examples/notes.txt</D:href><D:propstat><D:prop>
  <D:displayname>notes.txt</D:displayname><D:getcontentlength>13</D:getcontentlength>
  <D:getcontenttype>text/plain</D:getcontenttype>
  <D:getetag>"v-01a201b8-fec9-749b-be49-13f3dd03c2ef"</D:getetag>
  <D:getlastmodified>Sun, 22 Nov 2026 05:27:10 GMT</D:getlastmodified><D:resourcetype/>
</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
```

## Conditional saves

| Send | Effect |
| --- | --- |
| `If-Match: "v-<version id>"` | Saves only if that is still the current version; otherwise 412 and nothing changes. |
| `If-None-Match: *` | Creates only; 412 if the name exists. |
| `Overwrite: F` on `MOVE` | Refuses to replace an existing destination (412). |

Every `PUT` over an existing file is a new version, never an overwrite: older
versions stay in the file's history.
A `PUT` of exactly the bytes the file already has (copying a folder over
again and choosing Replace) changes nothing: 204, the same ETag, no new
version.

## What each method does

| Method | Does | Answers |
| --- | --- | --- |
| `PROPFIND` | List a folder (`Depth: 0` or `1`) | 207; `Depth: infinity` is 403 |
| `GET`, `HEAD` | Read a file, one byte range per request | 200, 206, 304 |
| `PUT` | Create or save a new version; `X-OC-Mtime` (Unix seconds) keeps the file's own date | 201 new, 204 replaced, 412 stale |
| `MKCOL` | New folder | 201; 405 when the name exists, 409 when the parent doesn't |
| `MOVE` | Rename or move (`Destination` header) | 201 / 204 |
| `COPY` | Copy a file (not a folder: 501) | 201 / 204 |
| `DELETE` | Move to the trash, restorable from the web app | 204 |
| `LOCK`, `UNLOCK`, `PROPPATCH` | What Finder and Office send around saves. Windows' `Win32LastModifiedTime` is kept as the file's date, which `getlastmodified` then shows | |

Other refusals: 403 not allowed (or a read-only token), 423 locked, held or
under retention, 507 over quota, 503 when access control can't be reached
(so Finder doesn't ask for a new password).

In a folder a service manages ([Managed folders](api.md#managed-folders)),
new files and folders, renames, moves, copies in and deletes are 403 for
everyone but the service: Explorer shows "You need permission to perform
this action" (Try Again does the same thing; Skip or Cancel), and Finder says
the operation can't be completed because you don't have permission. Opening
files and saving over ones you can edit work as usual, except in apps that
save by writing a temporary file and renaming it over the original (many
macOS apps, some editors): there the save fails with the same permission
message and nothing changes, so save a copy elsewhere and upload it over the
file in the web app. The drive app greys
out new items there. Browsing never shows an error: the bookkeeping files
Finder and Explorer write (`.DS_Store`, `desktop.ini`, `Thumbs.db`, …) are
accepted and dropped there. Ask the folder's manager to make the change, or put the
file where the folder's note says. Locks bind WebDAV clients only;
the web app and API ignore them. A file can be up to about 300 GB over
WebDAV. The full method reference is [WebDAV](api.md#webdav).

## Useful paths

- **A folder by id**, stable across renames: `/dav/_id/{folder_id}/` and any
  path below it.
- **A token limited to a folder** (`root_node_id`) sees that folder as `/dav/`.
- **Generated folders** ([Transforms](guide-transforms.md)) are read-only
  here too, unless their rule records write-backs.

## The drive app and device linking

The drive app for macOS (in development) links a computer without anyone
copying a token, through a short code the person approves in the browser:

1. The app calls `POST /api/mount/v1/link` with no credentials:

   ```sh
   curl -sS -H "Content-Type: application/json" -X POST "$DRIVE/api/mount/v1/link" \
     -d '{"client": "pock-drive", "platform": "macos", "machine": "Ada’s MacBook Pro", "app_version": "0.0.1"}'
   ```

   ```json
   {"device_code": "odl_…", "user_code": "NHXV-VZQR",
    "verification_url": "https://drive.example.com/link?code=NHXV-VZQR", "interval": 5, "expires_in": 600}
   ```

2. It opens `verification_url` and shows `user_code`. The person signs in,
   checks the machine name, and approves (`POST /api/v1/device-links/{code}/approve`,
   from their browser session; a token can't approve). Approving needs the
   `mount` capability. `GET /api/v1/device-links/{code}` is what the approval
   page shows; an unknown code is 404.
3. The app polls `POST /api/mount/v1/link/token` with `{"device_code": "odl_…"}`
   every `interval` seconds: 428 `authorization_pending` while waiting, then
   200 once with `{token, device_id, user}`, 403 if denied, 410
   `link_expired` once expired or already collected, 404 for a code it never
   issued.

The token it gets is an `odt_…` **mount token**: it works with the
mount surface (`/api/mount/v1`), WebDAV and the
API (not transform management), never shows on the Tokens page, and is revoked by unlinking the device.
Device linking and polling are rate-limited per IP (120 a minute).

| To | Call |
| --- | --- |
| List your linked computers | `GET /api/v1/devices` |
| Unlink one (its token stops at once) | `DELETE /api/v1/devices/{id}` |
| Every person's devices (admins) | `GET /api/v1/admin/devices` |

The client protocol (manifest, range reads, heartbeats) is for the drive
app and is not part of the public API.
