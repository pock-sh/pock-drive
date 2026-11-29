# Scripts: actions on folders

Scripts are small Lua programs that add actions to folders, such as an
**Add floor** button that makes a new floor's folders. An admin uploads
them, reviews them and approves them before they can run. A script can
only do what it declared and the admin approved, and only inside the
folders it is attached to.

Scripts are off unless the operator turns them on. While they are off,
`GET /api/v1/config` reports `"scripts": false` and every scripts route
answers `404`.

## A script

A script returns its declaration from `drive.script { … }`:

```lua
local function add_floor(ctx, input)
  local floors = drive.folders.ensure(ctx.binding.folder_id, "Floors")
  local floor, created = drive.folders.ensure(floors.id, input.floor)
  log.info("floor ready", { name = floor.name, created = created })
  return { folder = floor.id, created = created }
end

return drive.script {
  api = 1,
  title = "Avengers Tower floors",
  rights = {
    { "drive.read", "binding" },
    { "drive.create", "binding" },
  },
  actions = {
    add_floor = {
      label = "Add floor",
      who = { run = { min_role = "editor" } },
      form = {
        { name = "floor", type = "text", label = "Floor name", required = true, max_length = 40 },
      },
      run = add_floor,
    },
  },
}
```

The drive reads the declaration without letting the script touch
anything. A declaration with an unknown field, an unknown `api` or a right
this drive doesn't offer is refused, and the refusal names the field.

Every run reads the declaration again and must read the same one that was
approved, functions included; if it doesn't, nothing of the run happens
(`declaration_changed`). Reading is made repeatable: while the top level
runs, `math.random` always gives the same numbers, `tostring` of a table
or function gives a counter (`table: 1`) rather than an address, and there
is no clock. Build the declaration from constants, not from chance.

| Field | Meaning |
|---|---|
| `api` | Always `1`. |
| `title`, `description`, `owner` | What reviewers and users see. |
| `rights` | `{ right, scope }` or `{ right, scope, { only… } }`. The script can do nothing else. |
| `actions` | Named entry points: `label`, `icon`, `placement`, `where`, `who`, `confirm`, `form` (or `steps`), `refusals`, `run`. `run(ctx, input)` gets the run's context and the form's values. `where` is `anchor` (the bound folder; the default), `children`, `subtree`, or a path under the bound folder written like a right's scope, `binding:*/Deliverables/*`: the action shows and runs only on folders at that path, and only for someone who can open every folder on the way. |

### Rights and scopes

Each right reads like the calls it allows; the table under "Host calls"
lists every right, what it lets the script do, and which calls need it.
Some rights take a third element that narrows them to particular values:
tag prefixes for `tags.write`, link modes for `links.create`, the
operations (and `statement:<name>`) for `db.run`, event names for
`events.emit`, and actions for `actions.call`. For example,
`{ "db.run", "binding:*/todo.sqlite", { "add_todo", "statement:finish" } }`
lets the script run only those two, and only on databases named
`todo.sqlite` one folder down. `db.run` must name its databases by a path
pattern like this (not plain `binding`, nor `**` alone): the approval and
binding screens list the databases it matches now, and it also covers any
database later placed at that path. The script can't rename or move a
database under the pattern itself. A call with a value
the right doesn't list fails with `forbidden`. Entries for the same right
and scope are joined.

`drive.read_beyond_caller` lets a script read items that the person
running it cannot see; without it, a script reads only what the person
who clicked could see themselves. `drive.write_beyond_caller` lets it
make the changes its other rights allow where the person running it could
not; without it, every change is one the person who clicked could make
themselves.

A scope says where a right applies. `binding` means the folder the script
is attached to and everything inside it. `binding:<path>` means paths
inside that folder: `*` matches one name and `**` matches any depth. For
example, `binding:*/Models` is the Models folder of each project.

### Who sees and runs an action

`who = { see = { … }, run = { … } }`. A person who matches any part of a
rule is admitted by it:

- `min_role`: at least this role on the folder (`viewer`, `contributor`,
  `editor` or `manager`).
- `can`: may `read`, `upload`, `write` or `manage` it.
- `groups`: particular groups, each by its name (any case), never its id.
  Approving the version pins each name to the group that has it then: a
  group renamed later still counts, and a group made or renamed to the
  name later does not; a name no group had at approval admits nobody (the
  person sees the same as anyone else the rule leaves out). The review
  screen shows the group each name means, and whether it is pinned.
- `principals`: ids of particular people.
- `admins = true`: drive admins.
- `at = "folder"`: where `min_role` and `can` are judged (below). Leave it
  out for both folders.

If an action has no `run` rule, only admins may run it. If it has no
`see` rule, the people who may run it are the ones who see it.

A rule must admit the person both on the folder where they click and on
the folder the script is attached to, by the same part of the rule:
`min_role` or `can` must hold on both folders (a role on a subfolder is
not a role on the attached folder, and a role on one folder with `can` on
the other is not enough); `groups`, `principals` and `admins` don't
depend on the folder. A rule that says `at = "folder"` judges `min_role`
and `can` on the folder where they click only, so a project's manager who
holds nothing on the attached Projects folder may run it on their project
(`request_files` does this); the action is still offered only inside the
attached folder, and the setting admits no admins it would not otherwise.
The review screen says which reading each rule uses. Admins act as managers everywhere, so a rule with
`min_role` or `can` admits them; a rule that only names `groups` or
`principals` does not (the review page says so for each action). Admins
can still stop, revoke and inspect every script.

### What a script sees when someone clicks

A script acts as its own identity, but it never shows the person who
clicked anything they couldn't see themselves:

- `drive.nodes.get`, `drive.nodes.list`, `drive.nodes.find` and `drive.db.describe` answer
  only for items that both the script and the person may read, and whose
  folders between the attached folder and the item the person may read.
  Anything else is "not found" (or missing from a listing, or `nil`).
- `drive.folders.create`, `drive.folders.ensure` and `drive.folders.ensure_path` work only in folders the
  person can see. A folder the run makes is one of these, since a new
  folder has its parent's access; if someone else takes their access away
  while the run goes on, the next folder it makes there is refused and
  the run fails. A parent they can't see is
  "not found", like a missing one. A folder is made only where the person
  could make one themselves; anywhere else they fail with `forbidden`,
  whether or not something of that name is there. A name taken by an item
  the person can't see fails with `conflict` ("the name … is taken
  there"), as it would for them in the drive; such an item is never
  returned or entered.
