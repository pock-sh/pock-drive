//! Client-side Zero-Knowledge Personal Vault Folders (`POCKVLT\x01`).
//! Backed by `pock-sh/pock-crypto-core` (HKDF-SHA256 stretched KDF + XChaCha20-Poly1305 AEAD).

use pock_core::aead::{open_aad, seal_aad, AeadKey};
use pock_core::kdf::hkdf_sha256;

use crate::p2p_crypto::{b64url_decode, b64url_encode};

const VAULT_MAGIC: &[u8; 8] = b"POCKVLT\x01";

pub fn generate_vault_salt_b64() -> String {
    let rnd = AeadKey::random();
    b64url_encode(&rnd.as_bytes()[..16])
}

pub fn derive_vault_key(passphrase: &str, salt_b64: &str) -> Result<AeadKey, String> {
    let salt = b64url_decode(salt_b64)?;
    if salt.len() < 8 {
        return Err("invalid vault salt".into());
    }
    let mut state = hkdf_sha256(passphrase.as_bytes(), &salt, b"pock/vault-kdf-init/v1");
    for round in 0u32..4096 {
        let info = format!("pock/vault-kdf/v1/{round}");
        state = hkdf_sha256(&state, &salt, info.as_bytes());
    }
    Ok(AeadKey::from_bytes(state))
}

pub fn make_vault_verify_token(key: &AeadKey, folder_id: &str) -> String {
    let aad = format!("pock-vault-verify-v1\n{folder_id}");
    let ct = seal_aad(key, b"pock-vault-unlocked-ok", aad.as_bytes());
    b64url_encode(&ct)
}

pub fn verify_vault_key(key: &AeadKey, folder_id: &str, verify_token_b64: &str) -> bool {
    let Ok(ct) = b64url_decode(verify_token_b64) else { return false };
    let aad = format!("pock-vault-verify-v1\n{folder_id}");
    matches!(open_aad(key, &ct, aad.as_bytes()), Ok(pt) if pt == b"pock-vault-unlocked-ok")
}

pub fn seal_vault_file(key: &AeadKey, folder_id: &str, filename: &str, plaintext: &[u8]) -> Vec<u8> {
    let aad = format!("pock-vault-file-v1\n{folder_id}\n{filename}");
    let ct = seal_aad(key, plaintext, aad.as_bytes());
    let mut out = Vec::with_capacity(VAULT_MAGIC.len() + ct.len());
    out.extend_from_slice(VAULT_MAGIC);
    out.extend_from_slice(&ct);
    out
}

pub fn open_vault_file(key: &AeadKey, folder_id: &str, filename: &str, blob: &[u8]) -> Result<Vec<u8>, String> {
    if blob.len() < VAULT_MAGIC.len() + 24 + 16 || &blob[..8] != VAULT_MAGIC {
        return Err("not a valid POCKVLT v1 encrypted file".into());
    }
    let aad = format!("pock-vault-file-v1\n{folder_id}\n{filename}");
    open_aad(key, &blob[8..], aad.as_bytes()).map_err(|e| format!("Vault decryption failed: {e}"))
}
