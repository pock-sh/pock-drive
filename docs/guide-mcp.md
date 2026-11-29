# MCP for the drive

`https://drive.example.com/mcp` is an MCP server that lets an AI agent (Claude,
Cursor, VS Code, or anything that speaks MCP) search, read and organise the
drive as you. It uses the same tokens and permissions as the HTTP API, and every
change it makes is recorded under your name with channel `mcp`.

## Connect

The quickest way is **Connect an app** in the drive: pick your client and it
makes a token and writes the configuration for you. To do it by hand, make a
token on the **Tokens** page and use one of these.

| | |
| --- | --- |
| URL | `https://drive.example.com/mcp` |
| Transport | Streamable HTTP |
| Auth | `Authorization: Bearer odt_…` (no OAuth) |

> **Tip:** start with a read-only token. The agent can then search and read
> but every write tool fails with `forbidden`; make a second token without
> `read_only` when you want it to file things.

**Claude Code**

```sh
claude mcp add --transport http pock-drive https://drive.example.com/mcp \
  --header "Authorization: Bearer $DRIVE_TOKEN"
```

**Claude Desktop** reads local servers from `claude_desktop_config.json`;
`mcp-remote` bridges to the drive (it needs Node.js). Claude Desktop's
**Connectors** screen only adds servers that sign in with OAuth, which the
drive doesn't offer, so use the config file:

```json
{
  "mcpServers": {
    "pock-drive": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "https://drive.example.com/mcp", "--header", "Authorization:${AUTH_HEADER}"],
      "env": { "AUTH_HEADER": "Bearer odt_…" }
    }
  }
}
```

**Cursor** (`~/.cursor/mcp.json`, or `.cursor/mcp.json` in a project):

```json
{ "mcpServers": { "pock-drive": { "url": "https://drive.example.com/mcp", "headers": { "Authorization": "Bearer odt_…" } } } }
```

**VS Code** (`.vscode/mcp.json`):

```json
{ "servers": { "pock-drive": { "type": "http", "url": "https://drive.example.com/mcp", "headers": { "Authorization": "Bearer odt_…" } } } }
```

## Check it works

Ask the agent "what's in my top folder on the drive?". It should call
`list_folder`. Or call the server yourself:

```sh
curl -sS -X POST "$DRIVE/mcp" -H "Authorization: Bearer $DRIVE_TOKEN" \
  -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

The answer is a Server-Sent Events line, `data: {"jsonrpc":"2.0","id":1,"result":{"tools":[…]}}`.
Without a token the server answers 401 `no bearer token`.

## Tools

Ids can be given as the item id or its drive URI (`https://drive.example.com/n/<id>`).
Tools marked read-only never change anything.

| Tool | Read-only | Arguments | Does |
| --- | --- | --- | --- |
| `search` | yes | `query`, `folder_id`, `tags`, `types` (e.g. `["folder"]`), `limit` (20, at most 50), `cursor` | Find files and folders by meaning and keywords, including text inside documents and what images show. Folders and files whose name is, starts with, or has every word of the query come first (`name_match` says how), folders before files. Each result has its `path` and an absolute `relevance` (0-1); snippets say where each matched, with times for video and audio. |
| `find_passages` | yes | `question`, `folder_id`, `k` (8, at most 30) | Ask a folder: the passages under a folder (or in one file) that best answer a question, with file, path, page and a link. Cite them. |
| `find_similar` | yes | `id`, `k` (8, at most 30) | Files about the same thing as one file, with a similarity from 0 to 1. Copies aren't included. |
| `list_folder` | yes | `folder_id`, `cursor`, `tags` | A folder's children, folders first, 200 a page. With `tags`, everything below the folder that matches. |
| `get_item` | yes | `id` or `path` | One item: its folder path, version count, creator and map location. |
| `read_text` | yes | `id`, `offset` | The text the drive extracted from a file, in pages of up to 60,000 bytes; continue with `next_offset`. |
| `recent_activity` | yes | `id`, `limit` | An item's history, or with no `id` the items changed most recently. |
| `list_tags` | yes | `prefix`, `q`, `folder_id` | The tags in use and how many items carry each. Call before tagging. |
| `suggest_tags` | yes | `id` | Tags a file probably wants, from the files most like it. Applies nothing. |
| `create_folder` | no | `name`, `parent_id` | Make a folder. |
| `write_text_file` | no | `name`, `content`, `parent_id`, `conflict`, `mime` | Create a text file up to 32 MiB, or by default save a new version of the file with that name. |
| `rename_item` | no | `id`, `name` | Rename in place. |
| `move_item` | no | `id`, `parent_id` | Move into another folder. |
| `trash_item` | no | `id` | Move to the trash (restorable in the web app). |
| `tag_items` | no | `ids`, `add`, `remove`, `set`, `strict` | Add, remove or set tags on items. |
| `set_location` | no | `id`, `lat`, `lon`, `label`, `heading`, `scale`, `height`, `clear` | Put an item on the map, or clear it. |
| `share_link_create` | no | `id`, `mode`, `expires_in_days` (7), `password`, `message` | Make a public share link. Anyone with the URL can open it. |
| `database_describe` | yes | `id`, `version_id` | A SQLite database's tables, columns, keys, row counts, named statements, version, `seq` and `can`. Databases only. |
| `database_query` | yes | `id`, `sql`, `params`, `version_id`, `limit` (200, at most 200) | One read-only SQL statement with named parameters; `truncated` says there were more rows. Databases only. |
| `database_changes` | yes | `id`, `after`, `limit` (100) | The commits after a `seq` cursor, oldest first. Databases only. |
| `database_run` | no | `id`, `operation_id`, `base_version_id`, `statements` (each `{name, params}`, `{name, param_sets}` or `{operation, params}`) | Run registered statements and operations as one transaction that commits a new version; retry with the same `operation_id`. Databases only. |
| `database_create` | no | `folder_id`, `name`, `schema_sql`, `statements`, `editors_edit_rows`, `protected`, `operation_id` | Create a SQLite database in a folder. Databases only. |
| `database_set_statements` | no | `id`, `statements`, `operations` | Replace the named statements and, if given, the registered operations (manage right). Databases only. |
| `database_migrate` | no | `id`, `operation_id`, `base_version_id`, `sql` | Change the schema with a script (manage right). Databases only. |
| `list_plugins` | yes | none | The installed plugins, their folder bindings, the endpoints they serve and the tools they add. |
| `run_plugin_action` | no | `binding_id`, `action_id`, `input`, `wait` (true) | Run one action of a plugin bound to a folder; by default waits up to 90 seconds for it to finish. |
| `my_notifications` | yes | `view` (`inbox`, `unread`, `done`), `kind`, `cursor`, `limit` (30, at most 50) | Your notifications (the bell): uploads through upload links you're told about, things shared with you directly, links you were added to. Rows about something you can't open now are left out. Notifications only. |
| `mark_notifications_read` | no | `ids` or `all` | Mark some or all of your notifications read; returns how many unread are left. Notifications only. |
| `script_actions` | yes | `folder_id` (id, URI or `/path`) | The script actions on a folder you may see, with `can_run`, `preview` (`available`, `withheld` or `none`), the wizard's `steps` and an `input_schema` (JSON Schema) of the whole input. Scripts only. |
| `run_script_action` | no | `folder_id`, `binding_id`, `action`, `input`, `preview`, `request_id` | Run one action as you, or with `preview: true` plan its changes and make none. Answers `run_id`, `state`, `result` (null when `withheld`), `error`, `plan` and `revealed`. Scripts only. |

