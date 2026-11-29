# Client releases: operator notes

Internal. How desktop drive app releases get onto the drive, and how to stop
a bad one. The API is in [api.md › Client releases](api.md#client-releases);
the code is `api/internal/core/clientreleases.go`, the tables are migration
`0083_client_releases.sql`.

## Trust model

- The **release pipeline** holds the Ed25519 private key(s). The drive never
  does, and never needs to: it stores public keys only.
- The **app** has the public key(s) built in and verifies every manifest
  itself. A compromised drive can at worst serve an old signed manifest or
  none; the app refuses a manifest older (`published_at`) than the newest it
  accepted, and checks each file's size and SHA-256.
- The drive's own checks (signature, shape, file hashes, ordering) stop a
  broken or mistaken publish before any app sees it. They are not what makes
  a release trustworthy.

## Configuration

`DRIVE_CLIENT_RELEASE_KEYS` on the API: `id:base64-public-key` pairs,
comma-separated. Example with two keys during a rotation:

```
DRIVE_CLIENT_RELEASE_KEYS=k2026a:MCowBQYDK2VwAyEA…,k2027a:…
```

The value is the raw 32-byte Ed25519 public key in standard base64 (not
PEM, not SPKI). With no keys set, publishing answers 501 `not_configured`;
the public routes still serve what was published before. A malformed value
stops the API at start-up, on purpose.

Public keys are not secrets, but keep the value in the deployment config
next to the other API settings so a change is reviewed.

### Rotating a key

1. Ship an app version that trusts both the old and the new key.
2. Add the new key to `DRIVE_CLIENT_RELEASE_KEYS` (keep the old one).
3. Sign new releases with the new key.
4. Once no app in use trusts only the old key, remove it from the app, then
   from the drive. Releases already published keep their `key_id` and stay
   served; the drive doesn't re-check old signatures.

## Who can publish

Admins, and service accounts with **Publish drive app releases**
(`publish_client_releases`; Admin › People › Services). Give the pipeline its
own service account and token. A device token or a folder-limited token is
refused. 30 writes an hour per account.

## Publishing a release

1. For each file: `POST /api/v1/client-releases/artifacts` with
   `{version, file, size}`, then `PUT` the bytes to the returned URL with
   its headers. A file a published release already uses can't be replaced
   (409): publish a new version. An unpublished upload can be redone.
2. Build the manifest (shape in api.md), serialise it once, sign those
   exact bytes, and `POST /api/v1/client-releases` with the base64 of the
   bytes and of the signature. Don't re-serialise between signing and
   sending.
3. Check Admin › Client releases: the release is marked Current.

Promoting a beta build to stable is a second manifest with
`"channel": "stable"` that names the same files; nothing is uploaded again.

Refusals: 422 `invalid` (signature, unknown `key_id`, shape, unknown keys,
a `url` that isn't the canonical artifact path), 422 `artifact_mismatch`
(the file in storage isn't that size or hash), 409 `release_not_newer`
(`published_at` not after the current release's, or `version` not higher
without `rollback: true`).

## Stopping a bad release

- **Stop it spreading:** point the channel back at the previous release,
  `POST /api/v1/client-releases/{channel}/current` with `{release_id}`
  (ids from `GET /api/v1/client-releases`). The download link and apps that
  haven't updated get the previous one. Apps that already updated keep the
  bad version, because the manifest they now see is older.
- **Bring updated apps back:** publish a new manifest for the previous
  version with `"rollback": true` and a fresh `published_at`, signed as usual.
  Apps accept it because it is newer, and install it because it says rollback.
- `min_supported` forces apps below a version to update before they mount;
  raise it in a new release when an old app is unsafe to run.

Both actions are in the audit log (`client_release.published`,
`client_release.current_set`).

## Storage

Files live in the drive's bucket under `client-releases/<version>/<file>`,
downloaded through 5-minute presigned URLs. Nothing deletes them: history
and rollbacks need them. They are small next to the drive's contents.

## Not built yet

- No publish dialog in the web app (the pipeline publishes).
- No re-check of old signatures after a key is removed.
- The rate limits are per API process.
