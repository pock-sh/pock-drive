# Scripts: hooks and schedules

A bound script can run on its own, without anyone clicking: when something happens in its
folder (a **hook**, `on`), or on a timetable (a **schedule**, `every`). It can also announce
its own events for other scripts to react to. Each part is off unless the operator turns
it on: hooks with `DRIVE_SCRIPTS_HOOKS=1`, schedules with `DRIVE_SCRIPTS_SCHEDULES=1` (each
needs `DRIVE_SCRIPTS=1`; the older `DRIVE_SCRIPTS_AUTOMATION=1` turns on both). A pilot is
clicks and hooks. One action
setting off another goes through an event, never a direct call while `DRIVE_SCRIPTS_CALLS`
is unset. Every route below is for admins
only.

Read [Scripts: actions on folders](guide-scripts.md) first: hooks and schedules use the same
script file, rights and approval as actions.

## Who a hook acts as

A hook or schedule acts as the script, and only as the script:

- It has the rights its version was approved with, inside the folder it is bound to, and
  reads what a member of that folder reads.
- The person whose change set it off (who uploaded the file, say) lends it nothing. It never
  acts as them, and `ctx.event.actor` says only what kind of thing caused the event
  (`person`, `script`, `link` or `system`), never who.
- Anything it writes there is visible to that folder's members, like any other change.

The approval screen says so in plain words ("Runs on its own, without anyone clicking…").
A script with a hook or schedule is rated at least medium risk, and high when it can also
move or trash items or go beyond the person running it.

Its runs are recorded like any run. With no person running them, only admins can read those
records. Members see that a hook ran (`script.run_started`, on the bound folder, with
`trigger` `event` or `schedule`) and what it changed, nothing else.

## Declaring hooks

```lua
return drive.script {
  api = 1, title = "Inbox sorter",
  rights = { { "drive.read", "binding" }, { "drive.move", "binding:*/Inbox/**" } },
  actions = {},
  on = {
    ["file.created"] = {
      where = { under = "*/Inbox", extension = { "pdf", "dwg" }, via_link = true },
      run = function(ctx)
        -- ctx.event.node is the new file; ctx.folder is the bound folder
      end,
    },
  },
}
```

A script has at most 20 hooks, one per event type. The types a hook may name:

| Event | When | `ctx.event.data` |
|---|---|---|
| `file.created` | a file is uploaded or made | `name`, `size`, `content_type`, `via_link` (true when it came through an upload link) |
| `file.updated` | a new version | `name`, `size`, `version` |
| `node.moved` | moved within the bound folder | `from_parent_id`, `to_parent_id` (each null unless the script reads that folder) |
| `node.renamed` | renamed | `from`, `to` |
| `node.trashed` | put in the trash | `name`, `parent_id` |
| `node.tagged` / `node.untagged` | tags added or removed | `tags`, `via` |
| `database.committed` | a database commit | `version`, `operations`, `statements` |
| `link.used` | a share link used for an upload or download | `action` |
| `folder.created` | a folder is made | `name` |
| `script.<namespace>.<name>` | a script announced it (below) | `payload`, `emitted_by` (`script_id`, `source`, `path`) |

Nothing else of the stored event reaches the script.

`ctx.event` is `{ id, type, at, node = { id, name, path, kind }, actor = { kind }, data }`.
`node.path` is the item's path below the bound folder, and `kind` is `folder`, `file` or
`database`.

### `where`

A hook's `where` narrows what it reacts to. Every key given must match:

| Key | Matches |
|---|---|
| `under` | a path below the bound folder, as in a right's scope (`*/Inbox`, `Projects/**`); the item must be strictly inside a matching folder |
| `kind` | `folder`, `file` or `database` |
| `extension` | 1 to 20 extensions, lower case without the dot |
| `tag` | `name`, `name:value` or `name:*`, on the item's tags |
| `via_link` | `file.created` only: whether the file came through an upload link |
| `operations` | `database.committed` only: the commit ran one of these operations |

### What a hook reacts to

An event is delivered to a hook only when all of these hold, checked in this order:

1. The item is the bound folder or inside it.
2. The binding is on, and the script is approved at the version the binding runs and not
   revoked.
3. The event was not caused by this same script, unless the hook says `reentrant = true`.
4. The script can read the item through this binding: no restricted folder lies between the
   bound folder and the item. This is checked again just before the hook runs.
5. The `where` filter matches.
6. The chain has room (below).

