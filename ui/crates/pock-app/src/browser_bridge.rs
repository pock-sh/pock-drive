use std::cell::RefCell;

use pock_ui::ThemeConfig;

#[cfg(target_family = "wasm")]
pub type DroppedFile = web_sys::File;

#[cfg(not(target_family = "wasm"))]
#[derive(Clone, Debug)]
pub struct DroppedFile {
    pub name: String,
    pub size: u64,
    pub mime: String,
}

#[derive(Clone, Debug)]
pub enum BrowserEvent {
    DragState(bool),
    FilesDropped(Vec<DroppedFile>),
    PlayerNext,
    PlayerPrev,
    PlayerClose,
}

thread_local! {
    static EVENT_QUEUE: RefCell<Vec<BrowserEvent>> = const { RefCell::new(Vec::new()) };
}

pub fn drain_browser_events() -> Vec<BrowserEvent> {
    #[allow(unused_mut)]
    let mut out = EVENT_QUEUE.with(|q| std::mem::take(&mut *q.borrow_mut()));
    #[cfg(not(target_family = "wasm"))]
    {
        match crate::macos_bridge::portal_poll_action() {
            1 => out.push(BrowserEvent::PlayerNext),
            2 => out.push(BrowserEvent::PlayerPrev),
            3 => out.push(BrowserEvent::PlayerClose),
            _ => {}
        }
    }
    out
}

#[cfg(target_family = "wasm")]
pub fn install_drop_bridge() {
    use wasm_bindgen::closure::Closure;
    use wasm_bindgen::JsCast;

    let Some(win) = web_sys::window() else { return };

    let on_drag = Closure::wrap(Box::new(|active: bool| {
        EVENT_QUEUE.with(|q| q.borrow_mut().push(BrowserEvent::DragState(active)));
    }) as Box<dyn FnMut(bool)>);
    let _ = js_sys::Reflect::set(&win, &"__pockDragState".into(), on_drag.as_ref().unchecked_ref());
    on_drag.forget();

    let on_drop = Closure::wrap(Box::new(|val: wasm_bindgen::JsValue| {
        let mut files = Vec::new();
        if let Ok(list) = val.clone().dyn_into::<web_sys::FileList>() {
            for i in 0..list.length() {
                if let Some(f) = list.item(i) {
                    files.push(f);
                }
            }
        } else if js_sys::Array::is_array(&val) {
            let arr = js_sys::Array::from(&val);
            for item in arr.iter() {
                if let Ok(f) = item.dyn_into::<web_sys::File>() {
                    files.push(f);
                }
            }
        }
        if !files.is_empty() {
            EVENT_QUEUE.with(|q| q.borrow_mut().push(BrowserEvent::FilesDropped(files)));
        }
    }) as Box<dyn FnMut(wasm_bindgen::JsValue)>);
    let _ = js_sys::Reflect::set(&win, &"__pockDropFiles".into(), on_drop.as_ref().unchecked_ref());
    on_drop.forget();
}

#[cfg(not(target_family = "wasm"))]
pub fn install_drop_bridge() {}

