# Service accounts and access checks

A service account is an account for a program, not a person: a render farm
writing frames, an encoder, a site built on a drive folder. It belongs to the
drive, not to whoever set it up, so it keeps working when they leave, and
turning it off stops all its tokens at once.

Use one whenever software, not a person, calls the drive. A person's token
dies with their job; a service's doesn't, and its activity shows under its
own name.

> **Permission:** creating and managing service accounts needs an admin
> (Admin → People → Services, or the `/api/v1/admin/services` calls below).
> Sharing a folder with one needs the `manager` role on that folder.

## How a service account differs from a person

- It **never signs in**. It works only with tokens an admin makes for it.
- It **reaches only folders shared with it**, like a guest. "All staff"
  access doesn't apply. It can be `viewer`, `contributor` or `editor` on a
  folder, never `manager`. Folders it creates or copies are its own to
  change, but it doesn't become their manager.
- No external identity provider decides about it: the drive's own records
  are the whole story.
- It may watch any folder it can read with a [webhook](guide-webhooks.md);
  people need the `manager` role.
- A new service may use the API and webhooks. Share links, upload links and
  the Finder mount stay off until an admin turns them on.
- In activity and webhooks its actor is `{"kind": "service", "id": …, "name": …}`.

## Create one

From an admin session (the Admin pages do exactly this):

`POST /api/v1/admin/services`

```sh
curl -sS -b admin-cookies -H "X-Drive-Request: 1" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/admin/services" \
  -d '{"name": "Docs example site", "description": "Shows each visitor only what they may read"}'
```

```json
{"id": "01a201da-16d8-7cec-846b-dd389ec07a09", "kind": "service", "email": "",
 "name": "Docs example site", "description": "Shows each visitor only what they may read",
 "is_staff": false, "base_role": "member",
 "capabilities": {"public_links": false, "upload_links": false, "api_access": true, "webhooks": true,
                  "mount": false, "manage_transforms": false, "access_check": false},
 "created_at": "2026-11-22T06:03:19Z", "created_by": {"id": "…", "name": "Harrison (admin)"},
 "tokens": 0, "folders": 0, "last_used_at": null}
```

A name already taken is 409. `guard_exempt: true` lets it make bulk changes
without the mass-delete guard pausing it: only for render farms and encoders
that overwrite thousands of files.

## Change its capabilities

`PATCH /api/v1/admin/services/{id}`

```sh
curl -sS -b admin-cookies -H "X-Drive-Request: 1" -H "Content-Type: application/json" \
  -X PATCH "$DRIVE/api/v1/admin/services/$SERVICE" -d '{"capabilities": {"public_links": true}}'
```

Only the keys you send change; the others keep their value, as for a
person under `PATCH /api/v1/admin/users/{id}`. Sending every key works too.
An unknown key is 422. When you create a service with `capabilities`, the
set you send is the whole set: keys left out are off.