Each delivery records the version and the filter that admitted it. Just before the hook
runs, 3 and 5 are checked again against the hook **as now approved**: a delivery queued
under an earlier version, or before the filter or `reentrant` changed, runs only if the
current hook admits it too; otherwise it is skipped with the reason `filter_changed`. The
review of a new version shows a hook whose filter or `reentrant` changed
(`changed_hooks`) and how many deliveries wait under another version
(`pending_deliveries`); an admin can skip them before approving (external review 2026-11,
finding G).

A hook on the script's own namespace (`script.<its namespace>.*`) must say
`reentrant = true`.

### Loops and `ctx.chain`

Every run knows the path that led to it (its lineage: the click, schedule or event at the
root, then each hook). A delivery of a hook that is already on its own path is not run
(`loop_detected`): A → B → A stops at A's second delivery. A hook that means to come back
says `reentrant = true` and may come back `max_repeats` times (1 if not said, 3 at most;
`max_repeats` needs `reentrant`). One chain sets off at most 8 hooks at one step (the rest
are `chain_limit`). A script sees only `ctx.chain = { depth, root, hop }`: how deep it is,
how the chain began (`"click"`, `"event"` or `"schedule"`) and its place on its path, never
who or what came before it. The review and binding warn when a version or binding makes a
loop possible.

## Declaring schedules

```lua
every = {
  weekly_count = { cron = "0 8 * * mon", tz = "Australia/Sydney", run = function(ctx)
    -- ctx.tick = { at = "2026-11-30T21:00:00Z", missed = 0 }
  end },
},
```

A script has at most 10 schedules, each named with a lower-case letter and then up to 39 of
`a-z`, `0-9` and `_`.

- `cron` has five fields: minute, hour, day of month, month, day of week. Names (`mon`,
  `jan`), ranges, lists and steps are allowed, as are `@hourly`, `@daily`, `@weekly`,
  `@monthly` and `@yearly`.
- A day given in both day fields matches either of them, as in cron.
- A schedule may not fire more often than every 5 minutes.
- `tz` is an IANA zone and defaults to UTC. Times are wall-clock times in that zone. A time
  skipped by a daylight-saving change does not fire. A time that happens twice fires once,
  the first time.
- Each schedule fires a few seconds after its time, by a fixed offset of at most a minute,
  so that many schedules don't start at once.
- One run at a time. A tick that comes while the previous one is still waiting or running
  does not queue another run. Ticks missed so, or while the drive was down, are counted in
  the next run's `ctx.tick.missed`.

## The script's own events

```lua
events = { namespace = "project", emits = {
  files_requested = { about = "Someone asked for the drawings", webhook = false },
} },
rights = { { "events.emit", "binding", { "files_requested" } } },
-- in a run:
drive.events.emit("files_requested", item_id, { floor = 3, note = "for the client" })
```

- **Namespace.** The first approved version that declares a namespace claims it for its
  repository. A script from another repository that declares the same namespace can't be
  approved (409 "the event namespace … belongs to …"). An event of a namespace is delivered
  only when the repository owning it announced it.
- **Event type.** Each event is `script.<namespace>.<name>`.
- **Payload.** At most 20 fields, each named with 1 to 40 of `a-z`, `0-9` and `_`. A value is
  text up to 200 characters, a number, true or false, or a list of up to 50 of those. The
  whole payload is at most 4 KiB.
- **Who may announce.** Announcing is a write, and is recorded like one.
  - It needs the `events.emit` right naming the event, on an item the script can change.
  - In a run someone clicked, that person must be able to change the item too, unless the
    script was granted `drive.write_beyond_caller` there.
- **Who sees the event.**
  - Members of the item see it in its activity and live stream.
  - Webhooks get it only when the event is declared with `webhook = true`.
- **What a subscriber learns.** A subscriber's `payload` field that holds an item id comes
  through only when the subscriber can read that item, and is null otherwise.

## Chains

Everything a click, hook or schedule sets off counts against one **chain**. For example, a
hook on an event a script announced, then a hook on that one's event, and so on:

| Limit | |
|---|---|
| depth | 4 (the run that started the chain is depth 0) |
| runs | 20 in the chain |
| writes | per run, by its depth: 100, 50, 25, 12, 6 (depths 0 to 4) |
| time | per run, by its depth: 120 s halved at each depth (120, 60, 30, 15, 7.5 s), and never more than a run's own limit (30 s by default) |
| calls | 5 `drive.actions.call` calls in one run; a called action can't call again |