#[cfg(target_family = "wasm")]
pub fn open_file_picker() {
    use wasm_bindgen::JsCast;
    if let Some(doc) = web_sys::window().and_then(|w| w.document()) {
        if let Some(el) = doc.get_element_by_id("pock-file-picker") {
            if let Ok(inp) = el.dyn_into::<web_sys::HtmlInputElement>() {
                inp.click();
            }
        }
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn open_file_picker() {}

#[cfg(target_family = "wasm")]
pub fn current_pathname() -> String {
    web_sys::window()
        .and_then(|w| w.location().pathname().ok())
        .unwrap_or_else(|| "/".into())
}

#[cfg(not(target_family = "wasm"))]
pub fn current_pathname() -> String {
    "/".into()
}

#[cfg(target_family = "wasm")]
pub fn current_origin() -> String {
    web_sys::window()
        .and_then(|w| w.location().origin().ok())
        .unwrap_or_else(|| "http://127.0.0.1:8080".into())
}

#[cfg(not(target_family = "wasm"))]
pub fn current_origin() -> String {
    std::env::var("POCK_SERVER_URL").unwrap_or_else(|_| "https://drive.harrison-lisa.com".into())
}

#[cfg(target_family = "wasm")]
pub fn push_pathname(path: &str) {
    if let Some(win) = web_sys::window() {
        let cur = win.location().pathname().unwrap_or_default();
        if cur != path {
            if let Ok(hist) = win.history() {
                let _ = hist.push_state_with_url(&wasm_bindgen::JsValue::NULL, "", Some(path));
            }
        }
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn push_pathname(_path: &str) {}

#[cfg(target_family = "wasm")]
pub fn redirect_to(url: &str) {
    if let Some(win) = web_sys::window() {
        let _ = win.location().set_href(url);
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn redirect_to(_url: &str) {}

#[cfg(target_family = "wasm")]
pub fn set_document_title(title: &str) {
    if let Some(doc) = web_sys::window().and_then(|w| w.document()) {
        doc.set_title(title);
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn set_document_title(_title: &str) {}

#[cfg(target_family = "wasm")]
pub fn copy_to_clipboard(text: &str) {
    if let Some(win) = web_sys::window() {
        let cb = win.navigator().clipboard();
        let _ = cb.write_text(text);
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn copy_to_clipboard(text: &str) {
    use std::io::Write;
    use std::process::{Command, Stdio};
    let pipe_to = |cmd: &str, args: &[&str]| -> bool {
        if let Ok(mut child) = Command::new(cmd)
            .args(args)
            .stdin(Stdio::piped())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
        {
            if let Some(mut stdin) = child.stdin.take() {
                let _ = stdin.write_all(text.as_bytes());
            }
            return child.wait().map(|s| s.success()).unwrap_or(false);
        }
        false
    };
    #[cfg(target_os = "macos")]
    {
        let _ = pipe_to("/usr/bin/pbcopy", &[]);
    }
    #[cfg(target_os = "linux")]
    {
        if !pipe_to("wl-copy", &[]) {
            if !pipe_to("xclip", &["-selection", "clipboard"]) {
                let _ = pipe_to("xsel", &["--clipboard", "--input"]);
            }
        }
    }
    #[cfg(target_os = "windows")]
    {
        let _ = pipe_to("clip", &[]);
    }
}

const THEME_STORAGE_KEY: &str = "pock_drive_theme_v1";

#[cfg(target_family = "wasm")]
pub fn load_saved_theme() -> Option<ThemeConfig> {
    let storage = web_sys::window()?.local_storage().ok()??;
    let raw = storage.get_item(THEME_STORAGE_KEY).ok()??;
    serde_json::from_str(&raw).ok()
}

#[cfg(not(target_family = "wasm"))]
pub fn load_saved_theme() -> Option<ThemeConfig> {
    let p = crate::disk_mount::config_dir().join("theme.json");
    let raw = std::fs::read_to_string(p).ok()?;
    serde_json::from_str(&raw).ok()
}

#[cfg(target_family = "wasm")]
pub fn save_theme(cfg: &ThemeConfig) {
    if let Some(storage) = web_sys::window().and_then(|w| w.local_storage().ok()).flatten() {
        if let Ok(json) = serde_json::to_string(cfg) {
            let _ = storage.set_item(THEME_STORAGE_KEY, &json);
        }
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn save_theme(cfg: &ThemeConfig) {
    let p = crate::disk_mount::config_dir().join("theme.json");
    if let Ok(json) = serde_json::to_string_pretty(cfg) {
        let _ = std::fs::write(p, json);
    }
}

#[cfg(target_family = "wasm")]
pub fn clear_saved_theme() {
    if let Some(storage) = web_sys::window().and_then(|w| w.local_storage().ok()).flatten() {
        let _ = storage.remove_item(THEME_STORAGE_KEY);
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn clear_saved_theme() {}

/// Create an in-memory browser Blob/File for one-click "Upload sample file" testing against real drive-api.
#[cfg(target_family = "wasm")]
pub fn make_synthetic_file(name: &str, mime: &str, bytes_len: usize) -> Option<web_sys::File> {
    let data = vec![b'P'; bytes_len.max(64)];
    let arr = js_sys::Uint8Array::from(data.as_slice());
    let parts = js_sys::Array::new();
    parts.push(&arr);
    let bag = web_sys::FilePropertyBag::new();
    bag.set_type(mime);
    web_sys::File::new_with_u8_array_sequence_and_options(&parts, name, &bag).ok()
}


const DISABLED_VIEWERS_KEY: &str = "pock_drive_disabled_viewers_v1";

#[cfg(target_family = "wasm")]
pub fn load_disabled_viewers() -> Vec<String> {
    let Some(storage) = web_sys::window().and_then(|w| w.local_storage().ok()).flatten() else {
        return Vec::new();
    };
    let Ok(Some(raw)) = storage.get_item(DISABLED_VIEWERS_KEY) else {
        return Vec::new();
    };
    serde_json::from_str(&raw).unwrap_or_default()
}

#[cfg(not(target_family = "wasm"))]
pub fn load_disabled_viewers() -> Vec<String> {
    Vec::new()
}

#[cfg(target_family = "wasm")]
pub fn save_disabled_viewers(ids: &[String]) {
    if let Some(storage) = web_sys::window().and_then(|w| w.local_storage().ok()).flatten() {
        if let Ok(json) = serde_json::to_string(ids) {
            let _ = storage.set_item(DISABLED_VIEWERS_KEY, &json);
        }
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn save_disabled_viewers(_ids: &[String]) {}

/// Mount or reposition the hardware-accelerated browser media portal (`<video>` Plex Cinema HUD,
/// `<audio>`, `<img>`, or PDF `<iframe>`) aligned pixel-perfectly to GPUI's
/// ViewerHost stage bounds. Preserves active playback when only bounds change.
#[cfg(target_family = "wasm")]
fn ensure_cinema_player_js() {
    use wasm_bindgen::closure::Closure;
    use wasm_bindgen::JsCast;
    let Some(win) = web_sys::window() else { return };
    let already = js_sys::Reflect::get(&win, &"__pockCinemaInstalled".into())
        .ok()
        .and_then(|v| v.as_bool())
        .unwrap_or(false);
    if !already {
        let _ = js_sys::eval(include_str!("cinema_player.js"));
    }
    let has_act = js_sys::Reflect::get(&win, &"__pockPlayerAction".into())
        .ok()
        .map(|v| v.is_function())
        .unwrap_or(false);
    if !has_act {
        let cb = Closure::wrap(Box::new(|act: String| {
            let ev = match act.as_str() {
                "next" => Some(BrowserEvent::PlayerNext),
                "prev" => Some(BrowserEvent::PlayerPrev),
                "close" => Some(BrowserEvent::PlayerClose),
                _ => None,
            };
            if let Some(e) = ev {
                EVENT_QUEUE.with(|q| q.borrow_mut().push(e));
            }
        }) as Box<dyn FnMut(String)>);
        let _ = js_sys::Reflect::set(&win, &"__pockPlayerAction".into(), cb.as_ref().unchecked_ref());
        cb.forget();
    }
}

#[cfg(target_family = "wasm")]
pub fn mount_viewer_portal(
    kind: &str,
    url: &str,
    mime: &str,
    title: &str,
    left_px: f32,
    top_px: f32,
    width_px: f32,
    height_px: f32,
) {
    mount_viewer_portal_with_meta(kind, url, "", mime, title, "{}", left_px, top_px, width_px, height_px);
}

#[cfg(target_family = "wasm")]
pub fn mount_viewer_portal_with_auth(
    kind: &str,
    url: &str,
    bearer_token: &str,
    mime: &str,
    title: &str,
    left_px: f32,
    top_px: f32,
    width_px: f32,
    height_px: f32,
) {
    mount_viewer_portal_with_meta(kind, url, bearer_token, mime, title, "{}", left_px, top_px, width_px, height_px);
}

#[cfg(target_family = "wasm")]
pub fn mount_viewer_portal_with_meta(
    kind: &str,
    url: &str,
    _bearer_token: &str,
    mime: &str,
    title: &str,
    meta_json: &str,
    left_px: f32,
    top_px: f32,
    width_px: f32,
    height_px: f32,
) {
    use wasm_bindgen::JsCast;
    let Some(win) = web_sys::window() else { return };
    let Some(doc) = win.document() else { return };
    let Some(body) = doc.body() else { return };

    let portal = if let Some(el) = doc.get_element_by_id("pock-viewer-portal") {
        el
    } else {
        let Ok(el) = doc.create_element("div") else { return };
        let _ = el.set_attribute("id", "pock-viewer-portal");
        let _ = body.append_child(&el);
        el
    };

    let style = format!(
        "position:fixed;left:{left_px:.1}px;top:{top_px:.1}px;width:{width_px:.1}px;height:{height_px:.1}px;\
         z-index:9000;pointer-events:auto;isolation:isolate;border-radius:10px;overflow:hidden;background:#050507;\
         display:flex;align-items:center;justify-content:center;box-sizing:border-box;"
    );
    let _ = portal.set_attribute("style", &style);

    let key = format!("{kind}|{url}");
    let prev_key = portal.get_attribute("data-viewer-key").unwrap_or_default();
    if prev_key == key {
        return;
    }

    // Stop any previous media playback before replacing content.
    if let Ok(unm) = js_sys::Reflect::get(&win, &"__pockCinemaUnmount".into()) {
        if let Some(f) = unm.dyn_ref::<js_sys::Function>() {
            let _ = f.call0(&win);
        }
    }
    pause_portal_media(&portal);
    portal.set_inner_html("");
    let _ = portal.set_attribute("data-viewer-key", &key);

    match kind {
        "video" => {
            ensure_cinema_player_js();
            let meta_val = js_sys::JSON::parse(meta_json)
                .unwrap_or_else(|_| js_sys::Object::new().into());
            if let Ok(mount_fn) = js_sys::Reflect::get(&win, &"__pockCinemaMount".into()) {
                if let Some(f) = mount_fn.dyn_ref::<js_sys::Function>() {
                    let args = js_sys::Array::new();
                    args.push(&portal);
                    args.push(&wasm_bindgen::JsValue::from_str(url));
                    args.push(&wasm_bindgen::JsValue::from_str(mime));
                    args.push(&wasm_bindgen::JsValue::from_str(title));
                    args.push(&meta_val);
                    let _ = f.apply(&win, &args);
                }
            }
        }
        "audio" => {
            ensure_cinema_player_js();
            if let Ok(wrap) = doc.create_element("div") {
                let _ = wrap.set_attribute(
                    "style",
                    "display:flex;flex-direction:column;align-items:center;gap:14px;width:100%;padding:28px;color:#F4F3F1;font-family:-apple-system,Inter,sans-serif;",
                );
                if let Ok(label) = doc.create_element("div") {
                    label.set_text_content(Some(title));
                    let _ = label.set_attribute("style", "font-size:15px;font-weight:600;opacity:0.92;");
                    let _ = wrap.append_child(&label);
                }
                if let Ok(aud) = doc.create_element("audio") {
                    let _ = aud.set_attribute("controls", "");
                    let _ = aud.set_attribute("autoplay", "");
                    let _ = aud.set_attribute("src", url);
                    let _ = aud.set_attribute("style", "width:min(480px, 90%);outline:none;");
                    let _ = wrap.append_child(&aud);
                }
                let _ = portal.append_child(&wrap);
            }
        }
        "image" => {
            if let Ok(img) = doc.create_element("img") {
                let _ = img.set_attribute("src", url);
                let _ = img.set_attribute("alt", title);
                let _ = img.set_attribute(
                    "style",
                    "max-width:100%;max-height:100%;object-fit:contain;user-select:none;",
                );
                let _ = portal.append_child(&img);
            }
        }
        "pdf" => {
            if let Ok(frame) = doc.create_element("iframe") {
                let _ = frame.set_attribute("src", url);
                let _ = frame.set_attribute("title", title);
                let _ = frame.set_attribute("style", "width:100%;height:100%;border:0;background:#fff;");
                let _ = portal.append_child(&frame);
            }
        }
        _ => {}
    }
}

#[cfg(target_family = "wasm")]
fn pause_portal_media(portal: &web_sys::Element) {
    use wasm_bindgen::JsCast;
    if let Ok(list) = portal.query_selector_all("video, audio") {
        for i in 0..list.length() {
            if let Some(node) = list.get(i) {
                if let Ok(pause_fn) = js_sys::Reflect::get(&node, &"pause".into()) {
                    if let Ok(f) = pause_fn.dyn_into::<js_sys::Function>() {
                        let _ = f.call0(&node);
                    }
                }
            }
        }
    }
}

#[cfg(target_family = "wasm")]
pub fn control_viewer_media(cmd: &str, val: f64) {
    use wasm_bindgen::JsCast;
    let Some(win) = web_sys::window() else { return };
    if let Ok(ctrl_fn) = js_sys::Reflect::get(&win, &"__pockCinemaControl".into()) {
        if let Some(f) = ctrl_fn.dyn_ref::<js_sys::Function>() {
            let _ = f.call2(
                &win,
                &wasm_bindgen::JsValue::from_str(cmd),
                &wasm_bindgen::JsValue::from_f64(val),
            );
        }
    }
}

#[cfg(target_family = "wasm")]
pub fn seek_viewer_media(seconds: f64) {
    control_viewer_media("seek_abs", seconds.max(0.0));
}

#[cfg(target_family = "wasm")]
pub fn unmount_viewer_portal() {
    use wasm_bindgen::JsCast;
    if let Some(win) = web_sys::window() {
        if let Ok(unm) = js_sys::Reflect::get(&win, &"__pockCinemaUnmount".into()) {
            if let Some(f) = unm.dyn_ref::<js_sys::Function>() {
                let _ = f.call0(&win);
            }
        }
        if let Some(doc) = win.document() {
            if let Some(portal) = doc.get_element_by_id("pock-viewer-portal") {
                pause_portal_media(&portal);
                portal.remove();
            }
        }
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn mount_viewer_portal(
    kind: &str,
    url: &str,
    _mime: &str,
    title: &str,
    left_px: f32,
    top_px: f32,
    width_px: f32,
    height_px: f32,
) {
    crate::macos_bridge::portal_mount_ex(kind, url, "", title, "{}", left_px, top_px, width_px, height_px);
}

#[cfg(not(target_family = "wasm"))]
pub fn mount_viewer_portal_with_auth(
    kind: &str,
    url: &str,
    bearer_token: &str,
    _mime: &str,
    title: &str,
    left_px: f32,
    top_px: f32,
    width_px: f32,
    height_px: f32,
) {
    crate::macos_bridge::portal_mount_ex(kind, url, bearer_token, title, "{}", left_px, top_px, width_px, height_px);
}

#[cfg(not(target_family = "wasm"))]
pub fn mount_viewer_portal_with_meta(
    kind: &str,
    url: &str,
    bearer_token: &str,
    _mime: &str,
    title: &str,
    meta_json: &str,
    left_px: f32,
    top_px: f32,
    width_px: f32,
    height_px: f32,
) {
    crate::macos_bridge::portal_mount_ex(kind, url, bearer_token, title, meta_json, left_px, top_px, width_px, height_px);
}

#[cfg(not(target_family = "wasm"))]
pub fn control_viewer_media(cmd: &str, val: f64) {
    crate::macos_bridge::portal_control(cmd, val);
}

#[cfg(not(target_family = "wasm"))]
pub fn seek_viewer_media(seconds: f64) {
    crate::macos_bridge::portal_seek(seconds);
}

#[cfg(not(target_family = "wasm"))]
pub fn unmount_viewer_portal() {
    crate::macos_bridge::portal_unmount();
}

const VIEW_PREFS_STORAGE_KEY: &str = "pock_view_prefs_v1";

#[derive(Clone, Debug, serde::Serialize, serde::Deserialize)]
pub struct SavedViewPrefs {
    pub mode: usize,
    pub sort: u8,
    pub sort_asc: bool,
    pub group: u8,
}

#[cfg(target_family = "wasm")]
pub fn load_view_prefs() -> Option<SavedViewPrefs> {
    let win = web_sys::window()?;
    let mut prefs = win
        .local_storage()
        .ok()
        .flatten()
        .and_then(|s| s.get_item(VIEW_PREFS_STORAGE_KEY).ok().flatten())
        .and_then(|raw| serde_json::from_str::<SavedViewPrefs>(&raw).ok())
        .unwrap_or(SavedViewPrefs {
            mode: 1,
            sort: 0,
            sort_asc: true,
            group: 0,
        });
    if let Ok(search) = win.location().search() {
        for pair in search.trim_start_matches('?').split('&') {
            let Some((k, v)) = pair.split_once('=') else { continue };
            match k {
                "view" => match v {
                    "list" => prefs.mode = 0,
                    "grid" => prefs.mode = 1,
                    "columns" => prefs.mode = 2,
                    _ => {}
                },
                "sort" => match v {
                    "name" => { prefs.sort = 0; prefs.sort_asc = true; }
                    "date" => { prefs.sort = 1; prefs.sort_asc = false; }
                    "size" => { prefs.sort = 2; prefs.sort_asc = false; }
                    "type" => { prefs.sort = 3; prefs.sort_asc = true; }
                    "tag" => { prefs.sort = 4; prefs.sort_asc = true; }
                    _ => {}
                },
                "group" => match v {
                    "none" | "flat" => prefs.group = 0,
                    "date" => prefs.group = 1,
                    "tag" | "tags" => prefs.group = 2,
                    "type" => prefs.group = 3,
                    "size" => prefs.group = 4,
                    _ => {}
                },
                _ => {}
            }
        }
    }
    Some(prefs)
}

#[cfg(not(target_family = "wasm"))]
pub fn load_view_prefs() -> Option<SavedViewPrefs> {
    None
}

#[cfg(target_family = "wasm")]
pub fn save_view_prefs(prefs: &SavedViewPrefs) {
    if let Some(storage) = web_sys::window().and_then(|w| w.local_storage().ok()).flatten() {
        if let Ok(json) = serde_json::to_string(prefs) {
            let _ = storage.set_item(VIEW_PREFS_STORAGE_KEY, &json);
        }
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn save_view_prefs(_prefs: &SavedViewPrefs) {}

#[cfg(target_family = "wasm")]
pub fn dropped_file_rel_path(file: &DroppedFile) -> Option<String> {
    let val = js_sys::Reflect::get(file.as_ref(), &wasm_bindgen::JsValue::from_str("__pockRelPath")).ok()?;
    let s = val.as_string()?;
    if s.contains('/') { Some(s) } else { None }
}

#[cfg(not(target_family = "wasm"))]
pub fn dropped_file_rel_path(_file: &DroppedFile) -> Option<String> {
    None
}

const SAVED_SERVERS_KEY: &str = "pock_saved_servers_v1";

pub fn load_saved_servers() -> Vec<pock_api::SavedServerProfile> {
    #[cfg(target_family = "wasm")]
    {
        if let Some(raw) = web_sys::window()
            .and_then(|w| w.local_storage().ok().flatten())
            .and_then(|s| s.get_item(SAVED_SERVERS_KEY).ok().flatten())
        {
            if let Ok(list) = serde_json::from_str(&raw) {
                return list;
            }
        }
    }
    #[cfg(not(target_family = "wasm"))]
    {
        let p = crate::disk_mount::config_dir().join("servers.json");
        if let Ok(raw) = std::fs::read_to_string(p) {
            if let Ok(list) = serde_json::from_str(&raw) {
                return list;
            }
        }
    }
    Vec::new()
}

pub fn save_saved_servers(servers: &[pock_api::SavedServerProfile]) {
    #[cfg(target_family = "wasm")]
    {
        if let Ok(json) = serde_json::to_string(servers) {
            if let Some(storage) = web_sys::window().and_then(|w| w.local_storage().ok().flatten()) {
                let _ = storage.set_item(SAVED_SERVERS_KEY, &json);
            }
        }
    }
    #[cfg(not(target_family = "wasm"))]
    {
        let p = crate::disk_mount::config_dir().join("servers.json");
        if let Ok(json) = serde_json::to_string_pretty(servers) {
            let _ = std::fs::write(p, json);
        }
    }
    let _ = servers;
}

pub fn p2p_pick_and_send(api_base: &str, token: Option<&str>, cert_json: &str, kem_sec_b64: &str, target_device_id: Option<&str>) {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        if let Some(win) = web_sys::window() {
            if let Ok(bridge) = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")) {
                if let Ok(func) = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("pickAndSend")) {
                    if let Ok(f) = func.dyn_into::<js_sys::Function>() {
                        let args = js_sys::Array::new();
                        args.push(&wasm_bindgen::JsValue::from_str(api_base));
                        args.push(&wasm_bindgen::JsValue::from_str(token.unwrap_or("")));
                        args.push(&wasm_bindgen::JsValue::from_str(cert_json));
                        args.push(&wasm_bindgen::JsValue::from_str(kem_sec_b64));
                        args.push(&wasm_bindgen::JsValue::from_str(target_device_id.unwrap_or("")));
                        let _ = f.apply(&bridge, &args);
                    }
                }
            }
        }
    }
    let _ = (api_base, token, cert_json, kem_sec_b64, target_device_id);
}

pub fn p2p_start_nearby_heartbeat(api_base: &str, token: Option<&str>) {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        if let Some(win) = web_sys::window() {
            if let Ok(bridge) = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")) {
                if let Ok(func) = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("startNearbyHeartbeat")) {
                    if let Ok(f) = func.dyn_into::<js_sys::Function>() {
                        let _ = f.call2(&bridge, &wasm_bindgen::JsValue::from_str(api_base), &wasm_bindgen::JsValue::from_str(token.unwrap_or("")));
                    }
                }
            }
        }
    }
    let _ = (api_base, token);
}

pub fn p2p_poll_nearby() -> pock_api::NearbyBrowserState {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        if let Some(win) = web_sys::window() {
            if let Ok(bridge) = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")) {
                if let Ok(func) = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("getNearby")) {
                    if let Ok(f) = func.dyn_into::<js_sys::Function>() {
                        if let Ok(res) = f.call0(&bridge) {
                            if let Some(s) = res.as_string() {
                                if let Ok(st) = serde_json::from_str(&s) {
                                    return st;
                                }
                            }
                        }
                    }
                }
            }
        }
    }
    pock_api::NearbyBrowserState::default()
}

pub fn p2p_dismiss_nearby_offer(offer_id: &str) {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        if let Some(win) = web_sys::window() {
            if let Ok(bridge) = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")) {
                if let Ok(func) = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("dismissNearbyOffer")) {
                    if let Ok(f) = func.dyn_into::<js_sys::Function>() {
                        let _ = f.call1(&bridge, &wasm_bindgen::JsValue::from_str(offer_id));
                    }
                }
            }
        }
    }
    let _ = offer_id;
}


pub fn p2p_receive_via_relay(session_id: &str, kem_ct_b64: &str, file_name: &str, file_size: i64, api_base: &str, token: Option<&str>) {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        if let Some(win) = web_sys::window() {
            if let Ok(bridge) = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")) {
                if let Ok(func) = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("receiveViaPQRelay")) {
                    if let Ok(f) = func.dyn_into::<js_sys::Function>() {
                        let args = js_sys::Array::new();
                        args.push(&wasm_bindgen::JsValue::from_str(session_id));
                        args.push(&wasm_bindgen::JsValue::from_str(kem_ct_b64));
                        args.push(&wasm_bindgen::JsValue::from_str(file_name));
                        args.push(&wasm_bindgen::JsValue::from_f64(file_size as f64));
                        args.push(&wasm_bindgen::JsValue::from_str(api_base));
                        args.push(&wasm_bindgen::JsValue::from_str(token.unwrap_or("")));
                        let _ = f.apply(&bridge, &args);
                    }
                }
            }
        }
    }
    let _ = (session_id, kem_ct_b64, file_name, file_size, api_base, token);
}

pub fn p2p_save_last_received() {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        if let Some(win) = web_sys::window() {
            if let Ok(bridge) = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")) {
                if let Ok(func) = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("saveLastReceived")) {
                    if let Ok(f) = func.dyn_into::<js_sys::Function>() {
                        let _ = f.call0(&bridge);
                    }
                }
            }
        }
    }
}

pub fn p2p_clear_state() {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        if let Some(win) = web_sys::window() {
            if let Ok(bridge) = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")) {
                if let Ok(func) = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("clearState")) {
                    if let Ok(f) = func.dyn_into::<js_sys::Function>() {
                        let _ = f.call0(&bridge);
                    }
                }
            }
        }
    }
}

