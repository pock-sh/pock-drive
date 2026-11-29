# Archive tiers

For whoever runs the drive. Files nobody uses move to cheaper storage. This
page says how that works, what the infrastructure must provide, how to switch
it on, and how to switch it off. The API side is in `docs/api.md`
("Archive tiers").

## The three tiers

| Tier | S3 class | What a person waits | Shown as |
|---|---|---|---|
| Standard | STANDARD | Nothing. | Nothing |
| Archive | GLACIER_IR | Nothing. Files open as usual. | "Archived" |
| Deep archive | DEEP_ARCHIVE | The original cannot be opened until someone restores it: about 12 hours (standard) or about 48 hours (bulk). | "Deep archive" |

A deep-archived file still shows in lists and search, with its thumbnail,
stored preview and extracted text. Only the original needs the restore. Tags,
moving, renaming, sharing, trashing and purging all still work.

## How files move

Movement is decided per folder, not per file.

- **Last activity.** For a folder, this is the latest, over the files directly
  inside it (not its subfolders), of two things: a version becoming ready (an
  upload or a new version) and a person opening the original (download, open,
  zip, WebDAV, mount, share link). Reads by the worker, moves and renames do
  not count. A read is recorded at most once a day per file.
- **The clock.** When a folder's last activity is older than its setting, all
  of its eligible files are marked together. A folder people still work in
  keeps its files in Standard. Subfolders are judged on their own.
- **Eligible files.** Ready versions of files that are not in the trash, at
  least 128 KB. Smaller files stay in Standard.
- **All versions together.** Every version of a due file is marked. A new
  upload lands in Standard and resets the clock; older versions stay where
  they are. A file's badge shows its current version.
- **One way.** The policy only moves files down. It never brings a file back.
  A file you move back by hand has its clock restarted, so the policy does not
  take it again straight away.
- **Pace.** A chore marks at most 500 files per run. It runs about every 10
  minutes while nothing is waiting and every minute while a full batch was
  found. It writes no activity events.

### Tags the drive has no record of

A tier tag on an object with no row in `object_tiers` is the one state that must not last: lifecycle would move the file while the drive still believes it readable. The chores take such a tag off themselves, but only if they live long enough to do it.

So each operation that could leave one behind (the sync chore tagging, a move back to Standard, a dropped restore) first writes a note in `object_tier_checks` and removes its own note when its cleanup is done. A note older than the move timeout plus 30 minutes belongs to an operation that died or whose cleanup failed. The sync chore settles these at the start of each run:

- the object has an ordinary row: the tag stays, the note goes;
- it has a watch row or no row: the tag comes off;
- it had no row at all: a 48 hour watch row is added, so if lifecycle had already chosen the object the drive records where storage put it and offers Restore.

Each settled object logs `tag check: the drive had no row for this object; untagged and watching`. That line should be rare; many of them mean the API is being killed mid-chore.

## Settings and defaults

Two numbers, in days: archive after, and deep archive after. `0` means never.

- **Site default** (admin settings page): both are 0 (never) on install, so
  switching the feature on moves nothing until a person picks a number. The
  rollout sets archive to 30 days and leaves deep archive off (0): then
  anything idle for 30 days goes to Archive everywhere, and nothing goes to
  Deep archive until a folder asks.
- **A folder can override** either number. Managers of the folder and admins
  can set it. Empty inherits from the nearest folder above that sets a value,
  then the site default. `0` on a folder stops inheritance there.
- **Deep must trail Archive.** If both apply, deep archive must be at least
  archive days + 90. Deep alone, with no archive stage, is allowed. The drive
  refuses a setting that breaks this.

## Restoring and moving back

- **Restore** (deep archive only). Anyone who can read a file may restore it.
  Setting `DRIVE_ARCHIVE_RESTORE_BY=managers` on the API limits that to the
  file's managers (default `readers`); readers are then answered 403.
  The person picks how many days the copy stays (1 to 30, default 7) and the
  speed (standard or bulk). Restoring a whole folder needs a manager or admin
  and covers current versions only. When the copy is ready the person who
  asked is told. After the days run out the file is deep-archived again, at
  once (the drive does not wait for its chore to clear the restore).
- **Nothing to restore.** If S3 never moved the file (it is still in Standard,
  or still in Archive), it is readable at once. The drive removes the tag so
  S3 leaves the object alone and keeps the row for 48 hours as a watch, in case
  S3 had already chosen the object for its next move: if S3 reports it in Deep
  archive after all, the file is deep-archived again; after 48 hours in
  Standard the row is deleted.
- **Archive now / Deep archive now.** Manager or admin, on a file or folder.
- **Move back to Standard.** Manager or admin, one file at a time. From Archive
  it happens at once. From Deep archive it works only after a restore. The
  copy, once started, finishes even if the person closes the tab (up to 30
  minutes). With the mode off it is refused and nothing changes.
- Restoring an old version as the current one is refused while that version is
  deep-archived and not restored.

## What the drive needs from infrastructure

This is a change in the infra repo. The drive does not apply it.

1. **IAM.** On user `pock-drive-production`, add to what it has now:
   `s3:PutObjectTagging`, `s3:GetObjectTagging`, `s3:DeleteObjectTagging`
   and `s3:RestoreObject`, on the bucket's objects
   (`pock-drive-production/*`). No `*Version` actions are needed: the drive
   only tags, restores and copies the current S3 version.
2. **Two lifecycle rules** on the bucket, both filtered on the object tag
   `drive-tier`:
   - `drive-tier = archive` moves to `GLACIER_IR` after 0 days.
   - `drive-tier = deep` moves to `DEEP_ARCHIVE` after 0 days.
