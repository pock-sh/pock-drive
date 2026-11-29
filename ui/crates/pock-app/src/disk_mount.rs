//! Integrated Local Disk Mount Manager with Built-In Loopback WebDAV Proxy.
//!
//! Why a local loopback bridge (`http://127.0.0.1:<port>/<VolumeName>/`)?
//! 1. macOS Finder names the mounted volume cleanly after `<VolumeName>` (e.g. `Harrison Drive`,
//!    `Alex Drive`, `Shanties`) — NEVER `/Volumes/dav`!
//! 2. Zero macOS Keychain password prompts: the local bridge injects `Authorization: Basic pock:<odt_token>`
//!    and proxies over HTTPS to `<remote>/dav/<subpath>/` transparently.
//! 3. Supports per-mount custom subfolder roots, live OS mount status verification, auto-mount persistence,
//!    and real-time request/byte telemetry right inside Pock Drive.app.

use serde::{Deserialize, Serialize};

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MountedDiskState {
    pub id: String,
    pub server_id: String,
    pub display_name: String,
    pub volume_name: String,
    pub subpath: String,
    pub mount_point: String,
    pub dav_url: String,
    pub local_port: u16,
    pub mounted: bool,
    pub auto_mount: bool,
    pub backend: String,
    pub status_msg: String,
}

#[derive(Clone, Debug, Default)]
pub struct OsMountEntry {
    pub source: String,
    pub mount_point: String,
    pub is_legacy_dav: bool,
}

#[derive(Clone, Debug, Default)]
pub struct BridgeStats {
    pub requests: u64,
    pub bytes_proxied: u64,
}

pub fn is_native_desktop() -> bool {
    !cfg!(target_family = "wasm")
}

pub fn sanitize_volume_name(name: &str) -> String {
    let clean: String = name
        .chars()
        .map(|c| if c.is_ascii_alphanumeric() || c == '-' || c == '_' || c == ' ' { c } else { '-' })
        .collect();
    let trimmed = clean.trim();
    if trimmed.is_empty() { "Pock Drive".into() } else { trimmed.to_string() }
}

pub fn encode_path_segment(s: &str) -> String {
    let mut out = String::new();
    for b in s.bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => out.push(b as char),
            _ => out.push_str(&format!("%{:02X}", b)),
        }
    }
    out
}

