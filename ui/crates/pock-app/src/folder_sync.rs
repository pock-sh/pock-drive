//! 2-Way Offline Folder Sync Engine (Dropbox / Syncthing style) for native desktop.
//! Pairs local directories with remote Pock Drive folders for offline availability & automatic delta sync.

#[derive(Clone, Copy, Debug, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub enum SyncDirection {
    TwoWay,
    UploadOnly,
    DownloadOnly,
}

impl SyncDirection {
    pub fn label(self) -> &'static str {
        match self {
            Self::TwoWay => "2-Way Sync",
            Self::UploadOnly => "Upload Only",
            Self::DownloadOnly => "Download Only",
        }
    }
    pub fn next(self) -> Self {
        match self {
            Self::TwoWay => Self::UploadOnly,
            Self::UploadOnly => Self::DownloadOnly,
            Self::DownloadOnly => Self::TwoWay,
        }
    }
}

#[derive(Clone, Debug, serde::Serialize, serde::Deserialize)]
pub struct SyncPair {
    pub id: String,
    pub local_path: String,
    pub remote_folder_id: String,
    pub remote_folder_name: String,
    pub direction: SyncDirection,
    pub enabled: bool,
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub synced_files: usize,
    #[serde(default)]
    pub last_sync_unix: u64,
    #[serde(default)]
    pub last_error: Option<String>,
}

#[derive(Clone, Debug, Default)]
pub struct SyncSnapshot {
    pub running: bool,
    pub pairs: Vec<SyncPair>,
    pub menubar_running: bool,
}

#[cfg(not(target_arch = "wasm32"))]
mod imp {
    use super::*;
    use std::collections::HashMap;
    use std::path::{Path, PathBuf};
    use std::sync::atomic::{AtomicBool, Ordering};
    use std::sync::{Arc, Mutex, OnceLock};
    use std::time::{Duration, SystemTime, UNIX_EPOCH};

    #[derive(Clone, Debug, Default)]
    struct SyncAuth {
        base_url: String,
        token: String,
        cookie: String,
    }

    struct SyncCore {
        auth: SyncAuth,
        pairs: Vec<SyncPair>,
        // pair_id -> (rel_name -> (size, mtime_secs, remote_id))
        known: HashMap<String, HashMap<String, (u64, u64, String)>>,
        busy: bool,
    }

    static CORE: OnceLock<Arc<Mutex<SyncCore>>> = OnceLock::new();
    static STARTED: AtomicBool = AtomicBool::new(false);

    fn config_dir() -> PathBuf {
        if let Ok(xdg) = std::env::var("XDG_CONFIG_HOME") {
            if !xdg.trim().is_empty() {
                return PathBuf::from(xdg).join("pock-drive");
            }
        }
        #[cfg(target_os = "windows")]
        if let Ok(ap) = std::env::var("APPDATA") {
            return PathBuf::from(ap).join("pock-drive");
        }
        let home = std::env::var("HOME").unwrap_or_else(|_| ".".into());
        PathBuf::from(home).join(".config").join("pock-drive")
    }

    fn pairs_file() -> PathBuf {
        config_dir().join("sync_pairs.json")
    }

    fn load_pairs_disk() -> Vec<SyncPair> {
        std::fs::read_to_string(pairs_file())
            .ok()
            .and_then(|s| serde_json::from_str::<Vec<SyncPair>>(&s).ok())
            .unwrap_or_default()
    }

    fn write_private_file(path: &Path, content: &[u8]) {
        if let Some(parent) = path.parent() {
            let _ = std::fs::create_dir_all(parent);
        }
        #[cfg(unix)]
        {
            use std::io::Write;
            use std::os::unix::fs::OpenOptionsExt;
            if let Ok(mut f) = std::fs::OpenOptions::new()
                .create(true)
                .write(true)
                .truncate(true)
                .mode(0o600)
                .open(path)
            {
                let _ = f.write_all(content);
                return;
            }
        }
        let _ = std::fs::write(path, content);
    }

    fn is_safe_sync_filename(name: &str) -> bool {
        !name.is_empty()
            && name != "."
            && name != ".."
            && !name.starts_with('.')
            && !name.contains('/')
            && !name.contains('\\')
            && !name.contains('\0')
            && !name.chars().any(|c| c.is_control())
            && name.len() <= 240
    }

