# Scoped Plugin System & Nested Pinning

Pock Drive's plugin system separates **reusable plugin definitions** from **folder-scoped bindings** so a single plugin can power targeted workflows across any number of managed Drive folders or `DRIVE_HOST_MOUNTS` directories.

---

## Core Concepts

### 1. Plugin Definitions (`plugins`)
A plugin manifest declares:
- **Runtime**:
  - `worker` — runs a sandboxed **Psychoscript** recipe on the Unified Worker Mesh (`pock-worker`), automatically routed to any online worker advertising `required_caps` (e.g., `["psychoscript.v1", "media.download"]`).
  - `webhook` — POSTs a signed JSON payload (`X-Pock-Plugin-Signature`) to an external HTTP endpoint with a single-use, expiring, HMAC-signed `upload_url` so the webhook can write one file straight back into the scoped folder, saved as the person who ran the action.
- **UI Actions (`ui_actions`)**: Declarative toolbar buttons & form field schemas (`url`, `text`, `boolean`, `select`) rendered natively in GPUI modals **only inside folders matching a binding's scope**.
- **Command Palette (`cmd_k_template`)**: Each enabled binding automatically registers a targeted `⌘K` / `Ctrl+K` quick action (e.g. `"Download to {{folder_name}}"` → **`Download to memes`**). Binding the same plugin to `/private/clips` later automatically adds **`Download to clips`**.
- **Custom REST & Web Routes (`routes`)**:
  - Authenticated REST API endpoints under `/api/v1/p/{binding_id}/*`
  - Authenticated Web routes/forms under `/p/{binding_id}/*`
- **Dynamic MCP Tools (`mcp_tools`)**: Every enabled binding dynamically registers concrete tools on `/mcp` (e.g., `memes_downloader_download`) with full JSON Schema, alongside generic `list_plugins` and `run_plugin_action`.
- **Main Event Bus (`event_subscriptions`)**: Subscribes to Drive events (`file.created`, `folder.created`, `node.*`, `plugin.action.completed`, etc.) filtered by scope, and emits `plugin.action.started`, `file.created`, `plugin.action.completed`, and `plugin.action.failed` back onto the main SSE/event bus.

### 2. Folder-Scoped Bindings (`plugin_bindings`)
A binding connects a `plugin_id` to a Drive `scope_path` (e.g., `/public/memes` or `/private/clips`):
- Resolves against both **managed Drive folders** and **host-mounted folders** (`DRIVE_HOST_MOUNTS`).
- Supports exact folder matching (`recursive: false`) or subtree matching (`recursive: true`).
- Carries per-binding JSON `config` (e.g., `{"max_height": 1080, "reject_audio_only": true, "cookies_file": ""}`).

---

## Built-in Plugin: `pock.media-downloader`

Downloads videos, shorts, clips, and direct media from YouTube, X/Twitter, Reddit, TikTok, Instagram, Twitch, Streamable, Imgur, Discord, and direct links using `yt-dlp` + `ffmpeg` on `pock-worker`.

### Capabilities Required
- `psychoscript.v1`
- `media.download` (auto-detected when `yt-dlp` is installed on any worker)

### Default Binding (`/public/memes`)
When `/public/memes` exists at boot, Pock Drive auto-seeds the `memes-downloader` binding:

| Surface | Target |
|---|---|
| **Scoped Folder UI** | Primary **Download** button appears ONLY inside `/public/memes` |
| **Command Palette (`⌘K`)** | `Download to memes` (`/public/memes · Media Downloader`) |
| **Custom REST API** | `POST /api/v1/p/memes-downloader/download` |
| **Binding Status API** | `GET /api/v1/p/memes-downloader/status` |
| **Generic Action API** | `POST /api/v1/plugins/memes-downloader/actions/download` |
| **Web Quick Form** | `GET /p/memes-downloader` |
| **Dynamic MCP Tool** | `memes_downloader_download(url, filename?, audio_only?)` |

### Triggering a Download via REST API

```bash
# Synchronous (?wait=true waits up to 120s for worker completion)
POST https://drive.harrison-lisa.com/api/v1/p/memes-downloader/download?wait=true
Authorization: Bearer <YOUR_POCK_DRIVE_API_TOKEN>
Content-Type: application/json

{
  "url": "https://x.com/user/status/1234567890",
  "filename": "optional_custom_name",
  "audio_only": false
}
```

**Response (`200 OK` when `wait=true`, `202 Accepted` when async):**
```json
{
  "id": "run-uuid",
  "binding_id": "memes-downloader",
  "plugin_id": "pock.media-downloader",
  "action_id": "download",
  "scope_path": "/public/memes",
  "status": "done",
  "created_node_id": "...",
  "created_filename": "1234567890.mp4",
  "run_ms": 1840
}
```

For async calls, poll `GET /api/v1/plugins/runs/{run_id}` or subscribe to `/api/v1/stream` for `plugin.action.completed` / `file.created`.

---

## Managing Plugins & Bindings

Manage plugins visually in **Settings → Plugins** (`/settings/plugins`) or via REST:

| Method & Path | Description |
|---|---|
| `GET /api/v1/plugins` | Full overview: installed plugins, bindings, `⌘K` quick actions, recent runs, and Event Bus log |
| `POST /api/v1/plugins` | Register or update a custom Psychoscript or Webhook plugin (admin) |
| `DELETE /api/v1/plugins/{id}` | Remove a custom plugin and its bindings (admin) |
| `GET /api/v1/plugins/bindings` | List bindings with resolved `target_node_id`, REST/Web bases, and MCP tool names (admins see all; others only those whose folder they can open, with secret config values hidden) |
| `POST /api/v1/plugins/bindings` | Bind a plugin to a folder path (`{plugin_id, scope_path, label?, recursive?, config?}`) |
| `PATCH /api/v1/plugins/bindings/{id}` | Update scope, label, config, or pause/enable a binding |
| `DELETE /api/v1/plugins/bindings/{id}` | Remove a binding |
| `GET /api/v1/nodes/{id}/plugins` | Return scoped UI actions active for a specific folder |
| `GET /api/v1/plugins/runs` | List recent plugin runs (`?binding_id=...&limit=30`) of the bindings the caller can see |

---

## Nested Pinning

Pock Drive supports pinning **any folder** — including deeply nested managed folders and **host-mounted folders** (like `/public/memes`):
- Click the **Pin** button in any folder's top bar, or right-click a folder → **Pin to sidebar**.
- When both a parent and child folder are pinned (e.g., `/public` and `/public/memes`), the sidebar automatically renders a **nested pin hierarchy** with indentation and guide lines.
- When a nested folder is pinned standalone, its parent path breadcrumb (`public`) is displayed cleanly underneath the folder name.