pub fn authenticated_dav_url(dav_url: &str, token: &str) -> String {
    if let Some(rest) = dav_url.strip_prefix("https://") {
        format!("https://pock:{token}@{rest}")
    } else if let Some(rest) = dav_url.strip_prefix("http://") {
        format!("http://pock:{token}@{rest}")
    } else {
        dav_url.to_string()
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn config_dir() -> std::path::PathBuf {
    #[cfg(target_os = "windows")]
    let dir = {
        let base = std::env::var("APPDATA")
            .or_else(|_| std::env::var("USERPROFILE"))
            .unwrap_or_else(|_| "C:\\Temp".into());
        std::path::PathBuf::from(base).join("pock-drive")
    };
    #[cfg(not(target_os = "windows"))]
    let dir = {
        let base = std::env::var("XDG_CONFIG_HOME").unwrap_or_else(|_| {
            let home = std::env::var("HOME").unwrap_or_else(|_| "/tmp".into());
            format!("{home}/.config")
        });
        std::path::PathBuf::from(base).join("pock-drive")
    };
    let _ = std::fs::create_dir_all(&dir);
    dir
}

#[cfg(not(target_family = "wasm"))]
pub fn mounts_root_dir() -> std::path::PathBuf {
    #[cfg(target_os = "windows")]
    let base = std::env::var("USERPROFILE").unwrap_or_else(|_| "C:\\Users\\Public".into());
    #[cfg(not(target_os = "windows"))]
    let base = std::env::var("HOME").unwrap_or_else(|_| "/tmp".into());
    let dir = std::path::PathBuf::from(base).join("PockMounts");
    let _ = std::fs::create_dir_all(&dir);
    dir
}

#[cfg(target_os = "windows")]
fn pick_free_windows_drive() -> String {
    for letter in ['P', 'Q', 'R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z'] {
        let root = format!("{letter}:\\");
        if !std::path::Path::new(&root).exists() {
            return format!("{letter}:");
        }
    }
    "*".into()
}

#[cfg(not(target_family = "wasm"))]
pub fn load_persisted_mounts() -> Vec<MountedDiskState> {
    let p = config_dir().join("mounts.json");
    let mut list: Vec<MountedDiskState> = std::fs::read_to_string(p)
        .ok()
        .and_then(|s| serde_json::from_str(&s).ok())
        .unwrap_or_default();
    let live = detect_live_os_mounts();
    for m in &mut list {
        m.mounted = live.iter().any(|l| l.mount_point == m.mount_point);
    }
    list
}

#[cfg(target_family = "wasm")]
pub fn load_persisted_mounts() -> Vec<MountedDiskState> {
    Vec::new()
}

#[cfg(not(target_family = "wasm"))]
pub fn save_persisted_mounts(mounts: &[MountedDiskState]) {
    let p = config_dir().join("mounts.json");
    if let Ok(json) = serde_json::to_string_pretty(mounts) {
        let _ = std::fs::write(p, json);
    }
}

#[cfg(target_family = "wasm")]
pub fn save_persisted_mounts(_mounts: &[MountedDiskState]) {}

/// Inspects actual OS mounted WebDAV volumes (`mount` output) so UI always reflects reality.
#[cfg(not(target_family = "wasm"))]
pub fn detect_live_os_mounts() -> Vec<OsMountEntry> {
    let mut out = Vec::new();
    #[cfg(target_os = "macos")]
    {
        if let Ok(res) = std::process::Command::new("/sbin/mount").output() {
            let txt = String::from_utf8_lossy(&res.stdout);
            for line in txt.lines() {
                if !line.contains("webdav")
                    && !line.contains("/dav")
                    && !line.contains("127.0.0.1:")
                    && !line.contains("PockMounts")
                    && !line.contains("macfuse")
                    && !line.contains("fuse-t")
                    && !line.contains("osxfuse")
                {
                    continue;
                }
                if let Some((src, rest)) = line.split_once(" on ") {
                    let mp = rest.split(" (").next().unwrap_or("").trim().to_string();
                    if !mp.is_empty() {
                        let is_legacy = mp == "/Volumes/dav" || mp.ends_with("/dav");
                        out.push(OsMountEntry {
                            source: src.trim().to_string(),
                            mount_point: mp,
                            is_legacy_dav: is_legacy,
                        });
                    }
                }
            }
        }
    }
    #[cfg(target_os = "linux")]
    {
        if let Ok(txt) = std::fs::read_to_string("/proc/mounts") {
            for line in txt.lines() {
                let parts: Vec<&str> = line.split_whitespace().collect();
                if parts.len() < 3 {
                    continue;
                }
                let src = parts[0];
                let mp = parts[1].replace("\\040", " ");
                let fstype = parts[2];
                if mp.contains("PockMounts")
                    || src.contains("127.0.0.1:")
                    || fstype.contains("fuse.sshfs")
                    || fstype.contains("fuse.rclone")
                    || fstype.contains("davfs")
                {
                    out.push(OsMountEntry {
                        source: src.to_string(),
                        mount_point: mp,
                        is_legacy_dav: false,
                    });
                }
            }
        }
    }
    #[cfg(target_os = "windows")]
    {
        if let Ok(res) = std::process::Command::new("net").arg("use").output() {
            let txt = String::from_utf8_lossy(&res.stdout);
            for line in txt.lines() {
                if line.contains("127.0.0.1") || line.contains("dav") || line.contains("Pock") {
                    let parts: Vec<&str> = line.split_whitespace().collect();
                    if let Some(drive) = parts.iter().find(|p| p.len() == 2 && p.ends_with(':')) {
                        let remote = parts.iter().find(|p| p.starts_with("\\\\") || p.starts_with("http")).copied().unwrap_or("");
                        out.push(OsMountEntry {
                            source: remote.to_string(),
                            mount_point: drive.to_string(),
                            is_legacy_dav: false,
                        });
                    }
                }
            }
        }
    }
    out
}

#[cfg(target_family = "wasm")]
pub fn detect_live_os_mounts() -> Vec<OsMountEntry> {
    Vec::new()
}

// ---- Embedded Multi-Threaded Loopback WebDAV Bridge (Native Only) ----

#[cfg(not(target_family = "wasm"))]
mod loopback_dav {
    use std::collections::HashMap;
    use std::io::{BufRead, BufReader, Read, Write};
    use std::net::{TcpListener, TcpStream};
    use std::sync::atomic::{AtomicU64, Ordering};
    use std::sync::{Mutex, OnceLock};
    use std::time::{Duration, Instant};

    #[derive(Clone)]
    pub struct ProxyTarget {
        pub remote_dav_base: String,
        pub subpath: String,
        pub basic_auth: String,
        pub mount_prefix: String,
    }

    #[derive(Clone)]
    struct CachedPropfind {
        status: u16,
        status_text: String,
        headers: Vec<(String, String)>,
        body: Vec<u8>,
        expires_at: Instant,
    }

    static BRIDGE_PORT: OnceLock<u16> = OnceLock::new();
    static ROUTES: OnceLock<Mutex<HashMap<String, ProxyTarget>>> = OnceLock::new();
    static PROPFIND_CACHE: OnceLock<Mutex<HashMap<String, CachedPropfind>>> = OnceLock::new();
    static AGENT: OnceLock<ureq::Agent> = OnceLock::new();
    pub static REQ_COUNT: AtomicU64 = AtomicU64::new(0);
    pub static BYTES_PROXIED: AtomicU64 = AtomicU64::new(0);

    fn routes() -> &'static Mutex<HashMap<String, ProxyTarget>> {
        ROUTES.get_or_init(|| Mutex::new(HashMap::new()))
    }

    fn propfind_cache() -> &'static Mutex<HashMap<String, CachedPropfind>> {
        PROPFIND_CACHE.get_or_init(|| Mutex::new(HashMap::new()))
    }

    fn agent() -> &'static ureq::Agent {
        AGENT.get_or_init(|| {
            ureq::AgentBuilder::new()
                .timeout_connect(Duration::from_secs(10))
                .timeout(Duration::from_secs(120))
                .build()
        })
    }

    /// Instant local short-circuit for macOS Finder metadata probe noise.
    /// Finder fires dozens of `._*` / `.DS_Store` / `.Spotlight-V100` probes per folder open;
    /// answering 404 locally in ~0.05ms avoids hundreds of wasted HTTPS round-trips.
    fn is_finder_noise(raw_target: &str) -> bool {
        let path_no_q = raw_target.split('?').next().unwrap_or(raw_target);
        for seg in path_no_q.split('/') {
            if seg.is_empty() {
                continue;
            }
            if seg.starts_with("._")
                || seg == ".DS_Store"
                || seg == ".Spotlight-V100"
                || seg == ".fseventsd"
                || seg == ".TemporaryItems"
                || seg == ".Trashes"
                || seg == ".ql_disablethumbnails"
                || seg == ".ql_disablecache"
                || seg == ".metadata_never_index"
                || seg == "Icon%0D"
                || seg == "Icon%0d"
                || seg == ".localized"
            {
                return true;
            }
        }
        false
    }

    fn b64_std(input: &[u8]) -> String {
        const T: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
        let mut out = String::with_capacity((input.len() * 4).div_ceil(3));
        let mut i = 0;
        while i + 3 <= input.len() {
            let n = ((input[i] as u32) << 16) | ((input[i + 1] as u32) << 8) | (input[i + 2] as u32);
            out.push(T[((n >> 18) & 63) as usize] as char);
            out.push(T[((n >> 12) & 63) as usize] as char);
            out.push(T[((n >> 6) & 63) as usize] as char);
            out.push(T[(n & 63) as usize] as char);
            i += 3;
        }
        match input.len() - i {
            1 => {
                let n = (input[i] as u32) << 16;
                out.push(T[((n >> 18) & 63) as usize] as char);
                out.push(T[((n >> 12) & 63) as usize] as char);
                out.push('=');
                out.push('=');
            }
            2 => {
                let n = ((input[i] as u32) << 16) | ((input[i + 1] as u32) << 8);
                out.push(T[((n >> 18) & 63) as usize] as char);
                out.push(T[((n >> 12) & 63) as usize] as char);
                out.push(T[((n >> 6) & 63) as usize] as char);
                out.push('=');
            }
            _ => {}
        }
        out
    }

    pub fn ensure_bridge_started() -> Result<u16, String> {
        if let Some(&p) = BRIDGE_PORT.get() {
            return Ok(p);
        }
        let listener = TcpListener::bind("127.0.0.1:0").map_err(|e| format!("bind loopback failed: {e}"))?;
        let port = listener.local_addr().map_err(|e| e.to_string())?.port();
        let _ = BRIDGE_PORT.set(port);
        std::thread::spawn(move || {
            for stream in listener.incoming().flatten() {
                let _ = stream.set_nodelay(true);
                std::thread::spawn(move || {
                    let _ = handle_conn(stream);
                });
            }
        });
        Ok(port)
    }

    pub fn register_route(encoded_vol: &str, remote_dav_base: &str, subpath: &str, token: &str) -> Result<u16, String> {
        let port = ensure_bridge_started()?;
        let clean_sub = subpath.trim().trim_matches('/').to_string();
        let prefix = format!("/{encoded_vol}");
        let target = ProxyTarget {
            remote_dav_base: remote_dav_base.trim_end_matches('/').to_string(),
            subpath: clean_sub,
            basic_auth: format!("Basic {}", b64_std(format!("pock:{token}").as_bytes())),
            mount_prefix: prefix.clone(),
        };
        routes().lock().unwrap().insert(prefix, target);
        propfind_cache().lock().unwrap().clear();
        Ok(port)
    }

    fn write_buffered_response(
        stream: &mut TcpStream,
        method: &str,
        status: u16,
        status_text: &str,
        resp_headers: &[(String, String)],
        body: &[u8],
    ) -> std::io::Result<()> {
        let mut head = format!("HTTP/1.1 {status} {status_text}\r\n");
        for (k, v) in resp_headers {
            let kl = k.to_ascii_lowercase();
            if matches!(kl.as_str(), "content-length" | "transfer-encoding" | "connection") {
                continue;
            }
            head.push_str(&format!("{k}: {v}\r\n"));
        }
        head.push_str(&format!("Content-Length: {}\r\nConnection: close\r\n\r\n", body.len()));
        stream.write_all(head.as_bytes())?;
        if method != "HEAD" && !body.is_empty() {
            stream.write_all(body)?;
        }
        stream.flush()
    }

    fn handle_conn(mut stream: TcpStream) -> std::io::Result<()> {
        let _ = stream.set_read_timeout(Some(Duration::from_secs(30)));
        let mut reader = BufReader::new(stream.try_clone()?);
        let mut req_line = String::new();
        if reader.read_line(&mut req_line)? == 0 {
            return Ok(());
        }
        let parts: Vec<&str> = req_line.trim().split_whitespace().collect();
        if parts.len() < 2 {
            return Ok(());
        }
        let method = parts[0].to_string();
        let raw_target = parts[1].to_string();

        let mut headers = Vec::new();
        let mut content_len: usize = 0;
        let mut is_chunked = false;
        let mut expect_100 = false;
        let mut depth_hdr = String::new();
        loop {
            let mut line = String::new();
            if reader.read_line(&mut line)? == 0 {
                break;
            }
            let trimmed = line.trim_end_matches(&['\r', '\n'][..]);
            if trimmed.is_empty() {
                break;
            }
            if let Some((k, v)) = trimmed.split_once(':') {
                let kl = k.trim().to_ascii_lowercase();
                let val = v.trim().to_string();
                if kl == "content-length" {
                    content_len = val.parse().unwrap_or(0);
                } else if kl == "transfer-encoding" && val.to_ascii_lowercase().contains("chunked") {
                    is_chunked = true;
                } else if kl == "expect" && val.to_ascii_lowercase().contains("100-continue") {
                    expect_100 = true;
                } else if kl == "depth" {
                    depth_hdr = val.clone();
                }
                headers.push((k.trim().to_string(), val));
            }
        }

        if expect_100 {
            let _ = stream.write_all(b"HTTP/1.1 100 Continue\r\n\r\n");
            let _ = stream.flush();
        }

        // Read request body (supports Content-Length and chunked transfer encoding from macOS webdavfs)
        let mut body = Vec::new();
        if is_chunked {
            loop {
                let mut sz_line = String::new();
                if reader.read_line(&mut sz_line)? == 0 { break; }
                let hex_str = sz_line.trim().split(';').next().unwrap_or("0");
                let sz = usize::from_str_radix(hex_str, 16).unwrap_or(0);
                if sz == 0 {
                    let mut crlf = String::new();
                    let _ = reader.read_line(&mut crlf);
                    break;
                }
                let mut chunk = vec![0u8; sz];
                reader.read_exact(&mut chunk)?;
                body.extend_from_slice(&chunk);
                let mut crlf = [0u8; 2];
                let _ = reader.read_exact(&mut crlf);
            }
        } else if content_len > 0 {
            body.resize(content_len, 0);
            reader.read_exact(&mut body)?;
        }

        // 1. Instant 0.05ms local short-circuit for macOS Finder AppleDouble & Spotlight metadata noise!
        if is_finder_noise(&raw_target) {
            if matches!(method.as_str(), "PROPFIND" | "GET" | "HEAD" | "DELETE") {
                let resp = b"HTTP/1.1 404 Not Found\r\nContent-Length: 9\r\nConnection: close\r\n\r\nNot Found";
                let _ = stream.write_all(resp);
                let _ = stream.flush();
                return Ok(());
            }
        }

        // Resolve matching mounted volume prefix
        let target_opt = {
            let map = routes().lock().unwrap();
            map.iter()
                .find(|(pfx, _)| raw_target == **pfx || raw_target.starts_with(&format!("{pfx}/")))
                .map(|(_, t)| t.clone())
        };
        let Some(target) = target_opt else {
            let resp = b"HTTP/1.1 404 Not Found\r\nContent-Length: 9\r\nConnection: close\r\n\r\nNot Found";
            let _ = stream.write_all(resp);
            let _ = stream.flush();
            return Ok(());
        };

        REQ_COUNT.fetch_add(1, Ordering::Relaxed);

        // Invalidate PROPFIND cache on any mutating method
        if matches!(method.as_str(), "PUT" | "DELETE" | "MKCOL" | "MOVE" | "COPY" | "PROPPATCH") {
            propfind_cache().lock().unwrap().clear();
        }

        // 2. Check short-TTL RAM PROPFIND cache (eliminates Finder's 7x duplicate PROPFIND storm!)
        let cache_key = if method == "PROPFIND" {
            Some(format!("{raw_target}\x00{depth_hdr}\x00{}", body.len()))
        } else {
            None
        };
        if let Some(ref ck) = cache_key {
            let hit = {
                let mut cache = propfind_cache().lock().unwrap();
                if let Some(entry) = cache.get(ck) {
                    if entry.expires_at > Instant::now() {
                        Some(entry.clone())
                    } else {
                        cache.remove(ck);
                        None
                    }
                } else {
                    None
                }
            };
            if let Some(entry) = hit {
                return write_buffered_response(
                    &mut stream,
                    &method,
                    entry.status,
                    &entry.status_text,
                    &entry.headers,
                    &entry.body,
                );
            }
        }

        let rest = raw_target.strip_prefix(&target.mount_prefix).unwrap_or("/");
        let rest_clean = if rest.is_empty() { "/" } else { rest };
        let upstream_url = if target.subpath.is_empty() {
            format!("{}{}", target.remote_dav_base, rest_clean)
        } else {
            format!("{}/{}{}", target.remote_dav_base, target.subpath, rest_clean)
        };

        let mut ureq_req = agent().request(&method, &upstream_url).set("Authorization", &target.basic_auth);
        for (k, v) in &headers {
            let kl = k.to_ascii_lowercase();
            if matches!(kl.as_str(), "host" | "authorization" | "content-length" | "transfer-encoding" | "connection" | "expect") {
                continue;
            }
            if kl == "destination" {
                if let Some(pos) = v.find(&target.mount_prefix) {
                    let tail = &v[pos + target.mount_prefix.len()..];
                    let rewritten = if target.subpath.is_empty() {
                        format!("{}{}", target.remote_dav_base, tail)
                    } else {
                        format!("{}/{}{}", target.remote_dav_base, target.subpath, tail)
                    };
                    ureq_req = ureq_req.set(k, &rewritten);
                    continue;
                }
            }
            ureq_req = ureq_req.set(k, v);
        }

        let ureq_resp = if body.is_empty() {
            ureq_req.call()
        } else {
            BYTES_PROXIED.fetch_add(body.len() as u64, Ordering::Relaxed);
            ureq_req.send_bytes(&body)
        };

        // 3. Zero-buffer streaming fast path for GET (instant QuickLook & video scrubbing in Finder!)
        if method == "GET" {
            let resp_obj = match ureq_resp {
                Ok(r) | Err(ureq::Error::Status(_, r)) => r,
                Err(e) => {
                    let msg = format!("Bridge error: {e}");
                    return write_buffered_response(
                        &mut stream,
                        &method,
                        502,
                        "Bad Gateway",
                        &[("Content-Type".into(), "text/plain".into())],
                        msg.as_bytes(),
                    );
                }
            };
            let status = resp_obj.status();
            let status_text = resp_obj.status_text().to_string();
            let mut head = format!("HTTP/1.1 {status} {status_text}\r\n");
            let mut has_cl = false;
            for name in resp_obj.headers_names() {
                if let Some(val) = resp_obj.header(&name) {
                    let nl = name.to_ascii_lowercase();
                    if matches!(nl.as_str(), "transfer-encoding" | "connection") {
                        continue;
                    }
                    if nl == "content-length" {
                        has_cl = true;
                    }
                    head.push_str(&format!("{name}: {val}\r\n"));
                }
            }
            if !has_cl {
                head.push_str("Connection: close\r\n\r\n");
            } else {
                head.push_str("Connection: close\r\n\r\n");
            }
            stream.write_all(head.as_bytes())?;
            let mut rdr = resp_obj.into_reader();
            let mut chunk = [0u8; 64 * 1024];
            loop {
                match rdr.read(&mut chunk) {
                    Ok(0) => break,
                    Ok(n) => {
                        BYTES_PROXIED.fetch_add(n as u64, Ordering::Relaxed);
                        if stream.write_all(&chunk[..n]).is_err() {
                            break;
                        }
                    }
                    Err(_) => break,
                }
            }
            let _ = stream.flush();
            return Ok(());
        }

        let (status, status_text, resp_headers, resp_body) = match ureq_resp {
            Ok(r) => read_ureq_response(r),
            Err(ureq::Error::Status(_, r)) => read_ureq_response(r),
            Err(e) => (502, "Bad Gateway".into(), vec![("Content-Type".into(), "text/plain".into())], format!("Bridge error: {e}").into_bytes()),
        };

        // Rewrite WebDAV XML <D:href> paths from `/dav/<subpath>...` -> `/<VolumeName>...`
        let is_xml = resp_headers.iter().any(|(k, v)| k.eq_ignore_ascii_case("content-type") && v.to_ascii_lowercase().contains("xml"));
        let final_body = if is_xml || status == 207 {
            let txt = String::from_utf8_lossy(&resp_body);
            let old_base = if target.subpath.is_empty() {
                "/dav".to_string()
            } else {
                format!("/dav/{}", target.subpath)
            };
            let replaced = txt
                .replace(&format!(">{old_base}/"), &format!(">{}/", target.mount_prefix))
                .replace(&format!(">{old_base}<"), &format!(">{}<", target.mount_prefix));
            replaced.into_bytes()
        } else {
            resp_body
        };

        if let Some(ck) = cache_key {
            if status == 207 && final_body.len() <= 16 * 1024 * 1024 {
                let mut cache = propfind_cache().lock().unwrap();
                if cache.len() >= 64 {
                    cache.clear();
                }
                cache.insert(ck, CachedPropfind {
                    status,
                    status_text: status_text.clone(),
                    headers: resp_headers.clone(),
                    body: final_body.clone(),
                    expires_at: Instant::now() + Duration::from_secs(8),
                });
            }
        }

        BYTES_PROXIED.fetch_add(final_body.len() as u64, Ordering::Relaxed);
        write_buffered_response(&mut stream, &method, status, &status_text, &resp_headers, &final_body)
    }

    fn read_ureq_response(r: ureq::Response) -> (u16, String, Vec<(String, String)>, Vec<u8>) {
        let status = r.status();
        let status_text = r.status_text().to_string();
        let mut hdrs = Vec::new();
        for name in r.headers_names() {
            if let Some(val) = r.header(&name) {
                hdrs.push((name, val.to_string()));
            }
        }
        let mut buf = Vec::new();
        let _ = r.into_reader().take(256 * 1024 * 1024).read_to_end(&mut buf);
        (status, status_text, hdrs, buf)
    }
}

