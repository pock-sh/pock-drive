# Databases: query and write SQLite files

A database is an ordinary drive file, a `.sqlite`, `.sqlite3`, `.db` or
`.db3`, that the drive can also read with SQL and change through **named
statements**. Every change commits as a new version of the file, so the
version history is the database's history, and every commit sends one
`database.committed` event.

> **Note:** databases are **off unless the operator runs the API with
> `DRIVE_DATABASES=1`**. Off, every route here answers
> `404 {"error": "not_found", "message": "databases are not enabled"}`, the MCP
> `database_*` tools aren't listed, and `.sqlite` files preview as plain files.
> It also stays off on a server where the SQL worker's sandbox can't be put in
> place; `GET /api/v1/config` then has `databases_off` saying which layer is
> missing. Check before you rely on it: `GET /api/v1/config` has a
> `databases` key only when it is on.

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/config" | jq .databases
# {"max_bytes": 67108864}   (null when the feature is off)
```

Every example below was run against a local drive with the feature on. The
[Databases reference](databases.md) has every field, limit and error.

## Who can do what

| To | Needs |
| --- | --- |
| Describe, query, read rows, read changes | read access (viewer). Read-only tokens can too. |
| Run named statements (not `internal` ones) | edit access (editor) |
| Call a registered operation | edit access, narrowed by the operation: `min_role: manager` needs the manage right, and `principals`, when listed, limit it to those people, services or groups |
| Create a database | upload access to the folder |
| Register statements and operations, migrate the schema, change settings | the **manage right**: the `manager` role, or a service account with the `manage_databases` capability that can also edit |
| Edit rows directly | editors on a **plain** database; on a **protected** one, the manage right, or editors when a manager turned on `editors_edit_rows` |
| Replace the file (upload a new version, WebDAV or mount save, restore a version) | editors on a plain database; the manage right on a protected one |
| Rename, move or trash it, or a folder holding it | editors on a plain database; the manage right on a protected one |

A database is **protected** when it has registered statements, or a manager
switched `protected` on. Then the statements are the contract: anyone without
the manage right who tries to replace, rename, move or trash the file gets
403 with `"protected": true`. Protection follows the file's id: a manager may
rename or move it and it stays protected. `GET …/database` says what you may
do in `can`, and each operation says whether you may call it in `may_call`:

```json
"can": {"read": true, "write": true, "manage": false, "edit_rows": false}
```

## Create a database

`POST /api/v1/nodes/{folder}/databases`

Give the schema as a script and the statements editors will run. A database
created with statements is protected from the start.

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FOLDER/databases" -d '{
  "name": "project.sqlite",
  "schema_sql": "CREATE TABLE floor (id TEXT PRIMARY KEY, name TEXT NOT NULL, level INTEGER NOT NULL) STRICT; INSERT INTO floor VALUES ('"'L1','Ground',1),('L2','Level 2',2"');",
  "statements": [
    {"name": "rename_floor", "sql": "UPDATE floor SET name = :name WHERE id = :id", "description": "Rename a floor"},
    {"name": "add_floor", "sql": "INSERT INTO floor (id, name, level) VALUES (:id, :name, :level) RETURNING id", "description": "Add a floor"}
  ],
  "operation_id": "create-project-db-1"}'
```

```python
import os, requests
DRIVE = "https://drive.example.com"
H = {"Authorization": f"Bearer {os.environ['DRIVE_TOKEN']}"}
r = requests.post(f"{DRIVE}/api/v1/nodes/{os.environ['FOLDER']}/databases", headers=H, json={
    "name": "project.sqlite",
    "schema_sql": "CREATE TABLE floor (id TEXT PRIMARY KEY, name TEXT NOT NULL, level INTEGER NOT NULL) STRICT;"
                  " INSERT INTO floor VALUES ('L1','Ground',1),('L2','Level 2',2);",
    "statements": [
        {"name": "rename_floor", "sql": "UPDATE floor SET name = :name WHERE id = :id", "description": "Rename a floor"},
        {"name": "add_floor", "sql": "INSERT INTO floor (id, name, level) VALUES (:id, :name, :level) RETURNING id"},
    ],
    "operation_id": "create-project-db-1",
})
db = r.json()
print(r.status_code, db["node_id"], db["protected"])   # 201 01a2022e-2ae7-… True
```

The answer (201) is the database's description:

```json
{"node_id": "01a2022e-2ae7-73c0-9961-a7d3aa1431e9", "name": "project.sqlite",
 "version_id": "01a2022e-2ae7-73c4-856f-a097ed0f4b31", "head_version_id": "01a2022e-2ae7-73c4-856f-a097ed0f4b31",
 "is_head": true, "size": 12288, "seq": 1, "user_version": 0, "application_id": 0,
 "tables": [{"name": "floor", "type": "table", "rows": 2, "key_columns": ["id"], "strict": true,
             "sql": "CREATE TABLE floor (id TEXT PRIMARY KEY, name TEXT NOT NULL, level INTEGER NOT NULL) STRICT",
             "columns": [{"name": "id", "type": "TEXT", "not_null": true, "default": null, "pk": 1}, "…"],
             "foreign_keys": null}],
 "statements": [{"name": "add_floor", "sql": "INSERT INTO floor …", "description": "Add a floor",
                 "params": ["id", "name", "level"], "internal": false,
                 "updated_by": {"id": "…", "name": "Ada"}, "updated_at": "…"}, "…"],
 "operations": [],
 "protected": true, "protected_set": false, "editors_edit_rows": false,
 "can": {"read": true, "write": true, "manage": true, "edit_rows": true},
 "limits": {"max_bytes": 67108864, "statement_ms": 5000, "transaction_ms": 15000, "max_rows": 1000,
            "max_result_bytes": 4194304, "max_statements": 100, "max_params_bytes": 262144,
            "max_bulk": 5000, "max_operation_steps": 100, "max_edits": 500,
            "max_job_bytes": 16777216, "max_reply_bytes": 8388608,
            "max_log_names": 512, "max_log_bytes": 32768, "max_list_bytes": 1048576}}
```

`schema_sql` may be the schema file a project already has: its own
`PRAGMA foreign_keys = ON;`, `BEGIN;` and `COMMIT;` are accepted (the drive
runs the whole script as one transaction). Foreign keys are enforced on every
write the drive makes, whatever the script says. The name must end in
`.sqlite`, `.sqlite3`, `.db` or `.db3` (422 otherwise); a name that is taken
is 409 `name_conflict`.

With an `operation_id`, the create is safe to retry: the same request again
(even while the first is still running) answers 200 with the same database
and `"replayed": true`. The same `operation_id` with a different request is
409 `operation_id_reused`. Without one, a retry after a lost answer gets 409
`name_conflict`.

To bring an existing SQLite file, upload it like any file
([Upload and download files](guide-files.md)); the drive treats it as a
database when its name ends in one of the extensions above.

## Read it

`GET /api/v1/nodes/{id}/database` describes it (add `?version_id=` for an
older version, which is always read-only).

`POST /api/v1/nodes/{id}/database/query` runs one read-only statement:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$DB/database/query" \
  -d '{"sql": "SELECT id, name FROM floor WHERE level >= :min ORDER BY id", "params": {"min": 2}}'
```

```json
{"version_id": "01a2022e-2ae7-73c4-856f-a097ed0f4b31", "limit": 1000, "columns": ["id", "name"],
 "rows": [["L2", "Level 2"]], "truncated": false}
```

- Only `SELECT`, `WITH`, `VALUES`, `EXPLAIN` or an informational `PRAGMA`.
  Anything else is 422 `sql_error` "queries are read-only…".
- Named parameters only (`:name`, `@name`, `$name`); `?` is 422 "use named
  parameters (:name), not ?".
- At most 1,000 rows and 4 MiB; `truncated: true` means there was more:
  narrow the query.

`POST /api/v1/nodes/{id}/database/rows` pages through one table the way the
web grid does, with each row's key:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$DB/database/rows" -d '{"table": "floor", "order_by": "level", "limit": 50}'
```

```json
{"version_id": "01a2022e-…", "offset": 0, "limit": 50, "table": "floor", "type": "table",
 "columns": ["id", "name", "level"], "key_columns": ["id"], "keys": [["L1"], ["L2"]],
 "rows": [["L1", "Ground", 1], ["L2", "Level 2", 2]], "total": 2, "truncated": false}
```

`limit` is 100 by default and at most 500 (a larger one is taken as 500).
`truncated: true` means the page stopped early at the 4 MiB result limit;
the next page starts at `offset` plus the rows returned.

## Change it with named statements

