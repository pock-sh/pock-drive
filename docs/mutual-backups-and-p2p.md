# Zero-Knowledge Mutual Backups & Post-Quantum P2P Transfers

![Pock Drive Federation Mesh](assets/marketing/hero-federation-mesh.jpg)

Both mutual backups and direct peer-to-peer file drops are built on **[`pock-sh/pock-crypto-core`](https://github.com/pock-sh/pock-crypto-core)** with byte-for-byte parity between the Go API server and the Rust GPUI WASM client.

---

## Part I: Zero-Knowledge Mutual Encrypted Backups (`POCKBKP\x01`)

Peered Drive servers can act as mutual off-site backup vaults for each other **without ever being able to read or tamper with each other's files**.

### Cryptographic Wire Format (`POCKBKP\x01`)

1. **Key Derivation**: The source server derives a 32-byte backup master key locally from its Ed25519 seed via HKDF-SHA256:
   ```text
   backup_key = HKDF-SHA256(ikm = server_ed25519_seed, salt = empty, info = "pock/mutual-backup-master/v1")
   ```
2. **Per-File Envelope**: Every file is sealed with **XChaCha20-Poly1305** and strict AAD binding to `(owner_server_id, rel_path)` so a malicious or compromised peer cannot swap or rename ciphertext blobs without failing AEAD authentication:
   ```text
   AAD      = "pock-mutual-backup-v1\n" || owner_server_id || "\n" || rel_path
   envelope = "POCKBKP\x01" (8 B) || nonce (24 B) || XChaCha20-Poly1305(plaintext, AAD)
   ```
3. **Signed Server-to-Server Transport**: Every `PUT /api/v1/federation/backup-receive`, `GET /api/v1/federation/backup-list`, and `GET /api/v1/federation/backup-fetch` request is signed with the source server's Ed25519 key (`X-Pock-Peer-ID`, `X-Pock-Peer-TS`, `X-Pock-Peer-Nonce`, `X-Pock-Peer-Sig`) over `pock-s2s-v1\nMETHOD\nPATH\nSHA256(body)\nTS\nNONCE`.

### Incremental Delta Sync, Integrity Verification, Restore & Scheduling

- **Incremental Delta Sync (`POST /api/v1/backups/{id}/run`)**: Computes SHA-256 of each local file against `mutual_backup_files` and skips unchanged files automatically (`0 bytes uploaded` on clean re-runs).
- **Blind Remote Verification (`POST /api/v1/backups/{id}/verify`)**: Queries the peer's signed `backup-list` endpoint and compares every stored `.pockbkp` blob's SHA-256 digest against the local manifest — verifying zero bit-rot or tampering without exposing plaintext.
- **1-Click AEAD Restore (`POST /api/v1/backups/{id}/restore`)**: Fetches blind `.pockbkp` blobs back over signed S2S, verifies the `POCKBKP\x01` header + XChaCha20-Poly1305 tag + path AAD locally, and writes byte-identical decrypted files into `_restores/<subdir>-<timestamp>/` (or a custom `restore_rel`).
- **Scheduled Backups (`PATCH /api/v1/backups/{id}/schedule`)**: Configure `Manual`, `Hourly (60m)`, `Daily (1440m)`, or `Weekly (10080m)` schedules executed automatically by `RunMutualBackupScheduler`.
- **Per-Peer Quotas**: Enforced on `ReceivePeerBackupBlob` via `peer_servers.quota_bytes` (`HTTP 403` when exceeded).

---

## Part II: Post-Quantum Browser-to-Browser P2P Drops

![Pock Drive Post-Quantum P2P Drop](assets/marketing/press-02-pq-p2p.png)

Pock Drive's **Transfers → Post-Quantum P2P Drop** streams files directly between two browsers over **WebRTC `RTCDataChannel`** — the Drive server only exchanges tiny SDP + post-quantum KEM signaling messages and **never touches a single byte of file payload**.

### Post-Quantum Cryptographic Protocol (`pock-p2p-v1`)

1. **Device Identity & Home-Server Certification**:
   - Each browser client generates a fresh `pock_core::identity::Identity` (Ed25519 signing key + **X-Wing** hybrid post-quantum ML-KEM-768/X25519 KEM keypair) in Rust WASM.
   - `POST /api/v1/federation/device-cert` signs a `DeviceCertificate` binding the user's Drive handle + Server ID to their device's Ed25519 & X-Wing public keys.
2. **WebRTC Offer & 7-Character Drop Code**:
   - Sender opens `RTCDataChannel("pock-pq-p2p", { ordered: true })`, creates an SDP offer, and registers a 10-minute session (`POST /api/v1/p2p/sessions`) receiving a 10-character shareable code (e.g., `K7QM2XWD9P`). The first receiver to answer claims the session; nobody else can answer or signal it after that.
3. **X-Wing Post-Quantum Key Exchange (in Rust WASM)**:
   - Receiver fetches the offer + sender's X-Wing public key (`GET /api/v1/p2p/join/{code}`), calls `pock_pq_initiate(sender_kem_pub, session_id)` in WASM (`ML-KEM-768 + X25519` encapsulation + HKDF-SHA256 key derivation), and posts `{ answer_sdp, kem_ciphertext }` to `POST /api/v1/p2p/join/{code}/signal`.
   - Sender calls `pock_pq_accept(kem_sec, kem_ciphertext, session_id)` in WASM to derive the identical 32-byte `AeadKey`.
4. **Authenticated Per-Chunk Streaming**:
   - Every 48 KB chunk is sealed in Rust WASM with `pock_pq_seal_chunk(key, session_id, seq, is_final, plaintext)` using XChaCha20-Poly1305 with AAD `"pock-p2p-chunk-v1\n<session_id>\n<seq>\n<is_final>"` (preventing chunk reordering, truncation, or replay).
   - Receiver decrypts each chunk via `pock_pq_open_chunk`, verifies the end-to-end SHA-256 file digest, and triggers an instant local browser download.

### Threat Model Summary

| Adversary | Protection |
| --- | --- |
| **Compromised backup peer host** | Sees only `POCKBKP\x01` ciphertext; cannot read contents or substitute paths/files (AAD-bound XChaCha20-Poly1305). |
| **Harvest-now, decrypt-later quantum attacker** | P2P sessions use **X-Wing (ML-KEM-768 + X25519)** hybrid post-quantum KEM inside WebRTC DataChannels. |
| **MitM on signaling server** | Sender/receiver public keys are anchored in Home-Server Ed25519 `DeviceCertificate`s; signaling relay never sees session keys or file bytes. |
