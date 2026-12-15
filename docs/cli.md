# `pockd` CLI Guide

`pockd` is Pock Drive's fast, standalone terminal client (`api/cmd/pockd`). It ships as a ~7.5 MB static binary for macOS, Linux, and Windows and is installed automatically by `install.sh` / `install.ps1` (or standalone via `--cli`).

---

## Install

```bash
# macOS / Linux (CLI only)
curl -fsSL https://drive.pock.sh | bash -s -- --cli --yes

# Windows PowerShell (CLI only)
irm https://drive.pock.sh | iex   # choose [4] CLI only, or run install.ps1 -Cli

# Self-update anytime (SHA-256 verified)
pockd update
```

### Shell completions

```bash
# Zsh
pockd completion zsh > "${fpath[1]}/_pockd"

# Bash
pockd completion bash > /etc/bash_completion.d/pockd

# Fish
pockd completion fish > ~/.config/fish/completions/pockd.fish
```

---

## Multi-Server Profiles & Authentication

Profiles are saved in `~/.config/pockd/config.json` (respects `XDG_CONFIG_HOME`).

```bash
# Sign in via browser Passkey / Touch ID handoff (default)
pockd login https://drive.example.com --name home

# Sign in with username + password or pre-issued API token (CI / headless)
pockd login https://work.example.com --name work --user alice --password "..."
pockd login https://ci.example.com --name ci --token odt_...

# Manage and switch saved servers
pockd servers list
pockd servers use work
pockd servers rm ci
pockd whoami
pockd logout work
```

Override the server for any single command without switching your default profile:

```bash
pockd -s home ls /
pockd -s https://other.example.com -t odt_... status
POCKD_SERVER=work pockd search "quarterly deck"
```

---

## Zero-Auth Workflows (No Account Required)

Two workflows require **no login and no saved server profile**:

### 1. Public Share Links (`/s/<token>`)

```bash
# Resumable download from any Pock Drive public share link
pockd get https://drive.example.com/s/demo
pockd get https://drive.example.com/s/private-drop --password secret ./local-dir

# Upload straight into a public upload drop link
pockd put ./deliverable.zip https://drive.example.com/s/client-upload
```

### 2. Post-Quantum Peer-to-Peer Drops (`pockd send` / `pockd receive`)

Stream multi-gigabyte files directly between machines with **zero login** and **zero server storage**:

```bash
# Machine A (sender)
pockd send ./4k-master.mov
# -> prints a short human-readable code, e.g. 742-amber-fox

# Machine B (receiver — no account needed)
pockd receive 742-amber-fox
```

How it works:
- **Post-Quantum E2EE:** Hybrid **X-Wing (`ML-KEM-768` + `X25519`)** key exchange + **XChaCha20-Poly1305** per-chunk AEAD (256 KB chunks with chunk-index & offset AAD binding) + HMAC code proof + end-to-end **SHA-256** verification.
- **Automatic dual-path transport:** Attempts **direct LAN TCP** first for full gigabit local throughput (zero relay bytes), falling back automatically to the zero-knowledge blind WebSocket relay at `drive.pock.sh/p2p/ws/<room>`.
- **Self-hosted relay:** Point both sides at your own Pock Drive server with `--relay https://drive.example.com` (or `POCKD_RELAY`).
- **Pre-Transfer Confirmation Prompt:** `pockd receive` (and Browser `/drop`) shows the incoming filename and size and asks where to save before writing a single byte (pass `-o <path>` or `-y`/`--yes` to skip in scripts).
- **Durable Resumable Rooms & IP-Change Recovery:** Both `drive.pock.sh` (`DropRelay` Durable Object) and self-hosted Drive relays keep active rooms open in a 30-minute grace window (storing only opaque offset checkpoints — zero filenames or file bytes). If either or both peers drop offline or switch IPs (e.g., phone Wi-Fi → 5G), both sides automatically reconnect, re-handshake fresh X-Wing/P-256 keys, verify `resume_prefix_sha256` (auto-resetting cleanly if a file diverged), and resume seamlessly.
- **Persistent Rooms (`--keep-open`):** Pass `pockd send --keep-open <file>` (or toggle *Keep room open* in Browser `/drop`) to keep the same code/URL alive across multiple receivers or retries until you press `Ctrl+C`.
- **Flags:** `--code <custom>`, `--keep-open`, `--relay <url>`, `--bwlimit 20MB`, `--lan`/`--no-lan`, `--no-qr`, `-o <path>`, `-y`/`--yes`, `--no-resume`.

---

## Resumable & Parallel File Transfers