pub fn current_drop_query_param() -> Option<String> {
    #[cfg(target_family = "wasm")]
    {
        if let Some(win) = web_sys::window() {
            if let Ok(search) = win.location().search() {
                for kv in search.trim_start_matches('?').split('&') {
                    if let Some((k, v)) = kv.split_once('=') {
                        if k == "drop" {
                            let c = v.trim().to_uppercase();
                            if !c.is_empty() {
                                return Some(c);
                            }
                        }
                    }
                }
            }
        }
    }
    None
}

pub fn p2p_start_receive(code: &str, api_base: &str, token: Option<&str>, cert_json: &str) {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        if let Some(win) = web_sys::window() {
            if let Ok(bridge) = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")) {
                if let Ok(func) = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("startReceive")) {
                    if let Ok(f) = func.dyn_into::<js_sys::Function>() {
                        let args = js_sys::Array::new();
                        args.push(&wasm_bindgen::JsValue::from_str(code));
                        args.push(&wasm_bindgen::JsValue::from_str(api_base));
                        args.push(&wasm_bindgen::JsValue::from_str(token.unwrap_or("")));
                        args.push(&wasm_bindgen::JsValue::from_str(cert_json));
                        let _ = f.apply(&bridge, &args);
                    }
                }
            }
        }
    }
    let _ = (code, api_base, token, cert_json);
}

