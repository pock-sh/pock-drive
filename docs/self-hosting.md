# Self-Hosting & Production Deployment Guide

Pock Drive runs as a **single Go binary** serving an embedded/static **Rust GPUI WebGPU** frontend, with zero Docker requirement on macOS or Linux.

---

## 1. Quickstart (Single Machine, Zero Dependencies)

```bash
# 1. Build the Go API binary
cd api && go build -o bin/drive-api ./cmd/drive-api

# 2. Build the Rust GPUI WASM frontend (pulls pock-crypto-core automatically)
cd ../ui && make app

# 3. Launch Pock Drive pointing directly at folders on disk
export DRIVE_ENV=local
export DRIVE_LISTEN=0.0.0.0:11446
export DRIVE_PUBLIC_URL=https://drive.yourdomain.com
export DRIVE_DB=sqlite
export DRIVE_STORAGE=disk
export DRIVE_DATA_DIR=$PWD/.local/live-data
export DRIVE_WEB_DIR=$PWD/ui/dist-app
export DRIVE_AUTH_MODE=local
export DRIVE_SECRET="$(openssl rand -hex 32)"
export DRIVE_ADMIN_USERNAME=admin
export DRIVE_ADMIN_PASSWORD="choose-a-strong-password"
export DRIVE_HOST_MOUNTS="public=/path/to/public:public,private=/path/to/private:admin"

./api/bin/drive-api serve
```

> **Live Passthrough Host Mounts**: `DRIVE_HOST_MOUNTS` maps existing folders on disk directly into Pock Drive (`name=/abs/path:visibility` where visibility is `public`, `member`, or `admin`) with zero file copying.

---

## 2. Environment Variable Reference

| Variable | Default | Description |
| --- | --- | --- |
| `DRIVE_LISTEN` | `0.0.0.0:8080` | HTTP bind address |
| `DRIVE_PUBLIC_URL` | — | Canonical public HTTPS URL embedded in `/.well-known/pock-server.json` and `pock-peer://` invites |
| `DRIVE_DB` | `sqlite` | `sqlite` (zero-dep single file in `DRIVE_DATA_DIR`) or `postgres` (`DRIVE_DATABASE_URL`) |
| `DRIVE_STORAGE` | `disk` | `disk` or `s3` (S3 / Cloudflare R2 / MinIO) |
| `DRIVE_DATA_DIR` | `./data` | Stores `pock-drive.db`, `server.ed25519.key`, thumbnails, and peer backup vaults |
| `DRIVE_AUTH_MODE` | `local` | `local` (default Argon2id + invites + federation) or `oidc` (layered with BYO OIDC) |
| `DRIVE_SECRET` | **required** | 32+ character signing secret for sessions & cookies |
| `DRIVE_HOST_MOUNTS` | — | Comma-separated `name=/path:visibility` live passthrough directories |
| `DRIVE_EMBED_URL` | — | Optional local EmbeddingGemma 2 endpoint (e.g. `http://127.0.0.1:6769/embed/gemma`) |
| `DRIVE_ML_URL` | `http://127.0.0.1:6768` | Optional local ML sidecar (Whisper, SigLIP2, OCR, Face detection) |
| `DRIVE_OLLAMA_URL` | `http://127.0.0.1:11434` | Optional local Ollama endpoint for Qwen3-VL visual descriptions |
| `DRIVE_OIDC_ISSUER` | — | Optional BYO OIDC issuer URL (Authentik, Pocket ID, Keycloak, Clerk, etc.) |

---

## 3. Reverse Proxy & Federation Checklist

For server-to-server peering, federated SSO, and mutual E2EE backups to work cleanly over the internet:
1. Terminate HTTPS in front of `DRIVE_LISTEN` (Cloudflare Tunnel, Caddy, or Nginx) and set `DRIVE_PUBLIC_URL` to your exact `https://...` origin.
2. Ensure `/.well-known/pock-server.json` and `/api/v1/federation/*` are reachable without an upstream proxy auth wall blocking S2S requests.
3. Back up `<DRIVE_DATA_DIR>/server.ed25519.key` safely — it defines both your permanent `pock_srv_...` Server ID and your HKDF mutual backup decryption key!

---

## 4. Process Management (`pm2` or `systemd`)

```bash
pm2 start ./run-live-drive.sh --name pock-drive
pm2 save
```

On startup, `drive-api` automatically launches:
- `RunHostMountIndexer` (FTS5 + live folder watcher)
- `RunMutualBackupScheduler` (scheduled `POCKBKP\x01` E2EE backups)
- `RunExtensionAutoIndexer` (background Extension v2 multimodal enrichment)

---

## 5. Single-File Embedded Binary, Homebrew & Docker Compose

- **Single-File Embedded Binary** (serves the GPUI WebGPU app directly out of the Go binary, zero `DRIVE_WEB_DIR` required):
  ```bash
  cp -R ui/dist-app api/internal/webembed/dist
  cd api && go build -tags embedweb -ldflags="-s -w" -o pock-drive ./cmd/drive-api
  ./pock-drive serve
  ```
- **Homebrew**: `deploy/homebrew/pock-drive.rb`
- **Docker Compose**: `cd deploy && docker compose up -d`
- **GitHub Actions CI/CD**: `.github/workflows/release.yml` builds `darwin-arm64`, `linux-amd64`, `linux-arm64`, and native macOS `PockDrive.app` on `v*` tags.

---

## 6. Native macOS / Linux Desktop App with Integrated Disk Mount

```bash
cd ui && make desktop
./target/release/pock-desktop --server https://drive.yourdomain.com
```

Inside `pock-desktop`, click **Mount** in the sidebar (`Servers`) or **Mount Active Drive in Finder** under **Settings → Federation**:
- Mints a scoped `odt_` token (`POST /api/v1/mount/token`) and mounts `/dav` directly into `~/PockMounts/<Server Name>` (macOS `mount_webdav` / Finder) or `gio mount` (Linux).
- Works for both your Home Drive and every peered friend's Drive, persisting auto-mounts in `~/.config/pock-drive/mounts.json`.