`POST /api/v1/nodes/{id}/database/transactions`

Name the statements and give their parameters. They run in order as one
transaction: all commit, as one new version, or none do.

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$DB/database/transactions" -d '{
  "operation_id": "add-roof-1",
  "statements": [
    {"name": "add_floor", "params": {"id": "R1", "name": "Roof", "level": 3}},
    {"name": "rename_floor", "params": {"id": "L2", "name": "Level 2 (Lobby)"}}
  ]}'
```

```js
// Node 20+
const DRIVE = 'https://drive.example.com'
const res = await fetch(`${DRIVE}/api/v1/nodes/${process.env.DB}/database/transactions`, {
  method: 'POST',
  headers: { Authorization: `Bearer ${process.env.DRIVE_TOKEN}`, 'Content-Type': 'application/json' },
  body: JSON.stringify({
    operation_id: 'add-roof-1',
    statements: [
      { name: 'add_floor', params: { id: 'R1', name: 'Roof', level: 3 } },
      { name: 'rename_floor', params: { id: 'L2', name: 'Level 2 (Lobby)' } },
    ],
  }),
})
const commit = await res.json()
if (!res.ok) throw new Error(`${res.status} ${commit.error}: ${commit.message}`)
console.log(commit.seq, commit.version_id, commit.replayed)
```

```python
r = requests.post(f"{DRIVE}/api/v1/nodes/{db['node_id']}/database/transactions", headers=H, json={
    "operation_id": "add-roof-1",
    "statements": [
        {"name": "add_floor", "params": {"id": "R1", "name": "Roof", "level": 3}},
        {"name": "rename_floor", "params": {"id": "L2", "name": "Level 2 (Lobby)"}},
    ],
})
commit = r.json()
print(r.status_code, commit["seq"], commit["replayed"])   # 200 2 False
```

The answer is the commit:

```json
{"operation_id": "add-roof-1", "node_id": "01a2022e-2ae7-73c0-9961-a7d3aa1431e9",
 "version_id": "01a2022e-33ad-7d4e-b9fc-3cd21d0b4d3f", "base_version_id": "01a2022e-2ae7-73c4-856f-a097ed0f4b31",
 "seq": 2, "attempts": 1, "replayed": false,
 "statements": [{"name": "add_floor", "columns": ["id"], "rows": [["R1"]], "changes": 1, "last_insert_rowid": 3},
                {"name": "rename_floor", "changes": 1, "last_insert_rowid": 3}]}
```

Every parameter a statement uses must be given, and no others:

```json
{"error": "invalid", "message": "statement 1 (rename_floor): missing param \"name\"",
 "statement": "rename_floor", "statement_index": 0}
```

## Group statements into operations

A registered **operation** is a named, ordered list of statements that only
runs whole. Mark the statements it uses `internal` and nobody can run them on
their own, so a rule that spans statements holds: here, a floor is only
written together with its building's revision bump. Register operations with
the statements (manage right); leaving `operations` out keeps the current
ones, `[]` removes them all.

The examples in this section and the next use a second database,
`site.sqlite`, created from a schema file that has its own `PRAGMA` and
transaction:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FOLDER/databases" -d '{
  "name": "site.sqlite", "operation_id": "create-site-1",
  "schema_sql": "PRAGMA foreign_keys = ON;\nBEGIN;\nCREATE TABLE building (id TEXT PRIMARY KEY, revision INTEGER NOT NULL DEFAULT 0);\nCREATE TABLE floor (id TEXT PRIMARY KEY, building_id TEXT NOT NULL REFERENCES building(id), name TEXT NOT NULL);\nINSERT INTO building (id) VALUES ('"'B1'"');\nCOMMIT;"}'
```

Then register its statements and an operation:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X PUT "$DRIVE/api/v1/nodes/$DB/database/statements" -d '{
  "statements": [
    {"name": "add_floor", "sql": "INSERT INTO floor (id, building_id, name) VALUES (:floor, :building, :name)"},
    {"name": "upsert_floor", "internal": true,
     "sql": "INSERT INTO floor (id, building_id, name) VALUES (:floor, :building, :name) ON CONFLICT (id) DO UPDATE SET name = excluded.name"},
    {"name": "bump", "internal": true, "sql": "UPDATE building SET revision = revision + 1 WHERE id = :building RETURNING revision"}],
  "operations": [
    {"name": "set_floors", "description": "Upsert floors and bump the building revision",
     "params": ["building", "floors"],
     "steps": [{"statement": "upsert_floor", "each": "floors"}, {"statement": "bump"}]}]}'
