# Scripts: design and operations (internal)

This is the operator and reviewer page for workstream F, the groundwork for
scripting. The public page is the scripts guide (`guide-scripts.md`). This
one covers the sandbox, the admin API, the rulings and the known gaps, so
it is never published.

Scripts are **off** unless `DRIVE_SCRIPTS=1`. While they are off, every
route below answers `404`, `/api/v1/config` reports `"scripts": false`, and
the admin tab is hidden.

## Where scripts execute

A script never runs in the API process. Every declaration read and every
run is a new worker process: the `drive-api` binary started as a child
with `DRIVE_SCRIPTEXEC_CHILD=1` (`internal/scriptexec`). The worker reuses
the SQL worker's reviewed sandbox unchanged, exported through
`internal/sqlexec/narrow.go`.

| Layer | What it does | Test |
|---|---|---|
| Process | One worker per run; empty job directory; environment cleared; own session and process group, killed as a group on cancel; parent-death signal (Linux) | `TestRunnerCancel`, `TestRunnerWorkerEnvironment` |
| rlimits + `GOMEMLIMIT` + watchdog | Data limit `2×budget+128 MiB` (the hard cap), Go soft limit `budget/2`, RSS watchdog at the budget, `oom_score_adj` 1000 (see [Memory](#memory)) | `TestRunnerContainsHostileScripts` (memory bomb, table growth), `TestWorkerPrefersOOMKill` (Linux) |
| Landlock | Nothing reachable outside the empty job directory | `TestRunnerSandboxCheck` (**Linux only; skips on macOS**) |
| seccomp | The SQL worker's allow-list: no sockets, no exec | `TestRunnerSandboxCheck` (**Linux only**) |
| Lua environment | Only base, table, string, math and coroutine. No `load*`, `dofile`, `require`, `string.dump`, `getfenv/setfenv`, `collectgarbage`, `os`, `io`, `debug`. Host tables are read-only proxies with `__metatable = false` | `TestScriptEnvHasNoAmbientAuthority`, `TestHostTablesAreReadOnly`, `TestNoBytecode` |
| VM | The context is checked on every instruction, so infinite loops and `pcall` loops stop at the deadline. Call stack 200, value stack 1 Ki slots at start and ≤ 256 Ki, at most 256 coroutines a run (past it `quota`, even if caught), `string.rep` ≤ 1 MiB. A single library call (a pattern match, `gsub`, `unpack`) runs in Go with no instruction check and **no complexity guard**: the drive kills the worker at the deadline plus 1 s of grace, and the run is `timeout` | `TestRunnerContainsHostileScripts` (loop, pcall loop, recursion, rep, patterns, quadratic `gsub`, huge `unpack`, coroutine flood/chain) |
| Protocol | Length-prefixed JSON frames, capped per frame and in total. Call ids are sequential and methods known, with call and write quotas. Nothing may follow `done`. The first frame must be `hello` with the sandbox layers | `TestServeRefusesHostileWorkers`, `TestServeCapsLogAndTraffic` |
| Values | Lua↔JSON only: no functions, userdata (but `drive.null`, JSON null: coordinator G3), cycles or NaN; depth ≤ 32; integers within ±2^53. Error objects are read without calling `__tostring` | `TestValueRules`, `TestErrorValues`, `TestHostRefusalIsATable` |
| Declaration | What runs is what was approved (review of #139, item 1). Each run's worker reads the declaration again and calls the function it finds there, so reading must give the same result every time: while the main chunk runs, `math.random` has a fixed seed (the run's own seed takes over for the entry), `tostring` and `string.format` show tables, functions and coroutines as a counter (`table: 1`), never an address, and there is no clock. On top of that, the declaration's **shape** (the declaration table with each function named by its place in the source and the values it closes over, hashed: `scriptexec/decl_shape.go`) is stored when the version is read and sent with every run; a worker whose reading has another shape runs nothing and the run fails `declaration_changed` (the person sees the generic failure, an admin the code). This covers actions, hooks, schedules, wizard steps and `who` rules alike. A version stored before shapes existed runs nothing; uploading the same source again makes a new version to approve instead of "unchanged" | `TestScriptDeclarationIsTheSameEveryTime`, `TestScriptShapeNamesTheFunctions`, `TestRunnerRefusesAnotherShape`, `TestScriptsRunsWhatWasDeclared`, `TestScriptsRefusesARunWhoseDeclarationChanged`, `TestScriptsVersionWithoutShapeIsReadAgain` |
| Host | Per call: stop switch → approval and binding still live → right granted → scope → drive access as the script's identity | `TestScriptsContainment`, `TestScriptsAvengersTower` |

Host calls only work inside an action's `run`, not while the declaration
is being read (`TestHostCallsOnlyInEntry`). Coroutines may make host calls
(`TestHostCallsFromCoroutines`). A call is synchronous: the worker blocks
until the drive answers, so host calls can't re-enter each other.

On Linux the feature starts only after `Runner.CheckSandbox` passes: a real
worker shows every layer and fails to reach a canary file. Elsewhere it
needs `DRIVE_SCRIPTS_DEV_UNSANDBOXED=1`, which gives rlimits only and is
logged loudly. Switched on but refused, `/api/v1/config` says why in
`scripts_off` (for example `disabled: sandbox unavailable: landlock`).

CI's `sandbox` job runs the whole `internal/scriptexec` suite and
drive-api's `TestScripts*` in the API pod's security context, exactly as
the SQL ones: with `DRIVE_SCRIPTEXEC_REQUIRE_SANDBOX=1` no script test may
skip (a missing worker fails it), the job fails on any skip or on a named
test missing from the log, and under seccomp profiles that withhold
Landlock or seccomp(2), `TestScriptsStartOnlySandboxed` must see the
feature stay off naming the layer (`TestScriptsOffWithoutSandbox` does the
same with the test hook). Outside that job a script test skips only for a
`SandboxError` outside Linux.

## Limits

| Limit | Value | Setting |
|---|---|---|
| Wall time per run | 30 s | `DRIVE_SCRIPTS_TIMEOUT_MS` (1 000 to 120 000) |
| Wall time per declaration read | 10 s | fixed |
| One host call | 10 s | fixed |
| Worker memory | 32 MiB soft (watchdog), 192 MiB hard (RLIMIT_DATA, Linux) | `DRIVE_SCRIPTS_WORKER_MB` (16 to 256; hard = 2 × that + 128 MiB) |
| Runs at once per replica | 2 (R24) | `DRIVE_SCRIPTS_SLOTS` (1 to 8) |
| Wait for a free slot | 2 s, then `429` with `Retry-After: 5` (R4) | fixed |
| Runs in flight per person, per replica | 1 (`429`) | fixed |
| Run requests per person | 120 a minute, the drive's request limiter (`429`) | fixed |
| Finished runs kept | 30 days, and the newest 1 000 per binding | `DRIVE_SCRIPTS_RUN_DAYS` (1 to 3650), `DRIVE_SCRIPTS_RUNS_PER_BINDING` (10 to 1 000 000) |
| Host call units / writes per run | 500 / 100 (each call's cost is in `scriptapi`'s table) | fixed |
| Chain of runs (a run and the runs it causes) | depth 4 and 20 runs (a delivery's run is counted when it is queued, so no run's outcome decides whether a later one may start; every later run of a delivery, an automatic retry or an admin's, counts again, and a delivery that starts a chain keeps it for its retries: review of #140, `TestScriptsRetriedDeliveryCountsAgainstTheChain`; a called run is not one of them: a run makes at most 5 `drive.actions.call` calls, `scriptapi.MaxCallsPerRun`, the sixth fails `quota`); each run's time and writes are fixed by its depth alone (`scriptapi.HopTime`: the chain's 120 s halved per level; `HopWrites`: 100, 50, 25, 12, 6), never by what earlier runs spent (review B); a run started by a click is a chain's root | `DRIVE_SCRIPTS_CHAIN_MS` (1000 to 600000) for the time |
| Hooks | off | `DRIVE_SCRIPTS_HOOKS=1` (needs `DRIVE_SCRIPTS=1`): hooks run on events, the drive's and other scripts'. Off: approval refuses a version with hooks (`422`), no delivery is queued, and a hook run is refused at its start. A replica claims only the kinds of delivery it runs: with hooks off on one replica (a rolling deploy), a hook delivery waits for a replica that runs hooks instead of being cancelled (review of #140, item 3; `TestScriptsReplicaClaimsOnlyThePartsItRuns`) |
| Schedules | off | `DRIVE_SCRIPTS_SCHEDULES=1` (needs `DRIVE_SCRIPTS=1`). Off: as for hooks, for `every` |
| Direct calls | off | `DRIVE_SCRIPTS_CALLS=1`: `drive.actions.call`, one action running another's. Off: approval refuses a grant of `actions.call` (`422`), and the call fails `unavailable` in any run, the web app's and MCP's alike; scripts set each other off by events instead ([composition](#composition-by-events)) |
| Automation's shared settings | | `DRIVE_SCRIPTS_AUTOMATION=1` is the older name for hooks and schedules together (an explicit `DRIVE_SCRIPTS_HOOKS` or `DRIVE_SCRIPTS_SCHEDULES` wins); `DRIVE_SCRIPTS_CLICKS_ONLY` is refused at start (it was replaced by the three switches). `DRIVE_SCRIPTS_AUTOMATION_SLOTS` (1, at most slots − 1), `DRIVE_SCRIPTS_HOOK_ATTEMPTS` (8), `DRIVE_SCRIPTS_HOOK_MAX_AGE_H` (24), `DRIVE_SCRIPTS_HOOK_CATCH_UP` (0: hooks switched off and on again start from now; 1 delivers what happened while they were off, within the age limit). `GET /api/v1/config` reports `scripts_parts` (`{clicks, hooks, schedules, calls}`), `scripts_automation` and, when it is asked for but can't run, `scripts_automation_off`; Admin › Scripts › Automation lists the parts and which are off (`TestScriptsReleaseSwitchesE2E`, `TestScriptsReleaseSwitchQueuedDeliveryWaits`) |
| Chain fan-out and loops | at most 8 deliveries at one depth of a chain (`scriptapi.ChainMaxPerHop`; the rest `chain_limit`); a hook already on its own path is not run (`loop_detected`), unless it says `reentrant = true`, then up to `max_repeats` times (1 by default, 3 at most) | fixed ([the event call tree](#the-event-call-tree-lineage)) |
| Log | 200 lines, 64 KiB, 1 000 characters per message | fixed |
| Frame / total traffic | 1 MiB / 8 MiB | fixed |
| Result | 64 KiB | fixed |
| Answer of one host call | 512 KiB | fixed |
| Source / declaration | 256 KiB / 64 KiB | fixed |
| Bundle | 8 MiB packed, 32 MiB unpacked, 4 MiB per file, 1 000 entries, 50 scripts | fixed |
| Action input | 64 KiB | fixed |

## Memory

`DRIVE_SCRIPTS_WORKER_MB` (32 MiB) is a **soft target**: the watchdog
polls the worker's resident memory every 5 ms and stops it past the
budget (`memory`), and Go's own limit is half of it. The **hard cap** is
RLIMIT_DATA, `2 × budget + 128 MiB` = 192 MiB, on Linux only; macOS has
none (development only). It caps writable address space, most of which
the Go runtime maps without touching, and sits far enough above the budget
that the watchdog acts first. Between two polls a worker can briefly hold
more than its budget resident, never more than its hard cap. Each worker
sets its `oom_score_adj` to 1000 (the SQL workers too), so if workers ever
fill the pod, the kernel kills a worker, which ends as `crashed`, never
the drive (`TestWorkerPrefersOOMKill` reads both from `/proc`).

Live script workers per replica are bounded by two pools (review 2,
coordinator: the earlier single-pool formula was wrong once automation
got its own pool):

- **Run slots** `S` = `DRIVE_SCRIPTS_SLOTS` (default 2): a click, a
  preview and a declaration each hold one while their worker lives, and a
  nested `drive.actions.call` in a person's chain takes another run slot
  for the called action's worker while the caller's waits (`takeCallSlot`,
  `TestCalledActionTakesASlot`, `TestScriptsCallTakesASlot`). A called
  action that finds no slot fails `unavailable` in its caller, in the
  words of a click that finds none.
- **Automation slots** `A` = `DRIVE_SCRIPTS_AUTOMATION_SLOTS` (default 1,
  at most `S − 1`): a delivery or a schedule tick holds one
  (`takeAutomationSlot`), never a run slot (review B), and a nested call
  in a run with no person takes another automation slot, not a run slot
  (`TestCalledActionTakesASlot`). So a hook or schedule that calls an
  action needs `A ≥ 2`, hence `S ≥ 3`; with the defaults its call is
  refused.

So at most `S + A` script workers live at once (`2S − 1` at the largest
`A`), each with a hard cap of `2 × W + 128` MiB (`W` =
`DRIVE_SCRIPTS_WORKER_MB`, 32: 192 MiB), beside the SQL workers
(`DRIVE_DATABASES_COPIES` + `DRIVE_DATABASES_READS` = 2 + 3), each with
the same shape of hard cap: `2 × D + 128` MiB (`D` =
`DRIVE_DATABASES_WORKER_MB`, 64: 256 MiB, `sqlexec.DataLimit`). An
earlier version of this table counted the SQL workers at their 64 MiB
budget, not at their cap (external review 2026-11, finding K). The hard
worst case per API replica, every worker at its cap at once:

    (S + A) × (2 × W + 128) + (COPIES + READS) × (2 × D + 128)   MiB

plus the API's own memory (128 MiB, its soft target, not capped). The
typical figure beside it is every worker at its budget (the watchdog's
line, resident): `(S + A) × W + (COPIES + READS) × D + 128`.
`TestXReviewMemoryTableIsTheCodes` computes both from the code's caps
and checks the rows below.

| Script workers (`S + A`) | Script hard | SQL hard (5 × 256) | Workers hard | **Hard worst case** + API | Typical (budgets) + API |
|---|---|---|---|---|---|
| 2 | 384 | 1 280 | 1 664 | **1 792 MiB** | 512 MiB |
| 3 | 576 | 1 280 | 1 856 | **1 984 MiB** | 544 MiB |
| 5 | 960 | 1 280 | 2 240 | **2 368 MiB** | 608 MiB |

The rows are: scripts on, automation off (`S`=2); the defaults with
automation on (`S`=2, `A`=1); and hooks that may call actions (`S`=3,
`A`=2, the minimum for that).

The pod has 512 MiB today (`deploy/prod/api.yaml`): the typical figure
with scripts on fits, just, and the hard worst case does not fit in any
configuration, even with scripts off (the five SQL workers alone may
reach 1 280 MiB). The hard case needs every worker of the replica at its
cap at the same moment; the kernel's OOM killer, with the workers'
`oom_score_adj` at 1000, takes a worker, not the API, if it ever comes.
Cheaper ways than sizing every API pod for the hard case: keep `A` = 1
(hooks and schedules can't call actions); run automation on a separate
deployment (API replicas with hooks and schedules off, one
automation replica sized for its own `S + A`); or build a shared budget
across script and SQL workers (not built: it changes the databases
feature). Lowering `W` helps little: the cap's 128 MiB is fixed (at the
minimum `W` = 16, 160 MiB a worker).

It does not fit at the hard caps. Lowering the script cap was tried, to
`budget + 64 MiB` = 96 MiB (2 × 96 + 320 = 512, still nothing left for the
API): on Linux CI the workers then hit the limit inside Go's garbage
collector and died of segmentation faults (`crashed`) instead of the
watchdog stopping them (`memory`), so the cap is back at 192 MiB. Sharing
one memory budget between script and SQL workers is not built (it would
change the databases feature). What holds today: resident memory stays at
the soft targets (384 MiB with automation off, 416 at the defaults) except within one 5 ms poll, and if workers
ever fill the pod the OOM killer takes a worker, not the drive. Scripts are
not switched on in production (`DRIVE_SCRIPTS` is unset in
`deploy/prod/api.yaml`). Before `DRIVE_SCRIPTS` is switched on, raise the pod
to the hard total plus the API's own memory from the table above: 832 MiB
with automation off; before `DRIVE_SCRIPTS_HOOKS` or `DRIVE_SCRIPTS_SCHEDULES` (or the older `DRIVE_SCRIPTS_AUTOMATION`) is switched on,
1 024 MiB at the defaults, or 1 408 MiB if hooks are to call actions (or
use one of the cheaper ways above).

## Data (migration 0100)

- `script_bundles`: an uploaded bundle, stored by sha256 (bytea).
- `scripts`: one row per (repository, path), with its service-account
  identity.
- `script_versions`: one row per (script, bundle).
- `script_grants`: the rights approved for a version.
- `script_bindings`: a script attached to a folder, with the grant that
  binding gives its identity.
- `script_runs`: overview §4.8.
- The stop switch is the `scripts_stopped` row in `settings`.

Migration 0101 (scripting v2, `docs/scripts-v2-spec.md` §5) adds
`script_grants.only_values` (a right's only-list), `script_bindings.bound_with_override`
and `paused_reason_code`, `script_chains` (one row per chain of runs, with
its counters and the limit it met), and `script_runs.chain_id`,
`parent_run_id`, `cause_event_id`, `delivery_id` and `plan`; `call` joins
the run triggers.

## Admin API

Admins only, and in the app only: tokens are refused (403), the stop
switch included, whatever else the token may do (review of #139, item 2).
With a token an admin is a person (`scriptAdminPower`): their own runs read
as their starter sees them (and, through a token rooted at a folder, only
runs in it), nobody else's; an action whose `who` admits admins is not
theirs to see or run, over HTTP or MCP. `TestScriptsAdminEntryPointsRefuseTokens`
crosses every admin route, the run record and the people's routes with a
session admin (the control) and a read, a write and a folder-rooted token.

- `GET /api/v1/admin/scripts`: every script with versions, approval and bindings.
- `POST /api/v1/admin/scripts/bundles?source=<repo>`: body is the `.tar.gz`. Returns `201`, or `200` with `existed` when the same bytes were already uploaded. A script whose newest version already has the same source gets no new version and is not asked to be reviewed again: its id is in `unchanged` and its existing version in `versions`.
- `GET /api/v1/admin/scripts/{id}`: one script.
- `GET /api/v1/admin/scripts/{id}/runs`: its latest 50 runs.
- `POST /api/v1/admin/scripts/{id}/revoke`: `{reason}`. The approved version becomes `revoked`, the identity loses every grant, and runs in flight stop.
- `POST /api/v1/admin/scripts/{id}/bindings`: `{folder_id, use_override?}`. Needs an approved version, and the binder check (below): `403` with `problems: [{right, scope, reason}]` when it fails.
- `GET /api/v1/admin/script-bindings`: `?script=&folder=&state=`; paused ones first: `{bindings: [{id, script: {id, title, source, path}, folder: {id, name, uri}, state, state_reason, bound_with_override, created_by, created_at, actions, hooks, schedules}]}`.
- `POST /api/v1/admin/script-bindings/{id}/pause`: `{reason}`. Its actions disappear; `script.binding_paused` on the folder.
- `POST /api/v1/admin/script-bindings/{id}/resume`: `{use_override?}`. The admin resuming must pass the binder check for the approved rights; `script.binding_resumed` on the folder. On a binding that is on, it confirms it again: the check as this admin, now, who becomes the binding's `confirmed_by` (external review 2026-11, finding B: below).
- `DELETE /api/v1/admin/script-bindings/{id}`: removes the binding and its grant. Past runs stay.
- `GET /api/v1/admin/script-bindings/{id}/store`: what the binding's runs remember (`drive.store`): `{keys: [{key, size, updated_at, updated_by_run, value}], total, limit}` (F1, [The store](#the-store)).
- `DELETE /api/v1/admin/script-bindings/{id}/store/{key}`: forgets one key; `204`, `404` when it isn't there. No event.
- `GET /api/v1/admin/script-versions/{id}`: the review: source, declaration, rights in words, risk, change against the approved version, `code_unchanged`. Since the external review (2026-11, finding D) the change in rights is of **what is granted**, not what is declared: what the approved version was granted against what approving this one grants. `proposed` is that default grant: the declared rights less what the previous approver withheld of the previous declaration (a mode left out of `links.create`, a right left out whole), carried forward; `withheld` lists what is left out for that reason. `?rights=<JSON list, as an approval sends it>` reviews that selection instead, so restoring a withheld value shows as a widening before it is committed. `baseline` names the approval the review compares against; `pending_deliveries` counts hook deliveries still queued under another version (finding G); `change.changed_hooks` lists hooks whose filter or `reentrant` changed.
- `POST /api/v1/admin/script-versions/{id}/approve`: `{version_sha256, baseline, rights?, note?}`. `version_sha256` must match (TOCTOU guard). `baseline` must be the review's: when another approval of the script came in since (or none is sent while a version is approved), `409 version_conflict` with a fresh `review`, to read again. `rights` is a subset of the declared rights, and `proposed` when omitted (all of them for a first version); each is `[right, scope]` or `[right, scope, [only…]]`, and an only-list may narrow the declared one, never widen it (a right sent without one is granted as declared). The answer lists `paused_bindings`: bindings where the approver fails the binder check for the rights that grew (`needs_rebind`). A version with hooks while hooks are off, schedules while schedules are off, or a grant of `actions.call` while direct calls are off, is `422` naming the switch (`scripts_parts.go`). The review carries `cycle_warnings`: loops approving it makes possible with the approved scripts ([static graph](#the-static-can-trigger-graph)); and each action's `groups`, as pinned at approval ([groups](#who-a-rule-admits)).

**The binder check** (spec S-05, S-06). This is the coordinator's reading
of the owner's remark that whoever grants a script a power must hold it
themselves; the owner has not confirmed the reading. Binding a script needs
the binder to be able to do, on the bound folder, what each approved right
lets the script do there (`scriptdecl.BinderNeeds`): read for reading
rights, add items for `drive.create`, change items for `drive.rename`,
`db.run`, `events.emit`, delete for `drive.trash`, share and the link
capabilities for `links.create`, tag rules for `tags.write`. A right the
admin holds only through their admin override (inside a restricted folder
without a grant) counts only with `use_override: true`; the binding then
records `bound_with_override` and `script.binding_created` is an
`admin_override` event. Approving a new version pauses, with
`needs_rebind: <rights>`, each binding where the approver fails the check
for the added or widened rights; an admin who passes it resumes it.
For `db.run` the check is per operation (external review 2026-11, finding
B; `scripts_binder_db.go`): the binder must be able to run each operation
the right names on each database below the folder its scope matches now,
as the drive judges their own request (role, principals), a power held
only through the override counting only with `use_override`. A run with no
person runs those operations as the identity, without the operation's own
check, so the binder stands in for it at run time too: the operation must
be one the admin who last confirmed the binding (`confirmed_by`, the
binder or the last admin to resume it) may run on that database now, with
the override only if the binding records it. An operation made stricter
after binding (or a database it now matches that they can't) pauses the
binding (`needs_rebind: db.run …`) when its next run starts (the binder
check every run makes, `binderStillHolds`, now as the admin who confirmed
it), and a call made while it changed mid-run is refused (`forbidden`),
until an admin who can confirms the binding again (resume). Binding is for admins only, and an admin may run
every operation by hand (through the override inside a restricted
folder), so this is no elevation past the admin; what it closes is a
binding made without asking for the override running what only the
override allows. `TestScriptsXReviewBBinderMustHoldEachOperation`.
- `POST /api/v1/admin/script-versions/{id}/reject`: `{note}`.
- `GET /api/v1/admin/scripts/state`, `PUT /api/v1/admin/scripts/state`: the stop switch, `{stopped, reason}`.

The people's endpoints (`GET /api/v1/nodes/{id}/actions`,
`POST /api/v1/nodes/{id}/actions/{binding}/{action}/runs` and
`GET /api/v1/script-runs/{id}`) are in the guide.

## Events

| Event | When |
|---|---|
| `script.source_added` | A new bundle was uploaded. |
| `script.version_fetched` | A version was read from it (`valid` says whether it parsed). |
| `script.approved` | Data: `{version, commit, grants, added_rights, removed_rights}`. |
| `script.rejected` | A version was rejected. |
| `script.revoked` | Data: `{reason}`. |
| `script.binding_created`, `script.binding_deleted` | A binding was added or removed. |
| `scripts.stopped`, `scripts.resumed` | The stop switch changed. Data: `{reason}`. |
| `script.run_started` | Routine. On the folder clicked, written with the run row when the run starts. Data: `{run, script_id, version, action, binding_id}`, the same for every run. |
| `service.created` | Data includes `script_id`: a script's identity was made. |

Changes a script makes (`folder.created`) carry the script's identity as
the actor, on channel `script`.

The run event (fourth review M). Round three's `run_done`/`run_failed`
carried the outcome, and a script holding only `drive.read` could turn
"does the clicker see X" into an outcome (`quota` vs `failed`) that every
reader of the folder read. Now a run leaves exactly one event,
`script.run_started` (`runStarted`), the same for every run, written in
the transaction that inserts the run row: not at the end, because the
run's id is a UUIDv7 (its start time) and an end-time event would give
away the duration. What it says, and all it says: an action was run on
this folder by this person (the actor; `client` as for any event). The
approval screen says so for every script (`scriptdecl.RunsSeen`). It is
on the folder clicked, not the bound folder, so a reader of the bound
folder who can't open a subfolder never sees a run there (`folderEvents`
checks each event's node). Receivers: node activity for readers of the
clicked folder, members and guests alike, with `include_routine` only;
webhooks never (routine: for `script.*` the dispatcher honours the
event's flag, `skipsWebhooks`); the SSE stream never (it drops routine
events); the admin audit log. A share link's visitor reaches no activity
route. How the run ended is on the run record only (the starter's view
and admins'). `TestRunStartedCarriesNoOutcome` (exact key set),
`TestScriptsRunEventIsOutcomeFree` (three runs ending three ways read the
same to a guest; nothing reaches a `*` webhook, which does get
`folder.created`), `TestScriptsRunEventStaysOnTheClickedFolder`,
`TestScriptsRunEventsSayNoMore`.

Webhooks and the routine flag. For `script.*` events the flag decides.
The older types are still filtered by `isRoutineType`'s fixed list, and
these disagree with their flag, left for a separate decision:
`link.opened` (always routine) and `link.used` for a view (routine) are
delivered; `file.previewed` under an override (not routine) is not
delivered; `file.indexed` is listed but no longer emitted.
(`access.checked` is routine and has no node, so is never delivered
either way.)

Script writes' events (`folder.created` and the like) carry
`client.cause` `{kind, run_id, binding_id, version_id, on_behalf_of,
depth}`: ids only. They exist only where the script made something, in a
folder the clicker can see; readers of that folder see the new item
anyway. What a script with a write right writes there can carry what it
read in that run: that is the trust the approval sentences name. The other `script.*` events
(`source_added`, `version_fetched`, `approved`, `rejected`, `revoked`)
have no node: admin audit log only. `binding_created`/`binding_deleted`
are on the bound folder with `{script_id, binding_id}`.

## Security: what other people observe of a run

The rule, for a click run without a beyond-caller right (fifth review).
The rulings below follow it, and `TestScriptsNonInterference` checks it.

- **R1. Reads have no effect anyone else can observe.** A read host call
  (`node`, `children`, `find`, `caller_can`, `db.describe`, and any later
  one) emits no event, updates no row another person can read (no "last
  read", no access time, no audit event on the item, no counter) and
  changes nothing in any listing. Its only record is on the run itself
  (`calls`). Enforced where reads record: `emitNow`, the path of every
  read event, records nothing for an actor with a script cause
  (`Actor.scriptRun`), and `dbNoteRead` skips the per-database read
  counters. A run's writes are emitted in their own transaction (`emit`).
- **R2. A run record is readable by exactly two audiences: the person
  who ran it, and admins.** Nobody else (managers of the bound or the
  clicked folder, the script's owner) can read any field of it, state,
  code, times and counts included: to them its id is like a missing one
  (`GetScriptRun`). The outcome-free `script.run_started` is all they see
  of it.
- **R3. What other people can observe about a run is a function of who
  clicked, which action, where, and when it started, and of the writes
  the script was approved to make.** Nothing else. Writes are covered by
  the approval sentences for write rights. Stated residuals, each "who"
  or "when": the event's id and time and the run's id (a UUIDv7, its
  start time); people's `last_seen_at`, which moves with their requests,
  the click included; and when each later event of the run's chain is
  written (a called action's `script.run_started`, a write's event): its
  time, and with it its place among other people's activity in the log,
  follows how long the chain took to get there. That can depend on what
  the clicker sees, which an untainted run's approved effects may carry
  anyway (a call or write made only where the clicker sees something is
  approved, and the harness's controls show it); a tainted run's
  effects carry what `ReadBeyondWriteTrust` trusts its author with. (The
  calls harness once failed on exactly this: the viewer's own run's
  event landed before or after a called action's by scheduling alone;
  its own attempt there is now a preview, which holds a slot and writes
  no event.)
- **R4. Refusals and limits a third party can hit don't depend on
  someone else's run beyond coarse capacity.** The one-run-per-person
  lock is private: only its holder is refused by it. The run slots (2 per
  replica) are shared: a click waits up to 2 s for one
  (`Scripts.takeSlot`) and then gets one fixed answer (`429`,
  `Retry-After: 5`, the same words). One run that stays busy only when
  its clicker can see something can't refuse anyone by itself (it holds
  one slot of two), and a short burst is absorbed by the wait. **Not so
  for a run that calls** (open, a product decision): a nested
  `drive.actions.call` takes a run slot of its own (`takeCallSlot`), so one
  click and its callee hold both slots of a replica while the callee
  runs, and a callee that stays busy only where its clicker sees
  something can have other people's clicks refused (`429`) for that
  long. A fix would be that a nested call never takes the last free slot
  (it needs at least 3 slots per replica to leave room for calls).
  Residual,
  accepted: a script approved for people with different access shares
  capacity with everyone, so heavy use (every slot busy for a whole wait,
  which takes several people's runs at once) is visible as slowness and
  then that refusal, and so is how long one's own run took beside
  someone else's. Accepted because it is at most a bit per wait, needs
  several clickers to fill the drive, is the same signal any heavy use
  gives, and every run that causes it is on record, with its clicker,
  for admins.
  For hooks and schedules (review B): they run on automation's own pool,
  so whoever sets hooks off (an upload, a share-link visitor) delays only
  other hooks, never a click. Residual, accepted: hooks share that pool
  with each other, so one binding's busy hooks show as other hooks
  starting later (never refused: a delivery waits, queued, and the
  backlog cap is checked before anything else, per binding).

The approval sentences follow from these: `RunsSeen` is R3's "who,
which action, where, when" (true of every script, R1 and R2 leaving
nothing else); `WriteGuarantee`, `WriteBeyondTrust` and
`ReadBeyondWriteTrust` name R3's approved writes; `ReadBeyondTrust`
says its results are shown to admins only and the person running it is
told only whether it finished (R2 and the withheld run).

How it is checked (`scripts_noninterference_test.go`). One person runs
each action of a probing script in two worlds that differ only in
whether they can read `Team`, a restricted folder inside the bound
folder (their grant is toggled in the database, so nothing else
changes). Each action is read-only (`drive.read`, `db.read`) and turns
"can the clicker see Team" into something else: success or failure
(found by `find`, `children`, `node`, `caller_can`), each failure code
(`quota` from the host-call cap, `timeout`, `memory`, `script_failed`),
different error values, a long or short run, 50 more reads, a database
read, `run.reveal`, a big or small result, log lines, coroutines. It
runs the set twice, read-only and with a write right it doesn't use.
After each run it takes everything the observers can read: a guest who
can read only `Open` inside the bound folder, a viewer and a manager of
the bound folder (who can't read `Team`), the manager's token limited to
the bound folder, and a share link on `Open`; a `*` webhook on the bound
folder (the bodies delivered); the live stream of each signed-in
observer; and the viewer's own click of another action while the
clicker's run is going. The reads are every GET route of the router
(`niRoutes`) for every fixture item, with and without
`include_routine`. Between worlds the drive is reset to a mark (events,
deliveries, runs and made folders after it); the snapshots must be
equal once ids and times made after the reference snapshot, URL
signatures, `last_seen_at`, and the viewer's own run's duration (the
residuals above) are normalised. Checks that keep it honest: before any
run the two worlds read the same; the probe does branch (`outcome`
succeeds only for the clicker who sees Team); a reset restores the
reference exactly; a control that writes only when the clicker sees
Team (with `drive.write_beyond_caller`) must be told apart (26 channels
are); no read-only run writes any event but `script.run_started`.
`TestScriptsNonInterferenceCoversEveryRoute` fails on a GET or
any-method route that is neither read by the snapshot nor explained
(routes under `/api/v1/admin/` are shown to refuse a member instead),
and on an event type in core's sources that is not placed.

On the code before this round it found: a `file.previewed` on the
database (seen by every observer in the database's, `Open`'s and the
bound folder's activity with `include_routine`) after a `db.describe`
(R1), and every field of the run record (state, code, duration) read by
the manager and the manager's token by run id (R2), for every probe and
both rights sets. Nothing else differed.

## What a pilot includes

The owner's decision (2026-11), verbatim: "Well i want clicks but events
too so yeah maybe we want actions calling actions but only through events
and not direct calls ? Maybe keep a tally of the event call tree ? When a
action triggers an event, a bundle of what triggers that action can and
should also be in the event, to detect potential recursion or loops and
limit them ? Yeah 2 is enough ? 3 makes sense ?"

A pilot is `DRIVE_SCRIPTS=1` and `DRIVE_SCRIPTS_HOOKS=1`, nothing else:

| Part | In the pilot | What it admits |
|---|---|---|
| Clicks | yes (the base) | a person runs an approved action from a folder, with its preview and confirm |
| Hooks | yes | a bound script's hook runs on an event in its folder: the drive's own, or one another script's run emitted |
| Schedules | no (`DRIVE_SCRIPTS_SCHEDULES` unset) | approval refuses a version with `every` (`422`) |
| Direct calls | no (`DRIVE_SCRIPTS_CALLS` unset) | approval refuses a grant of `actions.call` (`422`); `drive.actions.call` fails `unavailable` |

So actions call actions only through events: a click's action emits an
event, and another script's hook takes it. Size the pods for hooks
(1 024 MiB at the defaults, [Memory](#memory)) before switching hooks on.

## Composition by events

A click's action that should set off another script emits one of its own
declared events (`events.emit`); a hook on that event type, in another
script bound where the event is, runs on it. No direct call, no shared
worker, no shared slot: the hook is queued as a delivery and runs later, in
an automation slot.

The caller rule is unchanged. The hook runs as its own script's identity,
with no person: it reads and writes with its own grants, never the
clicker's, and its run record has no caller. For the rules above:

- **R1**: unchanged; a read in either run emits nothing.
- **R2**: the hook's run is readable by admins only (no person ran it).
  The clicker's own run record says nothing of what it set off: not the
  hook's run, not its lineage.
- **R3**: what an observer learns is what the event says, and the event
  is a write the emitter was approved to make (`events.emit`, with its
  `only` list). An emitter that emits only where its clicker sees
  something makes that observable, as any approved write does: the
  two-worlds harness's control shows it, and the review states the right.
  The hook acts on what it reads, never on what the clicker could see
  (`TestScriptsNonInterferenceClickEventHook`).
- **R4**: with direct calls off, a click holds one run slot and its hook
  an automation slot, never a click slot, so the open R4 case of a run
  that calls (two slots held by one click) does not arise.

**What an event's data may carry** (review of #140): numbers, true or
false, an item's id on its own in its canonical form, and text with
nothing id-shaped in it; lists of those. A receiver that can't read an
item gets `null` for its id. Text carrying an id in any form `uuid.Parse`
reads (inside a sentence, in braces, upper case, without hyphens) is
refused when emitted (`invalid`: "an item's id goes on its own, as its
id, never inside text") and blanked when delivered (data stored before the
rule), so an id reaches a receiver only where the drive checks it. Before,
only a string that was exactly a uuid was checked
(`TestScriptPayloadCarriesIDsOnlyAsIDs`).

## The event call tree (lineage)

Every run carries its **lineage**: the hops that led to it, the root
first (a person's click, a schedule's tick, or an event no script caused)
and the run itself last. Each hop is `{hop, kind, binding_id, entry,
event_type, run_id}` (`scripts_lineage.go`). An event a run causes keeps
that run's lineage beside it (`script_event_lineage`, written in the
event's own transaction; migration 0108), never in the event's data or
client record. A delivery of the event carries it as its **ancestry**,
fixed when queued, so a retry (at least once) carries the same ancestry
and is never a repeat of itself; the delivery's run appends its own hop.

- **Loops** are found exactly. The key is (binding, hook): a delivery
  whose binding and hook are already in its ancestry is skipped,
  `loop_detected`, and the chain is marked `limited = 'loop'`. A hook is
  named by the one event type it takes, so adding the event type to the
  key would change nothing; it is the same code with the same identity
  coming back that makes a loop, whatever path brought it back
  (A → B → A is stopped at A's second delivery). A hook that means to come
  back says `reentrant = true`, and may come back `max_repeats` times (1
  by default, 3 at most; a declaration over 3 is refused). Checked when
  the delivery is queued and again when it runs (a version that took
  `reentrant` away since). Past the chain's depth limit the depth says why
  (`chain_limit`, the chain `limited = 'depth'`), not the loop rule.
- **Fan-out**: one chain queues at most 8 deliveries at one depth
  (`ChainMaxPerHop`); the rest are skipped, `chain_limit`, and the chain is
  marked `limited = 'fanout'`. With the chain's depth (4), runs (20),
  writes and time, every chain is bounded.
- **Bounded size**: a lineage is at most `LineageMaxHops` (8) hops; the
  chain's depth stops it well before.
- **What a script sees**: `ctx.chain = {depth, root, hop}` (how deep, how
  the chain began: `click`, `event` or `schedule`, and its place on its
  path). Never its ancestors' identities.
- **Who reads it**: the executor, and admins: Admin › Scripts › Chains
  draws the tree from each run's lineage and lists the deliveries that did
  not run with their reason; an admin's view of a run
  (`GET /api/v1/script-runs/{id}`) carries `lineage`. Nobody else: not the
  person who clicked (their view of their own run has no lineage and
  nothing of what it set off), not folder members (event data, the
  activity feed, the live stream, `/changes`, webhooks), not MCP. A
  refused loop looks like this to an admin: the chain marked "came back to
  a hook already on its path", and a skipped delivery `loop_detected`
  with the path that led to it; to the clicker: their own run, finished,
  and nothing else. No event is written for a loop or a fan-out cut (as
  for a dead delivery), so nobody else learns of it either.
- Kept as long as runs are kept; an event's lineage is reaped after twice
  the delivery window (`DRIVE_SCRIPTS_HOOK_MAX_AGE_H`), as no delivery of
  it can be queued after that.
- Tests: `TestScriptsLineageClickEventHook` (lineage, `ctx.chain`, the
  admin views, nothing in the event's client record, a redelivery's same
  ancestry), `TestScriptsLineageLoopDetected` (A → B → A, and reentrant
  with `max_repeats`), `TestScriptsLineageFanoutCap`,
  `TestScriptsNonInterferenceClickEventHook` (two worlds, and a scan of
  every observer's read for the lineage).

## The static "can trigger" graph

The graph (`GET /api/v1/admin/scripts/graph`) is drawn from rights and
declarations: a binding can cause the events its write rights make, and
its own declared events within its `events.emit` only-list; a hook
subscribes to its event type. When approving a version, or binding a
script, would close a loop in it, the review (`cycle_warnings` on the
version) and the binding's answer (`cycle_warnings`, only in the answer to
binding it) say so, with the path, binding by binding, and whether every
hook on it is reentrant. A version's review counts every approved binding
as reachable (where it will be bound is not known yet); a binding counts
only bindings whose folders are one inside the other. A warning, never a
refusal: the graph says what rights allow, not what runs do (a hook on
`folder.created` that makes folders elsewhere looks like a loop), and at
run time every loop is stopped as above (`TestScriptsLineageStaticGraphWarns`,
`scripts_cycles.go`).

## Who a rule admits

`min_role` and `can` are judged, by default, on both the folder where the
action is used and the folder the script is bound to. A rule that says
`at = "folder"` judges them on the folder where it is used only: a
project's manager who holds nothing on Projects may run a Projects-bound
action on their project. The action is still offered only inside the
folder it is bound to (and where its `where` allows), so nobody is
admitted outside the binding's folder; and the setting adds no admins (a
rule of groups or people only still admits none unless named). The
approval screen's sentence for each reading comes from one table
(`scriptdecl.RuleReadings`), which the gate reads too.

Group names in rules are **pinned at approval**: approving a version
resolves each name to a group id and keeps it (`script_versions.group_refs`,
migration 0109). The gate compares the person's group ids with those, so
renaming the group, or making a new group with the name, after approval
changes nobody's access; a name no group had at approval admits nobody.
The review shows each name with the group it means, and whether it is
pinned. Versions approved before this keep resolving names at each click
until they are approved again (`TestScriptsWhoAtFolder`).

## Preview and confirm

A preview is a rehearsal, not a promise. The confirm screen and the
wizard's last step say so: confirming runs the action again, for real; the
drive checks everything again then (the gate, the rights, every input,
the folder as it is now), so the result can differ from the preview if
anything changed meanwhile. That real run is what counts. Nothing carries
from the preview to the run.

## Rulings

Each ruling: what was decided, why, and what it costs if wrong.

- **Execution happens in a sandboxed worker, not in-process.** 04 §4.19
  rejected in-process Lua. If this is wrong, it costs one process start
  per run, about 10 ms.
- **The worker reuses the SQL sandbox through an additive export.** This
  is the smallest step of §7 item 13; PR A/B (the `internal/sandbox`
  profiles) can move it later. If wrong, a later refactor touches two
  packages.
- **Bundles live in F's own `script_bundles` table (bytea).** G's release
  table isn't on main. They can be linked later by sha256. If wrong, that
  is a migration that moves the bytes.
- **A version is a (script, bundle) pair, even when the file is
  unchanged.** A changed bundle is a new unapproved version, as the brief
  asks, and the review shows `code_unchanged`. If wrong, admins re-approve
  more often than they need to.
- **Approval grants an exact subset of the declared (right, scope)
  pairs.** Narrowing a scope is for later. `node:` scopes parse, but
  approval refuses them, because the identity only has grants on bindings.
  If wrong, a script that needs a fixed item waits for that work.
- **The identity's grant is `editor` on each bound folder when a write
  right is approved, else `viewer`.** It is recomputed on approve and
  revoke. Scope globs then narrow it per host call. If wrong, a restricted
  subfolder under the binding stays out of reach (it fails closed). Its
  access is its bindings' and nothing else (review L6): it is not offered
  in the sharing search, and a grant to it, the removal of its binding
  grant, adding it to a group, and editing its capabilities or guard
  exemption are all refused (403, `TestScriptsIdentityIsNotAPrincipal`).
  How it appears (second review): in "who has access" its grant carries
  `principal.script` = `{id, name: "source/path"}` and, for managers of
  the item, `rights` (the approved rights as sentences); the share
  dialog shows it as a script, with no role change or removal. In
  activity it is actor kind `service` named "Script source/path", with
  channel `script` and `client.cause.on_behalf_of`. It is never offered
  in the people picker; the drive has no mentions.
  `TestScriptsIdentityAppearsAsTheScript`.
- **A run's writes are on its record as they happen (review M3).** The
  run row (with `caller_id`) is inserted before the worker starts, so
  before any host call. Each writing call (`drive.ensure_folder`,
  `drive.ensure_path`, `db.run`) is recorded in `script_runs.writes`
  (seq, method, target, outcome, the node it made or found, `created`:
  every folder the call made, even if it then failed part way, time) twice,
  each in its own statement: before the write as `outcome: "started"`
  (intent), then, as it returns, with its outcome in that entry's place
  (second review L-b). A `started` entry left behind is a write whose
  outcome is unknown (the server stopped mid-write). Fail closed: if
  either record fails, the call fails `stopped` (the runner ends the run
  on any `stopped`, so a `pcall` can't carry on) and the run's context is
  cancelled; a write whose intent wasn't recorded is not made
  (`TestScriptsWriteNotRecordedIsNotMade`). Each event a script's write
  makes carries its cause in `client.cause` (overview §4.11, second
  review L-e): `{kind: "script", run_id, step: null, binding_id,
  version_id, release_id: null, on_behalf_of: <the clicker's id>,
  depth: 0}`, ids only, never input values. `Actor.Cause` is set on the
  script identity's actor; `emit` copies it. Audience: the event's
  `client` is returned with node activity, so readers of the item see
  whom it was done for, as they would see that person as the actor of
  their own change. Webhook payloads carry no `client` at all (id, type,
  at, actor, data, node), so subscribers learn the script, not the
  person (`TestScriptsWritesCarryTheirCause`). `emit` does not yet return
  the event id (A1's other half). The events the write makes name the script's
  identity; the run record ties them to the run and to the person. Every
  call in `calls` also carries its target (its first text argument, 200
  bytes). Admins only, like `calls`. `TestScriptsWritesRecordedAsTheyHappen`
  reads the row while the run is still going.
- **Load (review M1, second review L-d).** One person has at most one
  click run in flight across all replicas (a second click is `429`): the
  run row is inserted under `pg_advisory_xact_lock` keyed by the person,
  only if no click run of theirs is `running` within its lease. The lease
  (timeout + 30 s) is the TTL: if a pod dies mid-run, its run stops
  counting when the lease runs out, and the reaper marks it `lost`. (It
  replaces round one's per-process map.) The run route also takes from the request limiter per person first; that
  limiter is per process, so its real bound is its rate times the replica
  count (2 in production). Slots (2 runs at once) are per replica too: 4
  in production. If the request goes away (the page
  closed, the client timed out), the run stops (`stopped`): at once, or,
  when a writing call is under way, as soon as that call returns, so a
  write is never cut in half; a writing call runs to its end even if the
  run is being stopped (its own 10 s limit still applies). A writing call
  that starts after the request went away is refused. The record is
  finished either way. The nightly chores delete finished runs after
  `DRIVE_SCRIPTS_RUN_DAYS` and past the newest
  `DRIVE_SCRIPTS_RUNS_PER_BINDING` of a binding (`ReapScriptRuns`); runs
  in flight and the run events stay. `TestScriptsRunLoadBounds`. Not
  tested: a request going away during a write (the write-then-stop order
  is by construction, `scriptHost.requestGone`/`endWrite`), and the
  limiter itself (tests run with a high limit).
- **Click runs are synchronous within the request, on 2 slots per
  replica.** A click waits up to 2 s for a slot (R4); there is no longer
  queue or lease executor yet. A `running` row past its lease reads as
  failed (`lost`). If wrong, long runs tie up a request for up to 30 s.
- **The gate uses OR semantics.** The default is `run = {admins = true}`,
  and a missing `see` rule equals `run`. A script that writes a `run` rule
  does not admit admins implicitly; the brief's "admins by default" applies
  only when no rule is given. If wrong, admins use the admin screen's run
  button only where the rule names them. (Product decision flagged, not
  changed: admins act as managers, so `min_role`/`can` rules admit them;
  a rule of `groups`/`principals` only does not. The review page says, per
  action, "Admins cannot run this unless they are named"; admin stop,
  revoke and run inspection never depend on the rule:
  `TestScriptsCallerLearnsNoHiddenNames`.)
- **The gate is checked on the folder clicked and on the bound folder**
  (both must admit), and the caller must be able to read the folder they
  clicked. A role on a subfolder is not a role on the binding. The same
  alternative must admit on both (`Rule.AdmitsBoth`, fourth review L): a
  `min_role` or `can` on both folders, or a folder-independent one
  (admins, a group, a named person) once. Round three checked each folder
  with the whole rule, so a role on one folder and `can` on the other
  passed, which the sentence ("both on the folder where they use it and
  on the folder it is attached to") does not say. With roles alone the
  two can't differ (`can` follows the role); a seal can (an editor of a
  sealed folder has no upload). `TestAdmitsBoth`,
  `TestScriptsGateSamePartOnBothFolders`.
- **The guarantee, and its limit (second review).** What holds: in a
  click run without a beyond-caller right, reads return only what the
  person running it can read, and writes happen only where that person
  could write; nobody else reads the run (R2) or sees a trace of its
  reads (R1); a hidden item is indistinguishable
  from a missing one, except the "name taken" bit the drive's own
  CreateFolder gives a person who may create there. What does not hold:
  any of this across runs. A script approved with a write right (folders
  or database) is trusted code to that extent: a run by someone with
  wider access can leave what it read (a folder name, a row) where later
  runs and other people see it. Approving write rights means trusting the
  script's author. The approval screen says what is trusted in sentences
  that are true of the version's rights (`ScriptVersionDetail.trust`,
  `scriptdecl.Trust`, third review M-2): `WriteGuarantee` for a write
  right and no beyond right; `WriteBeyondTrust` for
  `write_beyond_caller` (people running it can make it create folders and
  run its database operations where they cannot, choose the names, and
  learn whether a name is already taken in a folder they can open, even
  by something hidden from them there); `ReadBeyondTrust`, or
  `ReadBeyondWriteTrust` with a write right (rated high), for
  `read_beyond_caller`. Both beyond rights give both sentences. Every
  script's screen starts with `RunsSeen` ("People who can see a folder
  can see which action was run there, by whom and when, never its
  result.", from R3),
  true since the run event carries no outcome. The admin
  page renders the server's per-action `run`/`see` sentences
  (`scriptdecl.WhoSentence`), not its own. The public guide states the
  same in plain words.
- **The caller rule (security review H1).** A script acts as its own
  identity, but never reveals to the person who clicked anything they
  could not see themselves, unless an admin approved a right that says so:
  - *Who reads what of a run* (`forCaller`, second review H-a; R2). The
    person who started it: state, times, a generic failure (`timeout`,
    `memory`, `quota`, `stopped`, `lost`, `failed`, or `script_failed`
    with `std.fail`'s message and fields), the result and their own
    input. Admins: everything, including `error.message`, `error.trace`,
    `log`, `calls`, `writes`, `counts`. Nobody else: until the fifth
    review the script's owner and managers of the bound folder read
    state, times and the code, and a manager shut out of a restricted
    subfolder could tell from them what the clicker could see there
    (fifth review H2). `TestScriptsOthersReadNoResult`,
    `TestScriptsRunIsReadByItsClickerAndAdminsOnly`.
  - *Reads* (ruling: option (i), the intersection, by default). `node`,
    `children`, `find`, `db.describe` answer only for items both the
    identity and the caller may read (`readableIDs` with the caller's
    actor, token root included), and whose folders from the binding down
    the caller may read, so `path` never names a hidden folder. A hidden
    item is "not found", absent from a page, or `nil`, exactly like a
    missing one. Why (i) over structured, host-checked results: it is the
    rule in plain terms, it fails safe (the script can't even learn a
    hidden name, so neither the result, the log nor `std.fail` can carry
    one), and it needs no schema for results. `children` applies both
    actors' readability in its query and the scope on names before it
    cuts the page (second review M-a), so pages, cursors and counts are
    over visible items only: a hidden sibling is indistinguishable from a
    missing one (`TestScriptsChildrenPagesOverVisibleOnly`). It lists at
    most 10 000 children (`quota` past that). `find` resolves one name
    and answers `nil` for hidden and missing alike.
  - *`drive.read_beyond_caller`* (new right, `binding` scopes, risk
    medium, sentence "Read items that the person running it cannot see
    inside the folder it is attached to") lifts the read rule for its
    scope. A run of a version granted it (or `drive.write_beyond_caller`)
    stores `result_private`: to everyone but admins the run reads as only
    succeeded or `failed`, with no result, input or `std.fail` text
    (second review M-c: how it ended could carry what it read). Its
    `duration_ms` and times are left out too, but that protects nothing:
    the request is synchronous, so the person who clicked can time it
    themselves (third review L). Risk is high when the same version holds
    any write right ("this script can copy what it reads to places other
    people can see").
  - *Declared refusals* (coordinator S1). An action may declare
    `refusals = { needs_postcode = { field = "site", message = "Add the
    postcode." }, … }` (at most 20, named like events, a message of at
    most 200 characters, a field of the action's own form or steps), shown
    at approval. `run.refuse("needs_postcode")` ends the run with it: the
    drive checks the name against the declaration and keeps only the
    declared words (`script_failed`, the message, `field:<field>` and
    `refusal`), and marks it delivered unless the run reads beyond the
    person (`drive.read_beyond_caller`, or tainted). A delivered refusal
    reaches the person who ran it even from a withheld run: its words were
    fixed at approval, and a run whose reads follow the person chooses
    only by what the person could see. From a read-beyond run, which one it
    chose could carry what it read, so the person gets `failed`, and the
    approval screen says which, quoting the words people will be told
    (`RefusalsTrust` / `RefusalsWithheldTrust`). A
    name the action doesn't declare is a plain failure. Free-form
    `std.fail` text stays withheld as before.
    *Ruling on write-beyond-only results*: they stay withheld. The
    clicker-side harness (`TestScriptsNonInterferenceRefusals`) shows a run
    holding only `drive.write_beyond_caller` can end differently for the
    same person in two worlds that differ only in what is hidden from them
    (whether a name is taken in a folder they can open, by something
    hidden: the bit approval already states), so "identical for the
    clicker" cannot be shown; declared refusals and `run.reveal` give such
    a run's person what they need.
  - *Writes* (second review M-b, L-c). The write rule mirrors the read
    rule: in a click run a script writes only where the person who
    clicked could write themselves.
    - `ensure_folder` / `ensure_path` (third review H; `ensureParent`,
      `ensureChild`). The rules, for every segment:
      1. A name held by anything the clicker can't see (folder or not,
         readable by the identity or not) is `conflict` "the name X is
         taken there": one outcome, the same with or without
         `drive.write_beyond_caller`. Such an item is never reused,
         returned or entered (round two's "beyond reuses a hidden folder
         the identity can read" is gone).
      2. They act only under a parent the clicker can see. There is no
         "or made by this run" exception, and none is needed: a new folder
         inherits exactly its parent's access, so it is visible to them. A
         run is left half-built only if someone else restricts, moves or
         removes access mid-run; then the next create is refused, the run
         fails, and an admin sees what was made (`writes[].created`). An
         exception would let a run enter a folder restricted mid-run
         (fourth review, confirmed). A hidden parent, bound or not, is `not_found` with the
         words of a missing one ("not found (or outside what this script
         may see)"); before, hidden gave `forbidden` and missing
         `not_found`.
      3. Names: `ensure_folder` takes one name, `ensure_path` a list of 1
         to 10, each through the drive's `ValidateName` and refused if it
         would be trimmed (`folderName`): no separators, `.`/`..`, empty,
         control characters, padding, over 255 bytes. Look-alikes of `/`
         (U+2215, U+FF0F, U+29F8) are ordinary characters, as for a person.
      4. Missing or taken by a hidden item, one path: the scope must allow
         `drive.folders.create`; without `write_beyond_caller` the clicker
         must have upload on the parent (`callerMayCreate`), else
         `forbidden` "the person running this action can't create folders
         there", whatever exists; then `CreateFolder` as the identity,
         whose name conflict is "taken". So a person who can't create
         there learns nothing; one who can (or anyone, with the right)
         learns "taken or not", what the drive tells anyone who may
         create there. That bit, in a place the person may not be able
         to list, is what `write_beyond_caller` gives away; the approval
         screen says so (`scriptdecl.WriteBeyondTrust`). A visible taken
         name differs from a hidden one only in what they could already
         see ("a file named X is in the way", or their folder returned).
      5. `run.reveal(id)`: only ids this run made (`scriptHost.created`;
         found, hidden, foreign, earlier runs' and missing ids are
         `forbidden` "only something this run made (a folder, file,
         database or link) can be revealed"), at most 20. At the run's end
         each is loaded as the clicker and kept only if they can read it
         then (`script_runs.revealed`, `[{id, name, uri, kind}]`), and only
         if the run succeeded: a run that doesn't end successfully reveals
         nothing (fourth review L; the person gets a generic failure, an
         admin sees what was made). The run view gives it to the starter
         (and admins), withheld run or not (review 2 confirmed, and
         `TestScriptsWithheldRunStillReveals`): each revealed item is one
         the run made and the starter can open at its end, so it tells
         them nothing they can't see by opening the folder; the run's
         result and error stay withheld. A **link** the run made is kept
         by id only if the person could make that same link themselves at
         the run's end (`CreateLink`'s checks rehearsed as them: share
         right, link mode and capability, sealed folders); its address is
         a capability, so it is added to the starter's own view of the run
         alone (`revealedLinkURLs`), resolved each time they read it and
         only while they could still make that link (the same rehearsal,
         as the reader: a starter who has lost the share right sees the
         link, not its address), never stored on the run, its events,
         its log or its writes. A run that made the link beyond the person
         (`write_beyond_caller`) therefore reveals nothing of it: an action
         meant to hand a person a link (the example `request_files`) is
         gated to people who may make it (managers) and holds no
         write-beyond. `TestScriptsRevealLink`.
         **The retention rule covers results and logs too** (external
         review 2026-11, finding A): a script never holds an address.
         `drive.links.create` and `drive.links.list` answer with the link's
         id (an opaque reference for `run.reveal` and `revoke`), so a result
         that returns "the link" returns its id. As defence in depth, a
         share address that reaches a run's result, log or error anyway
         (pieced together by the script) is replaced by `/s/[redacted]`
         when the run is written, and so is each token or slug of a link
         the run made (`scripts_redact.go`;
         `TestScriptsXReviewALinkAddressNotInResult`,
         `TestScriptsXReviewAAddressRedactedAtWrite`).
      `ensure_*` return the folder whole (`{id, name, kind, parent_id,
      path}`) and `created`: it is always one the clicker can see.
      `TestScriptsEnsureFolderTruthTable` (every cell: viewer/editor ×
      right absent/present × free, visible folder, visible file, hidden
      folder readable by the identity, hidden folder, hidden file, then a
      hidden or missing parent, then `ensure_path` segments),
      `TestScriptsBeyondNeverEntersHiddenFolders`,
      `TestScriptsFolderNamesAreNames`, `TestScriptsWizardRevealsWhatItMade`,
      `TestScriptsEnsureFolderIsNoOracle`,
      `TestScriptsEnsureFolderCollisionsInHiddenFolders`.
      Script writes go through the drive's own paths (`CreateFolder` as
      the identity: the sealed gate, events, search for readers only):
      `TestScriptsWritesTakeTheDrivesPaths`.
    - `db.run`: a database the clicker can't see is `not_found` (the
      words of one outside the binding), checked before the statement or
      the transaction; one they can see but not edit (`Can.Write`) is
      `forbidden` "the person running this action can't change this
      database". `TestScriptsDatabaseRun`.
    - `drive.write_beyond_caller` (new right, `binding` scopes, risk
      medium, sentence "Create folders, and run database operations, where
      the person running it could not"): lifts only the clicker's upload
      check (rule 4) and `db.run`'s edit check; rules 1-3 hold, and the
      run is withheld as above. This is the wizard case: a project created
      under `Projects` by someone without upload there, who gets a link to
      it through `run.reveal` (`TestScriptsWizardWritesBeyondTheCaller`,
      `TestScriptsWizardRevealsWhatItMade`).
    Host refusal messages name only what the script passed, never the
    path above it.
  - *Tokens*: a token limited to a folder can run an action only if the
    script's bound folder is inside the token's root (the action may touch
    all of it); read-only tokens run no action at all (stricter than "no
    writing actions": an action's writes depend on its code, not its
    declaration). No token is an admin to a `who` rule.
- **The stop switch is a `settings` row read on every host call.** Runs on
  this replica are also cancelled at once. If wrong, it costs one query per
  host call.
- **`client.cause` waits for A1.** §4.11 is A's to change. Events caused by
  scripts carry the identity, not the run. The run record links them
  through `calls` and time. If wrong, audits join by time until A1 lands.
- **`db.run` has one registered call per host call.** Its `operation_id`
  is `sha256(run key, call seq, body)`, and calls are limited to the
  declaration's `operations`/`statements`. Result rows aren't returned
  yet. If wrong, a script reads back with a later `db` call.
- **The toolbar `ActionSlot` is A's.** Only the admin screen has a run
  button for now.

## What later work adds

- **H (wizards):** `wizard_runs` (R15), with `script_runs.wizard_run_id`
  and `step_id` already in the table. The `wizard`/`steps` declaration
  fields, now refused as "not supported yet", get added in
  `scriptdecl.Parse`. Step host calls go in `scriptexec.Methods` and
  `scriptHost.Call`.
- **Hooks / events / schedules:** triggers other than `click` (the
  `trigger` column already allows them). They need an executor with leases
  (`lease_owner`, `lease_until`) that follows the event log only up to
  `Service.eventHorizon`. The `hooks`/`schedules` fields are refused today.

## Bound folders in the trash, databases

A bound folder in the trash runs nothing (its actions answer 404, admins
included); its binding and the identity's grant stay, so a restore brings
the binding back as it was. Purged, the binding and the grant go (cascade);
the script stays, unbound, its runs stay with `binding_id` null, and it can
be bound again (`TestScriptsBoundFolderTrashedAndPurged`).

`db.run` against a real database (`TestScriptsDatabaseRun`): only the
statements the declaration lists (`forbidden` otherwise), only databases
inside the binding (`not_found` otherwise), and for a person who can't
read the database the change is made and the answer is `{ replayed,
hidden = true }` with no version.

<!-- f1 -->
## Moving and trashing

The operations of workstream F1 live in `core/scripts_ops_f1*.go` and
`core/scripts_store.go`, one `registerOp` each, so every call goes through
the F0 pipeline (stop switch, cost, right, only-list, intent record before
the write, chain write count, preview plan). Each write handler checks, in
this order, and refuses with the first failure:

1. **Scope** of the right at the item (and, for a move, the destination
   and the new path; for a rename, the new path). Outside: `not_found`
   "not found (or outside what this script may see)".
2. **The person sees it** (`usable`: the item and every folder from the
   binding down). Hidden reads exactly like missing; for a move both ends
   are checked before either answer is given, so which end was hidden is
   not told.
3. **The identity reaches it** (`loadNode` as the identity).
4. **The bound folder** itself can't be moved, renamed or trashed
   (`forbidden`).
5. **The person could, by hand** (see "Writes in a person's run" below):
   first the coarse right, loaded as the person (`callerCould`: `Can.Write`
   on the item for rename and tags, plus `Can.Upload` on the destination
   for a move, `Can.Delete` for trash, `Can.Share` and the link capability
   for links, `Can.Upload` on the parent for folders and db.create,
   `Can.Write` on the bound folder for store writes), in fixed words; then
   the drive's own path for exactly this change, rehearsed as the person
   (`personMay`). `drive.write_beyond_caller` in scope at every path
   involved lifts only this step: what every write acts on must still be
   visible to the person (`usable`; for `db.run`, the person's own
   standing on the database, as the drive checks it), whatever the script may read beyond
   them, else it is "not found" as a missing item is (review of #140, item
   2: `db.run` skipped that check with the right, and `events.emit`
   accepted `drive.read_beyond_caller` in its place;
   `TestScriptsWriteBeyondStillOnlyWhereThePersonSees` holds every
   write-class operation to it, in a run and a preview). No person (a
   hook, a schedule): only the identity's access counts.
6. **The drive's own write**, as the identity (`Update`, `Trash`,
   `ApplyTags`, `CreateLink`, `RevokeLink`, `CreateFolder`,
   `CreateDatabase`, `DatabaseTransaction`), which re-checks everything the
   person-facing API checks, for the identity. Its refusal is re-worded
   (`writeRefusal`) into one fixed sentence per kind, because the drive's
   own words can name an item below that the person can't see. A preview
   is everything but the act: steps 1 to 5, then step 6 rehearsed
   (`identityMay`), so a preview refuses what the real run would.

### Writes in a person's run (review A, High)

**The rule.** In a run started by a person, without
`drive.write_beyond_caller` where the change lands, a write succeeds only
if BOTH the script's identity, within its approved rights and scopes, AND
the person could make that exact change to that exact item by hand, right
now. Every guard the drive applies to a person's own request applies to
the person here: their role, restricted folders, protected databases
(`guardProtectedTree`; `dbMayCall` and each registered operation's
`min_role` and `principals`), seals, generated folders, legal holds, tag
write rules, link capabilities and modes, upload rights, name rules.

The review found the rule judged at the wrong level: the person's coarse
right (Write, Delete) was checked, then the change ran as the identity, so
a guard that depends on WHO acts (the protected-database guard asks for
the manage right) was judged for the identity. A script that also held
`links.create` gave its identity the manager role on the bound folder, so
an editor refused by hand could rename a protected database and trash its
folder through it.

**How it is enforced: the same code decides.** The scripts package does
not re-implement any guard. Each core write is split so its checks can run
on their own, as anyone (`core/rehearse.go`): the change's own function
runs in a transaction that is always rolled back (`rehearse`), with `emit`
and `enqueue` recording nothing (they would take a sequence number a
rollback does not return). `personMay` runs it as the person; the act then
runs as the identity through the unchanged function. Where a write is not
one Postgres transaction, its checks are a function the write itself
calls: `prepareTransaction` (database transactions: everything before the
worker runs) and `createDatabaseGate` (database creation). A refusal is
the person's own answer by hand, in fixed words (`personRefusal`): missing
for what is hidden from them (a protected database inside a folder they
can trash but can't see is the drive's 404), `errNotHere` for their right,
`writeRefusal`'s sentence for a guard.

| Operation | The drive's path, rehearsed as the person | Guards it passes through | Test (`TestScriptsByHandParity` case) |
|---|---|---|---|
| `drive.nodes.rename` | `rehearseUpdate` → `updateTx` | generated, `Can.Write`, seals, managed, `guardProtectedTree`, name | rename a protected database; rename in a sealed folder; rename in a restricted folder |
| `drive.nodes.move` | `rehearseUpdate` → `updateTx` → `move` | generated, seals both ends, managed, `guardProtectedTree`, `Can.Write`, `Can.Upload` on the destination, tag rules on what it carries (`inheritWriteAllowed`), cycle, `checkHoldMove`, quota | move a protected database; move out of a sealed folder; move a held file |
| `drive.nodes.trash` | `rehearseTrash` → `trashTx` | `Can.Delete`, `checkUnsealedTree`, `checkHold`, `guardManagedTree`, `guardProtectedTree` (as the person: 404 for one hidden from them) | trash a folder holding a protected database (seen, hidden); trash in a sealed folder; trash a held file |
| `drive.folders.create`, `ensure`, `ensure_path` | `rehearseCreateFolder` → `createFolderTx` | `Can.Upload` (seals), `inheritWriteAllowed`, name | create a folder in a sealed folder |
| `drive.tags.add`, `remove` | `rehearseApplyTags` → `applyTagsLocked` | each item (`tagTargets`: seen, live, not a shortcut, `Can.Write`), `tagWriteAllowed`, `writeTags`' rules | a tag the person may not write |
| `drive.links.create` | `rehearseCreateLink` → `createLinkTx` | `Can.Share`, shortcut, `checkLinkMode` (capability per mode), seals for upload links | a link mode the person may not make |
| `drive.links.revoke` | `rehearseRevokeLink` → `linkFor` | the share or manage right on the item | (`TestScriptsLinks`) |
| `drive.db.run` | `checkTransaction` → `prepareTransaction` | `dbRequire` Write, the request, `planCalls` → `dbMayCall` (`min_role`, `principals`), seals | an operation for managers; an operation naming principals |
| `drive.db.create` | `rehearseCreateDatabase` → `createDatabaseGate` | `Can.Upload`, a folder, the name, seals, managed folders (`guardTree`), `inheritWriteAllowed` | a database in a sealed folder |
| `drive.events.emit`, `drive.store.set`, `delete` | none: the drive has no person-facing path for them | `Can.Write` on the node (emit), on the bound folder (store) | `TestScriptsEvents*`, `TestScriptsStore` |

Every case is run by an EDITOR of the bound folder (someone who can write,
so the coarse checks pass and the guard is what refuses), by hand first
(must be refused), then through a script holding every right, in a
preview and a real run: refused with the case's code, nothing changed.
The older "refused" write probes all click as a viewer, whom the coarse
check already stops.

**`links.create` no longer raises the identity to manager.** The identity's
role on a bound folder is the highest any approved right needs
(`scriptapi.RoleFor`). `links.create` needed manager only because making a
link needs the share right, which the drive gives with the manager role;
and with it the identity passed every guard that asks for the manage right
(protected databases above all), for every right the script holds, in
every run. Its role is now editor; the link calls alone run with
`Actor.LinkShare`, which lifts `Can.Share` (nothing else) where the
identity can edit, for that call. No right now raises the identity's role
beyond editor, so the approval screen has no hidden power to show.

Moving a folder that holds items the person can't see is allowed, as it is
for a person moving it in the drive (the drive's move asks nothing of a
folder's contents but holds). Trash likewise takes hidden contents with
the folder; a hold or seal anywhere inside refuses it as `conflict` "it, or
something in it, is on legal hold" / "… is sealed", without naming what.

A managed folder (main's #142: a folder whose structure only its service
changes) refuses a script's structural write as it refuses anyone's: adding
an item (a folder, `ensure_path`, a database, an upload link), renaming,
moving in or out, trashing, at any depth. A script's identity is never the
managing service and scripts never force, so nothing passes. Whichever
write, and in a run, a preview or a run with no person, the script gets one
answer: `conflict` "it, a folder it is in or goes into, or a folder in it is
managed by a service, and only that service adds, renames, moves or removes
items there" (`errManagedTreeRefusal`), never the drive's own words, which
name the folder, its service and its note as the identity sees them
(`TestScriptsManagedFolderRefusesScriptWritesLikeAnyones`; it found the
drive's words reaching a hook, and a preview planning a database the run
refused: `rehearseCreateDatabase` now passes `guardTree` as
`CreateDatabase` does).

A name taken at the destination is `conflict` "the name … is taken there"
whether the item holding it is visible or not, in a real run and in a
preview (`planNameFree` checks the drive and the preview's planned items).

Links are made by the identity (`share_links.created_by`), never with a
password, and their `link.created` event carries the run's cause, whose
`on_behalf_of` is the person. `links.list` and `links.revoke` see only the
identity's own live links; any other link id is `not_found`. Tags: the
person's tag rules (`tagWriteAllowed`) apply unless the script writes
beyond them; the identity's always do. A refused look-alike tag names only
tags in use that the reader (the person, else the identity) can see.

Reads of many items run as the person (`asReader`) unless the script reads
beyond them: `tags.suggest` (`SuggestTags`, whose similar-file and sibling
evidence is filtered by `drive_readable` for its actor) and `search`
(`Search` with `NoEvent`, so the person's activity shows no search). Each
search hit is then kept only if the identity reaches it within the
`search` scope by the read rule (`target`); scores are relative to the best
hit kept, and nothing is counted. `tags.list` intersects the identity's and
the person's view of the tags. `files.text`, `files.versions` and
`db.query` read as the identity after `target`; the drive records no read
of a script's (`emitNow` skips a script's actor).

## The store

Table `script_store` (migration 0102), per binding. `set` takes
`pg_advisory_xact_lock(hashtextextended('script-store:'||binding, 0))`,
counts and sums the other keys, then upserts; over 128 keys or 256 KiB:
`quota`. A value over 64 KiB is `quota` before the lock. The binding comes
from the run's cause; a run without one gets `unavailable`. No events. In a
preview, `set` and `delete` are planned into a per-run overlay
(`previewStores`, dropped when the run's host is collected) that later
`get` and `list` in the same preview read; the quota check counts it.

Non-interference: no channel the general harness reads shows a store
write, so `store.set` and `store.delete` carry a reason there, and
`TestScriptsNonInterferenceStore` adds the channel that does: another
person's later run of the binding reading the store ("peek", read as an
admin: what that run learned is what it can act on). Its probe (a viewer
clicking, store right only, setting a value that depends on Team) leaves
the worlds alike because the Write check refuses it; its control (with
`drive.write_beyond_caller`) is told apart; the control's preview is not.

The residual risk the spec names stands: what a writer's run stored is what
the writer could read, and another member's run can read it back.

**An untainted run never receives data from a tainted run** (review 2,
High 1). When `drive.actions.call` runs a target whose run is withheld,
a caller that was not tainted from its start gets exactly
`{ withheld = true }`, the same whether the target succeeded, failed,
refused, ran out of time or quota: no result, error, code, refusal or
revealed ids, and only once the target has ended. Before that answer
reaches its code the caller is tainted (`taintNow`: the live flag, the
mark on its events, what it stores, its record withheld), on every
path, and it keeps getting that answer from later calls. The answer
also comes at a fixed time: such a call gives the target half the
caller's remaining time (less 250 ms) and answers when that is up,
however early the target ended, its run slot held till then. Without
it the answer came with a clock: a target that loops until its deadline
only when something it reads beyond the person exists leaves its caller
250 ms, one that returns at once leaves it all its time, and a caller
that writes after a short loop wrote in one case only (the timeout case
of `TestScriptsWithheldCalleeAnswerIsOpaque`, which also checks the
write after the call lands at the same moment on every path). Residual:
a target that overruns its deadline inside one library call (see Known
gaps) still delays the answer by up to the worker's 1 s grace. Only a run
tainted from its start (it reads beyond the person, or a tainted run
called it) reads a withheld target's result. At approval, a script whose
`actions.call` names a target that reads beyond the person is rated high
with `CallsBeyondTrust` naming it, and a target that gains the right
sends its callers' bindings to `needs_rebind`
(`TestScriptsUntaintedCallerLearnsNothingFromWithheldCallee`,
`TestScriptsWithheldCalleeAnswerIsOpaque`,
`TestScriptsCallTargetGainingReadBeyondPausesCallers`).

**Only a binding that is on holds a grant** (review 2, High 2, part 2).
Pausing a binding (by an admin, `needs_rebind`, a target's change)
removes the identity's grant on its folder, and turning it on again
restores it, in the same transaction as the state change
(`setBindingState` → `syncScriptGrants`): the identity's grants are
always exactly its on bindings' folders and the restricted folders those
cross (below; `TestScriptsPausedBindingLendsNoGrant`,
`TestScriptsIdentityGrantsFollowBindingsOn`).

**Every run reaches only through its own binding** (review 2, High 2
part 1; clicks, previews, hooks, schedules and calls alike). A
restricted folder stops a grant from above, so the bound folder's grant
never reaches past one. A run crosses a restricted folder below its
binding's folder only if its binding crosses it (`script_binding_reach`,
migration 0105, `recordReach`): recorded when the binding is made or
resumed, for each restricted folder (not in the trash) that is in the
approved scope of one of its rights (`binding`, or a `binding:` glob that
matches it or something in it) and where the admin binding it passed the
binder check for those rights, the admin override counting only when
asked for (and then recorded on the binding). Otherwise never: not
through the grant another binding of the same script gives the identity
there, and not into a restricted folder made, restricted or moved in
after (it is crossed once the binding is paused and resumed). While the
binding is on, its identity holds a grant on each folder it crosses; each
run re-checks the binder there as at the bound folder
(`binderStillCrosses`, from `binderStillHolds`), and a binder who no
longer passes sends the binding to `needs_rebind`. The rule is applied in
`ownReach` (reads, writes, the caller rule, read-beyond), in a listing
(a child the binding doesn't cross is left out), and in `hookReach`
(which events a hook sees). A binding lists what it crosses (`crosses`).
Tests: `TestScriptsClickReachesOnlyThroughItsOwnBinding` (Outer bound
without crossing, restricted Inner bound too, a person who sees Inner
clicks Outer's actions: no read, no write; resumed with the override,
Outer crosses Inner and reaches; a restricted folder made later is not
crossed), `TestScriptsRunsReadThroughTheirOwnBinding`, and the two-worlds
`TestScriptsNonInterferenceCrossBinding` for hooks and clicks. The
two-worlds harness binds its probing scripts at the bound folder only;
they read `Team` because that binding crosses it.

**A call is not one of the chain's runs** (review 2, Medium 4). The
chain's 20 runs counted nested calls, so a run that only reads and calls
decided, by how many calls it made after reading something, whether a
later delivery in its chain ran. A run now makes at most
`scriptapi.MaxCallsPerRun` (5) calls, every call counted however it ends
(the sixth fails `quota` and the run goes on), and the chain's run count
counts only the runs its events set off (a delivery's, counted when it is
queued) and its root. A called run can't call, so a run and its calls
are at most six runs; each is held by its depth's time and writes
(`HopTime`, `HopWrites`). Tests: `TestScriptsCallsHaveAPerRunCap`,
`TestScriptsChainHopWritesCap`, `TestScriptsChainHopTimeCap`, and the
two-worlds `TestScriptsCallingHopCantStarveASibling` (four hooks that
read and call, calling only where `Team/Plans` exists; a later delivery
in the same chain runs in both worlds).

**`db.run` names its databases by path** (review 2, Medium 5). A `db.run`
right scoped `binding` reached every database under the folder, and every
one placed there later, without the approval naming any. Its scope must
now be a path pattern, `binding:<glob>` that is not `**` alone (nor
`**/*` and the like): `scriptdecl.DBRunScope`, refused at declaration
with "the right db.run must name the databases it changes by a path
pattern". At call time the pattern is held strictly: a stored grant
without one (an approval from before) reaches no database (`inScope`,
`dbActor`). Scope stability applies to databases: for `db.run`, a
script's rename or move is refused if it would bring a database (only
databases count; a planned item counts as one) under the pattern
(`entersScope`). A person may still place a database there later, and
it is then covered: the version review's `db.run` rights list the
databases each matches now through the script's bindings (`databases`),
the binding lists (`GET /admin/scripts/{id}`, `GET
/admin/script-bindings`) carry `databases` and `databases_note`, and the
sentence ends "and any database later placed at that path". Only
databases within the binding's own reach are listed
(`scripts_dbpaths.go`, `TestScriptsDBRunNamesItsDatabasesByPath`).

**Review 2, Lows.** A run withheld from its person (it reads or writes
beyond them) still shows them whether it succeeded or failed, and with
`drive.write_beyond_caller` that can follow what they can't see (a folder
made where they only view fails where a restricted folder they can't see
holds the name: what the drive tells them by hand too). The approval
sentence for `drive.write_beyond_caller` now says so ("though the person
still sees whether it succeeded";
`TestScriptsWriteBeyondSentenceSaysWhatThePersonSees`); the error codes
were not changed. `drive.db.create` already rehearses the drive's own
create gate (as the person, and as the identity in a preview); its
schema is run only by the real create, so a preview of a schema SQLite
refuses still plans the database and the real run fails `invalid`.
Rehearsing the schema would mean building the database in the preview,
so this is pinned instead (`TestScriptsDBCreatePreviewDoesNotRunTheSchema`,
which also checks both refuse a taken name).

**Scope stability by actual match** (review 2, Medium 3). A rename or move
is refused if the item, or anything in it, would afterwards match a
right's `binding:` glob it does not match now; the paths are compared
item by item, so globs with `**` are covered. A subtree of more than
`MaxScopeCheck` (2000) items is refused, never skipped
(`TestScriptsScopeStabilityByActualMatch`,
`TestScriptsScopeStabilityRefusesPastTheCap`).

**Taint** (reviews A and B, `scripts_taint.go`). A run that holds
`drive.read_beyond_caller` (or inherits the mark) may have learned what
its person can't see, so what it learned goes nowhere that person reads
back. So may every run with no person (a hook, a schedule, an action one
of them calls): it reads as the script's identity, restricted folders the
binder crossed included, so it is tainted whatever its rights (review of
#140, item 1: a hook listed a restricted folder into the store and a
viewer's click read it back; `TestScriptsNonInterferenceHookStore`, with a
tainted click as its control). A click run of an untainted script reads
from the store only what untainted runs stored: other clicks' values,
never a hook's (`TestScriptsHookStoreStaysWithRunsOnTheirOwn`). The other
ways one run's data reaches another are bounded already: a click reads
the drive (names, tags, databases, links) only where its person can, so a
hook's drive writes reach a click only where the drive shows them to that
person anyway (what the approval's automation sentence says); events a
hook emits set off only other runs with no person; a run with no person
reveals nothing and has no one to show a result to; lineage carries ids
and names of entries, never data. A version that runs on its own keeps
the marked values at approval (its hooks read them). Its result is withheld (as before). A value it stores is marked
(`script_store.beyond`, migration 0104) and only marked runs read, list,
count or delete it: an untainted run, a later version without the right
included, never sees it (`TestScriptsStoreBeyondIsUnreadableToUntaintedRuns`).
Approving a version without read-beyond deletes the marked values, and
its review says so first (`store_note`, `TestScriptsStoreTaintAcrossVersions`).
An action it calls runs tainted (withheld, its stores marked), and the
caller still gets the called result (`TestScriptsTaintFlowsThroughActionsCall`);
an event it emits carries the mark (`Cause.Tainted`) to the hooks it sets
off (`TestScriptsTaintFlowsThroughEvents`). Read-beyond with any right that
carries data out (a write right or `actions.call`, `scriptdecl.CarriesOut`)
rates high with `ReadBeyondWriteTrust`.

**A run reads through its own binding** (review B). The same script bound
at a folder and at a restricted folder inside it gives its identity a
grant on each; a run of the outer binding must not read the inner one
through the inner binding's grant. Every run reaches only what its own
binding reaches: nothing in a restricted folder below its folder that the
binding doesn't cross (`ownReach`, above); listings leave such children
out (`TestScriptsRunsReadThroughTheirOwnBinding`).

**The binder still holds** (review B). A binding acts with what its
binder could grant when they bound it. Each run checks that again
(`binderStillHolds`, the bind-time check as the binder now): once they
can't (demoted, no longer on the folder, turned off), the binding is
paused `needs_rebind` and the run refused as a paused binding's would be
(`TestScriptsBinderLosingAbilitiesPausesTheBinding`).

**Scope stability** (review A). Paths in rights (`binding:<glob>`) are
matched at each call by the names items have then, and the approval says
so (`GlobScopeTrust`). A rename or a move that would bring the item, or
anything in it, under a right it wasn't under (`scriptdecl.CouldMatchUnder`
before and after; for a move, a fixed item's `node:` right too) is
refused `forbidden`, in a click and with no person
(`TestScriptsRenameAndMoveKeepScopes`).
<!-- /f1 -->

## Guard tests

Scripting v2 adds: `TestEveryOperationHasHandler` (every host row of
`scriptapi.Ops` has a handler or its team's stub), `TestStubsAnswerNotBuilt`,
`TestScriptReferenceIsCurrent` (the guide's call reference is generated from
the table: `go test ./internal/scriptapi -run TestScriptReferenceIsCurrent -args -update`),
and `TestScriptsNonInterferenceCoversEveryOperation`: the non-interference
probing script is generated from registries
(`e2e/scripts_ni_registry_test.go`: `niRegisterProbe`, `niRegisterControl`,
`niRegisterOpWhy`, `niRegisterRoute`, `niRegisterEventType`), and a built
operation with no probe (reads) or control (writes) and no reason fails it.
Every control's preview must leave observers unable to tell the worlds apart.

Each of these guards has a test that fails without it, proven by taking
the guard out in a scratch copy (reviews 1 to 5, 2026-11-23).
`TestScriptsAvengersTower` reads files outside `api/` and was left out of
the second round's scratch runs:

| Guard | Test | Without it |
|---|---|---|
| `scriptHost.reach`: the item is under the bound folder | `TestScriptsHostCallGuards/under_the_binding` (the identity reads the item through a second binding) | the run from the other binding reads `Far` |
| `scriptHost.children`: each child is in scope | `TestScriptsHostCallGuards/children_scope` (`binding:A`, `binding:A/Keep`) | `Keep,Other` |
| Folder field inside the bound folder | `TestScriptsHostCallGuards/folder_input` | 200, not 422 |
| Folder field: the caller's own role (`caller_role`) | `TestScriptsHostCallGuards/folder_input` | 200, not 422 |
| `scriptHost.live` on every host call (the switch written straight to the database) | `TestScriptsHostCallGuards/live` | the run succeeds |
| `cancelRuns` on revoke | `TestScriptsWritesRecordedAsTheyHappen` (a spinning run with a 30 s deadline must stop within 10 s) | it runs on |
| The gate on the bound folder too (`gate.admits`) | `TestScriptsCallerLearnsNoHiddenNames` | the reviewer's action runs from Public |
| `tokenCovers` at run time | `TestScriptsCallerLearnsNoHiddenNames` | the narrow token runs it |
| One run in flight per person, in the database (L-d) | `TestScriptsRunLoadBounds` (a run held by "another replica") | 200, not 429 |
| Intent recorded before a write; a failed record stops the run (L-b) | `TestScriptsWriteNotRecordedIsNotMade` | the folder is made, the run succeeds |
| `drive.children` filters by the clicker before paging (M-a) | `TestScriptsChildrenPagesOverVisibleOnly`, `TestScriptsCallerLearnsNoHiddenNames` | hidden names listed |
| A folder only where the clicker could make one (M-b) | `TestScriptsEnsureFolderIsNoOracle` | the free name is made |
| `write_beyond_caller`: writes as the identity, `{id, kind}` only, run withheld | `TestScriptsWizardWritesBeyondTheCaller` | refused / shape differs / result shown |
| `db.run`: the clicker can see and edit the database (L-c) | `TestScriptsDatabaseRun` | the viewer's and the hidden adds land |
| Only the starter reads the result (H-a); withheld runs collapse (M-c) | `TestScriptsOthersReadNoResult`, `TestForCaller` | the manager reads the hidden name |
| Declared refusals reach the starter unless the run reads beyond them (S1) | `TestScriptsDeclaredRefusals`, `TestScriptsNonInterferenceRefusals` | a read-beyond run's refusal told / the control not told apart |
| A refusal's code is the host's, not the table's (L-a) | `TestScriptCannotRaiseHostCodes` | `stopped` faked |
| Cause on events (L-e) | `TestScriptsWritesCarryTheirCause` | no `client.cause` |
| A hidden name is "taken", never reused or entered (third review H, rule 1) | `TestScriptsBeyondNeverEntersHiddenFolders`, `TestScriptsEnsureFolderTruthTable` | Board found, Planted made in it |
| A hidden parent reads as missing (rule 2, `ensureParent`) | `TestScriptsEnsureFolderTruthTable` | `forbidden`/made instead of `not_found` |
| The clicker's upload check without the right (rule 4) | `TestScriptsEnsureFolderTruthTable` | the viewer's free name is made |
| Names are single, untrimmed names (rule 3, `folderName`) | `TestScriptsFolderNamesAreNames` | `ok` among the refusals |
| `reveal` only ids the run made; only what the clicker can read at the end; only to the starter (rule 5) | `TestScriptsWizardRevealsWhatItMade` | the found/hidden id revealed; the restricted `Hush` linked; the manager gets the link |
| A partly done `ensure_path` records what it made (L) | `TestScriptsPartialPathIsRecorded` | no `created` |
| One outcome-free run event, exact keys (fourth review M) | `TestRunStartedCarriesNoOutcome`, `TestScriptsRunEventIsOutcomeFree` | a field added; the guest tells the runs apart |
| The run event on the clicked folder | `TestScriptsRunEventStaysOnTheClickedFolder` | a reader of Projects sees the run in Sub |
| Script events follow their routine flag for webhooks | `TestRunStartedCarriesNoOutcome`, `TestScriptsRunEventIsOutcomeFree` | the run event reaches the `*` webhook |
| A failed run reveals nothing | `TestScriptsFailedRunRevealsNothing` | the link is given |
| Revealed folders loaded as the clicker | `TestScriptsRevealIsCheckedAsTheClicker` (grant removed mid-run; the script still reads it) | the link is given |
| At most 20 reveals | `TestScriptsRevealCap` | the 21st is revealed |
| The gate: the same alternative on both folders | `TestAdmitsBoth`, `TestScriptsGateSamePartOnBothFolders` | role on one folder, `can` on the other admitted |
| The runner ends the run on `stopped` (M7b) | `TestServeEndsTheRunOnStopped` | a second call is served |
| A failed record cancels the run (M7c, `halt`) | `TestHaltCancelsTheRun` | the context stays live |
| The per-person advisory lock (M8c) | `TestScriptsSamePersonClicksOnce` (6 clicks at once, 3 rounds) | two of them run |
| The approval sentences (M-2) | `TestTrust`, `TestScriptsWizardWritesBeyondTheCaller` | the wrong sentence |
| A script run's reads leave no event (`emitNow`, R1) | `TestScriptsReadsLeaveNoEvent`, `TestScriptsNonInterference` | the guest sees `file.previewed` after the run of a clicker who sees Team |
| A script run's reads leave no read counter (`dbNoteRead`, R1) | `TestScriptsReadsLeaveNoEvent` | `database_read_stats` counts the run's read |
| A run is read by its clicker and admins only (R2) | `TestScriptsRunIsReadByItsClickerAndAdminsOnly`, `TestScriptsNonInterference` | the manager and their token read state and code |
| A click waits for a slot, then one answer (R4) | `TestScriptsBusyIsOneAnswer` | refused at once |
| The run event is written at the start | `TestScriptsRunEventIsWrittenAtStart` | its time is the run's end |

## Known gaps (not for publishing)

- The Landlock and seccomp layers are tested only on Linux CI (they skip
  on macOS).
- The worker relies on gopher-lua's per-instruction context check for
  loops. Inside one library call there is none, and gopher-lua has no
  pattern-complexity guard at all: a quadratic `gsub` or a huge `unpack`
  holds a slot until the drive kills the worker (deadline + 1 s grace,
  `TestRunnerContainsHostileScripts`). It costs a slot and a CPU for the
  run's time, never the API process.
- Memory inside the VM is bounded by the process limits, not per
  allocation. A memory bomb ends as `memory`: from the watchdog, or (Linux)
  from the worker's runtime dying at RLIMIT_DATA, which the drive reads as
  `memory` from the worker's stderr (believing it can only turn one
  failure into another).
- The admin UI has no diff view of the Lua source against the approved
  version. It shows `code_unchanged` and the declaration change.
- There is no per-binding pause yet; revoke and the stop switch cover the
  emergencies.
- Writing scripts that survive a retry (external review 2026-11, F and H)
  takes care the platform could take instead. The examples now do it with
  the calls that exist (a note in the store before a change, one store
  value for what must change together, a request record that names the
  folder a run made); proposals, not built:
  - `drive.events.emit` in the same commit as the write it announces (an
    outbox per write), so an announcement is never lost or doubled;
  - `drive.store.set(key, value, { if_version = v })` (compare-and-set) or
    a multi-key set, so two keys change together;
  - the delivery's id and attempt number in `ctx` (`ctx.delivery`), so a
    hook knows it is a retry and can key its own effects by it;
  - a request key on writes (`drive.folders.create(parent, name,
    { request = k })`): the same key returns the same folder, made by an
    earlier run of the same request, never another;
  - `run.reveal` of an item an earlier run of the same request made (a
    resumed `create_project` can reveal only what it made itself).

## Open questions from the external review (2026-11): C, I, J

Measured, not changed; each with options and their costs.

**C. A synchronous `drive.actions.call` holds a second slot.** Measured
(`TestScriptsXReviewCOneClickHoldsBothSlots`): while one person's call waits on a
slow callee, another person's click waits 2 s and gets `429` (`Retry-After:
5`). Options: (1) ship without calls: leaving `DRIVE_SCRIPTS_CALLS` unset does it
today, and scripts compose by events instead ([composition](#composition-by-events)), no cost but the synchronous answer; (2) a separate pool of call slots, one
worker more per slot (192 MiB hard each) per replica; (3) asynchronous calls
(queued like a hook delivery, the caller gets an id), which changes the API
(no return value) and needs the delivery machinery in click runs; (4) run
the callee in the caller's worker, no second worker, but one memory and time
budget for two identities and weaker isolation between them.
Recommendation: (1) for the pilot, (3) if composition is needed later (the
examples compose through events already).

**I. Confirm runs the action again; it is not bound to the preview.**
Measured (`TestScriptsXReviewIConfirmIsNotThePreview`): a request made
between preview and confirm is trashed though the preview did not list it.
Options: (1) say so where the person confirms ("runs it again: what it
does can differ") and rely on native preconditions (`if_empty`): cheap;
(2) for high-risk actions, the preview returns a digest of its plan and its
targets' revisions, and the run refuses (stale, preview again) when its own
plan differs: a second planning pass per confirm and a new refusal; (3)
execute the stored plan rather than the script: a different execution model.
Recommendation: (1) now, (2) for actions with high-risk rights.

**J. Who may run is judged by role at both folders, and groups by name at
click time.** Measured (`TestScriptsXReviewJGatesByRoleAndName`): a manager
of one project only is refused `request_files`; a new group given an old
group's name admits its members, with no new approval. Options: (a) let a
gate say where the role is judged (`min_role_at = "folder"`): a declaration
change, shown at approval; (b) resolve group names to ids when the version
is approved or bound, and show the people admitted: renames keep working,
a reused name admits no one new, but a group made later needs a new
approval or a rebind; (c) keep and document. Recommendation: (b), and (a)
where a script wants the project's own managers.
