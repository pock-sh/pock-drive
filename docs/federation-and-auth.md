# Sovereign Federation, Composable Auth & Multi-Server Client

![Pock Drive Sovereign Federation](assets/marketing/press-01-federation.png)

Pock Drive treats every self-hosted instance as a **cryptographically verifiable sovereign domain** — no central directory, no SaaS identity broker, and no mandatory SMTP server. A single Rust GPUI browser client can connect to any number of Drive servers simultaneously, authenticate across peered friends' servers using Ed25519 assertions, and share folders by whole domain or individual federated user.

---

## 1. Unforgeable Cryptographic Server Identity

On first boot, `drive-api` generates and persists an **Ed25519** keypair at `<DRIVE_DATA_DIR>/server.ed25519.key` (mode `0600`).

The server's permanent, unforgeable identifier is derived identically in Go (`api/internal/core/federation.go`) and Rust (`pock-sh/pock-crypto-core/src/federation.rs`):

```text
server_id = "pock_srv_" || base64url(SHA-256("pock-server-id-v1\n" || ed25519_pubkey))[0..22]
```

- **Human Display Name**: Mutable at any time via `PATCH /api/v1/federation/server` (`{"display_name": "Alex Drive"}`). Trust is pinned to the Ed25519 public key and `server_id`, never to the mutable display name or DNS hostname.
- **Public Discovery Document**: Served at `GET /.well-known/pock-server.json` and signed over canonical fields (`pock-server-doc-v1\n...`). The browser client verifies every remote server's document in Rust WASM using `pock_core::federation::verify_server_doc`.

---

## 2. Composable Authentication & Zero-Email Defaults

Pock Drive ships with sensible **zero-dependency defaults** while allowing operators to layer external providers cleanly:

| Provider | Default | How it works |
| --- | --- | --- |
| **Local Username + Password** | Enabled | Argon2id password hashing + session cookies + cross-origin `odt_` Bearer tokens (`POST /auth/login` with `issue_token: true`). |
| **Zero-Email Invite Links** | Enabled | Admins generate one-time `/invite/<code>` URLs (`POST /api/v1/auth/invites`). Friends open the link, verify the Server ID, pick a username/password, and join immediately — zero SMTP required. |
| **Federated Ed25519 SSO** | Enabled | Users on any peered Drive authenticate onto this Drive via a 60-second Home-Server-signed Ed25519 assertion. |
| **BYO OIDC** | Optional | Set `DRIVE_OIDC_ISSUER`, `DRIVE_OIDC_CLIENT_ID`, and `DRIVE_OIDC_CLIENT_SECRET` to enable Authentik, Pocket ID, Keycloak, Authelia, Clerk, or Google Workspace alongside local/federated auth. |

### Pluggable Mail Providers

Email is strictly optional. In **Settings → Federation → Mail Provider Plugin** (or via `PATCH /api/v1/federation/mail`), operators can keep `none` (zero-email mode) or attach:
- `smtp` — Direct SMTP relay (`host:port`)
- `cloudflare` — Cloudflare Email Service
- `resend` — Resend transactional API
- `webhook` — Custom HTTP JSON webhook (`pock.mail.test`, invite/notification events)

Use `POST /api/v1/federation/mail/test` (or **Test Delivery** in UI) to verify connectivity.

![Zero-Email Invite Acceptance Screen](assets/marketing/06-zero-email-invite.png)

---

## 3. Server-to-Server Peering (`pock-peer://`)

Two Drive admins link their servers with a one-time TOFU + mutual Ed25519 handshake:

1. **Server B** generates a short-lived invite URI via `POST /api/v1/peers/invite`:
   ```text
   pock-peer://pock_srv_mRwv0N8KOMMdprxqsdYdqa?code=H8SSGNjAbuQRME2...&url=https%3A%2F%2Fdrive.alex-studio.net
   ```
2. **Server A** pastes the URI in **Settings → Federation** (`POST /api/v1/peers/connect`):
   - Fetches and cryptographically verifies Server B's `/.well-known/pock-server.json`.
   - Calls `POST /api/v1/federation/register-peer` on Server B with the invite code and Server A's signed `ServerDocument`.
   - Both servers pin each other's Ed25519 public key in `peer_servers`.

---

## 4. 3-Step Cross-Server Federated SSO

Once Server A and Server B are peered, a user on Server A can sign into Server B in one click (**Sign In & Switch**):

```mermaid
sequenceDiagram
    participant Client as GPUI Browser Client
    participant A as Home Drive (Server A)
    participant B as Friend's Drive (Server B)
    Client->>B: 1. POST /api/v1/federation/challenge
    B-->>Client: { nonce, server_id, expires_at }
    Client->>A: 2. POST /api/v1/federation/assert { target_server_id: B, nonce }
    A-->>Client: Signed Ed25519 IdentityAssertion (60s TTL)
    Client->>B: 3. POST /api/v1/federation/exchange (assertion)
    B->>B: Verify Ed25519 sig against pinned pubkey of A + consume nonce
    B-->>Client: { token: "odt_...", user: "pock:<A>:<sub_id>" }
```

The client saves the remote server profile (`SavedServerProfile` in `localStorage`) and swaps the active `ApiClient` base URL + `Authorization: Bearer odt_...` header seamlessly via the sidebar **Servers (N) | + Peer** switcher.

---

## 5. Domain & Federated User Folder Grants

Server admins can grant folder access to **an entire peered domain** or a **specific federated friend**:

- **`scope_type: "peer_server"`** — Grants every authenticated user from a peered Drive (e.g., *everyone on Alex Drive*) access (`viewer`, `editor`, or `backup_target`) to a mount or subfolder.
- **`scope_type: "federated_user"`** — Grants a single remote principal (`pock:<peer_server_id>:<user_id>`) access to a dedicated folder.

Grants are enforced natively inside `hostAnchorAccess` (`api/internal/core/host_mounts.go`), so private/admin host mounts remain completely invisible (`404`) until explicitly granted.

---

## 6. Endpoint Quick Reference

| Method & Path | Auth | Purpose |
| --- | --- | --- |
| `GET /.well-known/pock-server.json` | Public | Signed Ed25519 Server Identity Document |
| `GET /api/v1/auth/providers` | Public | Active auth providers & mail plugin status |
| `GET /api/v1/auth/invites/{code}` | Public | Inspect a zero-email user invite |
| `POST /api/v1/auth/accept-invite` | Public | Claim invite, set password, receive `odt_` token |
| `POST /api/v1/federation/challenge` | Public | Issue single-use SSO nonce |
| `POST /api/v1/federation/assert` | User | Mint 60s Ed25519-signed IdentityAssertion |
| `POST /api/v1/federation/exchange` | Public | Verify assertion & issue federated Bearer token |
| `POST /api/v1/peers/invite` | Admin | Create one-time `pock-peer://` peering URI |
| `POST /api/v1/peers/connect` | Admin | Verify & mutually pin remote peer server |
| `POST /api/v1/peers/{server_id}/grants` | Admin | Grant domain or federated user folder access |
| `PATCH /api/v1/federation/mail` | Admin | Configure mail plugin (`none|smtp|cloudflare|resend|webhook`) |
| `POST /api/v1/federation/mail/test` | Admin | Verify mail plugin delivery / connectivity |