pub fn bridge_stats() -> BridgeStats {
    #[cfg(not(target_family = "wasm"))]
    {
        use std::sync::atomic::Ordering;
        BridgeStats {
            requests: loopback_dav::REQ_COUNT.load(Ordering::Relaxed),
            bytes_proxied: loopback_dav::BYTES_PROXIED.load(Ordering::Relaxed),
        }
    }
    #[cfg(target_family = "wasm")]
    BridgeStats::default()
}

/// Mounts a Drive server (or specific subfolder) cleanly in Finder under its custom Volume Name!
#[cfg(not(target_family = "wasm"))]
pub fn mount_server_disk_custom(
    server_id: &str,
    display_name: &str,
    custom_volume_name: &str,
    subpath: &str,
    dav_url: &str,
    token: &str,
) -> Result<MountedDiskState, String> {
    let vol_name = sanitize_volume_name(if custom_volume_name.trim().is_empty() { display_name } else { custom_volume_name });
    let encoded_vol = encode_path_segment(&vol_name);
    let port = loopback_dav::register_route(&encoded_vol, dav_url, subpath, token)?;
    let local_url = format!("http://127.0.0.1:{port}/{encoded_vol}/");

    let mount_pt = mounts_root_dir().join(&vol_name);
    let mount_pt_str = mount_pt.to_string_lossy().to_string();
    // Only detach if this exact mount point is actually mounted right now
    if detect_live_os_mounts().iter().any(|m| m.mount_point == mount_pt_str) {
        let _ = unmount_server_disk(&mount_pt_str);
    }
    std::fs::create_dir_all(&mount_pt).map_err(|e| format!("mkdir failed: {e}"))?;

    #[cfg(target_os = "macos")]
    {
        use std::process::Stdio;
        // CRITICAL: Never use `.output()` on `/sbin/mount_webdav`! On macOS it forks
        // `webdavfs_agent` which can inherit stdout/stderr pipes and block `.output()` forever.
        // Redirect stdin/stdout to /dev/null and stderr to a temp file, then poll with a hard timeout.
        let err_log = std::env::temp_dir().join(format!("pock-mount-{}-{}.err", std::process::id(), port));
        let err_file = std::fs::File::create(&err_log).ok();
        let stderr_cfg = err_file.map(Stdio::from).unwrap_or_else(Stdio::null);

        let mut child = std::process::Command::new("/sbin/mount_webdav")
            .arg("-v")
            .arg(&vol_name)
            .arg(&local_url)
            .arg(&mount_pt)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(stderr_cfg)
            .spawn()
            .map_err(|e| format!("mount_webdav launch failed: {e}"))?;

        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(15);
        let status = loop {
            match child.try_wait() {
                Ok(Some(st)) => break Ok(st),
                Ok(None) => {
                    if std::time::Instant::now() >= deadline {
                        let _ = child.kill();
                        let _ = child.wait();
                        break Err("Timed out waiting for macOS mount_webdav (15s)".to_string());
                    }
                    std::thread::sleep(std::time::Duration::from_millis(60));
                }
                Err(e) => break Err(format!("wait failed: {e}")),
            }
        };
        let err_txt = std::fs::read_to_string(&err_log).unwrap_or_default().trim().to_string();
        let _ = std::fs::remove_file(&err_log);

        match status {
            Ok(st) if st.success() => {
                return Ok(MountedDiskState {
                    id: format!("{server_id}:{vol_name}"),
                    server_id: server_id.to_string(),
                    display_name: display_name.to_string(),
                    volume_name: vol_name.clone(),
                    subpath: subpath.trim().to_string(),
                    mount_point: mount_pt_str,
                    dav_url: dav_url.to_string(),
                    local_port: port,
                    mounted: true,
                    auto_mount: true,
                    backend: "webdav".into(),
                    status_msg: format!("Mounted as '{vol_name}' in Finder via local bridge (:{port})"),
                });
            }
            Ok(st) => {
                return Err(if err_txt.is_empty() {
                    format!("mount_webdav exited with status {}", st)
                } else {
                    err_txt
                });
            }
            Err(e) => return Err(e),
        }
    }

    #[cfg(target_os = "linux")]
    {
        let dav_scheme = local_url.replace("http://", "dav://");
        let out = std::process::Command::new("gio")
            .arg("mount")
            .arg(&dav_scheme)
            .output()
            .map_err(|e| format!("gio mount failed: {e}"))?;
        if !out.status.success() {
            return Err(String::from_utf8_lossy(&out.stderr).trim().to_string());
        }
        return Ok(MountedDiskState {
            id: format!("{server_id}:{vol_name}"),
            server_id: server_id.to_string(),
            display_name: display_name.to_string(),
            volume_name: vol_name,
            subpath: subpath.trim().to_string(),
            mount_point: dav_scheme,
            dav_url: dav_url.to_string(),
            local_port: port,
            mounted: true,
            auto_mount: true,
            backend: "webdav".into(),
            status_msg: "Mounted via local bridge + gio".into(),
        });
    }

    #[cfg(target_os = "windows")]
    {
        let drive = pick_free_windows_drive();
        // Windows WebClient mounts HTTP loopback WebDAV shares cleanly onto a drive letter!
        run_cmd_timed("net", &["use", &drive, &local_url], None, 15)?;
        return Ok(MountedDiskState {
            id: format!("{server_id}:{vol_name}"),
            server_id: server_id.to_string(),
            display_name: display_name.to_string(),
            volume_name: vol_name.clone(),
            subpath: subpath.trim().to_string(),
            mount_point: drive.clone(),
            dav_url: dav_url.to_string(),
            local_port: port,
            mounted: true,
            auto_mount: true,
            backend: "webdav".into(),
            status_msg: format!("Mounted '{vol_name}' as Windows drive {drive} via local bridge (:{port})"),
        });
    }

    #[cfg(not(any(target_os = "macos", target_os = "linux", target_os = "windows")))]
    Err("Native OS disk mount is supported on macOS, Linux, and Windows".into())
}