The `database_*` tools exist only when the operator has turned databases on
(`DRIVE_DATABASES=1`); otherwise they aren't listed and calling one fails
with "unknown tool". Send each `database_*` call as a POST of its own (one
`tools/call`, its arguments at most 1 MiB): one in a JSON-RPC batch is
answered with an error saying so, and a larger POST gets HTTP 413. See
[Databases: query and write SQLite files](guide-databases.md).

The two notification tools are there only when the operator has turned
notifications on (`DRIVE_NOTIFICATIONS=1`); otherwise they aren't listed and
calling one fails with "unknown tool". See [Notifications](guide-notifications.md).

The `script_*` tools exist only when the operator has turned scripts on
(`DRIVE_SCRIPTS=1`); otherwise they aren't listed and calling one fails with
"unknown tool". They are the web app's action menu and wizard: the same
checks as a click (who may run it, the token's folder, the input checked on
the server, the run recorded under your name, the same events), and you read
a run exactly as the person who clicked would (see
[Wizards](guide-scripts-wizards.md)). A read-only token runs no action
(`forbidden`); a folder-limited token runs only actions whose script is
attached inside its folder. Preview first, show the plan, then run.

The server also gives the agent short instructions: what ids and URIs are,
which tool to use for what, and to reuse existing tags.

## What it may do

The agent can do exactly what the token can, no more:

- A **read-only** token makes every write tool fail with `forbidden`.
- A token with a **folder** (`root_node_id`) sees only that folder; `list_folder`
  with no `folder_id` starts there.
- Your **role** on each item still applies: a viewer can't rename, and
  `share_link_create` needs the item's `manager` role and the `public_links`
  (or, for `mode: upload`, `upload_links`) capability.
- Files an integration manages, and items in sealed or held folders, refuse
  changes.

## When a tool fails

A failed call is a tool result with `isError: true`. Its text starts with the
same error code as the [HTTP API](start-here.md#errors), sometimes followed by
`: ` and a sentence saying why:

```json
{"content": [{"type": "text", "text": "not_found"}], "isError": true}
```

| Text starts with | Means |
| --- | --- |
| `not_found` | It doesn't exist, or you can't see it. |
| `forbidden` | Not allowed: a read-only token, not enough role, or a missing capability. |
| `name_conflict` | That name is taken in the folder. |
| `version_conflict` | The file changed while you were writing it. Read it again. |
| `locked`, `managed`, `legal_hold`, `retention_period`, `writes_paused` | The item can't be changed now. Don't retry. |
| `invalid` | An argument breaks a rule; the sentence says which. |
| `similar_tag_exists` | `tag_items` with `strict`: a near-duplicate tag exists; the JSON after the text lists it. |
| `internal error` | Something failed on the drive's side. Try again later. |

A 401 from the server itself (not a tool result) means the token is missing,
revoked or expired. A 503 `access_unavailable` means the access decider
couldn't be reached to check it: the token is fine, try again shortly.

## Limits

- `read_text` returns what the drive has **extracted**, not the original bytes.
  A file that hasn't been indexed yet answers with a `note`; `find_passages`
  may still find it by name.
- `write_text_file` is for text. Upload binary files with the
  [HTTP API](guide-files.md).
- There is no delete beyond the trash, and no permission changes.
- `/mcp` isn't rate-limited, but each call does the same work as the API call
  behind it: prefer `search` and `find_passages` over listing large folders.

See also [Start here](start-here.md) for tokens and
[HTTP API reference › MCP](api.md#mcp).