```bash
# Browse, inspect, and stream
pockd ls /Projects --sort size
pockd tree /Projects --depth 2
pockd stat /Projects/spec.pdf
pockd cat /notes.md

# Parallel resumable multipart upload (skips already-uploaded parts on retry)
pockd put ./archive.tar.gz /Backups -c 6 --bwlimit 25MB --tag release
pockd put -r ./dist /Releases

# Resumable download (.pockpart + HTTP Range 206)
pockd get /Backups/archive.tar.gz ./
pockd get -r /Projects/Assets ./local-assets
pockd get --zip /Projects/Assets ./assets.zip

# Manage folders & files
pockd mkdir /Projects/2026/Q4
pockd mv /Projects/draft.md /Projects/final.md
pockd rm /Projects/old.zip          # moves to trash
pockd rm /Projects/old.zip --purge  # permanent delete
pockd open /Projects
```

---

## Rsync-Style Folder Sync (`pockd sync`)

Compare local and remote directory trees, skip unchanged files, and sync concurrently with the live multi-stream dashboard:

```bash
# Preview changes without transferring anything
pockd sync --dry-run ./photos remote:/Photos

# Push local -> remote (supports profile prefixes like work:/Backups)
pockd sync ./photos home:/Photos --concurrency 6 --bwlimit 20MB --exclude "*.tmp"

# Pull remote -> local and mirror deletions
pockd sync remote:/Photos ./photos --delete

# Continuous watch-sync mode
pockd sync --watch ./notes remote:/Notes
```

| Flag | Description |
| --- | --- |
| `-n`, `--dry-run` | Show `+` add, `~` update, `-` delete plan without modifying anything |
| `--delete` | Remove destination files absent from the source |
| `-c`, `--concurrency N` | Parallel transfer workers (default `4`) |
| `--bwlimit RATE` | Smooth shared throughput cap (`500KB`, `10MB`, `1G`) |
| `-x`, `--exclude GLOB` | Skip matching files/folders (repeatable) |
| `-w`, `--watch` | Re-sync continuously every 3 seconds |

---

## Search, Sharing, Tags & Server Ops

```bash
# Hybrid keyword + semantic AI search
pockd search "architecture review" --limit 10
pockd search --mode ai "glass cabin at twilight"

# Tagging (add tags, prefix with - or use --rm to remove)
pockd tag /Projects/spec.pdf reviewed priority -draft

# Public share links
pockd share /Projects/demo.mp4 --expires 7d --slug demo --password secret --copy
pockd shares /Projects/demo.mp4
pockd shares revoke <link-id>

# Server-side yt-dlp media downloader with live progress
pockd grab "https://youtube.com/watch?v=..." /Media
pockd grab --audio --name theme.m4a "https://..." /Audio

# Server health & Smart Idle-Aware Auto-Update control
pockd status
pockd update --server --auto on --channel nightly --idle on
pockd update --server --check
```

Every command supports `--json` for scripting and CI pipelines, `-q` / `--quiet` to suppress progress bars, and `--no-color` (or `NO_COLOR=1`).

---

## Interactive Terminal UI (`pockd ui`)

Launch a full-screen split-pane file explorer with live metadata & text preview right in your terminal:

```bash
pockd ui
pockd ui /Projects
```

| Key | Action |
| --- | --- |
| `↑`/`↓` or `j`/`k` | Navigate files and folders |
| `Enter` / `l` / `→` | Open folder (or open file in browser) |
| `Backspace` / `h` / `←` | Go to parent folder |
| `/` | Hybrid search across Drive (`Esc` to return) |
| `d` | Resumable download to current working directory |
| `u` | Upload a local file into the current folder |
| `c` | Create public share link & copy to clipboard |
| `t` | Add or remove `#tags` on selected item |
| `g` | Queue `yt-dlp` media download into current folder |
| `n` | Create new folder |
| `s` | Cycle between saved server profiles |
| `o` / `r` / `q` | Open in browser / Refresh / Quit |

---

## Kitty Graphics & Keyboard Protocol

`pockd` natively supports **both** modern Kitty terminal protocols (auto-detected on **Kitty, Ghostty, WezTerm, and Konsole**):

- **Kitty Graphics Protocol (`APC G`, `f=100` chunked PNG):**
  - Renders true-pixel image, video, and PDF thumbnail previews inside the `pockd ui` inspector pane and inline via `pockd preview <path|id>`.
  - Automatically falls back to **truecolor Unicode half-block (`▀`)** previews on terminals without Kitty graphics (Terminal.app, plain `tmux`, etc.).
  - Override anytime via `--kitty`, `--blocks`, or `POCKD_IMAGE_PROTOCOL=kitty|blocks|none`.
- **Kitty Keyboard Protocol (`CSI > 1 u`):**
  - Enables disambiguated keys inside `pockd ui` (`Ctrl+F` search, `Ctrl+Enter` download, `Shift+Tab` cycle servers, unambiguous `Esc`) and cleanly pops the keyboard mode (`CSI < u`) on exit.
  - Disable with `POCKD_KITTY_KEYBOARD=0` if needed.