#[cfg(target_family = "wasm")]
pub fn mount_server_disk_custom(
    server_id: &str,
    display_name: &str,
    custom_volume_name: &str,
    subpath: &str,
    dav_url: &str,
    token: &str,
) -> Result<MountedDiskState, String> {
    let vol_name = sanitize_volume_name(if custom_volume_name.trim().is_empty() { display_name } else { custom_volume_name });
    let auth_url = authenticated_dav_url(dav_url, token);
    crate::browser_bridge::copy_to_clipboard(&auth_url);
    Ok(MountedDiskState {
        id: format!("{server_id}:{vol_name}"),
        server_id: server_id.to_string(),
        display_name: display_name.to_string(),
        volume_name: vol_name,
        subpath: subpath.trim().to_string(),
        mount_point: "Finder ⌘K (WebDAV URL copied)".into(),
        dav_url: dav_url.to_string(),
        local_port: 0,
        mounted: false,
        auto_mount: false,
        backend: "webdav".into(),
        status_msg: "Copied authenticated WebDAV URL — or use Pock Drive.app for custom-named Finder mounts".into(),
    })
}

pub fn mount_server_disk(server_id: &str, display_name: &str, dav_url: &str, token: &str) -> Result<MountedDiskState, String> {
    mount_server_disk_custom(server_id, display_name, display_name, "", dav_url, token)
}

