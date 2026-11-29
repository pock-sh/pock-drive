# Scripting v2: implementation spec

This is the build document for scripting v2, stacked on the scripting groundwork at
`fa911bd`. The design decisions are restated in §2. Where a decision did not fit the code,
or left a choice, §3 records what this spec chose. Implementers follow this document and do
not need to talk to each other.

Citations are `path:line` against `fa911bd` (paths relative to the drive repository).
"Assumption" marks something not verified in code. "Must" is binding on implementers.

## 1. Summary

1. Scripts call the drive through one table of named operations that mirror the HTTP API:
   `drive.nodes.*`, `drive.folders.*`, `drive.files.*`, `drive.tags.*`, `drive.links.*`,
   `drive.db.*`, `drive.search`, `drive.events.emit`, `drive.actions.call`, `drive.store.*`,
   plus `run.*`, `log.*` and `time.*`. The groundwork's eight flat calls are renamed into it.
2. That one Go table (new package `internal/scriptapi`) drives dispatch, the approval
   screen's sentences, the docs reference, previews and the non-interference harness's
   coverage check.
3. Rights read like the calls (`drive.move`, `tags.write`, `links.create`, …) and can be
   narrowed with a third element: tag prefixes, link modes, operation names, event names,
   target actions.
4. Binding a script to a folder now also requires that the admin binding it could do
   everything its rights allow on that folder; an admin override is used only when asked
   for, and recorded.
5. Scripts move, rename and trash (never delete for good), tag, make share links, create
   and query databases, search, announce their own events, call other scripts' actions,
   and remember small values between runs.
6. Besides clicks, scripts run on drive events (`on`) and on schedules (`every`), behind a
   second switch `DRIVE_SCRIPTS_AUTOMATION`, through a dispatcher that follows the event
   log up to the event horizon, with leases, retries and a dead-letter list.
7. Every run belongs to a chain with hard budgets (depth 4, 20 runs, 200 writes, 2 minutes).
8. Every write can be previewed: the run modal shows "This will create 6 folders and a
   database…" before the real run.
9. Actions can be multi-step wizards with richer fields (address on a map, people, dates,
   tags), validated on the server.
10. Two MCP tools let assistants list and run actions.
11. The web app shows actions in the toolbar and menus, with a run modal; Admin › Scripts
    gains bindings, automation, chains and a "can trigger" graph.
12. Security rules R1–R4 still hold for every new capability, and the harness is extended
    to prove it. Runs with no person act purely as the script, within a reach fixed by the
    binding, and the approval screen says so.
13. Everything ships off. Outbound network, notifications and undo stay out.

## 2. Decisions

The product requirements, compactly:

| # | Requirement | Implemented in |
|---|---|---|
| O1 | The drive is scriptable, in Lua | the groundwork; §7 |
| O2 | Lua simplifies wizards and folder creation, and works for hooks (adding a floor to a project manifest is reflected elsewhere) | §3 S-10 (hooks), §3 S-20 (wizards) |
| O3 | A service identity executes; an execution permission only an admin gives; once executable it runs on events, on schedules and on clicks; per-user permission to see or run; a script in a folder registers actions that become buttons (e.g. `project_create.lua` adds "Create Project" opening a wizard); scripts point at a repository, not a stored file | the groundwork (identity, approval, actions, bundles); §3 S-10, S-13 (events, schedules), S-21 (buttons) |
| O4 | Admins approve what a script may reach (e.g. "this script wants to create folders in Projects/*") and approve specific versions of a script | the groundwork (versions); §3 S-03 (rights grammar) |
| O5 | Who may create projects is a flexible permission declared by the script that declares the wizard; by default admins may run it, then the script itself manages the gate, nothing hard-coded | the groundwork's gate (`who`); §3 S-16 (`automations`) |
| O6 | The wizard's gate lives in the Lua script from day one | the groundwork (`who` in the declaration) |
| O7 | Scripts are flexible and work with the whole API | §3 S-01, S-02 |
| O8 | Scripts can delete and move, but only with a permission granted explicitly when making them executable | §3 S-03 (`drive.move`, `drive.trash` rated high), S-22 |
| O9 | Deleting means moving to the trash, never erasing | §3 S-22: no permanent delete for scripts |
| O10 | A person can't approve a script for a place they can't see (read here as: nobody can approve a script for more than they could do themselves in that folder) | §3 S-05, S-06 |
| O11 | Room for emergent behaviour; wizards with a few steps, rich forms (maps, search) and manifest bootstrapping are easy to create; five standard project folders; a document's kind is a tag; the project format lives in `pock-projects` | §3 S-14 (custom events), S-16 (actions as tools), S-20 (wizards), §8 E (examples) |

The coordinator's decisions (D1–D15, binding):

| # | Decision, compactly | Implemented in |
|---|---|---|
| D1 | Calls mirror the API by name, in namespaces `drive.nodes/folders/files/tags/links/db`, `drive.search`, `drive.events.emit`, `drive.actions.call`, `drive.store`, `run.reveal`, `log`, `time`; one Go table drives dispatch, approval text, docs, dry run and harness coverage; old flat names replaced | §3 S-01, S-02; §7.3 |
| D2 | Rights read like the calls and can be narrowed (`drive.read`, `drive.create`, `drive.move` high, `drive.trash` high and trash only, `drive.rename`, `tags.write` by prefix, `links.create` by mode, `db.read`, `db.run` by operation, `db.create`, `events.emit` by name, `actions.call` by target, `store`, `search`, the two beyond rights); scope = binding or a subfolder path; adding or widening needs approval again | §3 S-03, S-04; §7.1 |
| D3 | Nobody grants more than they could do themselves: approval stays admin-only; binding also needs the binder to be able to do everything the rights allow on that folder with their own access; an admin override counts only when used explicitly, and is recorded; screens show which rights could not be granted and why | §3 S-05, S-06 |
| D4 | Three triggers, one shape (`actions`, `on`, `every`, each with `run`); runs with no person act purely as the script, the approval screen says "runs on its own, without anyone clicking", rated at least medium; switch `DRIVE_SCRIPTS_AUTOMATION` off by default; `on`: built-in and custom events with `where` filters, delivered by an executor following the log up to `Service.eventHorizon`, leases, at-least-once, idempotent by (binding, event), retries, dead letters; `every`: cron, ≥ 5 min, jitter, one at a time, missed ticks coalesced | §3 S-09 to S-13; §4.3 |
| D5 | `drive.events.emit(name, node, data)` makes `script.<script>.<name>` on a node; write-class; declared names; in a click run only where the person could write; payload ≤ 4 KiB, ids and short strings; others subscribe with `on[...]`; in activity like other events; to webhooks only with `webhook = true`, shown at approval | §3 S-14 |
| D6 | Every run carries its cause and a shared chain budget: depth 4, 20 runs, 200 writes, 2 minutes; a visible `chain_limit` outcome; a script reacting to an event it caused itself at depth > 0 is refused unless `reentrant = true` | §3 S-15 |
| D7 | `drive.actions.call(script, action, input)` calls another bound script's action, needs `actions.call` naming it; the target runs under its own rights; the original person still counts for gate and visibility; MCP gets two generic tools `script_actions` and `run_script_action`, only when scripts are on | §3 S-16, S-17 |
| D8 | `drive.store` per binding: 256 KiB, 128 keys, JSON values; needs `store`; approval says "remembers things between runs"; in a click run a written value follows the rule for writes; admins only read it | §3 S-18 |
| D9 | Every write supports plan mode: a `preview` run records intentions, returns placeholder ids later calls accept, and lists what it would do; the modal shows it before the real run; previews obey R1–R4 | §3 S-19 |
| D10 | Wizards are actions with `steps`; field types text, textarea, number, select, checkbox, date, people, folder, address (map, search on Enter, OpenStreetMap), tags; declarative validation enforced on the server; declarative `when` per step; no code between steps; last screen is the preview with Confirm | §3 S-20 |
| D11 | Actions appear where the script says (toolbar, new menu, row menu, folder menu) for people the gate admits; run modal with form or steps, preview, progress, result with links; Admin › Scripts gains bindings, automation (last runs, dead letters), chains and a "can trigger" view; a script's identity is labelled as a script | §3 S-21; §8 F4 |
| D12 | Move and trash stay in the approved scope (source and destination); in a click run only on items the person could move or trash, unless the write-beyond right is held; trash is the normal recoverable trash, no emptying or restoring in v1; sealed, generated and held items refuse as for a person | §3 S-22 |
| D13 | Examples in `pock-projects/scripts`, fictional data: `create_project`, `request_files`, `inbox_tagger`, `handover`, `stale_requests`, `tidy` | §8 E; §3 S-32 |
| D14 | Out: outbound network, notifications subscribe (behind a capability check or left out, said so), script columns/badges/cards, folder types, a rule builder, LLM calls, undo of a run | §10; §3 S-31 |
| D15 | Everything ships off; nothing merged or deployed; deliverable is a stacked branch, a draft PR against `feat/scripts-groundwork`, tests, docs, examples and the Typst document | §8, §9 |

## 3. Rulings

Each ruling: what is decided, why, and what it costs if wrong.

### S-01. The script API: namespaces, names, the old names (D1)