```bash
# Render any local file (zero login!), multi-image contact-sheet grid, or live-watch folder inline
pockd preview ./screenshot.png
pockd preview --grid 3 ./shots/                 # composite N screenshots into a labeled contact sheet
pockd preview --watch 1s --rex ./shots/         # live flicker-free Kitty wall in a Rex split pane
pockd preview --rex ./screenshot.png            # open/reuse right-hand Rex Kitty pane (--focus=false)
pockd preview /Studio/hero.jpg
pockd preview /Videos/reel.mp4 --cols 64 --rows 28 --kitty
pockd preview /Studio/hero.jpg --blocks
```

### Clickable `pockd://` URI Handler (macOS & Rex)

Register `pockd://` on macOS so clicking any `pockd://drop/<code>`, `pockd://rex/<host>/<path>`, or `pockd://file/<profile>/<path>` link in Rex or another terminal pulls the file into `/tmp/pock-preview/` and opens it natively:

```bash
# One-time registration of ~/Applications/Pockd URI Handler.app
pockd install-url-handler

# Pull & open a file directly from a remote Rex host or P2P drop
pockd open-uri "pockd://rex/harrison-work/tmp/screenshot.png"
pockd open-uri "pockd://drop/742-amber-fox"
```

---

## Power-User Workflows (`edit`, `ask`, Stdin Pipes, Folder/LAN P2P & Modern Terminal Protocols)

```bash
# Edit any remote file in $EDITOR (nvim/hx/code) — auto-uploads a new version on save
pockd edit /notes/roadmap.md

# Pipe stdin directly into Drive
pg_dump mydb | gzip | pockd put - /Backups/mydb.sql.gz

# Ask a folder a question using Drive's semantic & reranked passages engine
pockd ask /Projects/Spec "What is the minimum clearance?"

# Stream an entire folder (auto tar.gz + auto-extract), piped stdout, or live seekable browser video preview
pockd send ./project-assets               # prints CLI code + https://drive.pock.sh/drop/<code>
pockd send --preview ./demo-render.mp4    # prints https://drive.pock.sh/drop/<code>?preview=1 (seekable live stream, zero download!)
pg_dump mydb | pockd send - --name db.sql

# Zero-disk Post-Quantum E2EE secret & key sharing (one-shot burn-after-read OR --live bidirectional sync!)
pockd secret send .env                    # zero-disk RAM-only burn-after-read + /drop/<code>?secret=1
pockd secret live .env                    # watches .env & pushes encrypted revisions live to CLI or browser
eval "$(pockd secret recv <code> --env)"  # inject received KEY=VALUE pairs straight into shell (zero disk)
pockd secret recv <code> --clip           # copy directly to clipboard (works over SSH via OSC 52)
pockd secret recv <code> -o .env          # atomic save with strict 0600 permissions

# Offline LAN P2P (zero internet, local UDP discovery + direct TCP X-Wing E2EE)
pockd send --lan ./big-archive.tar
pockd receive --lan <code>
```

### Modern Terminal Protocols Built In
- **Kitty Graphics (`APC G`), iTerm2 Inline Images (`OSC 1337`), `tmux` DCS passthrough**, and **Truecolor Half-Block (`▀`)** fallback.
- **Kitty Keyboard (`CSI > 1 u`)**, **SGR Mouse** (click, double-click, scroll wheel), **Bracketed Paste (`CSI ? 2004 h`)** for dragging files straight from Finder into `pockd ui`, and **`Space` multi-select** batch download/tag/trash.
- **Zero-flicker Synchronized Output (`CSI ? 2026`)**, **native tab/Dock progress (`OSC 9;4`)**, **desktop completion notifications (`OSC 777` / `OSC 9`)**, **SSH-safe clipboard (`OSC 52`)**, and **clickable links (`OSC 8`)**.
- **Terminal ↔ Browser P2P**: Open [`https://drive.pock.sh/drop`](https://drive.pock.sh/drop) to send or receive encrypted drops with anyone who doesn't have `pockd` installed.

---

## Native Disk Mount (`pockd mount`) & Zero-Knowledge Vaults (`pockd vault`)

```bash
# Mount your Drive natively into macOS Finder, Linux gio, or Windows network drives
pockd mount
pockd mount --info            # print WebDAV URL, mount token, and SFTP port
pockd mount unmount /Volumes/dav

# Client-side Zero-Knowledge Personal Vaults (POCKVLT v1 · XChaCha20-Poly1305)
# 100% byte-compatible with the Pock Drive Desktop & Web apps!
pockd vault init /private/Secrets
pockd vault put ./keys.txt /private/Secrets
pockd vault cat /private/Secrets/keys.txt
pockd vault get /private/Secrets/keys.txt ./decrypted-keys.txt
pockd vault list
```

### Homebrew

```bash
brew install pock-sh/tap/pockd
brew install pock-sh/tap/pock-drive
```