#[cfg(not(target_family = "wasm"))]
pub fn unmount_server_disk(mount_point: &str) -> Result<(), String> {
    #[cfg(target_os = "macos")]
    {
        use std::process::Stdio;
        let run_timed = |cmd: &str, args: &[&str], secs: u64| -> Result<(), String> {
            let mut c = std::process::Command::new(cmd)
                .args(args)
                .stdin(Stdio::null())
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .spawn()
                .map_err(|e| e.to_string())?;
            let deadline = std::time::Instant::now() + std::time::Duration::from_secs(secs);
            loop {
                match c.try_wait() {
                    Ok(Some(st)) if st.success() => return Ok(()),
                    Ok(Some(st)) => return Err(format!("{cmd} exited ({st})")),
                    Ok(None) if std::time::Instant::now() >= deadline => {
                        let _ = c.kill();
                        let _ = c.wait();
                        return Err(format!("{cmd} timed out after {secs}s"));
                    }
                    Ok(None) => std::thread::sleep(std::time::Duration::from_millis(50)),
                    Err(e) => return Err(e.to_string()),
                }
            }
        };
        if run_timed("/sbin/umount", &[mount_point], 5).is_ok() {
            return Ok(());
        }
        if run_timed("/sbin/umount", &["-f", mount_point], 5).is_ok() {
            return Ok(());
        }
        return run_timed("/usr/sbin/diskutil", &["unmount", "force", mount_point], 8);
    }
    #[cfg(target_os = "linux")]
    {
        if run_cmd_timed("fusermount3", &["-u", mount_point], None, 5).is_ok() {
            return Ok(());
        }
        if run_cmd_timed("fusermount", &["-u", mount_point], None, 5).is_ok() {
            return Ok(());
        }
        if run_cmd_timed("gio", &["mount", "-u", mount_point], None, 5).is_ok() {
            return Ok(());
        }
        let _ = run_cmd_timed("umount", &[mount_point], None, 5);
        return Ok(());
    }
    #[cfg(target_os = "windows")]
    {
        if mount_point.ends_with(':') {
            let _ = run_cmd_timed("net", &["use", mount_point, "/delete", "/y"], None, 8);
        }
        return Ok(());
    }
    #[cfg(not(any(target_os = "macos", target_os = "linux", target_os = "windows")))]
    Ok(())
}

#[cfg(target_family = "wasm")]
pub fn unmount_server_disk(_mount_point: &str) -> Result<(), String> {
    Ok(())
}

#[cfg(not(target_family = "wasm"))]
pub fn open_mount_in_os(mount_point: &str) {
    #[cfg(target_os = "macos")]
    {
        let _ = std::process::Command::new("/usr/bin/open").arg(mount_point).spawn();
    }
    #[cfg(target_os = "linux")]
    {
        let _ = std::process::Command::new("xdg-open").arg(mount_point).spawn();
    }
    #[cfg(target_os = "windows")]
    {
        let _ = std::process::Command::new("explorer.exe").arg(mount_point).spawn();
    }
}

#[cfg(target_family = "wasm")]
pub fn open_mount_in_os(_mount_point: &str) {}

/// Runs blocking OS disk/mount I/O on a dedicated background thread (native) or inline (WASM)
/// so the GPUI UI thread never freezes during `/sbin/mount_webdav`, `/sbin/umount`, or `/sbin/mount`.
#[cfg(not(target_family = "wasm"))]
pub async fn run_bg<T, F>(f: F) -> T
where
    T: Send + 'static,
    F: FnOnce() -> T + Send + 'static,
{
    use std::future::Future;
    use std::pin::Pin;
    use std::sync::{Arc, Mutex};
    use std::task::{Context, Poll, Waker};

    struct State<T> {
        val: Option<T>,
        waker: Option<Waker>,
    }
    struct BgFut<T>(Arc<Mutex<State<T>>>);
    impl<T> Future for BgFut<T> {
        type Output = T;
        fn poll(self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<T> {
            let mut st = self.0.lock().unwrap();
            if let Some(v) = st.val.take() {
                Poll::Ready(v)
            } else {
                st.waker = Some(cx.waker().clone());
                Poll::Pending
            }
        }
    }

    let state = Arc::new(Mutex::new(State { val: None, waker: None }));
    let bg = Arc::clone(&state);
    std::thread::spawn(move || {
        let out = f();
        let mut st = bg.lock().unwrap();
        st.val = Some(out);
        if let Some(w) = st.waker.take() {
            w.wake();
        }
    });
    BgFut(state).await
}

#[cfg(target_family = "wasm")]
pub async fn run_bg<T, F>(f: F) -> T
where
    F: FnOnce() -> T,
{
    f()
}


/// Supported local disk mount engines.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub enum MountBackend {
    #[default]
    Auto,
    NfsV3,
    WebDav,
    FuseSshfs,
    RcloneVfs,
    SftpDirect,
    Smb3,
    FileProvider,
}

