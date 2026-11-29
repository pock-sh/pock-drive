# Pock Drive — agent notes

- Repository: `pock-sh/pock-drive` (standalone white-labelable shared drive).
- Stack: Go API (`api/`), Python worker (`worker/`), React + Vite SPA (`web/`).
- Database: SQLite/libSQL by default (`DRIVE_DB=sqlite|libsql`), PostgreSQL optional (`DRIVE_DB=postgres`).
- Blob storage: Local disk by default (`DRIVE_STORAGE=disk`), S3-compatible optional (`DRIVE_STORAGE=s3`).
- Auth: Local username + password (`DRIVE_AUTH_MODE=local`) with CLI admin override (`drive-api admin ...`), optional generic OIDC (`DRIVE_AUTH_MODE=oidc`).