pub fn p2p_poll_state() -> Option<pock_api::P2PBridgeState> {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        let win = web_sys::window()?;
        let bridge = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_P2P__")).ok()?;
        let func = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("getState")).ok()?;
        let f = func.dyn_into::<js_sys::Function>().ok()?;
        let res = f.call0(&bridge).ok()?;
        let s = res.as_string()?;
        return serde_json::from_str(&s).ok();
    }
    #[cfg(not(target_family = "wasm"))]
    None
}

pub async fn passkey_register(api_base: &str, token: Option<&str>, label: &str) -> Result<String, String> {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        let win = web_sys::window().ok_or("no window")?;
        let bridge = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_PASSKEY__"))
            .map_err(|_| "Passkey bridge not loaded")?;
        let func = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("register"))
            .map_err(|_| "register fn missing")?
            .dyn_into::<js_sys::Function>()
            .map_err(|_| "not a fn")?;
        let args = js_sys::Array::new();
        args.push(&wasm_bindgen::JsValue::from_str(api_base));
        args.push(&wasm_bindgen::JsValue::from_str(token.unwrap_or("")));
        args.push(&wasm_bindgen::JsValue::from_str(label));
        let prom: js_sys::Promise = func.apply(&bridge, &args).map_err(|e| format!("{e:?}"))?.dyn_into().map_err(|_| "not promise")?;
        let val = wasm_bindgen_futures::JsFuture::from(prom).await.map_err(|e| format!("{e:?}"))?;
        let s = js_sys::JSON::stringify(&val).ok().and_then(|j| j.as_string()).unwrap_or_default();
        return Ok(s);
    }
    #[cfg(not(target_family = "wasm"))]
    {
        let _ = label;
        desktop_browser_handoff(api_base, "passkey_register", token).await
    }
}