    fn save_pairs_disk(pairs: &[SyncPair]) {
        if let Ok(j) = serde_json::to_string_pretty(pairs) {
            write_private_file(&pairs_file(), j.as_bytes());
        }
    }

    fn now_unix() -> u64 {
        SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_secs()).unwrap_or(0)
    }

    fn file_mtime_secs(meta: &std::fs::Metadata) -> u64 {
        meta.modified()
            .ok()
            .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
            .map(|d| d.as_secs())
            .unwrap_or(0)
    }

    fn ensure_core() -> Arc<Mutex<SyncCore>> {
        CORE.get_or_init(|| {
            let pairs = load_pairs_disk();
            Arc::new(Mutex::new(SyncCore {
                auth: SyncAuth::default(),
                pairs,
                known: HashMap::new(),
                busy: false,
            }))
        })
        .clone()
    }

    pub fn update_sync_auth(base_url: String, token: String, cookie: String) {
        let core = ensure_core();
        {
            let mut st = core.lock().unwrap();
            st.auth = SyncAuth { base_url, token, cookie };
        }
        start_sync_loop();
    }

    pub fn start_sync_loop() {
        if STARTED.swap(true, Ordering::SeqCst) {
            return;
        }
        let core = ensure_core();
        std::thread::spawn(move || loop {
            std::thread::sleep(Duration::from_secs(12));
            run_all_pairs(&core, None);
        });
    }

    pub fn snapshot() -> SyncSnapshot {
        let core = ensure_core();
        let st = core.lock().unwrap();
        SyncSnapshot {
            running: st.busy,
            pairs: st.pairs.clone(),
            menubar_running: is_menubar_running(),
        }
    }

    pub fn pick_local_folder() -> Option<String> {
        #[cfg(target_os = "macos")]
        {
            let out = std::process::Command::new("osascript")
                .args(["-e", "POSIX path of (choose folder with prompt \"Choose a local folder for 2-Way Offline Sync\")"])
                .output()
                .ok()?;
            if out.status.success() {
                let s = String::from_utf8_lossy(&out.stdout).trim().trim_end_matches('/').to_string();
                if !s.is_empty() {
                    return Some(s);
                }
            }
            None
        }
        #[cfg(target_os = "linux")]
        {
            if let Ok(out) = std::process::Command::new("zenity")
                .args(["--file-selection", "--directory", "--title=Choose Sync Folder"])
                .output()
            {
                if out.status.success() {
                    let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
                    if !s.is_empty() {
                        return Some(s);
                    }
                }
            }
            None
        }
        #[cfg(target_os = "windows")]
        {
            let ps = "Add-Type -AssemblyName System.Windows.Forms; $f = New-Object System.Windows.Forms.FolderBrowserDialog; if ($f.ShowDialog() -eq 'OK') { $f.SelectedPath }";
            let out = std::process::Command::new("powershell")
                .args(["-NoProfile", "-Command", ps])
                .output()
                .ok()?;
            let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
            (!s.is_empty()).then_some(s)
        }
        #[cfg(not(any(target_os = "macos", target_os = "linux", target_os = "windows")))]
        None
    }

    pub fn add_pair_via_picker(remote_folder_id: String, remote_folder_name: String) {
        let core = ensure_core();
        std::thread::spawn(move || {
            let Some(local_path) = pick_local_folder() else {
                return;
            };
            let id = format!("sync-{}", now_unix());
            let pair = SyncPair {
                id: id.clone(),
                local_path,
                remote_folder_id,
                remote_folder_name,
                direction: SyncDirection::TwoWay,
                enabled: true,
                status: "Starting initial sync…".into(),
                synced_files: 0,
                last_sync_unix: 0,
                last_error: None,
            };
            {
                let mut st = core.lock().unwrap();
                st.pairs.push(pair);
                save_pairs_disk(&st.pairs);
            }
            run_all_pairs(&core, Some(id));
        });
    }

    pub fn toggle_pair(id: &str) {
        let core = ensure_core();
        let mut st = core.lock().unwrap();
        if let Some(p) = st.pairs.iter_mut().find(|x| x.id == id) {
            p.enabled = !p.enabled;
            p.status = if p.enabled { "Resumed".into() } else { "Paused".into() };
            save_pairs_disk(&st.pairs);
        }
    }

    pub fn cycle_direction(id: &str) {
        let core = ensure_core();
        let mut st = core.lock().unwrap();
        if let Some(p) = st.pairs.iter_mut().find(|x| x.id == id) {
            p.direction = p.direction.next();
            save_pairs_disk(&st.pairs);
        }
    }

    pub fn remove_pair(id: &str) {
        let core = ensure_core();
        let mut st = core.lock().unwrap();
        st.pairs.retain(|x| x.id != id);
        st.known.remove(id);
        save_pairs_disk(&st.pairs);
    }

    pub fn trigger_sync_now(only_id: Option<String>) {
        let core = ensure_core();
        std::thread::spawn(move || {
            run_all_pairs(&core, only_id);
        });
    }

    fn apply_auth(req: ureq::Request, auth: &SyncAuth) -> ureq::Request {
        let req = req.set("X-Drive-Request", "1");
        if !auth.token.is_empty() {
            req.set("Authorization", &format!("Bearer {}", auth.token))
        } else if !auth.cookie.is_empty() {
            req.set("Cookie", &auth.cookie)
        } else {
            req
        }
    }

    #[derive(serde::Deserialize)]
    struct RemoteChildren {
        #[serde(default)]
        items: Vec<RemoteNode>,
    }

    #[derive(serde::Deserialize)]
    struct RemoteNode {
        id: String,
        kind: String,
        name: String,
        #[serde(default)]
        size: i64,
    }

    #[derive(serde::Deserialize)]
    struct UploadTicket {
        upload_id: String,
        method: String,
        #[serde(default)]
        url: String,
        #[serde(default)]
        part_size: usize,
        #[serde(default)]
        parts: Vec<UploadPart>,
    }

    #[derive(serde::Deserialize)]
    struct UploadPart {
        number: usize,
        url: String,
    }

    fn sync_one_pair(pair: &SyncPair, auth: &SyncAuth, known: &mut HashMap<String, (u64, u64, String)>) -> Result<(usize, String), String> {
        let base = auth.base_url.trim_end_matches('/');
        if base.is_empty() {
            return Err("Sign in to sync".into());
        }
        let local_root = Path::new(&pair.local_path);
        std::fs::create_dir_all(local_root).map_err(|e| format!("Local dir error: {e}"))?;

        // Fetch remote children (top-level files in paired remote folder)
        let list_url = format!("{base}/api/v1/nodes/{}/children?limit=500", pair.remote_folder_id);
        let resp = apply_auth(pock_api::native_agent().get(&list_url), auth)
            .call()
            .map_err(|e| format!("Remote list failed: {e}"))?;
        let remote: RemoteChildren = resp.into_json().map_err(|e| format!("JSON error: {e}"))?;

        let mut remote_files: HashMap<String, RemoteNode> = HashMap::new();
        for n in remote.items {
            if n.kind == "file" && is_safe_sync_filename(&n.name) {
                remote_files.insert(n.name.clone(), n);
            }
        }

        // Scan local files
        let mut local_files: HashMap<String, (PathBuf, u64, u64)> = HashMap::new();
        if let Ok(rd) = std::fs::read_dir(local_root) {
            for ent in rd.flatten() {
                let p = ent.path();
                if !p.is_file() {
                    continue;
                }
                let Some(name) = p.file_name().and_then(|s| s.to_str()).map(|s| s.to_string()) else {
                    continue;
                };
                if name.starts_with('.') || name.ends_with(".pocktmp") {
                    continue;
                }
                if let Ok(m) = ent.metadata() {
                    local_files.insert(name, (p, m.len(), file_mtime_secs(&m)));
                }
            }
        }

        let mut uploaded = 0usize;
        let mut downloaded = 0usize;

        // 1. Download remote files missing locally (TwoWay / DownloadOnly)
        if matches!(pair.direction, SyncDirection::TwoWay | SyncDirection::DownloadOnly) {
            for (name, rnode) in &remote_files {
                let need_dl = match local_files.get(name) {
                    None => true,
                    Some((_, lsz, _)) => *lsz as i64 != rnode.size && known.get(name).map(|k| k.0 == *lsz).unwrap_or(false),
                };
                if !need_dl {
                    continue;
                }
                let dl_url = format!("{base}/api/v1/nodes/{}/download", rnode.id);
                if let Ok(resp) = apply_auth(pock_api::native_agent().get(&dl_url), auth).call() {
                    let dst = local_root.join(name);
                    let tmp = local_root.join(format!(".{name}.pocktmp"));
                    if let Ok(mut f) = std::fs::File::create(&tmp) {
                        let mut reader = resp.into_reader();
                        if std::io::copy(&mut reader, &mut f).is_ok() {
                            let _ = std::fs::rename(&tmp, &dst);
                            if let Ok(m) = std::fs::metadata(&dst) {
                                known.insert(name.clone(), (m.len(), file_mtime_secs(&m), rnode.id.clone()));
                            }
                            downloaded += 1;
                        } else {
                            let _ = std::fs::remove_file(&tmp);
                        }
                    }
                }
            }
        }

        // 2. Upload local files missing remotely or modified locally (TwoWay / UploadOnly)
        if matches!(pair.direction, SyncDirection::TwoWay | SyncDirection::UploadOnly) {
            for (name, (path, lsz, lmtime)) in &local_files {
                let need_up = match remote_files.get(name) {
                    None => true,
                    Some(rn) => {
                        let prev = known.get(name);
                        let local_changed = prev.map(|(psz, pmt, _)| *psz != *lsz || *pmt != *lmtime).unwrap_or(false);
                        local_changed && rn.size != *lsz as i64
                    }
                };
                if !need_up {
                    if let Some(rn) = remote_files.get(name) {
                        known.entry(name.clone()).or_insert((*lsz, *lmtime, rn.id.clone()));
                    }
                    continue;
                }
                let bytes = match std::fs::read(path) {
                    Ok(b) => b,
                    Err(_) => continue,
                };
                let body = serde_json::json!({
                    "parent_id": pair.remote_folder_id,
                    "name": name,
                    "size": bytes.len(),
                    "mime": "application/octet-stream",
                    "conflict": "replace",
                });
                let ticket_url = format!("{base}/api/v1/uploads");
                let Ok(t_resp) = apply_auth(pock_api::native_agent().post(&ticket_url), auth).send_json(body) else {
                    continue;
                };
                let Ok(ticket) = t_resp.into_json::<UploadTicket>() else {
                    continue;
                };
                let abs_url = |u: &str| {
                    if u.starts_with("http://") || u.starts_with("https://") {
                        u.to_string()
                    } else {
                        format!("{base}{u}")
                    }
                };
                let put_ok = if ticket.method == "single" {
                    apply_auth(pock_api::native_agent().put(&abs_url(&ticket.url)), auth).send_bytes(&bytes).is_ok()
                } else {
                    let ps = ticket.part_size.max(1024 * 1024);
                    let mut all_ok = true;
                    for pt in &ticket.parts {
                        let start = (pt.number.saturating_sub(1)) * ps;
                        let end = (start + ps).min(bytes.len());
                        if start < bytes.len() {
                            if apply_auth(pock_api::native_agent().put(&abs_url(&pt.url)), auth).send_bytes(&bytes[start..end]).is_err() {
                                all_ok = false;
                                break;
                            }
                        }
                    }
                    all_ok
                };
                if put_ok {
                    let comp_url = format!("{base}/api/v1/uploads/{}/complete", ticket.upload_id);
                    if apply_auth(pock_api::native_agent().post(&comp_url), auth).send_json(serde_json::json!({})).is_ok() {
                        known.insert(name.clone(), (*lsz, *lmtime, String::new()));
                        uploaded += 1;
                    }
                }
            }
        }

        let total = local_files.len().max(remote_files.len());
        let summary = if uploaded == 0 && downloaded == 0 {
            format!("Up to date · {total} files")
        } else {
            format!("Synced (↑{uploaded} ↓{downloaded}) · {total} files")
        };
        Ok((total, summary))
    }

    fn run_all_pairs(core: &Arc<Mutex<SyncCore>>, only_id: Option<String>) {
        let (auth, targets) = {
            let mut st = core.lock().unwrap();
            if st.busy {
                return;
            }
            let list: Vec<SyncPair> = st
                .pairs
                .iter()
                .filter(|p| p.enabled && only_id.as_ref().map(|id| id == &p.id).unwrap_or(true))
                .cloned()
                .collect();
            if list.is_empty() {
                return;
            }
            st.busy = true;
            (st.auth.clone(), list)
        };

        for pair in targets {
            let mut known_copy = {
                let st = core.lock().unwrap();
                st.known.get(&pair.id).cloned().unwrap_or_default()
            };
            let res = sync_one_pair(&pair, &auth, &mut known_copy);
            let mut st = core.lock().unwrap();
            st.known.insert(pair.id.clone(), known_copy);
            if let Some(p) = st.pairs.iter_mut().find(|x| x.id == pair.id) {
                match res {
                    Ok((cnt, msg)) => {
                        p.synced_files = cnt;
                        p.status = msg;
                        p.last_sync_unix = now_unix();
                        p.last_error = None;
                    }
                    Err(e) => {
                        p.status = "Sync warning".into();
                        p.last_error = Some(e);
                    }
                }
            }
            save_pairs_disk(&st.pairs);
        }

        let mut st = core.lock().unwrap();
        st.busy = false;
    }

    // ── macOS Menubar Companion Helper Launcher ──
    pub fn is_menubar_running() -> bool {
        #[cfg(target_os = "macos")]
        {
            std::process::Command::new("pgrep")
                .args(["-x", "pock-menubar"])
                .output()
                .map(|o| o.status.success())
                .unwrap_or(false)
        }
        #[cfg(not(target_os = "macos"))]
        false
    }

    pub fn toggle_menubar_companion(base_url: &str, token: &str, cookie: &str) -> Result<bool, String> {
        #[cfg(target_os = "macos")]
        {
            if is_menubar_running() {
                let _ = std::process::Command::new("pkill").args(["-x", "pock-menubar"]).status();
                return Ok(false);
            }
            // Persist active connection info for the menubar helper
            let dir = config_dir();
            let payload = serde_json::json!({
                "base_url": base_url,
                "token": token,
                "cookie": cookie,
            })
            .to_string();
            write_private_file(&dir.join("menubar_session.json"), payload.as_bytes());
            let exe = std::env::current_exe().ok();
            let cand = exe
                .as_ref()
                .and_then(|e| e.parent())
                .map(|d| d.join("pock-menubar"))
                .filter(|p| p.exists())
                .unwrap_or_else(|| PathBuf::from("/Applications/Pock Drive.app/Contents/MacOS/pock-menubar"));
            if !cand.exists() {
                return Err(format!("Menubar companion not found at {}", cand.display()));
            }
            std::process::Command::new(cand)
                .stdin(std::process::Stdio::null())
                .stdout(std::process::Stdio::null())
                .stderr(std::process::Stdio::null())
                .spawn()
                .map_err(|e| format!("Failed to launch menubar companion: {e}"))?;
            Ok(true)
        }
        #[cfg(not(target_os = "macos"))]
        {
            let _ = (base_url, token, cookie);
            Err("Menubar companion is macOS-only".into())
        }
    }
}

#[cfg(target_arch = "wasm32")]
mod imp {
    use super::*;
    pub fn update_sync_auth(_: String, _: String, _: String) {}
    pub fn start_sync_loop() {}
    pub fn snapshot() -> SyncSnapshot { SyncSnapshot::default() }
    pub fn add_pair_via_picker(_: String, _: String) {}
    pub fn toggle_pair(_: &str) {}
    pub fn cycle_direction(_: &str) {}
    pub fn remove_pair(_: &str) {}
    pub fn trigger_sync_now(_: Option<String>) {}
    pub fn toggle_menubar_companion(_: &str, _: &str, _: &str) -> Result<bool, String> {
        Err("Desktop only".into())
    }
}

pub use imp::*;