The writes and time are each run's own, fixed by its depth, never by what the chain's
other runs spent, so a busy run never decides whether another one may run or write
(`scriptapi.HopWrites`, `scriptapi.HopTime`). The chain's totals follow from them and the
20 runs; there is no single budget of 200 writes or 120 s that all runs share.

A run past the depth or the run count does not start: it is recorded as skipped with the
code `chain_limit`, its delivery says `chain_limit`, and the chain shows which limit it
reached. A run past its writes is stopped at the write that goes over, and its chain
records the `writes` limit; one past its time stops as `timeout`. A hook set off
from a click's chain still has no person (`on_behalf_of` is null): only the click itself
runs for the person.

## Delivery

- **One follower.** One follower reads the event log in order, never past an event whose
  transaction might still commit. It queues one delivery per hook and event. A delivery is
  never queued twice, even with several servers or after a restart.
- **At least once.**
  - A server that stops mid-run loses the delivery's lease. About the run's time limit plus
    30 s later, the delivery is queued again and runs again.
  - A hook may therefore run twice for one event. Write hooks so that running twice is
    harmless (`drive.folders.ensure`, not `create`).
- **One at a time per binding.** A binding's deliveries run one after another, oldest first.
  A delivery waiting out a retry lets the next one go ahead, so order is not guaranteed
  across retries.
- **Retries.**
  - A run that ends `unavailable`, `timeout`, `memory`, `crashed`, `lost`, `stopped` or
    `protocol` is tried again after 10 s, doubling each time up to 30 min.
  - It is tried up to 8 times, and only while the event is less than 24 hours old. After
    that the delivery is **dead**.
  - Any other failure is dead at once.
  - A retried run is recorded, but announces nothing new: members see one `run_started`
    per delivery.
- **What is skipped.**
  - Events older than 24 hours are not delivered. After a long outage the follower jumps
    to the first event within the window, and Admin › Automation shows the gap.
  - A binding holds at most 500 waiting deliveries. Past that, events are kept as skipped
    deliveries (reason `backlog`) and the hook shows when it **fell behind**.
- **Pauses and stops.**
  - A paused binding's deliveries wait, and events while it is paused are not queued
    (counted as `skipped_paused`).
  - A revoked script's deliveries are cancelled, and so are a deleted binding's.
  - The stop switch holds every delivery where it is.
- **Fairness.**
  - The binding served least recently goes next.
  - A binding starts at most 60 runs a minute.
  - Automation never takes the last run slot of a server: a person's click always has one,
    and a hook waits rather than take it.

## Admin routes

All are under `/api/v1/admin`, for admins only (403 otherwise), and answer 404 while scripts
are off. Errors are `{ "error", "message" }`.

| Method | Path | |
|---|---|---|
| GET | `/api/v1/admin/scripts/automation` | whether automation is on, the follower's place, and every hook and schedule |
| GET | `/api/v1/admin/scripts/deliveries` | deliveries, newest first: `?state=&binding=&cursor=&limit=` |
| POST | `/api/v1/admin/script-deliveries/{id}/retry` | queue a dead or skipped delivery again, from its first attempt |
| POST | `/api/v1/admin/script-deliveries/{id}/skip` | skip a waiting or dead delivery: `{ "reason"? }` |
| GET | `/api/v1/admin/script-chains` | chains, newest first: `?limited=true&cursor=` |
| GET | `/api/v1/admin/script-chains/{id}` | one chain and its runs |
| GET | `/api/v1/admin/scripts/graph` | what can set off what |

Pausing and resuming a binding's automation is the binding's own pause and resume
(`POST /api/v1/admin/script-bindings/{id}/pause`, `/resume`).

`GET /api/v1/admin/scripts/automation`:

```json
{ "on": true, "slots": 2, "automation_slots": 1,
  "cursor": { "seq": 1042, "horizon": 1042, "lag_seconds": 0 },
  "gap": { "from_seq": 12, "to_seq": 880, "at": "…" },
  "subscriptions": [ { "id": "…", "binding_id": "…", "script": { "id": "…", "source": "…", "path": "…" },
    "kind": "on", "name": "file.created", "next_at": null,
    "last": { "state": "succeeded", "at": "…", "run_id": "…" },
    "queued": 0, "dead": 0, "skipped_self": 3, "missed_ticks": 0, "dropped": 0, "fell_behind_at": null } ] }
```

