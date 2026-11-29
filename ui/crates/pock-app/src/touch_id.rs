//! Native macOS in-app Touch ID biometric unlock (LocalAuthentication) — zero browser handoff!

#[derive(Clone, Debug, serde::Serialize, serde::Deserialize)]
pub struct TouchIdSession {
    pub server_url: String,
    pub user_label: String,
    pub token: String,
}

#[derive(Clone, Debug)]
pub struct TouchIdMeta {
    pub server_url: String,
    pub user_label: String,
}

#[cfg(not(target_family = "wasm"))]
mod native {
    use super::*;
    use std::path::PathBuf;

    fn vault_path() -> PathBuf {
        let home = std::env::var("HOME").unwrap_or_else(|_| ".".into());
        PathBuf::from(home).join(".config").join("pock-drive").join("touchid_vault.json")
    }

    pub fn has_saved_touch_id() -> Option<TouchIdMeta> {
        #[cfg(target_os = "macos")]
        {
            let raw = std::fs::read_to_string(vault_path()).ok()?;
            let s: TouchIdSession = serde_json::from_str(&raw).ok()?;
            if s.token.trim().is_empty() {
                return None;
            }
            Some(TouchIdMeta {
                server_url: s.server_url,
                user_label: s.user_label,
            })
        }
        #[cfg(not(target_os = "macos"))]
        None
    }

    pub fn save_touch_id_session(server_url: &str, user_label: &str, token: &str) {
        if token.trim().is_empty() {
            return;
        }
        let path = vault_path();
        if let Some(parent) = path.parent() {
            let _ = std::fs::create_dir_all(parent);
        }
        let payload = serde_json::json!({
            "server_url": server_url,
            "user_label": user_label,
            "token": token,
        })
        .to_string();
        #[cfg(unix)]
        {
            use std::io::Write;
            use std::os::unix::fs::OpenOptionsExt;
            if let Ok(mut f) = std::fs::OpenOptions::new()
                .create(true)
                .write(true)
                .truncate(true)
                .mode(0o600)
                .open(&path)
            {
                let _ = f.write_all(payload.as_bytes());
                return;
            }
        }
        let _ = std::fs::write(path, payload);
    }

    pub fn clear_touch_id_session() {
        let _ = std::fs::remove_file(vault_path());
    }

    /// Prompts native macOS Touch ID directly over Pock Drive.app and returns the unlocked session.
    pub fn unlock_with_touch_id_blocking() -> Result<TouchIdSession, String> {
        #[cfg(target_os = "macos")]
        {
            let raw = std::fs::read_to_string(vault_path())
                .map_err(|_| "No saved Touch ID session yet — sign in once first.".to_string())?;
            let sess: TouchIdSession = serde_json::from_str(&raw)
                .map_err(|_| "Saved Touch ID session is invalid.".to_string())?;
            if sess.token.trim().is_empty() {
                return Err("No saved Touch ID token.".into());
            }
            let exe = std::env::current_exe().ok();
            let helper = exe
                .as_ref()
                .and_then(|e| e.parent())
                .map(|d| d.join("pock-touchid"))
                .filter(|p| p.exists())
                .unwrap_or_else(|| PathBuf::from("/Applications/Pock Drive.app/Contents/MacOS/pock-touchid"));
            if !helper.exists() {
                return Err(format!("Touch ID helper not found at {}", helper.display()));
            }
            let reason = format!("Unlock Pock Drive ({})", sess.user_label);
            let out = std::process::Command::new(helper)
                .arg(&reason)
                .output()
                .map_err(|e| format!("Failed to invoke Touch ID: {e}"))?;
            if out.status.success() {
                Ok(sess)
            } else {
                let err = String::from_utf8_lossy(&out.stderr).trim().to_string();
                Err(if err.is_empty() { "Touch ID cancelled".into() } else { err })
            }
        }
        #[cfg(not(target_os = "macos"))]
        Err("Native Touch ID is macOS-only".into())
    }
}

#[cfg(target_family = "wasm")]
mod native {
    use super::*;
    pub fn has_saved_touch_id() -> Option<TouchIdMeta> { None }
    pub fn save_touch_id_session(_: &str, _: &str, _: &str) {}
    pub fn clear_touch_id_session() {}
    pub fn unlock_with_touch_id_blocking() -> Result<TouchIdSession, String> {
        Err("Native Touch ID requires desktop app".into())
    }
}

pub use native::*;
