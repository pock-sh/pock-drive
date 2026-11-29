use serde::{Deserialize, Serialize};

pub const APP_VERSION: &str = env!("CARGO_PKG_VERSION");
pub const UPDATE_REPO: &str = "pock-sh/pock-drive";

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct DesktopUpdateStatus {
    pub current_version: String,
    pub latest_version: String,
    pub update_available: bool,
    pub release_url: String,
    pub asset_name: String,
    pub asset_url: String,
    pub checksum_url: String,
    pub notes: String,
}

pub fn normalize_version(v: &str) -> String {
    let s = v.trim().trim_start_matches('v');
    if s.is_empty() {
        "0.0.0".to_string()
    } else {
        s.to_string()
    }
}

fn parse_semver(v: &str) -> [u32; 3] {
    let clean = normalize_version(v);
    let core = clean.split(['-', '+']).next().unwrap_or("0.0.0");
    let mut out = [0u32; 3];
    for (i, part) in core.split('.').take(3).enumerate() {
        out[i] = part.parse::<u32>().unwrap_or(0);
    }
    out
}

pub fn is_newer(latest: &str, current: &str) -> bool {
    parse_semver(latest) > parse_semver(current)
}

#[cfg(target_family = "wasm")]
pub fn cleanup_old_binary() {}

#[cfg(target_family = "wasm")]
pub fn check_desktop_update() -> Result<DesktopUpdateStatus, String> {
    Ok(DesktopUpdateStatus {
        current_version: normalize_version(APP_VERSION),
        latest_version: normalize_version(APP_VERSION),
        update_available: false,
        ..Default::default()
    })
}

#[cfg(target_family = "wasm")]
pub fn install_desktop_update(_st: &DesktopUpdateStatus) -> Result<String, String> {
    Err("Desktop auto-update is only available in the native app.".into())
}

#[cfg(not(target_family = "wasm"))]
mod native {
    use super::*;
    use std::fs;
    use std::io::Read;
    use std::path::{Path, PathBuf};
    use std::process::Command;

    #[derive(Deserialize)]
    struct GhRelease {
        tag_name: String,
        html_url: String,
        #[serde(default)]
        body: String,
        #[serde(default)]
        assets: Vec<GhAsset>,
    }

    #[derive(Deserialize)]
    struct GhAsset {
        name: String,
        browser_download_url: String,
    }