pub async fn passkey_login(api_base: &str) -> Result<String, String> {
    #[cfg(target_family = "wasm")]
    {
        use wasm_bindgen::JsCast;
        let win = web_sys::window().ok_or("no window")?;
        let bridge = js_sys::Reflect::get(&win, &wasm_bindgen::JsValue::from_str("__POCK_PASSKEY__"))
            .map_err(|_| "Passkey bridge not loaded")?;
        let func = js_sys::Reflect::get(&bridge, &wasm_bindgen::JsValue::from_str("login"))
            .map_err(|_| "login fn missing")?
            .dyn_into::<js_sys::Function>()
            .map_err(|_| "not a fn")?;
        let prom: js_sys::Promise = func.call1(&bridge, &wasm_bindgen::JsValue::from_str(api_base)).map_err(|e| format!("{e:?}"))?.dyn_into().map_err(|_| "not promise")?;
        let val = wasm_bindgen_futures::JsFuture::from(prom).await.map_err(|e| format!("{e:?}"))?;
        let s = js_sys::JSON::stringify(&val).ok().and_then(|j| j.as_string()).unwrap_or_default();
        return Ok(s);
    }
    #[cfg(not(target_family = "wasm"))]
    {
        desktop_browser_handoff(api_base, "passkey_login", None).await
    }
}

