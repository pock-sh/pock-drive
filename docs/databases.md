# Databases: SQLite files the drive reads and writes

A database is an ordinary drive file: a `.sqlite`, `.sqlite3`, `.db` or `.db3`
file (or one stored as `application/vnd.sqlite3` / `application/x-sqlite3`).
It lives in a folder, is shared, versioned, downloaded, trashed and restored
like any other file. On top of that the drive can:

- **read** it with free, parameterised, read-only SQL (viewers can);
- **write** it with **named statements** and **registered operations** (named,
  ordered groups of statements that only run whole) registered on it, run as
  one bounded transaction that commits as a **new version** of the file
  (editors can, or whoever an operation names);
- tell everyone what changed: one `database.committed` event per commit (and
  one `database.replaced` when the file is replaced outside a transaction),
  delivered through folder webhooks, and a "changes since a cursor" list that
  holds both.

The feature is off unless the API runs with `DRIVE_DATABASES=1`. Off, every
route below answers `404 {"error":"not_found","message":"databases are not
enabled"}`, the MCP tools are not listed, `/api/v1/config` has no
`databases`, and `.sqlite` files preview as they always did.

Worked examples with real output: `examples/databases/`.

## Contents

- [How a write commits](#how-a-write-commits)
- [Permissions](#permissions)
- [Registered operations](#registered-operations)
- [HTTP API](#http-api)
- [Values](#values)
- [Events and webhooks](#events-and-webhooks)
- [MCP tools](#mcp-tools)
- [In the web app](#in-the-web-app)
- [Admin monitor](#admin-monitor)
- [Limits and configuration](#limits-and-configuration)
- [Safety](#safety)
- [Memory and time](#memory-and-time)
- [Errors](#errors)
- [Recipes](#recipes)
- [Known limitations](#known-limitations)

## How a write commits

1. The request names a database (node id), an `operation_id` you choose, an
   optional `base_version_id`, and the calls (statements or operations) with
   their parameters.
2. Once the caller may write the file, and before the calls are checked
   against the registry: if that `operation_id` already committed on this
   database with the same request, you get the stored result back
   (`replayed: true`), even if the statements it ran were renamed or removed
   since; with a different request, `409 operation_id_reused`.
3. The drive takes one of a bounded number of private-copy slots (per API
   process; `429 rate_limited` with `Retry-After` if the queue is full or
   the wait runs out). One caller holds at most (slots − 1) / 2 of the
   slots (at least one) at a time, so one busy caller always leaves
   slots to others, reads and writes counted separately: with the
   defaults, 1 of the 3 read slots and 1 of the 2 write slots. A caller is a
   person, whatever they call through (the web app, API tokens, MCP, the
   share links they made); each service account is a caller of its own.
   Past its share a caller has at most one call waiting in the bounded
   queue (16 places for writes, 64 for reads); its other calls are refused
   at once (`429`, "you already have database work running"), so one busy
   caller can't fill the queue. To turn everyone else away for a while,
   callers would have to hold every slot and every place in the queue at
   once: 2 + 16 = 18 distinct people or service accounts for writes,
   3 + 64 = 67 for reads (per API replica), each resending as its call ends
   (a slot is held at most 30 s, a place in the queue 10 s). Admins see who
   is waiting on the admin monitor. Then it copies
   the head version into a private directory, and runs the statements there in
   one SQLite transaction under a time limit. Any failure: nothing is
   published.
4. The result is checked (`PRAGMA quick_check`, still SQLite, under the size
   limit), uploaded as a new object, and published by **compare-and-swap**: in
   one Postgres transaction, under the same row lock uploads take, the drive
   checks the file's head is still the version it started from, inserts the
   new version, moves the head, records the `operation_id` and its result, and
   enqueues `database.committed` with the next per-database `seq`. Under that
   lock it also re-checks what was checked before the SQL ran: the statements
   and operations are still the ones the calls were planned against (else `409
   version_conflict`, "the database's statements or operations changed"), and
   a direct edit's author may still edit rows (else `403`; a manager may have
   protected the database meanwhile). Settings and registry changes take the
   same lock.
5. If the head moved meanwhile (another commit, an upload, a restore):
   - with `base_version_id`: `409 version_conflict`. You decide (re-read,
     re-apply, ask the person);
   - without it: the drive re-runs your statements on the new head, up to
     `DRIVE_DATABASES_RETRIES` times (`attempts` in the result says how many).

Different databases commit in parallel. Writes to one database serialise by
the compare-and-swap, never by a lock held during SQL. Every write keeps a full
version, so the file's version history is the database's history.

Use `base_version_id` when the change was decided from what someone saw (a
designer's save, a grid edit). Leave it out for appends that are right on any
version (a render landing, a counter, a log row).

## Permissions

| Can | Who |
|---|---|
| Read: info, query, rows, changes | anyone who can read the file (viewer) |
| Run named statements (not `internal` ones) | anyone who can edit the file (editor) |
| Call a registered operation | anyone who can edit the file, narrowed by its grant: `min_role` `manager` needs the manage right, and `principals`, if listed, limit it to those users or groups (people holding the manage right always may) |
| Create a database | anyone who can upload to the folder |
| Register statements, migrate, change settings | the **manage right**: people who can manage the file (manager, owner, admin), or a service account with the `manage_databases` capability **and** edit access |
| Edit rows directly (grid edits, `/edits`) | plain database: editors. Protected database: the manage right, or editors when a manager turned on `editors_edit_rows` |
| Replace the file outside a transaction (upload a new version, WebDAV or mount save, restore a version) | plain database: editors. Protected database: the manage right only |
| Rename, move or trash it (or a folder holding it) | plain database: editors, as any file. Protected database: the manage right only |

### Plain and protected

A database is **protected** when it has registered statements, or a manager
switched `protected` on (settings, or `"protected": true` at create). A
database created with statements is protected from the start. A plain database
is just a file editors may change any way they like.

For a protected database the statements are the contract, so the drive
refuses, to anyone without the manage right, every way of replacing its bytes
that bypasses them: an upload of a new version (refused when it starts and
again where it commits, in case protection was switched on in between), a
WebDAV or mount save, and restoring an older version (transform write-backs
never change a file, they are held for a consumer). These answer `403
forbidden` with `"protected": true`. Copies are new files and are not
affected; the copy is a plain database until someone protects it. Direct row
edits need the manage right unless a manager turned on `editors_edit_rows`.
Removing the statements makes it plain again unless `protected` was switched
on; `{"protected": false}` while statements are registered is `422`.

Renaming, moving or trashing a protected database, or renaming, moving or
trashing a folder that holds one, also needs the manage right (`403` with
`"protected": true` and the database's `node_id`): otherwise an editor could set the
database aside and upload a plain file under its name. **Protection follows
the node id**, not the name or path: a protected database stays protected
when a manager renames or moves it, and a new file uploaded under the old
name is a new, plain database.

`GET …/database` and the admin list show `protected` (and `protected_set`:
switched on, rather than implied by statements); the web viewer shows a
"Protected" or "Plain" badge, and managers get the switch.

Tokens keep their limits: a read-only token can read (the two read POSTs,
`/query` and `/rows`, are allowed for it) but never write; a token limited to
a folder reaches only databases inside it (others answer 404). The
`manage_databases` capability is for service accounts only (admin → Services);
setting it on a person is refused.

`GET …/database` returns `can: {read, write, manage, edit_rows}` for the
caller; clients show controls from it, the server enforces it regardless. An
older (pinned) version is always read-only.

## Registered operations

A statement registry says *what* SQL may run; an **operation** says *which
statements run together*. An operation is a name, declared params, and an
ordered list of steps (each a registered statement); a caller runs it whole,
as one call in a transaction, and can't run part of it. Mark a statement
`internal` and it runs only as a step of an operation: calling it directly is
`403`. That is how a database keeps an invariant that spans statements, such
as "a floor is only upserted together with the building's revision bump":

```json
{"statements": [
   {"name": "upsert_floor", "internal": true,
    "sql": "INSERT INTO floor (id, building_id, name) VALUES (:floor, :building, :name) ON CONFLICT (id) DO UPDATE SET name = excluded.name"},
   {"name": "bump", "internal": true,
    "sql": "UPDATE building SET revision = revision + 1 WHERE id = :building RETURNING revision"}],
 "operations": [
   {"name": "set_floors", "description": "Replace floors and bump the revision",
    "params": ["building", "floors"],
    "steps": [{"statement": "upsert_floor", "each": "floors"}, {"statement": "bump"}],
    "min_role": "editor",
    "principals": [{"type": "group", "id": "…"}]}]}
```

- `params`: what the caller passes. Each step's statement params must be
  among them; a step with `each: "<param>"` runs once per object of that
  array param, its params taken from the object first and the operation's
  params second (set-based writes, below).
- `min_role`: `editor` (default) or `manager`. `principals`: optional users
  (people or service accounts) or groups; when set, only they may call it
  (they still need edit access to the file). People with the manage right may
  always call it. Describe shows `may_call` for the caller.
- Names are shared with statements (an operation can't be named like a
  statement). At most `DRIVE_DATABASES_MAX_STATEMENTS` steps per operation
  (describe: `limits.max_operation_steps`); what a call runs once `each`
  steps are expanded counts against `DRIVE_DATABASES_MAX_BULK`.
- Operations are checked when registered: unknown statements, undeclared
  params, an `each` that isn't a param, a step with a param nobody gives,
  or a statement that takes an `each` (array) param itself (a statement
  takes a field of the array's objects, never the array) are `422`.
- The drive stays generic: an operation is only ordering, grouping and who
  may call it. What the SQL means is the database's business.

Call one in a transaction: `{"operation": "set_floors", "params": {"building":
"B1", "floors": [{"floor": "L1", "name": "Level 1"}, …]}}`. Its result is one
entry named after the operation, with the total `changes` and each step's
result under `steps`. The commit, its `database.committed` event, the change
log and the admin operations log carry the operation names (`operations`)
besides the statement names: each distinct name once, in the order first
named, with ` ×N` when it was named N times (100 calls of a 100-step
operation log `["insert_row ×10000"]` and `["set_floors ×100"]`, not 10,000
names). An entry holds at most 512 names in 32 KiB (`limits.max_log_names`,
`limits.max_log_bytes`); a write whose entry would be larger is refused when it
is planned, before any SQL runs (`422 invalid`, `limit` names the cap).

**Set-based writes.** To write many rows in one call, give a statement
`param_sets` (`{"name": "add_row", "param_sets": [{…}, {…}]}`) or use an
operation step with `each`. The statement runs once per set, in order, in the
same transaction, and the call has one result (total `changes`, the rows any
`RETURNING` gave). The rows written by one request are bounded by
`DRIVE_DATABASES_MAX_BULK` (5000 executions, counted across every call and
step) as well as the parameter bytes (`DRIVE_DATABASES_MAX_PARAMS_BYTES`, as
sent), the expanded request's size (`limits.max_job_bytes`, 16 MiB: each
statement's SQL once and every execution's own params, so an `each` step
whose statement falls back to a large operation-level param counts a copy
of it per item) and the transaction time. Counts and sizes are worked out
before the request is expanded: past them it is refused (`422`, with
`statement_index`) before anything is built or run. A refusal that a step
caused names it too (`step_index`, the execution's place in the expanded
request).
This is the pattern for bulk imports and for "replace this building's floors":
one request, one commit, one event, rather than one transaction per row.

## HTTP API

All under `/api/v1`, JSON in and out, the usual auth (session cookie with
`X-Drive-Request: 1`, or `Authorization: Bearer <token>`).

| Method and path | What |
|---|---|
| `POST /nodes/{folder}/databases` | Create a database in a folder (201) |
| `GET /nodes/{id}/database[?version_id=]` | Describe it: tables, columns, keys, row counts, statements, `can`, limits |
| `POST /nodes/{id}/database/query` | Read-only SQL |
| `POST /nodes/{id}/database/rows` | One table's rows, paged and sorted (the grid) |
| `POST /nodes/{id}/database/transactions` | Run named statements and operations as one transaction |
| `POST /nodes/{id}/database/edits` | Direct row edits (insert, update, delete by key) |
| `POST /nodes/{id}/database/migrate` | Run a schema script (manage right) |
| `PUT /nodes/{id}/database/statements` | Replace the named statements, and optionally the operations (manage right) |
| `PATCH /nodes/{id}/database/settings` | `editors_edit_rows`, `protected` (manage right) |
| `GET /nodes/{id}/database/changes?after=&limit=` | Commits after a cursor |
| `GET /admin/databases`, `/admin/databases/inflight`, `/admin/databases/operations`, `/admin/databases/{id}` | The [admin monitor](#admin-monitor) |

### Create

```http
POST /api/v1/nodes/{folder}/databases
{
  "name": "project.sqlite",
  "schema_sql": "CREATE TABLE floor (id TEXT PRIMARY KEY, name TEXT NOT NULL) STRICT; …",
  "statements": [
    {"name": "rename_floor", "sql": "UPDATE floor SET name = :name WHERE id = :id", "description": "Rename a floor"}
  ],
  "operations": [
    {"name": "rename", "params": ["id", "name"], "steps": [{"statement": "rename_floor"}]}
  ],
  "editors_edit_rows": false,
  "protected": false,
  "operation_id": "optional"
}
→ 201 <the describe shape below>
```

`operations` (optional) registers [operations](#registered-operations) with the statements, in the same transaction as the database, so a database
never exists without the operations it was made for. They are checked as
when they are registered later (each step names one of the
`statements` sent here; `422 invalid` naming the operation otherwise).

`schema_sql` is a script: `CREATE TABLE/INDEX/VIEW/TRIGGER`, `PRAGMA
user_version / application_id / foreign_keys`, data `INSERT`s. Its own
`BEGIN`/`COMMIT` are dropped (the drive runs it in one transaction), so the
form a project's schema file usually takes, `PRAGMA foreign_keys = ON; BEGIN;
CREATE TABLE …; COMMIT;`, is accepted as is. Foreign keys are enforced on
every write the drive makes, whatever the script says: the create, a
transaction, a direct edit and a migration all run with `foreign_keys` on, so
a dangling reference fails the write (`422 sql_error`, "FOREIGN KEY constraint
failed"). (`TestDatabaseCreateScriptAndForeignKeys`.) The file
is created as version 1 with a `file.created` event, and the create is commit
`seq` 1 (`statements: ["create"]`). The name must end in `.sqlite`,
`.sqlite3`, `.db` or `.db3` and the target must be a folder (`422 invalid`
otherwise); a name that exists in the folder: `409 name_conflict`.

With an `operation_id`, a create is idempotent for its creator (the person,
service or link that sent it): a retry with the same id and the same request
answers `200` with the database the first one made and `"replayed": true`,
also when the retry arrives while the first is still running; the same id
with a different request (folder, name, schema, statements or settings) is
`409 operation_id_reused`. Without one, a retry after a lost answer meets
`409 name_conflict`.

### Describe

```http
GET /api/v1/nodes/{id}/database
→ 200
{
  "node_id": "…", "name": "project.sqlite",
  "version_id": "…",          // the version described
  "head_version_id": "…", "is_head": true,
  "size": 40960, "seq": 12, "user_version": 10000, "application_id": 1330664010,
  "tables": [{
    "name": "floor", "type": "table",          // or "view"
    "sql": "CREATE TABLE floor (…)", "rows": 2,
    "columns": [{"name": "id", "type": "TEXT", "not_null": false, "default": null, "pk": 1}],
    "key_columns": ["id"],                      // the primary key; ["rowid"] if none; [] = not editable
    "strict": true, "without_rowid": false,
    "foreign_keys": [{"from": "owner_row", "table": "manifest", "to": "row_id"}]
  }],
  "statements": [{"name": "rename_floor", "sql": "…", "description": "…", "params": ["name", "id"],
                  "internal": false, "updated_by": {"id": "…", "name": "…"}, "updated_at": "…"}],
  "operations": [{"name": "set_floors", "description": "…", "params": ["building", "floors"],
                  "steps": [{"statement": "upsert_floor", "each": "floors"}, {"statement": "bump"}],
                  "min_role": "editor", "principals": [], "may_call": true, "updated_at": "…"}],
  "protected": true,          // statements registered, or protected_set
  "protected_set": false,     // a manager switched protection on
  "editors_edit_rows": false,
  "can": {"read": true, "write": true, "manage": false, "edit_rows": false},
  "limits": {"max_bytes": 67108864, "statement_ms": 5000, "transaction_ms": 15000, "max_rows": 1000,
             "max_result_bytes": 4194304, "max_statements": 100, "max_params_bytes": 262144,
             "max_bulk": 5000, "max_operation_steps": 100, "max_edits": 500,
             "max_job_bytes": 16777216, "max_reply_bytes": 8388608,
             "max_log_names": 512, "max_log_bytes": 32768, "max_list_bytes": 1048576}
}
```

### Query (read-only)

```http
POST /api/v1/nodes/{id}/database/query
{"sql": "SELECT id, name FROM floor WHERE floor_number >= :min ORDER BY id",
 "params": {"min": 2},
 "version_id": null,        // optional: read an older version
 "limit": 200,              // optional: rows to return; default and most DRIVE_DATABASES_MAX_ROWS (1000)
 "blobs": "base64"}         // or "size": BLOBs as {"$blob_size": n}
→ 200 {"version_id": "…", "limit": 200, "columns": ["id", "name"], "rows": [["L2", "Level 2"]], "truncated": false}
```

Exactly one statement starting `SELECT`, `WITH`, `VALUES`, `EXPLAIN` or an
informational `PRAGMA` (`table_info`, `index_list`, `foreign_key_check`,
`integrity_check`, …, or reading a setting). Named parameters only (`:name`,
`@name`, `$name`); `?` is refused. `truncated: true` means rows or bytes hit
the limit: narrow the query. Reads run on an immutable cached copy of the
version and never change anything.

### Rows (the grid)

```http
POST /api/v1/nodes/{id}/database/rows
{"table": "floor", "order_by": "name", "desc": false, "offset": 0, "limit": 100, "version_id": null}
→ 200 {"version_id": "…", "table": "floor", "type": "table",
       "columns": ["id", "name", …], "key_columns": ["id"],
       "keys": [["L1"], ["L2"]],              // each row's key values, in key_columns order
       "rows": [["L1", "Ground", …], …], "total": 2, "truncated": false, "offset": 0, "limit": 100}
```

`limit` is 100 by default and at most 500 (a larger one is taken as 500;
the answer's `limit` says which applied). `truncated: true`: the page
stopped early at the result size limit; the next page starts at `offset`
plus the rows returned. Table and column names are matched against the schema;
anything else is `422`/`404`. For display, BLOBs come back as `{"$blob_size":
n}` and text over 1000 characters as `{"$text": "<first 1000>", "$length": n}`;
use `/query` for whole values.

### Transactions (statements and operations)

```http
POST /api/v1/nodes/{id}/database/transactions
{"operation_id": "render:local/farm/job-7/out-1/still",
 "base_version_id": null,
 "statements": [
   {"name": "insert_media_version", "params": {"id": "mv-7-1", "job": "job-7", …}},
   {"name": "bump_revision", "params": {"at": "2026-11-22T05:00:00Z"}}
 ]}
→ 200
{"operation_id": "…", "node_id": "…", "version_id": "<new version>", "base_version_id": "<version it ran on>",
 "seq": 13, "attempts": 1, "replayed": false,
 "statements": [
   {"name": "insert_media_version", "columns": ["id"], "rows": [["mv-7-1"]], "changes": 1, "last_insert_rowid": 5},
   {"name": "bump_revision", "changes": 1, "last_insert_rowid": 5}
 ]}
```

A call is a statement (`{"name", "params"}`), a statement over parameter sets
(`{"name", "param_sets": [{…}, …]}`), or an operation (`{"operation",
"params"}`; see [Registered operations](#registered-operations)). Calls run in
order; all commit or none. An `internal` statement called directly, or an
operation the caller's grant doesn't cover, is `403` before anything runs.
Every parameter the statement uses must be given, and no others (`422` names
the call and its index; for a step inside an operation or a parameter set,
also `step_index`). A
statement may `RETURNING`; its rows come back. `operation_id`: 1-200
characters, unique per database; reuse it for retries of the same change, and
only for those. Failed transactions are not remembered: retrying a failed
`operation_id` runs it again. A retry of one that committed answers with the
stored result and `"replayed": true`, pinned or not, also when it arrives
while the first is still committing (it waits behind the first, which holds
the caller's share of the write slots, and does not get a false `409`; if
the first runs past the queue wait it gets `429` with `Retry-After`), and also
after the statements or operations it called were changed or removed: the
replay is looked up (by `operation_id` and a hash of the request) before the
calls are checked against the registry. The same `operation_id` with a
different body, or from another caller (another person, or another service
account), is `409 operation_id_reused`: a replay is only ever the same
caller's own answer.

The stored result is capped at 64 KiB: a larger one is stored without its
returned rows, and a replay of it has `"result_truncated": true`, each
statement's `changes` and `last_insert_rowid`, and `truncated: true` where rows
were dropped. After `DRIVE_DATABASES_RESULT_DAYS` (30) the stored result is
dropped and the commit kept: a replay then has `"result_expired": true`, the
version, `seq` and statement names, and no counts.

### Direct edits

```http
POST /api/v1/nodes/{id}/database/edits
{"operation_id": "direct:…", "base_version_id": "<the version on screen>",
 "edits": [
   {"op": "delete", "table": "floor", "key": {"id": "L9"}},
   {"op": "update", "table": "floor", "key": {"id": "L2"}, "values": {"name": "Level 2 (Lobby)"}},
   {"op": "insert", "table": "floor", "values": {"id": "R1", "name": "Roof"}}
 ]}
→ 200 <the transaction result>; statement names are direct:<op>:<table>
```

`base_version_id` is required (an edit is always based on what someone saw).
Tables only (views are read-only), and only tables with a key: the primary
key, or `rowid` (`{"key": {"rowid": 12}}`) for a rowid table without one. The
drive builds parameterised SQL from the real schema; unknown tables or columns
are `422`. An update or delete whose key matches no row is `409
version_conflict` (the row changed under you). Runs with foreign keys on.

### Migrate (manage right)

```http
POST /api/v1/nodes/{id}/database/migrate
{"operation_id": "migrate-v2", "base_version_id": null,
 "sql": "ALTER TABLE floor ADD COLUMN note TEXT; PRAGMA user_version = 2;"}
→ 200 <the transaction result>, one statement named "migrate"
```

One transaction; the script's own `BEGIN`/`COMMIT` are dropped. `ATTACH`,
journal or location pragmas, extensions and `VACUUM` are refused like
everywhere else. Statements that no longer compile afterwards are not touched:
replace them with `PUT …/statements`.

### Statements (manage right)

```http
PUT /api/v1/nodes/{id}/database/statements
{"statements": [{"name": "rename_floor", "sql": "UPDATE floor SET name = :name WHERE id = :id", "description": "…", "internal": false}],
 "operations": [<operation>, …]}     // optional
→ 200 {"items": [<statement>, …], "operations": [<operation>, …]}
```

`operations` is optional: absent keeps the current operations (they must still
fit the new statements, else `422`), `[]` removes them all. The full set (what
you leave out is removed), at most 200. Names: a letter,
then letters, digits, `_ . -`, at most 64. Each statement is one statement
(`INSERT`, `UPDATE`, `DELETE`, `REPLACE`, or a `SELECT`), compiled against the
current schema before saving; DDL, `ATTACH`, pragmas that change things and
transaction control are refused. Emits `database.statements_changed` (with
the statement and operation names). Takes the database's lock: a transaction
planned against the old registry and publishing after this is `409
version_conflict`.

### Settings (manage right)

```http
PATCH /api/v1/nodes/{id}/database/settings
{"editors_edit_rows": true, "protected": true}
→ 200 <describe>
```

Either or both. Emits `database.settings_changed`.

### Changes since a cursor

```http
GET /api/v1/nodes/{id}/database/changes?after=11&limit=100
→ 200
{"items": [{"seq": 12, "kind": "commit", "version_id": "…", "base_version_id": "…", "operation_id": "…",
            "statements": ["upsert_floor", "bump"], "operations": ["set_floors"],
            "actor": {"id": "…", "name": "Render farm"}, "at": "…"},
           {"seq": 13, "kind": "replaced", "how": "upload", "version_id": "…", "base_version_id": "…",
            "statements": [], "operations": [], "actor": {…}, "at": "…"}],
 "next_cursor": 13, "more": false, "seq": 13, "head_version_id": "…", "head_committed": true}
```

Oldest first, `limit` at most 1000 (default 100), and at most 1 MiB per
response, as encoded (`limits.max_list_bytes`): the page stops at whichever
comes first, and `more: true` says the log goes on. Keep `next_cursor` and pass
it as `after` next time. Every head move is an entry: `kind: commit` for a
transaction, edit, migration or the create, and `kind: replaced` (`how`:
`upload`, `webdav` or `restore`) when the file was replaced outside them, so a
cursor never misses one; a `replaced` entry means "re-read the file", not
"replay these statements". The log starts when the database is first used
through this API (created, opened, or this list read); `head_committed: false`
means the head was set before that (a file uploaded and never opened as a
database): re-read it.

## Values

| SQLite | JSON |
|---|---|
| NULL | `null` |
| INTEGER | number (parameters: whole JSON numbers become INTEGER, exactly, up to 64 bits) |
| REAL | number |
| TEXT | string |
| BLOB | `{"$blob": "<base64>"}` (in and out) |
| boolean parameter | `true`/`false` become 1/0 |

The engine reports text stored in columns declared `DATE`, `DATETIME` or
`TIMESTAMP` as RFC 3339 text (its driver parses those types); other text comes
back exactly as stored.

## Events and webhooks

Every commit (transactions, edits, migrations, and the create) enqueues one
event in the same Postgres transaction that moves the head, so it is never
lost and never sent for something that did not commit:

```json
{"id": "…", "seq": 4512, "type": "database.committed", "routine": false,
 "actor": {"kind": "user", "id": "…", "name": "Render farm"}, "channel": "api",
 "node_id": "…", "node_name": "project.sqlite",
 "data": {"name": "project.sqlite", "version_id": "…", "version": 13, "base_version_id": "…",
          "operation_id": "render:…", "seq": 13, "statements": ["insert_media_version", "bump_revision"],
          "operations": [], "attempts": 1},
 "client": {"ip": "…", "user_agent": "…"}, "at": "…"}
```

That is the event as the activity feed (`GET /nodes/{id}/activity`) gives it (the
envelope of [docs/api.md](api.md)); a webhook delivers the same `data` in its
own body (`{"id", "type", "at", "node", "actor", "data"}`). The outer `seq` is
the drive's event sequence; `data.seq` is the database's own change cursor.
`data.operations` lists the registered operations called (`[]` when none).

When the file is replaced outside a transaction (an upload of a new version,
a WebDAV or mount save, a restore), the same Postgres transaction records a
`kind: replaced` change-log entry with the next `seq` and enqueues one
`database.replaced` event (`data`: `name`, `version_id`, `base_version_id`,
`seq`, `how`), beside the file's usual `file.updated`. Subscribe to both to
follow a database. This happens only for a file the drive already knows as a
database (created, opened or its changes read through this API), and only
when the version actually changed.

`seq` is gapless and increasing per database, across both kinds.

What one commit sets off, exactly:

- one `database.committed` event (webhooks subscribed to it or to `*`; the
  live feed). A commit emits **no** `file.updated`, so webhooks for
  `file.updated`, the mass-change guard and upload statistics do not count
  commits; the create emits `file.created` like any new file.
- one `extract` job (search text, thumbnail, metadata, then the worker's
  embeddings), coalesced per database: a job still queued for an older version
  of the same file is pointed at the new head instead of adding one, and a new
  one waits 5 seconds, so a burst of commits is indexed about once. A job
  already running finishes its version and the next commit queues one more.
- transforms bound to the file with "run on source change" re-run, the same as
  for any new version: the head moving fires the transforms trigger. Runs are
  keyed by their inputs, so each commit is a new input and can start its own
  run; the databases feature does not coalesce them. Don't bind an eager
  transform to a database that commits many times a minute (bind it lazily,
  or to an export of the database).

Subscribe with a folder webhook
(`POST /api/v1/nodes/{folder}/webhooks` with `event_types:
["database.committed"]`, see `docs/api.md`): deliveries are signed
(`X-Drive-Signature: sha256=<hmac>`), retried, and survive an API restart.
Delivery is at least once and not ordered: use `seq` (and `GET …/changes` to
fill gaps) rather than arrival order. Parameter values are never in events.

## MCP tools

On the drive's MCP endpoint (`/mcp`), with the same rules as HTTP (token
folder limit and read-only flag apply), recorded with channel `mcp`, and not
listed while the feature is off:

| Tool | What |
|---|---|
| `database_describe` | Tables, columns, keys, row counts, statements, `can` |
| `database_query` | Read-only SQL, at most 200 rows, with `truncated` |
| `database_run` | Named statements, statements over `param_sets`, and registered operations as one transaction, with `operation_id` and optional `base_version_id` |
| `database_changes` | Commits after a cursor |
| `database_create` | Create a database in a folder (upload access) |
| `database_set_statements` | Replace the statements, and optionally the operations (manage right) |
| `database_migrate` | Schema script (manage right) |

A tool's arguments are read exactly as an HTTP body is (one shared reader,
`core.DecodeDatabaseRequest`): at most the request cap (see [Limits and
configuration](#limits-and-configuration)), params and `param_sets` kept as
raw JSON until their size is checked, the caller's right on the database
(or, to create one, the folder) checked before a slot is taken, so a caller
without access never holds one, list items counted before decoding, and
decoded holding the tool's read or write slot. The whole `tools/call`
POST is at most the cap plus 16 KiB of JSON-RPC envelope: a larger one that
names a database tool is refused with HTTP `413` before any of it is
decoded. Call each database tool in a POST of its own; one that arrives any
other way (a batch, say) is answered with how to call it, its arguments
never decoded.

## In the web app

When `/api/v1/config` has `databases`, a database file opens in the big
preview as a database:

- tables and views with row counts; a table's columns, types, keys and
  foreign keys; rows paged by the server and sorted by any column; NULL, long
  text and BLOBs (size only) shown plainly;
- a read-only query box with clear errors;
- a version picker: an older version opens read-only and labelled;
- for people allowed to edit rows: edit a cell, add and delete rows, review the
  batch, then Save (one commit on the version on screen) or Discard; if
  someone saved first, nothing is saved and a "changed, reload" message
  offers a reload;
- for editors: the named statements and operations with a run form (only
  the ones the caller may call; `internal` statements are listed as such,
  without a run button), and the change log (commits and replacements);
  for managers also the "Protected" switch and the "Editors may edit rows
  directly" setting;
- a "Protected" or "Plain" badge; virtual tables (fts5, rtree, ...) listed
  as "not previewable", with no columns or row count, and views over them
  listed without columns (see [Virtual tables](#virtual-tables));
  long text cut to 1000 characters in the grid (the query box shows it
  whole) and BLOBs as their size.

Too large, not SQLite, or the feature off: the file previews as before, with a
plain message.

A project file (a SQLite file whose `application_id` is `OPRJ`, the
pock-projects format) opens as its project page instead: the project, its
overview model, floors and spaces, deliverables, referenced files and recent
changes, read with one read-only query as the signed-in person. "Database" in
the same bar shows the tables above, one click away. Any other SQLite file
opens as a database as before.

## Admin monitor

Admin → Data → Databases (admins only; the API refuses everyone else):

- totals for the last 24 hours, and **open now**: writes queued or running on
  any API replica against the cap (copies per replica);
- **hot files**: write rate, conflict rate, average queue wait and
  transaction time;
- **all databases**: path, size, protected, versions and the bytes they hold,
  head, commits and reads per hour and day, conflicts, errors, last writer,
  last commit; searchable and sortable;
- the **operations log**: who (person or service, token name, via web, API or
  MCP), what (kind, statement names), when, how long, rows changed, the
  version made, outcome and reason; filter by database, actor, kind, outcome
  and time;
- a drill-down per database: its operations, change log, webhook deliveries
  of `database.committed`, statements and settings.

| Route | Query |
|---|---|
| `GET /api/v1/admin/databases` | `q` (name or path), `sort` (`hot`, `name`, `size`, `versions`, `commits`, `reads`, `conflicts`, `errors`, `last_commit`), `limit` ≤ 500 (default 200), `cursor` |
| `GET /api/v1/admin/databases/inflight` | `limit` ≤ 500 (default 200), `cursor` |
| `GET /api/v1/admin/databases/operations` | `node_id`, `actor_id`, `kind`, `outcome`, `since`, `until`, `before` (RFC 3339), `limit` ≤ 500 (default 100), `cursor` |
| `GET /api/v1/admin/databases/{id}` | `operations_cursor`, `changes_cursor`, `statements_cursor`, `deliveries_cursor` |

Every list is a page: at most its `limit` rows and 1 MiB as encoded, with
`next_cursor` (null at the end) to pass back as `cursor`. The drill-down's
four sections (operations and changes newest first, statements by name,
deliveries newest first) are each at most 50 rows in a quarter of that, and
`next.<section>` is the cursor for `<section>_cursor`. Lists take a list slot
(6 per API process, 3 per caller, never a read or write slot) until their
response is written; past them they queue like reads and then answer `429`.

What is kept: every write attempt (kinds `transaction`, `edit`, `migrate`,
`create`, `statements`, `settings`; outcomes `committed`, `replayed`,
`conflict`, `refused`, `error`), reads as hourly counts per database, and
only slow (1 s or more) or failed reads individually with their SQL cut to 500
bytes on a character boundary (and a reason to 300). **Write parameter values are never stored.** Kept for
`DRIVE_DATABASES_OPLOG_DAYS` (30).

Reads are also audited the way previews are: info, rows and query write a
`file.previewed` event (routine, `data.database` = `info`/`rows`/`query`, the
version, the query's SQL cut to 500 bytes and its `sql_sha256`). Repeats
fold like access checks: a read is recorded the first time for its reader,
database, version and kind (for a query, and its SQL's hash) in an API
process, then at most every 15 minutes, with `data.reads` the number of
calls it stands for. One reader's distinct queries on one version are
recorded each on its own up to 50 per 15-minute window; past that they fold
into one entry without SQL (`data.distinct_over_cap: true`) until the window
ends, so a stream of unique queries can't flood the log. An admin reading inside a restricted folder without a
grant is recorded every time, as `admin_override` and not routine. Changes an
admin makes there above their grant (statements, settings, migrations) are
flagged `admin_override` too. "Open now" rows are written by each
replica with a 5-second heartbeat; rows without one for 30 seconds are ignored
and pruned.

Prometheus (no node, path or actor labels): `drive_database_operations_total{kind,outcome}`,
`drive_database_refusals_total{reason}`, `drive_database_queue_wait_seconds`,
`drive_database_transaction_seconds{kind}`, `drive_database_inflight{state}`,
`drive_database_reads_total{outcome}`, `drive_database_read_seconds`.

## Limits and configuration

| Variable | Default | What |
|---|---|---|
| `DRIVE_DATABASES` | `0` | `1` turns the feature on |
| `DRIVE_DATABASES_MAX_BYTES` | 64 MiB | Largest database opened or produced |
| `DRIVE_DATABASES_STATEMENT_MS` | 5000 | One read statement |
| `DRIVE_DATABASES_TRANSACTION_MS` | 15000 | One whole write transaction |
| `DRIVE_DATABASES_MAX_ROWS` | 1000 | Rows returned per query or statement |
| `DRIVE_DATABASES_MAX_RESULT_BYTES` | 4 MiB | Bytes returned per response |
| `DRIVE_DATABASES_MAX_STATEMENTS` | 100 | Calls (statements or operations) per transaction, and steps per registered operation; an edit batch takes this or 500, whichever is more (`max_edits`) |
| `DRIVE_DATABASES_MAX_PARAMS_BYTES` | 256 KiB | Parameters per request |
| `DRIVE_DATABASES_MAX_BULK` | 5000 | Statement executions per request, after `param_sets` and `each` steps are expanded (not the number of calls: that is `MAX_STATEMENTS`) |
| `DRIVE_DATABASES_COPIES` | 2 | Writes at once (each a private copy and a worker), per API process |
| `DRIVE_DATABASES_READS` | 3 | Reads at once (each a worker), per API process; 4 × `QUEUE` reads may wait for one |
| `DRIVE_DATABASES_WORKER_MB` | 64 | Memory budget of one SQL worker process (see [Memory and time](#memory-and-time)) |
| `DRIVE_DATABASES_QUEUE` | 16 | Writes waiting for a copy (0: none, busy at once) |
| `DRIVE_DATABASES_QUEUE_WAIT_MS` | 10000 | Longest wait for a slot before `429`: a copy (writes), a read, or a change-log or admin list page |
| `DRIVE_DATABASES_RETRIES` | 3 | Re-runs of an unpinned write after a lost race (0: none) |
| `DRIVE_DATABASES_CACHE_MB` | 256 | Read cache of immutable versions, per process |
| `DRIVE_DATABASES_TMPDIR` | system temp | Where private copies live |
| `DRIVE_DATABASES_OPLOG_DAYS` | 30 | Operations log and read statistics retention |
| `DRIVE_DATABASES_RESULT_DAYS` | 30 | Stored commit results (replays); the commits stay |
| (fixed) | 512 names, 32 KiB | One change-log or operations-log entry's statement and operation names (`max_log_names`, `max_log_bytes`); a write over either is refused when planned |
| (fixed) | 1 MiB | One page of the change log or an admin monitor list (`max_list_bytes`) |
| (derived) | 1 MiB | One request body, HTTP or MCP tool arguments: `MAX_PARAMS_BYTES` + 768 KiB (SQL, statements, the JSON around them), at most 1 MiB; over it is `413 request_too_large`, refused before anything is decoded (a declared `Content-Length` before a byte is read). A body may also decode into at most `MAX_STATEMENTS` + max(`MAX_BULK`, `max_edits`) + 10,000 list items (calls, param sets, edits, statements, operation steps; not values inside params), counted before decoding, else `413` too |

## Safety

The engine is `modernc.org/sqlite` (pure Go, no cgo). **All SQL on a user's
file runs in a separate worker process** (the API binary started again with
`DRIVE_SQLEXEC_CHILD=1`, one job per process, no environment but its limits),
so a statement the engine cannot interrupt, or one that exhausts memory, takes
down a worker and never the API. Every connection, the drive's own
introspection included, is hardened before any SQL runs:

| Layer | What it stops | Its own test (fails when only it is removed) |
|---|---|---|
| Authorizer (allow-list of actions, functions and tables) | `ATTACH`, `load_extension`, `fts3_tokenizer`, `readfile`/`writefile`/`fsdir`/`zipfile`/`edit`, `sqlite_dbpage`, reading virtual tables, pragmas outside a short list, DDL outside migrations | `TestLayerAuthorizer` |
| Attached-database limit 0 | `ATTACH` if the authorizer let it through | `TestLayerAttachLimit` |
| Read-only connection for reads | writes from a read | `TestLayerReadOnlyConnection` |
| `query_only` for reads | writes through a read-write handle | `TestLayerQueryOnly` |
| Defensive mode | writing the schema table, `writable_schema` | `TestLayerDefensive` |
| `trusted_schema` off | schema objects (views, triggers) calling unsafe functions or pragma tables | `TestLayerTrustedSchemaOff` |
| Temporary storage in memory | temp files outside the private copy directory | `TestLayerTempInMemory` (a configuration check: a temp file has no behaviour a test can see) |
| Engine limits (SQL length, columns, expression depth, compound selects, VDBE ops per step, function arguments, LIKE pattern, variables, trigger depth, value length) | oversized or runaway statements | `TestEngineLimits` |
| Per-statement and per-transaction deadlines, on every execution including `quick_check` | slow SQL | `TestQuickCheckHasADeadline`, `TestDatabaseValidationHasADeadline` |
| Worker killed at the deadline plus 1 s | functions the engine cannot interrupt (`instr`/`replace` on huge values) | `TestWorkerKilledAtDeadline`, `TestUninterruptibleFunctionStopped` |
| Memory limits (below) | memory bombs | `TestHeapLimitRefusesMemoryBomb`, `TestMemoryBombRefusedInWorker`, `TestDatabaseWideRowsRefused` |
| Resident-memory watchdog, reported on the status pipe | memory the heap limits don't see | `TestWorkerMemoryStatus` (`DRIVE_SQLEXEC_REMOVE=watchdog`) |
| Worker sandbox, all or nothing (Linux, below): a reply from a worker missing any layer is refused, and the feature starts only after a real worker shows every layer | a degraded worker's results being used; the feature running half-sandboxed | `TestWorkerSandbox`, `TestDegradedReplyRefused`, `TestStartupCheck`, `TestStartupCheckRefusesMissingLayer`, `TestDatabasesStartOnlySandboxed`, `TestDatabasesOffWithoutSandbox` |
| Landlock: the job's own directory read-write, its version file read-only, nothing else | reading or overwriting other databases' cached files in the private directory, a service-account token, `/etc` | `TestLandlockLayer` (`DRIVE_SQLEXEC_REMOVE=landlock`) |
| seccomp allow-list | sockets, exec, new processes, namespaces, io_uring, signals to the API, other processes' limits | `TestSeccompLayer` (`DRIVE_SQLEXEC_REMOVE=seccomp`) |
| The API non-dumpable | a worker (same uid) reading the API's `/proc` environment, maps, memory | `TestNonDumpableParent` (with Landlock removed: Landlock covers the same probe) |
| Resource limits (`RLIMIT_NOFILE`, `_FSIZE`, `_CPU`, `_CORE`) | descriptor, file-size and CPU exhaustion | `TestRlimitsLayer` (`DRIVE_SQLEXEC_REMOVE=rlimits`) |
| `no_new_privs` | (needed to install Landlock and seccomp unprivileged) | `TestNoNewPrivsLayer` (`DRIVE_SQLEXEC_REMOVE=nnp`: the worker is refused) |
| Per-row and per-response byte counts | huge results | `TestResultBytesCountedPerRow`, `TestDatabaseWideRowsRefused` |
| No virtual-table modules on the connection (`sqlite3_drop_modules`; only `json_each`/`json_tree` kept) | module code (fts5, rtree, ...) running on the file's own, possibly hostile, shadow data: through table_info, count(*), a view, a trigger or `quick_check` | `TestNoModuleCodeOnShadowData`, `TestTriggerOnVirtualTableRefused` (`DRIVE_SQLITEDB_REMOVE=modules`) |
| Virtual tables listed, never read; shadow tables read, never changed | reading or writing a virtual table if a module were there; corrupting the file's index | `TestVirtualTablesListedNotRead`, `TestShadowTablesReadOnly`, `TestDatabaseVirtualTablesListedNotRead` |
| Checked before publishing (`quick_check` under the deadline, still SQLite, under the size limit) | damaged results | none on its own: no test can make the engine write a damaged file, so removing the check fails nothing (`TestWriteSteps` runs it) |

The `TestLayer*` tests are in `api/internal/sqlitedb/safety_test.go`; each was
checked by removing only its layer (`DRIVE_SQLITEDB_REMOVE=<layer>`, read only
by the package's test binary built with `-tags sqlexec_testhooks`; no build of
the drive reads it) and seeing it fail. The authorizer is the outer wall, so removing it fails several other
tests too. Layers the authorizer already covers (the attach limit, read-only,
`query_only`, defensive) are tested with the authorizer off, since otherwise
nothing reaches them. Private copies live in a `0700` directory per process,
removed on exit (stale ones from dead processes are removed on start).

### Virtual tables

**No virtual-table module code ever runs on a user's file.** A module (fts5,
rtree, geopoly, fts3/4, dbstat) reads the file's shadow tables, which an
upload can poison, and runs as soon as anything touches its table: not only a
`SELECT`, but `PRAGMA table_info`, `count(*)`, a view or a trigger over it, a
bare `quick_check`/`integrity_check`, even SQLite's own column probe in
`PRAGMA table_list`, all before the authorizer sees the statement. So every
connection drops every module (`sqlite3_drop_modules`) before it reads the
schema, keeping only `json_each` and `json_tree`, which read their arguments,
never the file (`pragma_*` table-valued functions are registered by SQLite
on first use and are unaffected). Anything that reaches a virtual table fails
with "no such module" before any module code runs.

What a user sees with a file that has virtual tables:

- **Read**: yes. Ordinary tables, their rows and queries work as usual;
  shadow tables (`f_data`, `f_content`, `r_node`, ...) are ordinary tables
  and readable. The virtual table itself, and any view over it, can't be
  queried ("no such module"); `MATCH` full-text search does not work.
- **Describe**: the virtual table is listed as virtual with its `CREATE`
  text, no columns and no row count; a view over it is listed without
  columns; shadow tables are listed as tables.
- **Write**: yes, to ordinary tables. Writing a virtual table, or a table
  whose trigger touches one, is refused. Shadow tables are never changed
  (matched by name, `<virtual table>_<suffix>` with the built-in modules'
  suffixes, since SQLite's own rule needs the module): a write would
  silently corrupt the index the file carries for software that does load
  the module. A migration can't `ALTER` or `DROP` them, or drop the
  virtual table (that needs the module).
- **Integrity**: the check after a write and on a downloaded version runs
  `quick_check` per ordinary table (shadow tables included: they are plain
  b-trees); virtual tables are skipped, and with no module SQLite skips
  their `xIntegrity` too.

Virtual tables are found twice for listing and the authorizer: from SQLite's
own `PRAGMA table_list` and from the `CREATE VIRTUAL TABLE` text of every
schema row, whatever its type column says (a "view" or "index" row with that
text is a virtual table too), read with the SQL lexer (comments and quoting
can't hide one); each way has its own test (`TestVirtualFoundBySQLite`,
`TestVirtualFoundByText`, `TestVirtualTextInOtherRows`).

### The worker sandbox

On Linux every worker runs inside a sandbox, and **the sandbox is all or
nothing**: every layer is required, never best effort. At start the API
launches a real check worker that tries, from inside its layers, what each
must stop; on every job the worker reports its layers, and the API refuses a
reply that lacks one (an error, never a result). If any layer is unavailable
the feature stays **off**, and `databases_off` in `GET /api/v1/config` (and
the admin Databases tab) names the missing layer. No setting of a release
build weakens it.

The layers:

- **Process**: one job per process, in its own session and process group,
  killed with the API and at its deadline, with only its job's pipes and an
  environment of its limits. The API is non-dumpable, so a worker can't read
  its memory or environment.
- **Limits** it can't raise: open files, file size, CPU time, memory, no core
  files.
- **`no_new_privs`**, which the next two need.
- **Landlock**: the worker reaches its own job directory and, for a read,
  its version file read-only; nothing else (no other databases, no `/proc`,
  no `/etc`, no tokens). From Landlock ABI 4 it also denies TCP.
- **seccomp**, an allow-list: no sockets, `exec`, new processes, `ptrace`,
  `io_uring`, namespaces, mounts, or signals to anything but itself.

The drive must be built without cgo (`CGO_ENABLED=0`, as the published image
is); a cgo build keeps the feature off. The minimum kernel is Linux 5.13
(Landlock ABI 1). Outside Linux (macOS, local development only) there is no
sandbox and the feature stays off.

## Memory and time

Each worker process gets a budget, `DRIVE_DATABASES_WORKER_MB` (64 MiB), split:

| Limit | Share | Default | What it does |
|---|---|---|---|
| SQLite hard heap limit | 3/8 | 24 MiB | an allocation past it fails with "out of memory" (`422 statement_memory`) |
| SQLite soft heap limit | 1/4 | 16 MiB | SQLite frees its caches first |
| Go memory limit (`GOMEMLIMIT`) | 1/2 | 32 MiB | the worker's Go heap collects hard before growing |
| Resident-memory watchdog | 1x | 64 MiB | polls the worker's RSS every 5 ms; past the budget the worker writes "memory" on its status pipe and exits (`422 statement_memory`) |
| `RLIMIT_DATA` (Linux) | 2x + 128 MiB | 256 MiB | a backstop for address space; the watchdog acts first |

Per connection: page cache 2 MiB (enough for the B-tree interior pages of a
64 MiB file, so scans don't thrash), temp storage in memory (so sorter and
temp B-trees count against the heap limit, which bounds sort memory), and a
value limit of 8 MiB, below the 24 MiB heap so one value can't spend it. Rows
are counted as they are read, at the size of the JSON they become: a row over
the response byte limit stops the read (`422 result_too_large`) before the
next is fetched.

How a worker's answer reaches the client: the worker renders everything an
answer carries from the file (tables and columns for describe, columns and
rows for a query, a grid page's keys and cells, a write's statement
results) as final JSON itself, without HTML escaping (a `<` is one byte),
and counts it as encoded against one cap, the reply cap (`limits.max_reply_bytes`:
`MAX_RESULT_BYTES` + 4 MiB, 8 MiB by default); past it the worker answers
`422 result_too_large` instead. On the pipe the answer is framed: a length,
a small header (limits, errors, counts), then the JSON. The API checks every
length against the cap before it allocates for it, and a worker that claims
or sends more is killed at once (`result_too_large`). The API never decodes
those bytes: it writes its own small head (ids, versions, settings) and the
worker's bytes after it into the response; for MCP, a database tool's answer
is written once, compact, as the JSON string of its text content, escaping
as it streams (at most two bytes a byte). A replay's stored statements are
returned as stored. Requests are bounded the same way before anything is
built: the expanded job (`limits.max_job_bytes`, 16 MiB) is worked out by
arithmetic from the request's sizes.

Every database route and MCP tool call holds its read or write slot from
before its worker starts until its response is written, and the write has a
deadline of 10 seconds from its first byte (an 8 MiB answer at about 7
Mbit/s), so a slow client can't pile up answers outside the slot count, and
holds a slot for at most the work's own limit (statement or transaction)
plus that window. A read of a version that isn't cached yet also fetches and
checks the file first, inside its slot, within one transaction's time
(15 s, fetch and check together), and only once per version: a file that is
refused (too large, not a database, `quick_check` failing) stays refused for
5 minutes without being fetched or checked again, so a hostile file can't
make every read pay for its check. A check that runs out of time is not
remembered (on a busy pod a good file can run out of time too): the next
read checks it again, in that caller's own slot. A read slot is held
at most 15 + 5 + 10 = 30 seconds the first time a version is read and
5 + 10 = 15 seconds after; one caller holds one of the three. Why a worker stopped comes from its
status pipe (fd 3: memory, or the sandbox failing), never from its stderr.

The limits are set so that the API, with every slot busy on hostile input,
stays inside its memory; a soak test measures it. Raise `COPIES`, `READS`,
`WORKER_MB` or `MAX_RESULT_BYTES` only together with the API's memory.

Time: a read statement stops at `DRIVE_DATABASES_STATEMENT_MS`, a write
transaction (all its statements, the check and the publish) at
`DRIVE_DATABASES_TRANSACTION_MS`; validation of an uploaded or created file
runs under the transaction deadline. SQLite interrupts between VDBE steps, but
a few functions do a lot of work in one step (`instr` and `replace` on
multi-megabyte values are quadratic; `trim` with a set and `json_patch` are in
theory too): the worker is killed at the deadline plus 1 second, so these
answer `statement_timeout` as well. A `LIKE` with many `%` is not one of them
(it is linear in practice and the pattern is capped at 1000 bytes).

## Errors

| Status, `error` | When |
|---|---|
| `404 not_found` | Feature off, no such file, or not visible to you (or your token's folder) |
| `403 forbidden` | You can see it but not do this (viewer writing, editor migrating, read-only token) |
| `409 version_conflict` | `base_version_id` is not the head any more; an edit's row is gone; or the statements or operations changed while the write ran |
| `409 operation_id_reused` | The `operation_id` committed with a different request |
| `409 name_conflict` | Creating a database whose name exists |
| `413 database_too_large` | The file, or the result, is over the size limit |
| `413 request_too_large` | The request body is over the cap (1 MiB by default), or holds too many list items to decode |
| `422 not_a_database` | Not a SQLite file (or damaged) |
| `422 sql_error` | SQL that fails or is refused; `statement`/`statement_index` say which |
| `422 invalid` (`limit: max_log_names` or `max_log_bytes`) | The write's log entry would name more distinct statements and operations, or more bytes of them, than a log entry holds; refused before any SQL runs |
| `422 statement_timeout` | Ran past its time limit |
| `422 statement_memory` | Needed more memory than a worker may use |
| `422 result_too_large` | One row, or the whole result, is over `DRIVE_DATABASES_MAX_RESULT_BYTES`; select fewer or shorter columns, or page |
| `403 forbidden` with `"protected": true` | Replacing, renaming, moving or trashing a protected database without the manage right |
| `403 forbidden` | Calling an `internal` statement directly, or an operation your grant doesn't cover |
| `422 invalid` | Bad request (unknown parameter, bad statement name, …) |
| `429 rate_limited` | No slot free in time, or you already hold your share of them; `Retry-After: 2` |
| `403 forbidden` (sealed) | The file is in a sealed folder |
| `423 managed` | The file is managed by an integration that refuses the replace |

## Recipes

**An integration appending rows** (renders, sensors): register an `INSERT …
ON CONFLICT (natural key) DO NOTHING` statement, use the natural key as the
`operation_id`, send no `base_version_id`. Re-deliveries replay; parallel
senders never conflict.

**An editor saving what a person changed**: read `version_id` with the data
you show, send it as `base_version_id` on save. On `409 version_conflict`
re-read, re-apply or ask, and save again.

**A revision counter and change log**: end every write with an `UPDATE
manifest SET revision = revision + 1 … WHERE changes() > 0` and an `INSERT INTO
change_log SELECT … WHERE changes() > 0`; they run in the same commit, and a
no-op write bumps nothing. See `examples/databases/manifest/`.

**Following a database**: a folder webhook for `database.committed` and
`database.replaced`, plus `GET …/changes?after=<last seq>` on start-up and
whenever a `seq` is missing.

**Keeping an invariant across statements**: mark the statements `internal`
and register the operation that runs them in the right order; callers can then
only change the data the whole way. See `examples/databases/manifest/`.

**Bulk writes**: one call with `param_sets`, or an operation with an `each`
step, inside `DRIVE_DATABASES_MAX_BULK`; split larger imports into several
transactions with their own `operation_id`s.

## Known limitations

- Every write publishes a whole new version of the file, and the drive never
  prunes versions: they are kept until the file is deleted forever. A 5 MiB
  database written 500 times holds about 2.5 GB, all of it counted against any
  folder quota above it (quotas count every version's object once), and a
  commit that would pass the quota is refused like an upload. The archive
  tiers apply as to any file (older versions move to colder storage with the
  file). Admin → Databases shows each database's version count and the bytes
  they hold; to reclaim space, copy the database (a new file, one version) and
  delete the old one forever. Version pruning is not part of this feature.
  Measured on the local stack: 300 commits each appending a 2 KB row to one
  database left 301 versions; the head was 608 KiB and the versions together
  91 MiB (a growing file costs storage quadratically). Commit latency barely
  moved (median 52 ms for the first 50, 65 ms for the last 50): nothing on the
  commit path reads the version history, except the quota check, which sums a
  quota folder's versions once per commit.
- One private copy per write: throughput on a single database is bounded by
  copy plus run time; writes to different databases scale with
  `DRIVE_DATABASES_COPIES` and replicas.
- The read cache is per API process.
- `DATE`/`DATETIME`/`TIMESTAMP` text is normalised to RFC 3339 by the driver.