    fn expected_asset_candidates() -> Vec<&'static str> {
        #[cfg(all(target_os = "macos", target_arch = "aarch64"))]
        return vec!["pock-desktop-darwin-arm64.tar.gz", "Pock-Drive-macos-arm64.tar.gz"];
        #[cfg(all(target_os = "macos", target_arch = "x86_64"))]
        return vec!["pock-desktop-darwin-x86_64.tar.gz", "pock-desktop-darwin-arm64.tar.gz"];
        #[cfg(all(target_os = "linux", target_arch = "x86_64"))]
        return vec!["pock-desktop-linux-x86_64.tar.gz", "pock-desktop-linux-amd64"];
        #[cfg(all(target_os = "linux", target_arch = "aarch64"))]
        return vec!["pock-desktop-linux-arm64"];
        #[cfg(all(target_os = "windows", target_arch = "x86_64"))]
        return vec!["pock-desktop-windows-x86_64.zip", "pock-desktop-windows-amd64.exe"];
        #[cfg(not(any(
            all(target_os = "macos", target_arch = "aarch64"),
            all(target_os = "macos", target_arch = "x86_64"),
            all(target_os = "linux", target_arch = "x86_64"),
            all(target_os = "linux", target_arch = "aarch64"),
            all(target_os = "windows", target_arch = "x86_64"),
        )))]
        return vec![];
    }

    pub fn cleanup_old_binary() {
        if let Ok(exe) = std::env::current_exe() {
            let mut old = exe.as_os_str().to_os_string();
            old.push(".old");
            let _ = fs::remove_file(PathBuf::from(old));
        }
    }

    pub fn check_desktop_update() -> Result<DesktopUpdateStatus, String> {
        let url = format!("https://api.github.com/repos/{UPDATE_REPO}/releases/latest");
        let resp = ureq::get(&url)
            .set("Accept", "application/vnd.github+json")
            .set("User-Agent", &format!("pock-desktop/{APP_VERSION}"))
            .call();

        let resp = match resp {
            Ok(r) => r,
            Err(ureq::Error::Status(404, _)) => {
                return Ok(DesktopUpdateStatus {
                    current_version: normalize_version(APP_VERSION),
                    latest_version: normalize_version(APP_VERSION),
                    update_available: false,
                    release_url: format!("https://github.com/{UPDATE_REPO}/releases"),
                    ..Default::default()
                });
            }
            Err(e) => return Err(format!("Update check failed: {e}")),
        };

        let rel: GhRelease = resp
            .into_json()
            .map_err(|e| format!("Invalid release JSON: {e}"))?;

        let candidates = expected_asset_candidates();
        let mut asset_name = String::new();
        let mut asset_url = String::new();
        for cand in &candidates {
            if let Some(a) = rel.assets.iter().find(|a| a.name == *cand) {
                asset_name = a.name.clone();
                asset_url = a.browser_download_url.clone();
                break;
            }
        }
        let checksum_url = if !asset_name.is_empty() {
            let sha_name = format!("{asset_name}.sha256");
            rel.assets
                .iter()
                .find(|a| a.name == sha_name)
                .map(|a| a.browser_download_url.clone())
                .unwrap_or_default()
        } else {
            String::new()
        };

        let cur = normalize_version(APP_VERSION);
        let latest = normalize_version(&rel.tag_name);
        let mut notes = rel.body.trim().to_string();
        if notes.len() > 800 {
            notes.truncate(800);
            notes.push('…');
        }

        Ok(DesktopUpdateStatus {
            update_available: is_newer(&latest, &cur),
            current_version: cur,
            latest_version: latest,
            release_url: rel.html_url,
            asset_name,
            asset_url,
            checksum_url,
            notes,
        })
    }

    pub fn install_desktop_update(st: &DesktopUpdateStatus) -> Result<String, String> {
        if !st.update_available {
            return Ok(format!("Already on latest version {}.", st.current_version));
        }
        if st.asset_url.is_empty() {
            return Err(format!(
                "No downloadable desktop asset found in release {}. Open {} to download manually.",
                st.latest_version, st.release_url
            ));
        }

        // Optional expected SHA-256 hash
        let expected_sha = if !st.checksum_url.is_empty() {
            ureq::get(&st.checksum_url)
                .set("User-Agent", &format!("pock-desktop/{APP_VERSION}"))
                .call()
                .ok()
                .and_then(|r| r.into_string().ok())
                .and_then(|s| s.split_whitespace().next().map(|h| h.to_lowercase()))
                .filter(|h| h.len() == 64)
        } else {
            None
        };

        let resp = ureq::get(&st.asset_url)
            .set("User-Agent", &format!("pock-desktop/{APP_VERSION}"))
            .call()
            .map_err(|e| format!("Download failed: {e}"))?;

        let mut bytes = Vec::new();
        resp.into_reader()
            .take(512 * 1024 * 1024)
            .read_to_end(&mut bytes)
            .map_err(|e| format!("Read download failed: {e}"))?;

        if let Some(exp) = expected_sha {
            let got = sha256_hex(&bytes);
            if got != exp {
                return Err(format!("Checksum mismatch (expected {exp}, got {got})"));
            }
        }

        let tmp_dir = std::env::temp_dir().join(format!("pock-drive-update-{}", std::process::id()));
        let _ = fs::remove_dir_all(&tmp_dir);
        fs::create_dir_all(&tmp_dir).map_err(|e| format!("Create temp dir: {e}"))?;
        let dl_path = tmp_dir.join(&st.asset_name);
        fs::write(&dl_path, &bytes).map_err(|e| format!("Write download: {e}"))?;

        #[cfg(target_os = "macos")]
        {
            if st.asset_name.ends_with(".dmg") {
                let _ = Command::new("open").arg(&dl_path).spawn();
                return Ok("Opened update installer DMG.".into());
            }
            let status = Command::new("tar")
                .args(["-xzf"])
                .arg(&dl_path)
                .arg("-C")
                .arg(&tmp_dir)
                .status()
                .map_err(|e| format!("Extract archive: {e}"))?;
            if !status.success() {
                return Err("Failed to extract macOS update archive".into());
            }
            let new_app = tmp_dir.join("Pock Drive.app");
            if !new_app.exists() {
                return Err("Update archive did not contain Pock Drive.app".into());
            }
            let target_app = current_macos_app_bundle()
                .unwrap_or_else(|| PathBuf::from("/Applications/Pock Drive.app"));
            let backup_app = target_app.with_extension("app.old");
            let _ = fs::remove_dir_all(&backup_app);
            if target_app.exists() {
                fs::rename(&target_app, &backup_app)
                    .map_err(|e| format!("Replace {}: {e}", target_app.display()))?;
            }
            if let Err(e) = fs::rename(&new_app, &target_app) {
                // Cross-device fallback (e.g. /tmp -> /Applications)
                let cp = Command::new("cp")
                    .args(["-R"])
                    .arg(&new_app)
                    .arg(&target_app)
                    .status();
                if cp.map(|s| s.success()).unwrap_or(false) {
                    let _ = fs::remove_dir_all(&backup_app);
                } else {
                    let _ = fs::rename(&backup_app, &target_app);
                    return Err(format!("Install updated app bundle: {e}"));
                }
            } else {
                let _ = fs::remove_dir_all(&backup_app);
            }
            let _ = fs::remove_dir_all(&tmp_dir);
            let app_str = target_app.to_string_lossy().replace('\'', "'\\''");
            let _ = Command::new("sh")
                .args(["-c", &format!("sleep 0.7 && open -n '{app_str}'")])
                .spawn();
            std::thread::spawn(|| {
                std::thread::sleep(std::time::Duration::from_millis(250));
                std::process::exit(0);
            });
            return Ok(format!("Updated to {} — relaunching…", st.latest_version));
        }

        #[cfg(target_os = "linux")]
        {
            use std::os::unix::fs::PermissionsExt;
            let exe = std::env::current_exe().map_err(|e| format!("Locate binary: {e}"))?;
            let src_bin = if st.asset_name.ends_with(".tar.gz") {
                let status = Command::new("tar")
                    .args(["-xzf"])
                    .arg(&dl_path)
                    .arg("-C")
                    .arg(&tmp_dir)
                    .status()
                    .map_err(|e| format!("Extract archive: {e}"))?;
                if !status.success() {
                    return Err("Failed to extract Linux update archive".into());
                }
                let nested = tmp_dir.join("pock-desktop-linux").join("pock-desktop");
                if nested.exists() { nested } else { tmp_dir.join("pock-desktop") }
            } else {
                dl_path.clone()
            };
            let _ = fs::set_permissions(&src_bin, fs::Permissions::from_mode(0o755));
            let staged = exe.with_extension("new");
            fs::copy(&src_bin, &staged).map_err(|e| format!("Stage binary: {e}"))?;
            let _ = fs::set_permissions(&staged, fs::Permissions::from_mode(0o755));
            fs::rename(&staged, &exe).map_err(|e| format!("Replace binary: {e}"))?;
            let _ = fs::remove_dir_all(&tmp_dir);
            let _ = Command::new(&exe).spawn();
            std::thread::spawn(|| {
                std::thread::sleep(std::time::Duration::from_millis(250));
                std::process::exit(0);
            });
            return Ok(format!("Updated to {} — relaunching…", st.latest_version));
        }

        #[cfg(target_os = "windows")]
        {
            let exe = std::env::current_exe().map_err(|e| format!("Locate binary: {e}"))?;
            let mut old_os = exe.as_os_str().to_os_string();
            old_os.push(".old");
            let old = PathBuf::from(old_os);
            let _ = fs::remove_file(&old);
            let src_exe = if st.asset_name.ends_with(".zip") {
                let ps_cmd = format!(
                    "Expand-Archive -Path '{}' -DestinationPath '{}' -Force",
                    dl_path.display(),
                    tmp_dir.display()
                );
                let status = Command::new("powershell")
                    .args(["-NoProfile", "-Command", &ps_cmd])
                    .status()
                    .map_err(|e| format!("Extract zip: {e}"))?;
                if !status.success() {
                    return Err("Failed to extract Windows update zip".into());
                }
                let nested = tmp_dir.join("pock-desktop-windows").join("pock-desktop.exe");
                if nested.exists() { nested } else { tmp_dir.join("pock-desktop.exe") }
            } else {
                dl_path.clone()
            };
            fs::rename(&exe, &old).map_err(|e| format!("Move running exe: {e}"))?;
            if let Err(e) = fs::copy(&src_exe, &exe) {
                let _ = fs::rename(&old, &exe);
                return Err(format!("Install updated exe: {e}"));
            }
            let _ = fs::remove_dir_all(&tmp_dir);
            let _ = Command::new(&exe).spawn();
            std::thread::spawn(|| {
                std::thread::sleep(std::time::Duration::from_millis(250));
                std::process::exit(0);
            });
            return Ok(format!("Updated to {} — relaunching…", st.latest_version));
        }

        #[allow(unreachable_code)]
        Err("Unsupported platform for self-update".into())
    }

    #[cfg(target_os = "macos")]
    fn current_macos_app_bundle() -> Option<PathBuf> {
        let exe = std::env::current_exe().ok()?;
        let mut p: &Path = exe.as_path();
        while let Some(parent) = p.parent() {
            if p.extension().and_then(|e| e.to_str()) == Some("app") {
                return Some(p.to_path_buf());
            }
            p = parent;
        }
        None
    }

    // Minimal zero-dependency FIPS 180-4 SHA-256 for release artifact verification.
    fn sha256_hex(data: &[u8]) -> String {
        const K: [u32; 64] = [
            0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
            0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
            0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
            0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
            0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
            0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
            0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
            0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
        ];
        let mut h: [u32; 8] = [
            0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a,
            0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
        ];
        let bit_len = (data.len() as u64).wrapping_mul(8);
        let mut msg = Vec::with_capacity(data.len() + 72);
        msg.extend_from_slice(data);
        msg.push(0x80);
        while (msg.len() % 64) != 56 {
            msg.push(0);
        }
        msg.extend_from_slice(&bit_len.to_be_bytes());
        for chunk in msg.chunks_exact(64) {
            let mut w = [0u32; 64];
            for i in 0..16 {
                w[i] = u32::from_be_bytes([chunk[4*i], chunk[4*i+1], chunk[4*i+2], chunk[4*i+3]]);
            }
            for i in 16..64 {
                let s0 = w[i-15].rotate_right(7) ^ w[i-15].rotate_right(18) ^ (w[i-15] >> 3);
                let s1 = w[i-2].rotate_right(17) ^ w[i-2].rotate_right(19) ^ (w[i-2] >> 10);
                w[i] = w[i-16].wrapping_add(s0).wrapping_add(w[i-7]).wrapping_add(s1);
            }
            let [mut a, mut b, mut c, mut d, mut e, mut f, mut g, mut hh] = h;
            for i in 0..64 {
                let s1 = e.rotate_right(6) ^ e.rotate_right(11) ^ e.rotate_right(25);
                let ch = (e & f) ^ ((!e) & g);
                let t1 = hh.wrapping_add(s1).wrapping_add(ch).wrapping_add(K[i]).wrapping_add(w[i]);
                let s0 = a.rotate_right(2) ^ a.rotate_right(13) ^ a.rotate_right(22);
                let maj = (a & b) ^ (a & c) ^ (b & c);
                let t2 = s0.wrapping_add(maj);
                hh = g; g = f; f = e; e = d.wrapping_add(t1);
                d = c; c = b; b = a; a = t1.wrapping_add(t2);
            }
            for (slot, delta) in h.iter_mut().zip([a, b, c, d, e, f, g, hh]) {
                *slot = slot.wrapping_add(delta);
            }
        }
        let mut out = String::with_capacity(64);
        for word in h {
            use std::fmt::Write;
            let _ = write!(&mut out, "{word:08x}");
        }
        out
    }
}

#[cfg(not(target_family = "wasm"))]
pub use native::{check_desktop_update, cleanup_old_binary, install_desktop_update};