#[cfg(not(target_family = "wasm"))]
async fn desktop_browser_handoff(api_base: &str, action: &str, token: Option<&str>) -> Result<String, String> {
    use std::future::Future;
    use std::io::{BufRead, BufReader, Write};
    use std::net::TcpListener;
    use std::pin::Pin;
    use std::sync::{Arc, Mutex};
    use std::task::{Context, Poll, Waker};

    let base = if api_base.trim().is_empty() {
        std::env::var("POCK_SERVER_URL").unwrap_or_else(|_| "https://drive.harrison-lisa.com".into())
    } else {
        api_base.trim_end_matches('/').to_string()
    };
    let action_owned = action.to_string();
    let token_owned = token.unwrap_or("").to_string();

    struct St { val: Option<Result<String, String>>, waker: Option<Waker> }
    struct Fut(Arc<Mutex<St>>);
    impl Future for Fut {
        type Output = Result<String, String>;
        fn poll(self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<Self::Output> {
            let mut s = self.0.lock().unwrap();
            if let Some(v) = s.val.take() { Poll::Ready(v) } else { s.waker = Some(cx.waker().clone()); Poll::Pending }
        }
    }

    let st = Arc::new(Mutex::new(St { val: None, waker: None }));
    let st_bg = Arc::clone(&st);
    std::thread::spawn(move || {
        let res = (|| -> Result<String, String> {
            let listener = TcpListener::bind("127.0.0.1:0").map_err(|e| e.to_string())?;
            let port = listener.local_addr().map_err(|e| e.to_string())?.port();
            let cb = format!("http://127.0.0.1:{port}/callback");
            let mut handoff_url = format!(
                "{base}/auth/desktop-handoff?callback={}&action={action_owned}",
                crate::disk_mount::encode_path_segment(&cb)
            );
            if !token_owned.is_empty() {
                // In the fragment, so the token never reaches the server's logs.
                handoff_url.push_str(&format!("#token={}", crate::disk_mount::encode_path_segment(&token_owned)));
            }
            #[cfg(target_os = "macos")]
            { let _ = std::process::Command::new("/usr/bin/open").arg(&handoff_url).spawn(); }
            #[cfg(target_os = "linux")]
            { let _ = std::process::Command::new("xdg-open").arg(&handoff_url).spawn(); }
            #[cfg(target_os = "windows")]
            { let _ = std::process::Command::new("cmd").args(["/C", "start", "", &handoff_url]).spawn(); }

            let (mut stream, _) = listener.accept().map_err(|e| e.to_string())?;
            let mut reader = BufReader::new(stream.try_clone().map_err(|e| e.to_string())?);
            let mut line = String::new();
            let _ = reader.read_line(&mut line);
            let req_path = line.split_whitespace().nth(1).unwrap_or("");
            let query = req_path.split_once('?').map(|x| x.1).unwrap_or("");
            let mut params = std::collections::HashMap::new();
            for pair in query.split('&') {
                if let Some((k, v)) = pair.split_once('=') {
                    params.insert(k.to_string(), percent_decode(v));
                }
            }
            let html = "<!doctype html><html><body style=\"background:#111;color:#f4f3f1;font-family:-apple-system,sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;margin:0\"><div style=\"text-align:center\"><h2 style=\"color:#34d399\">Authenticated!</h2><p>Returning you to Pock Drive.app... You may close this tab.</p><script>setTimeout(()=>window.close(),1200)</script></div></body></html>";
            let resp = format!("HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}", html.len(), html);
            let _ = stream.write_all(resp.as_bytes());
            #[cfg(target_os = "macos")]
            {
                let _ = std::process::Command::new("/usr/bin/osascript")
                    .arg("-e")
                    .arg("tell application \"Pock Drive\" to activate")
                    .spawn();
            }
            if params.get("ok").map(|s| s.as_str()) != Some("1") {
                return Err("Desktop authentication cancelled".into());
            }
            Ok(serde_json::json!({
                "token": params.get("token").cloned().unwrap_or_default(),
                "user": params.get("user").cloned().unwrap_or_default(),
                "action": params.get("action").cloned().unwrap_or_default(),
            }).to_string())
        })();
        let w = {
            let mut s = st_bg.lock().unwrap();
            s.val = Some(res);
            s.waker.take()
        };
        if let Some(waker) = w { waker.wake(); }
    });
    Fut(st).await
}

#[cfg(not(target_family = "wasm"))]
fn percent_decode(s: &str) -> String {
    let bytes = s.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'+' {
            out.push(b' ');
            i += 1;
        } else if bytes[i] == b'%' && i + 2 < bytes.len() {
            if let (Some(h), Some(l)) = ((bytes[i+1] as char).to_digit(16), (bytes[i+2] as char).to_digit(16)) {
                out.push(((h << 4) | l) as u8);
                i += 3;
                continue;
            }
            out.push(bytes[i]);
            i += 1;
        } else {
            out.push(bytes[i]);
            i += 1;
        }
    }
    String::from_utf8_lossy(&out).to_string()
}