```

- `params` are what a caller passes. A step with `each: "floors"` runs once
  per object in that array, taking its parameters from the object first and
  the operation's params second.
- `min_role: "manager"` limits an operation to the manage right;
  `principals: [{"type": "user" | "group", "id": "…"}]` limits it to those
  people, services or groups (they still need edit access). Managers may
  always call it. Describe shows `may_call` for you.

Call it in a transaction with `operation` instead of `name`:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$DB/database/transactions" -d '{
  "operation_id": "floors-b1-1",
  "statements": [{"operation": "set_floors",
                  "params": {"building": "B1", "floors": [{"floor": "L1", "name": "Ground"}, {"floor": "L2", "name": "Level 2"}]}}]}'
```

```json
{"operation_id": "floors-b1-1", "node_id": "01a20288-b560-76ab-b575-0b7171a24f9c",
 "version_id": "01a20288-babc-7704-8687-4d9e562eac01", "base_version_id": "01a20288-b560-76ae-b61c-f6feddb8106e",
 "seq": 2, "attempts": 1, "replayed": false,
 "statements": [{"name": "set_floors", "changes": 3, "last_insert_rowid": 2,
                 "steps": [{"name": "upsert_floor", "changes": 2, "last_insert_rowid": 2},
                           {"name": "bump", "columns": ["revision"], "rows": [[1]], "changes": 1, "last_insert_rowid": 2}]}]}
```

What is refused, before anything runs:

| Call | Answer |
| --- | --- |
| An `internal` statement on its own | 403 `"bump" is internal: it runs only inside a registered operation` |
| An operation with `min_role: manager`, as an editor | 403 `operation "…" needs the manage right` |
| An operation with `principals` that don't include you | 403 `operation "…" is only for the people it names` |

The commit, its event and the change log list the operations called in
`operations` beside the statement names.

## Write many rows at once

Give a statement `param_sets` to run it once per set, in order, in the same
transaction, with one commit and one event:

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$DB/database/transactions" -d '{
  "operation_id": "bulk-1",
  "statements": [{"name": "add_floor", "param_sets": [
    {"floor": "L3", "building": "B1", "name": "Level 3"},
    {"floor": "L4", "building": "B1", "name": "Level 4"},
    {"floor": "R1", "building": "B1", "name": "Roof"}]}]}'
```

```json
{"operation_id": "bulk-1", "seq": 4, "attempts": 1, "replayed": false, "…": "…",
 "statements": [{"name": "add_floor", "changes": 3, "last_insert_rowid": 5}]}
```

One request may run at most 5,000 statement executions, counting every set
and every `each` step, within the 256 KiB parameter limit and the
transaction's time; past them it is refused before anything runs. A set
missing a parameter fails the whole request (422 `invalid`).

Foreign keys are always enforced:

```json
{"error": "sql_error", "message": "statement 1 (add_floor): constraint failed: FOREIGN KEY constraint failed (787)",
 "call": "add_floor", "statement": "add_floor", "statement_index": 0, "step_index": 0}
```

## Retries and conflicts

**`operation_id`** (1 to 200 characters, your choice, unique per database)
makes a write safe to retry. Sending the same request again after a lost
answer returns the stored result with `"replayed": true` and changes nothing,
even if the statements or operations it called have since been changed or
removed: the drive looks for the stored result before it checks the
registry. The same id with a different request is 409 `operation_id_reused`
"that operation_id was already used for a different change". A write that
failed isn't remembered, so retrying it runs it again. Use a natural key
where there is one (`render:job-7/out-1`).

**`base_version_id`** decides what happens if someone else committed first:

| You send | If the database changed meanwhile |
| --- | --- |
| no `base_version_id` | The drive runs your statements again on the new version, up to 3 times (`attempts` says how many). Right for appends that are correct on any version: a render landing, a log row. |
| `base_version_id` = the version you read | 409 `version_conflict` "the database changed since this change was based on it; reload and try again". Nothing is written. Right when a person decided the change from what they saw. |

On 409 `version_conflict`: read again (`GET …/database` gives
`head_version_id`), redo the change, and send it with the new version.
429 `rate_limited` means the drive is busy: no slot was free in time, or you
already have your share running. One caller (a person, service or link,
across all of its tokens) holds fewer than half of an API process's read or
write slots (at least one: 1 of 2 or 3), so firing many requests at once
gets you 429s rather than speed:

```json
{"error": "rate_limited", "message": "you already have database work running; try again when it ends"}
```

Wait `Retry-After` (2 seconds) and send the same request, with the same
`operation_id`.

## Edit rows directly

`POST /api/v1/nodes/{id}/database/edits` changes rows by key without a
registered statement. It is how the web grid saves. `base_version_id` is
required, because an edit is always based on what someone saw.

```sh
# The version the person was looking at; here, simply the current one.
SEEN=$(curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/nodes/$DB/database" | jq -r .head_version_id)
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$DB/database/edits" -d '{
  "operation_id": "edit-1", "base_version_id": "'"$SEEN"'",
  "edits": [{"op": "update", "table": "floor", "key": {"id": "R1"}, "values": {"name": "Roof terrace"}}]}'
