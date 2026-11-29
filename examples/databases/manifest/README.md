# Toy example b: a mini project manifest

Creates `project.sqlite` from the project-manifest repository's real 1.0.0
schema file, as it is (`PRAGMA foreign_keys = ON; BEGIN; … COMMIT;`), read at
run time from the path you pass (nothing of the schema or its fixtures is
copied into this repo). It registers statements and operations, seeds a
project that validates, plays the manifest's hard case (a render integration
lands media while a designer saves), and ends by round-tripping the file
through the manifest repo's own tool.

**Registered operations keep the invariant.** Every statement is `internal`:
none can be called on its own (the script shows `upsert_floor` refused with
`403`). Callers run operations, each a fixed sequence that ends with the
revision bump and the change-log row:

| Operation | Steps | Who |
|---|---|---|
| `seed_project` | manifest, project, sources, twin, still deliverable and its still camera, floors (`each`), space and its member, log | managers |
| `set_floor` | `upsert_floor`, `bump_revision`, `log_floor` | editors |
| `set_floors` | `upsert_floor` for each floor, `bump_revision`, `log_floors` (set-based: 96 floors in one commit) | editors |
| `set_space` | `upsert_space`, `set_space_member`, `bump_revision`, `log_space` | editors |
| `record_render` | `insert_media_version`, `bump_revision`, `log_media` | editors |

Details that matter for a real adapter:

- The seed validates: a `project` row, a space with a member, the still
  deliverable's still-camera object, and the twin's root as a directory
  (`https://…/demo/`).
- Positions are `MAX(position) + 1` per owner, never `COUNT(*)` (a deletion
  would make two rows want one slot).
- The media id includes the role (`mv-job-7-out-1-still`, `…-poster`), so a
  still and a poster from one output coexist.
- A re-delivery is deduplicated by the producer key only if it is the same
  output: the upsert compares id, deliverable, design revision and artifact,
  and a mismatch fails the transaction (it sets `position = -1`, which the
  schema's CHECK refuses) instead of being dropped by `DO NOTHING`.
- The render integration persists each request (its outbox) before sending
  and retries the stored request byte for byte; rebuilding it with a new
  timestamp would change its hash (`409 operation_id_reused`).
- The log rows are fixed per operation and use the `drive_records`
  collections (`media`, `floors`, `spaces`, `projects`).
- `bump_revision` and the log use `changes() > 0` of the step before. That is
  safe here because each operation's last domain step is an upsert (which
  always counts 1) or the media insert, which is the operation's only domain
  step; the script checks the compound case (`set_space` with only the area
  changed still bumps). An adapter that adds a step that can be a no-op after
  one that changed something must keep this property.
- A deduplicated render under a fresh operation id still makes a drive commit
  (no rows changed, no revision): consumers publish on a domain change read
  at the event's pinned version, not on every commit.

## Run it

```sh
python3 manifest.py /path/to/project-manifest          # API from gerry, as in ../todo
```

Needs Python with `jsonschema` (the manifest tool's one dependency) for the
round trip. Against a local stack whose storage is behind gerry's local TLS,
set `SSL_CERT_FILE` to gerry's CA so the download can follow the redirect.

## Output (captured 2026-11-22, local stack, round 2)

```
created project.sqlite from the 1.0.0 schema: application_id 0x4f50524a, user_version 10000, 31 tables, 1 view(s); registered 16 internal statements and 5 operations
seeded (one operation, 11 rows) -> seq 2
upsert_floor called directly -> 403 forbidden: statement 1: "upsert_floor" is internal: it runs only inside a registered operation
designer opens version 773ce1b8 (manifest.revision 1) and starts renaming L2
render job-7/out-1 lands -> seq 3, media_version mv-job-7-out-1-still
designer save on 773ce1b8 -> 409 version_conflict: reload, re-check, save again
designer saves on 0de6d644 -> seq 4
render re-delivered from the outbox, same operation id -> replayed=True seq 3
render re-sent, new operation id -> 0 rows changed, revision not bumped
conflicting output under the same producer key -> 422 sql_error (nothing committed)
a poster from the same output -> mv-job-7-out-1-poster (seq 6)
compound edit (area changed, member the same) -> revision 4 -> 5
4 renders and 3 designer saves at once: 0 errors
set_floors with 96 floors -> one commit, seq 15, 98 rows
manifest.revision 13; project_change revisions 1..13 (contiguous: True)
media versions 6 (want 6: 5 stills and a poster); floors 98
project_change: 1 project.created projects/demo; 2 media.created media/mv-job-7-out-1-still; 3 floor.updated floors/L2; 4 media.created media/mv-job-7-out-1-poster; 5 space.updated spaces/S-201; 6 media.created media/mv-job-8-out-2-still; 7 media.created media/mv-job-8-out-3-still; 8 media.created media/mv-job-8-out-4-still; 9 media.created media/mv-job-8-out-5-still; 10 space.updated spaces/S-201; 11 space.updated spaces/S-201; 12 space.updated spaces/S-201; 13 floors.updated floors/*
round trip (manifest.py export-json, import-json, export-json): valid, identical=True; project demo, 98 floors, 1 space(s) with 1 member(s), twin root https://twins.example/Projects/demo/, 6 media versions
database.committed webhooks: 15/15 received, signed; seqs [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15]
  seq 1 create:01a2026f-d7de-700b-9856-acba4ca0b1b2 operations []
  seq 2 seed operations ['seed_project']
  seq 3 render:local/farm/job-7/out-1/still operations ['record_render']
  seq 4 designer:rename-L2 operations ['set_floor']
```

What to read in it:

- One operation seeds the whole project; calling a domain statement directly
  is refused, so a write can't skip the revision bump or the log.
- The designer's save was based on the version on screen; the render landed
  first, so the save got `409` and was redone on the new head.
- A re-delivery from the outbox replays (same seq); the same output from
  another process changes no rows and bumps nothing; a conflicting output
  under the same producer key fails; a poster from the same output is a new
  media version.
- `manifest.revision` and the `project_change` revisions stay contiguous
  (1..13) through concurrent renders and designer saves, and a 96-floor
  realignment is one commit.
- The file the drive holds exports through `manifest.py export-json` (which
  validates it against the JSON schema), imports back, and exports to the
  same JSON.
- One signed webhook per commit, seq 1 (the create) onward, each naming the
  operation it ran.