`off_reason` says why automation is off. `gap` appears after the follower skipped events
past the age limit.

A delivery:

```json
{ "id": "…", "subscription": { "id": "…", "kind": "on", "name": "file.created" }, "binding_id": "…",
  "event": { "id": "…", "type": "file.created", "node_id": "…" }, "tick_at": null,
  "state": "dead", "reason": null, "attempts": 8, "next_at": "…", "last_run_id": "…",
  "last_error": { "code": "timeout", "message": "…" }, "created_at": "…" }
```

- **state:** `queued`, `running`, `succeeded`, `dead`, `skipped` or `cancelled`.
- **reason:** `chain_limit`, `too_old`, `unreadable`, `backlog`, `admin`, `binding_gone`,
  `folder_trashed`, `event_gone` or `filter_changed`.
- **Retry and skip** answer `{ "delivery" }`. They answer 409 when the delivery is in
  another state, and each is recorded in the admin log (`script.delivery_retried`,
  `script.delivery_skipped`).
- **Dead deliveries** write no event: an event's number is visible to members, so an event
  written only on failure would let them count failures. Admins find dead deliveries here.

A chain:

```json
{ "id": "…", "root_kind": "click", "root_run_id": "…", "person": { "id": "…", "name": "…" },
  "runs": 5, "writes": 5, "run_ms": 310, "max_depth": 4, "limited": "depth", "created_at": "…" }
```

`GET /api/v1/admin/script-chains/{id}` answers `{ "chain", "runs" }`. Each run is
`{ id, parent_run_id, script, entry, trigger, depth, state, duration_ms, writes }`.

`GET /api/v1/admin/scripts/graph` answers `{ "nodes", "edges" }`. It is drawn from the
approved declarations and rights, never from runs:

- Each node is `{ id, kind: "binding" | "event", label }`.
- Each edge is `{ from, to, kind }`:
  - `subscribes`: event → binding.
  - `writes`: binding → each built-in event its write rights can cause.
  - `emits`: binding → its declared events.

## Turning it on

| Setting | Default | |
|---|---|---|
| `DRIVE_SCRIPTS_HOOKS` | off | hooks run (needs `DRIVE_SCRIPTS=1`); off, approval refuses a version with hooks (`422`) |
| `DRIVE_SCRIPTS_SCHEDULES` | off | schedules run (needs `DRIVE_SCRIPTS=1`); off, approval refuses a version with schedules (`422`) |
| `DRIVE_SCRIPTS_CALLS` | off | `drive.actions.call`; off, approval refuses `actions.call` and the call fails `unavailable` |
| `DRIVE_SCRIPTS_AUTOMATION` | off | the older name for hooks and schedules together (an explicit per-part value wins) |
| `DRIVE_SCRIPTS_AUTOMATION_SLOTS` | 1 | runs automation may have at once per server; at most `DRIVE_SCRIPTS_SLOTS` − 1 |
| `DRIVE_SCRIPTS_HOOK_ATTEMPTS` | 8 | attempts before a delivery is dead |
| `DRIVE_SCRIPTS_HOOK_MAX_AGE_H` | 24 | events older than this are not delivered |
| `DRIVE_SCRIPTS_HOOK_CATCH_UP` | off | `1`: hooks switched on again deliver what happened while they were off (within the age limit) instead of starting from now |
| `DRIVE_SCRIPTS_CHAIN_MS` | 120000 | a chain's time budget |

When automation is first turned on, the follower starts at the newest event. Nothing that
happened before is delivered.

Hooks switched off and on again also start from now: events from while they were off are
not delivered, the skip is recorded as the dispatch gap (`reason: "hooks_off"`), and hook
deliveries queued before the switch-off are cancelled (`switched_off`). An admin who wants
them delivered sets `DRIVE_SCRIPTS_HOOK_CATCH_UP=1` before switching hooks on. "Off" means
every replica: a replica with hooks off notes it in `settings` (`scripts_hooks_off`), one
dispatching notes that (`scripts_hooks_on`, every 30 s), and hooks are on again when the
last note was "off" and nothing has dispatched for two minutes. A rolling deploy (some
replica still dispatching) and an outage with hooks on (no replica noted them off) are
not a switch-off: the age limit alone applies then (`TestScriptsHooksSwitchedOnAgainStartFromNow`).