3. **No change** to versioning or the 30-day noncurrent-version expiry.

Confirm the live bucket matches terraform (`envs/prod/drive.tf`) before
switching anything on.

What the drive does to objects: it sets the tag `drive-tier` to `archive` or
`deep`; it reads the object's class and restore state with HEAD; it calls
`RestoreObject` for restores; and to move a file back it removes the tag and
copies the object onto itself in Standard (in parts above 5 GB, with the tags
replaced). It never changes or deletes object versions.

The tag is written again each time the drive looks at a file that storage has
not moved yet (every 6 hours), so a tag lost on the way comes back. When a move
back to Standard and that check work on the same file at once, the drive takes
the tag off again afterwards: an object is never left tagged without the drive
knowing it is archived.

**Superseded versions.** The bucket is versioned. After a purge, or a move back
to Standard, the earlier S3 version of that object stays in its archive class
until the 30-day noncurrent-version rule removes it. It is billed until then.

## Timing

S3 applies lifecycle rules about once a day, so a marked file shows
"Archiving" until S3 has moved it: up to about two days. The drive re-checks
every 6 hours. A mark that could not be pushed to S3 is retried after 10
minutes. A file marked deep is refused as archived from the moment it is
marked, even before S3 moves it.

S3 has the last word on where an object is. A file S3 reports in Deep archive
is deep-archived in the drive, whatever the drive asked for. A deep file that
S3 still reports in Archive is "not moved yet" and stays deep.

## Costs to know

These are AWS list-price rules. Check current prices for your region.

- Archive bills a minimum of 90 days, and Deep archive 180 days, even if the
  file is deleted or moved back sooner.
- Reading a file from Archive is charged per GB.
- Restoring from Deep archive is charged per GB (less for bulk).
- Files under 128 KB are never moved, because S3 bills them as 128 KB.
- The admin storage page shows bytes per tier, not money.

## Rollout

1. Ship with `DRIVE_ARCHIVE=off` (the value in `deploy/prod/api.yaml`).
2. Apply the infra change above.
3. Set `DRIVE_ARCHIVE: "s3"` in `deploy/prod/api.yaml`, apply, and roll the API.
4. Try it on one test file (at least 128 KB) in a folder you can spare:
   - Archive now. Watch it go from "Archiving" to "Archived" (up to about two
     days). Then move it back to Standard.
   - Deep archive now on a second test file. Wait for "Deep archive", ask for a
     restore, wait for the notice, open it, then move it back to Standard.
5. Only then set the site default to 30 days on the admin settings page (it
   is 0, never, on install, so nothing moved before this), and the folder
   settings: Renders (for example, 7 days). Leave deep archive off until
   someone picks a folder.

Before step 3, run the live check of the S3 code against the bucket with the
drive's own IAM user (`pock-drive-production` keys); it must pass before the
feature is switched on:

```
cd api && DRIVE_LIVE_S3_BUCKET=pock-drive-production DRIVE_S3_REGION=ap-southeast-2 DRIVE_S3_ACCESS_KEY=… DRIVE_S3_SECRET_KEY=… go test -count=1 -v -run TestTieringLive ./internal/blob/
```

It writes small objects under `tiering-live-test/` and deletes them (add
`DRIVE_LIVE_S3_BIG=1` to also upload and copy one object just over 5 GiB). It
tags, reads the class, removes the tag, moves back to Standard, and checks
that a missing or deleted key answers "not found".

Check the state at any time:

```sql
SELECT tier, confirmed_class, count(*) FROM object_tiers GROUP BY 1, 2;
```

## Turning it off

Set `DRIVE_ARCHIVE=off`. This stops all movement and hides the badge, the
panels and the menu items. The rows in `object_tiers` stay.

**Files already in Deep archive stay there.** The drive still reads
`object_tiers` with the mode off, so a deep file that is not restored still
answers "archived" and cannot be opened. Turning the mode off does not bring
anything back. To get a file back, switch the mode on again and restore it.
The same goes for the policy: with the mode off, nothing is marked and nothing
moves back.

## Local development

`DRIVE_ARCHIVE=emulated` keeps tiers in the database only, because RustFS has
no storage classes. `scripts/env.sh` sets it by default for `make dev`. A
restore becomes ready after `DRIVE_ARCHIVE_EMULATED_RESTORE_SECONDS` (default
30). The values are `off` (default), `emulated` and `s3`.

## Troubleshooting

| Symptom | Likely cause and what to do |
|---|---|
| A file stays on "Archiving" | S3 has not run its lifecycle yet: wait up to about two days. After that, check the two lifecycle rules exist and are filtered on `drive-tier`. Check the tag on the object. |
| A restore does not arrive | Standard restores take about 12 hours and bulk about 48. After that, look in the API log for `advance restore` or `sync archive tier` warnings. Rows are retried after 10 minutes. |
| A row whose object is gone | The drive logs `archived object missing from storage; row dropped` and removes the row. Nothing to do. |
| `archive sync stopped early` / `archive restores stopped early` with `code=AccessDenied` | The IAM change is missing or incomplete. Check all four actions on `pock-drive-production/*`. A run stops after 20 failures in a row with the same code and logs this one error line; each row's failure is a warning. The rows stay unsettled and are retried after the back-off. |
| Files in a folder do not move | Check the folder's effective days, that the files are 128 KB or more, and the folder's last activity: a person opening a file restarts the clock. |
| After switching off, a deep file still says archived | Expected. See "Turning it off". |
