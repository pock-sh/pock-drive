<div align="center">
  <img src="site/public/assets/pock-drive-logo.svg" alt="Pock Drive Logo" width="84" height="84" />
  <h1>Pock Drive</h1>
  <p><strong>Your private cloud drive, running everywhere.</strong></p>
  <p>Self-hosted file storage, native Rust GPUI desktop &amp; WebGPU apps, Ed25519 federation, post-quantum P2P transfers, and local multimodal AI — with zero vendor lock-in.</p>
  <p>
    <a href="https://drive.pock.sh"><strong>drive.pock.sh</strong></a>
    &nbsp;·&nbsp;
    <a href="https://drive.pock.sh/app"><strong>Online Client</strong></a>
    &nbsp;·&nbsp;
    <a href="https://drive.pock.sh/drop"><strong>P2P Drop</strong></a>
    &nbsp;·&nbsp;
    <a href="https://drive.pock.sh/try"><strong>Browser Sandbox</strong></a>
    &nbsp;·&nbsp;
    <a href="docs/cli.md">CLI Docs</a>
    &nbsp;·&nbsp;
    <a href="docs/api.md">API Docs</a>
    &nbsp;·&nbsp;
    <a href="https://github.com/pock-sh/pock-drive/releases">Releases</a>
  </p>
</div>

<br />

<p align="center">
  <img src="site/public/assets/showcase-library.png" alt="Pock Drive Media Library Grid" width="100%" />
</p>

---

## Quick Install

Run the interactive **Lite Setup Wizard** to choose your install target, set your Drive name, logo, and starter theme, optionally mount an existing folder live, register a native OS background service, and enable signed automatic updates:

```bash
# macOS / Linux (interactive installer)
curl -fsSL https://drive.pock.sh | bash

# Homebrew (macOS / Linux)
brew install pock-sh/tap/pockd        # standalone CLI + P2P + terminal previews
brew install pock-sh/tap/pock-drive   # self-hosted server + Web UI
```

```powershell
# Windows (PowerShell)
irm https://drive.pock.sh | iex
```