impl MountBackend {
    pub const ALL: &'static [MountBackend] = &[
        MountBackend::Auto,
        MountBackend::NfsV3,
        MountBackend::WebDav,
        MountBackend::FuseSshfs,
        MountBackend::RcloneVfs,
        MountBackend::SftpDirect,
        MountBackend::Smb3,
        MountBackend::FileProvider,
    ];

    pub fn id(self) -> &'static str {
        match self {
            Self::Auto => "auto",
            Self::NfsV3 => "nfsv3",
            Self::WebDav => "webdav",
            Self::FuseSshfs => "sshfs",
            Self::RcloneVfs => "rclone",
            Self::SftpDirect => "sftp",
            Self::Smb3 => "smb3",
            Self::FileProvider => "fileprovider",
        }
    }

    pub fn label(self) -> &'static str {
        match self {
            Self::Auto => "Auto (Best)",
            Self::NfsV3 => "NFSv3 + SSD Cache",
            Self::WebDav => "WebDAV Loopback",
            Self::FuseSshfs => "FUSE / SSHFS",
            Self::RcloneVfs => "Rclone VFS Cache",
            Self::SftpDirect => "SFTP Direct",
            Self::Smb3 => "SMB3 / LAN",
            Self::FileProvider => "Apple File Provider",
        }
    }

    pub fn badge(self) -> &'static str {
        match self {
            Self::Auto => "SMART",
            Self::NfsV3 => "FASTEST",
            Self::WebDav => "UNIVERSAL",
            Self::FuseSshfs => "POSIX FUSE",
            Self::RcloneVfs => "FULL CACHE",
            Self::SftpDirect => "PRO CLIENTS",
            Self::Smb3 => "LAN / WIN",
            Self::FileProvider => "ICLOUD UX",
        }
    }

    pub fn best_for(self) -> &'static str {
        match self {
            Self::Auto => "Automatically selects the fastest ready engine on your machine",
            Self::NfsV3 => "Zero-install kernel cache + 256 KB local SSD chunk cache (best for 5k+ folders & video)",
            Self::WebDav => "Built-in HTTP bridge with Finder noise filter & streaming (works everywhere)",
            Self::FuseSshfs => "Full POSIX via macFUSE/FUSE-T + built-in Pock SFTP server (:2222)",
            Self::RcloneVfs => "Full-disk write-back cache via rclone nfsmount / VFS (best for offline edits)",
            Self::SftpDirect => "Copy SFTP credentials for Transmit, ForkLift, Cyberduck, Mountain Duck, or CLI",
            Self::Smb3 => "Native macOS/Windows SMB3 share for ultra-fast LAN transfers",
            Self::FileProvider => "Native iCloud-Drive-style Finder sidebar (requires Apple Developer signing)",
        }
    }

    pub fn from_str_id(s: &str) -> Self {
        match s {
            "nfsv3" => Self::NfsV3,
            "webdav" => Self::WebDav,
            "sshfs" => Self::FuseSshfs,
            "rclone" => Self::RcloneVfs,
            "sftp" => Self::SftpDirect,
            "smb3" => Self::Smb3,
            "fileprovider" => Self::FileProvider,
            _ => Self::Auto,
        }
    }

    pub fn is_ready(self, env: &MountEnvironment) -> bool {
        match self {
            Self::Auto => env.has_nfs || env.has_webdav,
            Self::NfsV3 => env.has_nfs,
            Self::WebDav => env.has_webdav,
            Self::FuseSshfs => env.has_sshfs && (env.has_macfuse || env.has_fuse_t || cfg!(target_os = "linux")),
            Self::RcloneVfs => env.has_rclone,
            Self::SftpDirect => true,
            Self::Smb3 => env.has_smbfs,
            Self::FileProvider => env.has_apple_dev_sig,
        }
    }

    pub fn setup_hint(self, env: &MountEnvironment) -> Option<&'static str> {
        if self.is_ready(env) {
            return None;
        }
        match self {
            Self::FuseSshfs => {
                #[cfg(target_os = "macos")]
                { Some("brew install macos-fuse-t/homebrew-cask/fuse-t && brew install gromgit/fuse/sshfs-mac") }
                #[cfg(target_os = "linux")]
                { Some("sudo apt install sshfs fuse3") }
                #[cfg(target_os = "windows")]
                { Some("winget install WinFsp.WinFsp SSHFS-Win.SSHFS-Win") }
                #[cfg(not(any(target_os = "macos", target_os = "linux", target_os = "windows")))]
                { None }
            }
            Self::RcloneVfs => {
                #[cfg(target_os = "macos")]
                { Some("brew install rclone") }
                #[cfg(target_os = "linux")]
                { Some("sudo apt install rclone") }
                #[cfg(target_os = "windows")]
                { Some("winget install Rclone.Rclone WinFsp.WinFsp") }
                #[cfg(not(any(target_os = "macos", target_os = "linux", target_os = "windows")))]
                { None }
            }
            Self::FileProvider => {
                #[cfg(target_os = "macos")]
                { Some("./scripts/build-macos-fileprovider.sh <YOUR_APPLE_TEAM_ID>") }
                #[cfg(not(target_os = "macos"))]
                { Some("macOS-only (use Rclone VFS or WebDAV Loopback on Linux/Windows)") }
            }
            _ => None,
        }
    }

    pub fn resolve_effective(self, env: &MountEnvironment) -> MountBackend {
        if self != Self::Auto {
            return self;
        }
        #[cfg(target_os = "macos")]
        {
            if env.has_nfs {
                return Self::NfsV3;
            }
        }
        #[cfg(target_os = "linux")]
        {
            // On Linux, FUSE/SSHFS and Rclone VFS mount cleanly without sudo (unlike mount.nfs)
            if env.has_rclone {
                return Self::RcloneVfs;
            }
            if env.has_sshfs {
                return Self::FuseSshfs;
            }
            return Self::WebDav;
        }
        #[cfg(target_os = "windows")]
        {
            if env.has_rclone && env.has_macfuse {
                return Self::RcloneVfs;
            }
            return Self::WebDav;
        }
        #[allow(unreachable_code)]
        if env.has_rclone { Self::RcloneVfs } else { Self::WebDav }
    }
}

#[derive(Clone, Debug, Default)]
pub struct MountEnvironment {
    pub has_nfs: bool,
    pub has_webdav: bool,
    pub has_smbfs: bool,
    pub has_fuse_t: bool,
    pub has_macfuse: bool,
    pub has_sshfs: bool,
    pub has_rclone: bool,
    pub has_apple_dev_sig: bool,
    pub rclone_path: String,
    pub sshfs_path: String,
}

#[cfg(not(target_family = "wasm"))]
pub fn detect_mount_environment() -> MountEnvironment {
    use std::path::Path;
    let find_bin = |cands: &[&str], name: &str| -> String {
        for c in cands {
            if Path::new(c).exists() {
                return (*c).to_string();
            }
        }
        if let Ok(path_env) = std::env::var("PATH") {
            let sep = if cfg!(target_os = "windows") { ';' } else { ':' };
            for dir in path_env.split(sep) {
                let p = Path::new(dir).join(name);
                if p.exists() {
                    return p.to_string_lossy().to_string();
                }
            }
        }
        String::new()
    };
    #[cfg(target_os = "windows")]
    let sshfs_path = find_bin(&["C:\\Program Files\\SSHFS-Win\\bin\\sshfs.exe"], "sshfs.exe");
    #[cfg(not(target_os = "windows"))]
    let sshfs_path = find_bin(&["/opt/homebrew/bin/sshfs", "/usr/local/bin/sshfs", "/usr/bin/sshfs"], "sshfs");

    #[cfg(target_os = "windows")]
    let rclone_path = find_bin(&["C:\\ProgramData\\chocolatey\\bin\\rclone.exe"], "rclone.exe");
    #[cfg(not(target_os = "windows"))]
    let rclone_path = find_bin(&["/opt/homebrew/bin/rclone", "/usr/local/bin/rclone", "/usr/bin/rclone"], "rclone");

    let has_fuse_t = Path::new("/Library/Application Support/fuse-t").exists()
        || Path::new("/opt/homebrew/lib/libfuse-t.dylib").exists();
    let has_macfuse = Path::new("/Library/Filesystems/macfuse.fs").exists()
        || Path::new("C:\\Program Files (x86)\\WinFsp").exists()
        || Path::new("C:\\Program Files\\WinFsp").exists();
    let has_nfs = cfg!(target_os = "macos") && Path::new("/sbin/mount_nfs").exists();
    let has_webdav = cfg!(target_os = "windows")
        || Path::new("/sbin/mount_webdav").exists()
        || Path::new("/usr/bin/gio").exists();
    let has_smbfs = cfg!(target_os = "windows") || Path::new("/sbin/mount_smbfs").exists();
    MountEnvironment {
        has_nfs,
        has_webdav,
        has_smbfs,
        has_fuse_t,
        has_macfuse,
        has_sshfs: !sshfs_path.is_empty(),
        has_rclone: !rclone_path.is_empty(),
        has_apple_dev_sig: false,
        rclone_path,
        sshfs_path,
    }
}