```

The answer is a commit whose statements are named `direct:<op>:<table>`. On
a protected database an editor gets 403 "you can't edit rows of this database
directly" unless a manager turned on `editors_edit_rows`.

## Manage the schema and statements

These need the manage right.

- **Migrate:** `POST /api/v1/nodes/{id}/database/migrate`
  `{"operation_id": "migrate-v2", "sql": "ALTER TABLE floor ADD COLUMN note TEXT; PRAGMA user_version = 2;"}`
  commits a schema change as one statement named `migrate`. `ATTACH`,
  extensions, `VACUUM` and file pragmas are refused (422 `sql_error`).
- **Statements:** `PUT /api/v1/nodes/{id}/database/statements` replaces the
  whole set (what you leave out is removed), and the operations if you send
  them. Each statement is compiled against the current schema first; DDL is
  refused. A write that was planned against the old set and publishes after
  the change is 409 `version_conflict`.
- **Settings:** `PATCH /api/v1/nodes/{id}/database/settings`
  `{"editors_edit_rows": true}` or `{"protected": true}`. Turning
  `protected` off while statements are registered is 422 "a database with
  registered statements is always protected; remove its statements first".

## Follow its commits

Each commit gets the next `seq`, gapless per database. Read the commits after
a cursor:

`GET /api/v1/nodes/{id}/database/changes?after=0&limit=3`

```json
{"items": [{"seq": 1, "version_id": "01a2022e-2ae7-…", "base_version_id": null, "kind": "commit", "operation_id": "create-project-db-1",
            "statements": ["create"], "operations": [], "actor": {"id": "…", "name": "Ada"}, "at": "2026-11-22T07:35:10Z"},
           {"seq": 2, "version_id": "01a2022e-33ad-…", "base_version_id": "01a2022e-2ae7-…", "kind": "commit", "operation_id": "add-roof-1",
            "statements": ["add_floor", "rename_floor"], "operations": [], "actor": {"id": "…", "name": "Ada"}, "at": "2026-11-22T07:35:12Z"},
           {"seq": 3, "…": "…"}],
 "next_cursor": 3, "more": true, "seq": 4, "head_version_id": "01a2022e-3ae9-…", "head_committed": true}
```

A page holds at most `limit` entries (default 100, at most 1000) and at most
1 MiB; `more: true` says the log goes on. Keep `next_cursor` and pass it as
`after` next time. Items are `kind:
commit` (a transaction, edit, migration or the create) or `kind: replaced`,
when someone with the right to replaced the file outside a transaction (an
upload of a new version, a WebDAV save, a restore); a `replaced` item has
`how` and means "read the file again", not "replay these statements":

```json
{"seq": 5, "kind": "commit", "operation_id": "floors-b1-2", "statements": ["upsert_floor", "bump"], "operations": ["set_floors"], "…": "…"}
{"seq": 6, "kind": "replaced", "how": "restore", "statements": [], "operations": [], "…": "…"}
```

`head_committed: false` means the file's head was set before the drive
started its log (a file uploaded and never opened as a database): read it
again.

To be told instead of asking, subscribe a [webhook](guide-webhooks.md) on the
folder to `database.committed` and `database.replaced`:

```json
{"type": "database.committed", "id": "01a2022e-eef7-7478-8b9e-d8a8bed70719", "at": "2026-11-22T07:35:59Z",
 "actor": {"kind": "user", "id": "…", "name": "Ada"},
 "data": {"name": "project.sqlite", "operation_id": "hook-1", "seq": 7, "statements": ["set_note"], "attempts": 1,
          "version": 8, "version_id": "01a2022e-eeec-…", "base_version_id": "01a2022e-e63e-…"},
 "node": {"id": "01a2022e-2ae7-73c0-9961-a7d3aa1431e9", "kind": "file", "name": "project.sqlite",
          "parent_id": "01a2022e-2a4d-…", "path": "/Database examples/project.sqlite", "uri": "https://drive.example.com/n/01a2022e-2ae7-…"}}
