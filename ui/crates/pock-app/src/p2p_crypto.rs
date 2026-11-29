// Post-quantum WebRTC P2P chunk cryptography exported to p2p-bridge.js via wasm_bindgen.
// Backed directly by pock-sh/pock-crypto-core (X-Wing ML-KEM-768/X25519 + XChaCha20-Poly1305).

#[cfg(target_family = "wasm")]
use wasm_bindgen::prelude::*;

pub fn b64url_encode(input: &[u8]) -> String {
    const TABLE: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
    let mut out = String::with_capacity((input.len() * 4).div_ceil(3));
    let mut i = 0;
    while i + 3 <= input.len() {
        let n = ((input[i] as u32) << 16) | ((input[i + 1] as u32) << 8) | (input[i + 2] as u32);
        out.push(TABLE[((n >> 18) & 63) as usize] as char);
        out.push(TABLE[((n >> 12) & 63) as usize] as char);
        out.push(TABLE[((n >> 6) & 63) as usize] as char);
        out.push(TABLE[(n & 63) as usize] as char);
        i += 3;
    }
    match input.len() - i {
        1 => {
            let n = (input[i] as u32) << 16;
            out.push(TABLE[((n >> 18) & 63) as usize] as char);
            out.push(TABLE[((n >> 12) & 63) as usize] as char);
        }
        2 => {
            let n = ((input[i] as u32) << 16) | ((input[i + 1] as u32) << 8);
            out.push(TABLE[((n >> 18) & 63) as usize] as char);
            out.push(TABLE[((n >> 12) & 63) as usize] as char);
            out.push(TABLE[((n >> 6) & 63) as usize] as char);
        }
        _ => {}
    }
    out
}

pub fn b64url_decode(s: &str) -> Result<Vec<u8>, String> {
    fn val(b: u8) -> Option<u32> {
        match b {
            b'A'..=b'Z' => Some((b - b'A') as u32),
            b'a'..=b'z' => Some((b - b'a' + 26) as u32),
            b'0'..=b'9' => Some((b - b'0' + 52) as u32),
            b'-' | b'+' => Some(62),
            b'_' | b'/' => Some(63),
            _ => None,
        }
    }
    let clean: Vec<u8> = s
        .trim()
        .bytes()
        .filter(|&b| b != b'=' && !b.is_ascii_whitespace())
        .collect();
    let mut out = Vec::with_capacity((clean.len() * 3) / 4);
    let mut i = 0;
    while i < clean.len() {
        let rem = clean.len() - i;
        if rem < 2 {
            return Err("invalid base64url length".into());
        }
        let a = val(clean[i]).ok_or("invalid base64url char")?;
        let b = val(clean[i + 1]).ok_or("invalid base64url char")?;
        out.push(((a << 2) | (b >> 4)) as u8);
        if rem >= 3 {
            let c = val(clean[i + 2]).ok_or("invalid base64url char")?;
            out.push((((b & 0xf) << 4) | (c >> 2)) as u8);
            if rem >= 4 {
                let d = val(clean[i + 3]).ok_or("invalid base64url char")?;
                out.push((((c & 0x3) << 6) | d) as u8);
            }
        }
        i += 4;
    }
    Ok(out)
}

#[cfg(target_family = "wasm")]
#[wasm_bindgen]
pub fn pock_pq_initiate(recipient_kem_pub_b64: &str, session_id: &str) -> Result<String, JsValue> {
    let pk_bytes = b64url_decode(recipient_kem_pub_b64).map_err(|e| JsValue::from_str(&e))?;
    let pk = pock_core::kem::KemPublic::from_bytes(&pk_bytes)
        .map_err(|e| JsValue::from_str(&format!("invalid kem pubkey: {e}")))?;
    let (ct, key) = pock_core::p2p::p2p_initiate_session(&pk, session_id);
    let obj = serde_json::json!({
        "kem_ct_b64": b64url_encode(&ct),
        "key_b64": b64url_encode(key.as_bytes()),
    });
    Ok(obj.to_string())
}

#[cfg(target_family = "wasm")]
#[wasm_bindgen]
pub fn pock_pq_accept(kem_sec_b64: &str, kem_ct_b64: &str, session_id: &str) -> Result<String, JsValue> {
    let sec_bytes = b64url_decode(kem_sec_b64).map_err(|e| JsValue::from_str(&e))?;
    let ct_bytes = b64url_decode(kem_ct_b64).map_err(|e| JsValue::from_str(&e))?;
    let sec = pock_core::kem::KemSecret::from_bytes(&sec_bytes)
        .map_err(|e| JsValue::from_str(&format!("invalid kem secret: {e}")))?;
    let key = pock_core::p2p::p2p_accept_session(&sec, &ct_bytes, session_id)
        .map_err(|e| JsValue::from_str(&format!("kem decap failed: {e}")))?;
    Ok(b64url_encode(key.as_bytes()))
}

#[cfg(target_family = "wasm")]
#[wasm_bindgen]
pub fn pock_pq_seal_chunk(
    key_b64: &str,
    session_id: &str,
    chunk_index: u32,
    is_final: bool,
    plaintext: &[u8],
) -> Result<Vec<u8>, JsValue> {
    let kb = b64url_decode(key_b64).map_err(|e| JsValue::from_str(&e))?;
    let arr: [u8; 32] = kb.try_into().map_err(|_| JsValue::from_str("key must be 32 bytes"))?;
    let key = pock_core::aead::AeadKey::from_bytes(arr);
    Ok(pock_core::p2p::p2p_seal_chunk(&key, session_id, chunk_index as u64, is_final, plaintext))
}

#[cfg(target_family = "wasm")]
#[wasm_bindgen]
pub fn pock_pq_open_chunk(
    key_b64: &str,
    session_id: &str,
    chunk_index: u32,
    is_final: bool,
    ciphertext: &[u8],
) -> Result<Vec<u8>, JsValue> {
    let kb = b64url_decode(key_b64).map_err(|e| JsValue::from_str(&e))?;
    let arr: [u8; 32] = kb.try_into().map_err(|_| JsValue::from_str("key must be 32 bytes"))?;
    let key = pock_core::aead::AeadKey::from_bytes(arr);
    pock_core::p2p::p2p_open_chunk(&key, session_id, chunk_index as u64, is_final, ciphertext)
        .map_err(|e| JsValue::from_str(&format!("chunk AEAD verify failed: {e}")))
}

#[cfg(target_family = "wasm")]
#[wasm_bindgen]
pub fn pock_pq_generate_kem() -> String {
    let (sec, pubk) = pock_core::kem::kem_generate();
    serde_json::json!({
        "kem_pub_b64": b64url_encode(&pubk.as_bytes()),
        "kem_sec_b64": b64url_encode(&sec.to_bytes()),
    })
    .to_string()
}