#[cfg(target_family = "wasm")]
pub fn detect_mount_environment() -> MountEnvironment {
    MountEnvironment::default()
}

#[cfg(not(target_family = "wasm"))]
fn run_cmd_timed(cmd: &str, args: &[&str], stdin_bytes: Option<&[u8]>, timeout_secs: u64) -> Result<(), String> {
    use std::io::Write;
    use std::process::Stdio;
    let err_log = std::env::temp_dir().join(format!(
        "pock-cmd-{}-{}.err",
        std::process::id(),
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0)
    ));
    let err_file = std::fs::File::create(&err_log).ok();
    let stderr_cfg = err_file.map(Stdio::from).unwrap_or_else(Stdio::null);
    let mut command = std::process::Command::new(cmd);
    command
        .args(args)
        .stdout(Stdio::null())
        .stderr(stderr_cfg);
    if stdin_bytes.is_some() {
        command.stdin(Stdio::piped());
    } else {
        command.stdin(Stdio::null());
    }
    let mut child = command.spawn().map_err(|e| format!("{cmd} launch failed: {e}"))?;
    if let Some(bytes) = stdin_bytes {
        if let Some(mut si) = child.stdin.take() {
            let _ = si.write_all(bytes);
        }
    }
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(timeout_secs);
    let status = loop {
        match child.try_wait() {
            Ok(Some(st)) => break Ok(st),
            Ok(None) => {
                if std::time::Instant::now() >= deadline {
                    let _ = child.kill();
                    let _ = child.wait();
                    break Err(format!("{cmd} timed out after {timeout_secs}s"));
                }
                std::thread::sleep(std::time::Duration::from_millis(60));
            }
            Err(e) => break Err(format!("wait failed: {e}")),
        }
    };
    let err_txt = std::fs::read_to_string(&err_log).unwrap_or_default().trim().to_string();
    let _ = std::fs::remove_file(&err_log);
    match status {
        Ok(st) if st.success() => Ok(()),
        Ok(st) => Err(if err_txt.is_empty() { format!("{cmd} exited ({st})") } else { err_txt }),
        Err(e) => Err(e),
    }
}

fn extract_host(url: &str) -> String {
    let no_scheme = url
        .strip_prefix("https://")
        .or_else(|| url.strip_prefix("http://"))
        .unwrap_or(url);
    let host_port = no_scheme.split('/').next().unwrap_or("localhost");
    host_port.split(':').next().unwrap_or("localhost").to_string()
}