Decided: the full list is §7.3. Namespaces are nested read-only Lua tables
(`drive.nodes.get`), built by the worker from the operation table. The groundwork's calls
are renamed, with no aliases: `drive.node`→`drive.nodes.get`, `drive.children`→
`drive.nodes.list`, `drive.find`→`drive.nodes.find`, `drive.ensure_folder`→
`drive.folders.ensure`, `drive.ensure_path`→`drive.folders.ensure_path`, `drive.reveal`→
`run.reveal`, `drive.caller_can`→`run.caller_can`, `db.describe`→`drive.db.describe`,
`db.run`→`drive.db.run`. The declaration keeps `api = 1` (nothing has shipped; a
declaration's `api` is the generation of the host API, `scriptexec.go:29`).

Why: the worker today splits a method name at the first dot only
(`scriptexec/lua.go:102-104`), so `drive.nodes.get` would become a function named
`nodes.get` on `drive`; nesting must be explicit. `caller_can` and `reveal` are about the
run's person, not the drive, so they move to `run`. D1 lists `run.reveal` there already.

Cost if wrong: renaming again later means touching the table and the examples; every other
consumer derives from the table.

### S-02. One operation table, in a new package (D1)

Decided: a new package `api/internal/scriptapi` with no dependency on `core`,
`scriptexec` or `scriptdecl`. It holds `Ops` (every operation), `Rights` (every right) and
the renderers. Go shape (binding on F0):

```go
package scriptapi

type Class int     // what an operation does to the drive
const (
    Local Class = iota // runs inside the worker (log, time, std); the host never sees it
    Read               // reads; R1: leaves no trace
    Write              // changes the drive or the store; recorded on the run (intent, outcome)
    Call               // runs another action (actions.call)
)

type Scope int     // how an operation's item arguments meet the right's scope
const (
    NoScope      Scope = iota // no item argument (store, time, log)
    Target                    // args[0] is an item; it must be inside the right's scope
    TargetAndDest             // args[0] and args[1] (a folder): both inside (move)
    Parent                    // args[0] is the parent folder; what is made must land in scope
    Results                   // results are cut to the right's scope (search)
)

type Caller int    // the click-run rule toward the person running it
const (
    NoCaller  Caller = iota // nothing about the person (store reads, time, log)
    Intersect               // reads: only what the person can read too (lifted by drive.read_beyond_caller)
    Could                   // writes: only what the person could do (lifted by drive.write_beyond_caller)
    PersonOnly              // about the person (run.caller_can, run.reveal): invalid in runs without one
)

type Preview int   // what the operation does in a preview run
const (
    RunsForReal Preview = iota // reads: answered from the drive (and from the plan for placeholders)
    Planned                    // writes: recorded as an intention, answered with a placeholder
    NotInPreview               // refused: invalid "not available in a preview"
)

type Op struct {
    Name      string   // "drive.nodes.move"
    Right     string   // the right it needs; "" for Local and run.reveal
    Scope     Scope
    Class     Class
    Caller    Caller
    Preview   Preview
    Cost      int      // units of the run's host-call budget (500 a run)
    // Qualifier, when set, gives the values of args that must be allowed by the
    // grant's only-list (tag names, link mode, operation, event name, target).
    Qualifier func(args []json.RawMessage) ([]string, error)
    Plan      PlanWords // "create" "folder" "folders": the preview sentence
    Sig       string    // "drive.nodes.move(id, folder) -> node"
    Returns   string    // one line
    Doc       string    // one line, for the reference
    Errors    []string  // host error codes it may raise
    Team      string    // "F0".."F3": who builds the handler (stub test)
}

type PlanWords struct{ Verb, One, Many string }

var Ops []Op                              // §7.3, in reference order
func Find(name string) (Op, bool)
func Reference() string                   // markdown table, embedded in docs/guide-scripts.md
func PlanSentence(counts map[string]int) string // "This will create 6 folders and a database."
```

Everything derives from it:

- **Dispatch** (`core`): `registerOp(name, do, plan)` from per-team files; a test fails on
  an op with no handler, a handler with no op, or a write op with no plan function.
- **Worker** (`scriptexec`): `Methods` is built from `Ops` (names and `Class == Write`);
  the worker builds nested tables from the dotted names.
- **Approval text** (`scriptdecl/review.go`): right sentences, risk and binder checks come
  from `Rights`.
- **Docs**: `docs/guide-scripts.md` holds `scriptapi.Reference()` between
  `<!-- ops:begin -->` and `<!-- ops:end -->`; `TestScriptReferenceIsCurrent` fails when
  they differ (`go test ./internal/scriptapi -run TestScriptReferenceIsCurrent -update`
  rewrites it).
- **Preview**: `Preview` and `Plan` per op.
- **Harness**: `TestScriptsNonInterferenceCoversEveryOperation` (e2e) fails for any op in
  `Ops` whose handler is real (not a stub) and that no registered probe or control names,
  unless it is listed in `niOpWhy` with a reason (only `Local` ops may be).

Why a new package: `scriptdecl` and `scriptexec` must not import `core`, and `core`
imports both; the table has to sit below all three.

Cost if wrong: one more package to keep. Low.

### S-03. The rights grammar and narrowing (D2)

Decided: a right is a Lua list of two or three elements:

```lua
{ "drive.read", "binding" }
{ "tags.write", "binding:*/Inbox/**", { "doc.kind" } }
{ "db.run", "binding:*", { "seed_project", "statement:upsert_floor" } }
```

The third element (`only`) is a list of 1 to 50 strings. Per right (table `Rights`, §7.1):
required for `db.run` (operation names, or `statement:<name>` for a registered statement),
`events.emit` (event names declared under `events.emits`), `actions.call` (targets
`[<source>:]<path>#<action>`); optional for `tags.write` (tag-name prefixes, matched on a
dot boundary: prefix `doc.kind` allows `doc.kind:drawing` and `doc.kind.sub`, not
`doc.kinds`) and `links.create` (`view`, `download`, `upload`); refused for every other
right. Two entries with the same right and scope are merged, their `only` lists united; an
entry without `only` for an optional-qualifier right makes the merged right unrestricted.

The names: `drive.read`, `drive.create` (was `drive.folders.create`), `drive.rename`,
`drive.move`, `drive.trash`, `tags.write`, `links.create`, `db.read`, `db.run`,
`db.create`, `events.emit`, `actions.call`, `store`, `search`,
`drive.read_beyond_caller`, `drive.write_beyond_caller`. `later` (`scriptdecl.go:103-104`)
keeps `drive.shortcuts.create`, `drive.files.write`, `structure.*`,
`notify.send`, `caller.email` with "not available on this drive yet". The top-level
`operations` and `statements` fields (`scriptdecl.go:39-40`, `:302-303`, `:329-331`) are
removed: `db.run`'s `only` replaces them. `store` must have scope `binding`.

Storage: `script_grants` gains `only_values text[] NOT NULL DEFAULT '{}'` (0101). The
primary key `(version_id, right_name, scope)` (`0100_scripts.sql:75`) still holds because
same right and scope are merged.

The host checks a qualified right on every call: the op's `Qualifier(args)` values must
each be in the `only` list of a grant of that right whose scope contains the target (or
the grant has no `only` and the qualifier is optional).

Why a third element and not a longer right name (`tags.write:doc.kind`): the scope and the
narrowing are separate questions on the approval screen, the merge rule is simple, and the
existing table keeps its key. Why remove `operations`/`statements`: two ways to say one
thing would need a rule for when they disagree.

Cost if wrong: a migration to a different storage of qualifiers; the declaration syntax is
local to `decl_rights.go`.

### S-04. Approval diffing with narrowed rights (D2)

Decided: every new version still needs an explicit approval (as today:
`ApproveScriptVersion` accepts only `fetched` or `superseded`, `scripts_admin.go:565`).
`Compare` (`review.go:153`) reports, against the approved version: `added_rights` (a right
and scope not held before), `widened_rights` (same right and scope, with `only` values
added, or an `only` list removed), `narrowed_rights`, `removed_rights`,
`unchanged_rights`; plus `added_hooks`, `removed_hooks`, `added_schedules`,
`changed_schedules` (cron or tz), `added_events`, `webhook_changed` (an event's `webhook`
flag turned on), `who_changed` (now including `automations`), `added_actions`,
`removed_actions`, `steps_changed`. Each `widened_rights` entry is
`{right, scope, added: [...]}`. Approving with a `rights` subset (`ScriptApproveIn.Rights`,
`scripts_admin.go:546`) accepts three-element rights and may narrow `only` further (a
subset of the declared values), never widen.

Why: the approver must see exactly what grows; `only` values are the growth.

Cost if wrong: display only.

### S-05. Binding needs the binder's own ability (D3)

Decided: `BindScript` (`scripts_admin.go:790`) stays admin-only and additionally checks,
for every granted right, that the binder could do it themselves on the bound folder,
loading the folder as the binder (`loadNode`, `access.go:306`) and reading `n.Can`
(`access.go:230-237`):

| Right | The binder needs on the bound folder |
|---|---|
| `drive.read`, `search`, `db.read`, `drive.read_beyond_caller` | `Can.Read` |
| `drive.create`, `db.create` | `Can.Upload` (and databases on for `db.create`) |
| `drive.rename`, `events.emit`, `db.run` | `Can.Write` |
| `tags.write` | `Can.Write`, and `mayWriteTag(rules, binder, p)` (`tags_admin.go:79`) for each prefix `p` (unrestricted: every rule's prefix the binder may not write is a problem) |
| `drive.move`, `drive.write_beyond_caller` | `Can.Write` and `Can.Upload` |
| `drive.trash` | `Can.Delete` |
| `links.create` | `Can.Share`, plus capability `public_links` for view/download and `upload_links` for upload (`types.go:82-87`) |
| `actions.call` | for each target: the target script is bound at or above the folder, and its action's `run` rule admits the binder there (`Rule.AdmitsBoth`, `review.go:262`) |
| `store` | nothing |

The check is on the bound folder, not each scope path: the identity's one grant is on the
bound folder, so the binder's rights there bound what the identity can reach. A right that
passes only through an admin override (`n.overrideFor(need)`, `access.go:293`: an admin
inside a restricted area without a grant of their own) counts only when the request says
`use_override: true`; the binding then stores `bound_with_override = true`, and
`script.binding_created` is written with `Override: true` (actor kind `admin_override`,
`service.go:232-233`). Without it the answer is `403 forbidden` with
`problems: [{right, scope, reason}]`, e.g. `{"right": "drive.trash", "scope": "binding",
"reason": "you can't move items to the trash in this folder"}` or `"reason": "only through
your admin override"`. The review page (`GET /admin/script-versions/{id}`) shows, per
existing binding, the problems for the person looking (`binder_problems`).

Why the bound folder: it is the only place a binding grants anything
(`setBindingGrant`, `scripts_admin.go:766-785`). Why keep binding admin-only: the owner's
words describe approval, not who binds; opening binding to folder managers is one line
once someone decides it (the check is already per person).

Cost if wrong: if the owner meant "the person running it" rather than "the person
granting it", nothing here is lost: click runs already obey the person (the caller rule),
and this check only adds a gate at binding.

### S-06. Approving a new version over existing bindings (D3)

Decided: approval is not per folder, but it changes what existing bindings can do. On
approve, for every existing binding of the script, the binder check (S-05) runs for the
approver on that binding's folder against the rights that are added or widened (S-04).
Bindings that fail are set `state = 'paused'`, `state_reason = 'needs_rebind: <rights>'`
(columns exist, `0100_scripts.sql:88-91`), and `script.binding_paused` is written on the
bound folder. The approve answer lists them in `paused_bindings`. A paused binding shows no
actions (`boundScripts` filters `state = 'on'`, `scripts_run.go:65`), gets no deliveries
and fires no schedules. An admin who passes the check resumes it with
`POST /admin/script-bindings/{id}/resume {use_override?}`. `POST …/pause {reason}` is added
too (closing the known gap "no per-binding pause", `docs/scripts.md:671`).

Cost if wrong: an admin approving rights they hold everywhere never sees a pause; one who
does not has to ask another admin.

### S-07. The identity's role and capabilities come from its rights

Decided: `syncScriptGrants` (`scripts_admin.go:722-763`) sets the binding grant's role to
the highest a granted right needs: `viewer` (`drive.read`, `db.read`, `search`, `store`,
`actions.call`, `drive.read_beyond_caller`), `editor` (`drive.create`, `drive.rename`,
`drive.move`, `drive.trash`, `tags.write`, `db.run`, `db.create`, `events.emit`,
`drive.write_beyond_caller`), `manager` (`links.create`, because `CreateLink` needs
`can.share`, `docs/api.md:694`). It also sets the identity's `users.capabilities`:
`public_links` when `links.create` allows view or download, `upload_links` when it allows
upload, nothing else (written directly; the admin route that edits capabilities still
refuses script identities, `scripts_admin.go:298-318`).

Why: the drive's own paths check roles and capabilities; giving the identity exactly what
its rights need keeps "script writes go through the drive's own paths"
(`docs/scripts.md:540-542`). Manager also allows sharing, but no host operation can change
grants, and the identity can't sign in or hold tokens.

Cost if wrong: "who has access" shows the script as a manager of the bound folder where it
makes links.

### S-08. `drive.write_beyond_caller` lifts the person check of every write

Decided: in a click run without it, every `Write` op checks that the person could do it
themselves (`Caller == Could`). With it, that check is lifted for every write op whose
right is granted at that path; nothing else is lifted (the identity's own access, scope,
sealed/held/generated refusals, the hidden-name rule `ensureChild` rule 1,
`docs/scripts.md:486-491`, and "only under a parent the person can see", rule 2, stay).
The sentence becomes "Make the changes its other rights allow where the person running it
could not" and `WriteBeyondTrust` is reworded (§7.1). The run is withheld as today.

Why: the groundwork's right lifts exactly the two writes that existed
(`docs/scripts.md:548-555`); with ten write ops, a per-op beyond right would be ten more
rights to read. Admins see the full rights list next to it.

Cost if wrong: an admin who wants "beyond for folders, not for links" cannot say it; they
narrow the write rights' scopes instead.

### S-09. Event names that exist (D4)

Decided: hooks subscribe to real event types: `file.created`, `file.updated`,
`node.moved`, `node.trashed`, `node.renamed`, `node.tagged`, `node.untagged`,
`database.committed`, `link.used`, `folder.created`, and custom `script.<ns>.<name>`.
D4's `tags.changed` does not exist: the drive writes `node.tagged` and `node.untagged`
(`tags.go:541`, `:547`). `link.upload_session.finished` does not exist on this branch: a
file uploaded through an upload link is `file.created` with `data.via_link`
(`uploads.go:717`), so `where.via_link = true` is the way to react to it. Any other
type in `on` is a declaration problem ("unknown event type").

For `node.trashed` the identity's readability is checked with `includeTrashed`
(`loadNode(…, true)`), since a trashed item is otherwise not found (`access.go:315`).

Cost if wrong: a later event (upload sessions) is one line in the allowed list.

### S-10. Hook delivery: one follower, a delivery table, an executor (D4)

Decided:

- **One shared follower**, not a cursor per subscription. `DispatchScripts(ctx)` mirrors
  `DispatchWebhooks` (`webhooks.go:187-282`): `eventHorizon(ctx, "scripts", 0)`
  (`event_horizon.go:170`), then in one transaction the `outbox_cursors` row `scripts`
  `FOR UPDATE`, events `seq > cursor AND seq <= horizon ORDER BY seq LIMIT 200`, fan-out
  into `script_deliveries`, cursor update. Why one: per-subscription cursors multiply
  horizon followers and rows, and fan-out is cheap (index on `event_type`).
- **First start = now.** The cursor row is inserted by the first dispatcher pass with the
  current horizon (`INSERT … ON CONFLICT DO NOTHING`), never by the migration, so turning
  automation on weeks after deploying replays nothing.
- **Outage.** While automation is off or the API is down, events accumulate in the log
  and the cursor waits. On resume, events older than `DRIVE_SCRIPTS_HOOK_MAX_AGE_H`
  (24 h) are not delivered: the cursor jumps to the first event inside the window and
  the jump is recorded in the `settings` row `scripts_dispatch_gap`
  (`{from_seq, to_seq, at}`) shown in Admin › Scripts › Automation. While the stop switch
  is on, deliveries are still created (queued) and run on resume, except those past the
  age limit, which end `skipped` with reason `too_old` when claimed.
- **Hooks off, then on again** (review of #140): start from now, as a first start does,
  unless `DRIVE_SCRIPTS_HOOK_CATCH_UP=1` (docs/scripts-automation.md).
- **Delivery rows.** One per (subscription, event), `UNIQUE (subscription_id, event_id)`
  (idempotency per binding and event, since a subscription belongs to one binding and an
  `on` key is one event type).
- **Executor.** A loop in each replica (started from `JobRunner.Run`, `jobs.go:46`),
  woken by `NOTIFY drive_scripts` and a 5 s poll. Claim: oldest queued delivery whose
  `next_at <= now()` and whose binding has no running delivery, `FOR UPDATE SKIP LOCKED`
  (the `claimJob` pattern, `jobs.go:309-320`), backed by a partial unique index
  `(binding_id) WHERE state = 'running'`. Lease: `lease_until = now() + timeout + 30 s`.
  The run takes a slot without waiting (S-28).
- **Ordering.** Per binding, deliveries start in event `seq` order and never overlap. A
  delivery waiting for a retry does not hold later ones back. No order across bindings.
- **Retries.** Retryable outcomes: `unavailable`, `timeout`, `memory`, `crashed`, `lost`,
  `stopped` (the stop switch or a shutdown), `protocol`. They go back to `queued` with
  `next_at = now() + backoff(attempts)` (`jobs.go:364-371`: 10 s doubling, capped at 30
  min), up to `DRIVE_SCRIPTS_HOOK_ATTEMPTS` (8) and while the event is younger than 24 h.
  Everything else (`script_error`, `script_failed`, `forbidden`, `invalid`, `not_found`,
  `conflict`, `quota`) is dead at once: retrying the same event against the same state
  repeats it.
- **Dead letters.** `state = 'dead'`, admin event `script.delivery_dead` (no node).
  Admins retry (`queued`, `next_at = now()`, attempts kept) or skip (`skipped`, reason
  `admin`). Both are audited.
- **Reaper.** In the minute chores: running deliveries past `lease_until` are requeued
  (attempts kept), or dead past the attempt limit. Finished deliveries are deleted after
  `DRIVE_SCRIPTS_RUN_DAYS`.
- **Live checks.** At claim, the binding must be `on`, the script approved with the
  subscription's version or a later one, and the stop switch off; otherwise the delivery
  is `cancelled` (binding gone or script revoked) or left queued (stopped, paused).

Why a delivery table and not `jobs`: dead letters, admin retry, per-binding ordering and
idempotency need columns `jobs` does not have; the jobs runner's one-minute timeout
(`jobs.go:323`) and kinds list are not a fit either.

Cost if wrong: coalescing bursts (roadmap 05 §4.4) is not built; a burst of 200 commits
makes 200 runs, one at a time per binding. Coalescing can be added later as a state on the
delivery row.

### S-11. What an event must pass to reach a hook

Decided, at dispatch, in this order (first failure: no delivery row, except where noted):

1. The event has a node, and the subscription's bound folder is that node or above it
   (`node_paths`).
2. The binding is `on`, the script approved and not revoked, automation on.
3. Not self-caused: `client.cause.script_id` (new field, S-15) differs from the
   subscription's script, unless the hook says `reentrant = true`. Counted in
   `script_subscriptions.skipped_self`.
4. The script's identity can read the node now (`CanRead`, `admin.go:587`, as the
   webhook dispatcher checks the owner, `webhooks.go:247`; `includeTrashed` for
   `node.trashed`).
5. The `where` filter matches (S-12).
6. The chain depth allows it (S-15): otherwise a delivery row `skipped`, reason
   `chain_limit`, so the cut is visible.

At claim time 2 is checked again, and at run time every host call checks `live`
(`scripts_host.go:276-294`).

Why 4 matters: an event on an item the identity cannot read (a restricted subfolder) must
not cause anything; otherwise a hook's mere run would say "something happened in there".

### S-12. `where` filters

Decided: a table with any of these keys, all of which must match:

| Key | Value | Meaning |
|---|---|---|
| `under` | a path glob, same syntax as `binding:` scopes (`scriptdecl.go:391-409`) | the event's node is strictly below a folder whose path under the bound folder matches |
| `kind` | `folder`, `file`, `database` | the node's kind (`database`: a file whose name `IsDatabaseName`) |
| `extension` | list of 1–20 lower-case extensions without dots | the node's name ends in one |
| `tag` | a tag filter (`name`, `name:value`, `name:*`) | the node's effective tags match (read as the identity) |
| `via_link` | boolean | `data.via_link` present (`file.created` only) |
| `operations` | list of operation names | `database.committed` whose `data.operations` holds one |
| `names` | list of custom event names | not allowed (the key of `on` already names it) |

Compiled at parse time into a Go struct (`scriptdecl.Where`), stored as JSON in
`script_subscriptions.filter`, and evaluated in Go by the dispatcher (paths via
`node_paths`, tags via the effective-tags read already used by search filters). No SQL is
built from script text.

Cost if wrong: filters are evaluated per event per matching subscription; at 200 events a
pass this is a handful of queries.

### S-13. Schedules and the cron parser (D4)

Decided: no new dependency. `go.mod` has no cron package (checked). F2 writes
`api/internal/scriptdecl/cron.go` (about 200 lines): five fields (minute, hour,
day-of-month, month, day-of-week), each `*`, a number, `a-b`, `*/n`, `a-b/n`, or a comma
list of these; month names `jan`–`dec`, day names `sun`–`sat`, day 0 and 7 both Sunday;
day-of-month and day-of-week combine with OR when both are restricted (Vixie cron);
`@hourly`, `@daily`, `@weekly`, `@monthly`. Interface:

```go
type Cron struct{ /* bitsets */ }
func ParseCron(expr string) (*Cron, error)
func (c *Cron) Next(after time.Time, loc *time.Location) time.Time // strictly after, in loc's wall time
func MinInterval(c *Cron, loc *time.Location) time.Duration // over 2 years from 2026-01-01, up to 20,000 fires
```

The minimum interval (5 minutes) is checked at parse by `MinInterval`. `tz` is an IANA
name, default `UTC`; the binary embeds the zone database with `import _ "time/tzdata"` in
`scriptdecl` (standard library; the image may have no zoneinfo, assumption). A DST gap
skips the fire; a repeated hour fires once.

Firing: a chore every 15 s per replica claims due rows of `script_subscriptions`
(`kind = 'every'`, `next_at <= now()`, `FOR UPDATE SKIP LOCKED LIMIT 50`). For each: if
the binding has a queued or running delivery for this schedule, `missed_ticks += 1` (a
missed tick coalesces); otherwise insert a delivery with `tick_at = next_at` and the
missed count, reset `missed_ticks`. Then `next_at = Next(now) + jitter`, which also skips
every missed tick. Jitter is deterministic per subscription:
`sha256(subscription_id) mod min(60 s, interval / 10)`. One run at a time per binding
holds for schedules too (the executor's claim).

Cost if wrong: a parser bug fires at a wrong minute; `TestCronVectors` holds 60 vectors
from the crontab(5) manual's examples.

### S-14. Custom events: name, storage, visibility (D5)

Decided:

- **Name.** D5 writes `script.<script>.<name>`; D13's examples write
  `script.project.files_requested` from `request_files` and `script.project.file_classified`
  from `inbox_tagger`, so the middle part is a namespace shared by scripts of one
  repository, not a script name. A declaration says
  `events = { namespace = "project", emits = { files_requested = { webhook = false, about = "…" } } }`.
  The type is `script.<namespace>.<name>`; namespace `^[a-z][a-z0-9_]{0,29}$`, name
  `^[a-z][a-z0-9_]{0,39}$`. Built-in `script.*` types have two parts, custom ones three,
  so they never collide.
- **Who may use a namespace.** The first approved version that declares it claims it for
  its source (`scripts.source`, the repository); table `script_event_namespaces`. A
  version from another source that declares a claimed namespace cannot be approved
  (`409 conflict`, "the event namespace project belongs to pock-projects"). So a
  subscriber to `script.project.*` knows which repository's reviewed code emitted it.
- **Emitting.** `drive.events.emit(name, node, data)`: right `events.emit` with `name` in
  `only`; `node` inside the right's scope; identity must be able to write the node
  (`Can.Write` as the identity); in a click run, the person too (`Could`) unless
  `drive.write_beyond_caller`. Recorded as a write (intent and outcome), counted against
  the run's and the chain's writes.
- **Payload.** `data` is a table of at most 20 keys (`^[a-z0-9_]{1,40}$`), values: strings
  ≤ 200 characters, numbers, booleans, or lists of ≤ 50 of these; no nested tables;
  encoded size ≤ 4 KiB. Anything else is `invalid`.
- **The event row.** `EventIn{Type: "script.project.files_requested", NodeID: &node,
  Routine: false, Data: {"script_id", "binding_id", "name", "payload": data, "webhook":
  bool}}`, actor = the identity, `client.cause` as for any script write. It shows in the
  node's activity, the live stream (not routine) and the admin audit log, like other
  events.
- **Webhooks.** `skipsWebhooks` (`webhooks.go:285`) becomes `skipsWebhooks(typ, routine,
  webhook)`: for three-part `script.*` types, deliver only when `data.webhook` is true;
  the dispatcher's select adds `coalesce((data->>'webhook')::boolean, false)`.
- **Approval.** Each emitted name appears with its sentence; `webhook = true` adds
  "Announces <name> to webhooks outside the drive" (§7.1).
- **Subscribers** receive `ctx.event.payload` and `ctx.event.emitted_by = {script_id,
  source, path}`.

Why the namespace claim: without it a script from any approved repository could forge
another's events and make its hooks act.

Cost if wrong: a namespace per script would mean renaming D13's events; the claim table is
the only new rule.

### S-15. Chains, cause and budgets (D6)

Decided:

- **Chain row** `script_chains` (0101): `runs`, `writes`, `run_ms`, `max_depth`,
  `limited`, root kind (`click`, `event`, `schedule`) and root person or event.
- **Which chain a run joins.** A click (and an MCP run) starts a chain, depth 0. A hook
  run joins the chain of the event's cause when the event was caused by a script run
  (`client.cause.kind = 'script'`), at `cause.depth + 1`; otherwise it starts a chain at
  depth 0. A schedule tick starts a chain. A nested `actions.call` joins its caller's
  chain at the caller's depth + 1.
- **Cause.** `Cause` (`service.go:178-187`) gains `ScriptID *uuid.UUID` and
  `ChainID *uuid.UUID` (additive JSON fields `script_id`, `chain_id`); `Depth` is now set.
  `on_behalf_of` is the person for click chains and null for runs with no person.
- **Limits.** Depth ≤ 4 (depths 0–4; a run that would be depth 5 is refused), 20 runs, 200
  writes, 120 s of run time, per chain. Accounting, each one statement, across replicas:
  - start: `UPDATE script_chains SET runs = runs + 1, max_depth = greatest(max_depth, $d)
    WHERE id = $1 AND runs < 20 AND run_ms < 119000 RETURNING run_ms` (no row: refused);
  - each write, after the intent record: `UPDATE script_chains SET writes = writes + 1
    WHERE id = $1 AND writes < 200` (no row: the call fails `chain_limit`);
  - end: `run_ms += duration − time waiting in actions.call`.
  The run's timeout is `min(DRIVE_SCRIPTS_TIMEOUT_MS, 120 s − run_ms)`.
- **Outcome.** A run refused at start is recorded as a run row with `state = 'skipped'`
  and `error.code = 'chain_limit'`; a run stopped by a write limit ends `failed` with
  `chain_limit`. `script_chains.limited` records which limit, and the admin event
  `script.chain_limited` (no node) is written once per chain. Admin › Scripts › Chains
  lists limited chains first. `runFailure` (`scripts_run.go:344`) gains
  `chain_limit: "the action set off more work than one action may"`.
- **Self-reaction.** S-11 rule 3.
- **Previews** count the same limits in memory and write no chain row.

Cost if wrong: one extra statement per write; the limits are constants in `scriptapi`.

### S-16. `drive.actions.call` (D7)

Decided:

- **Signature.** `drive.actions.call(script, action, input, opts)` →
  `{ result = …, run = "<id>", withheld = bool }`. `script` is `[<source>:]<path>`
  (source defaults to the caller's own), e.g. `"scripts/request_files.lua"`; `opts.folder`
  is the folder to run it on (default: `ctx.folder.id` for clicks, the bound folder for
  hooks and schedules). Right `actions.call`, qualifier `<source>:<path>#<action>`
  (normalised with the source), scope `Target` on `opts.folder`.
- **Target binding.** The nearest binding of the target script at or above the folder
  (`boundScripts`, `scripts_run.go:59`, nearest first); `where` must admit the folder.
  None: `not_found`.
- **Gate.** In a click chain, the target action's `run` rule must admit the original
  person on that folder and the target's bound folder (`gateFor` + `admits`,
  `scripts_run.go:105-137`), and `tokenCovers` applies. In a run with no person, the
  target's `run` rule must say `automations = true` (a new field of `Rule`): both sides
  consent. Refused: `forbidden` "this action may not be run from here".
- **Input.** Validated by the target's form or steps exactly as a click
  (`ValidateAction`, S-20), including folder and people checks as the person; no person:
  folder fields must be inside the target's binding.
- **Execution.** Synchronous: the caller's worker waits on the host call. The target runs
  in its own worker, which takes a run slot of its own (§16, superseding "it takes no
  slot"): with a person as a click waits for one, with none as a delivery takes one. The
  target's deadline is the caller's remaining time. A nested run may not itself call
  `drive.actions.call` (`forbidden`), so a chain holds at most two live workers at once,
  and a replica never more than `DRIVE_SCRIPTS_SLOTS`.
- **Records.** The target gets its own `script_runs` row: `trigger = 'call'` (the root's trigger is on the chain),
  `parent_run_id` = the caller's run, same `caller_id` (the person or null), same chain at
  depth + 1, and its own `script.run_started` on the folder (trigger `call`). R2 holds for
  it: the person and admins read it.
- **Visibility.** If the target run is withheld (its version holds a beyond right), the
  caller run becomes withheld too (`result_private = true` is set on the caller's row at
  that moment), and the caller receives `{ result = nil, withheld = true }`. A failed target
  raises in the caller the error the person would read (`forCaller` of a non-admin starter,
  `scripts_run.go:371-407`): a code from `runFailure` and, only for `script_failed` of a
  non-withheld run, `std.fail`'s message. So a caller never learns more than the person.
- **Preview.** In a preview the target runs in preview too; its plan items are merged into
  the caller's plan with `via = "<path>#<action>"`.

Why one nesting level: memory. The pod math already does not fit at the hard caps
(`docs/scripts.md:89-110`); two workers per slot is the most this spec adds.

Cost if wrong: deeper composition must go through events (which are asynchronous) until
nesting is widened.

### S-17. MCP tools (D7)

Decided: `api/internal/mcpserver/scripts.go` registers two tools when `s.Scripts != nil`
at `Handler` construction (`mcp.go:27-37`); otherwise they do not exist.

```jsonc
// script_actions
{ "name": "script_actions",
  "description": "Actions that scripts add to a folder and that you may run there, with the input each takes …",
  "inputSchema": { "type": "object", "required": ["folder_id"], "additionalProperties": false,
    "properties": { "folder_id": { "type": "string", "description": "Folder id, URI or /path" } } } }
// result
{ "actions": [ { "binding_id": "…", "action": "create_project", "label": "Create project",
    "script": "pock-projects:scripts/create_project.lua", "title": "Projects",
    "can_run": true, "preview": "available" | "withheld" | "none",
    "steps": [ { "title": "The project", "fields": ["name", "kind"], "when": null } ],
    "input_schema": { /* JSON Schema 2020-12 of the whole input, from the fields */ } } ] }

// run_script_action
{ "name": "run_script_action",
  "inputSchema": { "type": "object", "required": ["folder_id", "binding_id", "action"], "additionalProperties": false,
    "properties": { "folder_id": {"type": "string"}, "binding_id": {"type": "string"}, "action": {"type": "string"},
      "input": {"type": "object"}, "preview": {"type": "boolean", "default": false},
      "request_id": {"type": "string", "maxLength": 100} } } }
// result: the run as the person reads it (forCaller), compacted
{ "run_id": "…", "state": "succeeded", "result": { … } | null, "withheld": false,
  "error": { "code": "…", "message": "…" } | null, "plan": { … } | null,
  "revealed": [ { "id": "…", "name": "…", "uri": "…", "kind": "folder" | "link", "url": "…" } ] }
```

Field to JSON Schema: `text`/`textarea` → string (`maxLength`, `pattern`); `number` →
number or integer (`minimum`, `maximum`); `select` → string `enum`; `checkbox` → boolean;
`date` → string `format: date` (`minimum` via description); `people` → array of uuid
strings (`maxItems`); `folder` → string; `address` → object (§7.2); `tags` → array of
strings. A conditional step's fields are listed with "only when kind is tower" in their
descriptions; the server decides (S-20). Same gate, slot, per-person lock, records and
events as a click (channel `mcp`). Read-only tokens run nothing (`scriptCaller`,
`scripts_run.go:158`). Documented in `docs/guide-mcp.md` (`TestEveryToolIsDocumented`,
`mcpserver/docs_test.go:20`, must see the tools: its handler is built with scripts on).

### S-18. The store (D8)

Decided: table `script_store (binding_id, key, value jsonb, size, updated_by_run,
updated_at)`, primary key `(binding_id, key)`, cascade on binding delete. Limits per
binding: 128 keys, 256 KiB total of encoded values, 64 KiB per value, key
`^[A-Za-z0-9_.:/-]{1,100}$`. `set` takes `pg_advisory_xact_lock(hashtextextended('script-store:'||binding, 0))`,
then sums and counts, then upserts; over a limit: `quota`. Right `store`, scope `binding`
only. In a click run, `set` and `delete` need the person to have `Can.Write` on the bound
folder (or `drive.write_beyond_caller`); `get` and `list` need nothing more than the run.
No events. Writes are recorded on the run like any write. Admins read and clear it:
`GET /admin/script-bindings/{id}/store`, `DELETE /admin/script-bindings/{id}/store/{key}`.

Why "write on the bound folder": the store is a hidden file in the bound folder in all but
name; the people who may leave something for later runs are those who could leave a file
there. Cost if wrong: a viewer-run script cannot remember things; it can use a database.

### S-19. Preview (D9)

Decided:

- **Request.** `POST …/runs` with `"preview": true` (HTTP and MCP). A preview is a run:
  the same gate, token check, input validation, per-person lock, slot wait and one-answer
  refusal (R4), a `script_runs` row with `dry_run = true` (column exists,
  `0100_scripts.sql:109`), read by the person and admins only (R2). `request_id` is ignored
  (a preview never replays or blocks the real run).
- **No event.** A preview writes no `script.run_started`: it changes nothing, and R1 says
  reads leave no trace. (`TestScriptsPreviewLeavesNoEvent`.)
- **Writes.** Every `Write` op has a `plan` function, called instead of `do` in a
  preview. `plan` runs every check `do` would (rights, scope, identity access, the person
  rule, names, hidden-name conflicts, quotas it can know) and then records a `PlanItem`.
  It never writes. The pipeline, not the handler, decides which function runs.
- **Placeholders.** A planned item's id is `"plan:<seq>"`, `seq` being the call's
  sequence number. Every op that takes an item id accepts a placeholder in a preview (and
  refuses it as `invalid` in a real run). Reads: `drive.nodes.get(placeholder)` returns the
  planned shape (`{id = "plan:3", name, kind, parent_id, path, planned = true}`);
  `drive.nodes.list(placeholder)` returns its planned children; `drive.nodes.find` walks
  through planned folders. Reads of real items return the drive as it is: a planned
  rename, move or trash of a real item is not reflected (documented). `drive.store.get`
  returns a value planned earlier in the run. `drive.files.text`, `drive.files.versions`,
  `drive.db.query` and `drive.tags.suggest` of a placeholder are `invalid` ("a planned
  item has no content yet"). `drive.db.run` on a planned database checks the operation is
  among the planned operations.
- **The answer.** The run record carries `plan`:
  `{ items: [PlanItem], counts: {"drive.folders.ensure": 6, "drive.db.create": 1}, sentence: "This will create 6 folders and a database." }`,
  `PlanItem = {seq, op, summary, target: {id, name, path}, result: "plan:3" | null, via?}`.
  `summary` is built by the op's plan function from its arguments ("Create folder
  “Inbox” in “Avengers Tower”").
- **Withheld.** If the version holds `drive.read_beyond_caller`, the person gets
  `plan: null, plan_withheld: true` (admins see the plan). With
  `drive.write_beyond_caller` alone the plan is shown: every planned item is under a
  folder the person can see (rule 2), and what it says comes from the person's own reads,
  their input and the "name taken" bit the approval already concedes; `WriteBeyondTrust`
  says so (§7.1).
- **Not a cheaper oracle.** A preview reads exactly what the real run would, under the
  same rules, costs the same slot and lock, and is recorded for admins.

Cost if wrong: a plan function that drifts from its `do` shows a wrong preview;
`TestScriptsPreviewMatchesRun` runs every example's actions in preview then for real and
compares the plan with the run's `writes`.

### S-20. Wizards: steps, fields, validation (D10)

Decided:

- **Declaration.** An action has either `form` (one untitled step, as today) or `steps`
  (1 to 10), not both. A step: `{ title (≤ 60), description? (≤ 300), fields (1–20), when? }`.
  At most 40 fields per action (`maxFields`, `scriptdecl.go:132`), names unique across
  steps. `when = { field = "kind", is = "tower" }`, or `is_not`, or `any_of = {…}`, or
  `checked = true` for a checkbox; `field` must be in an earlier step. No code runs between
  steps.
- **Field types** (renamed from the groundwork; nothing shipped): `text`, `textarea`,
  `number`, `select` (was `choice`), `checkbox` (was `boolean`), `date`, `people`,
  `folder`, `address`, `tags`. Options per type in §7.2.
- **Server validation.** `scriptdecl.ValidateAction(a Action, raw json.RawMessage) (*Input, []Problem)`
  replaces `ValidateInput` (`review.go:339`): active steps are computed from `when`,
  values of inactive steps are dropped, unknown names refused, every active field typed
  and bounded. Then, in `core`, `checkInputRefs` re-resolves references as the person:
  folders (as today, `scripts_run.go:533-549`), people (each id an active, non-service
  user, `≤ max`), tags (syntax by `tags_syntax.go`; `prefix` if set). The browser's checks
  are hints only.
- **Per-step check.** `POST /nodes/{id}/actions/{binding}/{action}/validate
  {input, step}` runs the same validation up to `step`, with no script code, no run row,
  no slot, no event; answers `200 {ok, problems: [], active_steps}`. The gate applies.
- **The address field** stores
  `{ label, line1, line2?, locality, region?, postcode?, country, lat, lon, pin_source }`
  where `country` is ISO 3166-1 alpha-2, `pin_source` is `geocoder:nominatim` or `manual`:
  the same parts the project seed takes (`pock-projects/seed/seed.json`: `line1`,
  `locality`, `region`, `postcode`, `country`, `lat`, `lon`, `pin_source`). The web app
  searches through the drive's `GET /api/v1/geocode` (`routes.go:123`, Nominatim,
  search on Enter only, `geocode/geocode.go:1-5`); its `Result` gains an optional
  `address` (house number + road, suburb/city/town/village, state, postcode, country code)
  from Nominatim's `addressdetails=1`, additive. The pin is draggable on `GeoMap`.
- **Last screen** is the preview (S-19) with Confirm.

Why drop inactive values: the browser keeps answers when someone goes back and changes
`kind`; refusing them would make the wizard fail for a reason the person can't see.

### S-21. Placement and the web app (D11)

Decided: placements stay `toolbar`, `new_menu`, `folder_menu`, `item_menu` (the row menu)
(`scriptdecl.go:416`). The folder's actions are fetched once per open folder
(`GET /nodes/{id}/actions`); `toolbar`, `new_menu` and `folder_menu` render from that.
`item_menu` actions are fetched when a row's menu opens (`GET /nodes/{row}/actions`) since
the gate is evaluated on the row's item. The run modal is described in §8 F4.

### S-22. Move and trash (D12)

Decided:

- `drive.nodes.move(id, folder)`: both `id` and `folder` inside a `drive.move` scope;
  `id` must not be the bound folder; the moved item's new path must also be in scope. The
  identity does it through `Service.Update` with `ParentID` (`nodes.go:502-512`), so
  generated items (`ErrGeneratedTransfer`), sealed items, held items
  (`checkHoldMove`, `holds.go:186`) and managed files refuse as for a person. In a click
  run, the person must be able to see both (read rule) and could move it themselves:
  `Can.Write` on the item and `Can.Upload` on the destination, loaded as the person, unless
  `drive.write_beyond_caller`. A name taken at the destination (visible or hidden) is
  `conflict` "the name X is taken there", one outcome (no rename option in v1).
- `drive.nodes.trash(id)`: `drive.trash` scope; through `Service.Trash` (`nodes.go:702`),
  so `checkUnsealedTree`, `checkHold`, `guardManagedTree` and `guardProtectedTree` apply
  (`nodes.go:711-737`). Click run: the person needs `Can.Delete` (unless beyond). Trashing
  a folder trashes what is inside it, including items the person cannot see, exactly as
  when they trash it themselves.
- No operation restores, empties or purges. There is no permanent delete for scripts.
- The mass-delete guard (`guard.go`) counts the identity's trashes like anyone's and can
  pause its writes; that is the backstop for a runaway trash.

### S-23. `time` has a fixed clock

Decided: `time.now()` returns the run's start time (`ctx.run.started_at`, RFC 3339 UTC
with `Z`, second precision), the same value for the whole run. `time.add(t, {days,
hours, minutes, seconds})` and `time.format(t, layout, tz?)` (strftime subset: `%Y %m %d
%H %M %S %a %b %j %%`) are pure and run in the worker. `time.parse(s)` accepts RFC 3339.

Why: a ticking clock would let a script time its own host calls, whose duration can depend
on items hidden from the person, and write the result where others see it. The start
time is already observable ("when", R3).

### S-24. `run.reveal` covers what the run made

Decided: `run.reveal(id)` accepts ids of folders, files, databases and links this run
made (`h.created`, extended), at most 20 (`maxRevealed`, `scripts_host.go:840`). At the
end of a successful run each is loaded as the person and kept only if they can read it
(for a link: its item). Revealed links carry their `url`. In runs with no person: `invalid`
"there is no one to show it to".

Why links: `request_files` must give the person the upload address even when its run is
withheld (a beyond right); revealing an address to an item the person can see is the same
trust as revealing the item.

### S-25. Search and tag suggestions run as the person

Decided: in a click run, `drive.search` calls `Service.Search` (`search.go:248`) as the
person with `NoEvent: true` (`search.go:168-170`), then keeps only results the identity
can read, inside the bound folder and the `search` right's scope, whose folders from the
binding down the person can read (`callerReads`, `scripts_host.go:447`). `hidden`,
`capped` and `total` are not returned. `drive.tags.suggest` calls `SuggestTags`
(`tags_vocab.go:918`) as the person after the item check. With no person (or with
`drive.read_beyond_caller`), both run as the identity.

Why the person and not the identity: then the answer is at most what the person could get
from the drive themselves, so no count or score can carry a hidden item's influence.

### S-26. Links the script made

Decided: `drive.links.list(id)` and `drive.links.revoke(link_id)` see only links created
by this script's identity; `revoke` of another link is `not_found`. `create` takes
`{mode, expires_at?, max_uses?, message?}`; no passwords (a password would sit in a
script, a log or a form). Both `list` and `revoke` need `links.create` (any mode) on the
item.

### S-27. `drive.db.create` installs operations in the same transaction

Decided: `DBCreateIn` (`databases_api.go:1132-1141`) gains `Operations []DBOperationIn`,
validated as `SetDatabaseStatements` does (`databases_api.go:731`) and written in the
create's transaction. Also on the HTTP create route (documented in `docs/databases.md`).

Why: create-then-register would leave a database without operations when the second
step fails; the project format's README already expects this (roadmap 07 D4).

Cost if wrong: if the change proves invasive, the fallback is two steps recorded as one
write with `created` set, and the run fails if the second step fails.

### S-28. Automation shares slots but never the last one

Decided: automation runs take a slot only if one is free (no wait), and at most
`DRIVE_SCRIPTS_AUTOMATION_SLOTS` (default 1, at most slots − 1) per replica. With
`DRIVE_SCRIPTS_SLOTS=1` automation stays off and `/api/v1/config` says
`scripts_automation_off: "needs DRIVE_SCRIPTS_SLOTS of 2 or more"`.

Why: R4. A click's wait (2 s, `core/scripts.go:75`) then meets at worst one fewer slot, coarse
capacity like any heavy use.

### S-29. The run event for every trigger

Decided: `script.run_started` (`scripts_run.go:712-715`) gains one key, `trigger`
(`click`, `event`, `schedule`, `call`), so its exact key set is
`{run, script_id, version, action, binding_id, trigger}` for every run. `action` holds
the entry name (an action, an event type, a schedule name). Node: the item clicked
(clicks), the event's node (hooks), the bound folder (schedules), the folder passed
(calls). Actor: the person, or the identity when there is none. Routine, as today.
Previews write none.

### S-30. Risk levels

Decided (`RiskOf`, `review.go:113`, rewritten from `Rights`): **high** for a `node:`
scope, `drive.move`, `drive.trash`, `drive.read_beyond_caller` with any write right, or
more than 20 actions; **medium** for `db.*`, `links.create`, `actions.call`,
`drive.read_beyond_caller`, `drive.write_beyond_caller`, or any `on`/`every` entry ("runs
on its own, without anyone clicking"); **low** otherwise. The reason names the first rule
that applies.

### S-31. Notifications subscribe is left out

Decided: no `notify.*` op in the table, not even behind a capability check. A stub that
cannot be exercised cannot be covered by the harness (S-02), and the notifications PR is
not on this branch. Seam: §10.

### S-32. The handover example records through an existing operation

Decided: `handover` records the handover with the manifest's existing `add_reference`
(`pock-projects/operations/registry.json`), one call per delivered file, `role =
"handover"`, pinned to the file's version and SHA-256 (from `drive.nodes.get`'s `version`
field). No change to the format's schema or registry.

### S-33. Costs against the run budget

Decided: the host keeps a weighted budget of 500 units a run (the runner's frame count,
`MaxCalls`, stays as a backstop). Costs: 1 for most ops; `drive.nodes.list` 2,
`drive.files.text` 2, `drive.tags.suggest` 3, `drive.search` 5, `drive.db.query` 5,
`drive.actions.call` 10. Writes also count 1 each against the 100 writes a run and the
chain's 200.

## 4. Security model for v2

The groundwork's rules hold unchanged (`docs/scripts.md:209-246`):

- **R1.** Reads leave no trace.
- **R2.** A run is read only by the person who ran it and by admins.
- **R3.** Others observe who, which action, where and when, plus the writes allowed to them.
- **R4.** A refusal is not a signal.

In click runs the caller rule still holds:

- reads intersect what the person can read;
- writes go only where the person could write;
- the two beyond rights lift these and withhold the run.

This section says how each new capability keeps those rules.

### 4.1 Per capability

| Capability | What an observer could learn | Rule that prevents a leak | Harness |
|---|---|---|---|
| `drive.nodes.get/list/find` (renamed) | as today | as today (`target`, `callerSees`, `callerReads`) | existing probes, renamed |
| `drive.files.text`, `drive.files.versions` | a hidden file's content, or that it changed | `Target` + `Intersect`: the person must read the item and every folder from the binding down. Calls `Service.Text` (`nodes.go:1349`) and `Versions` (`nodes.go:1097`) as the identity, after the person check. `Text` writes `file.previewed` with `emitNow`, which is already suppressed for script actors (`service.go:275`). | probe `files.text` on Hidden: the result must not depend on the hidden content |
| `drive.search` | that a hidden item matches, through results, counts or ranking | S-25: runs as the person with `NoEvent`, filtered, with no counts | probe `search` for a term only in Hidden |
| `drive.tags.list`, `drive.tags.suggest` | a hidden item's tags; the vocabulary learned from hidden items | the item rule; `suggest` runs as the person (S-25) | probes on Hidden; suggest compared across worlds |
| `drive.db.describe/query` | rows of a database the person cannot read | the item rule (`dbTarget`, `scripts_host.go:880`) | probe `db.query` on a hidden database |
| `drive.nodes.move` | a hidden item's existence, by a move that succeeds or fails | both items must pass the person's read and "could" checks before the drive is asked; a name taken at the destination is one `conflict`, whether the taken item is visible or not (the `ensureChild` rule 1 reasoning, `docs/scripts.md:486-491`) | control: a move by a viewer's run is refused; a move by an editor's run is seen by the viewer |
| `drive.nodes.rename` | as move | as move; the name check is on the same folder | control |
| `drive.nodes.trash` | that a hidden folder holds things, through the size of the trash | trash of a folder the person may delete takes hidden children, as their own trash does; the `node.trashed` event and its counts are what a person's own trash shows | control |
| `drive.tags.add/remove` | — (writes) | `Could` (Write on the item), and `mayWriteTag` as the identity, `ApplyTags` with `Strict` | control: tagging Open is seen by the viewer |
| `drive.links.create` | a link to something hidden | `Target` + `Could`: the person must hold `Can.Share` on the item, unless write-beyond; the link is the identity's own | control |
| `drive.events.emit` | a hidden fact carried in a payload to subscribers and webhooks | `Could` on the node (the person can write it); the payload is built by the script from what it read, and the reads were already cut to the person; ids in a payload are checked again on delivery (4.2) | control: an emit on Open is seen by the SSE observer; probe: emit's payload must not differ across worlds |
| `drive.store.set/get` | something one person's run read, shown later to another person | in a click run, `set` needs the person's Write on the bound folder, so the reader of the value is another member who could have read the same writer's file. **This is a residual risk**: what the writer's run read is what the writer could read, which may include items in subfolders that a second member cannot read. Mitigations: the approval sentence; admins can read the store. See §4.4. | control: the viewer's own run reads a store written by the manager's run; probe: a run that stores a hidden-derived value is detected across worlds unless store is in the `niOpWhy` list (it is not) |
| `drive.actions.call` | the target's withheld result | the target's privacy propagates to the caller (S-16); failures are re-coded to what the person reads | probe: the caller's result across worlds |
| preview (`preview: true`) | a planned item's existence or name that the real run would withhold | reads are the same as a real run; `read_beyond_caller` withholds the plan; no event (R1) | every probe is also run as a preview; a plan that differs across worlds fails |
| `script.run_started` with `trigger` | — | key set fixed (S-29) | `niEventTypes` |
| MCP tools | as HTTP | the same `RunScriptAction`, the same `forCaller` | new observer channel: MCP `run_script_action` |
| hooks and schedules | that something happened in a place the observer cannot see (a run started, a write) | S-11 rule 4: no delivery unless the identity reads the node. No person, so no caller rule: see 4.2 | automation worlds (4.3) |

### 4.2 Runs with no person

A hook or schedule run has nobody whose view could narrow it. Four things take the place of the caller rule.

1. **The identity's reach is fixed by the binding.** The identity holds one grant: the
   bound folder, at the role its rights need (S-07). That grant was checked against the
   binder's own access (S-05). Restricted subfolders inside the bound folder stay hidden
   from it, as they would from any member at that role. A no-person run therefore
   reaches what a plain member at that role reaches, and nothing more.
2. **Where it writes, members of the bound folder see.**
   - Writes go only inside the right's scope.
   - In folders the identity reads, so the members of the bound folder (who hold the
     same inherited grant or better) see what it wrote.
   - A write into a restricted subfolder needs the identity to have been granted access
     there. Today only an admin can arrange that, by binding the script at that subfolder.
3. **Its run records are admins' only.**
   - `caller_id` is null, so `forCaller` returns the run only to admins (`scripts_run.go:371-407`).
   - `GetScriptRun` also needs a caller id match. `caller_id IS NULL` never matches a person.
4. **Its event data is cut on delivery.** A hook receives the event's data through a
   per-type allow-list (§6.3). Ids in the data are replaced by null unless the identity
   can read them. So a hook never learns of an item the identity cannot read, even when
   the event mentions one, for example the old parent of a move out of a restricted folder.

The approval screen says this in the automation sentence, `AutomationTrust` (§7.1):

> "Runs on its own, without anyone clicking: each run acts only as itself through one folder
> it is attached to, sees what a member of that folder sees there, and anything it writes
> there is visible to that folder's members. Whoever's change sets it off steers it (the
> items and names it is given, when and how often it runs), and that includes people using
> a share link, who need not be signed in; it acts with its own rights, not theirs."

(Fix 1, review B: the earlier wording held for one binding only, and left out who steers
a hook. With a write right it is followed by `AutomationWriteTrust`, and `WriteGuarantee`,
"When someone runs it…", is shown only for scripts with actions.)

Rated at least medium (S-30).

**Hooks in a click chain.** A click causes an event, and the event triggers a hook. The
hook runs with no person: its `on_behalf_of` is null. It does not run as the clicker.
Neither the hook's records nor its writes are shown to the clicker beyond what the folder
shows everyone. The clicker's run record lists only its own writes.

### 4.3 Harness extension (all in `e2e/`, built on `scripts_noninterference_test.go`)

**Registration refactor (F0).** `niRoutes`, the probe list and the control list become
registries. Teams add to them from their own files without editing shared literals:

- `niRegisterRoute(path, niRoute)`
- `niRegisterProbe(niProbe{Op, Lua, Why})`
- `niRegisterControl(niControl{Op, Lua, Observer, Detect})`
- `niRegisterEventType(type)`

Each team registers with `func init()` in:

- `scripts_ni_ops_test.go` (F1)
- `scripts_ni_automation_test.go` (F2)
- `scripts_ni_calls_test.go` (F3)

The existing literals move into `scripts_ni_base_test.go` (F0).

**New coverage test.** `TestScriptsNonInterferenceCoversEveryOperation` (S-02) compares
the registered probes and controls with `scriptapi.Ops`. It skips handlers that are still
stubs.

**Preview.** Each probe also runs with `preview: true`. The response, minus run ids and
times, must be identical across the two worlds.

**Automation worlds.**

- In world A a manager uploads into Hidden; world B has no upload. A `file.created` hook
  bound at the root (the identity has no grant on Hidden) must produce no run, delivery,
  event or write in either world. All observers must see the same thing.
- Control: an upload into Open must be seen (a run row for admins, and the hook's write
  seen by the viewer). This proves the probe can see a difference.
- Same pattern for a schedule run: its writes must not differ across worlds.

**New observers.**

- MCP: the viewer's `script_actions` and `run_script_action` answers.
- The viewer's own run that reads `drive.store`.
- The admin list `GET /admin/scripts/automation` counts only as an admin observer. It is
  not compared across worlds.

**R4 for automation.** `TestScriptsAutomationLeavesAClickSlot`:

- Fill the automation slots with hooks that sleep.
- A click still starts within the 2 s wait.
- With every slot full of clicks, a hook does not start: it waits queued, and is not
  refused.

### 4.4 Residual risks (stated plainly)

1. **The store carries reads between people** (D8 accepts this).
   - A manager's run may store a summary of items in a restricted subfolder. A member's run
     may later return that summary to the member.
   - The approval sentence names it, and the right is a separate grant.
   - Mitigations not taken: a per-person store, or withholding any run that reads
     the store.
2. **Custom events carry what a script decided to say.**
   - A click-run emit happens only where the person can write, and its payload comes from
     reads already cut to that person.
   - A hook's emit has no person. It can announce, in the bound folder, a fact about any
     item the identity reads. That is the same reach as a write.
3. **Timing.**
   - `time.now` is fixed per run (S-23). Even so, a run's total duration is visible to the
     person, and to admins in run records.
   - The duration can depend on hidden items, as today. This is the groundwork's accepted
     residual (`docs/scripts.md`, "known gaps").
4. **Trash takes hidden children.** This is by design (D12: like the person's own trash),
   and the mass-delete guard is the backstop.
5. **Binder check granularity.**
   - The binder check (S-05) is on the bound folder only. A right scoped to `binding:*/Team`
     is checked against the binder's access at the bound folder, not at Team.
   - The identity cannot reach further than its one grant there, so the scope only
     narrows. But a binder who lacks access to a restricted Team can still bind a script
     whose identity also lacks it. That is harmless: neither reaches it.
6. **Admin override.** An override binding gives the identity reach that the admin has only
   through the override. It is recorded and shown in the bindings list as "bound with
   override".
7. **Withholding the person's own errors.** A beyond-right run hides its message from the
   person. A support flow needs an admin.

## 5. Data model

All migrations follow these rules:

- additive only;
- the first statement is `SET LOCAL lock_timeout = '5s';`;
- foreign keys only to tables that exist by then;
- nothing is read while the feature is off.

Numbers are fixed per workstream. Nobody takes another team's number.

| Number | Owner | Contents |
|---|---|---|
| 0101 | F0 | `script_grants.only_values`; `script_bindings.bound_with_override`, `paused_reason_code`; `script_chains`; `script_runs` columns; trigger `call` |
| 0102 | F1 | `script_store` |
| 0103 | F2 | `script_event_namespaces`, `script_subscriptions`, `script_deliveries` |
| 0104–0109 | unassigned | reserved for follow-up fixes; take the next free number and say so in the PR |

```sql
-- 0101_scripts_v2.sql (F0)
SET LOCAL lock_timeout = '5s';
ALTER TABLE script_grants   ADD COLUMN only_values text[] NOT NULL DEFAULT '{}';
ALTER TABLE script_bindings ADD COLUMN bound_with_override boolean NOT NULL DEFAULT false;

CREATE TABLE script_chains (
    id          uuid PRIMARY KEY,
    root_kind   text NOT NULL CHECK (root_kind IN ('click', 'event', 'schedule')),
    root_run_id uuid,                          -- set after the root run row exists
    person_id   uuid REFERENCES users(id),     -- null for runs with no person
    event_id    bigint,                        -- the event that started it (hooks)
    runs        int NOT NULL DEFAULT 0,
    writes      int NOT NULL DEFAULT 0,
    run_ms      int NOT NULL DEFAULT 0,
    max_depth   int NOT NULL DEFAULT 0,
    limited     text CHECK (limited IN ('depth', 'runs', 'writes', 'time')),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX script_chains_created ON script_chains (created_at DESC);
CREATE INDEX script_chains_limited ON script_chains (created_at DESC) WHERE limited IS NOT NULL;

ALTER TABLE script_runs ADD COLUMN chain_id       uuid REFERENCES script_chains(id) ON DELETE SET NULL;
ALTER TABLE script_runs ADD COLUMN parent_run_id  uuid REFERENCES script_runs(id) ON DELETE SET NULL;
ALTER TABLE script_runs ADD COLUMN cause_event_id bigint;
ALTER TABLE script_runs ADD COLUMN delivery_id    uuid;  -- no FK: script_deliveries is 0103
ALTER TABLE script_runs ADD COLUMN plan           jsonb;
CREATE INDEX script_runs_chain ON script_runs (chain_id) WHERE chain_id IS NOT NULL;
-- 'call' joins the triggers: drop and re-add the CHECK by name.
ALTER TABLE script_runs DROP CONSTRAINT script_runs_trigger_check;
ALTER TABLE script_runs ADD CONSTRAINT script_runs_trigger_check
    CHECK (trigger IN ('click', 'event', 'schedule', 'call', 'wizard', 'migration', 'reconcile')) NOT VALID;
ALTER TABLE script_runs VALIDATE CONSTRAINT script_runs_trigger_check;
```

Notes on 0101:

- The generated constraint name `script_runs_trigger_check` is an assumption (Postgres's
  default for a column CHECK). F0 checks it with `\d script_runs` against a migrated test
  database before relying on it.
- A run with `trigger = 'call'` is a nested `actions.call`. The root's trigger is on the
  chain.
- `script_chains.root_kind` holds a click chain started over MCP as `click`. The channel
  goes in the run's `counts`.

```sql
-- 0102_script_store.sql (F1)
SET LOCAL lock_timeout = '5s';
CREATE TABLE script_store (
    binding_id     uuid NOT NULL REFERENCES script_bindings(id) ON DELETE CASCADE,
    key            text NOT NULL CHECK (key ~ '^[A-Za-z0-9_.:/-]{1,100}$'),
    value          jsonb NOT NULL,
    size           int NOT NULL CHECK (size BETWEEN 1 AND 65536),
    updated_by_run uuid REFERENCES script_runs(id) ON DELETE SET NULL,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (binding_id, key)
);
```

```sql
-- 0103_script_automation.sql (F2)
SET LOCAL lock_timeout = '5s';
CREATE TABLE script_event_namespaces (
    namespace  text PRIMARY KEY CHECK (namespace ~ '^[a-z][a-z0-9_]{0,29}$'),
    source     text NOT NULL,
    claimed_by uuid REFERENCES users(id),
    claimed_at timestamptz NOT NULL DEFAULT now()
);

-- One row per binding and hook or schedule of the version the binding runs,
-- rebuilt on approve, bind, unbind, pause and resume (syncSubscriptions).
CREATE TABLE script_subscriptions (
    id           uuid PRIMARY KEY,
    binding_id   uuid NOT NULL REFERENCES script_bindings(id) ON DELETE CASCADE,
    version_id   uuid NOT NULL REFERENCES script_versions(id),
    kind         text NOT NULL CHECK (kind IN ('on', 'every')),
    name         text NOT NULL,                 -- the event type, or the schedule's name
    event_type   text,                          -- kind 'on'
    filter       jsonb NOT NULL DEFAULT '{}',   -- compiled where (S-12)
    reentrant    boolean NOT NULL DEFAULT false,
    cron         text,                          -- kind 'every'
    tz           text,
    next_at      timestamptz,
    missed_ticks int NOT NULL DEFAULT 0,
    skipped_self bigint NOT NULL DEFAULT 0,
    skipped_paused bigint NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (binding_id, kind, name),
    CHECK ((kind = 'on') = (event_type IS NOT NULL)),
    CHECK ((kind = 'every') = (cron IS NOT NULL AND tz IS NOT NULL))
);
CREATE INDEX script_subscriptions_type ON script_subscriptions (event_type) WHERE kind = 'on';
CREATE INDEX script_subscriptions_due  ON script_subscriptions (next_at)    WHERE kind = 'every';

CREATE TABLE script_deliveries (
    id              uuid PRIMARY KEY,
    subscription_id uuid NOT NULL REFERENCES script_subscriptions(id) ON DELETE CASCADE,
    binding_id      uuid NOT NULL REFERENCES script_bindings(id) ON DELETE CASCADE,
    event_id        bigint,                     -- hooks
    event_seq       bigint,                     -- ordering per binding
    tick_at         timestamptz,                -- schedules
    missed_ticks    int NOT NULL DEFAULT 0,
    chain_id        uuid REFERENCES script_chains(id) ON DELETE SET NULL,
    depth           int NOT NULL DEFAULT 0,
    state           text NOT NULL DEFAULT 'queued'
                    CHECK (state IN ('queued', 'running', 'succeeded', 'dead', 'skipped', 'cancelled')),
    reason          text,                       -- skipped/cancelled: chain_limit, too_old, admin, binding_gone
    attempts        int NOT NULL DEFAULT 0,
    next_at         timestamptz NOT NULL DEFAULT now(),
    lease_owner     text,
    lease_until     timestamptz,
    last_run_id     uuid REFERENCES script_runs(id) ON DELETE SET NULL,
    last_error      jsonb,
    created_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz,
    UNIQUE (subscription_id, event_id),
    UNIQUE (subscription_id, tick_at),
    CHECK ((event_id IS NULL) <> (tick_at IS NULL))
);
CREATE INDEX script_deliveries_claim ON script_deliveries (next_at, event_seq) WHERE state = 'queued';
CREATE UNIQUE INDEX script_deliveries_one_running ON script_deliveries (binding_id) WHERE state = 'running';
CREATE INDEX script_deliveries_dead ON script_deliveries (created_at DESC) WHERE state = 'dead';
CREATE INDEX script_deliveries_binding ON script_deliveries (binding_id, created_at DESC);
```

How the tables are used:

- **`outbox_cursors` row `scripts`.** Inserted by the dispatcher, not the migration (S-10).
- **Gap record.** Stored in the existing `settings` table, key `scripts_dispatch_gap`.
  The existing settings helpers are assumed to take any key.
- **Claim order.** The executor claims by `next_at`, then `event_seq`, and skips any
  binding that has a running row:
  `AND NOT EXISTS (SELECT 1 FROM script_deliveries r WHERE r.binding_id = d.binding_id AND r.state = 'running')`.
  The unique index catches a race between replicas. The loser's update fails with
  `23505`, and it moves on.

## 6. API

All routes are under `/api/v1`. Errors use the drive's problem shape
`{error: {code, message, problems?}}`.

### 6.1 Person routes

| Route | Owner | Body | Answer | Errors |
|---|---|---|---|---|
| `GET /nodes/{id}/actions` (exists) | F0 adds fields | — | `{actions: [{binding_id, action, label, icon, placement, confirm, form?, steps?, preview: "available"\|"withheld"\|"none", script: {id, title, source, path}}]}` | 404 |
| `POST /nodes/{id}/actions/{binding}/{action}/runs` (exists, `httpapi/scripts.go:23`) | F0 | `{input, request_id?, preview?}` | `202 {run}` | 400 `invalid` + `problems`; 403; 404; 409 `conflict` (one in flight); 429 `busy` (R4, fixed); 503 `scripts_off` |
| `POST /nodes/{id}/actions/{binding}/{action}/validate` | F3 | `{input, step?}` | `200 {ok, problems: [{field, message}], active_steps: [int]}` | 403, 404 (gate) |
| `GET /script-runs/{id}` (exists) | F0 adds `plan`, `plan_withheld`, `parent_run_id`, `trigger`, `children: [{id, action, state}]` | — | run as `forCaller` | 404 |
| `GET /geocode?q=` (exists, `routes.go:123`) | F3 adds `address` per result | — | `{results: [{label, lat, lon, bbox, address?: {line1, locality, region, postcode, country}}]}` | as today |

How the person-route errors behave:

- A preview run answers like a run. The modal polls `GET /script-runs/{id}` until the run
  ends, then shows `plan`.
- `problems` from `validate` and from runs use the same field names, so the modal shows
  them in place.

### 6.2 Admin routes

All need an admin.

| Route | Owner | Body / query | Answer |
|---|---|---|---|
| `POST /admin/scripts/{id}/bindings` (exists) | F0 | `{folder_id, version_id?, use_override?}` | `201 {binding}`; 403 `{problems: [{right, scope, reason}]}` |
| `GET /admin/script-bindings` | F0 | `?script=&folder=&state=` | `{bindings: [{id, script, folder: {id, name, uri}, state, state_reason, bound_with_override, created_by, created_at, actions, hooks, schedules}]}` |
| `POST /admin/script-bindings/{id}/pause` | F0 | `{reason}` | `{binding}` |
| `POST /admin/script-bindings/{id}/resume` | F0 | `{use_override?}` | `{binding}`; 403 + problems |
| `GET /admin/script-versions/{id}` (exists) | F0 adds `compare` fields (S-04), `binder_problems: [{binding_id, problems}]`, `plan_sentences` | — | |
| `POST /admin/script-versions/{id}/approve` (exists) | F0 | `{rights?: [[right, scope, [only…]?]], note?}` | adds `paused_bindings: [id]`; 409 `conflict` for a claimed namespace (F2 adds the check through the `approveHooks` seam, §8 F0) |
| `GET /admin/script-bindings/{id}/store` | F1 | — | `{keys: [{key, size, updated_at, updated_by_run, value}], total, limit}` |
| `DELETE /admin/script-bindings/{id}/store/{key}` | F1 | — | 204 |
| `GET /admin/scripts/automation` | F2 | — | `{on: bool, off_reason?, slots, automation_slots, cursor: {seq, horizon, lag_seconds}, gap?, subscriptions: [{id, binding_id, script, kind, name, next_at?, last: {state, at, run_id}?, queued, dead, skipped_self, missed_ticks}]}` |
| `GET /admin/scripts/deliveries` | F2 | `?state=&binding=&cursor=&limit=` | `{deliveries: [{id, subscription, binding_id, event: {id, type, node_id}?, tick_at?, state, reason, attempts, next_at, last_run_id, last_error, created_at}], next_cursor}` |
| `POST /admin/script-deliveries/{id}/retry` | F2 | — | `{delivery}`; 409 unless `dead` or `skipped` |
| `POST /admin/script-deliveries/{id}/skip` | F2 | `{reason?}` | `{delivery}`; 409 unless `queued` or `dead` |
| `GET /admin/script-chains` | F2 | `?limited=&cursor=` | `{chains: [{id, root_kind, root_run_id, person?, runs, writes, run_ms, max_depth, limited, created_at}], next_cursor}` |
| `GET /admin/script-chains/{id}` | F2 | — | `{chain, runs: [{id, parent_run_id, script, entry, trigger, depth, state, duration_ms, writes}]}` |
| `GET /admin/scripts/graph` | F2 | — | `{nodes: [{id, kind: "binding"\|"event", label}], edges: [{from, to, kind: "emits"\|"writes"\|"subscribes"\|"calls"}]}` (D11's "can trigger"; from declarations and rights only, not runs) |

How the graph's edges are drawn:

- `writes` edges link a binding to the built-in event types its write rights cause. For
  example, `drive.create` causes `folder.created`, and `tags.write` causes `node.tagged`.
- The mapping lives in `scriptapi.Causes`, one line per write op, and is owned by F0.

Documentation:

- Every new route must be in a `docs/*.md` file (`TestEveryRouteIsDocumented`).
- F0 documents its routes in `docs/scripts.md`, F1 in `docs/scripts.md` §store, F2 in
  `docs/scripts-automation.md`, and F3 in `docs/guide-scripts-wizards.md`.

### 6.3 Events

| Type | Owner | Node | Data | Routine | Receivers |
|---|---|---|---|---|---|
| `script.run_started` (exists) | F0 | S-29 | `{run, script_id, version, action, binding_id, trigger}` | yes | activity, SSE, audit; not webhooks |
| `script.binding_created` / `script.binding_removed` (exist) | F0 | bound folder | adds `bound_with_override` | no | as today |
| `script.binding_paused` / `script.binding_resumed` | F0 | bound folder | `{binding_id, script_id, reason}` | no | activity, SSE, audit |
| `script.<ns>.<name>` | F2 | the given node | `{script_id, binding_id, name, payload, webhook}` | no | activity, SSE, audit, hooks; webhooks only if `webhook` |
| `script.namespace_claimed` | F2 | none | `{namespace, source, version_id}` | no | audit (admin) |
| `script.delivery_dead` | F2 | none | `{delivery_id, binding_id, script_id, code, attempts}` | no | audit (admin) |
| `script.delivery_retried` / `script.delivery_skipped` | F2 | none | `{delivery_id, binding_id, reason?}` | no | audit (admin) |
| `script.chain_limited` | F0 | none | `{chain_id, limit, root_run_id}` | no | audit (admin) |

Every new type is added to `niEventTypes` by its owner. Events with no node never reach a
person's activity. Webhooks follow `skipsWebhooks` (`webhooks.go:285`). F2 checks that
two-part `script.*` admin events stay off webhooks.

**Hook event allow-lists.** What `ctx.event.data` holds per type (F2,
`scripts_automation.go`):

| Type | Fields passed |
|---|---|
| `file.created` | `name`, `size`, `content_type`, `via_link` (bool only) |
| `file.updated` | `name`, `size`, `version` |
| `node.moved` | `from_parent_id`, `to_parent_id` (each null unless the identity reads it) |
| `node.renamed` | `from`, `to` |
| `node.trashed` | `name`, `parent_id` |
| `node.tagged` / `node.untagged` | `tags` (cut to tags the identity may read), `via` |
| `database.committed` | `version`, `operations`, `statements` |
| `link.used` | `action` |
| `folder.created` | `name` |
| `script.<ns>.<name>` | `payload`, `emitted_by` |

`ctx.event` is
`{id, type, at, node: {id, name, path, kind}, actor: {kind: "person"|"script"|"link"|"system"}, data}`.
The actor's identity is not passed: who did it is visible in the drive's activity, and a
hook has no person to show it to.

### 6.4 MCP tools

These are specified in S-17 and owned by F3 in `api/internal/mcpserver/scripts.go`. They
are registered from `register` with one line, `t.registerScripts(s)`, which F0 adds as a
no-op stub.

### 6.5 Config

`GET /config` (`routes.go:302-308`) gains `scripts_automation: bool` and
`scripts_automation_off?: string`.

New environment variables, all in `config/scripts.go` (F0):

| Variable | Default | Meaning |
|---|---|---|
| `DRIVE_SCRIPTS_AUTOMATION` | `false` | hooks and schedules run (needs `DRIVE_SCRIPTS`) |
| `DRIVE_SCRIPTS_AUTOMATION_SLOTS` | 1 | slots automation may use per replica (≤ slots − 1) |
| `DRIVE_SCRIPTS_HOOK_ATTEMPTS` | 8 | attempts before a delivery is dead |
| `DRIVE_SCRIPTS_HOOK_MAX_AGE_H` | 24 | events older than this are not delivered |
| `DRIVE_SCRIPTS_CHAIN_MS` | 120000 | chain time budget (tests lower it) |

## 7. Script reference

### 7.1 Rights

The `Rights` table in `scriptapi` holds these rows. F0 writes it.

| Right | `only` | Role | Risk | Sentence (approval screen) |
|---|---|---|---|---|
| `drive.read` | refused | viewer | low | Read folders and files in {scope}, only where the person running it can |
| `drive.create` | refused | editor | low | Create folders in {scope} |
| `drive.rename` | refused | editor | low | Rename items in {scope} |
| `drive.move` | refused | editor | high | Move items within {scope} |
| `drive.trash` | refused | editor | high | Trash items in {scope}: they go to the trash, where they can be restored, and are never deleted for good; trashing a folder takes everything in it, even items the person running it cannot see |
| `tags.write` | optional: tag prefixes | editor | low | Add and remove tags starting with {only} on items in {scope} |
| `links.create` | optional: `view`, `download`, `upload` | manager | medium | Make share links ({only}) to items in {scope}, and list or revoke the links it made |
| `db.read` | refused | viewer | medium | Read databases in {scope} |
| `db.run` | required: operations, `statement:<name>` | editor | medium | Change databases in {scope}, only with {only}; it may run these operations even where a database keeps them for its managers or for people it names |
| `db.create` | refused | editor | medium | Create databases in {scope} |
| `events.emit` | required: event names | editor | low | Announce {only} on items in {scope}: people who can see an item see it there, and other scripts' hooks can react to it |
| `actions.call` | required: `[source:]path#action` | viewer | medium | Run these actions of other scripts, only where the person running it may run them (or, when it runs on its own, only actions that allow that): {only} |
| `store` | refused; scope must be `binding` | viewer | low | Remember things between runs in the folder it is attached to (up to 256 KiB); what a run for one person remembers, a later run for someone else can show them |
| `search` | refused | viewer | low | Search in {scope}, only for what the person running it could find |
| `drive.read_beyond_caller` | refused | viewer | medium (high with any write right) | Read what the person running it cannot see in {scope}; its results are then shown only to admins |
| `drive.write_beyond_caller` | refused | editor | medium | Make the changes its other rights allow in {scope} where the person running it could not; it still only changes folders that person can see, and its results are then shown only to admins |

Other sentences that come with what the declaration holds (`review.go` `Trust`, which
these rows replace):

- **`AutomationTrust`**, for any `on` or `every` entry: the text in §4.2.
- **`WebhookTrust`**, for each event with `webhook = true`: "Announces {name} to webhooks
  outside the drive".
- **`StoreTrust`**: the `store` sentence above.
- **`WriteGuarantee`** (exists): "When someone runs it, the script changes only what that
  person could change themselves", shown only for a script with actions; a script with
  write-beyond gets `WriteBeyondTrust` instead (fix 1, review B).
- **`AutomationWriteTrust`**, for hooks or schedules with a write right: "When it runs on
  its own, no person limits what it changes: its rights alone decide, in the folders it is
  attached to."
- **`GlobScopeTrust`**, when a right's scope is `binding:<glob>`: "Paths in its rights are
  matched when each call is made, by the names items have then; it can't rename or move an
  item into a path that gives it more rights there." (review A, scope stability)

### 7.2 Field types

| Type | Options | Value | Server check |
|---|---|---|---|
| `text` | `label`, `help`, `required`, `default`, `max_length` (≤ 1000, default 200), `pattern` (RE2, anchored), `placeholder`, `secret` (exists: not stored) | string | length, pattern |
| `textarea` | as `text`, `max_length` ≤ 10000 (default 2000) | string | length |
| `number` | `min`, `max`, `integer`, `step` | number | range, integer |
| `select` | `options = { {value, label} … }` (1–50), `default` | string | one of the values |
| `checkbox` | `default` | boolean | type |
| `date` | `min`, `max` (`YYYY-MM-DD`, or `today`, `today+N`) | `YYYY-MM-DD` | range, evaluated at the run's start in UTC |
| `people` | `max` (1–50, default 1), `required` | list of user ids | active, not a service user, `≤ max` |
| `folder` | `under` (exists: a binding-relative glob) | folder id | as today (`scripts_run.go:533-549`) |
| `address` | `required`, `countries` (list of ISO codes), `required_parts` (any of `line2`, `region`, `postcode`) | §3 S-20 shape | `country` matches `^[A-Z]{2}$` and is in `countries`; `lat` is in −90..90; `lon` is in −180..180; `line1`, `locality` and every `required_parts` part are required; `pin_source` is one of the two values; parts are ≤ 200 characters |
| `tags` | `prefix`, `max` (≤ 20) | list of tag strings | tag syntax, prefix |

These names were renamed from the groundwork: `choice` is now `select` and `boolean` is
now `checkbox`. Old names are a declaration problem ("use select").

### 7.3 Operations

Notes on the columns:

- **Class:** R = read, W = write, C = call, L = local.
- **Caller:** I = intersect, C = could, P = person only, – = none.
- **Preview:** real = runs for real, plan = planned, no = refused.
- **Errors:** every host op may also raise `forbidden`, `invalid`, `quota`, `unavailable`
  and `stopped`. The column lists only the extra ones.
- **Owner:** the team that builds the handler. F0 writes every row of the table.

| Op | Signature → result | Right | Scope | Class | Caller | Preview | Extra errors | Owner |
|---|---|---|---|---|---|---|---|---|
| `drive.nodes.get` | `(id) → node` | drive.read | Target | R | I | real (placeholders: planned shape) | not_found | F0 |
| `drive.nodes.list` | `(id, {limit≤500, cursor}) → {items, next}` | drive.read | Target | R | I | real | not_found | F0 |
| `drive.nodes.find` | `(id, "a/b/c") → node or nil` | drive.read | Target | R | I | real | — | F0 |
| `drive.nodes.move` | `(id, folder) → node` | drive.move | TargetAndDest | W | C | plan | not_found, conflict | F1 |
| `drive.nodes.rename` | `(id, name) → node` | drive.rename | Target | W | C | plan | not_found, conflict | F1 |
| `drive.nodes.trash` | `(id) → {id, trashed=true}` | drive.trash | Target | W | C | plan | not_found, conflict (held, sealed, managed, protected) | F1 |
| `drive.folders.create` | `(parent, name) → node` | drive.create | Parent | W | C | plan | conflict (name taken) | F0 |
| `drive.folders.ensure` | `(parent, name) → node, created` | drive.create | Parent | W | C | plan | conflict | F0 |
| `drive.folders.ensure_path` | `(parent, "a/b") → node, created_count` | drive.create | Parent | W | C | plan | conflict | F0 |
| `drive.files.text` | `(id, {version?, max_bytes≤262144}) → {text, truncated, pages?}` | drive.read | Target | R | I | real (placeholder: invalid) | not_found | F1 |
| `drive.files.versions` | `(id) → {{id, number, size, sha256, created_at}…}` | drive.read | Target | R | I | real | not_found | F1 |
| `drive.tags.list` | `(id) → {tags}` | drive.read | Target | R | I | real | not_found | F1 |
| `drive.tags.add` | `(ids≤100, tags≤20) → {changed}` | tags.write | Target (each) | W | C | plan | not_found | F1 |
| `drive.tags.remove` | `(ids≤100, tags≤20) → {changed}` | tags.write | Target (each) | W | C | plan | not_found | F1 |
| `drive.tags.suggest` | `(id) → {{tag, support, of}…}` | drive.read | Target | R | I (runs as person) | real (placeholder: invalid) | not_found | F1 |
| `drive.links.create` | `(id, {mode, expires_at?, max_uses?, message?}) → {id, url, mode, expires_at}` | links.create (mode) | Target | W | C (Share) | plan (`url = nil`) | not_found | F1 |
| `drive.links.list` | `(id) → {links}` (own links only) | links.create | Target | R | I | real | not_found | F1 |
| `drive.links.revoke` | `(link_id) → {revoked=true}` | links.create | Target (link's item) | W | C | plan | not_found | F1 |
| `drive.db.describe` | `(id) → {tables, operations, statements, version}` | db.read | Target | R | I | real | not_found | F0 (rename) |
| `drive.db.query` | `(id, sql, params) → {columns, rows, truncated}` | db.read | Target | R | I | real (placeholder: invalid) | not_found | F1 |
| `drive.db.run` | `(id, op, params) → {version, seq}` | db.run (op) | Target | W | C | plan | not_found, conflict | F0 (rename + qualifier) |
| `drive.db.create` | `(parent, name, {schema_sql, operations?, statements?}) → node` | db.create | Parent | W | C | plan | conflict | F1 |
| `drive.search` | `(q, {folder?, types?, tags?, limit≤50}) → {items}` | search | Results | R | I (runs as person) | real | — | F1 |
| `drive.events.emit` | `(name, node, data) → {id}` | events.emit (name) | Target | W | C | plan | not_found | F2 |
| `drive.actions.call` | `(script, action, input, {folder?}) → {result, run, withheld}` | actions.call (target) | Target (folder) | C | (gate as person) | runs target in preview | not_found, forbidden, chain_limit, script_failed | F3 |
| `drive.store.get` | `(key) → value or nil` | store | NoScope | R | – | real (sees planned sets) | — | F1 |
| `drive.store.set` | `(key, value) → true` | store | NoScope | W | C (Write on bound folder) | plan | quota | F1 |
| `drive.store.delete` | `(key) → existed` | store | NoScope | W | C | plan | — | F1 |
| `drive.store.list` | `({prefix?}) → {{key, size, updated_at}…}` | store | NoScope | R | – | real | — | F1 |
| `run.reveal` | `(id) → true` | — | — | L+host | P | real (placeholders accepted) | invalid | F0 |
| `run.caller_can` | `(id, can) → bool` | drive.read | Target | R | P | real | — | F0 (rename) |
| `log.info/warn/error`, `print` | `(…)` | — | — | L | – | real | — | exists |
| `std.fail` | `(message)` | — | — | L | – | real | — | exists |
| `time.now/add/format/parse` | S-23 | — | — | L | – | real | invalid | F0 |

### 7.4 Declaration schema

The declaration is a table returned by the script's top level. Fields:

| Field | Type | Notes |
|---|---|---|
| `api` | `1` | required |
| `title`, `description`, `owner` | strings | as today |
| `rights` | list of `{right, scope, only?}` | S-03 |
| `actions` | map name → action | as today, plus `steps`, the new field types and `who.run.automations` |
| `on` | map event type → `{where?, reentrant?, run}` | at most 20 entries |
| `every` | map name → `{cron, tz?, run}` | at most 10; name `^[a-z][a-z0-9_]{0,39}$` |
| `events` | `{namespace, emits = {name → {webhook?, about}}}` | at most 20 names |

Validation rules:

- `on` and `every` are parsed only when `DRIVE_SCRIPTS_AUTOMATION` is on at approval.
  Otherwise the version is still approvable, but those entries are listed as "will not
  run here: automation is off".
- An `on` entry may not name a custom event of the same script's namespace unless
  `reentrant = true`.
- Every name in `events.emit`'s `only` must be declared under `events.emits`.

Complete example. It is fictional and works once the teams are done.

```lua
-- scripts/request_files.lua
return {
  api = 1,
  title = "Request files",
  description = "Make an upload link into the project's Inbox and record the request.",
  owner = "ada",
  rights = {
    { "drive.read",    "binding" },
    { "drive.create",  "binding:*/Inbox" },
    { "links.create",  "binding:*/Inbox/**", { "upload" } },
    { "events.emit",   "binding:*",          { "files_requested" } },
    { "tags.write",    "binding:*/Inbox/**", { "inbox.request" } },
    { "store",         "binding" },
  },
  events = {
    namespace = "project",
    emits = { files_requested = { webhook = false, about = "Someone asked for files into a project's Inbox" } },
  },
  actions = {
    request_files = {
      label = "Request files", icon = "upload", placement = { "folder_menu", "toolbar" },
      where = "binding:*",
      who = { run = { min_role = "editor", automations = true } },
      confirm = false,
      steps = {
        { title = "What you need",
          fields = {
            { name = "subject", type = "text", label = "What are the files?", required = true, max_length = 80 },
            { name = "from",    type = "people", label = "Who sends them (optional)", max = 5 },
            { name = "due",     type = "date", label = "Needed by", min = "today", max = "today+90" },
          } },
        { title = "Link",
          fields = {
            { name = "expires", type = "select", label = "Link works for", default = "14",
              options = { { value = "7", label = "a week" }, { value = "14", label = "two weeks" }, { value = "30", label = "a month" } } },
            { name = "note", type = "textarea", label = "Message on the upload page", max_length = 500 },
          } },
      },
      run = function(ctx, input)
        local project = ctx.folder.id
        local inbox = drive.folders.ensure(project, "Inbox")
        local slug = string.lower(input.subject):gsub("[^a-z0-9]+", "-"):sub(1, 40)
        local box = drive.folders.ensure(inbox.id, time.format(time.now(), "%Y-%m-%d") .. " " .. input.subject)
        drive.tags.add({ box.id }, { "inbox.request:" .. slug })
        local link = drive.links.create(box.id, {
          mode = "upload",
          expires_at = time.add(time.now(), { days = tonumber(input.expires) }),
          message = input.note,
        })
        drive.events.emit("files_requested", box.id, { subject = input.subject, due = input.due, link = link.id })
        local n = (drive.store.get("requests") or 0) + 1
        drive.store.set("requests", n)
        run.reveal(box.id)
        run.reveal(link.id)
        return { folder = box.id, link = link.url, request = n }
      end,
    },
  },
  on = {
    ["file.created"] = {
      where = { under = "*/Inbox/*", via_link = true },
      run = function(ctx)
        drive.tags.add({ ctx.event.node.id }, { "inbox.request:received" })
      end,
    },
  },
  every = {
    weekly_count = { cron = "0 8 * * mon", tz = "Australia/Sydney",
      run = function(ctx) log.info("requests so far", drive.store.get("requests") or 0) end },
  },
}
```

`ctx` holds the following keys:

- `run`: `{id, started_at, trigger, preview, depth}`.
- `action`: the entry name.
- `folder`: `{id, name, path}`; for hooks and schedules, the bound folder.
- `binding`: `{id, folder_id}`.
- `caller`: `{id, name}`, or `nil` when no person runs it.
- `event`: hooks only, as in §6.3.
- `tick`: schedules only, `{at, missed}`.
- `called_by`: `{script, action, run}` for a nested call.

### 7.5 Limits

| Limit | Value | Where |
|---|---|---|
| Run time | 30 s (`DRIVE_SCRIPTS_TIMEOUT_MS`), capped by the chain's remaining time | exists |
| Host call budget | 500 units (S-33) | `scriptapi` |
| Writes per run | 100 | exists |
| Chain | depth 0–4, 20 runs, 200 writes, 120 s | S-15 |
| Result | 64 KiB; host answer 512 KiB | exists |
| Slots | `DRIVE_SCRIPTS_SLOTS` (2); automation ≤ `DRIVE_SCRIPTS_AUTOMATION_SLOTS` (1) | S-28 |
| Nested workers per slot | 1 | S-16 |
| Click runs in flight per person | 1 (previews included) | exists |
| Store | 128 keys, 256 KiB, 64 KiB per value | S-18 |
| Event payload | 20 keys, 4 KiB | S-14 |
| Steps | 10; fields 40 per action, 20 per step | S-20 |
| `on` 20, `every` 10, events 20, actions 20 | per declaration | §7.4 |
| Schedule interval | ≥ 5 min | S-13 |
| Delivery attempts | 8, events younger than 24 h | S-10 |
| Revealed items | 20 per run | exists |
| Search results | 50 | S-25 |
| `only` values | 50 per right | S-03 |

## 8. Workstreams

### Order

- **F0** goes first and alone. It must land on `feat/scripts-v2` before anyone else
  starts.
- **F1, F2, F3 and F4** then run in parallel, each on its own branch from F0's tip:
  `feat/scripts-v2-f1`, and so on.
- Each team merges into `feat/scripts-v2` when its "done" holds.
- **E** (examples) and **D** (docs consolidation) follow.
- Work in your own worktree under `.local/`. Never use the groundwork worktree
  `.local/drive-scripts`.

### Shared-file rules (all teams)

These files are shared. Only the stated edits are allowed.

- **`core/scripts_host.go`**
  - F0 only. Others register handlers from their own files with `registerOp`. No team
    edits the `Call` switch: it is gone after F0.
- **`scriptapi/ops.go`**
  - F0 writes every row, including other teams' ops, with their `Team`.
  - Other teams may only correct their own rows' `Doc`, `Errors` and `Cost`, never names,
    rights or classes. A semantic change needs a note in the PR and is merged by F0's
    owner.
- **`scriptdecl/scriptdecl.go`**
  - F0 only. F0 adds the struct fields every team needs (`Action.Steps`, `Rule.Automations`,
    `Declaration.On`, `Every`, `Events`) and calls these seams:
    - `parseTriggers(L, decl, &problems)` (F2, in `decl_triggers.go`);
    - `parseEvents(…)` (F2);
    - `parseSteps(…)` (F3, in `decl_steps.go`).
  - F0 stubs those three functions to return nothing.
- **`e2e/scripts_noninterference_test.go`**
  - F0 only. Other teams register from their own `scripts_ni_*_test.go`.
- **`httpapi/routes.go`**
  - F0 adds the calls `h.scriptAutomationRoutes(r)` (admin group) and
    `h.scriptWizardRoutes(r)` (person group), both stubbed by F0 in
    `httpapi/scripts_automation.go` and `httpapi/scripts_wizard.go`.
  - F2 and F3 replace their stub files' bodies. Nobody else edits `routes.go`.
- **`mcpserver/mcp.go`**
  - F0 adds `t.registerScripts(s)`, stubbed in `mcpserver/scripts.go`. F3 fills it.
- **`core/jobs.go`**
  - F0 adds one call each in `Run`: `s.startScriptAutomation(ctx)`, and in `chores`:
    `s.scriptAutomationChores(ctx)`. Both are stubbed in F0's `core/scripts_automation.go`,
    which F2 then owns.
- **`docs/guide-scripts.md`**
  - F0 owns it. Other teams add a short section each, between the markers
    `<!-- f1 -->…<!-- /f1 -->` and so on, which F0 creates.
- **`web/src/api/scripts.ts`**
  - F4 only. Backend teams state their shapes in this spec; that is the contract.
- **Migrations**
  - Your number only (§5).

### F0: foundation

**Owns:**

- `api/internal/scriptapi/*` (new): `ops.go`, `rights.go`, `reference.go`,
  `causes.go`, `limits.go`, tests.
- In `scriptdecl`:
  - `scriptdecl.go` (rights grammar, removal of `operations`/`statements`, new struct
    fields, seam calls);
  - `review.go` (sentences from `Rights`, `RiskOf` rewrite, `Compare` additions, binder
    check helper `BinderNeeds(right, only) []Need`);
  - `ValidateAction`, kept a thin wrapper over today's `ValidateInput` until F3 replaces
    its body. The signature is frozen: `func ValidateAction(a Action, raw json.RawMessage) (*Input, []Problem)`.
- In `scriptexec`:
  - nested namespaces built from `scriptapi.Ops`;
  - `call` dispatching to `actions`, `on`, `every` entries by kind (job field
    `entry_kind`);
  - the `time` module;
  - `ctx` keys;
  - protocol: a host answer may carry a placeholder id string.
- In `core`:
  - `scripts_host.go`: dispatch through `registerOp`, cost budget, qualifier check,
    `Could` checks centralised (`h.could(need, ids…)`), plan/do switch, placeholder
    resolution, chain write accounting;
  - `scripts_ops_base.go`: the renamed groundwork ops and `folders.create`;
  - `scripts_ops_f1.go`, `scripts_ops_f2.go`, `scripts_ops_f3.go`: stubs that register
    every op of that team as `unavailable` "not built yet", each file then handed over;
  - `scripts_run.go`: `runScript(ctx, RunSpec)` shared by clicks, calls, hooks and
    schedules, with `RunSpec{Trigger, Person *Actor, Binding, Version, Entry, EntryKind, Input, Folder, Event, Tick, Chain, Depth, Parent, Preview}`;
    `RunScriptAction` becomes a wrapper around it;
  - preview (S-19) end to end for F0's ops;
  - chains (S-15);
  - `run.reveal` for links;
  - the `trigger` key.
- In `scripts_admin.go`:
  - the binder check;
  - `use_override`;
  - pause and resume;
  - `needs_rebind` on approve;
  - `syncScriptGrants` roles and capabilities;
  - an `approveHooks []func(ctx, tx, version) error` slice that F2 appends to (namespace
    claim) and calls inside the approve transaction;
  - `syncSubscriptions` stub, called on approve, bind, unbind, pause and resume.
- `config/scripts.go` env vars and the config route.
- Migration 0101.
- In `e2e`: the harness registries, `scripts_ni_base_test.go`, and
  `TestScriptsNonInterferenceCoversEveryOperation`.
- The renames in all existing tests, `docs/guide-scripts.md`, `docs/scripts.md`,
  `examples/avengers-tower-scripts/scripts/tower.lua` and
  `web/src/pages/admin/ScriptsTab.test.tsx`. Only the right name strings change in that
  test: `drive.folders.create` becomes `drive.create`.

**Interfaces it publishes. Frozen once F0 merges; change only with a note to all teams.**

```go
// core
type OpEnv struct {          // what a handler gets
    H       *scriptHost      // rights, scope, person, identity, run, chain
    Op      scriptapi.Op
    Args    []json.RawMessage
    Seq     int
}
type OpFunc   func(ctx context.Context, e *OpEnv) (any, error)
type PlanFunc func(ctx context.Context, e *OpEnv) (PlanItem, any, error) // the answer a later call sees
func registerOp(name string, do OpFunc, plan PlanFunc)
func (h *scriptHost) item(ctx, raw json.RawMessage, right string) (*Node, error)   // resolve id or placeholder, scope + identity + Intersect
func (h *scriptHost) could(ctx, need Can, ids ...uuid.UUID) error                  // the Could rule, lifted by write-beyond
func (h *scriptHost) recordWrite(...)                                               // exists; now also counts the chain
func (s *Service) runScript(ctx, spec RunSpec) (*ScriptRun, error)
```

**Tests:**

- `scriptapi`: names are unique; every right referenced exists; every write op has
  `Plan` words; `TestScriptReferenceIsCurrent`.
- `scriptdecl`: the grammar table (two and three elements, merge, refused qualifiers,
  required qualifiers); `Compare` widen and narrow; `RiskOf` per rule; old names refused.
- `scriptexec`: nested namespaces are read-only; `time.now` is fixed within a run;
  entry kinds.
- `core`:
  - `TestEveryOperationHasHandler`;
  - `TestScriptsBindNeedsBindersOwnAccess`, with a row per right of S-05;
  - `TestScriptsBindOverrideIsExplicitAndRecorded`;
  - `TestScriptsApprovePausesBindingsTheApproverCannotCover`;
  - `TestScriptsPreviewWritesNothing`;
  - `TestScriptsPreviewLeavesNoEvent`;
  - `TestScriptsPreviewWithheldForReadBeyond`;
  - `TestScriptsPlaceholdersOnlyInPreview`;
  - `TestScriptsChainLimits`, one case per limit, two replicas simulated by two pools;
  - `TestScriptsRunStartedHasTrigger`;
  - `TestScriptsCostBudget`;
  - `TestScriptsQualifierEnforced`.
- `e2e`: the existing harness passes after the refactor, unchanged in what it checks.

**Done when:**

- `make test-api` and `make test-web` are green.
- The harness passes.
- The coverage test passes with every F1–F3 op still a stub.
- The Avengers Tower example runs under the new names.
- Docs are regenerated.

**Not F0's job:**

- any F1–F3 handler body;
- the store table;
- automation tables;
- wizard fields beyond renaming `choice` to `select` and `boolean` to `checkbox`;
- web pages.

### F1: operations and the store

**Owns:**

- `core/scripts_ops_f1.go`: every op marked F1 in §7.3, with `do` and `plan`.
- `core/scripts_store.go`: store ops, the advisory lock, quotas, admin routes' service
  methods.
- `httpapi/scripts_store.go`: the two admin routes, registered from F0's admin group by
  `h.scriptStoreRoutes(r)`. F0 adds that call and stub too, alongside the other two.
- `databases_api.go`: the `DBCreateIn.Operations` field (S-27), with
  `docs/databases.md`.
- Migration 0102.
- `e2e/scripts_ni_ops_test.go`.
- `docs/scripts.md` sections "Moving and trashing" and "The store", between F1 markers.

**Interfaces:** consumes `OpEnv`, `registerOp`, `h.item`, `h.could`.

**Tests:**

- one per op: right, scope, the person rule (allowed and refused), preview;
- move: generated, sealed, held and managed refusals; name taken at the destination,
  visible and hidden, gives the same answer;
- trash: takes hidden children; the mass-delete guard;
- links: own-only list and revoke; capability missing;
- `db.create` with operations is one transaction (fail the second statement);
- search: as the person, no counts, results cut to the scope;
- store: quotas at the edges; concurrent `set` from two runs stays within quota; the
  person-Write rule.
- Harness: probes for `files.text`, `files.versions`, `tags.list`, `tags.suggest`,
  `links.list`, `db.query`, `search` and `store.get`; controls for move, rename, trash,
  tag, link and store.

**Done when:**

- every F1 op is real;
- the coverage test passes without F1 stubs;
- `make test-api` is green.

**Not F1's job:** `events.emit`, `actions.call`, any web code.

### F2: hooks, schedules, custom events

**Owns:**

- `scriptdecl/decl_triggers.go`: `on`, `every`, `where` compile, entry-kind
  validation, `events` parsing.
- `scriptdecl/cron.go` and `cron_test.go`.
- `core/scripts_automation.go`: dispatcher, executor, schedule chore, reaper,
  `syncSubscriptions`, namespace claim (appended to `approveHooks`), slot policy.
- `core/scripts_ops_f2.go`: `drive.events.emit`.
- `core/webhooks.go`: `skipsWebhooks` (the one function and its call site).
- `httpapi/scripts_automation.go`.
- Migration 0103.
- `e2e/scripts_ni_automation_test.go`.
- `docs/scripts-automation.md`.

**Interfaces:** consumes `runScript(RunSpec{Trigger: "event"|"schedule", Person: nil, …})`.
Publishes nothing others need.

**Tests:**

- `TestCronVectors` (60 vectors);
- `TestCronMinimumInterval`;
- `TestCronDST`;
- dispatcher:
  - first start at the horizon;
  - a gap jump over 24 h;
  - no delivery without identity read access;
  - self-caused skipped unless reentrant;
  - paused binding;
  - `where` per key;
- executor:
  - one running per binding across two runners;
  - retries with backoff (a fake clock), dead after 8;
  - non-retryable codes dead at once;
  - a lease expiry is requeued;
  - stop switch holds deliveries queued;
- schedules: missed ticks coalesce; jitter is deterministic;
- custom events:
  - a claimed namespace refuses another source;
  - payload limits;
  - `webhook` flag honoured by the webhook dispatcher;
  - an emit in a click run needs the person's Write;
- chain: a hook in a click chain is depth 1, `on_behalf_of` null;
- `TestScriptsAutomationLeavesAClickSlot`;
- harness automation worlds (§4.3).

**Done when:** automation on in tests passes everything above, and off it creates no rows
at all. `TestScriptsAutomationOffTouchesNothing` checks that no row is written in
`script_deliveries` and the `scripts` cursor is absent.

**Not F2's job:** coalescing bursts, outbound network, notifications, web pages.

### F3: actions calling actions, MCP, wizards

**Owns:**

- `scriptdecl/decl_steps.go` and `decl_fields.go`: `steps`, `when`, the new types and
  their options.
- `scriptdecl/validate.go`: the body of `ValidateAction`.
- `scriptdecl/testdata/when_vectors.json`, shared with F4: a list of
  `{steps, input, active_steps}`.
- `core/scripts_inputs.go`: `checkInputRefs` (folders, people, tags as the person).
- `core/scripts_ops_f3.go`: `drive.actions.call`, nested worker on the slot, privacy
  propagation, the error re-coding.
- `mcpserver/scripts.go`, plus the two tools in `docs/guide-mcp.md`.
- `httpapi/scripts_wizard.go`: the validate route.
- `geocode`: the `addressdetails` mapping to `Result.Address` (additive).
- `e2e/scripts_ni_calls_test.go`.
- `docs/guide-scripts-wizards.md`.

**Interfaces:**

- consumes `runScript` (with `Parent`, `Depth`, `Chain`);
- publishes the JSON Schema builder `scriptdecl.InputSchema(a Action) map[string]any`,
  which F4 does not need: the web app renders from `steps`.

**Tests:**

- every field type, valid and invalid;
- `when` vectors (shared file);
- inactive values dropped;
- `form` and `steps` both declared is a problem;
- people: a service user is refused;
- address: bounds and country;
- validate route: no run row and no event;
- `actions.call`:
  - a gate refused for the person;
  - `automations` needed with no person;
  - the target's privacy propagates;
  - errors re-coded;
  - a nested call refused;
  - a preview through a call;
  - its chain depth;
- MCP:
  - tools absent when scripts are off;
  - list and run as the token's person;
  - a read-only token refused;
  - `TestEveryToolIsDocumented`;
- harness: an `actions.call` probe; the MCP observer.

**Done when:** an action with three steps, an address and people runs end to end over
HTTP and MCP, with preview, and the harness passes.

**Not F3's job:** web UI; geocoding providers other than Nominatim.

### F4: web

**Owns:**

- `web/src/scripts/`:
  - `ActionSlot.tsx`: renders actions for a placement.
  - `useNodeActions.ts`: fetches and caches per folder, and per row on menu open.
  - `RunModal.tsx`: steps, back and next, per-step validate, the preview screen with the
    sentence and the item list, Confirm, progress by polling the run, the result with
    revealed links, errors in the person's words.
  - `fields/` registry: one component per type, using the existing `FolderPicker`,
    `PrincipalPicker`, `GeoMap`, `Tags`.
  - `when.ts`: a pure function tested against `when_vectors.json`.
- `NodeBrowser.tsx`: only these edits:
  - `<ActionSlot placement="toolbar">` in the toolbar (`NodeBrowser.tsx:726`);
  - `new_menu` entries in the new menu;
  - `folder_menu` and `item_menu` entries in `itemsFor` (`:416`).
- Admin pages:
  - `pages/admin/ScriptsTab.tsx`: a tab strip only (Scripts, Bindings, Automation,
    Chains, Graph);
  - `ScriptsBindings.tsx`: list, pause, resume with problems, override badge;
  - `ScriptsAutomation.tsx`: switch state, cursor lag, gap, subscriptions, dead letters
    with retry and skip;
  - `ScriptsChains.tsx`;
  - `ScriptsGraph.tsx`: a plain SVG layered layout with no new dependency;
  - `VersionReview`: three-element rights, widened and narrowed lists, binder problems,
    automation and webhook sentences.
- `web/src/api/scripts.ts`.
- A script's identity shows as "Script: <title>" with a script icon wherever a principal
  is shown (activity, who has access). The principal row has `kind: "script"`; this is an
  assumption, to be checked in `PrincipalPicker` and the activity list.

**Tests (vitest):**

- `when.ts` vectors;
- each field's validation hints;
- the RunModal flow with a mocked API: preview shown, withheld preview text, error text;
- ActionSlot placements;
- admin pages render the shapes in §6.2.

**Done when:** `make test-web` is green, and the modal works against a running API with
the examples, checked by hand, with screenshots in the PR.

**Not F4's job:** any Go; a visual rule builder; script columns or badges (D14).

### E: examples (after F1–F3)

The examples go in `pock-projects/scripts/`. That repository is read-only for this spec's
author; its owner merges.

Common to every example:

- fictional data (Avengers Tower);
- `format.json`'s `requires.script_api: 1`, `components.scripts` listing them.

| Script | Does | Rights | Triggers |
|---|---|---|---|
| `create_project.lua` | wizard: name, kind, address (map), team (people); makes the five folders from `template/template.json`, the project database with operations, runs `seed_project`, tags | drive.read, drive.create, db.create, db.run {seed_project, set_twin}, tags.write {doc.kind}, events.emit {project_created} | action `new_menu` |
| `request_files.lua` | §7.4 | as there | action, hook, schedule |
| `inbox_tagger.lua` | on upload into Inbox: suggests `doc.kind:*` tags, applies the best one above a threshold, emits `file_classified` | drive.read, tags.write {doc.kind}, events.emit {file_classified} | `on file.created` |
| `handover.lua` | for selected Deliverables files: `add_reference` role "handover" pinned to version and sha256, view link | drive.read, db.run {add_reference}, links.create {view} | action `item_menu` |
| `stale_requests.lua` | weekly: finds `inbox.request:*` folders older than their due date with no files, tags `inbox.request:stale` | drive.read, search, tags.write {inbox.request} | `every` |
| `tidy.lua` | moves loose files at the project root into Inbox; trashes empty request folders older than 90 days (preview first) | drive.read, drive.move, drive.trash | action |

**Done when:** each example previews and runs against the test drive. One e2e test,
`TestScriptsExamplesRun`, loads the bundle from `examples/pock-projects-scripts/`, a copy
inside the drive repository so tests do not need the other repository.

### D: docs (last)

- Consolidate `docs/guide-scripts.md` (people), `docs/scripts.md` (operators and
  security), `docs/scripts-automation.md` and `docs/guide-scripts-wizards.md`.
- Regenerate the reference.
- Update the Typst document named in D15. Its path is in `decisions.md` (assumption: it
  sits under `docs/`).
- Mark `docs/scripts.md`'s known gaps that v2 closes.

## 9. Test plan and quality bar

### Commands

Each PR's description must show these green:

- `make test-api`:
  `cd api && go vet ./... && DRIVE_TEST_DATABASE_URL=… go test -count=1 -timeout 30m ./...`
- `make test-web`: `npm run typecheck && npm test -- --run`
- `cd api && go test ./internal/scriptapi -run TestScriptReferenceIsCurrent`
- `cd api && go test ./e2e -run 'TestScriptsNonInterference' -count=1`

### The harness is the gate

No PR merges into `feat/scripts-v2` if any of these fails:

- `TestScriptsNonInterference`;
- `…CoversEveryRoute`;
- `…CoversEveryOperation`;
- the automation worlds.

A team that cannot make a probe pass removes the op's registration, leaving it a stub, and
says so in its PR. It never weakens the probe.

### Mutation checks

Each team proves its probes can fail. Do each of these on a scratch commit that is never
pushed, run the harness, show the failure in the PR description, then revert.

- **F1:** in `drive.search`, drop the person filter. In `drive.nodes.move`, skip `could`.
  In `drive.store.set`, skip the Write check.
- **F2:**
  - deliver without the identity read check;
  - pass `data` without the allow-list;
  - give automation every slot.
- **F3:**
  - don't propagate the target's privacy;
  - return the target's raw error message;
  - accept inactive-step values unchecked.
- **F0:**
  - leave the preview's `run_started` in;
  - make `time.now` tick;
  - skip the qualifier check;
  - skip the binder check.

### CI sandbox job

The `build-and-deploy.yml` sandbox job's list of required tests
(`.github/workflows/build-and-deploy.yml:179-185`) gains:

- `TestRunnerNestedWorkerOnOneSlot` (F3, scriptexec);
- `TestScriptsAutomationStartsOnlySandboxed` (F2: automation refuses to start without
  the sandbox, as scripts do);
- `TestRunnerTimeIsFixed` (F0).

Each owner adds its own line to the `for want in …` list. That list is the one shared line
in that file, so append, never reorder. A missing or skipped required test fails the job,
as today.

### Quality bar

- Plain names and comments in the drive's style (complete sentences, no abbreviations).
- No new Go or npm dependency.
- No `TODO` without an issue reference.
- Every refusal names its reason in words a person reads.
- Every new error code is in `runFailure`'s map.

## 10. Out of scope (D14)

| Not built | Seam left for it |
|---|---|
| Outbound network | none in the worker by design (Landlock, seccomp); a future `net.fetch` would be a host op with a right qualified by host names, never worker sockets |
| Notifications subscribe | no `notify.*` op (S-31); `notify.send` stays in `later`; when the notifications PR lands, an op row with `Caller = PersonOnly`, which notifies only the person running it, fits the table without new plumbing |
| Script columns, badges and cards | `GET /nodes/{id}/actions` already returns per-item data; a `placement = "column"` would be a new placement value |
| Folder types | bindings are per folder; a folder type would be a binding created by a template, so S-05 still applies |
| A rule builder | `Rule` stays declarative and in the script (O5, O6); a builder would emit the same `who` table |
| LLM calls | as outbound network, plus a cost budget; none now |
| Undo of a run | each run's `writes` list (intent, outcome, node) is the input an undo would replay in reverse; no restore op exists, by D12 |
| Restoring or emptying the trash | D12; a `drive.trash` qualifier `restore` could be added later |
| Coalescing bursts of events | a `coalesce` key on `on` and a `coalesced` delivery state; S-10 cost note |
| Binding by folder managers | the binder check (S-05) is already per person; dropping `requireAdmin` on bind is the switch, once the owner decides |
| Passwords on script links | S-26 |

## 11. Rulings (F0)

Made by workstream F0 while building the foundation. Each is "what — why —
cost if wrong".

**Interfaces and seams**

- Ruling: the op handlers live in `core/scripts_ops*.go` behind `registerOp(name, do, plan)`; F1–F3 register theirs in `scripts_ops_f1.go`, `_f2.go`, `_f3.go`, whose rows answer `unavailable` "`<op>` is not built yet" until then — one file per team, no shared edits — a team that forgets to register keeps a stub, which `TestEveryOperationHasHandler` and the non-interference guard name.
- Ruling: the server's `when` evaluator is `scriptdecl.ActiveSteps(steps, values) []int` in `api/internal/scriptdecl/validate.go` (F3), and must pass `web/src/scripts/when_vectors.json`; until F3 it answers every step, which is unreachable because `parseSteps` refuses steps — one name for F3 and F4 to agree on — F3 renaming it costs a find-and-replace.
- Ruling: `binderActionNeed` (the `actions.call` part of the binder check) fails closed with "calling other scripts' actions is not built yet" until F3 sets it — the check must never pass a right it can't evaluate — `actions.call` can't be granted before F3.
- Ruling: automation seams are `Service.StartScriptAutomation`, `scriptAutomationChores` (periodic chores, only when automation is on), `syncSubscriptions` (a var F2 sets) and the empty route hooks `scriptAutomationRoutes`, `scriptStoreRoutes`, `scriptWizardRoutes`, plus `mcpserver.registerScripts` — so no team edits `routes.go`, `jobs.go` or `mcp.go` — none.

**Data**

- Ruling: migration 0101 adds `script_bindings.paused_reason_code text CHECK (IN ('needs_rebind','admin'))` beyond §5's SQL — the listing, the UI and F2's delivery gate need the kind of pause without parsing `state_reason` — one extra nullable column.
- Ruling: an approval that sends a right without an only-list grants the declared list, never "unrestricted"; a list may narrow, never widen (`scriptdecl.Grant`) — omission must not widen — an admin wanting fewer values must say so.
- Ruling: a chain's `writes` counts write calls, as the run's own 100 does (`ensure_path` making two folders is one) — one unit for both budgets — 200 calls can make more than 200 items (each call is bounded: `ensure_path` ≤ 10).

**Behaviour**

- Ruling: placeholders are `plan:<seq>` for a call's first planned item and `plan:<seq>.<n>` for the next ones (`ensure_path`), `<seq>` the call's number in the run — unique, and readable in the plan — a script can't guess one, and a real run refuses any (`invalid`).
- Ruling: a preview's plan is withheld from the person only for `drive.read_beyond_caller` (stored on the run with an internal `withheld` flag; admins see it); `drive.write_beyond_caller` alone still shows it, since its writes are what the person asked for — a plan of a write-beyond script can show names in folders the person can't list — same exposure as the run's own form (S-25).
- Ruling: an unlisted `db.run` operation is refused `forbidden` before the database is looked up (the right's only-list is the first check) — the answer then depends only on the script's grants, never on what the clicker can see — `TestScriptsDatabaseRun` now expects `forbidden` for an unlisted statement on a hidden database (was `not_found`); both leak nothing.
- Ruling: a run with no person (`caller.User == nil`) reads and writes as the script's identity alone, like a beyond run, and its result is for admins — there is no person whose access could bound it — such runs exist only with F2/F3.
- Ruling: `WriteGuarantee` keeps the "within one run, not across runs" caveat — it is still true — none.
- Ruling: `time.now()` is the run's start (fixed for the run); `time.format` takes a strftime subset (`%Y %m %d %H %M %S %a %b %j %%`) and an IANA zone — repeatable runs and previews — scripts needing other directives must wait.
- Ruling: `ctx.run.key` stays alongside the v2 fields — existing scripts read it — none.
- Ruling: `RevealedItem` gains `kind` — the modal shows folders and files differently — none.
- Ruling: the e2e helpers that bind in restricted folders now send `use_override: true` (the binder check is exercised by `TestScriptsBinderCheck` and `TestScriptsNeedsRebind`) — those tests are about other things — none.

**Response shapes (deviations from §6, for F4)**

- Ruling: error bodies stay the drive's flat shape `{error, message, problems?}` (the spec's `{error: {code, message, problems?}}` is not what the drive sends anywhere) — one shape drive-wide — F4 reads flat.
- Ruling: `POST …/runs` keeps `200` with the bare run, and invalid input stays `422` (spec: `202 {run}`, `400`) — the existing web client, MCP and tests read it so — F4 should read the bare run.
- Ruling: `POST /admin/scripts/{id}/bindings` keeps `201` with the bare binding; the new pause/resume answer `{binding}` as specified — existing callers — F4 tolerates both.
- Ruling: `paused_bindings` in an approve answer is `[{id, anchor_id, problems}]`, not bare ids; `binder_problems` in a review is `[{binding_id, problems}]` as specified — the UI can say why without a second call — a reader wanting ids maps `.id`.
- Ruling: `GET /admin/script-bindings` rows are `{id, script: {id, title, source, path}, folder: {id, name, uri}, state, state_reason, bound_with_override, created_by, created_at, actions, hooks, schedules}`; `created_by` is a user id — the spec named no shape for these two — none.

## 12. Rulings (F1)

- Ruling: moving a folder that holds items the person can't see is allowed — the drive's own move asks nothing of a folder's contents but holds, and the brief says "no weaker" than it — a person could move away a teammate's hidden subfolder by moving its parent (as they can in the drive today).
- Ruling: the drive's refusals of a move, rename, trash, tag, link or db.create are re-worded into one fixed sentence per kind (hold, seal, managed, protected, quota, taken name) — the drive's own messages can name an item below that the person can't see — a script author sees less detail than a person in the app.
- Ruling: a script can't move, rename or trash the folder it is bound to (`forbidden`) — the binding would silently follow or vanish — a script that wants to tidy its own folder can't.
- Ruling: a move answers one `not_found` when either end is hidden or missing, checked together — telling which end was hidden would be a signal (R4) — a script author gets a less precise error.
- Ruling: `drive.tags.list` answers the tags both the identity and the person see (by tag text); `drive.tags.suggest` runs `SuggestTags` as the person (as the identity with no person or with read-beyond) — its evidence is filtered by the actor's `drive_readable`, so counts carry nothing hidden from them — suggestions miss evidence only the identity could read.
- Ruling: `drive.links.create` takes no password, and `links.list` needs the person to hold Share or Manage on the item (unless read-beyond) — a password would sit in a script, a form or a log; a link's address and uses are not every reader's — scripts can't make password links.
- Ruling: `links.revoke` needs the link to be the identity's own and live, the item to pass the write checks, and the person to be able to make that link — anything else is the same `not_found` — a script can't revoke a link whose item has since become hidden from the person.
- Ruling: `DBCreateIn.Operations` is optional and enters the create's request hash only when non-empty — creates without it keep their idempotency hash — none.
- Ruling: `drive.db.create` has no harness control, only the "no write taken" probe and `TestScriptsDB` (niOpWhy, as F0 did for `db.run`) — the harness's reset deletes only folders runs made, and a database file inside one blocks it — a db.create leak would be caught by the e2e caller-rule tests, not the harness.
- Ruling: `drive.search` runs `Search` as the person (identity with no person or read-beyond) with `NoEvent`, keeps a hit only if the identity reaches it in the `search` scope by the read rule, re-bases scores on the best hit kept, and returns no totals — a `search.performed` under the person's name would be a trace of a script's read (R1); scores relative to a dropped hit would carry it — results can be fewer than `limit`.
- Ruling: `drive.store.set`/`delete` are explained in the general harness (niOpWhy) and proved in `TestScriptsNonInterferenceStore`, which adds the store's channel (another person's later run reading it, read as an admin) — no channel the general harness reads can show a store write — a store leak through some other channel would need its own probe.
- Ruling: the store's admin `DELETE` writes no event, like the store itself (S-18 "No events") — consistent — an admin's clearing is not in the audit log.
- Ruling: a preview's planned store values live in a per-run in-memory overlay dropped when the run's host is collected (`runtime.AddCleanup`), not on F0's host struct — F1 owns its files — none.

## 13. Rulings (F2)

- Ruling: a hook's delivery needs the identity to read the item *through this binding* (no restricted folder between the bound folder and the item), not merely to read it — a restricted folder stops the binding's grant, so whatever the identity reads past one comes from another binding of the same script — a hook never reacts inside a restricted subfolder of its folder unless also bound there.
- Ruling: no `script.delivery_dead` event (§6.3) — every event takes the next number of the one log and members read those numbers in activity, so an event written only on failure counts failures, which depend on what a hook read (`TestScriptsNonInterferenceAutomation` found it) — admins see dead deliveries in `/admin/scripts/automation` and `/admin/scripts/deliveries` only, with no push.
- Ruling: a delivery's later attempts write no `script.run_started` (`RunSpec.Again`) — how often a hook is retried depends on how it failed, which can depend on what it read — members see one start per delivery, not per attempt.
- Ruling: a hook's `script.run_started` is on the bound folder, not the event's item (S-29 said the item) — whether a delivery exists depends on the path and tags between the bound folder and the item, which only that folder's members are sure to see, and `ctx.folder` is the bound folder — a member of a subfolder only does not see hooks that ran on their items.
- Ruling: subscriptions are written on approve and bind even while automation is off; only deliveries and the follower's cursor wait for it — turning automation on later finds every hook and schedule — `TestScriptsAutomationOffTouchesNothing` checks deliveries and the cursor, not subscriptions.
- Ruling: per-binding bounds not in the spec: at most 500 queued deliveries (past that, skipped `backlog`, counted in `dropped`, with `fell_behind_at`), at most 60 starts a minute, and the binding served least recently goes first — one hostile uploader's folder can't starve the others or the follower — a busy, legitimate binding falls behind visibly and loses the overflow (admins can retry it).
- Ruling: `/admin/scripts/automation` subscriptions add `dropped` and `fell_behind_at`; deliveries keep `event_seq` as `event_id` (the log's place, as `script_chains.event_id`) — the "fell behind" state must be visible — readers ignoring extra fields lose nothing.
- Ruling: pause/resume for automation is the binding's own pause/resume; no separate routes — one switch per binding — an admin can't pause only a binding's hooks while keeping its actions.
- Ruling: `ctx.event.actor.kind` is `person` for an admin acting with override and `script` whenever the event's cause is a script run — the actor's identity is never shown — none.
- Ruling: a custom event is delivered only when the emitting script's repository owns the namespace at dispatch time — a forged `script.*` event (none can be written today) reaches nobody — none.
- Ruling: a custom payload value that parses as a uuid is nulled for a subscriber unless it reads that item through its binding — the emitter may name items the subscriber can't see — a payload carrying ids of unreadable items arrives with nulls.
- Ruling: the graph draws `calls` edges only once F3's `actions.call` lands; today `writes`, `emits` and `subscribes` — `actions.call` is F3's and a stub here — none until F3 merges.

## 14. Rulings (F3)

Each: the ruling — why — what it costs.

- Ruling: a `when` may name only an earlier step's `select`, `number` or `checkbox` field, and values compare as JavaScript's `String()` would (`2` and `2.0` are one number) — the web's `when.ts` and the shared vectors (`scriptdecl/testdata/when_vectors.json`, all 15 pass; none disagreed with this spec) — `when` on a text field is a declaration problem.
- Ruling: a step's activity is computed from the raw answers plus declared defaults, before field validation, and a value of an inactive step is dropped (never handed to the script, never a problem) — S-20, and the browser's own evaluation — none.
- Ruling: declared `default`s are applied by the server to missing or null answers; a `required` checkbox must be ticked (HTML's meaning) — a wizard and an MCP call then mean the same thing — none.
- Ruling: a `folder` value must be readable by the person along the whole path from the binding down to it, not only itself — an `under` glob matched on the names of folders the person can't see would tell them about those names — a folder reached only through a grant below a hidden folder can't be picked.
- Ruling: `people` accepts only active people (`kind = 'person'`, not disabled, not a script's identity); a guest picks no one; every refusal reads "pick people from the list" — `SearchPrincipals`'s rule — none.
- Ruling: the per-step validate route has the run's gate (404/403, token folder), is rate-limited per person, runs no code, writes no run, slot or event; the whole input is checked again by the run — S-20 — one extra request per step.
- Ruling: geocode answers are cached per person (key includes the user id) and a person searches at most once a second; the drive-wide one-a-second queue stays as coarse capacity — a shared cache answers faster for an address someone else looked up — more Nominatim requests. The route answers `results` and, for the web as it is, `items` too.
- Ruling: the `actions.call` only-list matches the call's `script#action` as written: `scripts/x.lua#go` and `src:scripts/x.lua#go` are different entries even when they name one script — the same spelling always means the same target (no source = the caller's own) — a script must spell its targets as its right does.
- Ruling: binding a script whose `actions.call` names itself (or a target not yet bound) fails the binder check — the check needs the target bound at or above the folder; bind targets first — a script can't be granted a call to itself.
- Ruling: without a source in the right, the binder check considers every bound script with that path — the check doesn't know the binding script's source — stricter, never looser.
- Ruling: every reason a call's target can't be found (no such script or action, not bound, `where` refuses, a folder the person can't see) is one `not_found` with one message — R4 and "hidden equals missing" — less helpful errors for authors (the admin's run record has the detail).
- Ruling: a nested run is detected from the calling run's record (`trigger = 'call'`); its timeout is the host call's deadline less 250 ms; it stops when the caller's call is cancelled (as a click whose request went away); the chain's `run_ms` is reduced by the wait so time is counted once — S-15, S-16 — one UPDATE per call.
- Ruling: a call is an approved effect like a write: its own `script.run_started` (trigger `call`) is on the folder, so a call made only where the clicker sees something is visible to that folder's observers (the harness treats a conditional call as a control) — S-16's records rule — authors must know that calling conditionally on hidden data shows.
- Ruling: what a call returns follows `forCaller` for a non-admin starter even when an admin clicked (a script error reads `failed`; `std.fail`'s words pass) — the caller script never learns more than a member would — admins read the nested run's record for detail.
- Ruling: in a preview, a withheld target's plan is not merged and the caller's result is withheld; merged items keep their op and get `via` and a renamed placeholder `plan:<seq>~<theirs>` — the caller's plan never shows what the person may not see; placeholders never clash — a target's placeholder in its result can't be used by the caller.
- Ruling: the MCP tools hide behind a receiving middleware that reads `s.Scripts` per request (not at `Handler` construction) — the switch can be turned on after the handler exists (tests do) — none.
- Ruling: `GET /webhooks/{id}/deliveries` orders by `created_at, seq, id` — ties (deliveries made in one transaction) came back in any order, which the harness read as a difference between worlds — none.

**Response shapes the server sends, compared with what the web branch tolerates (`web/src/api/scripts.ts`)**

- `options`: always `[{value, label}]` (web tolerates strings too).
- field `type`: always the new names (`select`, `checkbox`); web tolerates `choice`/`boolean`.
- `min`/`max`: a number for number fields, a `YYYY-MM-DD`/`today±N` string for dates, a count for people and tags (web: `number|string`).
- actions list: sends `script: {id, title, source, path}`, `preview`, `steps` and still `script_id`, `title`, `can_run` (web tolerates both).
- validate: `{ok, problems: [{field, message}], active_steps}` as the web reads it.
- geocode: both `results` and `items`; `address` per result as the web's `GeocodeMatch`.
- runs: `200` with the bare run (F0's ruling; web tolerates `202 {run}` too); invalid input `422` with `problems`.

## 15. Rulings (web)

The web workstream recorded no rulings of its own; it built against the shapes above with
mocks and tolerated both of a few. The integration (§16) replaced its mocks with the
server's real answers and kept one shape of each.

## 16. Rulings (integration)

Made while merging F1, F2, F3 and the web (`feat/scripts-v2`). Where two teams' rulings
or code disagreed about a security rule, the stricter behaviour wins.

**Contradictions reconciled**

- Ruling: a nested call takes a run slot (S-16 said it takes none) — with none, a replica
  could hold two live workers per slot, 1 088 MiB with the defaults against the 704 MiB the
  memory precondition promised — stricter on resources wins; a hook that calls an action
  needs `DRIVE_SCRIPTS_AUTOMATION_SLOTS ≥ 2` (so `SLOTS ≥ 3`), and a click's call waits for a
  slot like a click.
- Ruling: F3's "a target's placeholder in its result can't be used by the caller" now holds
  in the code: the result's `plan:<n>` is renamed to the merged `plan:<seq>~<n>`, which no
  operation of the caller accepts (`not_found`); before, the raw `plan:1` resolved to the
  caller's own first item — the ruling is the stricter reading — a caller can't preview acting
  on what a called action would make.
- Ruling: F2 deferred the graph's `calls` edges to F3, which didn't add them; the graph now
  draws binding → binding `calls` for each target in an `actions.call` only-list — F2's
  ruling's intent — none.
- Ruling: lists the harness compares are ordered at the source, never re-sorted after the
  fact: F3's order for `GET /webhooks/{id}/deliveries` (`created_at DESC, seq DESC, id`)
  stands and F1's `niSortDeliveries` is removed; the harness's own delivery loop sends in
  the log's order — a re-sort could hide an order that differs between worlds — none.
- Ruling: F0's response-shape rulings stand and the web follows them with no second shape:
  runs answer the bare run, a version's change is `change`, `paused_bindings` is
  `[{id, anchor_id, problems}]`, binding rows carry `created_by` as an id (the Bindings tab no
  longer prints it), fields use v2 type names and `{value, label}` options, geocode is read
  from `results` (the server keeps `items`, which the drive's location search predates) —
  the web's tolerances hid a real bug (the graph's node ids) — the web shows less where the
  server sends less (automation lists name scripts by path).

**Behaviour found while closing gaps**

- Ruling: `drive.events.emit` in a preview takes a planned item (F0's placeholders), with the
  checks of a planned write: the event declared, the item in the right's scope, the person
  able to write its nearest real folder unless the script may write beyond them — as F1's
  writes — none.
- Ruling: a preview's listing doesn't follow planned moves or renames (a planned folder moved
  into another lists empty until the run) — a preview may show less than the run, never
  something else — none.
- Ruling: the route guard covers every script route that is not a GET: an admin one must
  refuse a member, a non-admin one (`POST …/runs`, `POST …/validate`) is listed with the test
  that proves it — the GET-only guard missed F3's validate — none.
- Ruling: `drive.tags.list`'s intersection with the person's tags removes nothing today (the
  drive's effective tags don't depend on who reads them, and `h.target` needs the person to
  reach the item) — kept as a guard, tested — none.
- Ruling: a hook's F1 operations reach what its identity reads in the right's scope, including
  a restricted folder the same script is bound at (F0: no person, identity alone), while F2
  delivers a hook's events only through its own binding — the two answer different questions
  (what it may touch vs what it reacts to), both admin-granted; the stricter delivery rule is
  not extended to operations — a script bound at a folder and a restricted subfolder can, from
  the outer binding's hook, read the inner one; its record is admins' only.