const THEME_SOURCE_KEY: &str = "pock_drive_theme_source_v1";

/// Returns true if the client prefers the Server Default (or Per-Share) theme over their personal theme.
/// Defaults to `true` when the client has never saved a custom personal theme, and `false` once customized.
#[cfg(target_family = "wasm")]
pub fn load_use_server_theme() -> bool {
    if let Some(storage) = web_sys::window().and_then(|w| w.local_storage().ok().flatten()) {
        if let Ok(Some(v)) = storage.get_item(THEME_SOURCE_KEY) {
            return v == "server";
        }
    }
    load_saved_theme().is_none()
}

#[cfg(target_family = "wasm")]
pub fn save_use_server_theme(use_server: bool) {
    if let Some(storage) = web_sys::window().and_then(|w| w.local_storage().ok().flatten()) {
        let _ = storage.set_item(THEME_SOURCE_KEY, if use_server { "server" } else { "client" });
    }
}

#[cfg(not(target_family = "wasm"))]
pub fn load_use_server_theme() -> bool {
    let home = std::env::var("HOME").unwrap_or_else(|_| ".".into());
    let path = std::path::PathBuf::from(home).join(".config/pock-drive/theme_source");
    if let Ok(v) = std::fs::read_to_string(path) {
        return v.trim() == "server";
    }
    load_saved_theme().is_none()
}

