# Deployment

Pock Drive is designed to run anywhere with pluggable database and blob backends:

## Backends
- **Database (`DRIVE_DB`)**:
  - `sqlite` (default) — embedded pure-Go SQLite at `$DRIVE_DATA_DIR/pock-drive.db`
  - `libsql` — Turso / libSQL (`DRIVE_DATABASE_URL=libsql://...`)
  - `postgres` — PostgreSQL + pgvector (`DRIVE_DATABASE_URL=postgres://...`)
- **Blob storage (`DRIVE_STORAGE`)**:
  - `disk` (default) — local filesystem under `$DRIVE_DATA_DIR/blobs` with HMAC-signed `/_blob/*` endpoints
  - `s3` — any S3-compatible store (AWS S3, Cloudflare R2, RustFS, MinIO)
- **Authentication (`DRIVE_AUTH_MODE`)**:
  - `local` (default) — standalone username + password (Argon2id) with CLI admin override (`drive-api admin ...`) and optional `DRIVE_ADMIN_USERNAME` / `DRIVE_ADMIN_PASSWORD` bootstrap
  - `oidc` — generic OIDC at `/auth/callback`

## Zero-Docker Local Daemon Example (macOS / Linux)
```bash
export DRIVE_DB=sqlite
export DRIVE_STORAGE=disk
export DRIVE_DATA_DIR=./data
export DRIVE_AUTH_MODE=local
export DRIVE_SECRET="$(openssl rand -hex 32)"
export DRIVE_PUBLIC_URL="http://127.0.0.1:8080"
export DRIVE_WEB_DIR=./web/dist

./drive-api admin create --username admin --password 'change-me' --name Admin --email admin@local --role admin
./drive-api serve
```

Environment-specific deployment manifests (Docker Compose, Cloudflare/R2, launchd, systemd, k8s) can be added here when targeting a host.
