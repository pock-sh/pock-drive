# Wizards, and actions that call actions

A script's action can ask for its input over several screens: a **wizard**.
A "Create project" button opens it, the person fills in a step at a time,
sees a preview of what will change, and confirms. This page is for people
who write scripts; [Scripts](guide-scripts.md) covers the basics.

## Declaring steps

An action has a `form` (one screen) or `steps` (a wizard), never both.

```lua
create = {
  label = "Create project", placement = { "new_menu" }, where = "subtree",
  who = { run = { min_role = "editor" } },   -- who may run it; admins by default
  steps = {
    { title = "The project", fields = {
      { name = "name", type = "text", label = "Name", required = true, max_length = 40 },
      { name = "kind", type = "select", label = "Kind", default = "house",
        options = { { value = "tower", label = "A tower" }, "house" } } } },
    { title = "The tower", when = { field = "kind", is = "tower" }, fields = {
      { name = "floors", type = "number", label = "Floors", required = true, integer = true, min = 1, max = 120 } } },
    { title = "Where and who", fields = {
      { name = "site", type = "address", label = "Site", countries = { "US" } },
      { name = "team", type = "people", label = "Team", max = 3 },
      { name = "home", type = "folder", label = "Put it in", under = "binding:Projects/*" } } },
  },
  run = function(ctx, input) … end,
}
```

- 1 to 10 steps; each has a `title` (60 characters), an optional
  `description` (300) and 1 to 20 fields. Field names are unique across the
  steps, 40 fields at most in all.
- `when` shows a step only for some answers to an earlier step's `select`,
  `number` or `checkbox` field: exactly one of `is`, `is_not`, `any_of` (1
  to 50 values) or `checked` (checkbox only). Values compare as text, the way
  the web app shows them (`2` and `2.0` are the same number).
- A step that `when` hides doesn't count: its fields aren't asked for, and
  any value typed into them before the person changed their mind is dropped
  before the script runs.

## Field types

| Type | Value the script gets | Options |
| --- | --- | --- |
| `text` | string, trimmed | `max_length` (1 to 1000, default 200), `pattern` (the whole value must match), `placeholder`, `secret` |
| `textarea` | string (new lines kept) | `max_length` (up to 10000, default 2000) |
| `number` | number | `min`, `max`, `integer`, `step` |
| `select` | one of the option values | `options`: up to 50, each a string or `{ value, label }` |
| `checkbox` | boolean | a `required` checkbox must be ticked |
| `date` | `YYYY-MM-DD` | `min`, `max`: a date, `today` or `today+N` / `today-N` |
| `tags` | list of tags | `prefix` (every tag starts with it), `max` (1 to 20) |
| `people` | list of person ids | `max` (1 to 50, default 1) |
| `folder` | a folder id | `under` (`binding:<glob>`), `caller_role` (`viewer` by default) |
| `address` | `{label, line1, locality, region, postcode, country, lat, lon, pin_source}` | `countries` (ISO codes); `required_parts` (any of `line2`, `region`, `postcode`: the address must have them too, checked at its step) |

Every field takes `name`, `label`, `help`, `required` and `default`
(applied by the server when the value is missing). `choice` and `boolean`
are older names for `select` and `checkbox`.

## What the server checks

The browser checks as the person types; the server decides. Every rule
above is checked again on the server, the whole input on every run, and
the input is at most 64 KiB. Beyond the declaration, references are checked
**as the person running the action**:

- a **folder** must be one they can open, with at least `caller_role`, inside
  the folder the script is attached to (and its `under`), with every folder
  on the way theirs to open too;
- **people** must be active people anyone who shares could pick (not a
  service account or a script's identity; a guest can pick no one);
- **tags** must be valid tags with the field's prefix.

A folder or person the person can't see reads exactly like one that doesn't
exist ("pick a folder you can use", "pick people from the list").

### The per-step check

`POST /api/v1/nodes/{id}/actions/{binding}/{action}/validate`

```json
{ "input": { "name": "Stark", "kind": "tower" }, "step": 0 }
```

checks the answers so far, up to `step` (omit it for every step), and
answers `200 {"ok": false, "problems": [{"field": "floors", "message": "…"}], "active_steps": [0, 1, 2]}`.
It runs no script code, records nothing and sends no event; it has the same
gate as a run (404 for an action you can't see, 403 for one you can see but
not run, or beyond your token's folder) and is rate-limited per person. A run
that fails the check answers `422 invalid` with the same `problems`.

### Address search

`GET /api/v1/geocode?q=` (only on Enter, never as someone types) answers
`{"results": [{"label", "lat", "lon", "bbox", "address": {"line1", "locality", "region", "postcode", "country"}}]}`
(also as `items`, the older name), at most 6. Searches are cached for the
person who made them only, at most one a second per person; when the
geocoder is off or down the answer is `501 not_configured` or
`503 access_unavailable`, and the person can type the address and drop the
pin instead (`pin_source: "manual"`).

## The actions list

`GET /api/v1/nodes/{id}/actions` gives each action its `steps`, its
`script` (`{id, title, source, path}`) and `preview`: `available`,
`withheld` (the script reads beyond the person, so only admins see its
plan) or `none` (it changes nothing).

## Preview

`POST …/runs` with `"preview": true` runs the action with every change
planned and none made, and no event. The wizard's last screen shows the
plan's sentence and items; Confirm runs it again, for real, and the real run
checks everything again (the gate, the rights, every input, the folder as it
is now). The screen says so, on the wizard's last step and on the confirm
screen: the result can differ from the preview if anything changed
meanwhile. The drive's checks at the real run are the ones that count;
nothing carries over from the preview.

## Calling another script's action

Direct calls are a separate part, off unless `DRIVE_SCRIPTS_CALLS=1`; a pilot
leaves them off. To set off another script without them, emit one of your
declared events and let its hook take it.

```lua
local r = drive.actions.call("projects:scripts/create_project.lua", "create", { name = "Stark" }, { folder = id })
-- r = { result = …, run = "<run id>", withheld = false }
```

- The calling script needs the right `actions.call` naming the target
  exactly as the call spells it: `{ "actions.call", "binding", { "projects:scripts/create_project.lua#create" } }`.
  Without a source, the caller's own source is meant, and the right must
  spell it the same way. Binding the caller needs the target bound at or
  above the folder already, with a run rule that admits the admin binding it.
- The target runs as itself (its rights, its binding), for the **same
  person**: its `who.run` must admit them on that folder, and their token's
  folder must cover it. In a run with no person (a hook or a schedule), the
  target's `who.run` must say `automations = true`.
- Its input is checked exactly as a click's.
- It runs one level down the same chain, within the caller's remaining time,
  and can't call another action itself. A run makes at most 5 calls; the
  sixth fails with `quota` and the run goes on. It has its own run record
  (`trigger: "call"`), readable by the person and admins.
- The caller learns no more than the person would. A target whose run is
  withheld from the person (it reads or writes beyond them) answers exactly
  `{ withheld = true }`, however it ended, and only once half the caller's
  remaining time is up (the target's own limit); from then on the caller's
  result is withheld too, and every later call it makes answers the same.
  Otherwise a failure raises `script_failed` with `std.fail`'s words, or a
  generic code.
- In a preview the target previews too; its planned items join the caller's
  plan with `via` naming it.

## Assistants (MCP)

With scripts on, the MCP server offers `script_actions` (the actions on a
folder, with an `input_schema` built from the fields) and `run_script_action`
(run or preview one). They are the same calls as the routes above, so an
assistant gets exactly what its person would. See [MCP](guide-mcp.md).