/// Mounts a Pock Drive volume using the requested (or auto-selected optimal) backend!
#[cfg(not(target_family = "wasm"))]
pub fn mount_with_backend(
    backend: MountBackend,
    server_id: &str,
    display_name: &str,
    custom_volume_name: &str,
    subpath: &str,
    dav_url: &str,
    token: &str,
    sftp_port: u16,
) -> Result<MountedDiskState, String> {
    let env = detect_mount_environment();
    let effective = backend.resolve_effective(&env);
    let vol_name = sanitize_volume_name(if custom_volume_name.trim().is_empty() {
        display_name
    } else {
        custom_volume_name
    });
    let mount_pt = mounts_root_dir().join(&vol_name);
    let mount_pt_str = mount_pt.to_string_lossy().to_string();

    match effective {
        MountBackend::NfsV3 | MountBackend::Auto => {
            if detect_live_os_mounts().iter().any(|m| m.mount_point == mount_pt_str) {
                let _ = unmount_server_disk(&mount_pt_str);
            }
            std::fs::create_dir_all(&mount_pt).map_err(|e| format!("mkdir failed: {e}"))?;
            let basic = format!("Basic {}", b64_encode_std(format!("pock:{token}").as_bytes()));
            let (port, export_path) = crate::nfs_mount::register_export(&vol_name, dav_url, subpath, basic)?;
            let opts = format!(
                "nolocks,vers=3,tcp,soft,intr,rsize=131072,wsize=131072,acregmin=5,acdirmin=5,retrycnt=1,port={port},mountport={port}"
            );
            let spec = format!("127.0.0.1:{export_path}");
            #[cfg(target_os = "macos")]
            {
                run_cmd_timed("/sbin/mount_nfs", &["-o", &opts, &spec, &mount_pt_str], None, 15)?;
            }
            #[cfg(target_os = "linux")]
            {
                run_cmd_timed("/sbin/mount.nfs", &["-o", &opts, &spec, &mount_pt_str], None, 15)?;
            }
            #[cfg(target_os = "windows")]
            {
                return Err("NFSv3 user-mount is macOS/Linux only — select 'Auto (Best)' or 'WebDAV Loopback' or 'Rclone VFS' on Windows!".into());
            }
            Ok(MountedDiskState {
                id: format!("{server_id}:{vol_name}"),
                server_id: server_id.to_string(),
                display_name: display_name.to_string(),
                volume_name: vol_name.clone(),
                subpath: subpath.trim().to_string(),
                mount_point: mount_pt_str,
                dav_url: dav_url.to_string(),
                local_port: port,
                mounted: true,
                auto_mount: true,
                backend: "nfsv3".into(),
                status_msg: format!("Mounted '{vol_name}' via NFSv3 + Local SSD Cache (127.0.0.1:{port})"),
            })
        }
        MountBackend::WebDav => {
            let mut st = mount_server_disk_custom(server_id, display_name, &vol_name, subpath, dav_url, token)?;
            st.backend = "webdav".into();
            Ok(st)
        }
        MountBackend::FuseSshfs => {
            if env.sshfs_path.is_empty() {
                return Err("sshfs not found. Install via: brew install macos-fuse-t/homebrew-cask/fuse-t && brew install gromgit/fuse/sshfs-mac".into());
            }
            if detect_live_os_mounts().iter().any(|m| m.mount_point == mount_pt_str) {
                let _ = unmount_server_disk(&mount_pt_str);
            }
            std::fs::create_dir_all(&mount_pt).map_err(|e| format!("mkdir failed: {e}"))?;
            let host = extract_host(dav_url);
            let port = if sftp_port > 0 { sftp_port } else { 2222 };
            let remote_sub = format!("/{}", subpath.trim().trim_matches('/'));
            let target = format!("pock@{host}:{remote_sub}");
            let port_s = port.to_string();
            let vol_opt = format!("volname={vol_name}");
            let pw_in = format!("{token}\n");
            run_cmd_timed(
                &env.sshfs_path,
                &[
                    &target,
                    &mount_pt_str,
                    "-p",
                    &port_s,
                    "-o",
                    "password_stdin,StrictHostKeyChecking=no,UserKnownHostsFile=/dev/null,auto_cache,cache_timeout=15,reconnect",
                    "-o",
                    &vol_opt,
                ],
                Some(pw_in.as_bytes()),
                15,
            )?;
            Ok(MountedDiskState {
                id: format!("{server_id}:{vol_name}"),
                server_id: server_id.to_string(),
                display_name: display_name.to_string(),
                volume_name: vol_name.clone(),
                subpath: subpath.trim().to_string(),
                mount_point: mount_pt_str,
                dav_url: dav_url.to_string(),
                local_port: port,
                mounted: true,
                auto_mount: true,
                backend: "sshfs".into(),
                status_msg: format!("Mounted '{vol_name}' via FUSE / SSHFS ({host}:{port})"),
            })
        }
        MountBackend::RcloneVfs => {
            if env.rclone_path.is_empty() {
                return Err("rclone not installed. Install with: brew install rclone".into());
            }
            if detect_live_os_mounts().iter().any(|m| m.mount_point == mount_pt_str) {
                let _ = unmount_server_disk(&mount_pt_str);
            }
            std::fs::create_dir_all(&mount_pt).map_err(|e| format!("mkdir failed: {e}"))?;
            // Use local loopback bridge URL so rclone doesn't need obscured passwords!
            let encoded_vol = encode_path_segment(&vol_name);
            let port = loopback_dav::register_route(&encoded_vol, dav_url, subpath, token)?;
            let local_url = format!("http://127.0.0.1:{port}/{encoded_vol}/");
            let cache_dir = crate::nfs_mount::nfs_cache_stats();
            let _ = cache_dir;
            let subcmd = if env.has_macfuse || env.has_fuse_t || cfg!(target_os = "linux") {
                "mount"
            } else {
                "nfsmount"
            };
            #[cfg(target_os = "windows")]
            let rc_target = pick_free_windows_drive();
            #[cfg(not(target_os = "windows"))]
            let rc_target = mount_pt_str.clone();
            let _ = std::process::Command::new(&env.rclone_path)
                .args([
                    subcmd,
                    ":webdav:",
                    &rc_target,
                    "--webdav-url",
                    &local_url,
                    "--webdav-vendor",
                    "other",
                    "--vfs-cache-mode",
                    "full",
                    "--vfs-cache-max-size",
                    "10G",
                    "--dir-cache-time",
                    "5m",
                    "--volname",
                    &vol_name,
                    "--daemon",
                ])
                .stdin(std::process::Stdio::null())
                .stdout(std::process::Stdio::null())
                .stderr(std::process::Stdio::null())
                .spawn()
                .map_err(|e| format!("rclone launch failed: {e}"))?;
            std::thread::sleep(std::time::Duration::from_millis(900));
            Ok(MountedDiskState {
                id: format!("{server_id}:{vol_name}"),
                server_id: server_id.to_string(),
                display_name: display_name.to_string(),
                volume_name: vol_name.clone(),
                subpath: subpath.trim().to_string(),
                mount_point: mount_pt_str,
                dav_url: dav_url.to_string(),
                local_port: port,
                mounted: true,
                auto_mount: true,
                backend: "rclone".into(),
                status_msg: format!("Mounted '{vol_name}' via Rclone VFS Full Cache ({subcmd})"),
            })
        }
        MountBackend::SftpDirect => {
            let host = extract_host(dav_url);
            let port = if sftp_port > 0 { sftp_port } else { 2222 };
            let sub = subpath.trim().trim_matches('/');
            let sftp_url = if sub.is_empty() {
                format!("sftp://pock:{token}@{host}:{port}/")
            } else {
                format!("sftp://pock:{token}@{host}:{port}/{sub}")
            };
            crate::browser_bridge::copy_to_clipboard(&sftp_url);
            Ok(MountedDiskState {
                id: format!("{server_id}:{vol_name}:sftp"),
                server_id: server_id.to_string(),
                display_name: display_name.to_string(),
                volume_name: vol_name,
                subpath: subpath.trim().to_string(),
                mount_point: format!("sftp://pock@{host}:{port}/ (copied)"),
                dav_url: dav_url.to_string(),
                local_port: port,
                mounted: false,
                auto_mount: false,
                backend: "sftp".into(),
                status_msg: format!("Copied SFTP URL ({host}:{port}) — paste in Transmit, Cyberduck, ForkLift, or Mountain Duck"),
            })
        }
        MountBackend::Smb3 => {
            let host = extract_host(dav_url);
            let smb_url = format!("smb://{host}/{}", encode_path_segment(&vol_name));
            crate::browser_bridge::copy_to_clipboard(&smb_url);
            #[cfg(target_os = "macos")]
            {
                let _ = std::process::Command::new("/usr/bin/open").arg(&smb_url).spawn();
            }
            #[cfg(target_os = "windows")]
            {
                let unc = format!("\\\\{host}\\{vol_name}");
                let _ = std::process::Command::new("explorer.exe").arg(&unc).spawn();
            }
            Ok(MountedDiskState {
                id: format!("{server_id}:{vol_name}:smb"),
                server_id: server_id.to_string(),
                display_name: display_name.to_string(),
                volume_name: vol_name,
                subpath: subpath.trim().to_string(),
                mount_point: smb_url.clone(),
                dav_url: dav_url.to_string(),
                local_port: 445,
                mounted: false,
                auto_mount: false,
                backend: "smb3".into(),
                status_msg: format!("Opened Finder SMB3 connect dialog ({smb_url})"),
            })
        }
        MountBackend::FileProvider => {
            let cmd = "./scripts/build-macos-fileprovider.sh <YOUR_APPLE_TEAM_ID>";
            crate::browser_bridge::copy_to_clipboard(cmd);
            Err("Apple File Provider requires signing with an Apple Developer Team ID. Copied build command — or pick 'NFSv3 + SSD Cache' above for instant zero-signing performance!".into())
        }
    }
}

#[cfg(target_family = "wasm")]
pub fn mount_with_backend(
    backend: MountBackend,
    server_id: &str,
    display_name: &str,
    custom_volume_name: &str,
    subpath: &str,
    dav_url: &str,
    token: &str,
    sftp_port: u16,
) -> Result<MountedDiskState, String> {
    let mut st = mount_server_disk_custom(server_id, display_name, custom_volume_name, subpath, dav_url, token)?;
    st.backend = backend.id().into();
    if backend == MountBackend::SftpDirect {
        let host = extract_host(dav_url);
        let port = if sftp_port > 0 { sftp_port } else { 2222 };
        let url = format!("sftp://pock:{token}@{host}:{port}/");
        crate::browser_bridge::copy_to_clipboard(&url);
        st.status_msg = format!("Copied SFTP URL ({host}:{port}) to clipboard");
    }
    Ok(st)
}

fn b64_encode_std(input: &[u8]) -> String {
    const T: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut out = String::with_capacity((input.len() * 4).div_ceil(3));
    let mut i = 0;
    while i + 3 <= input.len() {
        let n = ((input[i] as u32) << 16) | ((input[i + 1] as u32) << 8) | (input[i + 2] as u32);
        out.push(T[((n >> 18) & 63) as usize] as char);
        out.push(T[((n >> 12) & 63) as usize] as char);
        out.push(T[((n >> 6) & 63) as usize] as char);
        out.push(T[(n & 63) as usize] as char);
        i += 3;
    }
    match input.len() - i {
        1 => {
            let n = (input[i] as u32) << 16;
            out.push(T[((n >> 18) & 63) as usize] as char);
            out.push(T[((n >> 12) & 63) as usize] as char);
            out.push('=');
            out.push('=');
        }
        2 => {
            let n = ((input[i] as u32) << 16) | ((input[i + 1] as u32) << 8);
            out.push(T[((n >> 18) & 63) as usize] as char);
            out.push(T[((n >> 12) & 63) as usize] as char);
            out.push(T[((n >> 6) & 63) as usize] as char);
            out.push('=');
        }
        _ => {}
    }
    out
}