> Or jump straight in from your browser: **[drive.pock.sh/app](https://drive.pock.sh/app)** (connect to any server), **[drive.pock.sh/drop](https://drive.pock.sh/drop)** (zero-login encrypted P2P transfer), or **[drive.pock.sh/try](https://drive.pock.sh/try)** (100% local WASM sandbox).

### Modular Install Targets

Every server includes the built-in Web UI and `/s/*` share pages by default (`DRIVE_SERVE_WEB=true`). Pass flags to automate or pick specialized deployments:

| Target | Command | Description |
| --- | --- | --- |
| **Server + Web UI** *(default)* | `curl -fsSL https://drive.pock.sh \| bash -s -- --server --yes` | Single binary with embedded GPUI WebGPU app, SQLite, and OS service |
| **`pockd` CLI** | `curl -fsSL https://drive.pock.sh \| bash -s -- --cli --yes` | Fast, zero-dependency terminal client for files, search, shares & server ops |
| **Native Desktop App** | `curl -fsSL https://drive.pock.sh \| bash -s -- --client --yes` | Native Metal / Vulkan / DX12 client (`Pock Drive.app` on macOS) |
| **All-in-One** | `curl -fsSL https://drive.pock.sh \| bash -s -- --all --yes` | Installs both the background server and native desktop app |
| **Headless API + Edge Web** | `curl -fsSL https://drive.pock.sh \| bash -s -- --server --no-web --web-url https://drive.example.com --yes` | Disables built-in HTML; resolves share links via Cloudflare Edge |
| **Cloudflare Edge Bundle** | `curl -fsSL https://drive.pock.sh \| bash -s -- --edge --yes` | Static WebGPU frontend + `_worker.js` ready for `npx wrangler deploy` |
| **Standalone Browser WASM** | `curl -fsSL https://drive.pock.sh \| bash -s -- --browser --yes` | Full Go + SQLite + WebGPU app running 100% locally in any browser |
| **Compute Worker Node** | `curl -fsSL https://drive.pock.sh \| bash -s -- --worker --server-url https://drive.example.com --yes` | Dedicated media / GPU worker (`ffmpeg`, `yt-dlp`, Whisper, embeddings) |
| **Docker Compose** | `cd deploy && docker compose up -d` | Multi-stage single-binary container with persistent volumes |

---

## Interface Tour

<table>
  <tr>
    <td width="50%">
      <img src="site/public/assets/showcase-columns.png" alt="Virtualized Column View and QuickLook Inspector" width="100%" />
      <p align="center"><strong>Virtualized Columns &amp; QuickLook Inspector</strong><br />120fps windowed Miller columns with uncropped photography &amp; video previews.</p>
    </td>
    <td width="50%">
      <img src="site/public/assets/showcase-search.png" alt="Universal Command+K Hybrid Search" width="100%" />
      <p align="center"><strong>Universal <code>⌘K</code> Hybrid Search</strong><br />Phrase quotes, <code>-exclude</code>, <code>ext:</code>/<code>type:</code> operators, fuzzy typo recovery, and local AI vectors.</p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="site/public/assets/showcase-transfers.png" alt="Post-Quantum Direct Send Transfers" width="100%" />
      <p align="center"><strong>Direct Send &amp; Post-Quantum P2P</strong><br />LAN discovery plus 7-character X-Wing WebRTC browser drops with zero server visibility.</p>
    </td>
    <td width="50%">
      <img src="site/public/assets/showcase-themes.png" alt="Live Theme Studio" width="100%" />
      <p align="center"><strong>Live Theme Studio &amp; Structural Skins</strong><br />Swap layouts, palettes, typography, logos, and live GPU backdrop shaders in one click.</p>
    </td>
  </tr>
</table>

---

## Key Features

- **Zero-Auth Post-Quantum P2P Drops (`pockd send` ↔ `drive.pock.sh/drop`):** End-to-end encrypted terminal-to-terminal (`X-Wing ML-KEM-768 + X25519` + `XChaCha20-Poly1305`) and terminal-to-browser (`P-256 AES-256-GCM`) transfers with automatic LAN direct TCP upgrade, offline `--lan` UDP discovery, streaming folders & stdin pipes, terminal QR codes, pre-transfer destination prompts, durable room reconnect across IP switches (`DropRelay` Durable Object), cryptographic prefix-diff resume verification, and `--keep-open` multi-receiver hosting.
- **Rich Terminal & Remote Previews (`pockd preview` & `pockd://`):** Zero-auth Kitty Graphics (`APC G`), iTerm2 (`OSC 1337`), `tmux` DCS passthrough, and truecolor half-block (`▀`) image previews—plus multi-image `--grid` contact-sheet mosaics, flicker-free `--watch` live walls (`CSI ? 2026`), Rex split-pane reuse (`--rex`), and a native macOS `pockd://` URI handler (`pockd install-url-handler`) for clicking remote or P2P links straight into Preview.
- **Native GPU UI Everywhere:** Built in Rust with GPUI — compiles to native macOS Metal, Linux Vulkan, Windows, and WebGPU WASM from one codebase (`ui/`).
- **Cinema Video Player:** Native macOS `AVPlayerLayer` and interactive Web player with custom HUD, subtitle tracks, playback speed, auto-resume, Up Next, and full keyboard shortcuts (`Space`, `J`/`K`/`L`, `←`/`→`, `F`, `M`).
- **Live Host-Folder Passthrough:** Browse existing disks and media libraries directly (`DRIVE_HOST_MOUNTS="Studio=/Volumes/Media"`) without duplicating terabytes into blob storage.
- **Native OS Disk Mounts & Protocols:** Mount drives into macOS Finder, WebDAV (`/dav`), SFTP, and Model Context Protocol (`/mcp`) for AI agents.
- **Sovereign Federation & Zero-Knowledge Storage:** Link friends' servers with Ed25519 `pock-peer://` invites, sign in via short-lived cryptographic assertions, run blind encrypted mutual backups (`POCKBKP v1`), and lock personal folders in client-encrypted vaults (`POCKVLT v1`).
- **Plugins, Extensions & Live Downloads:** Built-in Media Downloader (`yt-dlp`) streams live download progress directly onto preview cards in Grid, List, and Column views, backed by local or remote GPU workers.
- **Native OS Services & Signed Auto-Updates:** First-class background daemon registration across **macOS `launchd`**, **Linux `systemd`**, and **Windows SCM** (with automatic **Task Scheduler** fallback for non-admin accounts), plus SHA-256 verified self-updates and a Sparkle feed at [`https://drive.pock.sh/appcast.xml`](https://drive.pock.sh/appcast.xml).

---

## `pockd` CLI

A fast, standalone Go CLI (`api/cmd/pockd` — full guide in [docs/cli.md](docs/cli.md)) for P2P drops, terminal previews, scripting, and Drive management — install via `brew install pock-sh/tap/pockd` or `curl -fsSL https://drive.pock.sh | bash -s -- --cli --yes`.

```bash
# Zero-auth Post-Quantum P2P transfers & live secret/key sharing (no login required!)
pockd send --preview ./4k-master.mov      # seekable browser stream + CLI code + QR
pockd receive 742-amber-fox               # prompts for destination; resumes cleanly across IP drops
pockd secret send .env                    # burn-after-read zero-disk .env/key drop (+ ?secret=1 UI)
pockd secret live .env                    # live bidirectional E2EE .env sync (CLI <-> CLI or Browser)
eval "$(pockd secret recv <code> --env)"  # load keys straight into shell without touching disk

# Zero-auth inline Kitty Graphics previews, live mosaic walls & clickable pockd:// URIs
pockd preview ./screenshot.png                       # Kitty Graphics / iTerm2 / half-block auto-detect
pockd preview --grid 3 ./shots/                      # stitch N screenshots into a labeled contact sheet
pockd preview --watch 1s --rex ./shots/              # live zero-flicker wall in a Rex split pane
pockd preview --open ./screenshot.png                # open directly in native macOS Preview
pockd install-url-handler                            # register macOS pockd:// click-to-preview app
pockd open-uri "pockd://rex/host/tmp/render.png"     # pull remote file (or pockd://drop/<code>) & open

# Sign in via Touch ID / Passkey browser handoff (or --user / --password / --token)
pockd login https://drive.example.com --name home

# Browse, edit, sync, mount & encrypt (resumable multipart + progress sparklines)
pockd ui                                 # split-pane TUI (Kitty Graphics, CSI-u, mouse, drag-and-drop)
pockd ls /
pockd edit /notes/roadmap.md             # edit in $EDITOR, auto-uploads new version on save
pockd put ./release.tar.gz /Backups/
pockd get -r /Projects/Assets ./local-assets
pockd sync ./photos remote:/Photos --delete --concurrency 6 --bwlimit 20MB
pockd mount                              # mount Drive natively into Finder / Linux gio / WebDAV
pockd vault init /private/Secrets        # client-side zero-knowledge POCKVLT v1 encrypted folder

# Hybrid search, semantic Q&A, tags, share links, yt-dlp grabs & Smart Auto-Update
pockd search "architecture review"
pockd ask /Projects/Spec "What is the minimum clearance?"
pockd share /Projects/demo.mp4 --expires 7d --slug demo --copy
pockd grab "https://youtube.com/watch?v=..." /Media --audio
pockd status
pockd update --server --auto on --channel nightly --idle on
pockd completion zsh > "${fpath[1]}/_pockd"
```

---

## Cryptographic Guarantees

Shared wire formats in [`pock-sh/pock-crypto-core`](https://github.com/pock-sh/pock-crypto-core) keep the Go server and Rust clients byte-compatible:

| Subsystem | Primitives | Guarantee |
| --- | --- | --- |
| **Server Identity & Federation** | `Ed25519`, `SHA-256` | Unforgeable `pock_srv_...` IDs; every peer API call and SSO assertion is signed and verified. |
| **Direct P2P Drops** | `X-Wing (ML-KEM-768 + X25519)`, `XChaCha20-Poly1305` / `P-256 AES-256-GCM` | Post-quantum forward secrecy over direct LAN TCP, blind relay, or browser `/drop` with chunk-index AAD binding and `resume_prefix_sha256` diff verification on reconnect. |
| **Mutual Backups** | `HKDF-SHA256`, `POCKBKP v1` | Peer hosts store blind ciphertext with path-bound AAD preventing swaps or silent corruption. |
| **Personal Vault Folders** | `POCKVLT v1`, client RAM KDF | Passphrases and keys stay in client RAM; servers store only authenticated ciphertext. |
| **Hardware Auth** | `WebAuthn ES256 / Ed25519`, `Argon2id` | Touch ID &amp; YubiKey verification with sign-counter rollback detection. |

---

## CLI, Services & Auto-Updates

```bash
# Run server (web UI + /s/* share pages enabled by default)
pock-drive serve
pock-drive serve --no-web --web-url https://drive.example.com

# Manage native OS background service (launchd / systemd / Windows SCM & Task Scheduler)
pock-drive service install --env-file ~/.pock-drive/.env
pock-drive service status
pock-drive service restart
pock-drive service uninstall

# Check and apply SHA-256 verified server updates
pock-drive version
pock-drive update --check
pock-drive update

# Manage users
pock-drive admin create --username admin --password 'change-me' --name "Admin" --email admin@example.com --role admin
pock-drive admin set-password --user admin --password 'new-password'
pock-drive admin list
```

---

## Configuration Reference

| Variable | Default | Description |
| --- | --- | --- |
| `DRIVE_LISTEN` | `127.0.0.1:8080` | HTTP listen address (`0.0.0.0:8080` behind reverse proxy / Docker) |
| `DRIVE_PUBLIC_URL` | `http://127.0.0.1:8080` | Public origin for cookies, links, and unfurls |
| `DRIVE_SERVE_WEB` | `true` | Serve built-in Web UI and `/s/*` share pages (`false` for API-only) |
| `DRIVE_WEB_URL` | `""` | External / Cloudflare Edge Web UI origin (used with `DRIVE_SERVE_WEB=false`) |
| `DRIVE_DB` | `sqlite` | `sqlite`, `libsql` (Turso), or `postgres` |
| `DRIVE_DATABASE_URL` | `file:$DRIVE_DATA_DIR/pock-drive.db` | Database path or connection string |
| `DRIVE_STORAGE` | `disk` | `disk` or `s3` (AWS S3, Cloudflare R2, MinIO, RustFS) |
| `DRIVE_DATA_DIR` | `./data` | Base directory for SQLite DB, blobs, and thumbnail cache |
| `DRIVE_HOST_MOUNTS` | `""` | Comma-separated live mounts: `Name=/abs/path[:public\|ro\|rw\|admin]` |
| `DRIVE_BRAND_NAME` | `Pock Drive` | White-label display name seeded on first boot |
| `DRIVE_BRAND_LOGO_URL` | `""` | Optional starter logo URL seeded on first boot |
| `DRIVE_DEFAULT_THEME` | `""` | Starter theme preset (`midnight`, `carbon`, `aurora`, `daylight`, `mono`) |
| `DRIVE_AUTO_UPDATE` | `false` | Automatically download, verify SHA-256, and restart on new releases |
| `DRIVE_LOCAL_WORKER` | `true` | Auto-supervise local `pock-worker` (`false` or `--no-local-worker` to disable) |
| `DRIVE_WORKER_TOKEN` | *(auto-generated)* | Shared bearer secret for `/api/worker/v1/*` remote GPU workers |
| `DRIVE_AUTH_MODE` | `local` | `local`, `oidc`, or `dev` |
| `DRIVE_MCP_NAME` | `pock-drive` | Server identifier advertised on `/mcp` |
| `DRIVE_DAV_REALM` | `Pock Drive` | HTTP Basic realm for WebDAV (`/dav`) |

---

## Repository Map

| Path | Role |
| --- | --- |
| `api/` | Go backend (`drive-api`), standalone CLI (`cmd/pockd`), SQLite/Postgres/S3 storage, host mounts, federation, P2P relay, OS service manager, self-updater, and browser `drive-api-wasm` |
| `ui/` | Rust GPUI workspace (`pock-app`, `pock-ui`, `pock-api`) compiling to native desktop (`pock-desktop`) and WebGPU WASM (`dist-app`) |
| `pock-worker/` | Unified TypeScript/Bun compute worker (`ffmpeg`, `yt-dlp`, Whisper, embeddings, plugins) |
| `site/` | [`drive.pock.sh`](https://drive.pock.sh) Cloudflare Worker hosting the landing page, `/app` online client, `/drop` browser P2P + `DropRelay` Durable Object, `/install.sh`, `/install.ps1`, and `/appcast.xml` |
| `deploy/` | Dockerfiles, `docker-compose.yml`, Cloudflare Edge bundle (`deploy/cloudflare/`), and Homebrew formulas (`deploy/homebrew/`) |
| `docs/` | Deep-dive documentation: [CLI](docs/cli.md), [API](docs/api.md), [Plugins](docs/plugins.md), [Federation](docs/federation.md), [P2P Drops](docs/p2p.md), [Transforms](docs/transforms.md) |

---

## Building from Source & Tests

```bash
# Build Go server, standalone pockd CLI, and Browser WASM
(cd api && go build -o bin/drive-api ./cmd/drive-api)
(cd api && go build -o bin/pockd ./cmd/pockd)
(cd api && GOOS=js GOARCH=wasm go build -o /dev/null ./cmd/drive-api-wasm)

# Run Go API & pockd tests (including P2P fault-injection & reconnect simulation suite)
(cd api && go vet ./... && go test ./cmd/pockd ./internal/auth/... ./internal/blob/... ./internal/config/... ./internal/db/...)

# Build Rust GPUI WebGPU bundle & native desktop client
(cd ui && make app)
(cd ui && make desktop)
```

---

## License

MIT License — see [LICENSE](LICENSE) for details.