#[cfg(not(target_family = "wasm"))]
pub fn save_use_server_theme(use_server: bool) {
    let home = std::env::var("HOME").unwrap_or_else(|_| ".".into());
    let dir = std::path::PathBuf::from(home).join(".config/pock-drive");
    let _ = std::fs::create_dir_all(&dir);
    let _ = std::fs::write(dir.join("theme_source"), if use_server { "server" } else { "client" });
}


pub const ONLINE_SERVER_KEY: &str = "pock_online_server";

pub fn load_online_server() -> Option<String> {
    #[cfg(target_family = "wasm")]
    {
        if let Some(raw) = web_sys::window()
            .and_then(|w| w.local_storage().ok().flatten())
            .and_then(|s| s.get_item(ONLINE_SERVER_KEY).ok().flatten())
        {
            let trimmed = raw.trim().trim_end_matches('/').to_string();
            if trimmed.starts_with("https://") || trimmed.starts_with("http://") {
                return Some(trimmed);
            }
        }
    }
    None
}

pub fn clear_online_server() {
    #[cfg(target_family = "wasm")]
    {
        if let Some(s) = web_sys::window().and_then(|w| w.local_storage().ok().flatten()) {
            let _ = s.remove_item(ONLINE_SERVER_KEY);
            let _ = s.remove_item("pock_online_mode");
        }
    }
}
