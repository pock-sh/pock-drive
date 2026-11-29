# Pock Drive on Cloudflare Edge

Two edge deployment modes are supported out of the box:

## Mode A — Edge Web Frontend + Headless API Server (`--no-web`)
Serve the GPUI WebGPU UI globally on Cloudflare Workers/Pages while keeping your storage & AI indexing on your home server (`DRIVE_SERVE_WEB=false`, `DRIVE_WEB_URL=https://drive.example.com`):

1. Build the WebGPU bundle: `cd ui && make app`
2. Copy into edge assets: `cp -r ui/dist-app deploy/cloudflare/dist`
3. Set `DRIVE_API_ORIGIN` in `deploy/cloudflare/wrangler.jsonc` (e.g. your Cloudflare Tunnel API URL)
4. Deploy: `cd deploy/cloudflare && npx wrangler deploy`
5. On your origin server, set:
   - `DRIVE_SERVE_WEB=false` (or `--no-web`)
   - `DRIVE_WEB_URL=https://drive.example.com`

Wildcard custom share subdomains (e.g. `shanties.example.com`) route directly through `_worker.js` with `X-Forwarded-Host` preserved.

## Mode B — 100% In-Browser Standalone Edition (Zero Backend Server)
Run the entire Go API (`drive_api.wasm`) + SQLite (`sql.js`) + GPUI WebGPU UI inside the visitor's browser Service Worker:

1. Build: `cd ui && make standalone`
2. Deploy to Cloudflare Pages: `npx wrangler pages deploy ui/dist-standalone --project-name pock-drive-browser`