```

When operations were called, `data.operations` names them (it is `[]`
otherwise). A replacement of a file the drive already knows as a database
(created, opened or its changes read through the API) that changes its
version sends:

```json
{"type": "database.replaced", "actor": {"kind": "user", "id": "…", "name": "Ada"},
 "data": {"name": "site.sqlite", "how": "restore", "seq": 6,
          "version_id": "01a20288-c4cb-…", "base_version_id": "01a20288-c3e8-…"}, "…": "…"}
```

Deliveries can arrive twice or out of order: go by `seq` (it counts both
kinds without gaps), and fill a gap with
`GET …/changes?after=<last seq you have>`. A commit sends no `file.updated`;
a replacement sends `file.updated` as well. Parameter values are never in
events.

## From an AI agent

[MCP for the drive](guide-mcp.md#tools) has seven tools for this, listed only
while the feature is on: `database_describe`, `database_query` (at most 200
rows), `database_run` (statements, `param_sets` and operations, with
`operation_id`), `database_changes`, `database_create`,
`database_set_statements` (statements and operations) and
`database_migrate`. They follow the same permissions; a read-only token can
use `database_describe`, `database_query` and `database_changes` only. Their
arguments are read like an HTTP body (the same 1 MiB cap, your access checked
before any work starts), and each database tool call must be a POST of its
own: one sent in a JSON-RPC batch is answered with how to call it instead.

## For admins

**Admin › Databases** in the web app (`GET /api/v1/admin/databases`, `/inflight`,
`/operations`, `/{id}`) shows every database with its size, versions, commits,
reads, conflicts and errors, the writes running now, and the operations log:
who, what, when, how long and the outcome. Write parameter values are never
stored. Reads are audited like previews, one `file.previewed` event per
reader, database, version and distinct query (by its SQL's SHA-256), folded
to at most one every 15 minutes; past 50 distinct queries from one reader
on one version in a window, the rest fold into one entry without SQL. See
[Admin monitor](databases.md#admin-monitor).

## Limits

| Limit | Default |
| --- | --- |
| Largest database | 64 MiB |
| One read statement | 5 s |
| One write transaction | 15 s |
| Rows per query or statement | 1,000 |
| Bytes per response | 4 MiB |
| Calls per transaction, steps per operation | 100 (edit batches: 500) |
| Statement executions per request, after `param_sets` and `each` | 5,000 |
| Parameters per request | 256 KiB |
| Writes at once, per API process | 2, then a queue of 16 waiting up to 10 s |
| Reads at once, per API process | 3 |
| One caller's share | fewer than half the slots (at least one), reads and writes counted apart |
| One request body (HTTP, or an MCP tool's arguments) | 1 MiB, else 413 `request_too_large` |

Every commit keeps a whole new version of the file and versions are never
pruned, so a database written often grows its storage quickly: see
[Known limitations](databases.md#known-limitations). Operators can change the
limits; see [Limits and configuration](databases.md#limits-and-configuration).

## How the SQL is contained

Every statement runs in a separate worker process with SQLite locked down
(no `ATTACH`, extensions or file functions, read-only connections for reads)
and memory and time limits, so a runaway query stops its worker, never the
drive. On Linux the worker is also sandboxed with seccomp (no sockets, no
`exec`, no `fork`) and Landlock (no files outside its own directory; no TCP
from ABI 4), and the sandbox is all or nothing: the API checks it with a real
worker at start, and if any layer is missing (a kernel without Landlock,
before 5.13, or a cgo build, say) the feature stays off and `GET
/api/v1/config` carries `databases_off` with the missing layer. A job whose
worker can't put a layer in place fails rather than running without it.
On macOS (local development only) there is no sandbox, so the feature stays
off there. The details are in [Safety](databases.md#safety).