- Folder names are single names, checked as the drive checks a name you
  type: no `/` or `\`, not `.` or `..`, not empty, no control characters
  or spaces at either end, at most 255 bytes. `drive.folders.ensure_path` takes a list
  of 1 to 10 names, so a form value can never become a path.
- `drive.db.run` works only on a database the person can see and edit: one they
  can't see is "not found", one they can't edit is `forbidden`.
- A script approved with `drive.read_beyond_caller` reads as itself alone.
  One approved with `drive.write_beyond_caller` may make folders where the
  person can't add (for example, a wizard that creates a project folder in
  `Projects`), still only in folders they can see, and a name taken there
  by something hidden from them is still "taken". Either way, the results
  of its runs are shown to admins only, and the person running it is told
  only whether it finished; `run.reveal` is how such a script sends the
  person to what it made.

What this promises, in plain words: in a run by someone, without a
"beyond" right, the script reads only what that person can read and
writes only where they could write, and anything they can't see looks
exactly like something that isn't there (except that its name is taken,
as the drive itself would tell them). With `drive.write_beyond_caller`,
the person running it can make folders where they couldn't themselves,
names them through its form, and so can learn whether a name is already
taken in a folder they may not be able to list. Other people learn
only that an action was run, where, by whom and when, and see the
changes it was approved to make: a run's reads leave no trace for
anyone else, and only the person who ran it and admins can open the run
itself. It holds within one run, not
across runs: a script with write rights can leave what it read in a run
by someone with wider access where later runs, and other people, see it.
Approving a script's write rights means trusting its author with them;
the review page says what each right allows, in plain words.

### Forms

Each `form` field has a `name`, `type` (`text`, `number`, `checkbox`,
`select` or `folder`), `label` and optional `help` and `required`. Text
fields take `max_length` and `pattern`, number fields take `min`, `max`
and `integer`, and select fields take `options`. A folder field must be a
folder inside the attached one that the person can use. The drive checks
every input before the script starts and refuses unknown fields.

## Host calls

A script reaches the drive only through these calls, and each is checked
against its rights. A refused call raises an error table
`{ code, message }`, which the script can catch with `pcall`.

A call that names an item takes its id. Values passed to a call are JSON:
a `nil` in a table drops its key (or leaves a hole in a list, which is
refused), so to send JSON `null`, say a database parameter with no value,
pass `drive.null`: `drive.db.run(db, "seed", { postcode = drive.null })`.
Values coming back from the drive read a JSON `null` as `nil`.

The table below is generated from the drive's own list of calls, so it is
always the full list.

<!-- ops:begin -->
### Calls

Every call below is checked by the drive when it is made. Calls that act on the drive need a right (see Rights below); in a run someone started, reads answer only what that person can see too, and writes are made only where they could make them, unless the script holds a right to go beyond them. A refused call raises `{ code = …, message = … }`; besides the codes listed, any call can raise `forbidden`, `invalid`, `quota`, `unavailable`, `stopped`. In a preview, a call that changes the drive is only planned, and answers with a placeholder id (`plan:3`) that later calls in the same preview accept.

| Call | Right | In a preview | Cost | What it does | Also raises |
|---|---|---|---|---|---|
| `drive.nodes.get(id) -> node` | `drive.read` | runs | 1 | An item inside the script's reach; a planned item's planned shape in a preview. Returns {id, name, kind, parent_id, path}. | `not_found` |
| `drive.nodes.list(id, {limit, cursor}) -> {items, next}` | `drive.read` | runs | 2 | A folder's items, a page at a time. Returns a page of a folder's items (limit up to 100). | `not_found` |
| `drive.nodes.find(id, "a/b/c") -> node or nil` | `drive.read` | runs | 1 | The item at a relative path under a folder, or nil. Returns the item at a relative path, or nil. | — |
| `drive.nodes.move(id, folder) -> node` | `drive.move` | planned | 1 | Moves an item into another folder; both must be inside the right's scope. Returns the moved item. | `not_found`, `conflict` |
| `drive.nodes.rename(id, name) -> node` | `drive.rename` | planned | 1 | Renames an item. Returns the renamed item. | `not_found`, `conflict` |
| `drive.nodes.trash(id, {if_empty}) -> {id, trashed}` | `drive.trash` | planned | 1 | Moves an item to the trash, from where it can be restored; nothing is ever deleted for good. A folder goes with everything in it, including what neither the person nor the script can see. With if_empty = true it goes only if it holds nothing at all (every item in it counts, whoever can see it; checked in the trash's own transaction, so nothing arrives in between), else the call fails with conflict, in the same words whatever it held. Returns {id, trashed = true}. | `not_found`, `conflict` |
| `drive.folders.create(parent, name) -> node` | `drive.create` | planned | 1 | Makes a folder; the name must be free. Returns the new folder. | `not_found`, `conflict` |
| `drive.folders.ensure(parent, name) -> node, created` | `drive.create` | planned | 1 | The folder with this name in a parent, made if missing. Returns the folder, and whether it was made. | `not_found`, `conflict` |
| `drive.folders.ensure_path(parent, {"a", "b"}) -> node, created` | `drive.create` | planned | 1 | The folders of a path given as a list of names, made where missing. Returns the last folder, and whether any was made. | `not_found`, `conflict` |
| `drive.files.text(id, {version, max_bytes}) -> {text, truncated, pages}` | `drive.read` | runs | 2 | A file's extracted text. Returns a file's extracted text (up to 256 KiB). | `not_found` |
| `drive.files.versions(id) -> {{id, number, size, sha256, created_at}…}` | `drive.read` | runs | 1 | A file's versions. Returns a file's versions, newest first. | `not_found` |
| `drive.tags.list(id) -> {tags}` | `drive.read` | runs | 1 | An item's tags. Returns an item's tags. | `not_found` |
| `drive.tags.add(ids, tags) -> {changed}` | `tags.write` (tag prefixes) | planned | 1 | Adds tags to up to 100 items; a new tag that looks like one in use is refused. Returns how many items changed. | `not_found`, `conflict` |
| `drive.tags.remove(ids, tags) -> {changed}` | `tags.write` (tag prefixes) | planned | 1 | Removes tags from up to 100 items. Returns how many items changed. | `not_found`, `conflict` |
| `drive.tags.suggest(id) -> {{tag, support, of}…}` | `drive.read` | runs | 3 | Tag suggestions for an item, as the person running it would get them. Returns tags the drive suggests for an item. | `not_found` |
| `drive.links.create(id, {mode, expires_at, max_uses, message}) -> {id, mode, expires_at}` | `links.create` (link modes) | planned | 1 | Makes a share link (view, download or upload; never with a password) to an item. Returns the new link, by id: never its address (run.reveal(id) shows that to the person who ran the action). | `not_found` |
| `drive.links.list(id) -> {links = {{id, mode, expires_at, max_uses, uses, created_at, revoked}…}}` | `links.create` | runs | 1 | The share links this script made to an item. Returns the links this script made to an item (ids, never addresses). | `not_found` |
| `drive.links.revoke(link_id) -> {revoked}` | `links.create` | planned | 1 | Revokes a share link this script made. Returns {revoked = true}. | `not_found` |
| `drive.db.describe(id) -> {tables, operations, statements, version}` | `db.read` | runs | 1 | A database's tables, registered statements and operations, and head version. Returns a database's tables, operations and head version. | `not_found` |
| `drive.db.query(id, sql, params) -> {columns, rows, truncated}` | `db.read` | runs | 5 | Runs one read-only query on a database (up to 1000 rows; blobs come back as their size). Returns the rows of one read-only query. | `not_found` |
| `drive.db.run(id, "operation" or "statement:name", params) -> {version_id, seq, replayed}` | `db.run` (operations, or statement:<name>) | planned | 1 | Runs one registered operation or statement the right names, as one commit. Returns the commit. | `not_found`, `conflict` |
| `drive.db.create(parent, name, {schema_sql, operations, statements}) -> node` | `db.create` | planned | 1 | Makes a database, with its operations, in one step. Returns the new database. | `not_found`, `conflict` |
| `drive.search(q, {folder, types, tags, limit}) -> {items}` | `search` | runs | 5 | Searches, finding only what the person running it could find. Returns up to 50 matching items. | `not_found` |
| `drive.events.emit(name, node, data) -> {id}` | `events.emit` (event names) | planned | 1 | Announces one of the script's declared events on an item. Returns the event's id. | `not_found` |
| `drive.actions.call(script, action, input, {folder}) -> {result, run, withheld}` | `actions.call` ([source:]path#action) | runs | 10 | Runs another bound script's action, which acts under its own rights. Returns the other action's result. | `not_found`, `chain_limit`, `script_failed` |
| `drive.store.get(key) -> value or nil` | `store` | runs | 1 | A value remembered between runs of this binding. Returns a value remembered by an earlier run. | — |
| `drive.store.set(key, value) -> true` | `store` | planned | 1 | Remembers a value for later runs (256 KiB per binding). Returns true. | — |
| `drive.store.delete(key) -> existed` | `store` | planned | 1 | Forgets a remembered value. Returns whether the key existed. | — |
| `drive.store.list({prefix}) -> {{key, size, updated_at}…}` | `store` | runs | 1 | The keys remembered for this binding. Returns the remembered keys. | — |
| `run.reveal(id) -> true` | — | runs | 1 | Shows the person running it something this run made, when the run ends, if they can open it. Returns true. Only in a run someone started. | — |
| `run.caller_can(id, "read" \| "upload" \| "write" \| "manage") -> bool` | `drive.read` | runs | 1 | Whether the person running it may do that to an item. Returns true or false. Only in a run someone started. | — |
| `log.info(message, fields)` | — | runs | — | Adds a line to the run's log (admins read it). | — |
| `log.warn(message, fields)` | — | runs | — | A warning line in the run's log. | — |
| `log.error(message, fields)` | — | runs | — | An error line in the run's log. | — |
| `print(…)` | — | runs | — | log.info of its arguments. | — |
| `run.refuse(name)` | — | runs | — | Ends the run with one of the action's declared refusals (refusals = { name = { field, message } }): the person who ran it is told its words, as approved, even when the run's result is withheld, unless the script reads beyond them. | `script_failed` |
| `std.fail(code, message, fields)` | — | runs | — | Ends the run on purpose, with a message for the person running it. | — |
| `time.now() -> time` | — | runs | — | The time the run started: the same value for the whole run. Returns the run's start, RFC 3339 in UTC. | — |
| `time.add(t, {days, hours, minutes, seconds}) -> time` | — | runs | — | A time moved by an amount. Returns a time. | `invalid` |
| `time.format(t, layout, tz) -> text` | — | runs | — | A time as text (%Y %m %d %H %M %S %a %b %j %%), in a time zone. Returns text. | `invalid` |
| `time.parse(text) -> time` | — | runs | — | Reads an RFC 3339 time. Returns a time. | `invalid` |

A run may spend 500 units of calls (the Cost column) and make 100 changes.

### Shapes of answers

The calls that answer with many things do not all answer the same way:

- `drive.nodes.list` answers one page, `{items, next}`: up to `limit` items (100 at most, and by default). When `next` is not nil there are more: call again with `{ cursor = next }` until it is nil. A folder of 101 items needs two calls; a loop that reads one page sees only the first 100.
- `drive.tags.list` answers `{tags}`: every tag on the item, in one answer.
- `drive.links.list` answers `{links}`: every link this script made to the item.
- `drive.files.versions` answers a list, newest first, with nothing around it (`versions[1]` is the newest).
- `drive.store.list` answers a list of `{key, size, updated_at}`, with nothing around it.
- `drive.search` answers `{items}`: at most `limit` (50 at most), the best first; there is no next page.
- `drive.files.text` and `drive.db.query` cut long answers: `truncated` is true when the text or the rows were cut, and what came back is only the start.

Reading every item of a folder, a page at a time:

```lua
local function list_all(folder)
  local out, cursor = {}, nil
  repeat
    local page = drive.nodes.list(folder, { cursor = cursor })
    for _, item in ipairs(page.items) do out[#out + 1] = item end
    cursor = page.next
  until cursor == nil or cursor == ""
  return out
end
```

### Rights

A right is `{ right, scope }` or `{ right, scope, { only… } }`. The scope is `binding` (the folder the script is attached to and everything in it) or `binding:<path>` (`*` is one name, `**` any depth). The third element narrows the right to the values it lists.

| Right | Third element | Risk | What the approval screen says |
|---|---|---|---|
| `drive.read` | not allowed | low | Read folders and files in {scope}, only where the person running it can |
| `drive.create` | not allowed | low | Create folders in {scope} |
| `drive.rename` | not allowed | low | Rename items in {scope} |
| `drive.move` | not allowed | high | Move items within {scope} |
| `drive.trash` | not allowed | high | Trash items in {scope}: they go to the trash, where they can be restored, and are never deleted for good; trashing a folder takes everything in it, even items the person running it cannot see |
| `tags.write` | optional: tag prefixes | low | Add and remove tags starting with {only} on items in {scope} |
| `links.create` | optional: link modes | medium | Make share links ({only}) to items in {scope}, and list or revoke the links it made |
| `db.read` | not allowed | medium | Read databases in {scope} |
| `db.run` | required: operations, or statement:<name> | medium | Change databases in {scope}, and any database later placed at that path, only with {only}; it may run these operations even where a database keeps them for its managers or for people it names |
| `db.create` | not allowed | medium | Create databases in {scope} |
| `events.emit` | required: event names | low | Announce {only} on items in {scope}: people who can see an item see it there, and other scripts' hooks can react to it |
| `actions.call` | required: [source:]path#action | medium | Run these actions of other scripts, only where the person running it may run them (or, when it runs on its own, only actions that allow that); what it passes them is kept on their runs, for whoever may read those: {only} |
| `store` | not allowed; scope must be `binding` | low | Remember things between runs in the folder it is attached to (up to 256 KiB); what a run for one person remembers, a later run for someone else can show them; what it remembers when it runs on its own, only its runs on its own read back |
| `search` | not allowed | low | Search in {scope}, only for what the person running it could find |
| `drive.read_beyond_caller` | not allowed | medium | Read what the person running it cannot see in {scope}; its results are then shown only to admins |
| `drive.write_beyond_caller` | not allowed | medium | Make the changes its other rights allow in {scope} where the person running it could not; it still only changes folders that person can see, and its results are then shown only to admins, though the person still sees whether it succeeded |
<!-- ops:end -->

`log.info/warn/error(msg, fields)` add lines to the run's log (admins
read it), `print(…)` is `log.info`, and `std.fail(code, message, fields)`
ends the run as failed with a message meant for the person running it.
`time.now()` is the moment the run started, the same for the whole run;
`time.add`, `time.format` and `time.parse` work on RFC 3339 times.

A script has no files, network, clock (beyond `time.now`) or OS access, and no way to load
other code. `math.random` is repeatable within a run. A run has limits on
time (30 seconds by default), host calls (500 units, most calls costing 1; the table gives each call's cost), changes (100), log lines
(200), result size (64 KiB) and coroutines (256 made in the run, counting
finished ones; past that the run fails with `quota`, even if the error is
caught).

<!-- f1 -->
### Moving, tagging, sharing and remembering

- **Move and trash need their own rights** (`drive.move`, `drive.trash`),
  which the approval screen shows as high risk. Trash is never a full
  delete: a trashed item can be restored, and a script can't empty the
  trash. In a run someone started, the person must be able to make the same
  change themselves: Write on the item (and add to the destination, for a
  move; delete, for the trash). A script can't move, rename or trash the
  folder it is attached to. An item on legal hold, in a sealed folder, a
  generated file or a protected database refuses as it would for a person
  (`conflict`). So does anything that changes a managed folder's structure
  (adding, renaming, moving in or out, trashing): only its service may.
- **A name that is taken** at the destination of a move or rename is
  `conflict`, whether or not the person can see the item that has it.
- **Tags**: `drive.tags.add` and `remove` take up to 100 ids. The third
  element of `tags.write` limits the tags to those starting with its
  prefixes. `drive.tags.list` and `drive.tags.suggest` answer as the person
  running it would see them.
- **Links**: a script makes a link only where the person running it could
  make that link themselves, and never with a password. The link is the
  script's: `drive.links.list` shows, and `drive.links.revoke` revokes, only
  links the script made. The audit names the script and the person it ran
  for.
- **Databases**: `drive.db.query` runs one read-only statement (up to 1000
  rows; blobs come back as their size). `drive.db.create` makes a database
  with its statements and operations in one step.
- **Search** finds only what both the script and the person running it can
  read, and says nothing about anything else (no totals).
- **The store** (`store` right) remembers JSON values between runs of the
  same attachment: up to 128 keys, 256 KiB, 64 KiB per value, keys of
  letters, digits and `_ . : / -`. Anyone whose run can run the script reads
  it; in a run someone started, changing it needs that person to be able to
  edit the attached folder. What a hook or a schedule stores (a run on its
  own, which reads as the script itself) is read back only by its runs on
  its own and by runs that read beyond their person, never by an ordinary
  click: to show people what a hook found, write it into the drive, where
  the drive decides who sees it. Admins can read and clear it
  (`GET /api/v1/admin/script-bindings/{id}/store`,
  `DELETE /api/v1/admin/script-bindings/{id}/store/{key}`).
- **In a preview**, these calls plan instead of change; `drive.store.get`
  returns a value planned earlier in the same preview, and reading the text,
  versions, query or suggestions of a planned item is `invalid`.
<!-- /f1 -->

## Using actions

A folder's actions, for the caller:

`GET /api/v1/nodes/{id}/actions`

```json
{ "actions": [ { "binding_id": "…", "action": "add_floor", "label": "Add floor",
  "placement": ["toolbar"], "form": [ … ], "can_run": true, "rights": [ … ] } ] }
```

`"stopped": true` means an admin has paused all scripts.

Run an action:

`POST /api/v1/nodes/{id}/actions/{binding}/{action}/runs`

```json
{ "input": { "floor": "Level 88" }, "request_id": "optional-retry-key" }
```

With `"preview": true` the run makes no change: every change it would
make is planned instead, and the run record carries `plan`, the list of
planned changes with a sentence such as "This will create 2 folders.". A
preview leaves no event. A planned folder has an id like `plan:3` that
later calls in the same preview accept. A script that reads beyond the
person running it shows them `"plan_withheld": true` instead.

The run finishes before the response arrives. Sending the same
`request_id` again returns the same run instead of starting another. The
response is the run record: `state` (`succeeded` or `failed`), `result`,
`error`, `duration_ms`, the input as sent (without secret fields) and
`revealed`, what the run showed you (`[{ id, name, uri, kind }]`, only
ones you can open).

`GET /api/v1/script-runs/{id}` reads a run. Only two people can open it;
to anyone else, managers of its folder and the script's owner included,
its id is "not found", like a missing one. How a run went (its state,
code, times) can depend on what the person who ran it can see.

- The person who started it: its state and times, the result, the input
  as sent, and an `error` of `{ code, message }` where `code` is one of
  `timeout`, `memory`, `quota`, `stopped`, `lost`, `chain_limit`, `failed` or
  `script_failed` (the script ended the run with `std.fail`, whose message
  and field problems are meant for you, or with one of its action's
  declared `refusals` through `run.refuse(name)`: that one's words are
  told to you even when the rest of the run is withheld, unless the script
  reads beyond what you can see). Their view has
  `"redacted": true`.
- Admins: all of it, including its `log`, `calls` (every read it made),
  `writes` (each change it made, recorded as it happened) and the
  script's own error text.

A run of a script with `drive.read_beyond_caller` or
`drive.write_beyond_caller` has `"result_withheld": true` for the person
who ran it, who is told only whether it finished: it `succeeded` or
`failed` (code `failed`). Admins see how it ended. `revealed` is still given to the person who ran
it. A run that doesn't succeed reveals nothing.

A run leaves one event, `script.run_started`, on the folder it was run
in, when it starts. Everyone who can read that folder can see it in its
activity (it is routine: shown with `include_routine`), so they see
which action was run there, by whom and when, never how it ended: it is the same
for every run and names only the script, version, binding, action, run
and what started it (`trigger`). Webhooks and the live stream don't send it. How the run ended is on
the run record, for the person who ran it and admins.

A token can start an action only if it can write, and, when it is limited
to a folder, only if the script's attached folder is inside that folder.

Errors: `404` when you can't see the action, `403` when you may see it
but not run it (or scripts are stopped, or your token can't), `422` for
invalid input, and `429` when you already have an action running, when
you start actions too fast, or when the drive is busy: a click waits up
to 2 seconds for room to run, then gets `429` with `Retry-After: 5`,
always the same answer. Actions share the drive's capacity, so heavy use
by others can make yours slower.

If your request goes away before the run ends (you close the page, your
client gives up), the run stops; a change it was making when you left is
finished first. Finished runs are kept for 30 days.