`{"disabled": true}` turns the service off; `false` turns it back on.
All the capabilities are listed under [Capabilities](api.md#capabilities).

## Give it a token

`POST /api/v1/admin/services/{id}/tokens`

```sh
curl -sS -b admin-cookies -H "X-Drive-Request: 1" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/admin/services/$SERVICE/tokens" -d '{"name": "site", "read_only": true}'
```

```json
{"id": "01a201da-176a-7055-9e68-37ac923dc2fb", "name": "site", "prefix": "odt_…", "read_only": true,
 "root_node_id": null, "expires_at": null, "last_used_at": null,
 "created_at": "2026-11-22T06:03:19Z", "token": "odt_…"}
```

`token` appears in this answer only: put it in the program's secret store.
The token behaves like any other ([Tokens and scopes](start-here.md#tokens-and-scopes)).
`root_node_id` must be a folder already shared with the service, else 422
"share that folder with the service first". List tokens with
`GET /api/v1/admin/services/{id}/tokens`, revoke one with
`DELETE /api/v1/admin/services/{id}/tokens/{token_id}`. Several tokens at
once are fine, so you can rotate without downtime.

## Share folders with it

Until a folder is shared with it, the service sees nothing. Share from the
folder's Share dialog (it shows with a *Service* badge), or:

`POST /api/v1/nodes/{id}/grants`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FOLDER/grants" \
  -d '{"principal_type": "user", "principal_id": "'"$SERVICE"'", "role": "viewer"}'
```

```json
{"id": "01a201da-17ef-753b-a141-0c0fe3e00d79", "node_id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1",
 "principal_type": "user", "role": "viewer",
 "principal": {"id": "01a201da-16d8-7cec-846b-dd389ec07a09", "name": "Docs example site", "kind": "service"},
 "created_by": {"id": "…", "name": "Ada"}, "created_at": "2026-11-22T06:03:19Z", "expires_at": null}
```

`"role": "manager"` is 422: a service can't reshare. The service then finds
the folder under `GET /api/v1/shared`. What a service can reach, in full:
`GET /api/v1/admin/access-review/people/{id}`.

## Own a folder's structure

A service that keeps a folder laid out its own way (a library service that
files every new material as `Materials/<category>/<name>/`) can claim it, so
that only the service adds, renames, moves or removes items anywhere inside.
People keep reading, downloading, tagging and sharing what is there, and
saving new versions of files; what they can no longer do is drop a folder in
by hand and break the layout. The full rules are under
[Managed folders](api.md#managed-folders).

1. An admin turns on the service's `managed_folders` capability
   (`{"capabilities": {"managed_folders": true}}`, as above).
2. Share the folder with the service as an editor (or let the service make
   it).
3. The service claims it with its own token, saying where people should put
   things instead:

`PATCH /api/v1/nodes/{id}`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X PATCH "$DRIVE/api/v1/nodes/$FOLDER" \
  -d '{"managed_tree": true, "managed_tree_message": "Drop new materials in Avengers Tower/ingest instead."}'
```

The answer is the folder, with `"managed_tree": {"root": true, "yours": true, …}`.
Nothing else changes: no file becomes managed, and the service's writes go
on as before, through any of its tokens. Change the message by sending
`managed_tree_message` again; stop with `{"managed_tree": false}`.

What can break when you adopt it:

- People, their scripts and agents, and other services get 423 `managed`
  (403 over WebDAV) for new folders, uploads of new names, renames, moves,
  copies in and trashing anywhere inside. A script runs as its own identity,
  not the service's, so it is refused too.
- People who mount the drive can still save over files in place, but an
  app's "safe save" (a temporary file renamed over the original) fails
  inside, for everyone but the service: tell them to save a copy elsewhere
  and upload it over the file in the web app.
- Upload links on or inside the folder stop taking files (423), and new ones
  can't be made, by the service either. Point people at a folder outside.
- Trashing a folder above it is refused unless forced.
- Transform bindings on or inside it (which add a generated folder to every
  item) can be saved, changed or deleted only by the service (with
  `manage_transforms`) or, forced, by whoever manages the folder. Bindings
  made before the claim keep running.
- Another service can't claim a folder above or inside it (409).

An admin, or whoever manages the folder, can still push one change through
after confirming (`force`), and the activity log records it against the
service. Admins see every managed folder at `GET /api/v1/admin/managed-folders`.

## Webhooks from a service

A service subscribes like a person ([Webhooks](guide-webhooks.md#subscribe)),
on any folder it can read, with a token that isn't read-only:

```sh
curl -sS -H "Authorization: Bearer $SERVICE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FOLDER/webhooks" \
  -d '{"url": "https://encoder.example.com/hook", "event_types": ["file.created"]}'
```

> **Note:** a service can create webhooks but can't list them, delete them or
> read their deliveries: those need the `manager` role on the folder, which a
> service never has (403). Keep the id and secret from the create answer,
> and ask an admin to remove one.

## Defer processing of bulk uploads

After each upload the drive makes previews, reads text and indexes the file
for search, on a worker the whole drive shares. A service that uploads
thousands of files at once (rendered frames, a scan export, a nightly dump)
can ask for that work to wait, so people's own uploads keep getting their
previews within a minute:

1. An admin turns on `defer_processing` for the service:
   `PATCH /api/v1/admin/services/{id}` `{"capabilities": {"defer_processing": true}}`
   (or the *Defer processing* switch under Admin › Services).
2. Start each upload with `processing`:

   ```sh
   curl -sS -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
     -X POST "$DRIVE/api/v1/uploads" \
     -d '{"parent_id": "'$FOLDER'", "name": "frame_0001.exr", "size": 52428800,
          "mime": "image/x-exr", "processing": "deferred"}'
   ```

   - `deferred`: processed when the drive is otherwise idle, once uploads
     into that folder have been quiet for a while (15 minutes by default),
     and in any case within 6 hours. Use it for files people will look at
     later.
   - `none`: never processed unless someone opens the file or asks
     (`POST /api/v1/nodes/{id}/process`). Use it for intermediate files
     nobody browses: frames another service turns into a video, caches,
     exports kept only for the record.
   - Leave it out (or `normal`) for anything a person is waiting to see.

Without the capability the start is refused with 403
`processing_not_allowed` rather than processed as normal, so check for that
code when you first roll it out. Everything else is as for any upload: the
file is listed, downloadable and shareable at once, a `sha256` you send at
complete is still verified promptly, webhooks and notifications fire as
usual, and a person opening one of the files gets its preview straight
away. Details: [Deferred processing](api.md#deferred-processing).

## Example: render farm to encoder

1. Make two services, *Render farm* and *Encoder*. Share `Projects/Renders`
   with both as `editor`, give each a token, and turn on `guard_exempt` for
   the farm.
2. The farm makes `Renders/job-42/` (`POST /api/v1/nodes/{id}/folders`) and
   uploads each frame ([Upload and download files](guide-files.md#upload-a-small-file))
   with `processing: "none"`: the encoder reads the frames, nobody browses
   them, so the drive needn't preview them ([Defer processing of bulk uploads](#defer-processing-of-bulk-uploads)).
3. The encoder subscribes once to `file.created` on `Renders`, checks each
   delivery's signature ([Verify the signature](guide-webhooks.md#verify-the-signature)),
   and when a job's last frame arrives reads the frames and uploads the video
   beside them.

To make a file that only the farm may replace (people and other tokens get
423), upload it with `managed: true`: see [Managed files](api.md#managed-files).
