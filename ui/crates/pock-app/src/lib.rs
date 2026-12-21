pub mod browser_bridge;
pub mod disk_mount;
pub mod nfs_mount;
pub mod lan_drop;
pub mod folder_sync;
pub mod touch_id;
pub mod updater;
pub mod macos_bridge;
pub mod p2p_crypto;
pub mod vault_crypto;
#[cfg(target_family = "wasm")]
pub use p2p_crypto::*;
pub mod router;
pub mod viewers;
pub mod views;

use std::collections::{HashMap, VecDeque};
use std::sync::Arc;
use std::time::Duration;

use gpui::{prelude::*, *};
use gpui_ce_elements::editable_text::{actions as edit, EditableTextState, StringStorage, TextChanged};
use pock_api::*;
use pock_ui::*;
use views::browser_plan::{
    build_display_plan, BrowserFilterKind, BrowserGroupBy, BrowserPlanKey, BrowserSortBy,
    FolderDisplayPlan,
};
use web_time::Instant;

use crate::{
    browser_bridge::{
        copy_to_clipboard, current_pathname, drain_browser_events, dropped_file_rel_path, install_drop_bridge,
        control_viewer_media, load_disabled_viewers, load_saved_theme, load_view_prefs, mount_viewer_portal_with_meta, push_pathname, redirect_to, save_view_prefs, SavedViewPrefs,
        clear_saved_theme, save_disabled_viewers, save_theme, set_document_title, unmount_viewer_portal,
        BrowserEvent, DroppedFile,
    },
    router::{NavTab, Route, SettingsTab},
    viewers::{ViewerFile, ViewerRegistry, ViewerSurface},
    views::file_kind_for,
};

// Global keyboard navigation actions live in `pock_ui::pock_nav`.

#[derive(Clone)]
pub struct ToastItem {
    pub id: u64,
    pub title: SharedString,
    pub body: SharedString,
    pub tone: Tone,
    pub enter: AnimatedFloat,
}

#[derive(Clone)]
pub struct RealTransfer {
    pub id: u64,
    pub name: SharedString,
    pub destination: SharedString,
    pub kind: FileKind,
    pub direction: TransferDirection,
    pub status: TransferStatus,
    pub loaded_bytes: u64,
    pub total_bytes: u64,
    pub progress: f32,
    pub speed_mbps: f32,
    pub started_at: Instant,
    pub speed_history: Vec<f32>,
    pub error: Option<String>,
}

#[derive(Clone)]
pub enum ContextMenuTarget {
    Node(DriveNode),
    FolderCanvas(String),
}

#[derive(Clone)]
pub enum ActiveModal {
    NewFolder { parent_id: String },
    Rename { node: DriveNode },
    Share { node: DriveNode },
    PluginAction { action: ScopedPluginAction, trigger: String },
}

#[derive(Clone)]
pub enum PaletteCmd {
    AddTagFilter(String),
    ClearTagFilters,
    OpenFile(DriveNode),
    Route(Route),
    OpenFolder(String),
    InspectNode(DriveNode),
    PluginAction(ScopedPluginAction),
    UploadPicker,
    NewFolder,
    ApplyPreset(ThemePreset),
    ToggleLightDark,
    SignOut,
}

#[cfg(target_family = "wasm")]
mod web_thumb_decode {
    use wasm_bindgen::prelude::*;

    #[wasm_bindgen(inline_js = r#"
let __pockThumbCanvas = null;
let __pockThumbCtx = null;

export async function decode_webp_to_bgra(bytes) {
    const __t0 = window.__pockPerfDecode ? performance.now() : 0;
    const blob = new Blob([bytes], { type: 'image/webp' });
    const bmp = await createImageBitmap(blob);
    const w = bmp.width | 0;
    const h = bmp.height | 0;
    if (!__pockThumbCanvas) {
        __pockThumbCanvas = (typeof OffscreenCanvas !== 'undefined')
            ? new OffscreenCanvas(w, h)
            : document.createElement('canvas');
        __pockThumbCtx = __pockThumbCanvas.getContext('2d', { willReadFrequently: true });
    }
    if (__pockThumbCanvas.width !== w || __pockThumbCanvas.height !== h) {
        __pockThumbCanvas.width = w;
        __pockThumbCanvas.height = h;
    }
    __pockThumbCtx.clearRect(0, 0, w, h);
    __pockThumbCtx.drawImage(bmp, 0, 0);
    bmp.close();
    const data = __pockThumbCtx.getImageData(0, 0, w, h).data;
    const out = new Uint8Array(8 + data.length);
    const dv = new DataView(out.buffer);
    dv.setUint32(0, w, true);
    dv.setUint32(4, h, true);
    for (let i = 0, j = 8; i < data.length; i += 4, j += 4) {
        out[j]     = data[i + 2];
        out[j + 1] = data[i + 1];
        out[j + 2] = data[i];
        out[j + 3] = data[i + 3];
    }
    if (window.__pockPerfDecode) window.__pockPerfDecode(performance.now() - __t0);
    return out;
}
"#)]
    extern "C" {
        #[wasm_bindgen(catch)]
        fn decode_webp_to_bgra(bytes: &[u8]) -> Result<js_sys::Promise, JsValue>;
    }

    pub async fn decode(bytes: Vec<u8>) -> Option<std::sync::Arc<gpui::RenderImage>> {
        let promise = decode_webp_to_bgra(&bytes).ok()?;
        let val = wasm_bindgen_futures::JsFuture::from(promise).await.ok()?;
        let arr = js_sys::Uint8Array::new(&val);
        let raw = arr.to_vec();
        if raw.len() < 8 {
            return None;
        }
        let w = u32::from_le_bytes([raw[0], raw[1], raw[2], raw[3]]);
        let h = u32::from_le_bytes([raw[4], raw[5], raw[6], raw[7]]);
        let pixels = raw[8..].to_vec();
        let img = image::RgbaImage::from_raw(w, h, pixels)?;
        Some(std::sync::Arc::new(gpui::RenderImage::new(
            smallvec::smallvec![image::Frame::new(img)],
        )))
    }
}

#[cfg(not(target_family = "wasm"))]
mod web_thumb_decode {
    pub async fn decode(bytes: Vec<u8>) -> Option<std::sync::Arc<gpui::RenderImage>> {
        let mut rgba = image::load_from_memory_with_format(&bytes, image::ImageFormat::WebP)
            .ok()?
            .into_rgba8();
        for px in rgba.chunks_exact_mut(4) {
            px.swap(0, 2);
        }
        Some(std::sync::Arc::new(gpui::RenderImage::new(
            smallvec::smallvec![image::Frame::new(rgba)],
        )))
    }
}

#[derive(Clone, Copy, Default)]
pub struct PerfTelemetry {
    pub mounted: u32,
    pub total: u32,
    pub cols: u32,
    pub first_row: u32,
    pub last_row: u32,
    pub total_rows: u32,
    pub scroll_y: f32,
    pub scrolling: bool,
    pub view_kind: u8, // 0=other, 1=grid, 2=list
}

#[cfg(target_family = "wasm")]
mod shader_logo_bridge {
    use std::sync::{Arc, Mutex};
    use wasm_bindgen::prelude::*;

    static PICKED_LOGO: Mutex<Option<String>> = Mutex::new(None);

    #[wasm_bindgen(inline_js = r#"
export function shader_compile_js(src) {
    if (!window.__pockShader) return 'Shader engine not initialized';
    return window.__pockShader.compile(src) || '';
}
export function shader_render_js(w, h, timeSec, ar, ag, ab, br, bg, bb, isDark) {
    if (!window.__pockShader) return null;
    const out = window.__pockShader.render(w, h, timeSec, ar, ag, ab, br, bg, bb, isDark);
    return out ? new Uint8Array(out) : null;
}
export function set_favicon_js(url) {
    if (window.__pockSetFavicon) window.__pockSetFavicon(url);
}
export function pick_logo_js(cb) {
    if (window.__pockPickLogo) window.__pockPickLogo(cb);
}
export async function decode_logo_url_js(url) {
    if (!window.__pockDecodeImageUrl) return null;
    return await window.__pockDecodeImageUrl(url);
}
"#)]
    extern "C" {
        fn shader_compile_js(src: &str) -> String;
        fn shader_render_js(
            w: u32, h: u32, time_sec: f32,
            ar: f32, ag: f32, ab: f32,
            br: f32, bg: f32, bb: f32,
            is_dark: bool,
        ) -> Option<js_sys::Uint8Array>;
        fn set_favicon_js(url: &str);
        fn pick_logo_js(cb: &Closure<dyn FnMut(String)>);
        fn decode_logo_url_js(url: &str) -> js_sys::Promise;
    }

    pub fn compile(src: &str) -> Result<(), String> {
        let err = shader_compile_js(src);
        if err.is_empty() { Ok(()) } else { Err(err) }
    }

    pub fn render_frame(
        w: u32, h: u32, time_sec: f32,
        accent: [f32; 3], bg: [f32; 3], is_dark: bool,
    ) -> Option<Arc<gpui::RenderImage>> {
        let arr = shader_render_js(
            w, h, time_sec,
            accent[0], accent[1], accent[2],
            bg[0], bg[1], bg[2],
            is_dark,
        )?;
        let bytes = arr.to_vec();
        let buf = image::RgbaImage::from_raw(w, h, bytes)?;
        Some(Arc::new(gpui::RenderImage::new(
            smallvec::smallvec![image::Frame::new(buf)],
        )))
    }

    pub fn set_favicon(url: &str) {
        set_favicon_js(url);
    }

    pub fn open_logo_picker() {
        let cb = Closure::wrap(Box::new(move |data_url: String| {
            if let Ok(mut guard) = PICKED_LOGO.lock() {
                *guard = Some(data_url);
            }
        }) as Box<dyn FnMut(String)>);
        pick_logo_js(&cb);
        cb.forget();
    }

    pub fn take_picked_logo() -> Option<String> {
        PICKED_LOGO.lock().ok().and_then(|mut g| g.take())
    }

    pub async fn decode_logo_url(url: &str) -> Option<Arc<gpui::RenderImage>> {
        let val = wasm_bindgen_futures::JsFuture::from(decode_logo_url_js(url)).await.ok()?;
        if val.is_null() || val.is_undefined() {
            return None;
        }
        let w = js_sys::Reflect::get(&val, &JsValue::from_str("w")).ok()?.as_f64()? as u32;
        let h = js_sys::Reflect::get(&val, &JsValue::from_str("h")).ok()?.as_f64()? as u32;
        let bgra_val = js_sys::Reflect::get(&val, &JsValue::from_str("bgra")).ok()?;
        let bytes = js_sys::Uint8Array::new(&bgra_val).to_vec();
        let buf = image::RgbaImage::from_raw(w, h, bytes)?;
        Some(Arc::new(gpui::RenderImage::new(
            smallvec::smallvec![image::Frame::new(buf)],
        )))
    }
}

#[cfg(not(target_family = "wasm"))]
mod shader_logo_bridge {
    use std::sync::Arc;
    pub fn compile(src: &str) -> Result<(), String> {
        crate::macos_bridge::shader_compile(src)
    }
    pub fn render_frame(
        w: u32, h: u32, time_sec: f32,
        accent: [f32; 3], bg: [f32; 3], is_dark: bool,
    ) -> Option<Arc<gpui::RenderImage>> {
        crate::macos_bridge::shader_render(w, h, time_sec, accent, bg, is_dark)
    }
    pub fn set_favicon(_url: &str) {}
    pub fn open_logo_picker() {}
    pub fn take_picked_logo() -> Option<String> { None }
    pub async fn decode_logo_url(_url: &str) -> Option<Arc<gpui::RenderImage>> { None }
}

#[cfg(target_family = "wasm")]
mod perf_bridge {
    use wasm_bindgen::prelude::*;

    #[wasm_bindgen(inline_js = r#"
export function perf_is_active() {
    return window.__pockPerfActive === true;
}
export function perf_push_frame(
    renderMs, mounted, total, cols, firstRow, lastRow, totalRows,
    scrollY, scrolling, thumbCached, thumbMax, thumbInflight, thumbQueued,
    viewKind, vpW, vpH
) {
    if (window.__pockPerfPush) {
        window.__pockPerfPush(
            renderMs, mounted, total, cols, firstRow, lastRow, totalRows,
            scrollY, scrolling, thumbCached, thumbMax, thumbInflight, thumbQueued,
            viewKind, vpW, vpH
        );
    }
}
"#)]
    extern "C" {
        fn perf_is_active() -> bool;
        fn perf_push_frame(
            render_ms: f64,
            mounted: u32,
            total: u32,
            cols: u32,
            first_row: u32,
            last_row: u32,
            total_rows: u32,
            scroll_y: f32,
            scrolling: u8,
            thumb_cached: u32,
            thumb_max: u32,
            thumb_inflight: u32,
            thumb_queued: u32,
            view_kind: u8,
            vp_w: f32,
            vp_h: f32,
        );
    }

    #[inline]
    pub fn is_active() -> bool {
        perf_is_active()
    }

    #[inline]
    #[allow(clippy::too_many_arguments)]
    pub fn push_frame(
        render_ms: f64,
        t: &super::PerfTelemetry,
        thumb_cached: usize,
        thumb_max: usize,
        thumb_inflight: usize,
        thumb_queued: usize,
        vp_w: f32,
        vp_h: f32,
    ) {
        perf_push_frame(
            render_ms,
            t.mounted,
            t.total,
            t.cols,
            t.first_row,
            t.last_row,
            t.total_rows,
            t.scroll_y,
            if t.scrolling { 1 } else { 0 },
            thumb_cached as u32,
            thumb_max as u32,
            thumb_inflight as u32,
            thumb_queued as u32,
            t.view_kind,
            vp_w,
            vp_h,
        );
    }
}

#[cfg(not(target_family = "wasm"))]
mod perf_bridge {
    #[inline]
    pub fn is_active() -> bool {
        false
    }

    #[inline]
    #[allow(clippy::too_many_arguments)]
    pub fn push_frame(
        _render_ms: f64,
        _t: &super::PerfTelemetry,
        _thumb_cached: usize,
        _thumb_max: usize,
        _thumb_inflight: usize,
        _thumb_queued: usize,
        _vp_w: f32,
        _vp_h: f32,
    ) {
    }
}

#[derive(Clone)]
pub enum ThumbState {
    Loading,
    Ready(Arc<gpui::RenderImage>),
    Failed,
}

pub fn supports_thumbnail(name: &str, mime: &str) -> bool {
    let lm = mime.to_ascii_lowercase();
    if lm.starts_with("video/") || (lm.starts_with("image/") && lm != "image/svg+xml") || lm == "application/pdf" || lm.starts_with("audio/") {
        return true;
    }
    let ext = name.rsplit_once('.').map(|(_, e)| e.to_ascii_lowercase()).unwrap_or_default();
    matches!(
        ext.as_str(),
        "mp4" | "m4v" | "mkv" | "mov" | "webm" | "avi"
            | "jpg" | "jpeg" | "png" | "webp" | "gif" | "heic" | "heif" | "avif" | "bmp" | "tiff"
            | "pdf" | "usdz" | "mp3" | "m4a" | "m4b" | "flac"
    )
}

pub struct PockApp {
    pub origin: Instant,
    pub api: ApiClient,
    pub focus: FocusHandle,
    pub focus_guard: FocusGuard,
    pub scroll: ScrollHandle,
    pub miller_scroll: ScrollHandle,
    pub miller_col_scrolls: HashMap<String, ScrollHandle>,

    // Auth & boot state
    pub booting: bool,
    pub boot_started_at: Instant,
    pub boot_replay_until: Option<Instant>,
    pub boot_error: Option<String>,
    pub config: Option<Config>,
    pub me: Option<Me>,
    pub dev_users: Vec<User>,
    pub auth_busy: bool,
    pub auth_error: Option<String>,

    // Router & transitions
    pub route: Route,
    pub route_transition: ViewTransition,
    pub nav_indicator_anim: AnimatedFloat,

    // Drive folder browser state
    pub folder_cache: HashMap<String, Arc<Vec<DriveNode>>>,
    pub folder_meta_cache: HashMap<String, Arc<Vec<(DriveItemMeta, SharedString)>>>,
    pub folder_data_rev: u64,
    pub browser_sort: BrowserSortBy,
    pub browser_sort_asc: bool,
    pub browser_group: BrowserGroupBy,
    pub browser_filter_kind: BrowserFilterKind,
    pub browser_filter_starred: bool,
    pub browser_filter_tag: Option<String>,
    pub collapsed_groups: std::collections::HashSet<String>,
    pub collapsed_rev: u64,
    pub browser_plan: Option<Arc<FolderDisplayPlan>>,
    pub find_open: bool,
    pub find_input: Entity<EditableTextState>,
    pub find_match_cursor: usize,
    pub selected_node_ids: std::collections::HashSet<String>,
    pub last_selected_plan_pos: Option<usize>,
    pub scrollbar_dragging: bool,
    pub warming_thumbs: bool,
    pub last_scroll_y: f32,
    pub last_scroll_at: Instant,
    pub thumb_settle_pending: bool,
    pub perf: PerfTelemetry,
    pub folder_next_cursor: HashMap<String, String>,
    pub folder_loading_more: bool,
    pub thumb_cache: HashMap<String, ThumbState>,
    pub thumb_lru: VecDeque<String>,
    pub thumb_queue: VecDeque<(String, String, u8)>,
    pub thumb_inflight: usize,
    pub current_folder_node: Option<DriveNode>,
    pub current_path: Vec<PathSegment>,
    pub selected_node_id: Option<String>,
    pub loading_folder: bool,
    pub folder_mode: usize,
    pub mobile_sidebar_open: bool,
    pub mobile_filters_open: bool,
    pub transfers_tab: usize,
    pub folder_mode_anim: AnimatedFloat,
    pub folder_transition: ViewTransition,
    pub upload_target_folder: Option<String>,

    // Collections, Search, Tags, Activity, Tokens, Admin, Public Share
    pub recent_items: Vec<DriveNode>,
    pub shared_items: Vec<DriveNode>,
    pub trash_items: Vec<DriveNode>,
    pub pinned_items: Vec<PinnedItem>,
    pub plugin_overview: Option<PluginsOverview>,
    pub plugin_quick_actions: Vec<ScopedPluginAction>,
    pub node_plugins_cache: HashMap<String, Vec<ScopedPluginAction>>,
    pub plugin_bind_plugin_id: String,
    pub plugin_bind_recursive: bool,
    pub plugin_bind_scope_input: Entity<EditableTextState>,
    pub plugin_bind_label_input: Entity<EditableTextState>,
    pub plugin_modal_inputs: Vec<Entity<EditableTextState>>,
    pub plugin_modal_bools: HashMap<String, bool>,
    pub active_plugin_runs: Vec<PluginRun>,
    pub seen_plugin_run_ids: std::collections::HashSet<String>,
    pub plugin_runs_seeded: bool,
    pub theme_accent_hex_input: Entity<EditableTextState>,
    pub theme_canvas_hex_input: Entity<EditableTextState>,
    pub theme_surface_hex_input: Entity<EditableTextState>,
    pub appearance_section: usize,
    pub theme_import_input: Entity<EditableTextState>,
    pub brand_name_input: Entity<EditableTextState>,
    pub brand_tagline_input: Entity<EditableTextState>,
    pub brand_logo_input: Entity<EditableTextState>,
    pub custom_logo_url_input: Entity<EditableTextState>,
    pub custom_shader_input: Entity<EditableTextState>,
    pub custom_logo_image: Option<(String, Arc<gpui::RenderImage>)>,
    pub custom_logo_loading: Option<String>,
    pub shader_frame: Option<Arc<gpui::RenderImage>>,
    pub shader_error: Option<String>,
    pub shader_running: bool,
    pub shader_started_at: web_time::Instant,
    pub search_hits: Vec<SearchHit>,
    pub search_busy: bool,
    pub search_semantic: bool,
    pub search_mode: u8,
    pub search_tag: Option<String>,
    pub saved_searches: Vec<SavedSearch>,
    pub tag_facets: Option<TagFacets>,
    pub activity_events: Vec<DriveEvent>,
    pub tokens: Vec<PersonalToken>,
    pub newly_created_token: Option<String>,
    pub admin_overview: Option<AdminOverview>,
    pub admin_users: Vec<User>,
    pub worker_mesh: Option<WorkerMeshOverview>,
    pub worker_mesh_loading: bool,
    pub worker_script_input: Entity<EditableTextState>,
    pub admin_chart_pt: usize,
    pub devices: Vec<Device>,
    pub server_update: Option<SystemUpdateStatus>,
    pub server_update_busy: bool,
    pub server_update_msg: Option<String>,
    pub desktop_update: Option<crate::updater::DesktopUpdateStatus>,
    pub desktop_update_busy: bool,
    pub desktop_update_msg: Option<String>,
    pub settings_tab_anim: AnimatedFloat,
    pub pw_cur_input: Entity<EditableTextState>,
    pub pw_new_input: Entity<EditableTextState>,
    pub pw_confirm_input: Entity<EditableTextState>,
    pub pw_busy: bool,
    pub pw_error: Option<String>,
    pub auth_focused_once: bool,
    pub public_link: Option<PublicLinkInfo>,
    pub public_children: Vec<PublicNode>,
    pub public_path: Vec<(String, String)>,
    pub public_loading: bool,
    pub public_error: Option<String>,
    pub public_scroll: ScrollHandle,
    pub viewer_public_token: Option<String>,

    // Real transfers + Inline <-> Corner TransferDock
    pub transfers: Vec<RealTransfer>,
    pub next_transfer_id: u64,
    pub upload_history: Vec<f32>,
    pub download_history: Vec<f32>,
    pub throughput_history: Vec<f32>,
    pub last_sample_push: Instant,
    pub dropzone_drag_active: bool,
    pub transfer_dock_anim: AnimatedFloat,
    pub dock_expanded: bool,
    pub dock_expand_anim: AnimatedFloat,
    pub dock_dismissed: bool,

    // Inputs
    pub login_id_input: Entity<EditableTextState>,
    pub login_pw_input: Entity<EditableTextState>,
    pub search_input: Entity<EditableTextState>,
    pub palette_input: Entity<EditableTextState>,
    pub palette_tags: Vec<String>,
    pub palette_search_hits: Vec<SearchHit>,
    pub palette_search_semantic: bool,
    pub palette_search_busy: bool,
    pub palette_search_gen: u64,
    pub palette_reveal_anim: AnimatedFloat,
    pub palette_shimmer_running: bool,
    pub cluster_map_data: Option<ClusterMapOut>,
    pub cluster_map_loading: bool,
    pub cluster_map_key: String,
    pub cluster_map_k: Option<usize>,
    pub cluster_map_space: Option<String>,
    pub extensions_overview: Option<ExtensionsOverviewOut>,
    pub extensions_loading: bool,
    pub viewer_enrichment: Option<NodeEnrichmentOut>,
    pub viewer_enrichment_loading: bool,
    pub viewer_enriching: bool,
    pub viewer_similar: Vec<SearchHit>,
    pub viewer_intel_open: bool,
    pub home_api: ApiClient,
    pub saved_servers: Vec<SavedServerProfile>,
    pub active_server_id: Option<String>,
    pub federation_overview: Option<FederationOverviewOut>,
    pub federation_loading: bool,
    pub federation_error: Option<String>,
    pub latest_peer_invite: Option<PeerInviteOut>,
    pub fed_peer_uri_input: Entity<EditableTextState>,
    pub fed_server_name_input: Entity<EditableTextState>,
    pub device_cert: Option<DeviceCertificate>,
    pub local_device_sign_pk: String,
    pub local_device_kem_pk: String,
    pub local_device_id: String,
    pub local_device_kem_sec_b64: String,
    pub p2p_code_input: Entity<EditableTextState>,
    pub p2p_bridge_state: Option<P2PBridgeState>,
    pub invite_inspect: Option<UserInviteInspect>,
    pub invite_user_input: Entity<EditableTextState>,
    pub invite_name_input: Entity<EditableTextState>,
    pub invite_pw_input: Entity<EditableTextState>,
    pub invite_submitting: bool,
    pub mail_provider_choice: String,
    pub mail_from_input: Entity<EditableTextState>,
    pub mail_endpoint_input: Entity<EditableTextState>,
    pub ext_queue: Option<ExtensionQueueOut>,
    pub palette_remote_server_by_node: HashMap<String, String>,
    pub vault_folders: Vec<VaultFolderConfig>,
    pub unlocked_vault_keys: HashMap<String, [u8; 32]>,
    pub vault_pass_input: Entity<EditableTextState>,
    pub passkeys: Vec<PasskeyRecord>,
    pub federated_inbox: Vec<FederatedInboxItem>,
    pub mounted_disks: Vec<crate::disk_mount::MountedDiskState>,
    pub live_os_mounts: Vec<crate::disk_mount::OsMountEntry>,
    pub mount_vol_name_input: Entity<EditableTextState>,
    pub mount_subpath_input: Entity<EditableTextState>,
    pub adm_user_input: Entity<EditableTextState>,
    pub adm_name_input: Entity<EditableTextState>,
    pub adm_pw_input: Entity<EditableTextState>,
    pub adm_role_choice: String,
    pub adm_reset_pw_input: Entity<EditableTextState>,
    pub adm_invite_url: Option<String>,
    pub show_login_pw: bool,
    pub show_admin_pw: bool,
    pub show_account_pw: bool,
    pub passkey_busy: bool,
    pub mount_busy: bool,
    pub mount_busy_msg: Option<String>,
    pub selected_mount_backend: crate::disk_mount::MountBackend,
    pub mount_env: crate::disk_mount::MountEnvironment,
    pub lan_snapshot: crate::lan_drop::LanSnapshot,
    pub nearby_browsers: pock_api::NearbyBrowserState,
    pub drop_param_handled: bool,
    pub sync_snapshot: crate::folder_sync::SyncSnapshot,
    pub photos_items: Vec<DriveNode>,
    pub photos_filter: String,
    pub photos_loading: bool,
    pub storage_insights: Option<pock_api::StorageInsightsOut>,
    pub storage_loading: bool,
    pub storage_busy: bool,
    pub admin_backups: Option<pock_api::AdminBackupsOut>,
    pub backups_busy: bool,
    pub backup_ext_dir_input: Entity<EditableTextState>,
    pub viewer_swipe_start_x: Option<f32>,
    pub lan_fast_path_enabled: bool,
    pub wan_base_url_backup: Option<String>,
    pub admin_busy: bool,
    pub admin_busy_msg: Option<String>,
    pub direct_srv_url_input: Entity<EditableTextState>,
    pub direct_srv_user_input: Entity<EditableTextState>,
    pub direct_srv_pw_input: Entity<EditableTextState>,
    pub cluster_map_selected_cluster: Option<i32>,
    pub cluster_map_hovered_idx: Option<usize>,
    pub modal_text_input: Entity<EditableTextState>,
    pub share_label_input: Entity<EditableTextState>,
    pub share_slug_input: Entity<EditableTextState>,
    pub share_custom_host_input: Entity<EditableTextState>,
    pub share_pw_input: Entity<EditableTextState>,
    pub share_mode: usize,
    pub share_theme_mode: usize,
    pub use_server_theme: bool,
    pub public_search_input: Entity<EditableTextState>,
    pub public_search_query: String,
    pub public_search_results: Vec<PublicNode>,
    pub public_search_busy: bool,
    pub public_search_mode: u8,
    pub public_search_gen: u64,
    pub search_page_gen: u64,
    pub share_links: Vec<ShareLink>,
    pub tag_add_input: Entity<EditableTextState>,
    pub token_name_input: Entity<EditableTextState>,
    pub public_pw_input: Entity<EditableTextState>,

    // Overlays, Inspector, Context Menu, Command Palette, Toasts
    pub modal: Option<ActiveModal>,
    pub modal_anim: AnimatedFloat,
    pub inspector_node: Option<DriveNode>,
    pub inspector_versions: Vec<Version>,
    pub drawer_open: bool,
    pub drawer_anim: AnimatedFloat,
    pub context_menu: Option<(Point<Pixels>, ContextMenuTarget)>,
    pub context_menu_selected: Option<usize>,
    pub context_anim: AnimatedFloat,
    pub palette_open: bool,
    pub palette_anim: AnimatedFloat,
    pub palette_selected: Option<usize>,
    // Modular File Viewer Extension Host
    pub viewer_registry: ViewerRegistry,
    pub disabled_viewers: Vec<String>,
    pub viewer_node: Option<DriveNode>,
    pub viewer_ext_id: Option<String>,
    pub viewer_text: Option<String>,
    pub viewer_loading: bool,
    pub viewer_error: Option<String>,
    pub viewer_anim: AnimatedFloat,
    pub toasts: Vec<ToastItem>,
    pub next_toast_id: u64,
}

impl PockApp {
    pub fn new(window: &mut Window, cx: &mut Context<Self>) -> Self {
        let focus = cx.focus_handle();
        window.focus(&focus, cx);

        let login_id_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let login_pw_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let search_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let palette_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let plugin_bind_scope_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let plugin_bind_label_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let theme_accent_hex_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let theme_canvas_hex_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let theme_surface_hex_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let theme_import_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let brand_name_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let brand_tagline_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let brand_logo_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let saved_cfg_init = cx.theme().config.clone();
        let custom_logo_url_input = cx.new(|cx| {
            let mut st = EditableTextState::new(StringStorage::default(), cx);
            if let Some(ref u) = saved_cfg_init.custom_logo_url {
                st.emplace(u, cx);
            }
            st
        });
        let custom_shader_input = cx.new(|cx| {
            let mut st = EditableTextState::new(StringStorage::default(), cx);
            let glsl = saved_cfg_init
                .custom_shader_glsl
                .as_deref()
                .unwrap_or(ShaderPreset::default_custom_template());
            st.emplace(glsl, cx);
            st
        });
        let plugin_modal_inputs: Vec<Entity<EditableTextState>> = (0..6)
            .map(|_| cx.new(|cx| EditableTextState::new(StringStorage::default(), cx)))
            .collect();
        let find_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let modal_text_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let share_label_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let share_slug_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let share_custom_host_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let public_search_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let fed_peer_uri_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let fed_server_name_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let dev_ident = pock_core::identity::Identity::generate();
        let dev_pub = dev_ident.public();
        let dev_pub_blob = dev_pub.to_blob();
        let local_device_id = format!(
            "dev_{}",
            dev_pub_blob.sign.chars().take(12).collect::<String>()
        );
        let local_device_sign_pk = dev_pub_blob.sign;
        let local_device_kem_pk = dev_pub_blob.kem;
        let local_device_kem_sec_b64 = crate::p2p_crypto::b64url_encode(&dev_ident.kem.to_bytes());
        let p2p_code_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let invite_user_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let invite_name_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let invite_pw_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let mail_from_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let mail_endpoint_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let vault_pass_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let mounted_disks = crate::disk_mount::load_persisted_mounts();
        let live_os_mounts = Vec::new();
        let mount_vol_name_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let mount_subpath_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let adm_user_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let adm_name_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let adm_pw_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let adm_reset_pw_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let direct_srv_url_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let direct_srv_user_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let direct_srv_pw_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let mut saved_servers = crate::browser_bridge::load_saved_servers();
        let home_api = {
            #[cfg(not(target_family = "wasm"))]
            {
                let env_url = std::env::var("POCK_SERVER_URL").ok().filter(|s| !s.trim().is_empty());
                let mut fixed_stale = false;
                for s in saved_servers.iter_mut() {
                    if s.is_home && (s.base_url.is_empty() || s.base_url == "http://127.0.0.1:8080") {
                        s.base_url = env_url.clone().unwrap_or_else(|| "https://drive.harrison-lisa.com".into());
                        fixed_stale = true;
                    }
                }
                if fixed_stale {
                    crate::browser_bridge::save_saved_servers(&saved_servers);
                }
                if let Some(hp) = saved_servers.iter().find(|s| s.is_home) {
                    let base = env_url.unwrap_or_else(|| hp.base_url.clone());
                    ApiClient::with_base_url_and_token(base, hp.token.clone())
                } else {
                    ApiClient::with_base_url(env_url.unwrap_or_else(|| "https://drive.harrison-lisa.com".into()))
                }
            }
            #[cfg(target_family = "wasm")]
            {
                if let Some(remote) = crate::browser_bridge::load_online_server() {
                    let saved_tok = saved_servers
                        .iter()
                        .find(|s| s.is_home && s.base_url.trim_end_matches('/') == remote.trim_end_matches('/'))
                        .and_then(|s| s.token.clone());
                    ApiClient::with_base_url_and_token(remote, saved_tok)
                } else {
                    ApiClient::same_origin()
                }
            }
        };
        let share_pw_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let tag_add_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let token_name_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let public_pw_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let pw_cur_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let pw_new_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let pw_confirm_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let worker_script_input = cx.new(|cx| {
            EditableTextState::new(
                StringStorage::from("return { platform: runtime.platform, hw: runtime.hwVideoAccel, caps: runtime.capabilities.length };"),
                cx,
            )
        });

        for inp in [
            &login_id_input,
            &login_pw_input,
            &search_input,
            &modal_text_input,
            &share_label_input,
            &share_slug_input,
            &share_custom_host_input,
            &public_search_input,
            &fed_peer_uri_input,
            &fed_server_name_input,
            &share_pw_input,
            &tag_add_input,
            &token_name_input,
            &public_pw_input,
            &pw_cur_input,
            &pw_new_input,
            &pw_confirm_input,
            &worker_script_input,
        ] {
            cx.subscribe(inp, |_, _, _: &TextChanged, cx| cx.notify())
                .detach();
            let fh = inp.focus_handle(cx);
            cx.on_focus(&fh, window, |_, _, cx| cx.notify()).detach();
            cx.on_blur(&fh, window, |_, _, cx| cx.notify()).detach();
        }
        cx.subscribe(&palette_input, |this, _, _: &TextChanged, cx| {
            this.on_palette_text_changed(cx);
        })
        .detach();
        cx.subscribe(&find_input, |this, _, _: &TextChanged, cx| {
            this.find_match_cursor = 0;
            this.scroll.set_offset(point(px(0.), px(0.)));
            cx.notify();
        })
        .detach();
        cx.subscribe(&public_search_input, |this, _, _: &TextChanged, cx| {
            if let Route::PublicShare { token } = this.route.clone() {
                this.schedule_public_live_search(token, cx);
            }
        })
        .detach();
        cx.subscribe(&search_input, |this, _, _: &TextChanged, cx| {
            if matches!(this.route, Route::Search { .. }) {
                this.schedule_search_page_live(cx);
            }
        })
        .detach();
        let ffh = find_input.focus_handle(cx);
        cx.on_focus(&ffh, window, |_, _, cx| cx.notify()).detach();
        cx.on_blur(&ffh, window, |_, _, cx| cx.notify()).detach();
        let pfh = palette_input.focus_handle(cx);
        cx.on_focus(&pfh, window, |_, _, cx| cx.notify()).detach();
        cx.on_blur(&pfh, window, |_, _, cx| cx.notify()).detach();

        let initial_route = Route::from_path(&current_pathname());
        let origin = cx.background_executor().now();

        let mut app = Self {
            origin,
            api: home_api.clone(),
            focus,
            focus_guard: FocusGuard::default(),
            scroll: ScrollHandle::new(),
            miller_scroll: ScrollHandle::new(),
            miller_col_scrolls: HashMap::new(),
            booting: true,
            boot_started_at: Instant::now(),
            boot_replay_until: Some(Instant::now() + std::time::Duration::from_millis(1450)),
            boot_error: None,
            config: None,
            me: None,
            dev_users: vec![],
            auth_busy: false,
            auth_error: None,
            route: initial_route.clone(),
            route_transition: ViewTransition::settled(),
            nav_indicator_anim: AnimatedFloat::with_config(0., 0.20, Ease::OutQuint),
            folder_cache: HashMap::new(),
            folder_meta_cache: HashMap::new(),
            folder_data_rev: 1,
            browser_sort: match load_view_prefs().map(|p| p.sort).unwrap_or(0) {
                1 => BrowserSortBy::Date,
                2 => BrowserSortBy::Size,
                3 => BrowserSortBy::Type,
                4 => BrowserSortBy::Tag,
                _ => BrowserSortBy::Name,
            },
            browser_sort_asc: load_view_prefs().map(|p| p.sort_asc).unwrap_or(true),
            browser_group: match load_view_prefs().map(|p| p.group).unwrap_or(0) {
                1 => BrowserGroupBy::Date,
                2 => BrowserGroupBy::Tag,
                3 => BrowserGroupBy::Type,
                4 => BrowserGroupBy::Size,
                _ => BrowserGroupBy::None,
            },
            browser_filter_kind: BrowserFilterKind::All,
            browser_filter_starred: false,
            browser_filter_tag: None,
            collapsed_groups: std::collections::HashSet::new(),
            collapsed_rev: 0,
            browser_plan: None,
            find_open: false,
            find_input,
            find_match_cursor: 0,
            selected_node_ids: std::collections::HashSet::new(),
            last_selected_plan_pos: None,
            scrollbar_dragging: false,
            warming_thumbs: false,
            last_scroll_y: 0.0,
            last_scroll_at: origin,
            thumb_settle_pending: false,
            perf: PerfTelemetry::default(),
            folder_next_cursor: HashMap::new(),
            folder_loading_more: false,
            thumb_cache: HashMap::new(),
            thumb_lru: VecDeque::new(),
            thumb_queue: VecDeque::new(),
            thumb_inflight: 0,
            current_folder_node: None,
            current_path: vec![],
            selected_node_id: None,
            loading_folder: false,
            folder_mode: load_view_prefs().map(|p| p.mode.min(2)).unwrap_or(1),
            mobile_sidebar_open: false,
            mobile_filters_open: false,
            transfers_tab: 0,
            folder_mode_anim: AnimatedFloat::with_config(
                load_view_prefs().map(|p| p.mode.min(2) as f32).unwrap_or(1.),
                0.20,
                Ease::Spring,
            ),
            folder_transition: ViewTransition::settled(),
            upload_target_folder: None,
            recent_items: vec![],
            shared_items: vec![],
            trash_items: vec![],
            pinned_items: vec![],
            plugin_overview: None,
            plugin_quick_actions: vec![],
            node_plugins_cache: HashMap::new(),
            plugin_bind_plugin_id: "pock.media-downloader".into(),
            plugin_bind_recursive: false,
            plugin_bind_scope_input,
            plugin_bind_label_input,
            plugin_modal_inputs,
            plugin_modal_bools: HashMap::new(),
            active_plugin_runs: Vec::new(),
            seen_plugin_run_ids: std::collections::HashSet::new(),
            plugin_runs_seeded: false,
            theme_accent_hex_input,
            theme_canvas_hex_input,
            theme_surface_hex_input,
            appearance_section: 0,
            theme_import_input,
            brand_name_input,
            brand_tagline_input,
            brand_logo_input,
            custom_logo_url_input,
            custom_shader_input,
            custom_logo_image: None,
            custom_logo_loading: None,
            shader_frame: None,
            shader_error: None,
            shader_running: false,
            shader_started_at: web_time::Instant::now(),
            search_hits: vec![],
            search_busy: false,
            search_semantic: false,
            search_mode: 0,
            search_tag: None,
            saved_searches: vec![],
            tag_facets: None,
            activity_events: vec![],
            tokens: vec![],
            newly_created_token: None,
            admin_overview: None,
            admin_users: vec![],
            worker_mesh: None,
            worker_mesh_loading: false,
            worker_script_input,
            admin_chart_pt: 0,
            devices: vec![],
            server_update: None,
            server_update_busy: false,
            server_update_msg: None,
            desktop_update: None,
            desktop_update_busy: false,
            desktop_update_msg: None,
            settings_tab_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            pw_cur_input,
            pw_new_input,
            pw_confirm_input,
            pw_busy: false,
            pw_error: None,
            auth_focused_once: false,
            public_link: None,
            public_children: vec![],
            public_path: vec![],
            public_loading: false,
            public_error: None,
            public_scroll: ScrollHandle::new(),
            viewer_public_token: None,
            transfers: vec![],
            next_transfer_id: 1,
            upload_history: vec![0.; 24],
            download_history: vec![0.; 24],
            throughput_history: vec![0.; 24],
            last_sample_push: origin,
            dropzone_drag_active: false,
            transfer_dock_anim: AnimatedFloat::with_config(0., 0.30, Ease::OutQuint),
            dock_expanded: false,
            dock_expand_anim: AnimatedFloat::with_config(0., 0.22, Ease::OutQuint),
            dock_dismissed: false,
            login_id_input,
            login_pw_input,
            search_input,
            palette_input,
            palette_tags: Vec::new(),
            palette_search_hits: Vec::new(),
            palette_search_semantic: false,
            palette_search_busy: false,
            palette_search_gen: 0,
            palette_reveal_anim: AnimatedFloat::with_config(1., 0.22, Ease::OutCubic),
            palette_shimmer_running: false,
            cluster_map_data: None,
            cluster_map_loading: false,
            cluster_map_key: String::new(),
            cluster_map_k: None,
            cluster_map_space: None,
            extensions_overview: None,
            extensions_loading: false,
            viewer_enrichment: None,
            viewer_enrichment_loading: false,
            viewer_enriching: false,
            viewer_similar: Vec::new(),
            viewer_intel_open: false,
            home_api,
            saved_servers,
            active_server_id: None,
            federation_overview: None,
            federation_loading: false,
            federation_error: None,
            latest_peer_invite: None,
            fed_peer_uri_input,
            fed_server_name_input,
            device_cert: None,
            local_device_sign_pk,
            local_device_kem_pk,
            local_device_id,
            local_device_kem_sec_b64,
            p2p_code_input,
            p2p_bridge_state: None,
            invite_inspect: None,
            invite_user_input,
            invite_name_input,
            invite_pw_input,
            invite_submitting: false,
            mail_provider_choice: String::new(),
            mail_from_input,
            mail_endpoint_input,
            ext_queue: None,
            palette_remote_server_by_node: HashMap::new(),
            vault_folders: Vec::new(),
            unlocked_vault_keys: HashMap::new(),
            vault_pass_input,
            passkeys: Vec::new(),
            federated_inbox: Vec::new(),
            mounted_disks,
            live_os_mounts,
            mount_vol_name_input,
            mount_subpath_input,
            adm_user_input,
            adm_name_input,
            adm_pw_input,
            adm_role_choice: "member".into(),
            adm_reset_pw_input,
            adm_invite_url: None,
            show_login_pw: false,
            show_admin_pw: false,
            show_account_pw: false,
            passkey_busy: false,
            mount_busy: false,
            mount_busy_msg: None,
            selected_mount_backend: crate::disk_mount::MountBackend::Auto,
            mount_env: crate::disk_mount::MountEnvironment::default(),
            lan_snapshot: crate::lan_drop::LanSnapshot::default(),
            nearby_browsers: pock_api::NearbyBrowserState::default(),
            drop_param_handled: false,
            sync_snapshot: crate::folder_sync::snapshot(),
            photos_items: Vec::new(),
            photos_filter: "all".into(),
            photos_loading: false,
            storage_insights: None,
            storage_loading: false,
            storage_busy: false,
            admin_backups: None,
            backups_busy: false,
            backup_ext_dir_input: cx.new(|cx| EditableTextState::new(StringStorage::default(), cx)),
            viewer_swipe_start_x: None,
            lan_fast_path_enabled: false,
            wan_base_url_backup: None,
            admin_busy: false,
            admin_busy_msg: None,
            direct_srv_url_input,
            direct_srv_user_input,
            direct_srv_pw_input,
            cluster_map_selected_cluster: None,
            cluster_map_hovered_idx: None,
            modal_text_input,
            share_label_input,
            share_slug_input,
            share_custom_host_input,
            share_pw_input,
            share_mode: 0,
            share_theme_mode: 0,
            use_server_theme: crate::browser_bridge::load_use_server_theme(),
            public_search_input,
            public_search_query: String::new(),
            public_search_results: Vec::new(),
            public_search_busy: false,
            public_search_mode: 0,
            public_search_gen: 0,
            search_page_gen: 0,
            share_links: vec![],
            tag_add_input,
            token_name_input,
            public_pw_input,
            modal: None,
            modal_anim: AnimatedFloat::with_config(0., 0.19, Ease::OutQuint),
            inspector_node: None,
            inspector_versions: vec![],
            drawer_open: false,
            drawer_anim: AnimatedFloat::with_config(0., 0.21, Ease::OutQuint),
            context_menu: None,
            context_menu_selected: None,
            context_anim: AnimatedFloat::with_config(0., 0.15, Ease::OutCubic),
            palette_open: false,
            palette_anim: AnimatedFloat::with_config(0., 0.18, Ease::OutQuint),
            palette_selected: None,
            viewer_registry: ViewerRegistry::default_registry(),
            disabled_viewers: load_disabled_viewers(),
            viewer_node: None,
            viewer_ext_id: None,
            viewer_text: None,
            viewer_loading: false,
            viewer_error: None,
            viewer_anim: AnimatedFloat::with_config(0., 0.19, Ease::OutQuint),
            toasts: vec![],
            next_toast_id: 1,
        };

        // Start lightweight browser drag/drop event bridge poller
        cx.spawn(async move |weak, cx| loop {
            cx.background_executor()
                .timer(Duration::from_millis(80))
                .await;
            let evs = drain_browser_events();
            let picked_logo = shader_logo_bridge::take_picked_logo();
            if evs.is_empty() && picked_logo.is_none() {
                continue;
            }
            let alive = weak
                .update(cx, |this, cx| {
                    if let Some(data_url) = picked_logo {
                        this.apply_picked_logo(data_url, cx);
                    }
                    for ev in evs {
                        match ev {
                            BrowserEvent::DragState(active) => {
                                if this.dropzone_drag_active != active {
                                    this.dropzone_drag_active = active;
                                    cx.notify();
                                }
                            }
                            BrowserEvent::FilesDropped(files) => {
                                this.dropzone_drag_active = false;
                                this.handle_dropped_files(files, cx);
                            }
                            BrowserEvent::PlayerNext => {
                                this.step_viewer_media(false, cx);
                            }
                            BrowserEvent::PlayerPrev => {
                                this.step_viewer_media(true, cx);
                            }
                            BrowserEvent::PlayerClose => {
                                this.close_viewer(cx);
                            }
                        }
                    }
                })
                .is_ok();
            if !alive {
                break;
            }
        })
        .detach();

        // Live Plugin Runs poller (detects external X/browser-extension downloads & streams live progress + auto-refreshes folder!)
        cx.spawn(async move |weak, cx| loop {
            let (signed_in, api_opt, fast_poll) = weak
                .update(cx, |this, _| {
                    (
                        this.me.is_some(),
                        if this.me.is_some() { Some(this.api.clone()) } else { None },
                        !this.active_plugin_runs.is_empty(),
                    )
                })
                .unwrap_or((false, None, false));
            let wait_ms = if !signed_in { 4000 } else if fast_poll { 950 } else { 2600 };
            cx.background_executor()
                .timer(Duration::from_millis(wait_ms))
                .await;
            let Some(api) = api_opt else { continue };
            let Ok(page) = api.list_plugin_runs(15).await else { continue };
            let alive = weak
                .update(cx, |this, cx| {
                    let mut live: Vec<PluginRun> = Vec::new();
                    let mut newly_done: Vec<PluginRun> = Vec::new();
                    let mut newly_failed: Vec<PluginRun> = Vec::new();

                    for r in page.items {
                        match r.status.as_str() {
                            "queued" | "running" => live.push(r),
                            "done" => {
                                if this.seen_plugin_run_ids.insert(r.id.clone()) && this.plugin_runs_seeded {
                                    newly_done.push(r);
                                }
                            }
                            "failed" => {
                                if this.seen_plugin_run_ids.insert(r.id.clone()) && this.plugin_runs_seeded {
                                    newly_failed.push(r);
                                }
                            }
                            _ => {}
                        }
                    }
                    this.plugin_runs_seeded = true;

                    let changed = this.active_plugin_runs.len() != live.len()
                        || this.active_plugin_runs.iter().zip(live.iter()).any(|(a, b)| {
                            a.id != b.id || a.progress != b.progress || a.stage != b.stage || a.display_name != b.display_name || a.status != b.status
                        });
                    if changed {
                        this.active_plugin_runs = live;
                        cx.notify();
                    }

                    for r in newly_done {
                        if !r.target_node_id.is_empty() {
                            if this.active_folder_id().as_deref() == Some(r.target_node_id.as_str()) {
                                this.fetch_folder(r.target_node_id.clone(), cx);
                            } else {
                                this.folder_cache.remove(&r.target_node_id);
                                this.folder_meta_cache.remove(&r.target_node_id);
                            }
                        }
                        this.fetch_plugins(cx);
                        let msg = if r.created_filename.is_empty() {
                            format!("Saved to {}", r.scope_path)
                        } else {
                            format!("Saved {} to {}", r.created_filename, r.scope_path)
                        };
                        this.push_toast("Download complete", msg, Tone::Success, cx);
                    }

                    for r in newly_failed {
                        let title = if r.display_name.is_empty() { r.action_id.clone() } else { r.display_name.clone() };
                        this.push_toast(
                            format!("{title} failed"),
                            if r.error.is_empty() { "Plugin run failed".into() } else { r.error.clone() },
                            Tone::Danger,
                            cx,
                        );
                    }
                })
                .is_ok();
            if !alive {
                break;
            }
        })
        .detach();

        // Boot: if public share route, load public link; otherwise load config + session!
        if let Route::PublicShare { token } = initial_route {
            app.booting = false;
            app.fetch_public_link(token, cx);
        } else if let Route::AcceptInvite { code } = initial_route {
            app.booting = false;
            app.fetch_invite_inspect(code, cx);
        } else {
            #[cfg(target_family = "wasm")]
            {
                cx.spawn(async move |weak, cx| loop {
                    cx.background_executor()
                        .timer(Duration::from_millis(650))
                        .await;
                    let p2p_now = crate::browser_bridge::p2p_poll_state();
                    let nearby_now = crate::browser_bridge::p2p_poll_nearby();
                    let alive = weak
                        .update(cx, |this, cx| {
                            if this.me.is_some() {
                                crate::browser_bridge::p2p_start_nearby_heartbeat(
                                    this.api.base_url(),
                                    this.api.bearer_token(),
                                );
                            }
                            if !this.drop_param_handled {
                                if let Some(code) = crate::browser_bridge::current_drop_query_param() {
                                    this.drop_param_handled = true;
                                    this.transfers_tab = 1;
                                    this.p2p_code_input = cx.new(|cx| EditableTextState::new(StringStorage::from(code.clone()), cx));
                                    if this.me.is_some() {
                                        this.navigate(Route::Transfers, cx);
                                        this.start_p2p_receive_action(cx);
                                    }
                                }
                            }
                            let p2p_changed = this.p2p_bridge_state.as_ref().map(|x| (x.active, x.bytes_done, x.status.clone(), x.code.clone(), x.error.clone(), x.transport.clone()))
                                != p2p_now.as_ref().map(|x| (x.active, x.bytes_done, x.status.clone(), x.code.clone(), x.error.clone(), x.transport.clone()));
                            let nb_changed = this.nearby_browsers.peers.len() != nearby_now.peers.len()
                                || this.nearby_browsers.offers.len() != nearby_now.offers.len()
                                || this.nearby_browsers.self_name != nearby_now.self_name;
                            this.p2p_bridge_state = p2p_now;
                            this.nearby_browsers = nearby_now;
                            if p2p_changed || nb_changed {
                                cx.notify();
                            }
                        })
                        .is_ok();
                    if !alive {
                        break;
                    }
                })
                .detach();
            }
            #[cfg(not(target_family = "wasm"))]
        {
            crate::lan_drop::start_lan_radar();
            cx.spawn(async move |weak, cx| {
                loop {
                    smol_sleep_ms(1200).await;
                    let snap = crate::lan_drop::poll_snapshot();
                    let sync_snap = crate::folder_sync::snapshot();
                    let keep = weak
                        .update(cx, |this, cx| {
                            if this.me.is_some() {
                                let base = this.api.resolved_base_url();
                                let tok = this.api.bearer_token().unwrap_or_default().to_string();
                                crate::folder_sync::update_sync_auth(base.clone(), tok.clone(), String::new());
                                crate::lan_drop::update_nearby_auth(base, tok);
                            }
                            let changed = this.lan_snapshot.peers.len() != snap.peers.len()
                                || this.lan_snapshot.web_peers.len() != snap.web_peers.len()
                                || this.lan_snapshot.web_offers.len() != snap.web_offers.len()
                                || this.lan_snapshot.incoming_offers.len() != snap.incoming_offers.len()
                                || this.lan_snapshot.transfer.active != snap.transfer.active
                                || this.lan_snapshot.transfer.bytes_done != snap.transfer.bytes_done
                                || this.lan_snapshot.transfer.status != snap.transfer.status
                                || this.lan_snapshot.phone_drop_url != snap.phone_drop_url
                                || this.sync_snapshot.running != sync_snap.running
                                || this.sync_snapshot.pairs.len() != sync_snap.pairs.len()
                                || this.sync_snapshot.menubar_running != sync_snap.menubar_running;
                            this.nearby_browsers.self_id = snap.local_device_id.clone();
                            this.nearby_browsers.self_name = snap.local_device_name.clone();
                            this.nearby_browsers.peers = snap.web_peers.clone();
                            this.nearby_browsers.offers = snap.web_offers.clone();
                            this.lan_snapshot = snap;
                            this.sync_snapshot = sync_snap;
                            if changed {
                                cx.notify();
                            }
                            true
                        })
                        .unwrap_or(false);
                    if !keep {
                        break;
                    }
                }
            })
            .detach();
        }
        app.boot_session(cx);
        }

        app
    }

    pub fn root_id(&self) -> Option<String> {
        self.me.as_ref().map(|m| m.root_id.clone())
    }

    pub fn active_folder_id(&self) -> Option<String> {
        match &self.route {
            Route::Drive {
                folder_id: Some(id),
            } => Some(id.clone()),
            _ => self
                .current_folder_node
                .as_ref()
                .map(|n| n.id.clone())
                .or_else(|| self.root_id()),
        }
    }

    pub fn update_theme(&mut self, mutate: impl FnOnce(&mut ThemeConfig), cx: &mut Context<Self>) {
        let mut next = cx.theme().config.clone();
        mutate(&mut next);
        save_theme(&next);
        self.use_server_theme = false;
        crate::browser_bridge::save_use_server_theme(false);
        cx.set_theme_config(next);
        self.sync_theme_extras(cx);
        cx.notify();
    }

    pub fn has_personal_theme(&self) -> bool {
        load_saved_theme().is_some()
    }

    pub fn has_server_or_share_theme(&self) -> bool {
        let on_share = matches!(self.route, Route::PublicShare { .. });
        if on_share {
            if self.public_link.as_ref().and_then(|l| l.theme.as_ref()).is_some() {
                return true;
            }
        }
        self.config.as_ref().and_then(|c| c.default_theme.as_ref()).is_some()
    }

    pub fn apply_effective_theme(&mut self, cx: &mut Context<Self>) {
        let on_share = matches!(self.route, Route::PublicShare { .. });
        let share_tc: Option<ThemeConfig> = if on_share {
            self.public_link
                .as_ref()
                .and_then(|l| l.theme.as_ref())
                .and_then(|v| serde_json::from_value::<ThemeConfig>(v.clone()).ok())
        } else {
            None
        };
        let server_tc: Option<ThemeConfig> = self
            .config
            .as_ref()
            .and_then(|c| c.default_theme.as_ref())
            .and_then(|v| serde_json::from_value::<ThemeConfig>(v.clone()).ok());
        let client_tc: Option<ThemeConfig> = load_saved_theme();

        let mut tc = if !self.use_server_theme {
            client_tc
                .or(share_tc)
                .or(server_tc)
                .unwrap_or_else(|| cx.theme().config.clone())
        } else {
            share_tc
                .or(server_tc)
                .or(client_tc)
                .unwrap_or_default()
        };

        if let Some(cfg) = &self.config {
            let bname = cfg.brand_name().to_string();
            let blogo = cfg.brand.as_ref().map(|b| b.logo_url.clone()).unwrap_or_default();
            tc.brand_name = bname;
            if !blogo.is_empty() && tc.custom_logo_url.is_none() {
                tc.custom_logo_url = Some(blogo);
                if tc.logo_mark == LogoMark::PockTesseract {
                    tc.logo_mark = LogoMark::Custom;
                }
            }
        }
        cx.set_theme_config(tc);
        self.sync_theme_extras(cx);
        cx.notify();
    }

    pub fn toggle_theme_source_action(&mut self, cx: &mut Context<Self>) {
        self.use_server_theme = !self.use_server_theme;
        crate::browser_bridge::save_use_server_theme(self.use_server_theme);
        self.apply_effective_theme(cx);
        let label = if self.use_server_theme {
            if matches!(self.route, Route::PublicShare { .. }) {
                "Viewing Share / Server style"
            } else {
                "Viewing Server Default style"
            }
        } else {
            "Viewing your personal custom style"
        };
        self.push_toast("Theme source switched", label, Tone::Accent, cx);
    }

    pub fn open_custom_logo_picker(&mut self) {
        shader_logo_bridge::open_logo_picker();
    }

    pub fn apply_picked_logo(&mut self, data_url: String, cx: &mut Context<Self>) {
        self.custom_logo_url_input.update(cx, |st, cx| st.emplace(&data_url, cx));
        self.brand_logo_input.update(cx, |st, cx| st.emplace(&data_url, cx));
        self.update_theme(|c| {
            c.custom_logo_url = Some(data_url);
            c.logo_mark = LogoMark::Custom;
        }, cx);
        self.push_toast("Custom logo uploaded", "Applied to your sidebar, top nav & tab favicon.", Tone::Success, cx);
    }

    pub fn apply_custom_logo_url(&mut self, cx: &mut Context<Self>) {
        let raw = self.custom_logo_url_input.read(cx).as_str().trim().to_string();
        if raw.is_empty() {
            self.update_theme(|c| {
                c.custom_logo_url = None;
                if c.logo_mark == LogoMark::Custom {
                    c.logo_mark = LogoMark::PockTesseract;
                }
            }, cx);
            return;
        }
        self.update_theme(|c| {
            c.custom_logo_url = Some(raw);
            c.logo_mark = LogoMark::Custom;
        }, cx);
        self.push_toast("Custom logo applied", "Loaded custom brand mark.", Tone::Success, cx);
    }

    pub fn apply_custom_shader_glsl(&mut self, cx: &mut Context<Self>) {
        let glsl = self.custom_shader_input.read(cx).as_str().to_string();
        if glsl.trim().is_empty() {
            self.push_toast("Empty shader", "Paste a GLSL mainImage() fragment shader first.", Tone::Warning, cx);
            return;
        }
        match shader_logo_bridge::compile(&glsl) {
            Ok(()) => {
                self.shader_error = None;
                self.update_theme(|c| {
                    c.custom_shader_glsl = Some(glsl);
                    c.backdrop = CanvasBackdrop::Shader;
                    c.shader_preset = ShaderPreset::CustomGlsl;
                }, cx);
                self.push_toast("Custom GLSL compiled", "Live WebGL2 shader running behind workspace.", Tone::Success, cx);
            }
            Err(err) => {
                self.shader_error = Some(err.clone());
                self.push_toast("GLSL compile error", err, Tone::Danger, cx);
                cx.notify();
            }
        }
    }

    pub fn reset_custom_shader_template(&mut self, cx: &mut Context<Self>) {
        let tpl = ShaderPreset::default_custom_template().to_string();
        self.custom_shader_input.update(cx, |st, cx| st.emplace(&tpl, cx));
        self.shader_error = None;
        self.update_theme(|c| {
            c.custom_shader_glsl = Some(tpl);
            c.backdrop = CanvasBackdrop::Shader;
            c.shader_preset = ShaderPreset::CustomGlsl;
        }, cx);
    }

    pub fn effective_logo_url(&self, theme: &Theme) -> Option<String> {
        if let Some(ref u) = theme.config.custom_logo_url {
            if !u.trim().is_empty() {
                return Some(u.trim().to_string());
            }
        }
        if let Some(ref cfg) = self.config {
            if let Some(ref b) = cfg.brand {
                if !b.logo_url.trim().is_empty() {
                    return Some(b.logo_url.trim().to_string());
                }
            }
        }
        None
    }

    pub fn render_brand_logo(&self, size: f32, cx: &App) -> Div {
        let theme = cx.theme();
        let brand_name = self
            .config
            .as_ref()
            .map(|c| c.brand_name().to_string())
            .unwrap_or_else(|| theme.config.brand_name.clone());
        let custom_img = self.effective_logo_url(theme).and_then(|url| {
            self.custom_logo_image
                .as_ref()
                .filter(|(cached_url, _)| cached_url == &url)
                .map(|(_, img)| img.clone())
        });
        let mark = if custom_img.is_some()
            && theme.config.logo_mark == LogoMark::PockTesseract
            && self.config.as_ref().and_then(|c| c.brand.as_ref()).map(|b| !b.logo_url.trim().is_empty()).unwrap_or(false)
        {
            LogoMark::Custom
        } else {
            theme.config.logo_mark
        };
        render_brand_mark(mark, theme.config.logo_shape, size, &brand_name, custom_img, theme)
    }

    fn render_shader_once(&mut self, cx: &mut Context<Self>) {
        let theme = cx.theme().clone();
        if theme.config.backdrop != CanvasBackdrop::Shader {
            return;
        }
        let glsl = match theme.config.shader_preset {
            ShaderPreset::CustomGlsl => theme
                .config
                .custom_shader_glsl
                .as_deref()
                .unwrap_or(ShaderPreset::default_custom_template()),
            other => other.glsl_source(),
        };
        if let Err(err) = shader_logo_bridge::compile(glsl) {
            self.shader_error = Some(err);
            return;
        }
        self.shader_error = None;
        let t = if theme.config.motion == MotionProfile::Reduced {
            3.2
        } else {
            self.shader_started_at.elapsed().as_secs_f32()
        };
        let accent = hsla_to_rgb_f32(theme.accent);
        let bg = hsla_to_rgb_f32(theme.bg_canvas);
        if let Some(frame) = shader_logo_bridge::render_frame(400, 225, t, accent, bg, theme.is_dark) {
            if let Some(prev) = self.shader_frame.replace(frame) {
                cx.drop_image(prev, None);
            }
        }
    }

    pub fn sync_theme_extras(&mut self, cx: &mut Context<Self>) {
        let theme = cx.theme().clone();

        // 1. Custom logo async decode + live browser favicon
        if let Some(url) = self.effective_logo_url(&theme) {
            shader_logo_bridge::set_favicon(&url);
            let already_loaded = self
                .custom_logo_image
                .as_ref()
                .map(|(u, _)| u == &url)
                .unwrap_or(false);
            let already_loading = self.custom_logo_loading.as_deref() == Some(url.as_str());
            if !already_loaded && !already_loading {
                self.custom_logo_loading = Some(url.clone());
                cx.spawn(async move |weak, cx| {
                    let decoded = shader_logo_bridge::decode_logo_url(&url).await;
                    let _ = weak.update(cx, |this, cx| {
                        if this.custom_logo_loading.as_deref() == Some(url.as_str()) {
                            this.custom_logo_loading = None;
                        }
                        if let Some(img) = decoded {
                            if let Some((_, prev)) = this.custom_logo_image.replace((url, img)) {
                                cx.drop_image(prev, None);
                            }
                            cx.notify();
                        }
                    });
                })
                .detach();
            }
        } else {
            shader_logo_bridge::set_favicon("");
        }

        // 2. Live WebGL2 GLSL shader backdrop loop
        if theme.config.backdrop == CanvasBackdrop::Shader {
            self.render_shader_once(cx);
            if !self.shader_running && theme.config.motion != MotionProfile::Reduced {
                self.shader_running = true;
                cx.spawn(async move |weak, cx| loop {
                    cx.background_executor()
                        .timer(Duration::from_millis(55))
                        .await;
                    let keep_going = weak
                        .update(cx, |this, cx| {
                            let cfg = &cx.theme().config;
                            if cfg.backdrop != CanvasBackdrop::Shader || cfg.motion == MotionProfile::Reduced {
                                this.shader_running = false;
                                return false;
                            }
                            this.render_shader_once(cx);
                            cx.notify();
                            true
                        })
                        .unwrap_or(false);
                    if !keep_going {
                        break;
                    }
                })
                .detach();
            }
        } else {
            self.shader_running = false;
            self.shader_error = None;
            if let Some(prev) = self.shader_frame.take() {
                cx.drop_image(prev, None);
            }
        }
    }

    pub fn apply_custom_accent_hex(&mut self, cx: &mut Context<Self>) {
        let raw = self.theme_accent_hex_input.read(cx).as_str().trim().to_string();
        if raw.is_empty() {
            self.update_theme(|c| c.custom_accent_hex = None, cx);
            return;
        }
        if let Some(v) = parse_hex_rgb(&raw) {
            let norm = format_hex_rgb(v);
            self.theme_accent_hex_input.update(cx, |st, cx| st.emplace(&norm, cx));
            self.update_theme(|c| c.custom_accent_hex = Some(norm.clone()), cx);
            self.push_toast("Custom accent applied", norm, Tone::Success, cx);
        } else {
            self.push_toast("Invalid hex color", "Use #RRGGBB format (e.g. #FF2E93).", Tone::Warning, cx);
        }
    }

    pub fn apply_custom_canvas_hex(&mut self, cx: &mut Context<Self>) {
        let raw = self.theme_canvas_hex_input.read(cx).as_str().trim().to_string();
        if raw.is_empty() {
            self.update_theme(|c| c.custom_canvas_hex = None, cx);
            return;
        }
        if let Some(v) = parse_hex_rgb(&raw) {
            let norm = format_hex_rgb(v);
            self.theme_canvas_hex_input.update(cx, |st, cx| st.emplace(&norm, cx));
            self.update_theme(|c| c.custom_canvas_hex = Some(norm.clone()), cx);
            self.push_toast("Custom canvas applied", norm, Tone::Success, cx);
        } else {
            self.push_toast("Invalid hex color", "Use #RRGGBB format (e.g. #0C111B).", Tone::Warning, cx);
        }
    }

    pub fn apply_custom_surface_hex(&mut self, cx: &mut Context<Self>) {
        let raw = self.theme_surface_hex_input.read(cx).as_str().trim().to_string();
        if raw.is_empty() {
            self.update_theme(|c| c.custom_surface_hex = None, cx);
            return;
        }
        if let Some(v) = parse_hex_rgb(&raw) {
            let norm = format_hex_rgb(v);
            self.theme_surface_hex_input.update(cx, |st, cx| st.emplace(&norm, cx));
            self.update_theme(|c| c.custom_surface_hex = Some(norm.clone()), cx);
            self.push_toast("Custom surface applied", norm, Tone::Success, cx);
        } else {
            self.push_toast("Invalid hex color", "Use #RRGGBB format (e.g. #0E0E12).", Tone::Warning, cx);
        }
    }

    pub fn copy_theme_json(&mut self, cx: &mut Context<Self>) {
        let json = cx.theme().config.to_pretty_json();
        copy_to_clipboard(&json);
        self.push_toast("Theme JSON copied", "Share or paste this JSON pack in Appearance.", Tone::Success, cx);
    }

    pub fn import_theme_json(&mut self, cx: &mut Context<Self>) {
        let raw = self.theme_import_input.read(cx).as_str().trim().to_string();
        if raw.is_empty() {
            self.push_toast("Empty input", "Paste a ThemeConfig JSON pack first.", Tone::Warning, cx);
            return;
        }
        match ThemeConfig::from_json(&raw) {
            Ok(mut cfg) => {
                cfg.brand_name = cx.theme().config.brand_name.clone();
                if let Some(ah) = cfg.custom_accent_hex.clone() {
                    self.theme_accent_hex_input.update(cx, |st, cx| st.emplace(&ah, cx));
                }
                if let Some(ch) = cfg.custom_canvas_hex.clone() {
                    self.theme_canvas_hex_input.update(cx, |st, cx| st.emplace(&ch, cx));
                }
                save_theme(&cfg);
                cx.set_theme_config(cfg);
                self.theme_import_input.update(cx, |st, cx| st.emplace("", cx));
                self.push_toast("Theme pack imported", "Your custom theme is now active.", Tone::Success, cx);
                cx.notify();
            }
            Err(e) => {
                self.push_toast("Import failed", e, Tone::Danger, cx);
            }
        }
    }

    pub fn reset_personal_theme(&mut self, cx: &mut Context<Self>) {
        clear_saved_theme();
        let mut base = self
            .config
            .as_ref()
            .and_then(|c| c.default_theme.as_ref())
            .and_then(|v| serde_json::from_value::<ThemeConfig>(v.clone()).ok())
            .unwrap_or_default();
        if let Some(c) = &self.config {
            base.brand_name = c.brand_name().to_string();
        }
        self.theme_accent_hex_input.update(cx, |st, cx| st.emplace("", cx));
        self.theme_canvas_hex_input.update(cx, |st, cx| st.emplace("", cx));
        cx.set_theme_config(base);
        self.push_toast("Theme reset", "Restored workspace default theme.", Tone::Neutral, cx);
        cx.notify();
    }

    pub fn submit_workspace_branding(&mut self, publish_theme: bool, cx: &mut Context<Self>) {
        let name = self.brand_name_input.read(cx).as_str().trim().to_string();
        let tagline = self.brand_tagline_input.read(cx).as_str().trim().to_string();
        let logo_url = self.brand_logo_input.read(cx).as_str().trim().to_string();
        let default_theme = if publish_theme {
            serde_json::to_value(&cx.theme().config).ok()
        } else {
            None
        };
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            match api.update_branding(&name, &tagline, &logo_url, default_theme).await {
                Ok(_) => {
                    let cfg_res = api.config().await;
                    let _ = weak.update(cx, |this, cx| {
                        if let Ok(cfg) = cfg_res {
                            let bname = cfg.brand_name().to_string();
                            set_document_title(&bname);
                            let mut tc = cx.theme().config.clone();
                            tc.brand_name = bname;
                            cx.set_theme_config(tc);
                            this.config = Some(cfg);
                        }
                        this.push_toast(
                            if publish_theme {
                                "Workspace default theme published"
                            } else {
                                "Workspace branding saved"
                            },
                            "Live for all users and public share links.",
                            Tone::Success,
                            cx,
                        );
                        cx.notify();
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Branding update failed", e.message, Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn push_toast(
        &mut self,
        title: impl Into<SharedString>,
        body: impl Into<SharedString>,
        tone: Tone,
        cx: &mut Context<Self>,
    ) {
        let id = self.next_toast_id;
        self.next_toast_id += 1;
        let mut enter = AnimatedFloat::with_config(0., 0.21, Ease::OutCubic);
        enter.set_target(1., cx);
        self.toasts.push(ToastItem {
            id,
            title: title.into(),
            body: body.into(),
            tone,
            enter,
        });
        if self.toasts.len() > 3 {
            self.toasts.remove(0);
        }
        cx.spawn(async move |weak, cx| {
            cx.background_executor().timer(Duration::from_millis(4200)).await;
            let _ = weak.update(cx, |this, cx| {
                this.dismiss_toast(id, cx);
            });
        })
        .detach();
        cx.notify();
    }

    pub fn dismiss_toast(&mut self, id: u64, cx: &mut Context<Self>) {
        self.toasts.retain(|t| t.id != id);
        cx.notify();
    }

    // ---- Session & Auth ----

    pub fn replay_boot_sequence(&mut self, cx: &mut Context<Self>) {
        self.boot_started_at = Instant::now();
        self.boot_replay_until = Some(Instant::now() + std::time::Duration::from_millis(2100));
        cx.notify();
    }

    pub fn boot_session(&mut self, cx: &mut Context<Self>) {
        self.booting = true;
        self.boot_error = None;
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let cfg_res = api.config().await;
            let me_res = api.me().await;
            let _ = weak.update(cx, |this, cx| {
                this.booting = false;
                match cfg_res {
                    Ok(cfg) => {
                        let bname = cfg.brand_name().to_string();
                        let btag = cfg.brand.as_ref().map(|b| b.tagline.clone()).unwrap_or_default();
                        let blogo = cfg.brand.as_ref().map(|b| b.logo_url.clone()).unwrap_or_default();
                        set_document_title(&bname);
                        this.brand_name_input.update(cx, |st, cx| st.emplace(&bname, cx));
                        this.brand_tagline_input.update(cx, |st, cx| st.emplace(&btag, cx));
                        this.brand_logo_input.update(cx, |st, cx| st.emplace(&blogo, cx));
                        let mut tc = if load_saved_theme().is_none() {
                            cfg.default_theme
                                .as_ref()
                                .and_then(|v| serde_json::from_value::<ThemeConfig>(v.clone()).ok())
                                .unwrap_or_else(|| cx.theme().config.clone())
                        } else {
                            cx.theme().config.clone()
                        };
                        tc.brand_name = bname;
                        if let Some(ah) = tc.custom_accent_hex.clone() {
                            this.theme_accent_hex_input.update(cx, |st, cx| st.emplace(&ah, cx));
                        }
                        if let Some(ch) = tc.custom_canvas_hex.clone() {
                            this.theme_canvas_hex_input.update(cx, |st, cx| st.emplace(&ch, cx));
                        }
                        if !blogo.is_empty() && tc.custom_logo_url.is_none() {
                            tc.custom_logo_url = Some(blogo.clone());
                            if tc.logo_mark == LogoMark::PockTesseract {
                                tc.logo_mark = LogoMark::Custom;
                            }
                        }
                        if let Some(ref cl) = tc.custom_logo_url {
                            this.custom_logo_url_input.update(cx, |st, cx| st.emplace(cl, cx));
                        }
                        if let Some(ref cg) = tc.custom_shader_glsl {
                            this.custom_shader_input.update(cx, |st, cx| st.emplace(cg, cx));
                        }
                        cx.set_theme_config(tc);
                        let is_dev = cfg.auth_mode == "dev";
                        let host_tok = cfg.host_share_token.clone();
                        this.config = Some(cfg);
                        if let Some(htok) = host_tok {
                            if matches!(this.route, Route::Drive { folder_id: None }) {
                                this.route = Route::PublicShare { token: htok.clone() };
                                this.fetch_public_link(htok, cx);
                            }
                        }
                        this.apply_effective_theme(cx);
                        if is_dev {
                            this.fetch_dev_users(cx);
                        }
                    }
                    Err(e) => {
                        this.boot_error = Some(e.to_string());
                        cx.notify();
                        return;
                    }
                }
                match me_res {
                    Ok(me) => {
                        this.me = Some(me);
                        this.on_authenticated(cx);
                    }
                    Err(e) if e.is_unauthorized() => {
                        this.me = None;
                    }
                    Err(e) => {
                        this.boot_error = Some(e.to_string());
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    fn fetch_dev_users(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(users) = api.dev_users().await {
                let _ = weak.update(cx, |this, cx| {
                    this.dev_users = users;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn submit_local_login(&mut self, cx: &mut Context<Self>) {
        let identifier = self.login_id_input.read(cx).as_str().trim().to_string();
        let password = self.login_pw_input.read(cx).as_str().to_string();
        if identifier.is_empty() || password.is_empty() {
            self.auth_error = Some("Enter both username/email and password.".into());
            cx.notify();
            return;
        }
        self.auth_busy = true;
        self.auth_error = None;
        cx.notify();
        let api = self.api.clone();
        let use_token = crate::disk_mount::is_native_desktop() || !api.base_url().is_empty();
        cx.spawn(async move |weak, cx| {
            let (res, issued_tok, srv_doc) = if use_token {
                match api.login_with_token(&identifier, &password).await {
                    Ok(out) => (Ok(()), Some(out.token), out.server),
                    Err(e) => (Err(e), None, None),
                }
            } else {
                (api.local_login(&identifier, &password).await, None, None)
            };
            let authed_api = if let Some(ref tok) = issued_tok {
                api.clone().with_bearer_token(tok.clone())
            } else {
                api.clone()
            };
            let me_res = if res.is_ok() {
                Some(authed_api.me().await)
            } else {
                None
            };
            if let Some(ref tok) = issued_tok {
                let _ = weak.update(cx, |this, _| {
                    this.api = authed_api.clone();
                    if this.active_server_id.is_none() {
                        this.home_api = authed_api.clone();
                        let sid = srv_doc.as_ref().map(|d| d.server_id.clone()).filter(|s| !s.is_empty()).unwrap_or_else(|| "home".into());
                        let dname = srv_doc.as_ref().map(|d| d.display_name.clone()).filter(|s| !s.is_empty()).unwrap_or_else(|| "Home Drive".into());
                        let spk = srv_doc.as_ref().map(|d| d.sign_pubkey.clone()).unwrap_or_default();
                        this.saved_servers.retain(|s| !s.is_home);
                        this.saved_servers.insert(0, SavedServerProfile {
                            server_id: sid,
                            display_name: dname,
                            base_url: authed_api.base_url().to_string(),
                            token: Some(tok.clone()),
                            sign_pubkey: spk,
                            user_handle: identifier.clone(),
                            is_home: true,
                            federated_from: None,
                        });
                        crate::browser_bridge::save_saved_servers(&this.saved_servers);
                    }
                });
            }
            let _ = weak.update(cx, |this, cx| {
                this.auth_busy = false;
                match res {
                    Ok(()) => {
                        if let Some(Ok(me)) = me_res {
                            this.login_pw_input.update(cx, |st, cx| st.emplace("", cx));
                            this.me = Some(me);
                            this.on_authenticated(cx);
                        } else {
                            this.auth_error = Some("Signed in, but failed to load profile.".into());
                        }
                    }
                    Err(e) => {
                        this.auth_error = Some(e.to_string());
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn submit_dev_login(&mut self, user_id: String, cx: &mut Context<Self>) {
        self.auth_busy = true;
        self.auth_error = None;
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.dev_login(&user_id).await;
            let me_res = if res.is_ok() {
                Some(api.me().await)
            } else {
                None
            };
            let _ = weak.update(cx, |this, cx| {
                this.auth_busy = false;
                if let (Ok(()), Some(Ok(me))) = (res, me_res) {
                    this.me = Some(me);
                    this.on_authenticated(cx);
                } else {
                    this.auth_error = Some("Dev sign-in failed.".into());
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn sign_out(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        self.me = None;
        if crate::disk_mount::is_native_desktop() || !self.api.base_url().is_empty() {
            let base = self.api.resolved_base_url();
            let cleared = ApiClient::with_base_url(base);
            self.api = cleared.clone();
            if self.active_server_id.is_none() {
                self.home_api = cleared;
                for s in self.saved_servers.iter_mut() {
                    if s.is_home {
                        s.token = None;
                    }
                }
                crate::browser_bridge::save_saved_servers(&self.saved_servers);
            }
            crate::lan_drop::update_nearby_auth(String::new(), String::new());
        }
        self.folder_cache.clear();
        self.folder_meta_cache.clear();
        self.browser_plan = None;
        self.folder_data_rev = self.folder_data_rev.wrapping_add(1);
        self.drawer_open = false;
        self.modal = None;
        cx.notify();
        cx.spawn(async move |_, _| {
            let _ = api.logout().await;
        })
        .detach();
    }

    fn on_authenticated(&mut self, cx: &mut Context<Self>) {
        let route = self.route.clone();
        let base = self.api.resolved_base_url();
        let tok = self.api.bearer_token().unwrap_or_default().to_string();
        crate::lan_drop::update_nearby_auth(base.clone(), tok.clone());
        crate::folder_sync::update_sync_auth(base, tok, String::new());
        self.enroll_native_touch_id_if_desktop(cx);
        self.sync_nav_indicator(cx);
        self.load_route_data(&route, cx);
        self.fetch_pins(cx);
        self.fetch_plugins(cx);
    }

    // ---- Navigation & Route Loading ----

    pub fn visible_nav_tabs(&self, theme: &Theme) -> Vec<NavTab> {
        NavTab::PRIMARY
            .iter()
            .copied()
            .filter(|t| !theme.config.is_nav_tab_hidden(t.slug()))
            .collect()
    }

    fn sync_nav_indicator(&mut self, cx: &mut Context<Self>) {
        let theme = cx.theme().clone();
        let tabs = self.visible_nav_tabs(&theme);
        if let Some(tab) = self.route.nav_tab() {
            if let Some(idx) = tabs.iter().position(|&t| t == tab) {
                self.nav_indicator_anim.set_target(idx as f32, cx);
            }
        }
        if let Route::Settings { tab } = self.route {
            let is_admin = self
                .me
                .as_ref()
                .map(|m| m.user.is_admin())
                .unwrap_or(false);
            let tabs = SettingsTab::tabs(is_admin);
            if let Some(idx) = tabs.iter().position(|&t| t == tab) {
                self.settings_tab_anim.set_target(idx as f32, cx);
            }
        }
    }

    pub fn sync_transfer_dock(&mut self, cx: &mut Context<Self>) {
        let on_transfers = matches!(self.route, Route::Transfers);
        let show_corner = !on_transfers && !self.transfers.is_empty() && !self.dock_dismissed;
        self.transfer_dock_anim
            .set_target(if show_corner { 1. } else { 0. }, cx);
        if on_transfers && self.dock_expanded {
            self.dock_expanded = false;
            self.dock_expand_anim.set_target(0., cx);
        }
    }

    pub fn navigate(&mut self, next: Route, cx: &mut Context<Self>) {
        self.mobile_sidebar_open = false;
        if self.route == next {
            return;
        }
        push_pathname(&next.to_path());
        self.route = next.clone();
        self.route_transition.trigger(TransitionKind::Section, cx);
        self.scroll.set_offset(point(px(0.), px(0.)));
        self.context_menu = None;
        self.sync_nav_indicator(cx);
        self.sync_transfer_dock(cx);
        self.apply_effective_theme(cx);
        self.load_route_data(&next, cx);
        cx.notify();
    }

    pub fn open_folder(&mut self, folder_id: String, kind: TransitionKind, cx: &mut Context<Self>) {
        self.mobile_sidebar_open = false;
        self.scroll.set_offset(point(px(0.), px(0.)));
        self.browser_filter_kind = BrowserFilterKind::All;
        self.browser_filter_starred = false;
        self.browser_filter_tag = None;
        self.collapsed_groups.clear();
        self.collapsed_rev = self.collapsed_rev.wrapping_add(1);
        self.find_match_cursor = 0;
        self.selected_node_ids.clear();
        self.last_selected_plan_pos = None;
        if self.find_open {
            self.find_open = false;
            self.find_input.update(cx, |s, cx| s.emplace("", cx));
        }
        let next = Route::Drive {
            folder_id: Some(folder_id.clone()),
        };
        push_pathname(&next.to_path());
        self.route = next;
        self.folder_transition.trigger(kind, cx);
        self.context_menu = None;
        self.sync_nav_indicator(cx);
        self.sync_transfer_dock(cx);
        self.fetch_folder(folder_id, cx);
        cx.notify();
    }

    fn load_route_data(&mut self, route: &Route, cx: &mut Context<Self>) {
        match route {
            Route::Drive { folder_id } => {
                if let Some(fid) = folder_id.clone().or_else(|| self.root_id()) {
                    self.fetch_folder(fid, cx);
                }
            }
            Route::Photos => self.fetch_photos(cx),
            Route::Recent => self.fetch_recent(cx),
            Route::Shared => self.fetch_shared(cx),
            Route::Trash => self.fetch_trash(cx),
            Route::Search { .. } => {
                self.fetch_saved_searches(cx);
                self.run_search(cx);
            }
            Route::Tags => self.fetch_tag_facets(cx),
            Route::Activity => self.fetch_activity(cx),
            Route::Settings { tab } => match tab {
                SettingsTab::Account => {
                self.fetch_devices(cx);
                if self.server_update.is_none() && !self.server_update_busy {
                    self.check_updates(false, cx);
                }
            }
                SettingsTab::Tokens => self.fetch_tokens(cx),
                SettingsTab::Storage => {
                    self.fetch_storage_insights(cx);
                    self.fetch_admin_backups(cx);
                }
                SettingsTab::Admin => self.fetch_admin(cx),
                SettingsTab::Workers => self.fetch_workers(cx),
                SettingsTab::Plugins => self.fetch_plugins(cx),
                SettingsTab::Federation => self.fetch_federation_overview(cx),
                SettingsTab::Mounts => self.refresh_live_mounts_action(cx),
                SettingsTab::Appearance | SettingsTab::Extensions => {}
            },
            Route::PublicShare { token } => self.fetch_public_link(token.clone(), cx),
            Route::AcceptInvite { code } => self.fetch_invite_inspect(code.clone(), cx),
            Route::Transfers => {
                self.p2p_bridge_state = crate::browser_bridge::p2p_poll_state();
                self.fetch_v3_federation_state(cx);
            }
        }
    }

    pub fn fetch_folder(&mut self, folder_id: String, cx: &mut Context<Self>) {
        self.loading_folder = true;
        self.fetch_node_plugins(folder_id.clone(), cx);
        let api = self.api.clone();
        let root_id = self.root_id().unwrap_or_default();
        cx.spawn(async move |weak, cx| {
            let node_res = api.node(&folder_id).await;
            let children_res = api.children_page(&folder_id, None, 1000).await;
            let mut next_cur: Option<String> = None;
            let mut loaded_count: usize = 0;
            let _ = weak.update(cx, |this, cx| {
                this.loading_folder = false;
                if let Ok(nwp) = node_res {
                    this.current_folder_node = Some(nwp.node);
                    this.current_path = nwp.path;
                }
                match children_res {
                    Ok(page) => {
                        loaded_count = page.items.len();
                        next_cur = page.next_cursor.filter(|s| !s.is_empty());
                        if let Some(nc) = &next_cur {
                            this.folder_next_cursor.insert(folder_id.clone(), nc.clone());
                        } else {
                            this.folder_next_cursor.remove(&folder_id);
                        }
                        this.set_folder_items(folder_id.clone(), page.items);
                        this.clear_pending_thumb_queue();
                    }
                    Err(e) if e.is_unauthorized() => {
                        this.me = None;
                    }
                    Err(e) => {
                        this.push_toast("Load failed", e.to_string(), Tone::Danger, cx);
                    }
                }
                if this.folder_mode == 2 {
                    this.ensure_miller_chain_loaded(cx);
                } else if !root_id.is_empty() && !this.folder_cache.contains_key(&root_id) {
                    this.prefetch_folder_children(root_id, cx);
                }
                cx.notify();
            });

            // Stream remaining pages in background (up to 25,000 items) so full libraries
            // like 5,233 memes load seamlessly into the O(1) virtualized scroller.
            const AUTO_LOAD_CAP: usize = 25_000;
            while let Some(cur) = next_cur.take() {
                if loaded_count >= AUTO_LOAD_CAP {
                    break;
                }
                match api.children_page(&folder_id, Some(&cur), 2000).await {
                    Ok(page) => {
                        loaded_count += page.items.len();
                        let nc = page.next_cursor.filter(|s| !s.is_empty());
                        let mut still_active = false;
                        let _ = weak.update(cx, |this, cx| {
                            still_active = this.active_folder_id().as_deref() == Some(folder_id.as_str());
                            if let Some(c2) = &nc {
                                this.folder_next_cursor.insert(folder_id.clone(), c2.clone());
                            } else {
                                this.folder_next_cursor.remove(&folder_id);
                            }
                            this.extend_folder_items(&folder_id, page.items);
                            cx.notify();
                        });
                        if !still_active {
                            break;
                        }
                        next_cur = nc;
                    }
                    Err(_) => break,
                }
            }
        })
        .detach();
    }

    pub fn thumbnail_image(&self, node_id: &str) -> Option<Arc<gpui::RenderImage>> {
        match self.thumb_cache.get(node_id) {
            Some(ThumbState::Ready(img)) => Some(img.clone()),
            _ => None,
        }
    }

    pub fn load_more_folder(&mut self, folder_id: String, cx: &mut Context<Self>) {
        if self.folder_loading_more {
            return;
        }
        let Some(cursor) = self.folder_next_cursor.get(&folder_id).cloned() else {
            return;
        };
        self.folder_loading_more = true;
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.children_page(&folder_id, Some(&cursor), 200).await;
            let _ = weak.update(cx, |this, cx| {
                this.folder_loading_more = false;
                match res {
                    Ok(page) => {
                        if let Some(nc) = page.next_cursor.filter(|s| !s.is_empty()) {
                            this.folder_next_cursor.insert(folder_id.clone(), nc);
                        } else {
                            this.folder_next_cursor.remove(&folder_id);
                        }
                        let new_items = page.items.clone();
                        this.extend_folder_items(&folder_id, page.items);
                        this.queue_drive_thumbnails(&new_items, false, cx);
                    }
                    Err(e) => {
                        this.push_toast("Load more failed", e.to_string(), Tone::Danger, cx);
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn set_folder_items(&mut self, folder_id: String, items: Vec<DriveNode>) {
        let metas: Vec<(DriveItemMeta, SharedString)> = items
            .iter()
            .map(|n| {
                let m = views::node_to_meta(n);
                let sub = SharedString::from(format!("{} · {}", m.size, m.updated));
                (m, sub)
            })
            .collect();
        self.folder_cache.insert(folder_id.clone(), Arc::new(items));
        self.folder_meta_cache.insert(folder_id, Arc::new(metas));
        self.folder_data_rev = self.folder_data_rev.wrapping_add(1);
    }

    pub fn extend_folder_items(&mut self, folder_id: &str, more: Vec<DriveNode>) {
        let more_metas: Vec<(DriveItemMeta, SharedString)> = more
            .iter()
            .map(|n| {
                let m = views::node_to_meta(n);
                let sub = SharedString::from(format!("{} · {}", m.size, m.updated));
                (m, sub)
            })
            .collect();
        let entry = self
            .folder_cache
            .entry(folder_id.to_string())
            .or_insert_with(|| Arc::new(Vec::new()));
        Arc::make_mut(entry).extend(more);
        let m_entry = self
            .folder_meta_cache
            .entry(folder_id.to_string())
            .or_insert_with(|| Arc::new(Vec::new()));
        Arc::make_mut(m_entry).extend(more_metas);
        self.folder_data_rev = self.folder_data_rev.wrapping_add(1);
    }

    pub fn open_find(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.find_open = true;
        let fh = self.find_input.focus_handle(cx);
        self.focus_guard.request_now(fh, window, cx);
        cx.notify();
    }

    /// Indices of Search Results matching the active in-page Cmd+F query.
    pub fn search_page_find_matches(&self, query: &str) -> Vec<usize> {
        let q = query.trim().to_lowercase();
        if q.is_empty() {
            return Vec::new();
        }
        self.search_hits
            .iter()
            .enumerate()
            .filter_map(|(i, hit)| {
                let title = hit.display_title.as_deref().unwrap_or("");
                let name = hit.node.name.as_str();
                let loc = hit.location.as_ref().map(|l| l.name.as_str()).unwrap_or("");
                let snip = hit.snippets.first().map(|s| s.text.as_str()).unwrap_or("");
                if title.to_lowercase().contains(&q)
                    || name.to_lowercase().contains(&q)
                    || loc.to_lowercase().contains(&q)
                    || snip.to_lowercase().contains(&q)
                    || hit.r#match.to_lowercase().contains(&q)
                {
                    Some(i)
                } else {
                    None
                }
            })
            .collect()
    }

    pub fn close_find(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.find_open = false;
        self.find_match_cursor = 0;
        self.find_input.update(cx, |s, cx| s.emplace("", cx));
        self.focus_guard.request_now(self.focus.clone(), window, cx);
        cx.notify();
    }

    pub fn step_find_match(&mut self, backwards: bool, cx: &mut Context<Self>) {
        if matches!(self.route, Route::Search { .. }) {
            let q = self.find_input.read(cx).as_str().trim().to_string();
            let matches = self.search_page_find_matches(&q);
            let total = matches.len();
            if total == 0 {
                return;
            }
            if backwards {
                self.find_match_cursor = if self.find_match_cursor == 0 {
                    total - 1
                } else {
                    self.find_match_cursor - 1
                };
            } else {
                self.find_match_cursor = (self.find_match_cursor + 1) % total;
            }
            let row_idx = matches[self.find_match_cursor];
            let target_scroll = (180.0 + row_idx as f32 * 96.0 - 140.0).max(0.0);
            self.scroll.set_offset(point(px(0.), px(-target_scroll)));
            cx.notify();
            return;
        }
        let Some(plan) = self.browser_plan.as_ref() else {
            return;
        };
        let total = plan.match_targets.len();
        if total == 0 {
            return;
        }
        if backwards {
            self.find_match_cursor = if self.find_match_cursor == 0 {
                total - 1
            } else {
                self.find_match_cursor - 1
            };
        } else {
            self.find_match_cursor = (self.find_match_cursor + 1) % total;
        }
        let (item_idx, row_y) = plan.match_targets[self.find_match_cursor];
        if let Some(fid) = self.active_folder_id() {
            if let Some(node) = self.folder_cache.get(&fid).and_then(|v| v.get(item_idx)) {
                self.selected_node_id = Some(node.id.clone());
            }
        }
        // Scroll smoothly to bring the matched row into upper-middle viewport
        let target_scroll = (row_y + 260.0 - 160.0).max(0.0);
        self.scroll.set_offset(point(px(0.), px(-target_scroll)));
        cx.notify();
    }

    pub fn set_browser_sort(&mut self, sort: BrowserSortBy, cx: &mut Context<Self>) {
        if self.browser_sort == sort {
            self.browser_sort_asc = !self.browser_sort_asc;
        } else {
            self.browser_sort = sort;
            self.browser_sort_asc = sort.default_asc();
            // Smart pairing: sorting by Date or Tag automatically activates matching grouping
            match sort {
                BrowserSortBy::Date => {
                    self.browser_group = BrowserGroupBy::Date;
                    self.collapsed_groups.clear();
                    self.collapsed_rev = self.collapsed_rev.wrapping_add(1);
                }
                BrowserSortBy::Tag => {
                    self.browser_group = BrowserGroupBy::Tag;
                    self.collapsed_groups.clear();
                    self.collapsed_rev = self.collapsed_rev.wrapping_add(1);
                }
                _ => {}
            }
        }
        self.persist_view_prefs();
        self.scroll.set_offset(point(px(0.), px(0.)));
        cx.notify();
    }

    pub fn set_browser_group(&mut self, group: BrowserGroupBy, cx: &mut Context<Self>) {
        if self.browser_group != group {
            self.browser_group = group;
            self.collapsed_groups.clear();
            self.collapsed_rev = self.collapsed_rev.wrapping_add(1);
            self.persist_view_prefs();
            self.scroll.set_offset(point(px(0.), px(0.)));
            cx.notify();
        }
    }

    pub fn toggle_group_collapsed(&mut self, group_key: String, cx: &mut Context<Self>) {
        if !self.collapsed_groups.remove(&group_key) {
            self.collapsed_groups.insert(group_key);
        }
        self.collapsed_rev = self.collapsed_rev.wrapping_add(1);
        cx.notify();
    }

    pub fn clear_browser_filters(&mut self, cx: &mut Context<Self>) {
        self.browser_filter_kind = BrowserFilterKind::All;
        self.browser_filter_starred = false;
        self.browser_filter_tag = None;
        self.find_match_cursor = 0;
        self.find_input.update(cx, |s, cx| s.emplace("", cx));
        self.scroll.set_offset(point(px(0.), px(0.)));
        cx.notify();
    }

    pub fn ensure_browser_plan(
        &mut self,
        folder_id: &str,
        items: &[DriveNode],
        metas: Option<&[(DriveItemMeta, SharedString)]>,
        mode: usize,
        cols: usize,
        row_stride: f32,
        list_row_h: f32,
        cx: &App,
    ) -> Arc<FolderDisplayPlan> {
        let find_query = self.find_input.read(cx).as_str().to_string();
        let key = BrowserPlanKey {
            folder_id: folder_id.to_string(),
            data_rev: self.folder_data_rev,
            mode,
            cols,
            sort: self.browser_sort,
            sort_asc: self.browser_sort_asc,
            group: self.browser_group,
            filter_kind: self.browser_filter_kind,
            filter_starred: self.browser_filter_starred,
            filter_tag: self.browser_filter_tag.clone(),
            find_query,
            collapsed_rev: self.collapsed_rev,
        };
        let needs_rebuild = match self.browser_plan.as_ref() {
            Some(p) => p.key != key,
            None => true,
        };
        if needs_rebuild {
            let plan = build_display_plan(
                key,
                items,
                metas,
                &self.collapsed_groups,
                row_stride,
                list_row_h,
            );
            self.browser_plan = Some(Arc::new(plan));
        }
        self.browser_plan.as_ref().unwrap().clone()
    }

    pub fn persist_view_prefs(&self) {
        save_view_prefs(&SavedViewPrefs {
            mode: self.folder_mode,
            sort: self.browser_sort as u8,
            sort_asc: self.browser_sort_asc,
            group: self.browser_group as u8,
        });
    }

    pub fn set_folder_mode(&mut self, mode: usize, cx: &mut Context<Self>) {
        self.folder_mode = mode;
        self.folder_mode_anim.set_target(mode as f32, cx);
        self.persist_view_prefs();
        cx.notify();
    }

    pub fn handle_item_click(
        &mut self,
        node: DriveNode,
        plan_pos: Option<usize>,
        mods: Modifiers,
        cx: &mut Context<Self>,
    ) {
        let is_toggle = mods.platform || mods.control;
        let is_range = mods.shift;
        if is_range {
            if let (Some(cur_pos), Some(plan), Some(fid)) =
                (plan_pos, self.browser_plan.as_ref(), self.active_folder_id())
            {
                if let Some(items) = self.folder_cache.get(&fid) {
                    let anchor = self.last_selected_plan_pos.unwrap_or(cur_pos);
                    let lo = anchor.min(cur_pos);
                    let hi = anchor.max(cur_pos).min(plan.match_targets.len().saturating_sub(1));
                    for &(item_idx, _) in &plan.match_targets[lo..=hi] {
                        if let Some(n) = items.get(item_idx) {
                            self.selected_node_ids.insert(n.id.clone());
                        }
                    }
                    self.selected_node_id = Some(node.id);
                    cx.notify();
                    return;
                }
            }
        }
        if is_toggle {
            if !self.selected_node_ids.remove(&node.id) {
                self.selected_node_ids.insert(node.id.clone());
            }
            self.last_selected_plan_pos = plan_pos;
            self.selected_node_id = Some(node.id);
            cx.notify();
            return;
        }
        self.selected_node_ids.clear();
        self.last_selected_plan_pos = plan_pos;
        self.selected_node_id = Some(node.id.clone());
        if node.is_folder() {
            self.open_folder(node.id.clone(), TransitionKind::Forward, cx);
        } else {
            self.open_inspector(node, cx);
        }
    }

    pub fn select_all_current_folder(&mut self, cx: &mut Context<Self>) {
        if let (Some(plan), Some(fid)) = (self.browser_plan.as_ref(), self.active_folder_id()) {
            if let Some(items) = self.folder_cache.get(&fid) {
                self.selected_node_ids.clear();
                for &(idx, _) in &plan.match_targets {
                    if let Some(n) = items.get(idx) {
                        self.selected_node_ids.insert(n.id.clone());
                    }
                }
                cx.notify();
            }
        }
    }

    pub fn clear_multi_selection(&mut self, cx: &mut Context<Self>) {
        self.selected_node_ids.clear();
        self.last_selected_plan_pos = None;
        cx.notify();
    }

    pub fn bulk_download_zip(&mut self, cx: &mut Context<Self>) {
        if self.selected_node_ids.is_empty() {
            return;
        }
        let ids: Vec<String> = self.selected_node_ids.iter().cloned().collect();
        let url = format!("/api/v1/zip?ids={}&name=pock-selection", ids.join(","));
        redirect_to(&url);
        self.push_toast(
            "Downloading ZIP",
            format!("Preparing archive for {} items", ids.len()),
            Tone::Info,
            cx,
        );
    }

    pub fn bulk_star_selected(&mut self, cx: &mut Context<Self>) {
        let Some(fid) = self.active_folder_id() else {
            return;
        };
        let Some(items) = self.folder_cache.get(&fid).cloned() else {
            return;
        };
        let ids = self.selected_node_ids.clone();
        let targets: Vec<DriveNode> = items
            .iter()
            .filter(|n| ids.contains(&n.id) && !n.pinned)
            .cloned()
            .collect();
        if targets.is_empty() {
            self.push_toast("Starred", "Selected items are already starred", Tone::Info, cx);
            return;
        }
        let count = targets.len();
        for n in targets {
            self.toggle_pin(n, cx);
        }
        self.push_toast("Starred", format!("Starred {count} items"), Tone::Success, cx);
    }

    pub fn bulk_trash_selected(&mut self, cx: &mut Context<Self>) {
        let ids: Vec<String> = self.selected_node_ids.iter().cloned().collect();
        if ids.is_empty() {
            return;
        }
        let count = ids.len();
        let api = self.api.clone();
        let fid = self.active_folder_id();
        self.selected_node_ids.clear();
        self.last_selected_plan_pos = None;
        cx.spawn(async move |weak, cx| {
            let mut ok_n = 0usize;
            for id in ids {
                if api.trash_node(&id).await.is_ok() {
                    ok_n += 1;
                }
            }
            let _ = weak.update(cx, |this, cx| {
                if let Some(f) = fid {
                    this.fetch_folder(f, cx);
                }
                this.push_toast(
                    "Moved to Trash",
                    format!("Moved {ok_n}/{count} items to Trash"),
                    Tone::Success,
                    cx,
                );
            });
        })
        .detach();
    }

    pub fn warm_current_folder_thumbnails(&mut self, cx: &mut Context<Self>) {
        if self.warming_thumbs {
            return;
        }
        let Some(fid) = self.active_folder_id() else {
            return;
        };
        self.warming_thumbs = true;
        let api = self.api.clone();
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.warm_folder_thumbnails(&fid, 400).await;
            let _ = weak.update(cx, |this, cx| {
                this.warming_thumbs = false;
                match res {
                    Ok(r) => {
                        let msg = if r.queued > 0 {
                            format!(
                                "Warming {} thumbnails in background ({} / {} already cached)",
                                r.queued, r.already_cached, r.total_media
                            )
                        } else {
                            format!("All {} thumbnails in this folder are already cached!", r.total_media)
                        };
                        this.push_toast("Thumbnail Warmer", msg, Tone::Success, cx);
                    }
                    Err(e) => {
                        this.push_toast("Thumbnail Warmer", format!("Warm thumbs failed: {}", e.message), Tone::Danger, cx);
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn viewer_gallery_position(&self) -> Option<(usize, usize)> {
        let cur = self.viewer_node.as_ref()?;
        if self.viewer_public_token.is_some() {
            let files: Vec<&PublicNode> = self
                .public_children
                .iter()
                .filter(|n| n.kind != "folder")
                .collect();
            let pos = files.iter().position(|n| n.id == cur.id)?;
            return Some((pos, files.len()));
        }
        if matches!(self.route, Route::Photos) && !self.photos_items.is_empty() {
            let pos = self.photos_items.iter().position(|n| n.id == cur.id)?;
            return Some((pos, self.photos_items.len()));
        }
        let fid = cur
            .parent_id
            .clone()
            .or_else(|| self.active_folder_id())?;
        let items = self.folder_cache.get(&fid)?;
        if let Some(plan) = self.browser_plan.as_ref() {
            let mut count = 0usize;
            let mut found = None;
            for &(idx, _) in &plan.match_targets {
                if let Some(n) = items.get(idx) {
                    if !n.is_folder() {
                        if n.id == cur.id {
                            found = Some(count);
                        }
                        count += 1;
                    }
                }
            }
            return found.map(|p| (p, count));
        }
        let files: Vec<&DriveNode> = items.iter().filter(|n| !n.is_folder()).collect();
        let pos = files.iter().position(|n| n.id == cur.id)?;
        Some((pos, files.len()))
    }

    fn viewer_is_media(&self) -> bool {
        let Some(vnode) = self.viewer_node.as_ref() else {
            return false;
        };
        let vf = if let Some(tok) = self.viewer_public_token.as_ref() {
            ViewerFile::from_public_node(vnode, tok, true)
        } else {
            ViewerFile::from_node(vnode, ViewerSurface::Drive, true)
        };
        let active = self.viewer_registry.resolve(
            &vf,
            self.viewer_ext_id.as_deref(),
            self.server_disabled_viewers(),
            &self.disabled_viewers,
        );
        matches!(
            active.and_then(|e| e.surface_kind().portal_tag()),
            Some("video") | Some("audio")
        )
    }

    fn build_viewer_meta_json(&self, vnode: &DriveNode, theme: &Theme) -> String {
        let mut has_prev = false;
        let mut has_next = false;
        let mut next_title = String::new();
        let mut subtitles: Vec<serde_json::Value> = Vec::new();
        let stem_low = vnode
            .name
            .rsplit_once('.')
            .map(|(s, _)| s.to_lowercase())
            .unwrap_or_else(|| vnode.name.to_lowercase());
        let base_prefix = if crate::disk_mount::is_native_desktop() {
            self.api.resolved_base_url().trim_end_matches('/').to_string()
        } else {
            String::new()
        };

        if let Some(tok) = self.viewer_public_token.as_ref() {
            let files: Vec<&PublicNode> = self.public_children.iter().filter(|n| n.kind != "folder").collect();
            if let Some(pos) = files.iter().position(|n| n.id == vnode.id) {
                has_prev = files.len() > 1;
                has_next = files.len() > 1;
                if files.len() > 1 {
                    let nxt = files[(pos + 1) % files.len()];
                    next_title = nxt.display_title.clone().unwrap_or_else(|| nxt.name.clone());
                }
            }
            for n in &files {
                let low = n.name.to_lowercase();
                if low.ends_with(".vtt") || low.ends_with(".srt") {
                    let fmt = if low.ends_with(".srt") { "srt" } else { "vtt" };
                    let rel_url = self.api.public_content_url(tok, Some(&n.id));
                    let full_url = if rel_url.starts_with("http") || base_prefix.is_empty() {
                        rel_url
                    } else {
                        format!("{base_prefix}{rel_url}")
                    };
                    let prio = low.starts_with(&stem_low);
                    let entry = serde_json::json!({ "label": n.name, "url": full_url, "format": fmt });
                    if prio { subtitles.insert(0, entry); } else { subtitles.push(entry); }
                }
            }
        } else if let Some(fid) = vnode.parent_id.as_ref().or_else(|| self.active_folder_id().as_ref().map(|_| vnode.parent_id.as_ref()).flatten()).cloned().or_else(|| self.active_folder_id()) {
            if let Some(items) = self.folder_cache.get(&fid) {
                let files: Vec<&DriveNode> = items.iter().filter(|n| !n.is_folder()).collect();
                if let Some(pos) = files.iter().position(|n| n.id == vnode.id) {
                    has_prev = files.len() > 1;
                    has_next = files.len() > 1;
                    if files.len() > 1 {
                        next_title = files[(pos + 1) % files.len()].name.clone();
                    }
                }
                for n in &files {
                    let low = n.name.to_lowercase();
                    if low.ends_with(".vtt") || low.ends_with(".srt") {
                        let fmt = if low.ends_with(".srt") { "srt" } else { "vtt" };
                        let rel_url = format!("/api/v1/nodes/{}/content?disposition=inline", n.id);
                        let full_url = if base_prefix.is_empty() { rel_url } else { format!("{base_prefix}{rel_url}") };
                        let prio = low.starts_with(&stem_low);
                        let entry = serde_json::json!({ "label": n.name, "url": full_url, "format": fmt });
                        if prio { subtitles.insert(0, entry); } else { subtitles.push(entry); }
                    }
                }
            }
        }

        let transcript: Vec<serde_json::Value> = self
            .viewer_enrichment
            .as_ref()
            .filter(|e| e.node_id == vnode.id)
            .map(|e| {
                e.transcript_segments
                    .iter()
                    .map(|s| serde_json::json!({ "start": s.start, "end": s.end, "text": s.text }))
                    .collect()
            })
            .unwrap_or_default();

        let rgb = hsla_to_rgb_f32(theme.accent);
        let accent_hex = format!(
            "#{:02x}{:02x}{:02x}",
            (rgb[0].clamp(0.0, 1.0) * 255.0) as u8,
            (rgb[1].clamp(0.0, 1.0) * 255.0) as u8,
            (rgb[2].clamp(0.0, 1.0) * 255.0) as u8,
        );

        serde_json::json!({
            "node_id": vnode.id,
            "mime": vnode.mime,
            "size": vnode.size,
            "accent": accent_hex,
            "has_prev": has_prev,
            "has_next": has_next,
            "next_title": next_title,
            "subtitles": subtitles,
            "transcript": transcript,
        })
        .to_string()
    }

    pub fn step_viewer_media(&mut self, backwards: bool, cx: &mut Context<Self>) {
        let Some(cur) = self.viewer_node.clone() else {
            return;
        };
        if matches!(self.route, Route::Photos) && self.photos_items.len() > 1 {
            if let Some(pos) = self.photos_items.iter().position(|n| n.id == cur.id) {
                let len = self.photos_items.len();
                let next_idx = if backwards { (pos + len - 1) % len } else { (pos + 1) % len };
                let next_node = self.photos_items[next_idx].clone();
                self.open_viewer(next_node, None, cx);
                return;
            }
        }
        if let Some(tok) = self.viewer_public_token.clone() {
            let files: Vec<PublicNode> = self
                .public_children
                .iter()
                .filter(|n| n.kind != "folder")
                .cloned()
                .collect();
            if files.len() < 2 {
                return;
            }
            let cur_pos = files.iter().position(|n| n.id == cur.id).unwrap_or(0);
            let next_pos = if backwards {
                if cur_pos == 0 { files.len() - 1 } else { cur_pos - 1 }
            } else {
                (cur_pos + 1) % files.len()
            };
            let next = files[next_pos].clone();
            self.open_public_viewer(tok, next, cx);
            return;
        }
        let Some(fid) = self.active_folder_id() else {
            return;
        };
        let Some(items) = self.folder_cache.get(&fid).cloned() else {
            return;
        };
        let ordered: Vec<(DriveNode, Option<f32>)> = if let Some(plan) = self.browser_plan.as_ref() {
            plan.match_targets
                .iter()
                .filter_map(|&(idx, y)| {
                    items
                        .get(idx)
                        .filter(|n| !n.is_folder())
                        .map(|n| (n.clone(), Some(y)))
                })
                .collect()
        } else {
            items
                .iter()
                .filter(|n| !n.is_folder())
                .map(|n| (n.clone(), None))
                .collect()
        };
        if ordered.len() < 2 {
            return;
        }
        let cur_pos = ordered.iter().position(|(n, _)| n.id == cur.id).unwrap_or(0);
        let next_pos = if backwards {
            if cur_pos == 0 { ordered.len() - 1 } else { cur_pos - 1 }
        } else {
            (cur_pos + 1) % ordered.len()
        };
        let (next_node, row_y) = ordered[next_pos].clone();
        self.selected_node_id = Some(next_node.id.clone());
        if let Some(y) = row_y {
            let target_scroll = (y + 260.0 - 160.0).max(0.0);
            self.scroll.set_offset(point(px(0.), px(-target_scroll)));
        }
        self.open_file_default(next_node, cx);
    }

    pub fn current_scrubber_label(&self) -> Option<SharedString> {
        let plan = self.browser_plan.as_ref()?;
        let scroll_y = (-f32::from(self.scroll.offset().y)).max(0.0);
        let rel = (scroll_y - 260.0).max(0.0);
        let idx = plan.rows.partition_point(|r| r.y() <= rel).saturating_sub(1);
        for i in (0..=idx.min(plan.rows.len().saturating_sub(1))).rev() {
            if let views::browser_plan::VirtualRow::Header { label, .. } = &plan.rows[i] {
                return Some(label.clone());
            }
        }
        let total_rows = plan.rows.len().max(1);
        Some(SharedString::from(format!("Row {} / {}", (idx + 1).min(total_rows), total_rows)))
    }

    fn render_bulk_bar(&self, is_mobile: bool, is_phone: bool, cx: &mut Context<Self>) -> Stateful<Div> {
        let theme = cx.theme().clone();
        let count = self.selected_node_ids.len();
        div()
            .id("bulk-action-bar")
            .absolute()
            .bottom(px(if is_mobile { 68. } else { 20. }))
            .left_0()
            .right_0()
            .px(px(if is_phone { 10. } else { 16. }))
            .flex()
            .justify_center()
            .child(
                div()
                    .id("bulk-action-pill")
                    .flex()
                    .items_center()
                    .flex_wrap()
                    .justify_center()
                    .gap(px(if is_phone { 6. } else { 8. }))
                    .px(px(if is_phone { 10. } else { 14. }))
                    .py(px(if is_phone { 8. } else { 9. }))
                    .rounded(theme.radii.xl)
                    .bg(theme.bg_surface_elevated)
                    .border_1()
                    .border_color(theme.accent)
                    .shadow(theme.shadow_lg())
                    .on_mouse_down(MouseButton::Left, |_, _, cx| cx.stop_propagation())
                    .child(
                        div()
                            .px(px(8.))
                            .py(px(3.))
                            .rounded(theme.radii.pill)
                            .bg(theme.accent_surface)
                            .font_family(theme.font_mono)
                            .text_size(px(12.))
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.accent)
                            .child(if is_phone { format!("{count}") } else { format!("{count} selected") }),
                    )
                    .child(
                        Button::new("bulk-zip", if is_phone { "ZIP" } else { "Download ZIP" })
                            .variant(ButtonVariant::Primary)
                            .size(ButtonSize::Xs)
                            .leading_icon(IconName::Download)
                            .on_click(cx.listener(|this, _, _, cx| this.bulk_download_zip(cx))),
                    )
                    .child(
                        Button::new("bulk-star", "Star")
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Xs)
                            .leading_icon(IconName::Star)
                            .on_click(cx.listener(|this, _, _, cx| this.bulk_star_selected(cx))),
                    )
                    .child(
                        Button::new("bulk-trash", "Trash")
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Xs)
                            .leading_icon(IconName::Trash)
                            .on_click(cx.listener(|this, _, _, cx| this.bulk_trash_selected(cx))),
                    )
                    .child(
                        Button::icon_only("bulk-clear", IconName::X)
                            .variant(ButtonVariant::Ghost)
                            .size(ButtonSize::Xs)
                            .tooltip("Clear selection (Esc)")
                            .on_click(cx.listener(|this, _, _, cx| this.clear_multi_selection(cx))),
                    ),
            )
    }

    fn render_scrollbar(&self, window: &Window, cx: &mut Context<Self>) -> Option<AnyElement> {
        if !matches!(self.route, Route::Drive { .. }) || self.folder_mode == 2 {
            return None;
        }
        let plan = self.browser_plan.as_ref()?;
        let vp = window.viewport_size();
        let vh = f32::from(vp.height);
        let track_top = 56.0_f32;
        let track_h = (vh - track_top - 8.0).max(160.0);
        let content_h = plan.total_height + 340.0;
        let max_scroll = (content_h - (vh - track_top)).max(0.0);
        if max_scroll < 120.0 {
            return None;
        }
        let theme = cx.theme().clone();
        let scroll_y = (-f32::from(self.scroll.offset().y)).clamp(0.0, max_scroll);
        let ratio = (scroll_y / max_scroll).clamp(0.0, 1.0);
        let thumb_h = ((vh / content_h) * track_h).clamp(34.0, track_h * 0.65);
        let thumb_top = ratio * (track_h - thumb_h);
        let dragging = self.scrollbar_dragging;
        let scrub_label = if dragging {
            self.current_scrubber_label()
        } else {
            None
        };

        let jump_to_y = move |this: &mut PockApp, client_y: f32, cx: &mut Context<PockApp>| {
            let rel = (client_y - track_top - thumb_h * 0.5).clamp(0.0, (track_h - thumb_h).max(1.0));
            let r = rel / (track_h - thumb_h).max(1.0);
            this.scroll.set_offset(point(px(0.), px(-(r * max_scroll))));
            cx.notify();
        };

        Some(
            div()
                .id("drive-custom-scrollbar")
                .absolute()
                .top(px(track_top))
                .right(px(2.))
                .w(px(14.))
                .h(px(track_h))
                .cursor_pointer()
                .on_mouse_down(MouseButton::Left, cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                    cx.stop_propagation();
                    this.scrollbar_dragging = true;
                    jump_to_y(this, f32::from(ev.position.y), cx);
                }))
                .on_mouse_move(cx.listener(move |this, ev: &MouseMoveEvent, _, cx| {
                    if this.scrollbar_dragging {
                        if ev.dragging() {
                            jump_to_y(this, f32::from(ev.position.y), cx);
                        } else {
                            this.scrollbar_dragging = false;
                            cx.notify();
                        }
                    }
                }))
                .on_mouse_up(MouseButton::Left, cx.listener(|this, _, _, cx| {
                    if this.scrollbar_dragging {
                        this.scrollbar_dragging = false;
                        cx.notify();
                    }
                }))
                .child(
                    div()
                        .absolute()
                        .top(px(thumb_top))
                        .right(px(2.))
                        .w(px(if dragging { 9. } else { 6. }))
                        .h(px(thumb_h))
                        .rounded(theme.radii.pill)
                        .bg(if dragging {
                            theme.accent
                        } else {
                            with_alpha(theme.text_muted, 0.55)
                        }),
                )
                .when_some(scrub_label, |d, lbl| {
                    d.child(
                        div()
                            .absolute()
                            .top(px((thumb_top + thumb_h * 0.5 - 14.).clamp(0., track_h - 30.)))
                            .right(px(18.))
                            .px(px(10.))
                            .py(px(4.))
                            .rounded(theme.radii.md)
                            .bg(theme.bg_surface_elevated)
                            .border_1()
                            .border_color(theme.accent)
                            .shadow(theme.shadow_md())
                            .whitespace_nowrap()
                            .font_family(theme.font_mono)
                            .text_size(px(11.5))
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.text_primary)
                            .child(lbl),
                    )
                })
                .into_any_element(),
        )
    }

    pub fn clear_pending_thumb_queue(&mut self) {
        while let Some((nid, _, _)) = self.thumb_queue.pop_front() {
            if matches!(self.thumb_cache.get(&nid), Some(ThumbState::Loading)) {
                self.thumb_cache.remove(&nid);
            }
        }
    }

    /// Track scroll motion; while actively scrolling fast, defer starting NEW uncached
    /// thumbnail fetches/WebP decodes until 90ms after scroll settles (already-cached GPU
    /// textures still paint instantaneously at 0ms).
    pub fn note_scroll_position(&mut self, scroll_y: f32, cx: &mut Context<Self>) -> bool {
        let now = Instant::now();
        let moved = (scroll_y - self.last_scroll_y).abs() > 1.5;
        if moved {
            self.last_scroll_y = scroll_y;
            self.last_scroll_at = now;
        }
        let still_settling = moved || now.duration_since(self.last_scroll_at) < Duration::from_millis(75);
        if still_settling && !self.thumb_settle_pending {
            self.thumb_settle_pending = true;
            cx.spawn(async move |weak, cx| {
                loop {
                    cx.background_executor()
                        .timer(Duration::from_millis(80))
                        .await;
                    let mut settled = true;
                    let ok = weak.update(cx, |this, cx| {
                        if Instant::now().duration_since(this.last_scroll_at) >= Duration::from_millis(75) {
                            this.thumb_settle_pending = false;
                            cx.notify();
                        } else {
                            settled = false;
                        }
                    });
                    if ok.is_err() || settled {
                        break;
                    }
                }
            })
            .detach();
        }
        still_settling
    }

    pub fn ensure_visible_drive_thumbnails(
        &mut self,
        visible_items: &[DriveNode],
        cx: &mut Context<Self>,
    ) {
        let mut needed: Vec<(String, String)> = Vec::new();
        for node in visible_items {
            if node.is_folder() || !supports_thumbnail(&node.name, &node.mime) {
                continue;
            }
            if self.thumb_cache.contains_key(&node.id) {
                continue;
            }
            needed.push((
                node.id.clone(),
                format!("/api/v1/nodes/{}/thumbnail", node.id),
            ));
        }
        if needed.is_empty() {
            return;
        }
        self.clear_pending_thumb_queue();
        for (nid, url) in needed {
            self.thumb_cache.insert(nid.clone(), ThumbState::Loading);
            self.thumb_queue.push_back((nid, url, 0));
        }
        self.pump_thumb_queue(cx);
    }

    pub fn queue_drive_thumbnails(
        &mut self,
        items: &[DriveNode],
        reset_queue: bool,
        cx: &mut Context<Self>,
    ) {
        if reset_queue {
            self.clear_pending_thumb_queue();
        }
        let slice = &items[..items.len().min(48)];
        self.ensure_visible_drive_thumbnails(slice, cx);
    }

    pub fn ensure_visible_public_thumbnails(
        &mut self,
        token: &str,
        visible_items: &[PublicNode],
        cx: &mut Context<Self>,
    ) {
        let mut needed: Vec<(String, String)> = Vec::new();
        for node in visible_items {
            if node.kind == "folder" || !supports_thumbnail(&node.name, &node.mime) {
                continue;
            }
            if self.thumb_cache.contains_key(&node.id) {
                continue;
            }
            needed.push((
                node.id.clone(),
                format!("/api/public/links/{token}/thumbnail?node_id={}", node.id),
            ));
        }
        if needed.is_empty() {
            return;
        }
        self.clear_pending_thumb_queue();
        for (nid, url) in needed {
            self.thumb_cache.insert(nid.clone(), ThumbState::Loading);
            self.thumb_queue.push_back((nid, url, 0));
        }
        self.pump_thumb_queue(cx);
    }

    pub fn queue_public_thumbnails(
        &mut self,
        token: &str,
        items: &[PublicNode],
        reset_queue: bool,
        cx: &mut Context<Self>,
    ) {
        if reset_queue {
            self.clear_pending_thumb_queue();
        }
        for node in items.iter().take(64) {
            if node.kind == "folder" || !supports_thumbnail(&node.name, &node.mime) {
                continue;
            }
            if self.thumb_cache.contains_key(&node.id) {
                continue;
            }
            self.thumb_cache.insert(node.id.clone(), ThumbState::Loading);
            let url = format!("/api/public/links/{token}/thumbnail?node_id={}", node.id);
            self.thumb_queue.push_back((node.id.clone(), url, 0));
        }
        self.pump_thumb_queue(cx);
    }

    fn pump_thumb_queue(&mut self, cx: &mut Context<Self>) {
        const MAX_INFLIGHT: usize = 6;
        const MAX_CACHED_TEXTURES: usize = 320;
        while self.thumb_inflight < MAX_INFLIGHT {
            let Some((node_id, url, attempt)) = self.thumb_queue.pop_front() else {
                break;
            };
            self.thumb_inflight += 1;
            let api = self.api.clone();
            cx.spawn(async move |weak, cx| {
                let res = api.fetch_thumbnail_bytes(&url).await;
                let decoded = match res {
                    Ok(Some(bytes)) => Ok(web_thumb_decode::decode(bytes).await),
                    Ok(None) => Ok(None),
                    Err(e) => Err(e),
                };
                let retry_wait = matches!(decoded, Ok(None)) && attempt < 4;
                if retry_wait {
                    cx.background_executor()
                        .timer(Duration::from_millis(450))
                        .await;
                }
                let _ = weak.update(cx, |this, cx| {
                    this.thumb_inflight = this.thumb_inflight.saturating_sub(1);
                    match decoded {
                        Ok(Some(img)) => {
                            this.thumb_cache.insert(node_id.clone(), ThumbState::Ready(img));
                            this.thumb_lru.push_back(node_id);
                            while this.thumb_lru.len() > MAX_CACHED_TEXTURES {
                                if let Some(evict_id) = this.thumb_lru.pop_front() {
                                    this.thumb_cache.remove(&evict_id);
                                }
                            }
                            cx.notify();
                        }
                        Ok(None) if attempt < 4 => {
                            this.thumb_queue.push_back((node_id, url, attempt + 1));
                        }
                        _ => {
                            this.thumb_cache.insert(node_id, ThumbState::Failed);
                        }
                    }
                    this.pump_thumb_queue(cx);
                });
            })
            .detach();
        }
    }

    pub fn ensure_miller_chain_loaded(&mut self, cx: &mut Context<Self>) {
        let mut ids: Vec<String> = Vec::new();
        if let Some(rid) = self.root_id() {
            ids.push(rid);
        }
        for seg in &self.current_path {
            if !ids.contains(&seg.id) {
                ids.push(seg.id.clone());
            }
        }
        for id in ids {
            if !self.folder_cache.contains_key(&id) {
                self.prefetch_folder_children(id, cx);
            }
        }
    }

    fn prefetch_folder_children(&mut self, folder_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(page) = api.children(&folder_id).await {
                let _ = weak.update(cx, |this, cx| {
                    this.set_folder_items(folder_id, page.items);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    fn fetch_pins(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(pins) = api.pins().await {
                let _ = weak.update(cx, |this, cx| {
                    this.pinned_items = pins;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    fn fetch_recent(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(p) = api.recent().await {
                let _ = weak.update(cx, |this, cx| {
                    this.recent_items = p.items;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    fn fetch_shared(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(p) = api.shared().await {
                let _ = weak.update(cx, |this, cx| {
                    this.shared_items = p.items;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    fn fetch_trash(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(p) = api.trash().await {
                let _ = weak.update(cx, |this, cx| {
                    this.trash_items = p.items;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn schedule_search_page_live(&mut self, cx: &mut Context<Self>) {
        let q = self.search_input.read(cx).as_str().trim().to_string();
        let tag = self.search_tag.clone();
        self.search_page_gen = self.search_page_gen.wrapping_add(1);
        let seq = self.search_page_gen;
        if q.is_empty() && tag.is_none() {
            self.search_hits.clear();
            self.search_semantic = false;
            self.search_busy = false;
            cx.notify();
            return;
        }
        if q.len() < 2 && tag.is_none() {
            cx.notify();
            return;
        }
        cx.spawn(async move |weak, cx| {
            cx.background_executor()
                .timer(Duration::from_millis(260))
                .await;
            let _ = weak.update(cx, |this, cx| {
                if this.search_page_gen == seq && matches!(this.route, Route::Search { .. }) {
                    this.run_search(cx);
                }
            });
        })
        .detach();
    }

    pub fn run_search(&mut self, cx: &mut Context<Self>) {
        let q = self.search_input.read(cx).as_str().trim().to_string();
        let tag = self.search_tag.clone();
        self.search_page_gen = self.search_page_gen.wrapping_add(1);
        let seq = self.search_page_gen;
        if q.is_empty() && tag.is_none() {
            self.search_hits.clear();
            self.search_semantic = false;
            self.search_busy = false;
            cx.notify();
            return;
        }
        let full_q = match &tag {
            Some(t) if !t.is_empty() && !q.contains(&format!("tag:{t}")) => {
                if q.is_empty() { format!("tag:{t}") } else { format!("tag:{t} {q}") }
            }
            _ => q.clone(),
        };
        self.search_busy = true;
        cx.notify();
        let mode = self.search_mode;
        let mode_str = match mode {
            1 => "exact",
            2 => "semantic",
            _ => "hybrid",
        };
        let api = self.api.clone();

        // Phase 1 (Hybrid mode): fire instant exact FTS5 search (<30ms) so results appear immediately
        // while Phase 2 runs EmbeddingGemma 2 semantic & visual ranking in parallel.
        if mode == 0 && !q.is_empty() {
            let api_q = api.clone();
            let q_fast = full_q.clone();
            cx.spawn(async move |weak, cx| {
                if let Ok(r) = api_q.search_quick(&q_fast, None).await {
                    let _ = weak.update(cx, |this, cx| {
                        if this.search_page_gen != seq || !this.search_busy {
                            return;
                        }
                        if !r.items.is_empty() {
                            this.search_hits = r.items;
                            cx.notify();
                        }
                    });
                }
            })
            .detach();
        }

        cx.spawn(async move |weak, cx| {
            let res = api.search_mode(&full_q, None, mode_str).await;
            let _ = weak.update(cx, |this, cx| {
                if this.search_page_gen != seq {
                    return;
                }
                this.search_busy = false;
                if let Ok(r) = res {
                    this.search_semantic = r.semantic;
                    this.search_hits = r.items;
                }
                cx.notify();
            });
        })
        .detach();
    }

    fn fetch_saved_searches(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(r) = api.saved_searches().await {
                let _ = weak.update(cx, |this, cx| {
                    this.saved_searches = r.items;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    fn fetch_tag_facets(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(f) = api.tag_facets().await {
                let _ = weak.update(cx, |this, cx| {
                    this.tag_facets = Some(f);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn fetch_activity(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(r) = api.live_activity().await {
                let _ = weak.update(cx, |this, cx| {
                    this.activity_events = r.items;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    fn fetch_tokens(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(r) = api.list_tokens().await {
                let _ = weak.update(cx, |this, cx| {
                    this.tokens = r.items;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn fetch_workers(&mut self, cx: &mut Context<Self>) {
        self.worker_mesh_loading = true;
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| match api.admin_workers().await {
            Ok(ov) => {
                let _ = weak.update(cx, |this, cx| {
                    this.worker_mesh = Some(ov);
                    this.worker_mesh_loading = false;
                    cx.notify();
                });
            }
            Err(e) => {
                let _ = weak.update(cx, |this, cx| {
                    this.worker_mesh_loading = false;
                    this.push_toast("Workers", e.to_string(), Tone::Danger, cx);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn toggle_worker_pause(&mut self, id: String, currently_paused: bool, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = if currently_paused {
                api.resume_worker(&id).await
            } else {
                api.pause_worker(&id).await
            };
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(()) => {
                        this.push_toast(
                            if currently_paused { "Worker resumed" } else { "Worker paused" },
                            "",
                            Tone::Success,
                            cx,
                        );
                        this.fetch_workers(cx);
                    }
                    Err(e) => this.push_toast("Worker action failed", e.to_string(), Tone::Danger, cx),
                }
            });
        })
        .detach();
    }

    pub fn retry_worker_job(&mut self, id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.retry_worker_job(&id).await;
            let _ = weak.update(cx, |this, cx| match res {
                Ok(()) => {
                    this.push_toast("Job re-queued", "", Tone::Success, cx);
                    this.fetch_workers(cx);
                }
                Err(e) => this.push_toast("Worker action failed", e.to_string(), Tone::Danger, cx),
            });
        })
        .detach();
    }

    pub fn cancel_worker_job(&mut self, id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.cancel_worker_job(&id).await;
            let _ = weak.update(cx, |this, cx| match res {
                Ok(()) => {
                    this.push_toast("Job cancelled", "", Tone::Neutral, cx);
                    this.fetch_workers(cx);
                }
                Err(e) => this.push_toast("Worker action failed", e.to_string(), Tone::Danger, cx),
            });
        })
        .detach();
    }

    pub fn run_psychoscript_probe(&mut self, cx: &mut Context<Self>) {
        let script = self.worker_script_input.read(cx).as_str().trim().to_string();
        if script.is_empty() {
            return;
        }
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.run_psychoscript_job("admin-psychoscript", &script).await;
            let _ = weak.update(cx, |this, cx| match res {
                Ok(_) => {
                    this.push_toast("Psychoscript dispatched", "Running on worker mesh", Tone::Success, cx);
                    this.fetch_workers(cx);
                }
                Err(e) => this.push_toast("Worker action failed", e.to_string(), Tone::Danger, cx),
            });
        })
        .detach();
    }

    fn fetch_admin(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let ov = api.admin_overview(14).await;
            let users = api.admin_users().await;
            let _ = weak.update(cx, |this, cx| {
                if let Ok(o) = ov {
                    this.admin_chart_pt = o.daily.len().saturating_sub(1);
                    this.admin_overview = Some(o);
                }
                if let Ok(u) = users {
                    this.admin_users = u.items;
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn fetch_public_link(&mut self, token: String, cx: &mut Context<Self>) {
        self.public_error = None;
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            match api.public_link(&token).await {
                Ok(info) => {
                    let children = if info
                        .node
                        .as_ref()
                        .map(|n| n.kind == "folder")
                        .unwrap_or(false)
                    {
                        api.public_children(&token, None)
                            .await
                            .map(|p| p.items)
                            .unwrap_or_default()
                    } else {
                        vec![]
                    };
                    let _ = weak.update(cx, |this, cx| {
                        let c_clone = children.clone();
                        this.public_link = Some(info);
                        this.public_children = children;
                        this.public_path.clear();
                        this.public_search_query.clear();
                        this.public_search_results.clear();
                        this.public_search_busy = false;
                        this.public_search_input.update(cx, |st, cx| st.emplace("", cx));
                        this.public_loading = false;
                        this.apply_effective_theme(cx);
                        this.queue_public_thumbnails(&token, &c_clone, true, cx);
                        cx.notify();
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.public_error = Some(e.to_string());
                        cx.notify();
                    });
                }
            }
        })
        .detach();
    }

    pub fn schedule_public_live_search(&mut self, token: String, cx: &mut Context<Self>) {
        let q = self.public_search_input.read(cx).as_str().trim().to_string();
        self.public_search_gen = self.public_search_gen.wrapping_add(1);
        let seq = self.public_search_gen;
        if q.is_empty() {
            self.public_search_query.clear();
            self.public_search_results.clear();
            self.public_search_busy = false;
            cx.notify();
            return;
        }
        if q.len() < 2 {
            cx.notify();
            return;
        }
        cx.spawn(async move |weak, cx| {
            cx.background_executor()
                .timer(Duration::from_millis(240))
                .await;
            let _ = weak.update(cx, |this, cx| {
                if this.public_search_gen == seq {
                    this.submit_public_search(token.clone(), cx);
                }
            });
        })
        .detach();
    }

    pub fn submit_public_search(&mut self, token: String, cx: &mut Context<Self>) {
        let q = self.public_search_input.read(cx).as_str().trim().to_string();
        self.public_search_gen = self.public_search_gen.wrapping_add(1);
        let seq = self.public_search_gen;
        if q.is_empty() {
            self.clear_public_search(cx);
            return;
        }
        self.public_search_query = q.clone();
        self.public_search_busy = true;
        cx.notify();
        let mode_str = match self.public_search_mode {
            1 => "exact",
            2 => "semantic",
            _ => "hybrid",
        };
        let api = self.api.clone();
        let tok_c = token.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.public_search_mode(&tok_c, &q, mode_str).await;
            let _ = weak.update(cx, |this, cx| {
                if this.public_search_gen != seq {
                    return;
                }
                this.public_search_busy = false;
                if let Ok(page) = res {
                    let items = page.items;
                    this.public_search_results = items.clone();
                    this.queue_public_thumbnails(&tok_c, &items, true, cx);
                } else {
                    this.public_search_results.clear();
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn clear_public_search(&mut self, cx: &mut Context<Self>) {
        self.public_search_gen = self.public_search_gen.wrapping_add(1);
        self.public_search_query.clear();
        self.public_search_results.clear();
        self.public_search_busy = false;
        self.public_search_input.update(cx, |st, cx| st.emplace("", cx));
        cx.notify();
    }

    pub fn open_public_folder(
        &mut self,
        token: String,
        folder_id: String,
        folder_name: String,
        cx: &mut Context<Self>,
    ) {
        self.public_path.push((folder_id.clone(), folder_name));
        self.fetch_public_folder_children(token, Some(folder_id), cx);
    }

    pub fn navigate_public_crumb(
        &mut self,
        token: String,
        idx: Option<usize>,
        cx: &mut Context<Self>,
    ) {
        match idx {
            None => {
                self.public_path.clear();
                self.fetch_public_folder_children(token, None, cx);
            }
            Some(i) => {
                if i < self.public_path.len() {
                    self.public_path.truncate(i + 1);
                    let fid = self.public_path[i].0.clone();
                    self.fetch_public_folder_children(token, Some(fid), cx);
                }
            }
        }
    }

    fn fetch_public_folder_children(
        &mut self,
        token: String,
        folder_id: Option<String>,
        cx: &mut Context<Self>,
    ) {
        self.public_loading = true;
        self.public_error = None;
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            match api.public_children(&token, folder_id.as_deref()).await {
                Ok(page) => {
                    let _ = weak.update(cx, |this, cx| {
                        let c_clone = page.items.clone();
                        this.public_children = page.items;
                        this.public_loading = false;
                        this.queue_public_thumbnails(&token, &c_clone, true, cx);
                        cx.notify();
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.public_error = Some(e.to_string());
                        this.public_loading = false;
                        cx.notify();
                    });
                }
            }
        })
        .detach();
    }

    pub fn open_public_viewer(
        &mut self,
        token: String,
        pnode: PublicNode,
        cx: &mut Context<Self>,
    ) {
        let mut node = DriveNode::default();
        node.id = pnode.id;
        node.name = pnode.name;
        node.kind = pnode.kind;
        node.size = pnode.size;
        node.mime = pnode.mime;
        node.updated_at = pnode.updated_at;

        self.close_context_menu(cx);
        let vf = ViewerFile::from_public_node(&node, &token, true);
        let resolved = self.viewer_registry.resolve(
            &vf,
            None,
            self.server_disabled_viewers(),
            &self.disabled_viewers,
        );
        let chosen_id = resolved.map(|e| e.manifest().id.to_string());
        let needs_text = resolved.map(|e| e.needs_text_body()).unwrap_or(false);

        unmount_viewer_portal();
        self.viewer_public_token = Some(token.clone());
        self.viewer_node = Some(node.clone());
        self.viewer_ext_id = chosen_id;
        self.viewer_text = None;
        self.viewer_error = None;
        self.viewer_loading = needs_text;
        self.viewer_anim.snap(0.);
        self.viewer_anim.set_target(1., cx);
        self.focus_guard.request(self.focus.clone());
        cx.notify();

        if let Some(pid) = node.parent_id.clone() {
            if !self.folder_cache.contains_key(&pid) {
                self.prefetch_folder_children(pid, cx);
            }
        }
        if needs_text {
            self.fetch_viewer_text(node.id, cx);
        }
    }

    pub fn unlock_public_link(&mut self, token: String, cx: &mut Context<Self>) {
        let pw = self.public_pw_input.read(cx).as_str().to_string();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            match api.public_unlock(&token, &pw).await {
                Ok(()) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.fetch_public_link(token, cx);
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Unlock failed", e.to_string(), Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    // ---- Mutations (Folders, Rename, Pin, Seal, Trash, Tags, Links, Tokens) ----

    pub fn open_new_folder_modal(&mut self, parent_id: String, window: &mut Window, cx: &mut Context<Self>) {
        self.modal_text_input.update(cx, |st, cx| st.emplace("", cx));
        self.modal = Some(ActiveModal::NewFolder { parent_id });
        self.modal_anim.snap(0.);
        self.modal_anim.set_target(1., cx);
        let fh = self.modal_text_input.focus_handle(cx);
        self.focus_guard.request_now(fh, window, cx);
        cx.notify();
    }

    pub fn open_rename_modal(&mut self, node: DriveNode, window: &mut Window, cx: &mut Context<Self>) {
        let cur = node.name.clone();
        self.modal_text_input.update(cx, |st, cx| st.emplace(&cur, cx));
        self.modal = Some(ActiveModal::Rename { node });
        self.modal_anim.snap(0.);
        self.modal_anim.set_target(1., cx);
        let fh = self.modal_text_input.focus_handle(cx);
        self.focus_guard.request_now(fh, window, cx);
        cx.notify();
    }

    pub fn open_share_modal(&mut self, node: DriveNode, window: &mut Window, cx: &mut Context<Self>) {
        let suggested_slug: String = node
            .name
            .to_lowercase()
            .chars()
            .map(|c| if c.is_ascii_alphanumeric() { c } else { '-' })
            .collect::<String>()
            .trim_matches('-')
            .to_string();
        self.share_label_input.update(cx, |st, cx| st.emplace(&node.name, cx));
        self.share_slug_input.update(cx, |st, cx| st.emplace(&suggested_slug, cx));
        self.share_custom_host_input.update(cx, |st, cx| st.emplace("", cx));
        self.share_pw_input.update(cx, |st, cx| st.emplace("", cx));
        self.share_theme_mode = 0;
        self.share_links.clear();
        let nid = node.id.clone();
        self.modal = Some(ActiveModal::Share { node });
        self.modal_anim.snap(0.);
        self.modal_anim.set_target(1., cx);
        let fh = self.share_label_input.focus_handle(cx);
        self.focus_guard.request_now(fh, window, cx);
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(r) = api.list_links(&nid).await {
                let _ = weak.update(cx, |this, cx| {
                    this.share_links = r.items;
                    cx.notify();
                });
            }
        })
        .detach();
        cx.notify();
    }

    pub fn close_modal(&mut self, cx: &mut Context<Self>) {
        self.modal = None;
        self.modal_anim.set_target(0., cx);
        self.focus_guard.request(self.focus.clone());
        cx.notify();
    }

    pub fn submit_create_folder(&mut self, parent_id: String, cx: &mut Context<Self>) {
        let name = self.modal_text_input.read(cx).as_str().trim().to_string();
        if name.is_empty() {
            return;
        }
        self.close_modal(cx);
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            match api.create_folder(&parent_id, &name).await {
                Ok(node) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Folder created", format!("Created \"{}\"", node.name), Tone::Success, cx);
                        this.fetch_folder(parent_id, cx);
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Create folder failed", e.to_string(), Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn submit_rename(&mut self, node: DriveNode, cx: &mut Context<Self>) {
        let name = self.modal_text_input.read(cx).as_str().trim().to_string();
        if name.is_empty() || name == node.name {
            self.close_modal(cx);
            return;
        }
        self.close_modal(cx);
        let api = self.api.clone();
        let parent = node.parent_id.clone().or_else(|| self.active_folder_id());
        cx.spawn(async move |weak, cx| {
            match api.rename_node(&node.id, &name).await {
                Ok(_) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Renamed", format!("Renamed to \"{name}\""), Tone::Success, cx);
                        if let Some(pid) = parent {
                            this.fetch_folder(pid, cx);
                        }
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Rename failed", e.to_string(), Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn submit_create_share_link(&mut self, node_id: String, cx: &mut Context<Self>) {
        let mode = match self.share_mode {
            1 => "download",
            2 => "upload",
            _ => "view",
        }
        .to_string();
        let label = self.share_label_input.read(cx).as_str().trim().to_string();
        let slug = self.share_slug_input.read(cx).as_str().trim().to_string();
        let custom_host = self.share_custom_host_input.read(cx).as_str().trim().to_string();
        let pw = self.share_pw_input.read(cx).as_str().trim().to_string();
        let theme_json = match self.share_theme_mode {
            1 => Some(cx.theme().config.to_pretty_json()),
            2 => {
                let mut tc = ThemeConfig::default();
                ThemeSkin::EvlogNoir.apply(&mut tc);
                Some(tc.to_pretty_json())
            }
            3 => {
                let mut tc = ThemeConfig::default();
                ThemeSkin::ArcAurora.apply(&mut tc);
                Some(tc.to_pretty_json())
            }
            4 => {
                let mut tc = ThemeConfig::default();
                ThemeSkin::AtelierMonograph.apply(&mut tc);
                Some(tc.to_pretty_json())
            }
            5 => {
                let mut tc = ThemeConfig::default();
                ThemeSkin::CadBlueprint.apply(&mut tc);
                Some(tc.to_pretty_json())
            }
            _ => None,
        };
        let body = CreateLinkIn {
            mode,
            label: if label.is_empty() { None } else { Some(label) },
            slug: if slug.is_empty() { None } else { Some(slug) },
            custom_host: if custom_host.is_empty() { None } else { Some(custom_host) },
            theme_json,
            password: if pw.is_empty() { None } else { Some(pw) },
        };
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            match api.create_link(&node_id, &body).await {
                Ok(link) => {
                    let url = link
                        .url
                        .clone()
                        .or_else(|| link.token_url.clone())
                        .unwrap_or_default();
                    if !url.is_empty() {
                        copy_to_clipboard(&url);
                    }
                    let _ = weak.update(cx, |this, cx| {
                        this.share_links.insert(0, link);
                        this.push_toast("Share link created", "Public share URL copied to clipboard.", Tone::Success, cx);
                        cx.notify();
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Share failed", e.to_string(), Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn revoke_share_link(&mut self, link_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if api.revoke_link(&link_id).await.is_ok() {
                let _ = weak.update(cx, |this, cx| {
                    this.share_links.retain(|l| l.id != link_id);
                    this.push_toast("Link revoked", "Public share link disabled.", Tone::Neutral, cx);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn is_node_pinned(&self, node_id: &str) -> bool {
        self.pinned_items.iter().any(|p| p.node.id == node_id)
    }

    pub fn toggle_pin(&mut self, node: DriveNode, cx: &mut Context<Self>) {
        let currently_pinned = self.is_node_pinned(&node.id) || node.pinned;
        let target = !currently_pinned;
        let api = self.api.clone();
        let parent = node.parent_id.clone().or_else(|| self.active_folder_id());
        let name = node.name.clone();
        cx.spawn(async move |weak, cx| {
            match api.pin_node(&node.id, target).await {
                Ok(()) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast(
                            if target { "Pinned to sidebar" } else { "Unpinned" },
                            format!("\"{name}\""),
                            Tone::Success,
                            cx,
                        );
                        this.fetch_pins(cx);
                        if let Some(pid) = parent {
                            this.fetch_folder(pid, cx);
                        }
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Pin failed", e.message, Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn fetch_plugins(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(ov) = api.plugins_overview().await {
                let _ = weak.update(cx, |this, cx| {
                    this.plugin_quick_actions = ov.quick_actions.clone();
                    this.plugin_overview = Some(ov);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn fetch_node_plugins(&mut self, folder_id: String, cx: &mut Context<Self>) {
        if folder_id.is_empty() {
            return;
        }
        let api = self.api.clone();
        let fid = folder_id.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(actions) = api.node_plugins(&fid).await {
                let _ = weak.update(cx, |this, cx| {
                    this.node_plugins_cache.insert(fid, actions);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn scoped_actions_for_folder(&self, folder_id: &str) -> Vec<ScopedPluginAction> {
        if let Some(cached) = self.node_plugins_cache.get(folder_id) {
            return cached.clone();
        }
        self.plugin_quick_actions
            .iter()
            .filter(|a| !a.target_node_id.is_empty() && a.target_node_id == folder_id)
            .cloned()
            .collect()
    }

    pub fn open_plugin_action_modal(
        &mut self,
        action: ScopedPluginAction,
        trigger: String,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.plugin_modal_bools.clear();
        let mut text_idx = 0usize;
        for f in &action.fields {
            if f.kind == "boolean" {
                self.plugin_modal_bools.insert(f.name.clone(), false);
            } else if let Some(inp) = self.plugin_modal_inputs.get(text_idx) {
                inp.update(cx, |st, cx| st.emplace("", cx));
                text_idx += 1;
            }
        }
        self.modal = Some(ActiveModal::PluginAction { action, trigger });
        self.modal_anim.snap(0.);
        self.modal_anim.set_target(1., cx);
        if let Some(first) = self.plugin_modal_inputs.first() {
            let fh = first.focus_handle(cx);
            window.focus(&fh, cx);
        }
        cx.notify();
    }

    pub fn submit_plugin_action(
        &mut self,
        action: ScopedPluginAction,
        trigger: String,
        cx: &mut Context<Self>,
    ) {
        let mut payload = serde_json::Map::new();
        let mut text_idx = 0usize;
        for f in &action.fields {
            if f.kind == "boolean" {
                let val = *self.plugin_modal_bools.get(&f.name).unwrap_or(&false);
                payload.insert(f.name.clone(), serde_json::Value::Bool(val));
            } else {
                let val = self
                    .plugin_modal_inputs
                    .get(text_idx)
                    .map(|e| e.read(cx).as_str().trim().to_string())
                    .unwrap_or_default();
                text_idx += 1;
                if f.required && val.is_empty() {
                    self.push_toast(
                        "Missing field",
                        format!("{} is required.", f.label),
                        Tone::Warning,
                        cx,
                    );
                    return;
                }
                if !val.is_empty() {
                    payload.insert(f.name.clone(), serde_json::Value::String(val));
                }
            }
        }
        self.close_modal(cx);
        let api = self.api.clone();
        let binding_id = action.binding_id.clone();
        let action_id = action.action_id.clone();
        let title = action.cmd_k_title.clone();
        let scope_path = action.scope_path.clone();
        let target_node_id = action.target_node_id.clone();
        self.push_toast(
            format!("Running {title}"),
            format!("Dispatched to Worker Mesh for {scope_path}…"),
            Tone::Accent,
            cx,
        );
        cx.spawn(async move |weak, cx| {
            match api
                .invoke_plugin_action(
                    &binding_id,
                    &action_id,
                    &trigger,
                    serde_json::Value::Object(payload),
                )
                .await
            {
                Ok(run) => {
                    let _ = weak.update(cx, |this, cx| {
                        if matches!(run.status.as_str(), "queued" | "running") {
                            if !this.active_plugin_runs.iter().any(|r| r.id == run.id) {
                                this.active_plugin_runs.insert(0, run.clone());
                            }
                        } else if run.status == "done" {
                            this.seen_plugin_run_ids.insert(run.id.clone());
                            if !target_node_id.is_empty() {
                                if this.active_folder_id().as_deref() == Some(target_node_id.as_str()) {
                                    this.fetch_folder(target_node_id.clone(), cx);
                                } else {
                                    this.folder_cache.remove(&target_node_id);
                                    this.folder_meta_cache.remove(&target_node_id);
                                }
                            }
                            let saved = if run.created_filename.is_empty() {
                                format!("Completed in {}ms", run.run_ms)
                            } else {
                                format!("Saved {} to {}", run.created_filename, scope_path)
                            };
                            this.push_toast(title, saved, Tone::Success, cx);
                        } else if run.status == "failed" {
                            this.seen_plugin_run_ids.insert(run.id.clone());
                            this.push_toast(format!("{title} failed"), run.error, Tone::Danger, cx);
                        }
                        this.fetch_plugins(cx);
                        cx.notify();
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast(format!("{title} failed"), e.message, Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn submit_create_plugin_binding(&mut self, plugin_id: String, cx: &mut Context<Self>) {
        let scope = self.plugin_bind_scope_input.read(cx).as_str().trim().to_string();
        let label = self.plugin_bind_label_input.read(cx).as_str().trim().to_string();
        let recursive = self.plugin_bind_recursive;
        if scope.is_empty() {
            self.push_toast(
                "Folder path required",
                "Enter a Drive folder path like /public/memes or /private/clips.",
                Tone::Warning,
                cx,
            );
            return;
        }
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            match api.create_plugin_binding(&plugin_id, &scope, &label, recursive).await {
                Ok(b) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.plugin_bind_scope_input.update(cx, |st, cx| st.emplace("", cx));
                        this.plugin_bind_label_input.update(cx, |st, cx| st.emplace("", cx));
                        this.node_plugins_cache.clear();
                        this.fetch_plugins(cx);
                        this.push_toast(
                            "Plugin bound",
                            format!("{} bound to {}", b.plugin_name, b.scope_path),
                            Tone::Success,
                            cx,
                        );
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Bind failed", e.message, Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn toggle_plugin_binding(&mut self, id: String, enabled: bool, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if api.set_plugin_binding_enabled(&id, enabled).await.is_ok() {
                let _ = weak.update(cx, |this, cx| {
                    this.node_plugins_cache.clear();
                    this.fetch_plugins(cx);
                });
            }
        })
        .detach();
    }

    pub fn delete_plugin_binding(&mut self, id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if api.delete_plugin_binding(&id).await.is_ok() {
                let _ = weak.update(cx, |this, cx| {
                    this.node_plugins_cache.clear();
                    this.fetch_plugins(cx);
                    this.push_toast("Binding removed", id, Tone::Neutral, cx);
                });
            }
        })
        .detach();
    }

    pub fn toggle_seal(&mut self, node: DriveNode, cx: &mut Context<Self>) {
        let target = !node.sealed;
        let api = self.api.clone();
        let parent = node.parent_id.clone().or_else(|| self.active_folder_id());
        cx.spawn(async move |weak, cx| {
            match api.seal_node(&node.id, target).await {
                Ok(()) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast(
                            if target { "Folder sealed" } else { "Seal removed" },
                            format!("\"{}\" updated.", node.name),
                            Tone::Success,
                            cx,
                        );
                        if let Some(pid) = parent {
                            this.fetch_folder(pid, cx);
                        }
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Seal failed", e.to_string(), Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn trash_node(&mut self, node: DriveNode, cx: &mut Context<Self>) {
        let api = self.api.clone();
        let parent = node.parent_id.clone().or_else(|| self.active_folder_id());
        cx.spawn(async move |weak, cx| {
            match api.trash_node(&node.id).await {
                Ok(()) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.drawer_open = false;
                        this.drawer_anim.set_target(0., cx);
                        this.push_toast("Moved to trash", format!("\"{}\" moved to Trash.", node.name), Tone::Warning, cx);
                        if let Some(pid) = parent {
                            this.fetch_folder(pid, cx);
                        }
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Trash failed", e.to_string(), Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn restore_trashed(&mut self, id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| match api.restore_node(&id).await {
            Ok(_) => {
                let _ = weak.update(cx, |this, cx| {
                    this.trash_items.retain(|n| n.id != id);
                    this.push_toast("Restored", "Item restored back to Drive.", Tone::Success, cx);
                    cx.notify();
                });
            }
            Err(e) => {
                let _ = weak.update(cx, |this, cx| {
                    this.push_toast("Restore failed", e.to_string(), Tone::Danger, cx);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn purge_trashed(&mut self, id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| match api.purge_trash(&id).await {
            Ok(()) => {
                let _ = weak.update(cx, |this, cx| {
                    this.trash_items.retain(|n| n.id != id);
                    this.push_toast("Purged", "Item permanently deleted.", Tone::Success, cx);
                    cx.notify();
                });
            }
            Err(e) => {
                let _ = weak.update(cx, |this, cx| {
                    this.push_toast("Purge failed", e.to_string(), Tone::Danger, cx);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn empty_trash(&mut self, cx: &mut Context<Self>) {
        let ids: Vec<String> = self.trash_items.iter().map(|n| n.id.clone()).collect();
        if ids.is_empty() {
            return;
        }
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let mut deleted = 0usize;
            let mut failed: Option<String> = None;
            for id in ids {
                match api.purge_trash(&id).await {
                    Ok(()) => {
                        deleted += 1;
                        let _ = weak.update(cx, |this, cx| {
                            this.trash_items.retain(|n| n.id != id);
                            cx.notify();
                        });
                    }
                    Err(e) => {
                        failed = Some(e.to_string());
                    }
                }
            }
            let _ = weak.update(cx, |this, cx| {
                if let Some(err) = failed {
                    this.push_toast("Empty trash incomplete", err, Tone::Danger, cx);
                } else if deleted > 0 {
                    this.push_toast(
                        "Trash emptied",
                        format!("Permanently purged {deleted} item(s)."),
                        Tone::Success,
                        cx,
                    );
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn add_tag_to_inspected(&mut self, cx: &mut Context<Self>) {
        let tag = self.tag_add_input.read(cx).as_str().trim().to_string();
        let Some(node) = self.inspector_node.clone() else {
            return;
        };
        if tag.is_empty() {
            return;
        }
        self.tag_add_input.update(cx, |st, cx| st.emplace("", cx));
        let api = self.api.clone();
        let parent = node.parent_id.clone().or_else(|| self.active_folder_id());
        cx.spawn(async move |weak, cx| {
            if api.add_tag(&node.id, &tag).await.is_ok() {
                let _ = weak.update(cx, |this, cx| {
                    if let Some(n) = &mut this.inspector_node {
                        if !n.tags.contains(&tag) {
                            n.tags.push(tag.clone());
                        }
                    }
                    if let Some(pid) = parent {
                        this.fetch_folder(pid, cx);
                    }
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn create_personal_token(&mut self, read_only: bool, cx: &mut Context<Self>) {
        let name = self.token_name_input.read(cx).as_str().trim().to_string();
        if name.is_empty() {
            self.push_toast("Label required", "Give your token a descriptive name.", Tone::Warning, cx);
            return;
        }
        self.token_name_input.update(cx, |st, cx| st.emplace("", cx));
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            match api.create_token(&TokenIn { name, read_only }).await {
                Ok(tok) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.newly_created_token = tok.token.clone();
                        this.tokens.insert(0, tok);
                        this.push_toast("Token created", "Copy your new secret token now.", Tone::Success, cx);
                        cx.notify();
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Token failed", e.to_string(), Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn check_updates(&mut self, force: bool, cx: &mut Context<Self>) {
        self.server_update_busy = true;
        self.server_update_msg = None;
        #[cfg(not(target_family = "wasm"))]
        {
            self.desktop_update_busy = true;
            self.desktop_update_msg = None;
        }
        cx.notify();

        // Only an admin can make the server check for a release; anyone
        // else reads the state the last check left.
        let force = force && self.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false);
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.system_update_check(force).await;
            let _ = weak.update(cx, |this, cx| {
                this.server_update_busy = false;
                match res {
                    Ok(st) => {
                        this.server_update = Some(st);
                        this.server_update_msg = None;
                    }
                    Err(e) => {
                        this.server_update_msg = Some(format!("Server check failed: {e}"));
                    }
                }
                cx.notify();
            });
        })
        .detach();

        #[cfg(not(target_family = "wasm"))]
        {
            let (tx, rx) = std::sync::mpsc::channel();
            std::thread::spawn(move || {
                let _ = tx.send(crate::updater::check_desktop_update());
            });
            cx.spawn(async move |weak, cx| {
                loop {
                    match rx.try_recv() {
                        Ok(res) => {
                            let _ = weak.update(cx, |this, cx| {
                                this.desktop_update_busy = false;
                                match res {
                                    Ok(st) => {
                                        this.desktop_update = Some(st);
                                        this.desktop_update_msg = None;
                                    }
                                    Err(e) => {
                                        this.desktop_update_msg = Some(e);
                                    }
                                }
                                cx.notify();
                            });
                            break;
                        }
                        Err(std::sync::mpsc::TryRecvError::Empty) => {
                            cx.background_executor().timer(Duration::from_millis(60)).await;
                        }
                        Err(_) => break,
                    }
                }
            })
            .detach();
        }
    }

    pub fn save_server_update_config(
        &mut self,
        auto_update: bool,
        channel: String,
        wait_for_idle: bool,
        cx: &mut Context<Self>,
    ) {
        if self.server_update_busy {
            return;
        }
        let interval = if channel == "nightly" { 5 } else { 15 };
        let cfg = SystemUpdateConfigIn {
            auto_update,
            channel,
            wait_for_idle,
            check_interval_minutes: interval,
        };
        self.server_update_busy = true;
        self.server_update_msg = Some("Saving Smart Auto-Update settings…".into());
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.system_update_set_config(&cfg).await;
            let _ = weak.update(cx, |this, cx| {
                this.server_update_busy = false;
                match res {
                    Ok(st) => {
                        this.server_update = Some(st);
                        this.server_update_msg = Some(if cfg.auto_update {
                            format!(
                                "Smart Auto-Update enabled ({} channel, {}).",
                                cfg.channel,
                                if cfg.wait_for_idle { "waits for idle" } else { "applies immediately" }
                            )
                        } else {
                            "Smart Auto-Update paused (manual updates).".into()
                        });
                    }
                    Err(e) => {
                        this.server_update_msg = Some(format!("Failed to save update settings: {e}"));
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn apply_server_update(&mut self, cx: &mut Context<Self>) {
        if self.server_update_busy {
            return;
        }
        self.server_update_busy = true;
        self.server_update_msg = Some("Downloading & verifying server update…".into());
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.system_update_apply().await;
            let _ = weak.update(cx, |this, cx| {
                this.server_update_busy = false;
                match res {
                    Ok(out) => {
                        if out.restarting {
                            this.server_update_msg = Some(format!(
                                "Updated server to v{} — restarting service…",
                                out.latest_version
                            ));
                        } else {
                            this.server_update_msg = Some(format!(
                                "Server is already on v{}.",
                                out.current_version
                            ));
                        }
                    }
                    Err(e) => {
                        this.server_update_msg = Some(format!("Server update failed: {e}"));
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn apply_desktop_update(&mut self, cx: &mut Context<Self>) {
        let Some(st) = self.desktop_update.clone() else {
            return;
        };
        if self.desktop_update_busy {
            return;
        }
        self.desktop_update_busy = true;
        self.desktop_update_msg = Some(format!("Downloading v{}…", st.latest_version));
        cx.notify();
        let (tx, rx) = std::sync::mpsc::channel();
        std::thread::spawn(move || {
            let _ = tx.send(crate::updater::install_desktop_update(&st));
        });
        cx.spawn(async move |weak, cx| {
            loop {
                match rx.try_recv() {
                    Ok(res) => {
                        let _ = weak.update(cx, |this, cx| {
                            this.desktop_update_busy = false;
                            match res {
                                Ok(msg) => this.desktop_update_msg = Some(msg),
                                Err(err) => this.desktop_update_msg = Some(err),
                            }
                            cx.notify();
                        });
                        break;
                    }
                    Err(std::sync::mpsc::TryRecvError::Empty) => {
                        cx.background_executor().timer(Duration::from_millis(80)).await;
                    }
                    Err(_) => break,
                }
            }
        })
        .detach();
    }

    pub fn fetch_devices(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if let Ok(r) = api.list_devices().await {
                let _ = weak.update(cx, |this, cx| {
                    this.devices = r.items;
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn revoke_device(&mut self, id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if api.revoke_device(&id).await.is_ok() {
                let _ = weak.update(cx, |this, cx| {
                    this.devices.retain(|d| d.id != id);
                    this.push_toast("Device revoked", "Desktop mount access revoked.", Tone::Neutral, cx);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    pub fn submit_change_password(&mut self, cx: &mut Context<Self>) {
        let cur = self.pw_cur_input.read(cx).as_str().to_string();
        let new_pw = self.pw_new_input.read(cx).as_str().to_string();
        let cfm = self.pw_confirm_input.read(cx).as_str().to_string();
        if cur.is_empty() || new_pw.is_empty() {
            self.pw_error = Some("Enter both your current password and a new password.".into());
            cx.notify();
            return;
        }
        if new_pw.len() < 8 {
            self.pw_error = Some("New password must be at least 8 characters.".into());
            cx.notify();
            return;
        }
        if new_pw != cfm {
            self.pw_error = Some("New password and confirmation do not match.".into());
            cx.notify();
            return;
        }
        self.pw_busy = true;
        self.pw_error = None;
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.change_password(&cur, &new_pw).await;
            let _ = weak.update(cx, |this, cx| {
                this.pw_busy = false;
                match res {
                    Ok(()) => {
                        this.pw_cur_input.update(cx, |st, cx| st.emplace("", cx));
                        this.pw_new_input.update(cx, |st, cx| st.emplace("", cx));
                        this.pw_confirm_input.update(cx, |st, cx| st.emplace("", cx));
                        this.push_toast(
                            "Password updated",
                            "Your local sign-in password has been changed.",
                            Tone::Success,
                            cx,
                        );
                    }
                    Err(e) => {
                        this.pw_error = Some(e.to_string());
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn is_node_highlighted(&self, node_id: &str) -> bool {
        if self.selected_node_id.as_deref() == Some(node_id)
            || self.selected_node_ids.contains(node_id)
        {
            return true;
        }
        matches!(
            &self.context_menu,
            Some((_, ContextMenuTarget::Node(n))) if n.id == node_id
        )
    }

    pub fn revoke_personal_token(&mut self, id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if api.revoke_token(&id).await.is_ok() {
                let _ = weak.update(cx, |this, cx| {
                    this.tokens.retain(|t| t.id != id);
                    this.push_toast("Token revoked", "Access token permanently revoked.", Tone::Neutral, cx);
                    cx.notify();
                });
            }
        })
        .detach();
    }

    // ---- Real Uploads & Downloads ----

    pub fn upload_synthetic_sample(&mut self, cx: &mut Context<Self>) {
        #[cfg(target_family = "wasm")]
        {
            let idx = self.next_transfer_id;
            let name = format!("Tower_Alpha_Study_{idx:02}.usdz");
            if let Some(file) = crate::browser_bridge::make_synthetic_file(
                &name,
                "model/vnd.usdz+zip",
                2 * 1024 * 1024,
            ) {
                self.handle_dropped_files(vec![file], cx);
            }
        }
        #[cfg(not(target_family = "wasm"))]
        {
            let _ = cx;
        }
    }

    pub fn handle_dropped_files(&mut self, files: Vec<DroppedFile>, cx: &mut Context<Self>) {
        let Some(parent_id) = self
            .upload_target_folder
            .take()
            .or_else(|| self.active_folder_id())
        else {
            self.push_toast("Sign in first", "Sign in to upload files to Drive.", Tone::Warning, cx);
            return;
        };
        let has_nested = files.iter().any(|f| dropped_file_rel_path(f).is_some());
        if !has_nested {
            for file in files {
                self.start_real_upload(parent_id.clone(), file, cx);
            }
            return;
        }
        let api = self.api.clone();
        self.push_toast(
            "Uploading folder",
            format!("Creating folder hierarchy for {} files…", files.len()),
            Tone::Info,
            cx,
        );
        cx.spawn(async move |weak, cx| {
            let mut dir_cache: std::collections::HashMap<String, String> = std::collections::HashMap::new();
            dir_cache.insert(String::new(), parent_id.clone());

            for file in files {
                let mut target_folder = parent_id.clone();
                if let Some(rel) = dropped_file_rel_path(&file) {
                    let parts: Vec<&str> = rel.split('/').filter(|s| !s.is_empty()).collect();
                    if parts.len() > 1 {
                        let mut cur_path = String::new();
                        let mut cur_id = parent_id.clone();
                        for seg in &parts[..parts.len() - 1] {
                            if !cur_path.is_empty() {
                                cur_path.push('/');
                            }
                            cur_path.push_str(seg);
                            if let Some(cached) = dir_cache.get(&cur_path) {
                                cur_id = cached.clone();
                                continue;
                            }
                            match api.create_folder(&cur_id, seg).await {
                                Ok(node) => {
                                    cur_id = node.id.clone();
                                    dir_cache.insert(cur_path.clone(), cur_id.clone());
                                }
                                Err(_) => {
                                    if let Ok(page) = api.children_page(&cur_id, None, 2000).await {
                                        if let Some(existing) = page.items.iter().find(|n| n.is_folder() && n.name == *seg) {
                                            cur_id = existing.id.clone();
                                            dir_cache.insert(cur_path.clone(), cur_id.clone());
                                        }
                                    }
                                }
                            }
                        }
                        target_folder = cur_id;
                    }
                }
                let _ = weak.update(cx, |this, cx| {
                    this.start_real_upload(target_folder, file, cx);
                });
            }
        })
        .detach();
    }

    #[cfg(target_family = "wasm")]
    fn start_real_upload(&mut self, parent_id: String, file: web_sys::File, cx: &mut Context<Self>) {
        let id = self.next_transfer_id;
        self.next_transfer_id += 1;
        let name = file.name();
        let total = file.size().max(0.0) as u64;
        let mime = {
            let m = file.type_();
            if m.is_empty() {
                "application/octet-stream".into()
            } else {
                m
            }
        };
        let dummy_node = DriveNode {
            name: name.clone(),
            mime: mime.clone(),
            kind: "file".into(),
            ..Default::default()
        };
        let kind = file_kind_for(&dummy_node);
        let dest = self
            .current_folder_node
            .as_ref()
            .map(|n| format!("Drive/{}", n.name))
            .unwrap_or_else(|| "Drive".into());

        let now = cx.background_executor().now();
        self.transfers.insert(
            0,
            RealTransfer {
                id,
                name: name.clone().into(),
                destination: dest.into(),
                kind,
                direction: TransferDirection::Upload,
                status: TransferStatus::Uploading,
                loaded_bytes: 0,
                total_bytes: total.max(1),
                progress: 0.02,
                speed_mbps: 0.0,
                started_at: now,
                speed_history: vec![0., 0.],
                error: None,
            },
        );
        self.dock_dismissed = false;
        self.sync_transfer_dock(cx);
        cx.notify();

        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let init_res = api
                .init_upload(&UploadIn {
                    parent_id: parent_id.clone(),
                    name: name.clone(),
                    size: total as i64,
                    mime,
                    conflict: "rename".into(),
                })
                .await;

            let init = match init_res {
                Ok(i) => i,
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.fail_transfer(id, e.to_string(), cx);
                    });
                    return;
                }
            };

            let put_result: Result<Option<Vec<CompletedPart>>, ApiError> =
                if init.method == "multipart" {
                    let part_size = init.part_size.unwrap_or(5 * 1024 * 1024).max(1) as u64;
                    let part_count = init.part_count.unwrap_or_else(|| {
                        ((total + part_size - 1) / part_size).max(1) as i32
                    });
                    let mut parts_map: HashMap<i32, UploadPartUrl> = init
                        .parts
                        .into_iter()
                        .map(|p| (p.number, p))
                        .collect();
                    let mut completed = Vec::new();
                    let mut uploaded_base: u64 = 0;

                    let mut err_out: Option<ApiError> = None;
                    for pnum in 1..=part_count {
                        let part_info = if let Some(p) = parts_map.remove(&pnum) {
                            p
                        } else {
                            match api.upload_part_urls(&init.upload_id, &[pnum]).await {
                                Ok(mut list) if !list.is_empty() => list.remove(0),
                                Ok(_) => {
                                    err_out = Some(ApiError {
                                        status: 0,
                                        code: "parts".into(),
                                        message: "No upload part URL returned".into(),
                                    });
                                    break;
                                }
                                Err(e) => {
                                    err_out = Some(e);
                                    break;
                                }
                            }
                        };
                        let start = (pnum as u64 - 1) * part_size;
                        let end = (start + part_size).min(total);
                        let slice = match file.slice_with_f64_and_f64(start as f64, end as f64) {
                            Ok(b) => b,
                            Err(_) => {
                                err_out = Some(ApiError {
                                    status: 0,
                                    code: "slice".into(),
                                    message: "Failed to slice file chunk".into(),
                                });
                                break;
                            }
                        };
                        let w_prog = weak.clone();
                        let cx_prog = cx.clone();
                        let base = uploaded_base;
                        let tot_all = total.max(1);
                        match api
                            .put_blob_with_progress(
                                &part_info.url,
                                &part_info.headers,
                                slice,
                                move |loaded, _| {
                                    let mut c = cx_prog.clone();
                                    let _ = w_prog.update(&mut c, |this, cx| {
                                        this.update_transfer_progress(id, base + loaded, tot_all, cx);
                                    });
                                },
                            )
                            .await
                        {
                            Ok(etag) => {
                                uploaded_base = end;
                                completed.push(CompletedPart {
                                    number: pnum,
                                    etag,
                                });
                            }
                            Err(e) => {
                                err_out = Some(e);
                                break;
                            }
                        }
                    }
                    if let Some(e) = err_out {
                        Err(e)
                    } else {
                        Ok(Some(completed))
                    }
                } else {
                    let url = init.url.clone().unwrap_or_default();
                    let w_prog = weak.clone();
                    let cx_prog = cx.clone();
                    let blob: web_sys::Blob = file.into();
                    let tot_all = total.max(1);
                    api.put_blob_with_progress(&url, &init.headers, blob, move |loaded, _| {
                        let mut c = cx_prog.clone();
                                    let _ = w_prog.update(&mut c, |this, cx| {
                            this.update_transfer_progress(id, loaded, tot_all, cx);
                        });
                    })
                    .await
                    .map(|_| None)
                };

            let parts_opt = match put_result {
                Ok(p) => p,
                Err(e) => {
                    let _ = api.abort_upload(&init.upload_id).await;
                    let _ = weak.update(cx, |this, cx| {
                        this.fail_transfer(id, e.to_string(), cx);
                    });
                    return;
                }
            };

            let _ = weak.update(cx, |this, cx| {
                if let Some(t) = this.transfers.iter_mut().find(|x| x.id == id) {
                    t.status = TransferStatus::Hashing;
                    t.progress = 0.96;
                }
                cx.notify();
            });

            match api
                .complete_upload(&init.upload_id, parts_opt.as_deref())
                .await
            {
                Ok(created) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.finish_transfer(id, cx);
                        this.fetch_folder(parent_id, cx);
                        this.push_toast(
                            "Upload complete",
                            format!("Stored \"{}\" in Drive.", created.name),
                            Tone::Success,
                            cx,
                        );
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.fail_transfer(id, e.to_string(), cx);
                    });
                }
            }
        })
        .detach();
    }

    #[cfg(not(target_family = "wasm"))]
    fn start_real_upload(&mut self, _parent_id: String, _file: DroppedFile, _cx: &mut Context<Self>) {}

    pub fn start_real_download(&mut self, node: DriveNode, cx: &mut Context<Self>) {
        let url = self.api.download_url(&node.id);
        let kind = file_kind_for(&node);
        self.start_url_download(url, node.name, node.size.max(0) as u64, kind, cx);
    }

    pub fn start_url_download(
        &mut self,
        url: String,
        name: String,
        expected_bytes: u64,
        kind: FileKind,
        cx: &mut Context<Self>,
    ) {
        let id = self.next_transfer_id;
        self.next_transfer_id += 1;
        let now = cx.background_executor().now();
        self.transfers.insert(
            0,
            RealTransfer {
                id,
                name: name.clone().into(),
                destination: "Local Downloads".into(),
                kind,
                direction: TransferDirection::Download,
                status: TransferStatus::Uploading,
                loaded_bytes: 0,
                total_bytes: expected_bytes.max(1),
                progress: 0.04,
                speed_mbps: 0.0,
                started_at: now,
                speed_history: vec![0., 0.],
                error: None,
            },
        );
        self.dock_dismissed = false;
        self.sync_transfer_dock(cx);
        cx.notify();

        #[cfg(target_family = "wasm")]
        {
            let api = self.api.clone();
            cx.spawn(async move |weak, cx| {
                let w_prog = weak.clone();
                let cx_prog = cx.clone();
                match api
                    .download_with_progress(&url, &name, expected_bytes, move |rec, tot| {
                        let mut c = cx_prog.clone();
                                    let _ = w_prog.update(&mut c, |this, cx| {
                            this.update_transfer_progress(id, rec, tot, cx);
                        });
                    })
                    .await
                {
                    Ok(_) => {
                        let _ = weak.update(cx, |this, cx| {
                            this.finish_transfer(id, cx);
                            this.push_toast(
                                "Download saved",
                                format!("Downloaded \"{name}\"."),
                                Tone::Success,
                                cx,
                            );
                        });
                    }
                    Err(e) => {
                        let _ = weak.update(cx, |this, cx| {
                            this.fail_transfer(id, e.to_string(), cx);
                        });
                    }
                }
            })
            .detach();
        }
        #[cfg(not(target_family = "wasm"))]
        {
            let _ = url;
        }
    }

    fn update_transfer_progress(&mut self, id: u64, loaded: u64, total: u64, cx: &mut Context<Self>) {
        let now = cx.background_executor().now();
        if let Some(t) = self.transfers.iter_mut().find(|x| x.id == id) {
            t.loaded_bytes = loaded;
            t.total_bytes = total.max(1);
            t.progress = (loaded as f32 / t.total_bytes as f32).clamp(0.02, 0.99);
            let secs = now.saturating_duration_since(t.started_at).as_secs_f32().max(0.05);
            t.speed_mbps = ((loaded as f32) / (1024.0 * 1024.0)) / secs;
            t.speed_history.push(t.speed_mbps);
            if t.speed_history.len() > 16 {
                t.speed_history.remove(0);
            }
        }
        self.record_throughput_sample(now);
        cx.notify();
    }

    fn finish_transfer(&mut self, id: u64, cx: &mut Context<Self>) {
        if let Some(t) = self.transfers.iter_mut().find(|x| x.id == id) {
            t.status = TransferStatus::Completed;
            t.loaded_bytes = t.total_bytes;
            t.progress = 1.0;
            t.speed_mbps = 0.0;
        }
        self.record_throughput_sample(cx.background_executor().now());
        self.sync_transfer_dock(cx);
        cx.notify();
    }

    fn fail_transfer(&mut self, id: u64, msg: String, cx: &mut Context<Self>) {
        if let Some(t) = self.transfers.iter_mut().find(|x| x.id == id) {
            t.status = TransferStatus::Failed;
            t.speed_mbps = 0.0;
            t.error = Some(msg);
        }
        self.sync_transfer_dock(cx);
        cx.notify();
    }

    fn record_throughput_sample(&mut self, now: Instant) {
        if now.saturating_duration_since(self.last_sample_push).as_secs_f32() < 0.12 {
            return;
        }
        self.last_sample_push = now;
        let up: f32 = self
            .transfers
            .iter()
            .filter(|t| t.status == TransferStatus::Uploading && t.direction == TransferDirection::Upload)
            .map(|t| t.speed_mbps)
            .sum();
        let dn: f32 = self
            .transfers
            .iter()
            .filter(|t| t.status == TransferStatus::Uploading && t.direction == TransferDirection::Download)
            .map(|t| t.speed_mbps)
            .sum();
        self.upload_history.push(up);
        if self.upload_history.len() > 28 {
            self.upload_history.remove(0);
        }
        self.download_history.push(dn);
        if self.download_history.len() > 28 {
            self.download_history.remove(0);
        }
        self.throughput_history.push((up + dn).max(0.5));
        if self.throughput_history.len() > 28 {
            self.throughput_history.remove(0);
        }
    }

    // ---- Inspector, Context Menu, Command Palette ----

    pub fn open_inspector(&mut self, node: DriveNode, cx: &mut Context<Self>) {
        let nid = node.id.clone();
        let is_file = !node.is_folder();
        self.inspector_node = Some(node);
        self.inspector_versions.clear();
        self.drawer_open = true;
        self.drawer_anim.set_target(1., cx);
        cx.notify();
        if is_file {
            let api = self.api.clone();
            cx.spawn(async move |weak, cx| {
                if let Ok(v) = api.versions(&nid).await {
                    let _ = weak.update(cx, |this, cx| {
                        this.inspector_versions = v.items;
                        cx.notify();
                    });
                }
            })
            .detach();
        }
    }

    pub fn close_inspector(&mut self, cx: &mut Context<Self>) {
        self.drawer_open = false;
        self.drawer_anim.set_target(0., cx);
        self.focus_guard.request(self.focus.clone());
        cx.notify();
    }

    pub fn open_context_menu(&mut self, pos: Point<Pixels>, node: DriveNode, cx: &mut Context<Self>) {
        self.context_menu = Some((pos, ContextMenuTarget::Node(node)));
        self.context_menu_selected = None;
        self.context_anim.snap(0.);
        self.context_anim.set_target(1., cx);
        self.focus_guard.request(self.focus.clone());
        cx.notify();
    }

    pub fn open_folder_canvas_menu(
        &mut self,
        pos: Point<Pixels>,
        folder_id: String,
        cx: &mut Context<Self>,
    ) {
        self.context_menu = Some((pos, ContextMenuTarget::FolderCanvas(folder_id)));
        self.context_menu_selected = None;
        self.context_anim.snap(0.);
        self.context_anim.set_target(1., cx);
        self.focus_guard.request(self.focus.clone());
        cx.notify();
    }

    pub fn close_context_menu(&mut self, cx: &mut Context<Self>) {
        self.context_menu = None;
        self.context_menu_selected = None;
        self.context_anim.snap(0.);
        cx.notify();
    }

    pub fn ensure_cluster_map_loaded(
        &mut self,
        folder_id: Option<String>,
        tag: Option<String>,
        cx: &mut Context<Self>,
    ) {
        let space = self.cluster_map_space.clone();
        let key = format!(
            "{}|{}|{}|{}",
            folder_id.as_deref().unwrap_or(""),
            tag.as_deref().unwrap_or(""),
            space.as_deref().unwrap_or(""),
            self.cluster_map_k.unwrap_or(0)
        );
        if self.cluster_map_key == key && (self.cluster_map_data.is_some() || self.cluster_map_loading) {
            return;
        }
        self.cluster_map_key = key.clone();
        self.cluster_map_loading = true;
        self.cluster_map_hovered_idx = None;
        if self.tag_facets.is_none() {
            self.fetch_tag_facets(cx);
        }
        let k = self.cluster_map_k;
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.cluster_map(folder_id.as_deref(), tag.as_deref(), space.as_deref(), k).await;
            let _ = weak.update(cx, |this, cx| {
                if this.cluster_map_key != key {
                    return;
                }
                this.cluster_map_loading = false;
                if let Ok(cm) = res {
                    this.cluster_map_data = Some(cm);
                }
                cx.notify();
            });
        })
        .detach();
    }

    fn ensure_palette_shimmer_loop(&mut self, cx: &mut Context<Self>) {
        if self.palette_shimmer_running {
            return;
        }
        self.palette_shimmer_running = true;
        cx.spawn(async move |weak, cx| loop {
            cx.background_executor()
                .timer(Duration::from_millis(32))
                .await;
            let keep = weak
                .update(cx, |this, cx| {
                    if !this.palette_open || !this.palette_search_busy {
                        this.palette_shimmer_running = false;
                        return false;
                    }
                    cx.notify();
                    true
                })
                .unwrap_or(false);
            if !keep {
                break;
            }
        })
        .detach();
    }


    pub fn fetch_extensions_overview(&mut self, cx: &mut Context<Self>) {
        self.extensions_loading = true;
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.extensions_overview().await;
            let _ = weak.update(cx, |this, cx| {
                this.extensions_loading = false;
                if let Ok(ov) = res {
                    this.extensions_overview = Some(ov);
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn toggle_extension_stage(
        &mut self,
        ext_id: String,
        stage_id: String,
        enabled: bool,
        cx: &mut Context<Self>,
    ) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.update_extension_stage(&ext_id, &stage_id, enabled).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(ov) => {
                        this.extensions_overview = Some(ov);
                        this.push_toast(
                            "Extension updated",
                            format!("{stage_id} {}", if enabled { "enabled" } else { "disabled" }),
                            Tone::Success,
                            cx,
                        );
                    }
                    Err(e) => {
                        this.push_toast("Update failed", e.to_string(), Tone::Danger, cx);
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn start_extension_run(&mut self, input: StartEnrichmentRunIn, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.start_enrichment_run(&input).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(run) => {
                        this.push_toast(
                            "Extension job started",
                            format!("{} ({} files)", run.scope_label, run.total),
                            Tone::Info,
                            cx,
                        );
                        this.fetch_extensions_overview(cx);
                    }
                    Err(e) => {
                        this.push_toast("Job failed", e.to_string(), Tone::Danger, cx);
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn fetch_viewer_enrichment(&mut self, node_id: String, cx: &mut Context<Self>) {
        self.viewer_enrichment = None;
        self.viewer_similar.clear();
        self.viewer_enrichment_loading = true;
        self.viewer_enriching = false;
        let api = self.api.clone();
        let nid = node_id.clone();
        cx.spawn(async move |weak, cx| {
            let enr_res = api.node_enrichment(&nid).await;
            let sim_res = api.similar_nodes(&nid, "hybrid", 8).await;
            let _ = weak.update(cx, |this, cx| {
                if this.viewer_node.as_ref().map(|n| n.id.as_str()) != Some(nid.as_str()) {
                    return;
                }
                this.viewer_enrichment_loading = false;
                if let Ok(enr) = enr_res {
                    let has_rich = !enr.description.is_empty()
                        || !enr.transcript_segments.is_empty()
                        || !enr.transcript.is_empty()
                        || !enr.ocr_text.is_empty()
                        || enr.music.is_some()
                        || !enr.entities.is_empty();
                    if has_rich {
                        this.viewer_intel_open = true;
                    }
                    this.viewer_enrichment = Some(enr);
                }
                if let Ok(sim) = sim_res {
                    this.viewer_similar = sim;
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn trigger_viewer_enrich(&mut self, node_id: String, force: bool, cx: &mut Context<Self>) {
        if self.viewer_enriching {
            return;
        }
        self.viewer_enriching = true;
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.enrich_node(&node_id, force).await;
            let sim_res = api.similar_nodes(&node_id, "hybrid", 8).await;
            let _ = weak.update(cx, |this, cx| {
                this.viewer_enriching = false;
                match res {
                    Ok(enr) => {
                        if this.viewer_node.as_ref().map(|n| n.id.as_str()) == Some(node_id.as_str()) {
                            this.viewer_enrichment = Some(enr);
                            this.viewer_intel_open = true;
                            if let Ok(sim) = sim_res {
                                this.viewer_similar = sim;
                            }
                        }
                        this.push_toast("Enrichment complete", "Updated metadata & embeddings", Tone::Success, cx);
                    }
                    Err(e) => {
                        this.push_toast("Enrichment failed", e.to_string(), Tone::Danger, cx);
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }


    pub fn local_device_fingerprint(&self) -> String {
        let s = if self.local_device_sign_pk.len() > 14 {
            &self.local_device_sign_pk[..14]
        } else {
            &self.local_device_sign_pk
        };
        let k = if self.local_device_kem_pk.len() > 14 {
            &self.local_device_kem_pk[..14]
        } else {
            &self.local_device_kem_pk
        };
        format!("{} · sign:{s}… · xwing:{k}…", self.local_device_id)
    }

    pub fn fetch_v3_federation_state(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let vlt = api.list_vault_folders().await.unwrap_or_default();
            let pks = api.list_passkeys().await.unwrap_or_default();
            let inb = api.list_federated_inbox().await.unwrap_or_default();
            let _ = weak.update(cx, |this, cx| {
                this.vault_folders = vlt;
                this.passkeys = pks;
                this.federated_inbox = inb;
                cx.notify();
            });
        })
        .detach();
    }

    pub fn direct_connect_server_action(&mut self, cx: &mut Context<Self>) {
        let raw_url = self.direct_srv_url_input.read(cx).as_str().trim().trim_end_matches('/').to_string();
        let user = self.direct_srv_user_input.read(cx).as_str().trim().to_string();
        let pass = self.direct_srv_pw_input.read(cx).as_str().to_string();
        if raw_url.is_empty() || user.is_empty() || pass.is_empty() {
            self.push_toast("Connect Drive", "Enter server URL, username, and password", Tone::Warning, cx);
            return;
        }
        let url = if raw_url.starts_with("http://") || raw_url.starts_with("https://") {
            raw_url
        } else {
            format!("https://{raw_url}")
        };
        self.push_toast("Connecting Drive", format!("Authenticating to {url}..."), Tone::Info, cx);
        let cli = ApiClient::with_base_url(url.clone());
        cx.spawn(async move |weak, cx| {
            let res = cli.login_with_token(&user, &pass).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(out) => {
                        let sid = out.server.as_ref().map(|d| d.server_id.clone()).filter(|s| !s.is_empty()).unwrap_or_else(|| url.clone());
                        let dname = out.server.as_ref().map(|d| d.display_name.clone()).filter(|s| !s.is_empty()).unwrap_or_else(|| url.clone());
                        let spk = out.server.as_ref().map(|d| d.sign_pubkey.clone()).unwrap_or_default();
                        let prof = SavedServerProfile {
                            server_id: sid.clone(),
                            display_name: dname.clone(),
                            base_url: url.clone(),
                            token: Some(out.token.clone()),
                            sign_pubkey: spk,
                            user_handle: out.user.display_name().to_string(),
                            is_home: false,
                            federated_from: None,
                        };
                        this.saved_servers.retain(|s| s.server_id != prof.server_id && s.base_url != prof.base_url);
                        this.saved_servers.push(prof);
                        crate::browser_bridge::save_saved_servers(&this.saved_servers);
                        this.active_server_id = Some(sid);
                        this.api = ApiClient::with_base_url_and_token(url, Some(out.token));
                        this.push_toast("Connected Drive", format!("Switched to {dname}"), Tone::Success, cx);
                        this.navigate(Route::Drive { folder_id: None }, cx);
                        this.boot_session(cx);
                    }
                    Err(e) => this.push_toast("Connection Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn mount_active_server_disk_action(&mut self, cx: &mut Context<Self>) {
        self.remount_disk_action(String::new(), String::new(), cx);
    }

    pub fn unmount_disk_action(&mut self, server_id: String, mount_point: String, cx: &mut Context<Self>) {
        self.unmount_disk_by_id_action(String::new(), server_id, mount_point, cx);
    }

    pub fn refresh_live_mounts_action(&mut self, cx: &mut Context<Self>) {
        if self.mount_busy {
            return;
        }
        self.mount_busy = true;
        self.mount_busy_msg = Some("Scanning active OS volumes...".into());
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let (live, env) = crate::disk_mount::run_bg(|| {
                (
                    crate::disk_mount::detect_live_os_mounts(),
                    crate::disk_mount::detect_mount_environment(),
                )
            })
            .await;
            let _ = weak.update(cx, |this, cx| {
                this.mount_busy = false;
                this.mount_busy_msg = None;
                this.live_os_mounts = live;
                this.mount_env = env;
                for m in &mut this.mounted_disks {
                    m.mounted = this.live_os_mounts.iter().any(|o| o.mount_point == m.mount_point);
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn mount_custom_disk_action(&mut self, cx: &mut Context<Self>) {
        let custom_vol = self.mount_vol_name_input.read(cx).as_str().trim().to_string();
        let subpath = self.mount_subpath_input.read(cx).as_str().trim().to_string();
        self.remount_disk_action(custom_vol, subpath, cx);
    }

    pub fn remount_disk_action(&mut self, custom_vol: String, subpath: String, cx: &mut Context<Self>) {
        if self.mount_busy {
            return;
        }
        let api = self.api.clone();
        let srv_id = self.active_server_id.clone().unwrap_or_else(|| "home".into());
        let disp_name = self
            .federation_overview
            .as_ref()
            .map(|o| o.server.display_name.clone())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "Pock Drive".into());
        let vol_name = if custom_vol.trim().is_empty() {
            disp_name.clone()
        } else {
            custom_vol.trim().to_string()
        };
        let label = format!("Disk Mount ({vol_name})");
        self.mount_busy = true;
        self.mount_busy_msg = Some(format!("Issuing mount token for '{vol_name}'..."));
        cx.notify();

        cx.spawn(async move |weak, cx| {
            let tok_res = api.issue_desktop_mount_token(&label).await;
            let mt = match tok_res {
                Ok(mt) => mt,
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.mount_busy = false;
                        this.mount_busy_msg = None;
                        this.push_toast("Mount Token Error", e.message, Tone::Danger, cx);
                        cx.notify();
                    });
                    return;
                }
            };

            let backend_choice = weak
                .update(cx, |this, cx| {
                    let b = this.selected_mount_backend;
                    let eff = b.resolve_effective(&this.mount_env);
                    this.mount_busy_msg = Some(format!("Mounting '{vol_name}' via {}...", eff.label()));
                    cx.notify();
                    b
                })
                .unwrap_or(crate::disk_mount::MountBackend::Auto);

            let srv_id_bg = srv_id.clone();
            let disp_bg = disp_name.clone();
            let vol_bg = vol_name.clone();
            let sub_bg = subpath.clone();
            let lan_override = weak
                .update(cx, |this, _| {
                    if this.lan_fast_path_enabled {
                        this.matched_lan_server()
                            .map(|s| format!("http://{}:{}/dav", s.ip, s.lan_http_port))
                    } else {
                        None
                    }
                })
                .ok()
                .flatten();
            let dav_bg = lan_override.unwrap_or_else(|| mt.dav_url.clone());
            let token_bg = mt.token.clone();
            let sftp_port_bg = mt.sftp_port;

            let (mount_res, live, env) = crate::disk_mount::run_bg(move || {
                let r = crate::disk_mount::mount_with_backend(
                    backend_choice,
                    &srv_id_bg,
                    &disp_bg,
                    &vol_bg,
                    &sub_bg,
                    &dav_bg,
                    &token_bg,
                    sftp_port_bg,
                );
                let live = crate::disk_mount::detect_live_os_mounts();
                let env = crate::disk_mount::detect_mount_environment();
                (r, live, env)
            })
            .await;

            let _ = weak.update(cx, |this, cx| {
                this.mount_busy = false;
                this.mount_busy_msg = None;
                this.live_os_mounts = live;
                this.mount_env = env;
                match mount_res {
                    Ok(st) => {
                        let msg = st.status_msg.clone();
                        this.mounted_disks.retain(|m| m.id != st.id && m.mount_point != st.mount_point);
                        this.mounted_disks.push(st);
                        crate::disk_mount::save_persisted_mounts(&this.mounted_disks);
                        this.push_toast("Volume Mounted", msg, Tone::Success, cx);
                    }
                    Err(e) => this.push_toast("Mount Failed", e, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn unmount_disk_by_id_action(&mut self, mount_id: String, server_id: String, mount_point: String, cx: &mut Context<Self>) {
        if self.mount_busy {
            return;
        }
        let is_live = self.live_os_mounts.iter().any(|o| o.mount_point == mount_point);
        self.mount_busy = true;
        self.mount_busy_msg = Some(format!("Detaching {mount_point}..."));
        cx.notify();

        cx.spawn(async move |weak, cx| {
            let mp_bg = mount_point.clone();
            let (umount_res, live) = crate::disk_mount::run_bg(move || {
                let r = if is_live {
                    crate::disk_mount::unmount_server_disk(&mp_bg)
                } else {
                    Ok(())
                };
                let live = crate::disk_mount::detect_live_os_mounts();
                (r, live)
            })
            .await;

            let _ = weak.update(cx, |this, cx| {
                this.mount_busy = false;
                this.mount_busy_msg = None;
                this.live_os_mounts = live;
                match umount_res {
                    Ok(()) => {
                        this.mounted_disks.retain(|m| {
                            if !mount_id.is_empty() {
                                m.id != mount_id && m.mount_point != mount_point
                            } else {
                                m.server_id != server_id && m.mount_point != mount_point
                            }
                        });
                        crate::disk_mount::save_persisted_mounts(&this.mounted_disks);
                        this.push_toast("Volume Detached", format!("Removed {mount_point}"), Tone::Success, cx);
                    }
                    Err(e) => this.push_toast("Unmount Failed", e, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }


    pub fn fetch_photos(&mut self, cx: &mut Context<Self>) {
        if self.photos_loading {
            return;
        }
        self.photos_loading = true;
        let api = self.api.clone();
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.photos("all", 300).await;
            let _ = weak.update(cx, |this, cx| {
                this.photos_loading = false;
                match res {
                    Ok(page) => this.photos_items = page.items,
                    Err(e) => this.push_toast("Photos load failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn fetch_storage_insights(&mut self, cx: &mut Context<Self>) {
        if self.storage_loading {
            return;
        }
        self.storage_loading = true;
        let api = self.api.clone();
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.storage_insights().await;
            let _ = weak.update(cx, |this, cx| {
                this.storage_loading = false;
                match res {
                    Ok(ins) => this.storage_insights = Some(ins),
                    Err(e) => this.push_toast("Storage scan failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn dedupe_storage_nodes(&mut self, node_ids: Vec<String>, cx: &mut Context<Self>) {
        if node_ids.is_empty() || self.storage_busy {
            return;
        }
        self.storage_busy = true;
        let api = self.api.clone();
        let cnt = node_ids.len();
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.storage_dedupe(node_ids).await;
            let _ = weak.update(cx, |this, cx| {
                this.storage_busy = false;
                match res {
                    Ok(_) => {
                        this.push_toast("Duplicates cleaned", format!("Moved {cnt} duplicate file(s) to Trash (originals preserved)"), Tone::Success, cx);
                        this.fetch_storage_insights(cx);
                    }
                    Err(e) => this.push_toast("Cleanup failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn fetch_admin_backups(&mut self, cx: &mut Context<Self>) {
        if !self.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false) {
            return;
        }
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_list_backups().await;
            let _ = weak.update(cx, |this, cx| {
                if let Ok(b) = res {
                    let ext = b.config.external_dir.clone();
                    if this.backup_ext_dir_input.read(cx).as_str().is_empty() && !ext.is_empty() {
                        this.backup_ext_dir_input = cx.new(|cx| EditableTextState::new(StringStorage::from(ext), cx));
                    }
                    this.admin_backups = Some(b);
                    cx.notify();
                }
            });
        })
        .detach();
    }

    pub fn toggle_auto_backups(&mut self, enabled: bool, cx: &mut Context<Self>) {
        let mut cfg = self
            .admin_backups
            .as_ref()
            .map(|b| b.config.clone())
            .unwrap_or_default();
        cfg.enabled = enabled;
        if cfg.interval_hours <= 0 {
            cfg.interval_hours = 24;
        }
        if cfg.retention <= 0 {
            cfg.retention = 14;
        }
        cfg.external_dir = self.backup_ext_dir_input.read(cx).as_str().trim().to_string();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_update_backup_config(&cfg).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(_) => {
                        this.push_toast(
                            "Backup schedule saved",
                            if enabled { "Daily automated snapshots enabled" } else { "Saved (manual snapshot mode)" },
                            Tone::Success,
                            cx,
                        );
                        this.fetch_admin_backups(cx);
                    }
                    Err(e) => this.push_toast("Backup config failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn run_admin_backup_now(&mut self, cx: &mut Context<Self>) {
        if self.backups_busy {
            return;
        }
        self.backups_busy = true;
        let api = self.api.clone();
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_run_backup().await;
            let _ = weak.update(cx, |this, cx| {
                this.backups_busy = false;
                match res {
                    Ok(b) => {
                        this.admin_backups = Some(b);
                        this.push_toast("Snapshot complete", "Compressed backup archive saved safely", Tone::Success, cx);
                    }
                    Err(e) => this.push_toast("Snapshot failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn add_sync_pair_action(&mut self, cx: &mut Context<Self>) {
        let Some(fid) = self.active_folder_id().or_else(|| self.root_id()) else {
            self.push_toast("Sign in first", "Sign in to pair a local folder with Pock Drive", Tone::Warning, cx);
            return;
        };
        let fname = self
            .current_folder_node
            .as_ref()
            .map(|n| n.name.clone())
            .filter(|n| !n.is_empty())
            .unwrap_or_else(|| "Drive Root".into());
        crate::folder_sync::update_sync_auth(
            self.api.resolved_base_url(),
            self.api.bearer_token().unwrap_or_default().to_string(),
            String::new(),
        );
        crate::folder_sync::add_pair_via_picker(fid, fname);
        self.push_toast("Choose folder", "Select a local folder to pair for 2-way offline sync", Tone::Accent, cx);
    }


    pub fn enroll_native_touch_id_if_desktop(&mut self, cx: &mut Context<Self>) {
        if !crate::disk_mount::is_native_desktop() {
            return;
        }
        let Some(me) = self.me.clone() else { return };
        let server_url = self.api.resolved_base_url();
        let label = me.user.display_name().to_string();
        if let Some(tok) = self.api.bearer_token() {
            if !tok.is_empty() {
                crate::touch_id::save_touch_id_session(&server_url, &label, tok);
                return;
            }
        }
        // If signed in with password cookie (no bearer token yet), mint a dedicated Touch ID token automatically!
        if crate::touch_id::has_saved_touch_id().is_some() {
            return;
        }
        let api = self.api.clone();
        cx.spawn(async move |_, _| {
            let body = pock_api::TokenIn {
                name: "macOS Native Touch ID".into(),
                read_only: false,
            };
            if let Ok(tok_out) = api.create_token(&body).await {
                if let Some(raw_tok) = tok_out.token {
                    if !raw_tok.is_empty() {
                        crate::touch_id::save_touch_id_session(&server_url, &label, &raw_tok);
                    }
                }
            }
        })
        .detach();
    }

    pub fn unlock_native_touch_id_action(&mut self, cx: &mut Context<Self>) {
        if self.passkey_busy {
            return;
        }
        self.passkey_busy = true;
        self.auth_error = None;
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = crate::disk_mount::run_bg(|| crate::touch_id::unlock_with_touch_id_blocking()).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(sess) => {
                        let api = pock_api::ApiClient::with_base_url_and_token(sess.server_url.clone(), Some(sess.token.clone()));
                        this.api = api.clone();
                        if this.active_server_id.is_none() {
                            this.home_api = api;
                            this.saved_servers.retain(|p| !p.is_home);
                            this.saved_servers.insert(0, SavedServerProfile {
                                server_id: "home".into(),
                                display_name: "Home Server".into(),
                                base_url: sess.server_url.clone(),
                                token: Some(sess.token.clone()),
                                sign_pubkey: String::new(),
                                user_handle: sess.user_label.clone(),
                                is_home: true,
                                federated_from: None,
                            });
                            crate::browser_bridge::save_saved_servers(&this.saved_servers);
                        }
                        crate::lan_drop::update_nearby_auth(sess.server_url, sess.token);
                        this.passkey_busy = false;
                        this.push_toast("Touch ID verified", format!("Welcome back, {}", sess.user_label), Tone::Success, cx);
                        this.boot_session(cx);
                    }
                    Err(e) => {
                        this.passkey_busy = false;
                        this.auth_error = Some(e);
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn toggle_menubar_action(&mut self, cx: &mut Context<Self>) {
        let base = self.api.resolved_base_url();
        let tok = self.api.bearer_token().unwrap_or_default().to_string();
        match crate::folder_sync::toggle_menubar_companion(&base, &tok, "") {
            Ok(true) => {
                self.sync_snapshot.menubar_running = true;
                self.push_toast("Menubar Companion active", "Drop files onto the Pocket Monolith icon in your macOS menu bar!", Tone::Success, cx);
            }
            Ok(false) => {
                self.sync_snapshot.menubar_running = false;
                self.push_toast("Menubar Companion stopped", "Removed icon from macOS menu bar", Tone::Neutral, cx);
            }
            Err(e) => {
                self.push_toast("Menubar error", e, Tone::Danger, cx);
            }
        }
        cx.notify();
    }

    pub fn matched_lan_server(&self) -> Option<crate::lan_drop::LanPeer> {
        let is_private_lan_ip = |ip: &str| -> bool {
            if let Ok(v4) = ip.parse::<std::net::Ipv4Addr>() {
                let o = v4.octets();
                o[0] == 10
                    || (o[0] == 172 && (16..=31).contains(&o[1]))
                    || (o[0] == 192 && o[1] == 168)
            } else {
                false
            }
        };
        let cur_sid = self
            .federation_overview
            .as_ref()
            .map(|o| o.server.server_id.as_str())
            .unwrap_or("");
        let cur_url = self
            .wan_base_url_backup
            .as_deref()
            .unwrap_or_else(|| self.api.base_url())
            .trim_end_matches('/');
        self.lan_snapshot
            .peers
            .iter()
            .find(|p| {
                if p.kind != "server" || p.lan_http_port == 0 || !is_private_lan_ip(&p.ip) {
                    return false;
                }
                if !cur_sid.is_empty() {
                    // When server_id is known, require exact cryptographic server_id match (prevents Wi-Fi spoofing!)
                    !p.server_id.is_empty() && p.server_id == cur_sid
                } else {
                    !cur_url.is_empty() && !p.public_url.is_empty() && p.public_url.trim_end_matches('/') == cur_url
                }
            })
            .cloned()
    }

    pub fn toggle_lan_fast_path_action(&mut self, cx: &mut Context<Self>) {
        if self.lan_fast_path_enabled {
            self.lan_fast_path_enabled = false;
            if let Some(wan) = self.wan_base_url_backup.take() {
                let tok = self.api.bearer_token().map(|s| s.to_string());
                self.api = ApiClient::with_base_url_and_token(wan.clone(), tok);
                self.push_toast("WAN Route Restored", format!("Routing via {wan}"), Tone::Info, cx);
            }
            cx.notify();
            return;
        }
        let Some(srv) = self.matched_lan_server() else {
            self.push_toast("No LAN Server", "No Pock Drive server detected on your local network yet.", Tone::Warning, cx);
            return;
        };
        let lan_url = format!("http://{}:{}", srv.ip, srv.lan_http_port);
        if self.wan_base_url_backup.is_none() {
            let prev = self.api.base_url().to_string();
            if !prev.is_empty() {
                self.wan_base_url_backup = Some(prev);
            }
        }
        let tok = self.api.bearer_token().map(|s| s.to_string());
        self.api = ApiClient::with_base_url_and_token(lan_url.clone(), tok);
        self.lan_fast_path_enabled = true;
        self.push_toast(
            "LAN Fast-Path Enabled",
            format!(
                "Direct Gigabit LAN active -> {} ({:.1}ms)",
                lan_url,
                srv.rtt_ms.unwrap_or(0.5)
            ),
            Tone::Success,
            cx,
        );
        cx.notify();
    }

    pub fn send_lan_drop_action(&mut self, peer: crate::lan_drop::LanPeer, cx: &mut Context<Self>) {
        match crate::lan_drop::pick_and_send_to_peer(peer.clone()) {
            Ok(()) => {
                self.push_toast(
                    "Direct LAN Drop",
                    format!("Pick a file to stream directly to {} (X-Wing PQ)", peer.name),
                    Tone::Info,
                    cx,
                );
            }
            Err(e) => self.push_toast("LAN Drop Error", e, Tone::Danger, cx),
        }
        cx.notify();
    }

    pub fn respond_lan_offer_action(&mut self, session_id: String, accept: bool, cx: &mut Context<Self>) {
        crate::lan_drop::respond_incoming_offer(&session_id, accept);
        self.lan_snapshot = crate::lan_drop::poll_snapshot();
        self.push_toast(
            if accept { "Accepting LAN Drop" } else { "Declined LAN Drop" },
            if accept { "Streaming directly to ~/Downloads..." } else { "Sender notified" },
            if accept { Tone::Success } else { Tone::Neutral },
            cx,
        );
        cx.notify();
    }

    pub fn clear_ssd_cache_action(&mut self, cx: &mut Context<Self>) {
        if self.mount_busy {
            return;
        }
        self.mount_busy = true;
        self.mount_busy_msg = Some("Clearing local SSD chunk cache...".into());
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = crate::disk_mount::run_bg(|| crate::nfs_mount::clear_ssd_cache()).await;
            let _ = weak.update(cx, |this, cx| {
                this.mount_busy = false;
                this.mount_busy_msg = None;
                match res {
                    Ok(freed) => this.push_toast(
                        "SSD Cache Cleared",
                        format!("Freed {} of cached media chunks", pock_api::format_bytes(freed as i64)),
                        Tone::Success,
                        cx,
                    ),
                    Err(e) => this.push_toast("Cache Clear Failed", e, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn eject_os_mount_action(&mut self, mount_point: String, cx: &mut Context<Self>) {
        if self.mount_busy {
            return;
        }
        self.mount_busy = true;
        self.mount_busy_msg = Some(format!("Ejecting {mount_point}..."));
        cx.notify();

        cx.spawn(async move |weak, cx| {
            let mp_bg = mount_point.clone();
            let (res, live) = crate::disk_mount::run_bg(move || {
                let r = crate::disk_mount::unmount_server_disk(&mp_bg);
                let live = crate::disk_mount::detect_live_os_mounts();
                (r, live)
            })
            .await;

            let _ = weak.update(cx, |this, cx| {
                this.mount_busy = false;
                this.mount_busy_msg = None;
                this.live_os_mounts = live;
                match res {
                    Ok(()) => this.push_toast("Volume Ejected", format!("Cleanly unmounted {mount_point}"), Tone::Success, cx),
                    Err(e) => this.push_toast("Eject Failed", e, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn admin_create_user_action(&mut self, cx: &mut Context<Self>) {
        let username = self.adm_user_input.read(cx).as_str().trim().to_string();
        let name = self.adm_name_input.read(cx).as_str().trim().to_string();
        let password = self.adm_pw_input.read(cx).as_str().to_string();
        let role = self.adm_role_choice.clone();
        if username.is_empty() {
            self.push_toast("Missing Username", "Enter a username (e.g. alex)", Tone::Warning, cx);
            return;
        }
        if password.len() < 6 {
            self.push_toast("Short Password", "Initial password must be at least 6 characters", Tone::Warning, cx);
            return;
        }
        let disp = if name.is_empty() { username.clone() } else { name };
        let email = if username.contains('@') {
            username.clone()
        } else {
            format!("{username}@local.pock")
        };
        let api = self.api.clone();
        self.admin_busy = true;
        self.admin_busy_msg = Some(format!("Creating user @{username}..."));
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_create_user(&username, &disp, &email, &password, &role).await;
            let _ = weak.update(cx, |this, cx| {
                this.admin_busy = false;
                this.admin_busy_msg = None;
                match res {
                    Ok(u) => {
                        this.adm_user_input.update(cx, |st, cx| st.emplace("", cx));
                        this.adm_name_input.update(cx, |st, cx| st.emplace("", cx));
                        this.adm_pw_input.update(cx, |st, cx| st.emplace("", cx));
                        this.push_toast("User Created", format!("Created {} ({})", u.display_name(), u.base_role), Tone::Success, cx);
                        this.fetch_admin(cx);
                    }
                    Err(e) => this.push_toast("Create User Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn admin_generate_invite_action(&mut self, cx: &mut Context<Self>) {
        let role = self.adm_role_choice.clone();
        let note = self.adm_name_input.read(cx).as_str().trim().to_string();
        let api = self.api.clone();
        let base_origin = if api.base_url().is_empty() {
            crate::browser_bridge::current_origin()
        } else {
            api.base_url().trim_end_matches('/').to_string()
        };
        self.admin_busy = true;
        self.admin_busy_msg = Some(format!("Generating zero-email {role} invite..."));
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.create_user_invite(&role, &note).await;
            let _ = weak.update(cx, |this, cx| {
                this.admin_busy = false;
                this.admin_busy_msg = None;
                match res {
                    Ok(inv) => {
                        let url = if !inv.invite_url.is_empty() {
                            inv.invite_url.clone()
                        } else {
                            format!("{base_origin}/invite/{}", inv.code)
                        };
                        crate::browser_bridge::copy_to_clipboard(&url);
                        this.adm_invite_url = Some(url);
                        this.push_toast("Invite Link Copied", format!("Zero-email {role} invite copied to clipboard"), Tone::Success, cx);
                    }
                    Err(e) => this.push_toast("Invite Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn admin_cycle_role_action(&mut self, user_id: String, current_role: String, cx: &mut Context<Self>) {
        let next_role = match current_role.as_str() {
            "guest" => "member",
            "member" => "admin",
            _ => "guest",
        };
        let api = self.api.clone();
        let next_owned = next_role.to_string();
        self.admin_busy = true;
        self.admin_busy_msg = Some(format!("Updating role to {next_owned}..."));
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_update_user_role(&user_id, &next_owned).await;
            let _ = weak.update(cx, |this, cx| {
                this.admin_busy = false;
                this.admin_busy_msg = None;
                match res {
                    Ok(u) => {
                        this.push_toast("Role Updated", format!("{} is now {}", u.display_name(), u.base_role), Tone::Success, cx);
                        this.fetch_admin(cx);
                    }
                    Err(e) => this.push_toast("Role Update Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn admin_toggle_cap_action(&mut self, user_id: String, caps: pock_api::Capabilities, cx: &mut Context<Self>) {
        let api = self.api.clone();
        let val = serde_json::to_value(&caps).unwrap_or_default();
        self.admin_busy = true;
        self.admin_busy_msg = Some("Saving user capabilities...".into());
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_update_user_caps(&user_id, val).await;
            let _ = weak.update(cx, |this, cx| {
                this.admin_busy = false;
                this.admin_busy_msg = None;
                match res {
                    Ok(_) => {
                        this.push_toast("Capabilities Saved", "Updated user permissions", Tone::Success, cx);
                        this.fetch_admin(cx);
                    }
                    Err(e) => this.push_toast("Update Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn admin_reset_password_action(&mut self, user_id: String, cx: &mut Context<Self>) {
        let pw = self.adm_reset_pw_input.read(cx).as_str().to_string();
        if pw.len() < 6 {
            self.push_toast("Enter New Password", "Type a 6+ char password in the reset buffer first, then click Set PW", Tone::Warning, cx);
            return;
        }
        let api = self.api.clone();
        self.admin_busy = true;
        self.admin_busy_msg = Some("Resetting user password...".into());
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_set_user_password(&user_id, &pw).await;
            let _ = weak.update(cx, |this, cx| {
                this.admin_busy = false;
                this.admin_busy_msg = None;
                match res {
                    Ok(()) => {
                        this.adm_reset_pw_input.update(cx, |st, cx| st.emplace("", cx));
                        this.push_toast("Password Updated", "User password reset cleanly", Tone::Success, cx);
                    }
                    Err(e) => this.push_toast("Password Reset Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn admin_toggle_disabled_action(&mut self, user_id: String, disabled: bool, cx: &mut Context<Self>) {
        let api = self.api.clone();
        self.admin_busy = true;
        self.admin_busy_msg = Some(if disabled { "Disabling account...".into() } else { "Re-enabling account...".into() });
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_set_user_disabled(&user_id, disabled).await;
            let _ = weak.update(cx, |this, cx| {
                this.admin_busy = false;
                this.admin_busy_msg = None;
                match res {
                    Ok(()) => {
                        this.push_toast(
                            if disabled { "User Disabled" } else { "User Re-Enabled" },
                            if disabled { "Account locked & active sessions revoked" } else { "Account unlocked" },
                            Tone::Success,
                            cx,
                        );
                        this.fetch_admin(cx);
                    }
                    Err(e) => this.push_toast("Update Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn admin_revoke_user_action(&mut self, user_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        self.admin_busy = true;
        self.admin_busy_msg = Some("Revoking sessions & API tokens...".into());
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_revoke_user(&user_id).await;
            let _ = weak.update(cx, |this, cx| {
                this.admin_busy = false;
                this.admin_busy_msg = None;
                match res {
                    Ok(()) => this.push_toast("Sessions Revoked", "All sessions and tokens invalidated", Tone::Success, cx),
                    Err(e) => this.push_toast("Revoke Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn admin_delete_user_action(&mut self, user_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        self.admin_busy = true;
        self.admin_busy_msg = Some("Deleting user account...".into());
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = api.admin_delete_user(&user_id).await;
            let _ = weak.update(cx, |this, cx| {
                this.admin_busy = false;
                this.admin_busy_msg = None;
                match res {
                    Ok(()) => {
                        this.push_toast("User Deleted", "Account removed cleanly", Tone::Success, cx);
                        this.fetch_admin(cx);
                    }
                    Err(e) => this.push_toast("Delete Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn register_passkey_action(&mut self, cx: &mut Context<Self>) {
        if self.passkey_busy {
            return;
        }
        let base = self.api.base_url().to_string();
        let tok = self.api.bearer_token().map(|s| s.to_string());
        self.passkey_busy = true;
        self.push_toast("Passkey", "Touch your authenticator (Touch ID / YubiKey)...", Tone::Info, cx);
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = crate::browser_bridge::passkey_register(&base, tok.as_deref(), "Touch ID / Hardware Passkey").await;
            let _ = weak.update(cx, |this, cx| {
                this.passkey_busy = false;
                match res {
                    Ok(_) => {
                        this.push_toast("Passkey Registered", "Hardware passkey saved cleanly!", Tone::Success, cx);
                        this.fetch_v3_federation_state(cx);
                    }
                    Err(e) => this.push_toast("Passkey Error", e, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn passkey_login_action(&mut self, cx: &mut Context<Self>) {
        if self.passkey_busy || self.auth_busy {
            return;
        }
        let base = self.api.base_url().to_string();
        self.passkey_busy = true;
        self.auth_error = None;
        cx.notify();
        cx.spawn(async move |weak, cx| {
            let res = crate::browser_bridge::passkey_login(&base).await;
            let _ = weak.update(cx, |this, cx| {
                this.passkey_busy = false;
                match res {
                    Ok(raw) => {
                        if let Ok(v) = serde_json::from_str::<serde_json::Value>(&raw) {
                            if let Some(tok) = v.get("token").and_then(|x| x.as_str()) {
                                if !tok.is_empty() {
                                    let base_url = this.api.resolved_base_url();
                                    let authed = pock_api::ApiClient::with_base_url_and_token(base_url.clone(), Some(tok.to_string()));
                                    this.api = authed.clone();
                                    if this.active_server_id.is_none() {
                                        this.home_api = authed;
                                    }
                                    if this.active_server_id.is_none() {
                                        let u_handle = v
                                            .get("user")
                                            .and_then(|x| x.as_str())
                                            .unwrap_or("passkey")
                                            .to_string();
                                        this.saved_servers.retain(|p| !p.is_home);
                                        this.saved_servers.insert(0, SavedServerProfile {
                                            server_id: "home".into(),
                                            display_name: "Home Server".into(),
                                            base_url,
                                            token: Some(tok.to_string()),
                                            sign_pubkey: String::new(),
                                            user_handle: u_handle,
                                            is_home: true,
                                            federated_from: None,
                                        });
                                        crate::browser_bridge::save_saved_servers(&this.saved_servers);
                                    }
                                }
                            }
                        }
                        this.push_toast("Signed In", "Authenticated via WebAuthn Passkey!", Tone::Success, cx);
                        this.boot_session(cx);
                    }
                    Err(e) => {
                        this.auth_error = Some(e.clone());
                        this.push_toast("Passkey Sign-In Failed", e, Tone::Danger, cx);
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn delete_passkey_action(&mut self, id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.delete_passkey(&id).await;
            let _ = weak.update(cx, |this, cx| {
                if res.is_ok() {
                    this.push_toast("Passkey Revoked", "Credential removed", Tone::Success, cx);
                    this.fetch_v3_federation_state(cx);
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn enable_vault_current_folder_action(&mut self, cx: &mut Context<Self>) {
        let pass = self.vault_pass_input.read(cx).as_str().to_string();
        if pass.len() < 6 {
            self.push_toast("Vault Passphrase", "Enter a passphrase (6+ characters) in the Vault input first", Tone::Warning, cx);
            return;
        }
        let folder_id = self
            .current_folder_node
            .as_ref()
            .map(|n| n.id.clone())
            .or_else(|| self.me.as_ref().map(|m| m.root_id.clone()))
            .unwrap_or_default();
        if folder_id.is_empty() {
            return;
        }
        let salt = crate::vault_crypto::generate_vault_salt_b64();
        let key = match crate::vault_crypto::derive_vault_key(&pass, &salt) {
            Ok(k) => k,
            Err(e) => {
                self.push_toast("Vault KDF Error", e, Tone::Danger, cx);
                return;
            }
        };
        let verify_tok = crate::vault_crypto::make_vault_verify_token(&key, &folder_id);
        let key_bytes = *key.as_bytes();
        let api = self.api.clone();
        let fid = folder_id.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.enable_vault_folder(&fid, &salt, &verify_tok).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(_) => {
                        this.unlocked_vault_keys.insert(fid.clone(), key_bytes);
                        this.push_toast("Zero-Knowledge Vault Enabled", "POCKVLT v1 active — key kept strictly in RAM", Tone::Success, cx);
                        this.fetch_v3_federation_state(cx);
                    }
                    Err(e) => this.push_toast("Vault Error", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn unlock_vault_folder_action(&mut self, folder_id: String, salt_b64: String, verify_tok: String, cx: &mut Context<Self>) {
        let pass = self.vault_pass_input.read(cx).as_str().to_string();
        if pass.is_empty() {
            self.push_toast("Vault Locked", "Enter your vault passphrase first", Tone::Warning, cx);
            return;
        }
        match crate::vault_crypto::derive_vault_key(&pass, &salt_b64) {
            Ok(key) if crate::vault_crypto::verify_vault_key(&key, &folder_id, &verify_tok) => {
                self.unlocked_vault_keys.insert(folder_id, *key.as_bytes());
                self.push_toast("Vault Unlocked", "Key verified & loaded in client RAM", Tone::Success, cx);
            }
            _ => self.push_toast("Wrong Passphrase", "AEAD verification failed client-side", Tone::Danger, cx),
        }
        cx.notify();
    }

    pub fn lock_vault_folder_action(&mut self, folder_id: String, cx: &mut Context<Self>) {
        self.unlocked_vault_keys.remove(&folder_id);
        self.push_toast("Vault Locked", "Key zeroed from client RAM", Tone::Info, cx);
        cx.notify();
    }

    pub fn notify_peer_p2p_action(&mut self, peer_server_id: String, peer_name: String, code: String, file_name: String, file_size: i64, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.notify_peer_p2p_drop(&peer_server_id, "", &code, &file_name, file_size).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(()) => this.push_toast("Friend Notified", format!("Sent signed S2S PQ Drop invite to {peer_name}"), Tone::Success, cx),
                    Err(e) => this.push_toast("Notify Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn accept_friend_drop_action(&mut self, inbox_id: String, source_endpoint: String, code: String, cx: &mut Context<Self>) {
        let cert_json = self.device_cert.as_ref().and_then(|c| serde_json::to_string(c).ok()).unwrap_or_default();
        crate::browser_bridge::p2p_start_receive(&code, &source_endpoint, None, &cert_json);
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let _ = api.mark_federated_inbox_read(&inbox_id).await;
            let _ = weak.update(cx, |this, cx| {
                this.push_toast("PQ P2P Connecting", format!("Receiving {code} over X-Wing WebRTC..."), Tone::Info, cx);
                this.fetch_v3_federation_state(cx);
                cx.notify();
            });
        })
        .detach();
    }

    pub fn dismiss_federated_inbox_action(&mut self, inbox_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let _ = api.mark_federated_inbox_read(&inbox_id).await;
            let _ = weak.update(cx, |this, cx| {
                this.fetch_v3_federation_state(cx);
            });
        })
        .detach();
    }

    pub fn copy_node_to_peer_action(&mut self, node_id: String, node_name: String, target_server_id: String, cx: &mut Context<Self>) {
        let Some(prof) = self.saved_servers.iter().find(|s| s.server_id == target_server_id).cloned() else {
            return;
        };
        let src_api = self.api.clone();
        let dst_api = ApiClient::with_base_url_and_token(prof.base_url.clone(), prof.token.clone());
        let dst_name = prof.display_name.clone();
        let fname = node_name;
        let nid = node_id;
        self.push_toast("Cross-Server Copy", format!("Streaming {fname} → {dst_name}..."), Tone::Info, cx);
        cx.spawn(async move |weak, cx| {
            let bytes_res = src_api.fetch_thumbnail_bytes(&format!("/api/v1/nodes/{nid}/content")).await;
            let me_res = dst_api.me().await;
            let res = match (bytes_res, me_res) {
                (Ok(Some(bytes)), Ok(me)) => dst_api.upload_raw_bytes(&me.root_id, &fname, &bytes).await.map(|_| ()),
                (Err(e), _) | (_, Err(e)) => Err(e),
                _ => Err(ApiError { status: 0, code: "empty".into(), message: "File empty or unreadable".into() }),
            };
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(()) => this.push_toast("Copied to Peered Drive", format!("{fname} synced to {dst_name}"), Tone::Success, cx),
                    Err(e) => this.push_toast("Cross-Server Copy Failed", e.message, Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn fetch_federation_overview(&mut self, cx: &mut Context<Self>) {
        self.fetch_v3_federation_state(cx);
        self.federation_loading = true;
        self.federation_error = None;
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.federation_overview().await;
            let _ = weak.update(cx, |this, cx| {
                this.federation_loading = false;
                match res {
                    Ok(ov) => {
                        this.federation_overview = Some(ov);
                        this.federation_error = None;
                    }
                    Err(e) => {
                        this.federation_error = Some(e.to_string());
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn save_server_display_name_action(&mut self, cx: &mut Context<Self>) {
        let name = self.fed_server_name_input.read(cx).as_str().trim().to_string();
        if name.is_empty() {
            return;
        }
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.update_server_display_name(&name).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(_) => {
                        this.fed_server_name_input.update(cx, |st, cx| st.emplace("", cx));
                        this.push_toast("Server renamed", format!("Display name set to {name}"), Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Rename failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn create_user_invite_action(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.create_user_invite("member", "Admin invite").await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(inv) => {
                        crate::browser_bridge::copy_to_clipboard(&inv.invite_url);
                        this.push_toast("Invite link copied", inv.invite_url, Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Invite failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn create_peer_invite_action(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.create_peer_invite().await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(inv) => {
                        crate::browser_bridge::copy_to_clipboard(&inv.uri);
                        this.latest_peer_invite = Some(inv);
                        this.push_toast("Peer invite ready", "Copied pock-peer:// URI to clipboard", Tone::Success, cx);
                    }
                    Err(e) => this.push_toast("Peer invite failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn connect_peer_from_input(&mut self, cx: &mut Context<Self>) {
        let uri = self.fed_peer_uri_input.read(cx).as_str().trim().to_string();
        if uri.is_empty() {
            return;
        }
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.connect_peer(&uri).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(peer) => {
                        this.fed_peer_uri_input.update(cx, |st, cx| st.emplace("", cx));
                        this.push_toast(
                            "Peer connected",
                            format!("Verified & pinned {} ({})", peer.display_name, peer.server_id),
                            Tone::Success,
                            cx,
                        );
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Peering failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn delete_peer_action(&mut self, server_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.delete_peer(&server_id).await;
            let _ = weak.update(cx, |this, cx| {
                if res.is_ok() {
                    this.push_toast("Peer removed", server_id, Tone::Info, cx);
                    this.fetch_federation_overview(cx);
                }
                cx.notify();
            });
        })
        .detach();
    }

    /// Executes real 3-step Ed25519 cross-server federated SSO:
    /// 1) Request nonce challenge from target Peer Server B
    /// 2) Ask Home Server A to Ed25519-sign a 60s IdentityAssertion
    /// 3) Exchange assertion on Peer Server B for a scoped Bearer token & switch client!
    pub fn federated_login_to_peer(
        &mut self,
        target_server_id: String,
        target_name: String,
        target_url: String,
        target_pubkey: String,
        cx: &mut Context<Self>,
    ) {
        let home_api = self.home_api.clone();
        let peer_api = ApiClient::with_base_url(target_url.clone());
        let home_id = self
            .federation_overview
            .as_ref()
            .map(|o| o.server.server_id.clone());
        cx.spawn(async move |weak, cx| {
            // Verify target server's signed .well-known doc client-side using pock-crypto-core!
            let doc_res = peer_api.well_known_server().await;
            if let Ok(ref doc) = doc_res {
                let core_doc = pock_core::federation::ServerDocument {
                    v: doc.v,
                    server_id: doc.server_id.clone(),
                    sign_pubkey: doc.sign_pubkey.clone(),
                    display_name: doc.display_name.clone(),
                    endpoint_url: doc.endpoint_url.clone(),
                    auth_providers: doc.auth_providers.clone(),
                    issued_at: doc.issued_at,
                    sig: doc.sig.clone(),
                };
                if pock_core::federation::verify_server_doc(&core_doc).is_err() {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Security error", "Remote server Ed25519 signature invalid!", Tone::Danger, cx);
                    });
                    return;
                }
            }
            let chal = match peer_api.federation_challenge().await {
                Ok(c) => c,
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Challenge failed", e.to_string(), Tone::Danger, cx);
                    });
                    return;
                }
            };
            let asrt = match home_api.federation_assert(&chal.server_id, &chal.nonce).await {
                Ok(a) => a,
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Home assertion failed", e.to_string(), Tone::Danger, cx);
                    });
                    return;
                }
            };
            match peer_api.federation_exchange(&asrt).await {
                Ok(exch) => {
                    let _ = weak.update(cx, |this, cx| {
                        let prof = SavedServerProfile {
                            server_id: target_server_id.clone(),
                            display_name: target_name.clone(),
                            base_url: target_url.clone(),
                            token: Some(exch.token),
                            sign_pubkey: target_pubkey,
                            user_handle: exch.user.display_name().to_string(),
                            is_home: false,
                            federated_from: home_id,
                        };
                        this.saved_servers.retain(|s| s.server_id != prof.server_id);
                        this.saved_servers.push(prof.clone());
                        crate::browser_bridge::save_saved_servers(&this.saved_servers);
                        this.switch_active_server(Some(prof.server_id), cx);
                        this.push_toast(
                            "Federated login succeeded",
                            format!("Signed into {} via Ed25519 SSO", prof.display_name),
                            Tone::Success,
                            cx,
                        );
                    });
                }
                Err(e) => {
                    let _ = weak.update(cx, |this, cx| {
                        this.push_toast("Federated login rejected", e.to_string(), Tone::Danger, cx);
                    });
                }
            }
        })
        .detach();
    }

    pub fn switch_active_server(&mut self, server_id: Option<String>, cx: &mut Context<Self>) {
        if let Some(ref sid) = server_id {
            if let Some(prof) = self.saved_servers.iter().find(|s| &s.server_id == sid).cloned() {
                self.api = ApiClient::with_base_url_and_token(prof.base_url, prof.token);
                self.active_server_id = Some(prof.server_id);
            } else {
                return;
            }
        } else {
            self.api = self.home_api.clone();
            self.active_server_id = None;
        }
        // Clear server-specific caches and reload Drive on the newly selected server!
        self.folder_cache.clear();
        self.folder_next_cursor.clear();
        self.pinned_items.clear();
        self.tag_facets = None;
        self.cluster_map_data = None;
        self.cluster_map_key.clear();
        self.federation_overview = None;
        self.extensions_overview = None;
        self.boot_session(cx);
        self.navigate(Route::Drive { folder_id: None }, cx);
        cx.notify();
    }

    pub fn grant_default_folder_to_peer(&mut self, peer_server_id: String, role: String, cx: &mut Context<Self>) {
        // Resolve current active folder or first top-level folder (e.g. /public)
        let target_fid = self
            .active_folder_id()
            .filter(|id| Some(id.as_str()) != self.root_id().as_deref())
            .or_else(|| {
                self.root_id()
                    .and_then(|rid| self.folder_cache.get(&rid))
                    .and_then(|items| items.iter().find(|n| n.is_folder()).map(|n| n.id.clone()))
            });
        let Some(fid) = target_fid else {
            self.push_toast("Select a folder", "Open a folder first to grant it to this peer domain", Tone::Warning, cx);
            return;
        };
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.create_peer_grant(&peer_server_id, &fid, &role, 0).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(g) => {
                        this.push_toast("Domain grant created", format!("{} ({})", g.folder_label, g.role), Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Grant failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn delete_peer_grant_action(&mut self, grant_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            if api.delete_peer_grant(&grant_id).await.is_ok() {
                let _ = weak.update(cx, |this, cx| {
                    this.push_toast("Grant revoked", "Domain access removed", Tone::Info, cx);
                    this.fetch_federation_overview(cx);
                });
            }
        })
        .detach();
    }

    pub fn create_default_mutual_backup(&mut self, peer_server_id: String, cx: &mut Context<Self>) {
        let target_fid = self
            .root_id()
            .and_then(|rid| self.folder_cache.get(&rid))
            .and_then(|items| items.iter().find(|n| n.is_folder()).map(|n| (n.id.clone(), n.name.clone())));
        let Some((fid, fname)) = target_fid else {
            self.push_toast("No folder found", "Could not locate a folder to back up", Tone::Warning, cx);
            return;
        };
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api
                .create_mutual_backup(&format!("E2EE Backup ({fname})"), &fid, &peer_server_id, &format!("from-{fname}"), true)
                .await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(b) => {
                        this.push_toast("Mutual backup configured", format!("{} (POCKBKP E2EE)", b.name), Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Backup creation failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn verify_mutual_backup_action(&mut self, backup_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        self.push_toast("Status", "Verifying remote POCKBKP ciphertext integrity...", Tone::Info, cx);
        cx.spawn(async move |weak, cx| {
            let res = api.verify_mutual_backup(&backup_id).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(v) => {
                        let tone = if v.ok { Tone::Success } else { Tone::Warning };
                        this.push_toast("Backup Verification", v.message, tone, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Error", format!("Verify failed: {}", e.message), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn restore_mutual_backup_action(&mut self, backup_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        self.push_toast("Status", "Fetching & decrypting POCKBKP blobs from peer...", Tone::Info, cx);
        cx.spawn(async move |weak, cx| {
            let res = api.restore_mutual_backup(&backup_id, None).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(r) => {
                        this.push_toast("Done", r.message, Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Error", format!("Restore failed: {}", e.message), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn cycle_backup_schedule_action(&mut self, backup_id: String, cur_mins: i64, cx: &mut Context<Self>) {
        let next_mins = match cur_mins {
            0 => 60,
            60 => 1440,
            1440 => 10080,
            _ => 0,
        };
        let label = match next_mins {
            60 => "Hourly",
            1440 => "Daily",
            10080 => "Weekly",
            _ => "Manual",
        };
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.update_mutual_backup_schedule(&backup_id, next_mins, 30).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(_) => {
                        this.push_toast("Done", format!("Backup schedule set to {label}"), Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Error", format!("Schedule failed: {}", e.message), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn save_mail_provider_action(&mut self, cx: &mut Context<Self>) {
        let prov = if self.mail_provider_choice.is_empty() {
            "none".to_string()
        } else {
            self.mail_provider_choice.clone()
        };
        let from = self.mail_from_input.read(cx).as_str().to_string();
        let ep = self.mail_endpoint_input.read(cx).as_str().to_string();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let cfg = MailProviderConfig { provider: prov.clone(), from_address: from, endpoint: ep, configured: prov != "none" };
            let res = api.update_mail_provider(&cfg).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(_) => {
                        this.push_toast("Done", format!("Saved mail plugin: {prov}"), Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Error", format!("Save mail failed: {}", e.message), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn test_mail_provider_action(&mut self, cx: &mut Context<Self>) {
        let to = self.me.as_ref().map(|m| m.user.email.clone()).unwrap_or_default();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.test_mail_provider(&to).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(r) => {
                        let tone = if r.ok { Tone::Success } else { Tone::Danger };
                        this.push_toast("Mail Test", format!("[{}] {}", r.provider, r.detail), tone, cx);
                    }
                    Err(e) => this.push_toast("Error", format!("Mail test failed: {}", e.message), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn fetch_extension_queue(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.extension_queue_status().await;
            let _ = weak.update(cx, |this, cx| {
                if let Ok(q) = res {
                    this.ext_queue = Some(q);
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn toggle_auto_index_action(&mut self, enabled: bool, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.set_auto_index_config(enabled, 90, 4).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(_) => {
                        this.push_toast("Done", if enabled { "Auto-indexing worker enabled" } else { "Auto-indexing worker paused" }, Tone::Success, cx);
                        this.fetch_extension_queue(cx);
                    }
                    Err(e) => this.push_toast("Error", format!("Auto-index update failed: {}", e.message), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn fetch_invite_inspect(&mut self, code: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.inspect_user_invite(&code).await;
            let _ = weak.update(cx, |this, cx| {
                if let Ok(info) = res {
                    this.invite_inspect = Some(info);
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn submit_accept_invite_action(&mut self, code: String, cx: &mut Context<Self>) {
        let username = self.invite_user_input.read(cx).as_str().trim().to_string();
        let name = self.invite_name_input.read(cx).as_str().trim().to_string();
        let password = self.invite_pw_input.read(cx).as_str().to_string();
        if username.is_empty() || password.len() < 6 {
            self.push_toast("Error", "Enter a username and password (6+ chars)", Tone::Danger, cx);
            return;
        }
        self.invite_submitting = true;
        cx.notify();
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.accept_user_invite(&code, &username, &name, &password).await;
            let _ = weak.update(cx, |this, cx| {
                this.invite_submitting = false;
                match res {
                    Ok(out) => {
                        if !out.token.is_empty() {
                            this.api = this.api.clone().with_bearer_token(out.token);
                        }
                        this.push_toast("Done", format!("Welcome aboard, {}!", out.user.display_name()), Tone::Success, cx);
                        this.navigate(Route::Drive { folder_id: None }, cx);
                        this.boot_session(cx);
                    }
                    Err(e) => this.push_toast("Error", format!("Invite failed: {}", e.message), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    fn local_sender_cert_json(&self) -> String {
        if let Some(ref cert) = self.device_cert {
            serde_json::to_string(cert).unwrap_or_default()
        } else {
            serde_json::json!({
                "device_id": self.local_device_id,
                "device_sign_pubkey": self.local_device_sign_pk,
                "device_kem_pubkey": self.local_device_kem_pk,
            })
            .to_string()
        }
    }

    pub fn start_p2p_send_action(&mut self, cx: &mut Context<Self>) {
        // Must invoke input.click() SYNCHRONOUSLY in click gesture so iOS Safari allows the file picker!
        let api_base = self.api.base_url().to_string();
        let token = self.api.bearer_token().map(|s| s.to_string());
        let cert_json = self.local_sender_cert_json();
        let kem_sec = self.local_device_kem_sec_b64.clone();
        crate::browser_bridge::p2p_pick_and_send(&api_base, token.as_deref(), &cert_json, &kem_sec, None);
        cx.notify();
    }

    pub fn start_p2p_send_to_peer_action(&mut self, target_device_id: String, peer_name: String, cx: &mut Context<Self>) {
        if crate::disk_mount::is_native_desktop() {
            if let Some(peer) = self.nearby_browsers.peers.iter().find(|p| p.device_id == target_device_id).cloned() {
                match crate::lan_drop::pick_and_send_to_web_peer(peer) {
                    Ok(()) => self.push_toast("Direct Send", format!("Choose a file to send to {peer_name} (X-Wing PQ)"), Tone::Accent, cx),
                    Err(e) => self.push_toast("Direct Send failed", e, Tone::Danger, cx),
                }
            }
            cx.notify();
            return;
        }
        let api_base = self.api.base_url().to_string();
        let token = self.api.bearer_token().map(|s| s.to_string());
        let cert_json = self.local_sender_cert_json();
        let kem_sec = self.local_device_kem_sec_b64.clone();
        crate::browser_bridge::p2p_pick_and_send(&api_base, token.as_deref(), &cert_json, &kem_sec, Some(&target_device_id));
        self.push_toast("Direct Send", format!("Pick a file to beam directly to {peer_name}"), Tone::Accent, cx);
        cx.notify();
    }

    pub fn accept_nearby_browser_offer_action(&mut self, offer_id: String, code: String, cx: &mut Context<Self>) {
        let offer_opt = self.nearby_browsers.offers.iter().find(|o| o.offer_id == offer_id).cloned();
        self.nearby_browsers.offers.retain(|o| o.offer_id != offer_id);
        if crate::disk_mount::is_native_desktop() {
            if let Some(offer) = offer_opt {
                crate::lan_drop::accept_web_relay_offer(offer);
                self.transfers_tab = 1;
                self.navigate(Route::Transfers, cx);
                self.push_toast("Receiving (X-Wing PQ)", "Decrypting & saving straight to ~/Downloads…", Tone::Accent, cx);
            }
            cx.notify();
            return;
        }
        crate::browser_bridge::p2p_dismiss_nearby_offer(&offer_id);
        let api_base = self.api.base_url().to_string();
        let token = self.api.bearer_token().map(|s| s.to_string());
        if let Some(offer) = offer_opt {
            if offer.mode == "relay" {
                let sid = if offer.session_id.is_empty() { offer.code.clone() } else { offer.session_id.clone() };
                crate::browser_bridge::p2p_receive_via_relay(&sid, &offer.kem_ct_b64, &offer.file_name, offer.file_size, &api_base, token.as_deref());
                self.transfers_tab = 1;
                self.navigate(Route::Transfers, cx);
                self.push_toast("Receiving (X-Wing PQ)", format!("Decrypting {}…", offer.file_name), Tone::Accent, cx);
                cx.notify();
                return;
            }
        }
        let cert_json = self.local_sender_cert_json();
        crate::browser_bridge::p2p_start_receive(&code, &api_base, token.as_deref(), &cert_json);
        self.transfers_tab = 1;
        self.navigate(Route::Transfers, cx);
        self.push_toast("Receiving over Wi-Fi", "Connecting directly browser-to-browser (X-Wing PQ)…", Tone::Accent, cx);
        cx.notify();
    }

    pub fn dismiss_nearby_browser_offer_action(&mut self, offer_id: String, cx: &mut Context<Self>) {
        if crate::disk_mount::is_native_desktop() {
            crate::lan_drop::dismiss_web_relay_offer(&offer_id);
        } else {
            crate::browser_bridge::p2p_dismiss_nearby_offer(&offer_id);
        }
        self.nearby_browsers.offers.retain(|o| o.offer_id != offer_id);
        cx.notify();
    }

    pub fn start_p2p_receive_action(&mut self, cx: &mut Context<Self>) {
        let code = self.p2p_code_input.read(cx).as_str().trim().to_uppercase();
        if code.is_empty() {
            self.push_toast("Error", "Enter a 7-character P2P drop code first", Tone::Danger, cx);
            return;
        }
        let api_base = self.api.base_url().to_string();
        let token = self.api.bearer_token().map(|s| s.to_string());
        let cert_json = self.device_cert.as_ref().and_then(|c| serde_json::to_string(c).ok()).unwrap_or_default();
        crate::browser_bridge::p2p_start_receive(&code, &api_base, token.as_deref(), &cert_json);
        self.push_toast("Status", format!("Connecting via X-Wing PQ WebRTC for {code}..."), Tone::Info, cx);
        cx.notify();
    }

    pub fn run_mutual_backup_action(&mut self, backup_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.run_mutual_backup(&backup_id).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(b) => {
                        this.push_toast("Mutual backup synced", b.last_message, Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("Sync failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn certify_local_device_action(&mut self, cx: &mut Context<Self>) {
        let api = self.home_api.clone();
        let did = self.local_device_id.clone();
        let spk = self.local_device_sign_pk.clone();
        let kpk = self.local_device_kem_pk.clone();
        cx.spawn(async move |weak, cx| {
            let res = api.issue_device_cert(&did, &spk, &kpk).await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(cert) => {
                        this.device_cert = Some(cert);
                        this.push_toast("Device certified", "Home Server signed your Ed25519 + X-Wing P2P cert", Tone::Success, cx);
                    }
                    Err(e) => this.push_toast("Certification failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn create_p2p_demo_session(&mut self, cx: &mut Context<Self>) {
        let api = self.api.clone();
        let cert = self.device_cert.clone();
        cx.spawn(async move |weak, cx| {
            let res = api
                .create_p2p_session("direct-transfer.pock", 0, cert.as_ref(), "pock-p2p-v1-xwing-offer")
                .await;
            let _ = weak.update(cx, |this, cx| {
                match res {
                    Ok(sess) => {
                        crate::browser_bridge::copy_to_clipboard(&sess.code);
                        this.push_toast("P2P Session Ready", format!("Share code {} (copied)", sess.code), Tone::Success, cx);
                        this.fetch_federation_overview(cx);
                    }
                    Err(e) => this.push_toast("P2P session failed", e.to_string(), Tone::Danger, cx),
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn open_palette(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.context_menu = None;
        self.context_menu_selected = None;
        self.palette_open = true;
        self.palette_selected = None;
        self.palette_tags.clear();
        self.palette_search_hits.clear();
        self.palette_search_semantic = false;
        self.palette_search_busy = false;
        self.palette_search_gen = self.palette_search_gen.wrapping_add(1);
        self.palette_input.update(cx, |st, cx| st.emplace("", cx));
        if self.tag_facets.is_none() {
            self.fetch_tag_facets(cx);
        }
        self.palette_anim.snap(0.);
        self.palette_anim.set_target(1., cx);
        let fh = self.palette_input.focus_handle(cx);
        self.focus_guard.request_now(fh, window, cx);
        cx.notify();
    }

    fn on_palette_text_changed(&mut self, cx: &mut Context<Self>) {
        // Reset explicit selection when user types; only pre-highlight a Tag Filter suggestion when typing a tag prefix
        self.palette_selected = None;
        let raw = self.palette_input.read(cx).as_str().to_string();
        // Auto-promote inline `#shanties ` or `tag:shanties ` when followed by a space
        if raw.ends_with(' ') {
            let trimmed = raw.trim();
            let candidate = trimmed
                .strip_prefix('#')
                .or_else(|| trimmed.strip_prefix("tag:"))
                .map(|s| s.trim());
            if let Some(tag_word) = candidate {
                if !tag_word.is_empty() && !tag_word.contains(' ') {
                    let known = self
                        .tag_facets
                        .as_ref()
                        .map(|f| f.labels.iter().any(|l| l.name.eq_ignore_ascii_case(tag_word)))
                        .unwrap_or(false);
                    if known {
                        let canonical = self
                            .tag_facets
                            .as_ref()
                            .and_then(|f| f.labels.iter().find(|l| l.name.eq_ignore_ascii_case(tag_word)))
                            .map(|l| l.name.clone())
                            .unwrap_or_else(|| tag_word.to_string());
                        if !self.palette_tags.iter().any(|t| t.eq_ignore_ascii_case(&canonical)) {
                            self.palette_tags.push(canonical);
                        }
                        self.palette_input.update(cx, |st, cx| st.emplace("", cx));
                        self.schedule_palette_search(cx);
                        cx.notify();
                        return;
                    }
                }
            }
        }
        // If the top suggestion is a Tag Filter matching what the user is typing, pre-select it so Enter locks the pill!
        let q_now = self.palette_input.read(cx).as_str().trim().to_string();
        if !q_now.is_empty() && !q_now.contains(' ') {
            let entries = self.filtered_palette_entries(cx);
            if matches!(entries.first(), Some((_, PaletteCmd::AddTagFilter(_)))) {
                self.palette_selected = Some(0);
            }
        }
        self.schedule_palette_search(cx);
        cx.notify();
    }

    pub fn submit_palette_to_search_page(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let q = self.palette_input.read(cx).as_str().trim().to_string();
        let tags = self.palette_tags.clone();
        if q.is_empty() && tags.is_empty() {
            return;
        }
        let first_tag = tags.first().cloned();
        let extra_tags: Vec<String> = tags.iter().skip(1).map(|t| format!("tag:{t}")).collect();
        let display_q = if extra_tags.is_empty() {
            q.clone()
        } else if q.is_empty() {
            extra_tags.join(" ")
        } else {
            format!("{} {}", extra_tags.join(" "), q)
        };
        // Carry over already-fetched hits immediately so the search page renders with zero flash!
        self.search_hits = self.palette_search_hits.clone();
        self.search_semantic = self.palette_search_semantic;
        self.search_tag = first_tag.clone();
        self.search_input.update(cx, |st, cx| st.emplace(&display_q, cx));
        self.close_palette(window, cx);
        self.navigate(Route::Search { query: display_q, tag: first_tag }, cx);
    }

    pub fn add_palette_tag(&mut self, tag: String, window: &mut Window, cx: &mut Context<Self>) {
        if !self.palette_tags.iter().any(|t| t.eq_ignore_ascii_case(&tag)) {
            self.palette_tags.push(tag);
        }
        self.palette_selected = None;
        self.palette_input.update(cx, |st, cx| st.emplace("", cx));
        let fh = self.palette_input.focus_handle(cx);
        self.focus_guard.request_now(fh, window, cx);
        self.schedule_palette_search(cx);
        cx.notify();
    }

    pub fn remove_palette_tag(&mut self, tag: &str, window: &mut Window, cx: &mut Context<Self>) {
        self.palette_tags.retain(|t| !t.eq_ignore_ascii_case(tag));
        self.palette_selected = None;
        let fh = self.palette_input.focus_handle(cx);
        self.focus_guard.request_now(fh, window, cx);
        self.schedule_palette_search(cx);
        cx.notify();
    }

    pub fn pop_palette_tag(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.palette_tags.pop().is_some() {
            self.palette_selected = None;
            let fh = self.palette_input.focus_handle(cx);
            self.focus_guard.request_now(fh, window, cx);
            self.schedule_palette_search(cx);
            cx.notify();
        }
    }

    fn schedule_palette_search(&mut self, cx: &mut Context<Self>) {
        let q = self.palette_input.read(cx).as_str().trim().to_string();
        let tags = self.palette_tags.clone();
        self.palette_search_gen = self.palette_search_gen.wrapping_add(1);
        let seq = self.palette_search_gen;

        if q.len() < 2 && tags.is_empty() {
            self.palette_search_hits.clear();
            self.palette_search_semantic = false;
            self.palette_search_busy = false;
            return;
        }

        let mut parts: Vec<String> = tags.iter().map(|t| format!("tag:{t}")).collect();
        if !q.is_empty() {
            parts.push(q.clone());
        }
        let full_q = parts.join(" ");
        self.palette_search_busy = true;
        self.ensure_palette_shimmer_loop(cx);
        let api = self.api.clone();
        let run_semantic = !q.is_empty();

        cx.spawn(async move |weak, cx| {
            // Phase 1 (50ms): Instant FTS5 lexical search (~15ms, zero embedder contention)
            let quick_delay = if q.is_empty() { 10 } else { 35 };
            cx.background_executor()
                .timer(Duration::from_millis(quick_delay))
                .await;
            let still_current = weak
                .update(cx, |this, _| this.palette_open && this.palette_search_gen == seq)
                .unwrap_or(false);
            if !still_current {
                return;
            }
            if let Ok(sr) = api.search_quick(&full_q, None).await {
                let _ = weak.update(cx, |this, cx| {
                    if !this.palette_open || this.palette_search_gen != seq {
                        return;
                    }
                    if !run_semantic {
                        this.palette_search_busy = false;
                    }
                    this.palette_search_semantic = sr.semantic;
                    this.palette_search_hits = sr.items;
                    this.palette_reveal_anim.snap(0.);
                    this.palette_reveal_anim.set_target(1., cx);
                    let total = this.filtered_palette_entries(cx).len();
                    if let Some(sel) = this.palette_selected {
                        if sel >= total {
                            this.palette_selected = None;
                        }
                    }
                    cx.notify();
                });
            }

            if !run_semantic {
                return;
            }

            // Phase 2 (280ms pause): Full Hybrid + EmbeddingGemma 2 semantic search (zero 429 pileup while typing!)
            cx.background_executor()
                .timer(Duration::from_millis(210))
                .await;
            let still_current = weak
                .update(cx, |this, _| this.palette_open && this.palette_search_gen == seq)
                .unwrap_or(false);
            if !still_current {
                return;
            }
            let res = api.search(&full_q, None).await;
            // Fan out to other connected saved servers for unified multi-server Cmd+K!
            let extra_profiles: Vec<SavedServerProfile> = weak
                .update(cx, |this, _| {
                    let active_id = this.active_server_id.clone().unwrap_or_default();
                    this.saved_servers
                        .iter()
                        .filter(|s| s.server_id != active_id && !s.base_url.is_empty() && s.token.is_some())
                        .take(3)
                        .cloned()
                        .collect()
                })
                .unwrap_or_default();
            let mut remote_hits: Vec<(String, String, SearchHit)> = Vec::new();
            for prof in extra_profiles {
                let rcli = ApiClient::with_base_url_and_token(prof.base_url.clone(), prof.token.clone());
                if let Ok(rsr) = rcli.search(&full_q, None).await {
                    for mut h in rsr.items.into_iter().take(4) {
                        h.display_title = Some(format!(
                            "[{}] {}",
                            prof.display_name,
                            h.display_title.as_deref().unwrap_or(&h.node.name)
                        ));
                        remote_hits.push((h.node.id.clone(), prof.server_id.clone(), h));
                    }
                }
            }
            let _ = weak.update(cx, |this, cx| {
                if !this.palette_open || this.palette_search_gen != seq {
                    return;
                }
                this.palette_search_busy = false;
                this.palette_remote_server_by_node.clear();
                if let Ok(sr) = res {
                    this.palette_search_semantic = sr.semantic;
                    let mut merged = sr.items;
                    for (nid, sid, h) in remote_hits {
                        this.palette_remote_server_by_node.insert(nid, sid);
                        merged.push(h);
                    }
                    this.palette_search_hits = merged;
                    this.palette_reveal_anim.snap(0.);
                    this.palette_reveal_anim.set_target(1., cx);
                    let total = this.filtered_palette_entries(cx).len();
                    if let Some(sel) = this.palette_selected {
                        if sel >= total {
                            this.palette_selected = None;
                        }
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    pub fn close_palette(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.palette_open = false;
        self.palette_anim.set_target(0., cx);
        self.focus_guard.request_now(self.focus.clone(), window, cx);
        cx.notify();
    }

    // ---- Modular File Viewer Extension Host ----

    pub fn server_disabled_viewers(&self) -> &[String] {
        self.config
            .as_ref()
            .map(|c| c.viewers_disabled.as_slice())
            .unwrap_or(&[])
    }

    pub fn toggle_viewer_extension(&mut self, ext_id: &str, cx: &mut Context<Self>) {
        if let Some(pos) = self.disabled_viewers.iter().position(|d| d == ext_id) {
            self.disabled_viewers.remove(pos);
        } else {
            self.disabled_viewers.push(ext_id.to_string());
        }
        save_disabled_viewers(&self.disabled_viewers);
        cx.notify();
    }

    /// Default click/Enter action for a file: open in the Viewer Extension Host when
    /// a rich viewer extension matches (e.g. MP4, image, PDF, Markdown, code), or
    /// fall back to the Inspector Drawer for unknown binaries.
    pub fn open_file_default(&mut self, node: DriveNode, cx: &mut Context<Self>) {
        let vf = ViewerFile::from_node(&node, ViewerSurface::Drive, true);
        if self.viewer_registry.has_rich_viewer(
            &vf,
            self.server_disabled_viewers(),
            &self.disabled_viewers,
        ) {
            self.open_viewer(node, None, cx);
        } else {
            self.open_file_default(node, cx);
        }
    }

    pub fn open_viewer(
        &mut self,
        node: DriveNode,
        preferred_ext_id: Option<String>,
        cx: &mut Context<Self>,
    ) {
        self.close_context_menu(cx);
        let vf = ViewerFile::from_node(&node, ViewerSurface::Drive, true);
        let resolved = self.viewer_registry.resolve(
            &vf,
            preferred_ext_id.as_deref(),
            self.server_disabled_viewers(),
            &self.disabled_viewers,
        );
        let chosen_id = resolved.map(|e| e.manifest().id.to_string());
        let needs_text = resolved.map(|e| e.needs_text_body()).unwrap_or(false);

        unmount_viewer_portal();
        self.viewer_public_token = None;
        self.viewer_node = Some(node.clone());
        self.viewer_ext_id = chosen_id;
        self.viewer_text = None;
        self.viewer_error = None;
        self.viewer_loading = needs_text;
        self.viewer_anim.snap(0.);
        self.viewer_anim.set_target(1., cx);
        self.focus_guard.request(self.focus.clone());
        cx.notify();

        self.viewer_intel_open = false;
        if let Some(pid) = node.parent_id.clone() {
            if !self.folder_cache.contains_key(&pid) {
                self.prefetch_folder_children(pid, cx);
            }
        }
        if needs_text {
            self.fetch_viewer_text(node.id.clone(), cx);
        }
        self.fetch_viewer_enrichment(node.id, cx);
    }

    pub fn switch_viewer_extension(&mut self, ext_id: String, cx: &mut Context<Self>) {
        let Some(node) = self.viewer_node.clone() else {
            return;
        };
        let vf = ViewerFile::from_node(&node, ViewerSurface::Drive, true);
        let resolved = self.viewer_registry.resolve(
            &vf,
            Some(&ext_id),
            self.server_disabled_viewers(),
            &self.disabled_viewers,
        );
        let needs_text = resolved.map(|e| e.needs_text_body()).unwrap_or(false);
        unmount_viewer_portal();
        self.viewer_ext_id = Some(ext_id);
        self.viewer_error = None;
        if needs_text && self.viewer_text.is_none() {
            self.viewer_loading = true;
            self.fetch_viewer_text(node.id, cx);
        } else {
            self.viewer_loading = false;
        }
        cx.notify();
    }

    fn fetch_viewer_text(&mut self, node_id: String, cx: &mut Context<Self>) {
        let api = self.api.clone();
        let path = if let Some(tok) = &self.viewer_public_token {
            api.public_content_url(tok, Some(&node_id))
        } else {
            format!("/api/v1/nodes/{node_id}/download")
        };
        cx.spawn(async move |weak, cx| match api.fetch_text_path(&path).await {
            Ok(txt) => {
                let _ = weak.update(cx, |this, cx| {
                    if this.viewer_node.as_ref().map(|n| n.id.as_str()) == Some(node_id.as_str()) {
                        this.viewer_text = Some(txt);
                        this.viewer_loading = false;
                        cx.notify();
                    }
                });
            }
            Err(e) => {
                let _ = weak.update(cx, |this, cx| {
                    if this.viewer_node.as_ref().map(|n| n.id.as_str()) == Some(node_id.as_str()) {
                        this.viewer_error = Some(e.to_string());
                        this.viewer_loading = false;
                        cx.notify();
                    }
                });
            }
        })
        .detach();
    }

    pub fn close_viewer(&mut self, cx: &mut Context<Self>) {
        unmount_viewer_portal();
        self.viewer_node = None;
        self.viewer_public_token = None;
        self.viewer_ext_id = None;
        self.viewer_text = None;
        self.viewer_error = None;
        self.viewer_loading = false;
        self.viewer_enrichment = None;
        self.viewer_enrichment_loading = false;
        self.viewer_enriching = false;
        self.viewer_similar.clear();
        self.viewer_intel_open = false;
        self.viewer_anim.set_target(0., cx);
        self.focus_guard.request(self.focus.clone());
        cx.notify();
    }

    fn filtered_palette_entries(&self, cx: &App) -> Vec<(CommandItem, PaletteCmd)> {
        let q = self.palette_input.read(cx).as_str().trim().to_lowercase();
        let q_tag = q.trim_start_matches('#').trim_start_matches("tag:");
        let is_admin = self
            .me
            .as_ref()
            .map(|m| m.user.is_admin())
            .unwrap_or(false);
        let mut results: Vec<(CommandItem, PaletteCmd)> = Vec::new();

        // 1. Tag Filter Suggestions (first! so typing "shan" offers `#shanties` -> Enter locks pill & keeps typing)
        if let Some(ref facets) = self.tag_facets {
            for label in &facets.labels {
                if self.palette_tags.iter().any(|t| t.eq_ignore_ascii_case(&label.name)) {
                    continue;
                }
                let lname = label.name.to_lowercase();
                let matches_tag = if q.is_empty() {
                    self.palette_tags.is_empty()
                } else {
                    lname.contains(q_tag) || q_tag.contains(&lname)
                };
                if matches_tag {
                    results.push((
                        CommandItem {
                            id: SharedString::from(format!("tag-filter-{}", label.name)),
                            group: "Filter by Tag".into(),
                            title: format!("Filter by #{}", label.name).into(),
                            subtitle: format!("{} items · Enter to apply & keep searching", label.count).into(),
                            icon: IconName::Tag,
                            shortcut: Some(vec!["Enter"]),
                            meta_chip: None,
                        snippet: None,
                            badge: Some("Tag filter".into()),
                        },
                        PaletteCmd::AddTagFilter(label.name.clone()),
                    ));
                    if results.len() >= 4 {
                        break;
                    }
                }
            }
        }

        // 2. Live Hybrid FTS5 + EmbeddingGemma 2 Search Results
        let mut seen_node_ids = std::collections::HashSet::new();
        if !self.palette_search_hits.is_empty() {
            let group_label: SharedString = if !self.palette_tags.is_empty() {
                let tag_list = self
                    .palette_tags
                    .iter()
                    .map(|t| format!("#{t}"))
                    .collect::<Vec<_>>()
                    .join(" ");
                format!("Results in {tag_list}").into()
            } else if self.palette_search_semantic {
                "Hybrid Search (FTS + EmbeddingGemma 2)".into()
            } else {
                "Search Results".into()
            };

            for hit in self.palette_search_hits.iter().take(12) {
                seen_node_ids.insert(hit.node.id.clone());
                let kind = file_kind_for(&hit.node);
                let loc = hit
                    .location
                    .as_ref()
                    .map(|l| l.name.clone())
                    .unwrap_or_else(|| {
                        if hit.node.is_folder() {
                            "folder".into()
                        } else {
                            format_bytes(hit.node.size)
                        }
                    });
                let snippet = hit
                    .snippets
                    .first()
                    .map(|s| s.text.trim().to_string())
                    .filter(|s| !s.is_empty())
                    .map(SharedString::from);
                let badge = if !hit.r#match.is_empty() {
                    Some(SharedString::from(hit.r#match.clone()))
                } else {
                    None
                };
                let primary_title = hit
                    .display_title
                    .as_deref()
                    .filter(|t| !t.trim().is_empty())
                    .unwrap_or(&hit.node.name)
                    .to_string();
                let meta_chip = if !hit.node.is_folder() && primary_title != hit.node.name {
                    Some(SharedString::from(hit.node.name.clone()))
                } else if hit.node.is_folder() {
                    Some(SharedString::from("folder"))
                } else {
                    None
                };
                // Trim redundant leaf folder from breadcrumb when DisplayTitle already names it
                let clean_loc = if let Some(stripped) = loc.strip_suffix(&format!("/{primary_title}")) {
                    stripped.replace('/', " / ")
                } else {
                    loc.replace('/', " / ")
                };
                results.push((
                    CommandItem {
                        id: SharedString::from(format!("sr-{}", hit.node.id)),
                        group: group_label.clone(),
                        title: primary_title.into(),
                        subtitle: clean_loc.into(),
                        icon: kind.icon(),
                        shortcut: None,
                        meta_chip,
                        snippet,
                        badge,
                    },
                    if hit.node.is_folder() {
                        PaletteCmd::OpenFolder(hit.node.id.clone())
                    } else {
                        PaletteCmd::OpenFile(hit.node.clone())
                    },
                ));
            }
        }

        // When tag filter chips are active, keep palette focused on filtered results + quick clear action
        if !self.palette_tags.is_empty() {
            if results.is_empty() && !self.palette_search_busy {
                results.push((
                    CommandItem {
                        id: "clear-tag-filters".into(),
                        group: "Filters".into(),
                        title: "Clear active tag filters".into(),
                        subtitle: "search across entire drive".into(),
                        icon: IconName::X,
                        shortcut: None,
                        meta_chip: None,
                        snippet: None,
                        badge: None,
                    },
                    PaletteCmd::ClearTagFilters,
                ));
            }
            return results;
        }

        // 3. Commands, Plugins, Navigation, Loaded Items & Themes
        let mut rest: Vec<(CommandItem, PaletteCmd)> = Vec::new();

        for act in &self.plugin_quick_actions {
            rest.push((
                CommandItem {
                    id: SharedString::from(format!("plugin-{}-{}", act.binding_id, act.action_id)),
                    group: "Plugins".into(),
                    title: act.cmd_k_title.clone().into(),
                    subtitle: format!("{} · {}", act.scope_path, act.plugin_name).into(),
                    icon: crate::views::plugins::plugin_icon(&act.icon),
                    shortcut: None,
                    meta_chip: None,
                        snippet: None,
                    badge: Some("Plugin".into()),
                },
                PaletteCmd::PluginAction(act.clone()),
            ));
        }

        rest.extend(vec![
            (
                CommandItem {
                    id: "cmd-upload".into(),
                    group: "Actions".into(),
                    title: "Upload files to current folder".into(),
                    subtitle: "choose from computer".into(),
                    icon: IconName::Upload,
                    shortcut: None,
                    meta_chip: None,
                        snippet: None,
                    badge: None,
                },
                PaletteCmd::UploadPicker,
            ),
            (
                CommandItem {
                    id: "cmd-newfolder".into(),
                    group: "Actions".into(),
                    title: "Create new folder".into(),
                    subtitle: "in current directory".into(),
                    icon: IconName::FolderPlus,
                    shortcut: None,
                    meta_chip: None,
                        snippet: None,
                    badge: None,
                },
                PaletteCmd::NewFolder,
            ),
            (
                CommandItem {
                    id: "cmd-signout".into(),
                    group: "Actions".into(),
                    title: "Sign out".into(),
                    subtitle: "end session".into(),
                    icon: IconName::User,
                    shortcut: None,
                    meta_chip: None,
                        snippet: None,
                    badge: None,
                },
                PaletteCmd::SignOut,
            ),
        ]);

        for &tab in NavTab::PRIMARY {
            rest.push((
                CommandItem {
                    id: SharedString::from(format!("nav-{}", tab.label())),
                    group: "Navigate".into(),
                    title: tab.label().into(),
                    subtitle: "view".into(),
                    icon: tab.icon(),
                    shortcut: None,
                    meta_chip: None,
                        snippet: None,
                    badge: None,
                },
                PaletteCmd::Route(tab.default_route()),
            ));
        }
        for stab in SettingsTab::tabs(is_admin) {
            rest.push((
                CommandItem {
                    id: SharedString::from(format!("set-{}", stab.slug())),
                    group: "Settings".into(),
                    title: format!("Settings · {}", stab.label()).into(),
                    subtitle: "settings".into(),
                    icon: stab.icon(),
                    shortcut: None,
                    meta_chip: None,
                        snippet: None,
                    badge: None,
                },
                PaletteCmd::Route(Route::Settings { tab: stab }),
            ));
        }

        // Loaded Drive items (only ones not already returned by live server search)
        for node in self.folder_cache.values().flat_map(|v| v.iter()).take(200) {
            if !seen_node_ids.insert(node.id.clone()) {
                continue;
            }
            let kind = file_kind_for(node);
            rest.push((
                CommandItem {
                    id: SharedString::from(format!("node-{}", node.id)),
                    group: "Recent in View".into(),
                    title: node.name.clone().into(),
                    subtitle: if node.is_folder() {
                        "folder".into()
                    } else {
                        format_bytes(node.size).into()
                    },
                    icon: kind.icon(),
                    shortcut: None,
                    meta_chip: None,
                        snippet: None,
                    badge: None,
                },
                if node.is_folder() {
                    PaletteCmd::OpenFolder(node.id.clone())
                } else {
                    PaletteCmd::OpenFile(node.clone())
                },
            ));
        }

        rest.push((
            CommandItem {
                id: "toggle-light-dark".into(),
                group: "Appearance".into(),
                title: "Toggle Light / Dark mode".into(),
                subtitle: "switch surface polarity".into(),
                icon: IconName::Sun,
                shortcut: None,
                meta_chip: None,
                        snippet: None,
                badge: None,
            },
            PaletteCmd::ToggleLightDark,
        ));
        for &p in ThemePreset::ALL {
            rest.push((
                CommandItem {
                    id: SharedString::from(format!("preset-{}", p.label())),
                    group: "Appearance".into(),
                    title: format!("Switch theme to {}", p.label()).into(),
                    subtitle: "theme preset".into(),
                    icon: IconName::Palette,
                    shortcut: None,
                    meta_chip: None,
                        snippet: None,
                    badge: None,
                },
                PaletteCmd::ApplyPreset(p),
            ));
        }

        let max_extra = if q.is_empty() { 10 } else { 6 };
        let filtered_rest: Vec<_> = if q.is_empty() {
            rest.into_iter().take(max_extra).collect()
        } else {
            rest.into_iter()
                .filter(|(c, _)| {
                    c.title.to_lowercase().contains(&q)
                        || c.subtitle.to_lowercase().contains(&q)
                        || c.group.to_lowercase().contains(&q)
                })
                .take(max_extra)
                .collect()
        };
        results.extend(filtered_rest);
        results
    }

    fn execute_palette_cmd(&mut self, cmd: PaletteCmd, window: &mut Window, cx: &mut Context<Self>) {
        // Keep ⌘K open & focused when applying or clearing tag filters!
        match cmd {
            PaletteCmd::AddTagFilter(tag) => {
                self.add_palette_tag(tag, window, cx);
                return;
            }
            PaletteCmd::ClearTagFilters => {
                self.palette_tags.clear();
                self.palette_selected = None;
                let fh = self.palette_input.focus_handle(cx);
                self.focus_guard.request_now(fh, window, cx);
                self.schedule_palette_search(cx);
                cx.notify();
                return;
            }
            _ => {}
        }
        self.close_palette(window, cx);
        match cmd {
            PaletteCmd::AddTagFilter(_) | PaletteCmd::ClearTagFilters => unreachable!(),
            PaletteCmd::OpenFile(n) => {
                if let Some(pid) = n.parent_id.clone() {
                    if matches!(self.route, Route::Drive { .. }) {
                        self.open_folder(pid, TransitionKind::Forward, cx);
                    }
                }
                self.open_file_default(n, cx);
            }
            PaletteCmd::Route(r) => self.navigate(r, cx),
            PaletteCmd::OpenFolder(id) => self.open_folder(id, TransitionKind::Forward, cx),
            PaletteCmd::InspectNode(n) => self.open_inspector(n, cx),
            PaletteCmd::PluginAction(act) => self.open_plugin_action_modal(act, "cmd_k".into(), window, cx),
            PaletteCmd::UploadPicker => {
                self.upload_target_folder = self.active_folder_id();
                crate::browser_bridge::open_file_picker();
            }
            PaletteCmd::NewFolder => {
                if let Some(pid) = self.active_folder_id() {
                    self.open_new_folder_modal(pid, window, cx);
                }
            }
            PaletteCmd::ApplyPreset(p) => {
                self.update_theme(
                    |c| {
                        c.preset = p;
                        c.accent = p.default_accent();
                        c.custom_accent_hex = None;
                        c.custom_canvas_hex = None;
                    },
                    cx,
                );
            }
            PaletteCmd::ToggleLightDark => {
                let dark_now = cx.theme().is_dark;
                self.update_theme(
                    |c| {
                        c.custom_canvas_hex = None;
                        if dark_now {
                            c.preset = ThemePreset::GalleryLight;
                            c.accent = AccentPreset::Marine;
                        } else {
                            c.preset = ThemePreset::PockCarbon;
                            c.accent = AccentPreset::Emerald;
                        }
                    },
                    cx,
                );
            }
            PaletteCmd::SignOut => self.sign_out(cx),
        }
    }

    // ---- Generalized Focus Ring & Keyboard Navigation ----

    fn context_menu_item_count(&self) -> usize {
        match self.context_menu.as_ref().map(|(_, t)| t) {
            Some(ContextMenuTarget::FolderCanvas(_)) => 7,
            Some(ContextMenuTarget::Node(node)) => {
                if node.is_folder() {
                    7
                } else {
                    6
                }
            }
            None => 0,
        }
    }

    fn execute_context_menu_index(
        &mut self,
        idx: usize,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let Some((_, target)) = self.context_menu.clone() else {
            return;
        };
        self.close_context_menu(cx);
        match target {
            ContextMenuTarget::FolderCanvas(folder_id) => match idx {
                0 => self.open_new_folder_modal(folder_id, window, cx),
                1 => {
                    self.upload_target_folder = Some(folder_id);
                    crate::browser_bridge::open_file_picker();
                }
                2 => self.upload_synthetic_sample(cx),
                3 => self.fetch_folder(folder_id, cx),
                4 => {
                    self.folder_mode = 0;
                    self.folder_mode_anim.set_target(0., cx);
                    cx.notify();
                }
                5 => {
                    self.folder_mode = 1;
                    self.folder_mode_anim.set_target(1., cx);
                    cx.notify();
                }
                6 => {
                    self.folder_mode = 2;
                    self.folder_mode_anim.set_target(2., cx);
                    self.ensure_miller_chain_loaded(cx);
                    cx.notify();
                }
                _ => {}
            },
            ContextMenuTarget::Node(node) => {
                let is_folder = node.is_folder();
                if is_folder {
                    match idx {
                        0 => self.open_folder(node.id, TransitionKind::Forward, cx),
                        1 => self.open_new_folder_modal(node.id, window, cx),
                        2 => self.open_share_modal(node, window, cx),
                        3 => self.open_rename_modal(node, window, cx),
                        4 => self.toggle_pin(node, cx),
                        5 => self.toggle_seal(node, cx),
                        6 => self.trash_node(node, cx),
                        _ => {}
                    }
                } else {
                    match idx {
                        0 => self.open_viewer(node, None, cx),
                        1 => self.start_real_download(node, cx),
                        2 => self.open_share_modal(node, window, cx),
                        3 => self.open_rename_modal(node, window, cx),
                        4 => self.toggle_pin(node, cx),
                        5 => self.trash_node(node, cx),
                        _ => {}
                    }
                }
            }
        }
    }

    /// Items currently navigable with `↑`/`↓`/`Tab` on the active route.
    fn navigable_route_nodes(&self) -> Vec<DriveNode> {
        match &self.route {
            Route::Drive { .. } => self
                .active_folder_id()
                .and_then(|fid| self.folder_cache.get(&fid))
                .map(|v| (**v).clone())
                .unwrap_or_default(),
            Route::Photos => self.photos_items.clone(),
            Route::Recent => self.recent_items.clone(),
            Route::Shared => self.shared_items.clone(),
            Route::Trash => self.trash_items.clone(),
            Route::Search { .. } => self.search_hits.iter().map(|h| h.node.clone()).collect(),
            _ => Vec::new(),
        }
    }

    fn cycle_route_selection(&mut self, reverse: bool, cx: &mut Context<Self>) -> bool {
        let items = self.navigable_route_nodes();
        if items.is_empty() {
            return false;
        }
        let next_idx = match self
            .selected_node_id
            .as_deref()
            .and_then(|sid| items.iter().position(|n| n.id == sid))
        {
            Some(idx) => cycle_index(idx, items.len(), reverse),
            None => {
                if reverse {
                    items.len() - 1
                } else {
                    0
                }
            }
        };
        self.selected_node_id = Some(items[next_idx].id.clone());
        cx.notify();
        true
    }

    /// True when `EditableText` `↑`/`↓` should drive list/overlay/form navigation
    /// rather than collapsing the single-line text caret to start/end.
    fn should_intercept_vertical_nav(&self) -> bool {
        self.palette_open
            || self.context_menu.is_some()
            || self.me.is_none()
            || matches!(self.modal, Some(ActiveModal::Share { .. }))
            || (matches!(self.route, Route::Search { .. }) && !self.search_hits.is_empty())
    }

    pub fn handle_tab(&mut self, reverse: bool, window: &mut Window, cx: &mut Context<Self>) {
        // 1. Command Center (⌘K): cycle results while keeping search input focused
        //    so typing, Tab, Shift+Tab, ↑/↓, and Enter interleave seamlessly.
        if self.palette_open {
            let count = self.filtered_palette_entries(cx).len();
            if count > 0 {
                self.palette_selected = match (self.palette_selected, reverse) {
                (None, false) => Some(0),
                (None, true) => Some(count - 1),
                (Some(0), true) => None,
                (Some(i), true) => Some(i - 1),
                (Some(i), false) if i + 1 < count => Some(i + 1),
                (Some(_), false) => Some(0),
            };
            }
            let pfh = self.palette_input.focus_handle(cx);
            if !pfh.is_focused(window) {
                self.focus_guard.request_now(pfh, window, cx);
            }
            cx.notify();
            return;
        }

        // 2. Context Menu: cycle clickable items
        if self.context_menu.is_some() {
            let count = self.context_menu_item_count();
            if count > 0 {
                let next = match self.context_menu_selected {
                    Some(idx) => cycle_index(idx, count, reverse),
                    None => if reverse { count - 1 } else { 0 },
                };
                self.context_menu_selected = Some(next);
                cx.notify();
            }
            return;
        }

        // 3. Unauthenticated Public Share unlock
        if matches!(self.route, Route::PublicShare { .. }) {
            let ring = FocusRing::new([self.public_pw_input.focus_handle(cx)]);
            ring.cycle(reverse, window, cx);
            cx.notify();
            return;
        }

        // 4. Sign-in form
        if self.me.is_none() {
            let ring = FocusRing::new([
                self.login_id_input.focus_handle(cx),
                self.login_pw_input.focus_handle(cx),
            ]);
            ring.cycle(reverse, window, cx);
            cx.notify();
            return;
        }

        // 5. Active Modal (focus-trapped inside the modal)
        if let Some(modal) = &self.modal {
            let ring = match modal {
                ActiveModal::NewFolder { .. } | ActiveModal::Rename { .. } => {
                    FocusRing::new([self.modal_text_input.focus_handle(cx)])
                }
                ActiveModal::Share { .. } => FocusRing::new([
                    self.share_label_input.focus_handle(cx),
                    self.share_pw_input.focus_handle(cx),
                ]),
                ActiveModal::PluginAction { action, .. } => {
                    let count = action.fields.iter().filter(|f| f.kind != "boolean").count();
                    let handles: Vec<FocusHandle> = self
                        .plugin_modal_inputs
                        .iter()
                        .take(count.max(1))
                        .map(|e| e.focus_handle(cx))
                        .collect();
                    FocusRing::new(handles)
                }
            };
            ring.cycle(reverse, window, cx);
            cx.notify();
            return;
        }

        // 6. Inspector Drawer
        if self.drawer_open {
            let ring = FocusRing::new([self.tag_add_input.focus_handle(cx)]);
            ring.cycle(reverse, window, cx);
            cx.notify();
            return;
        }

        // 7. Active Route focus ring or list selection
        match &self.route {
            Route::Settings {
                tab: SettingsTab::Account,
            } => {
                let ring = FocusRing::new([
                    self.pw_cur_input.focus_handle(cx),
                    self.pw_new_input.focus_handle(cx),
                    self.pw_confirm_input.focus_handle(cx),
                ]);
                ring.cycle(reverse, window, cx);
                cx.notify();
            }
            Route::Settings {
                tab: SettingsTab::Tokens,
            } => {
                let ring = FocusRing::new([self.token_name_input.focus_handle(cx)]);
                ring.cycle(reverse, window, cx);
                cx.notify();
            }
            Route::Search { .. } => {
                let ring = FocusRing::new([self.search_input.focus_handle(cx)]);
                ring.cycle(reverse, window, cx);
                cx.notify();
            }
            Route::Drive { .. } | Route::Recent | Route::Shared | Route::Trash => {
                self.cycle_route_selection(reverse, cx);
            }
            _ => {}
        }
    }

    pub fn handle_nav_vertical(&mut self, up: bool, window: &mut Window, cx: &mut Context<Self>) {
        // 1. Command Center (⌘K): always works regardless of which child holds focus
        if self.palette_open {
            let count = self.filtered_palette_entries(cx).len();
            if count > 0 {
                self.palette_selected = match (self.palette_selected, up) {
                    (None, false) => Some(0),
                    (None, true) => Some(count - 1),
                    (Some(0), true) => None,
                    (Some(i), true) => Some(i - 1),
                    (Some(i), false) if i + 1 < count => Some(i + 1),
                    (Some(_), false) => Some(0),
                };
            } else {
                self.palette_selected = None;
            }
            let pfh = self.palette_input.focus_handle(cx);
            if !pfh.is_focused(window) {
                self.focus_guard.request_now(pfh, window, cx);
            }
            cx.notify();
            return;
        }

        // 2. Context Menu
        if self.context_menu.is_some() {
            let count = self.context_menu_item_count();
            if count > 0 {
                let next = match self.context_menu_selected {
                    Some(idx) => cycle_index(idx, count, up),
                    None => if up { count - 1 } else { 0 },
                };
                self.context_menu_selected = Some(next);
                cx.notify();
            }
            return;
        }

        // 3. Sign-in form
        if self.me.is_none() {
            let ring = FocusRing::new([
                self.login_id_input.focus_handle(cx),
                self.login_pw_input.focus_handle(cx),
            ]);
            ring.cycle(up, window, cx);
            cx.notify();
            return;
        }

        // 4. Share modal fields
        if matches!(self.modal, Some(ActiveModal::Share { .. })) {
            let ring = FocusRing::new([
                self.share_label_input.focus_handle(cx),
                self.share_pw_input.focus_handle(cx),
            ]);
            ring.cycle(up, window, cx);
            cx.notify();
            return;
        }

        if self.modal.is_some() || self.drawer_open {
            return;
        }

        // 5. Drive / Recent / Shared / Trash / Search results
        self.cycle_route_selection(up, cx);
    }

    pub fn handle_nav_horizontal(
        &mut self,
        left: bool,
        _window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.palette_open
            || self.context_menu.is_some()
            || self.modal.is_some()
            || self.drawer_open
            || self.me.is_none()
        {
            return;
        }
        match self.route.clone() {
            Route::Drive { .. } => {
                if left {
                    self.navigate_parent_folder(cx);
                } else if let Some(sid) = self.selected_node_id.clone() {
                    if let Some(node) = self
                        .navigable_route_nodes()
                        .into_iter()
                        .find(|n| n.id == sid)
                    {
                        if node.is_folder() {
                            self.open_folder(node.id, TransitionKind::Forward, cx);
                        }
                    }
                }
            }
            Route::Settings { tab } => {
                let is_admin = self.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false);
                let tabs = SettingsTab::tabs(is_admin);
                if let Some(pos) = tabs.iter().position(|t| *t == tab) {
                    let next = tabs[cycle_index(pos, tabs.len(), left)];
                    self.navigate(Route::Settings { tab: next }, cx);
                }
            }
            _ => {}
        }
    }

    fn navigate_parent_folder(&mut self, cx: &mut Context<Self>) {
        if self.current_path.len() >= 2 {
            let parent_id = self.current_path[self.current_path.len() - 2].id.clone();
            self.open_folder(parent_id, TransitionKind::Back, cx);
        }
    }

    pub fn handle_navigate_back(&mut self, _window: &mut Window, cx: &mut Context<Self>) {
        if self.palette_open
            || self.context_menu.is_some()
            || self.modal.is_some()
            || self.drawer_open
            || self.me.is_none()
        {
            return;
        }
        if matches!(self.route, Route::Drive { .. }) {
            self.navigate_parent_folder(cx);
        }
    }

    pub fn handle_enter(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.palette_open {
            let matches = self.filtered_palette_entries(cx);
            if let Some(sel) = self.palette_selected {
                if let Some((_, cmd)) = matches.get(sel).cloned() {
                    self.execute_palette_cmd(cmd, window, cx);
                    return;
                }
            }
            let q = self.palette_input.read(cx).as_str().trim().to_string();
            if !q.is_empty() || !self.palette_tags.is_empty() {
                self.submit_palette_to_search_page(window, cx);
            }
            return;
        }
        if self.context_menu.is_some() {
            let idx = self.context_menu_selected.unwrap_or(0);
            self.execute_context_menu_index(idx, window, cx);
            return;
        }
        if let Route::PublicShare { token } = self.route.clone() {
            if self.public_search_input.focus_handle(cx).is_focused(window) {
                self.submit_public_search(token, cx);
            } else if self
                .public_link
                .as_ref()
                .map(|l| l.requires_password && l.node.is_none())
                .unwrap_or(false)
            {
                self.unlock_public_link(token, cx);
            }
            return;
        }
        if self.me.is_none() {
            self.submit_local_login(cx);
            return;
        }
        if let Some(modal) = self.modal.clone() {
            match modal {
                ActiveModal::NewFolder { parent_id } => self.submit_create_folder(parent_id, cx),
                ActiveModal::Rename { node } => self.submit_rename(node, cx),
                ActiveModal::Share { node } => self.submit_create_share_link(node.id, cx),
                ActiveModal::PluginAction { action, trigger } => self.submit_plugin_action(action, trigger, cx),
            }
            return;
        }
        if self.drawer_open && self.tag_add_input.focus_handle(cx).is_focused(window) {
            self.add_tag_to_inspected(cx);
            return;
        }
        match self.route.clone() {
            Route::Search { .. } => {
                if !self.search_input.focus_handle(cx).is_focused(window) {
                    if let Some(sid) = self.selected_node_id.clone() {
                        if let Some(hit) = self.search_hits.iter().find(|h| h.node.id == sid) {
                            let node = hit.node.clone();
                            if node.is_folder() {
                                self.open_folder(node.id, TransitionKind::Forward, cx);
                            } else {
                                self.open_file_default(node, cx);
                            }
                            return;
                        }
                    }
                }
                self.run_search(cx);
            }
            Route::Settings {
                tab: SettingsTab::Account,
            } => self.submit_change_password(cx),
            Route::Settings {
                tab: SettingsTab::Tokens,
            } => self.create_personal_token(false, cx),
            Route::Drive { .. } | Route::Recent | Route::Shared => {
                if let Some(sid) = self.selected_node_id.clone() {
                    if let Some(node) = self
                        .navigable_route_nodes()
                        .into_iter()
                        .find(|n| n.id == sid)
                    {
                        if node.is_folder() {
                            self.open_folder(node.id, TransitionKind::Forward, cx);
                        } else {
                            self.open_file_default(node, cx);
                        }
                    }
                }
            }
            _ => {}
        }
    }

    pub fn handle_cancel(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if self.palette_open {
            self.close_palette(window, cx);
        } else if self.viewer_node.is_some() {
            self.close_viewer(cx);
            self.focus_guard.request_now(self.focus.clone(), window, cx);
        } else if self.context_menu.is_some() {
            self.close_context_menu(cx);
            self.focus_guard.request_now(self.focus.clone(), window, cx);
        } else if self.modal.is_some() {
            self.close_modal(cx);
            self.focus_guard.request_now(self.focus.clone(), window, cx);
        } else if self.drawer_open {
            self.close_inspector(cx);
            self.focus_guard.request_now(self.focus.clone(), window, cx);
        } else if self.find_open {
            self.close_find(window, cx);
        } else if !self.focus.is_focused(window) {
            // Return focus cleanly from any text input to root without blurring the window.
            self.focus_guard.request_now(self.focus.clone(), window, cx);
            cx.notify();
        } else if !self.selected_node_ids.is_empty() || self.selected_node_id.is_some() {
            self.selected_node_ids.clear();
            self.last_selected_plan_pos = None;
            self.selected_node_id = None;
            cx.notify();
        }
    }

    /// Attach unified keyboard navigation actions to any root shell (`pock-pub-root`,
    /// `pock-auth-root`, or `pock-app-root`).
    fn attach_nav_handlers(&self, root: Stateful<Div>, cx: &mut Context<Self>) -> Stateful<Div> {
        root.capture_key_down(cx.listener(|this, ev: &KeyDownEvent, w, cx| {
            let k = ev.keystroke.key.as_str();
            if (ev.keystroke.modifiers.platform || ev.keystroke.modifiers.control)
                && k.eq_ignore_ascii_case("k")
                && this.me.is_some()
            {
                cx.stop_propagation();
                if this.palette_open {
                    this.close_palette(w, cx);
                } else {
                    this.open_palette(w, cx);
                }
            } else if (ev.keystroke.modifiers.platform || ev.keystroke.modifiers.control)
                && !ev.keystroke.modifiers.alt
                && k.eq_ignore_ascii_case("f")
                && (this.me.is_some() || matches!(this.route, Route::PublicShare { .. }))
            {
                cx.stop_propagation();
                this.open_find(w, cx);
            } else if k == "enter" && this.find_open && this.find_input.focus_handle(cx).is_focused(w) {
                cx.stop_propagation();
                this.step_find_match(ev.keystroke.modifiers.shift, cx);
            } else if this.viewer_node.is_some() && !this.palette_open && this.modal.is_none() && !this.find_open && !ev.keystroke.modifiers.platform && !ev.keystroke.modifiers.control && !ev.keystroke.modifiers.alt {
                if this.viewer_is_media() {
                    let shift = ev.keystroke.modifiers.shift;
                    let mut handled = true;
                    match k {
                        "space" | " " | "k" | "K" => control_viewer_media("toggle_play", 0.0),
                        "left" if !shift => control_viewer_media("seek_delta", -5.0),
                        "right" if !shift => control_viewer_media("seek_delta", 5.0),
                        "left" if shift => this.step_viewer_media(true, cx),
                        "right" if shift => this.step_viewer_media(false, cx),
                        "j" | "J" => control_viewer_media("seek_delta", -10.0),
                        "l" | "L" => control_viewer_media("seek_delta", 10.0),
                        "up" => control_viewer_media("volume_delta", 0.05),
                        "down" => control_viewer_media("volume_delta", -0.05),
                        "m" | "M" => control_viewer_media("toggle_mute", 0.0),
                        "f" | "F" => control_viewer_media("toggle_fullscreen", 0.0),
                        "p" | "P" if shift => this.step_viewer_media(true, cx),
                        "p" | "P" => control_viewer_media("toggle_pip", 0.0),
                        "n" | "N" if shift => this.step_viewer_media(false, cx),
                        "c" | "C" => control_viewer_media("toggle_captions", 0.0),
                        "i" | "I" => control_viewer_media("toggle_stats", 0.0),
                        "[" | "<" => control_viewer_media("rate_delta", -0.25),
                        "]" | ">" => control_viewer_media("rate_delta", 0.25),
                        "," => control_viewer_media("frame_step", -1.0),
                        "." => control_viewer_media("frame_step", 1.0),
                        "0" | "1" | "2" | "3" | "4" | "5" | "6" | "7" | "8" | "9" => {
                            let d = (k.as_bytes()[0] - b'0') as f64 / 10.0;
                            control_viewer_media("seek_percent", d);
                        }
                        _ => handled = false,
                    }
                    if handled {
                        cx.stop_propagation();
                    }
                } else if k == "left" || k == "right" {
                    cx.stop_propagation();
                    this.step_viewer_media(k == "left", cx);
                }
            } else if (ev.keystroke.modifiers.platform || ev.keystroke.modifiers.control)
                && !ev.keystroke.modifiers.alt
                && k.eq_ignore_ascii_case("a")
                && this.me.is_some()
                && this.focus.is_focused(w)
                && this.viewer_node.is_none()
                && !this.palette_open
                && this.modal.is_none()
                && matches!(this.route, Route::Drive { .. })
            {
                cx.stop_propagation();
                this.select_all_current_folder(cx);
            }
        }))
        .capture_action(cx.listener(|this, _: &edit::NavUp, w, cx| {
            if this.should_intercept_vertical_nav() {
                cx.stop_propagation();
                this.handle_nav_vertical(true, w, cx);
            }
        }))
        .capture_action(cx.listener(|this, _: &edit::NavDown, w, cx| {
            if this.should_intercept_vertical_nav() {
                cx.stop_propagation();
                this.handle_nav_vertical(false, w, cx);
            }
        }))
        .capture_action(cx.listener(|this, _: &edit::Escape, w, cx| {
            cx.stop_propagation();
            this.handle_cancel(w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::OpenCommandPalette, w, cx| {
            if this.me.is_some() {
                if this.palette_open {
                    this.close_palette(w, cx);
                } else {
                    this.open_palette(w, cx);
                }
            }
        }))
        .on_action(cx.listener(|this, _: &pock_nav::FocusNext, w, cx| {
            this.handle_tab(false, w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::FocusPrev, w, cx| {
            this.handle_tab(true, w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::NavUp, w, cx| {
            this.handle_nav_vertical(true, w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::NavDown, w, cx| {
            this.handle_nav_vertical(false, w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::NavLeft, w, cx| {
            this.handle_nav_horizontal(true, w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::NavRight, w, cx| {
            this.handle_nav_horizontal(false, w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::Confirm, w, cx| {
            this.handle_enter(w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::Cancel, w, cx| {
            this.handle_cancel(w, cx);
        }))
        .on_action(cx.listener(|this, _: &pock_nav::NavigateBack, w, cx| {
            this.handle_navigate_back(w, cx);
        }))
    }

    // ---- Shell Chrome ----

    fn render_sidebar(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let brand = self
            .config
            .as_ref()
            .map(|c| c.brand_name().to_string())
            .unwrap_or_else(|| "pock".into());
        let tabs = self.visible_nav_tabs(&theme);
        let nav_pos = self.nav_indicator_anim.sample(window, cx);
        let row_h = (34.0_f32 * theme.density_scale).round();
        let row_gap = 2.0_f32;
        let brand_tagline = self
            .config
            .as_ref()
            .and_then(|c| c.brand.as_ref())
            .map(|b| b.tagline.clone())
            .unwrap_or_default();
        let bar_y = nav_pos * (row_h + row_gap) + 5.0;
        let active_tab = self.route.nav_tab();
        let on_settings = matches!(self.route, Route::Settings { .. });

        let user_label = self
            .me
            .as_ref()
            .map(|m| m.user.display_name().to_string())
            .unwrap_or_default();
        let user_role = self
            .me
            .as_ref()
            .map(|m| m.user.base_role.clone())
            .unwrap_or_default();

        div()
            .flex()
            .flex_col()
            .justify_between()
            .w(px(theme.config.sidebar_style.width_px()))
            .h_full()
            .when(theme.config.shell_layout != ShellLayout::ArcFrame, |d| {
                let is_right = theme.config.shell_layout == ShellLayout::RightSidebar;
                match theme.config.sidebar_material {
                    SidebarMaterial::Docked => d
                        .bg(theme.bg_sidebar)
                        .when(!is_right, |x| x.border_r_1())
                        .when(is_right, |x| x.border_l_1())
                        .border_color(theme.border_subtle),
                    SidebarMaterial::Floating => d
                        .m(px(10.))
                        .rounded(px(16.))
                        .bg(with_alpha(theme.bg_sidebar, if theme.is_dark { 0.86 } else { 0.92 }))
                        .border_1()
                        .border_color(theme.border_strong)
                        .shadow(theme.shadow_lg()),
                    SidebarMaterial::Tinted => d
                        .bg(lerp_color(theme.bg_sidebar, theme.accent, if theme.is_dark { 0.14 } else { 0.08 }))
                        .when(!is_right, |x| x.border_r_1())
                        .when(is_right, |x| x.border_l_1())
                        .border_color(theme.accent_border),
                    SidebarMaterial::Translucent => d
                        .bg(with_alpha(theme.bg_sidebar, if theme.is_dark { 0.56 } else { 0.70 }))
                        .when(!is_right, |x| x.border_r_1())
                        .when(is_right, |x| x.border_l_1())
                        .border_color(with_alpha(theme.border_strong, 0.5)),
                }
            })
            .px(px(14.))
            .pb(px(14.))
            .pt(px({
                let is_left_sb = matches!(theme.config.shell_layout, ShellLayout::Classic | ShellLayout::ArcFrame);
                if Self::is_mac_merged_titlebar(window) && is_left_sb {
                    if theme.config.shell_layout == ShellLayout::ArcFrame { 32. } else { 42. }
                } else {
                    14.
                }
            }))
            .relative()
            .when(Self::is_native_merged_titlebar(), |d| {
                d.child(
                    div()
                        .absolute()
                        .top_0()
                        .left_0()
                        .right_0()
                        .h(px(36.))
                        .window_control_area(WindowControlArea::Drag)
                        .on_mouse_down(MouseButton::Left, |ev, w, _| {
                            if ev.click_count == 2 {
                                w.titlebar_double_click();
                            }
                        }),
                )
            })
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(18.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(10.))
                            .px(px(4.))
                            .child(
                                self.render_brand_logo(30., cx),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .min_w_0()
                                    .child(
                                        div()
                                            .font_family(theme.font_display)
                                            .text_size(px(16.5))
                                            .font_weight(FontWeight::BOLD)
                                            .text_color(theme.text_primary)
                                            .truncate()
                                            .child(brand),
                                    )
                                    .when(!brand_tagline.is_empty(), |d| {
                                        d.child(
                                            div()
                                                .text_size(px(10.5))
                                                .text_color(theme.text_muted)
                                                .truncate()
                                                .child(brand_tagline.clone()),
                                        )
                                    }),
                            ),
                    )
                    .child({
                        let active_xfers_count = self
                            .transfers
                            .iter()
                            .filter(|t| {
                                matches!(
                                    t.status,
                                    TransferStatus::Uploading
                                        | TransferStatus::Hashing
                                        | TransferStatus::Converting
                                )
                            })
                            .count();
                        if theme.config.nav_nested {
                            let groups = ["library", "connect", "system"];
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(8.))
                                .children(groups.into_iter().enumerate().filter_map(|(gi, gid)| {
                                    let items: Vec<NavTab> = tabs.iter().copied().filter(|t| t.group_id() == gid).collect();
                                    if items.is_empty() {
                                        return None;
                                    }
                                    let collapsed = theme.config.is_nav_group_collapsed(gid);
                                    let gid_owned = gid.to_string();
                                    let has_active_child = items.iter().any(|&t| active_tab == Some(t));
                                    Some(
                                        div()
                                            .flex()
                                            .flex_col()
                                            .gap(px(2.))
                                            .child(
                                                div()
                                                    .id(("nav-grp", gi))
                                                    .flex()
                                                    .items_center()
                                                    .justify_between()
                                                    .px(px(6.))
                                                    .py(px(3.))
                                                    .rounded(theme.radii.sm)
                                                    .cursor_pointer()
                                                    .hover(|st| st.bg(theme.bg_surface_hover))
                                                    .on_click(cx.listener(move |this, _, _, cx| {
                                                        let g = gid_owned.clone();
                                                        this.update_theme(|c| c.toggle_nav_group(&g), cx);
                                                    }))
                                                    .child(
                                                        div()
                                                            .flex()
                                                            .items_center()
                                                            .gap(px(5.))
                                                            .child(icon(
                                                                if collapsed { IconName::ChevronRight } else { IconName::ChevronDown },
                                                                11.,
                                                                if has_active_child { theme.accent } else { theme.text_muted },
                                                            ))
                                                            .child(
                                                                div()
                                                                    .font_family(theme.font_mono)
                                                                    .text_size(px(10.))
                                                                    .font_weight(FontWeight::SEMIBOLD)
                                                                    .text_color(if has_active_child { theme.text_primary } else { theme.text_muted })
                                                                    .child(NavTab::group_label(gid).to_uppercase()),
                                                            ),
                                                    )
                                                    .child(
                                                        div()
                                                            .font_family(theme.font_mono)
                                                            .text_size(px(9.5))
                                                            .text_color(theme.text_muted)
                                                            .child(format!("{}", items.len())),
                                                    ),
                                            )
                                            .when(!collapsed, |grp| {
                                                grp.child(
                                                    div()
                                                        .ml(px(9.))
                                                        .pl(px(9.))
                                                        .border_l_1()
                                                        .border_color(theme.border_subtle)
                                                        .flex()
                                                        .flex_col()
                                                        .gap(px(row_gap))
                                                        .children(items.into_iter().enumerate().map(|(ii, tab)| {
                                                            let active = active_tab == Some(tab);
                                                            let xfers = if tab == NavTab::Transfers { active_xfers_count } else { 0 };
                                                            div()
                                                                .id(("app-nnav", gi * 16 + ii))
                                                                .flex()
                                                                .items_center()
                                                                .justify_between()
                                                                .h(px((row_h - 2.).max(26.)))
                                                                .px(px(9.))
                                                                .rounded(theme.radii.sm)
                                                                .cursor_pointer()
                                                                .bg(if active { theme.accent_surface } else { transparent() })
                                                                .text_size(theme.ty.sm)
                                                                .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                                                .text_color(if active { theme.accent } else { theme.text_secondary })
                                                                .when(!active, |d| {
                                                                    d.hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                                                                })
                                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                                    this.navigate(tab.default_route(), cx);
                                                                }))
                                                                .child(
                                                                    div()
                                                                        .flex()
                                                                        .items_center()
                                                                        .gap(px(8.))
                                                                        .child(icon(tab.icon(), 14., if active { theme.accent } else { theme.text_muted }))
                                                                        .child(tab.label()),
                                                                )
                                                                .when(xfers > 0, |d| {
                                                                    d.child(Badge::new(format!("{xfers}")).tone(Tone::Accent).dot(true))
                                                                })
                                                        })),
                                                )
                                            }),
                                    )
                                }))
                        } else {
                            let show_bar = !on_settings && active_tab.map(|t| tabs.contains(&t)).unwrap_or(false);
                            div()
                                .relative()
                                .flex()
                                .flex_col()
                                .gap(px(row_gap))
                                .border_l_1()
                                .border_color(theme.border_subtle)
                                .pl(px(10.))
                                .when(show_bar, |d| {
                                    d.child(
                                        div()
                                            .absolute()
                                            .left(px(-1.5))
                                            .top(px(bar_y))
                                            .w(px(2.5))
                                            .h(px(24.))
                                            .rounded_full()
                                            .bg(theme.accent),
                                    )
                                })
                                .children(tabs.iter().copied().enumerate().map(|(i, tab)| {
                                    let active = active_tab == Some(tab);
                                    let active_xfers = if tab == NavTab::Transfers { active_xfers_count } else { 0 };
                                    div()
                                        .id(("app-nav", i))
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .h(px(row_h))
                                        .px(px(10.))
                                        .rounded(theme.radii.sm)
                                        .cursor_pointer()
                                        .bg(if active { theme.accent_surface } else { transparent() })
                                        .text_size(theme.ty.sm)
                                        .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                        .text_color(if active { theme.accent } else { theme.text_secondary })
                                        .when(!active, |d| {
                                            d.hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                                        })
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.navigate(tab.default_route(), cx);
                                        }))
                                        .child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .gap(px(9.))
                                                .child(icon(tab.icon(), 15., if active { theme.accent } else { theme.text_muted }))
                                                .child(tab.label()),
                                        )
                                        .when(active_xfers > 0, |d| {
                                            d.child(Badge::new(format!("{active_xfers}")).tone(Tone::Accent).dot(true))
                                        })
                                }))
                        }
                    })
                    .when(theme.config.show_sidebar_servers, |d| d.child({
                                let is_home_active = self.active_server_id.is_none();
                                let home_label = self
                                    .federation_overview
                                    .as_ref()
                                    .map(|o| o.server.display_name.clone())
                                    .unwrap_or_else(|| "Home Drive".to_string());
                                let saved: Vec<_> = self.saved_servers.iter().filter(|p| !p.is_home).cloned().collect();
                                let active_sid = self.active_server_id.clone();
                                div()
                                    .mt(px(12.))
                                    .pt(px(10.))
                                    .border_t_1()
                                    .border_color(theme.border_subtle)
                                    .flex()
                                    .flex_col()
                                    .gap(px(3.))
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .justify_between()
                                            .px(px(6.))
                                            .pb(px(2.))
                                            .child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(10.5))
                                                    .text_color(theme.text_muted)
                                                    .child(format!("Servers ({})", 1 + saved.len())),
                                            )
                                            .child(
                                                div()
                                                    .flex()
                                                    .items_center()
                                                    .gap(px(4.))
                                                    .child(
                                                        div()
                                                            .id("srv-mount-btn")
                                                            .px(px(5.))
                                                            .py(px(1.))
                                                            .rounded(theme.radii.sm)
                                                            .cursor_pointer()
                                                            .font_family(theme.font_mono)
                                                            .text_size(px(10.))
                                                            .text_color(theme.text_secondary)
                                                            .hover(|st| st.bg(theme.bg_surface_hover))
                                                            .on_click(cx.listener(|this, _, _, cx| {
                                                                this.navigate(Route::Settings { tab: SettingsTab::Mounts }, cx);
                                                            }))
                                                            .child(if crate::disk_mount::is_native_desktop() { "Mounts" } else { "DAV" }),
                                                    )
                                                    .child(
                                                        div()
                                                            .id("srv-add-btn")
                                                    .px(px(5.))
                                                    .py(px(1.))
                                                    .rounded(theme.radii.sm)
                                                    .cursor_pointer()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(10.))
                                                    .text_color(theme.accent)
                                                    .hover(|st| st.bg(theme.accent_soft))
                                                    .on_click(cx.listener(|this, _, _, cx| {
                                                        this.navigate(Route::Settings { tab: SettingsTab::Federation }, cx);
                                                    }))
                                                    .child("+ Peer"),
                                                    ),
                                            ),
                                    )
                                    .child(
                                        div()
                                            .id("srv-home-pill")
                                            .flex()
                                            .items_center()
                                            .gap(px(7.))
                                            .px(px(8.))
                                            .py(px(5.))
                                            .rounded(theme.radii.sm)
                                            .cursor_pointer()
                                            .bg(if is_home_active { theme.accent_soft } else { hsla(0., 0., 0., 0.) })
                                            .text_size(px(12.))
                                            .font_weight(if is_home_active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                            .text_color(if is_home_active { theme.text_primary } else { theme.text_secondary })
                                            .hover(|st| st.bg(theme.bg_surface_hover))
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                if this.active_server_id.is_some() {
                                                    this.switch_active_server(None, cx);
                                                }
                                            }))
                                            .child(div().size(px(6.5)).rounded_full().bg(if is_home_active { theme.accent } else { theme.text_muted }))
                                            .child(div().flex_1().min_w_0().truncate().child(home_label)),
                                    )
                                    .children(saved.into_iter().enumerate().map(|(si, prof)| {
                                        let is_act = active_sid.as_deref() == Some(prof.server_id.as_str());
                                        let sid_c = prof.server_id.clone();
                                        div()
                                            .id(("srv-peer-pill", si))
                                            .flex()
                                            .items_center()
                                            .gap(px(7.))
                                            .px(px(8.))
                                            .py(px(5.))
                                            .rounded(theme.radii.sm)
                                            .cursor_pointer()
                                            .bg(if is_act { theme.accent_soft } else { hsla(0., 0., 0., 0.) })
                                            .text_size(px(12.))
                                            .font_weight(if is_act { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                            .text_color(if is_act { theme.text_primary } else { theme.text_secondary })
                                            .hover(|st| st.bg(theme.bg_surface_hover))
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.switch_active_server(Some(sid_c.clone()), cx);
                                            }))
                                            .child(div().size(px(6.5)).rounded_full().bg(if is_act { theme.accent } else { theme.info }))
                                            .child(div().flex_1().min_w_0().truncate().child(prof.display_name))
                                    }))
                            }))
                            .when(theme.config.show_sidebar_pins && !self.pinned_items.is_empty(), |d| {
                        // Build a nested hierarchy of pinned folders:
                        // If a pin has an ancestor that is ALSO pinned, indent it beneath that ancestor;
                        // otherwise show a subtle parent path context (e.g. "public") when nested!
                        let active_fid = self.active_folder_id();
                        let pinned_ids: std::collections::HashSet<&str> = self
                            .pinned_items
                            .iter()
                            .map(|p| p.node.id.as_str())
                            .collect();
                        let mut children_of: HashMap<String, Vec<usize>> = HashMap::new();
                        let mut top_roots: Vec<usize> = Vec::new();
                        for (idx, item) in self.pinned_items.iter().enumerate() {
                            // Nearest pinned ancestor in item.path (from deepest to shallowest)
                            let parent_pin = item
                                .path
                                .iter()
                                .rev()
                                .find(|seg| !seg.id.is_empty() && seg.id != item.node.id && pinned_ids.contains(seg.id.as_str()))
                                .map(|seg| seg.id.clone());
                            if let Some(pid) = parent_pin {
                                children_of.entry(pid).or_default().push(idx);
                            } else {
                                top_roots.push(idx);
                            }
                        }
                        let mut ordered_rows: Vec<(usize, usize)> = Vec::with_capacity(self.pinned_items.len());
                        fn push_pin_tree(
                            idx: usize,
                            depth: usize,
                            items: &[PinnedItem],
                            children_of: &HashMap<String, Vec<usize>>,
                            out: &mut Vec<(usize, usize)>,
                        ) {
                            out.push((idx, depth));
                            if let Some(kids) = children_of.get(&items[idx].node.id) {
                                for &k in kids {
                                    push_pin_tree(k, depth + 1, items, children_of, out);
                                }
                            }
                        }
                        for r in top_roots {
                            push_pin_tree(r, 0, &self.pinned_items, &children_of, &mut ordered_rows);
                        }

                        d.child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(2.))
                                .pt(px(8.))
                                .border_t_1()
                                .border_color(theme.border_subtle)
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .px(px(6.))
                                        .pb(px(2.))
                                        .child(
                                            div()
                                                .font_family(theme.font_mono)
                                                .text_size(px(10.5))
                                                .text_color(theme.text_muted)
                                                .child(format!("Pinned ({})", self.pinned_items.len())),
                                        ),
                                )
                                .children(ordered_rows.into_iter().enumerate().map(
                                    |(row_i, (pi, depth))| {
                                        let item = &self.pinned_items[pi];
                                        let n = item.node.clone();
                                        let n_unpin = item.node.clone();
                                        let is_active = active_fid.as_deref() == Some(n.id.as_str());
                                        // Show parent breadcrumb badge for standalone nested pins (depth == 0)
                                        let parent_hint = if depth == 0 {
                                            let parts: Vec<&str> = item
                                                .path
                                                .iter()
                                                .map(|s| s.name.as_str())
                                                .filter(|s| !s.is_empty() && *s != "Drive")
                                                .collect();
                                            if parts.is_empty() {
                                                None
                                            } else {
                                                Some(parts.join("/"))
                                            }
                                        } else {
                                            None
                                        };
                                        let indent_px = (depth.min(4) as f32) * 14.;
                                        div()
                                            .id(("pin-nav", row_i))
                                            .flex()
                                            .items_center()
                                            .justify_between()
                                            .gap(px(6.))
                                            .min_h(px(28.))
                                            .pl(px(8. + indent_px))
                                            .pr(px(6.))
                                            .py(px(3.))
                                            .rounded(theme.radii.sm)
                                            .cursor_pointer()
                                            .when(is_active, |d| d.bg(theme.accent_soft))
                                            .text_color(if is_active {
                                                theme.accent
                                            } else {
                                                theme.text_secondary
                                            })
                                            .hover(|st| {
                                                st.bg(theme.bg_surface_hover)
                                                    .text_color(theme.text_primary)
                                            })
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                if n.is_folder() {
                                                    this.open_folder(
                                                        n.id.clone(),
                                                        TransitionKind::Forward,
                                                        cx,
                                                    );
                                                } else {
                                                    this.open_inspector(n.clone(), cx);
                                                }
                                            }))
                                            .child(
                                                div()
                                                    .flex()
                                                    .items_center()
                                                    .gap(px(7.))
                                                    .min_w_0()
                                                    .flex_1()
                                                    .when(depth > 0, |d| {
                                                        d.child(
                                                            div()
                                                                .w(px(2.))
                                                                .h(px(14.))
                                                                .rounded(px(2.))
                                                                .bg(theme.border_strong),
                                                        )
                                                    })
                                                    .child(icon(
                                                        if depth > 0 {
                                                            IconName::Folder
                                                        } else {
                                                            file_kind_for(&item.node).icon()
                                                        },
                                                        13.,
                                                        theme.accent,
                                                    ))
                                                    .child(
                                                        div()
                                                            .flex()
                                                            .flex_col()
                                                            .min_w_0()
                                                            .child(
                                                                div()
                                                                    .truncate()
                                                                    .text_size(px(12.5))
                                                                    .font_weight(if is_active {
                                                                        FontWeight::SEMIBOLD
                                                                    } else {
                                                                        FontWeight::NORMAL
                                                                    })
                                                                    .child(item.node.name.clone()),
                                                            )
                                                            .when_some(parent_hint, |d, hint| {
                                                                d.child(
                                                                    div()
                                                                        .truncate()
                                                                        .font_family(theme.font_mono)
                                                                        .text_size(px(9.5))
                                                                        .text_color(theme.text_muted)
                                                                        .child(hint),
                                                                )
                                                            }),
                                                    ),
                                            )
                                            .child(
                                                div()
                                                    .id(("pin-unpin", row_i))
                                                    .flex_none()
                                                    .p(px(2.))
                                                    .rounded(px(4.))
                                                    .text_color(theme.text_muted)
                                                    .hover(|st| {
                                                        st.bg(theme.bg_canvas)
                                                            .text_color(theme.text_primary)
                                                    })
                                                    .on_click(cx.listener(move |this, _, _, cx| {
                                                        cx.stop_propagation();
                                                        this.toggle_pin(n_unpin.clone(), cx);
                                                    }))
                                                    .child(icon(IconName::X, 10., theme.text_muted)),
                                            )
                                    },
                                )),
                        )
                    }),
            )
            // Bottom Settings link + clickable Account footer
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(8.))
                    .pt(px(10.))
                    .border_t_1()
                    .border_color(theme.border_subtle)
                    .child(
                        div()
                            .id("app-nav-settings")
                            .flex()
                            .items_center()
                            .gap(px(9.))
                            .h(px(34.))
                            .px(px(10.))
                            .rounded(theme.radii.sm)
                            .cursor_pointer()
                            .bg(if on_settings {
                                theme.accent_surface
                            } else {
                                transparent()
                            })
                            .text_size(theme.ty.sm)
                            .font_weight(if on_settings {
                                FontWeight::SEMIBOLD
                            } else {
                                FontWeight::MEDIUM
                            })
                            .text_color(if on_settings {
                                theme.accent
                            } else {
                                theme.text_secondary
                            })
                            .when(!on_settings, |d| {
                                d.hover(|st| {
                                    st.bg(theme.bg_surface_hover)
                                        .text_color(theme.text_primary)
                                })
                            })
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(
                                    Route::Settings {
                                        tab: SettingsTab::Account,
                                    },
                                    cx,
                                );
                            }))
                            .child(icon(
                                IconName::Sliders,
                                15.,
                                if on_settings {
                                    theme.accent
                                } else {
                                    theme.text_muted
                                },
                            ))
                            .child("Settings"),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_between()
                            .gap(px(6.))
                            .child(
                                div()
                                    .id("sidebar-account-btn")
                                    .tooltip_show_delay(PROLONGED_HOVER_DELAY)
                                    .tooltip(Tooltip::detail("Account settings", "Edit password, profile, and linked devices"))
                                    .flex()
                                    .items_center()
                                    .gap(px(8.))
                                    .flex_1()
                                    .min_w_0()
                                    .px(px(6.))
                                    .py(px(5.))
                                    .rounded(theme.radii.sm)
                                    .cursor_pointer()
                                    .hover(|st| st.bg(theme.bg_surface_hover))
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.navigate(
                                            Route::Settings {
                                                tab: SettingsTab::Account,
                                            },
                                            cx,
                                        );
                                    }))
                                    .child(Avatar::new(user_label.clone()).size(AvatarSize::Xs))
                                    .child(
                                        div()
                                            .flex()
                                            .flex_col()
                                            .min_w_0()
                                            .child(
                                                div()
                                                    .text_size(px(12.5))
                                                    .font_weight(FontWeight::MEDIUM)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(user_label),
                                            )
                                            .child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(10.5))
                                                    .text_color(theme.text_muted)
                                                    .child(format!("{user_role} · edit")),
                                            ),
                                    ),
                            )
                            .child(
                                Button::new("app-signout", "Out")
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .tooltip("Sign out of Pock Drive")
                                    .on_click(cx.listener(|this, _, _, cx| this.sign_out(cx))),
                            ),
                    ),
            )
    }

    fn render_backdrop(&self, theme: &Theme) -> Option<AnyElement> {
        match theme.config.backdrop {
            CanvasBackdrop::Solid => None,
            CanvasBackdrop::Shader => {
                let frame = self.shader_frame.clone()?;
                Some(
                    div()
                        .absolute()
                        .inset_0()
                        .overflow_hidden()
                        .child(
                            img(frame)
                                .size_full()
                                .object_fit(ObjectFit::Cover)
                                .opacity(theme.config.shader_intensity.opacity()),
                        )
                        .into_any_element(),
                )
            }
            CanvasBackdrop::AmbientGlow => {
                let top_glow = linear_gradient(
                    135.,
                    linear_color_stop(
                        with_alpha(theme.accent, if theme.is_dark { 0.18 } else { 0.12 }),
                        0.0,
                    ),
                    linear_color_stop(with_alpha(theme.bg_canvas, 0.0), 0.52),
                )
                .color_space(ColorSpace::Oklab);
                let bot_glow = linear_gradient(
                    315.,
                    linear_color_stop(
                        with_alpha(theme.info, if theme.is_dark { 0.12 } else { 0.08 }),
                        0.0,
                    ),
                    linear_color_stop(with_alpha(theme.bg_canvas, 0.0), 0.48),
                )
                .color_space(ColorSpace::Oklab);
                Some(
                    div()
                        .absolute()
                        .inset_0()
                        .bg(top_glow)
                        .child(div().absolute().inset_0().bg(bot_glow))
                        .into_any_element(),
                )
            }
            CanvasBackdrop::EditorialPaper => {
                let wash = linear_gradient(
                    180.,
                    linear_color_stop(
                        with_alpha(if theme.is_dark { hex(0xFFEBD2) } else { hex(0xFFFFFF) }, if theme.is_dark { 0.04 } else { 0.55 }),
                        0.0,
                    ),
                    linear_color_stop(
                        with_alpha(if theme.is_dark { hex(0x000000) } else { hex(0xC2B29A) }, if theme.is_dark { 0.12 } else { 0.14 }),
                        1.0,
                    ),
                )
                .color_space(ColorSpace::Oklab);
                Some(div().absolute().inset_0().bg(wash).into_any_element())
            }
            CanvasBackdrop::ArchitecturalGrid => {
                let line_col = with_alpha(
                    theme.text_primary,
                    if theme.is_dark { 0.045 } else { 0.055 },
                );
                let major_col = with_alpha(
                    theme.accent,
                    if theme.is_dark { 0.11 } else { 0.09 },
                );
                Some(
                    div()
                        .absolute()
                        .inset_0()
                        .child(
                            canvas(
                                |bounds, _, _| bounds,
                                move |bounds, _, window, _| {
                                    let bx = f32::from(bounds.origin.x);
                                    let by = f32::from(bounds.origin.y);
                                    let bw = f32::from(bounds.size.width).max(1.);
                                    let bh = f32::from(bounds.size.height).max(1.);
                                    let step = 32.0_f32;
                                    let cols = (bw / step) as i32 + 1;
                                    let rows = (bh / step) as i32 + 1;
                                    for c in 1..cols {
                                        let col = if c % 4 == 0 { major_col } else { line_col };
                                        window.paint_quad(
                                            PaintQuad::new(Bounds::new(
                                                point(px(bx + c as f32 * step), px(by)),
                                                size(px(1.), px(bh)),
                                            ))
                                            .background(col),
                                        );
                                    }
                                    for r in 1..rows {
                                        let col = if r % 4 == 0 { major_col } else { line_col };
                                        window.paint_quad(
                                            PaintQuad::new(Bounds::new(
                                                point(px(bx), px(by + r as f32 * step)),
                                                size(px(bw), px(1.)),
                                            ))
                                            .background(col),
                                        );
                                    }
                                },
                            )
                            .size_full(),
                        )
                        .into_any_element(),
                )
            }
            CanvasBackdrop::DotMatrix => {
                let dot_col = with_alpha(
                    theme.text_primary,
                    if theme.is_dark { 0.12 } else { 0.16 },
                );
                Some(
                    div()
                        .absolute()
                        .inset_0()
                        .child(
                            canvas(
                                |bounds, _, _| bounds,
                                move |bounds, _, window, _| {
                                    let bx = f32::from(bounds.origin.x);
                                    let by = f32::from(bounds.origin.y);
                                    let bw = f32::from(bounds.size.width).max(1.);
                                    let bh = f32::from(bounds.size.height).max(1.);
                                    let step = 20.0_f32;
                                    let cols = (bw / step) as i32;
                                    let rows = (bh / step) as i32;
                                    for r in 1..rows {
                                        let y = by + r as f32 * step;
                                        for c in 1..cols {
                                            let x = bx + c as f32 * step;
                                            window.paint_quad(
                                                PaintQuad::new(Bounds::new(
                                                    point(px(x), px(y)),
                                                    size(px(1.8), px(1.8)),
                                                ))
                                                .background(dot_col),
                                            );
                                        }
                                    }
                                },
                            )
                            .size_full(),
                        )
                        .into_any_element(),
                )
            }
        }
    }

    fn render_minimal_rail(&mut self, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let active_tab = self.route.nav_tab();
        let on_settings = matches!(self.route, Route::Settings { .. });
        let is_brutal = theme.config.card_style == CardStyle::Neobrutalist;
        let rail_border = if is_brutal {
            if theme.is_dark { hex(0xF2F2F0) } else { hex(0x111111) }
        } else {
            theme.border_subtle
        };

        div()
            .flex()
            .flex_col()
            .items_center()
            .justify_between()
            .w(px(58.))
            .h_full()
            .py(px(12.))
            .bg(theme.bg_sidebar)
            .when(is_brutal, |d| d.border_r_2().border_color(rail_border))
            .when(!is_brutal, |d| d.border_r_1().border_color(rail_border))
            .child(
                div()
                    .flex()
                    .flex_col()
                    .items_center()
                    .gap(px(12.))
                    .child(
                        div()
                            .id("rail-brand-home")
                            .cursor_pointer()
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(Route::Drive { folder_id: None }, cx);
                            }))
                            .child(self.render_brand_logo(30., cx)),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .items_center()
                            .gap(px(4.))
                            .children(NavTab::PRIMARY.iter().copied().enumerate().map(|(i, tab)| {
                                let active = active_tab == Some(tab);
                                div()
                                    .id(("rail-tab", i))
                                    .tooltip_show_delay(PROLONGED_HOVER_DELAY)
                                    .tooltip(Tooltip::text(tab.label()))
                                    .size(px(36.))
                                    .rounded(theme.radii.sm)
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .cursor_pointer()
                                    .bg(if active {
                                        if is_brutal { theme.accent } else { theme.accent_surface }
                                    } else {
                                        transparent()
                                    })
                                    .when(active && is_brutal, |d| {
                                        d.border_2().border_color(rail_border)
                                    })
                                    .when(!active, |d| {
                                        d.hover(|st| st.bg(theme.bg_surface_hover))
                                    })
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.navigate(tab.default_route(), cx);
                                    }))
                                    .child(icon(
                                        tab.icon(),
                                        16.,
                                        if active {
                                            if is_brutal { theme.accent_fg } else { theme.accent }
                                        } else {
                                            theme.text_secondary
                                        },
                                    ))
                            })),
                    )
                    .when(!self.pinned_items.is_empty(), |d| {
                        let active_fid = self.active_folder_id();
                        d.child(div().w(px(24.)).h(px(1.)).bg(theme.border_subtle))
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .items_center()
                                    .gap(px(4.))
                                    .children(self.pinned_items.iter().take(6).enumerate().map(|(pi, item)| {
                                        let n = item.node.clone();
                                        let is_act = active_fid.as_deref() == Some(n.id.as_str());
                                        div()
                                            .id(("rail-pin", pi))
                                            .tooltip_show_delay(PROLONGED_HOVER_DELAY)
                                            .tooltip(Tooltip::text(format!("Pinned: {}", n.name)))
                                            .size(px(32.))
                                            .rounded(theme.radii.sm)
                                            .flex()
                                            .items_center()
                                            .justify_center()
                                            .cursor_pointer()
                                            .bg(if is_act { theme.accent_soft } else { transparent() })
                                            .hover(|st| st.bg(theme.bg_surface_hover))
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.open_folder(n.id.clone(), TransitionKind::Forward, cx);
                                            }))
                                            .child(icon(IconName::Folder, 14., if is_act { theme.accent } else { theme.text_muted }))
                                    })),
                            )
                    }),
            )
            .child(
                div()
                    .flex()
                    .flex_col()
                    .items_center()
                    .gap(px(8.))
                    .child(
                        div()
                            .id("rail-settings")
                            .tooltip_show_delay(PROLONGED_HOVER_DELAY)
                            .tooltip(Tooltip::text("Settings & Appearance"))
                            .size(px(36.))
                            .rounded(theme.radii.sm)
                            .flex()
                            .items_center()
                            .justify_center()
                            .cursor_pointer()
                            .bg(if on_settings { theme.accent_surface } else { transparent() })
                            .hover(|st| st.bg(theme.bg_surface_hover))
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(Route::Settings { tab: SettingsTab::Appearance }, cx);
                            }))
                            .child(icon(IconName::Sliders, 16., if on_settings { theme.accent } else { theme.text_muted })),
                    ),
            )
    }

    fn render_floating_dock(&mut self, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let active_folder = self.active_folder_id();
        let active_tab = self.route.nav_tab();
        let on_settings = matches!(self.route, Route::Settings { .. });
        let brand = self
            .config
            .as_ref()
            .map(|c| c.brand_name().to_string())
            .unwrap_or_else(|| "Pock Drive".into());

        div()
            .absolute()
            .bottom(px(16.))
            .left_0()
            .right_0()
            .flex()
            .justify_center()
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(6.))
                    .px(px(12.))
                    .py(px(8.))
                    .rounded_full()
                    .bg(with_alpha(theme.bg_surface, if theme.is_dark { 0.84 } else { 0.92 }))
                    .border_1()
                    .border_color(theme.border_strong)
                    .shadow(theme.shadow_lg())
                    .child(
                        div()
                            .id("fdock-brand")
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .pr(px(6.))
                            .cursor_pointer()
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(Route::Drive { folder_id: None }, cx);
                            }))
                            .child(self.render_brand_logo(28., cx))
                            .child(
                                div()
                                    .font_family(theme.font_display)
                                    .text_size(px(13.5))
                                    .font_weight(FontWeight::BOLD)
                                    .text_color(theme.text_primary)
                                    .child(brand),
                            ),
                    )
                    .child(div().w(px(1.)).h(px(22.)).bg(theme.border_subtle))
                    .children({
                        let dock_tabs = self.visible_nav_tabs(&theme);
                        let active_xfers = self
                            .transfers
                            .iter()
                            .filter(|t| matches!(t.status, TransferStatus::Uploading | TransferStatus::Hashing | TransferStatus::Converting))
                            .count();
                        let nested = theme.config.nav_nested;
                        let mut prev_grp: Option<&str> = None;
                        let mut els: Vec<AnyElement> = Vec::new();
                        for (i, tab) in dock_tabs.into_iter().enumerate() {
                            if nested {
                                if let Some(pg) = prev_grp {
                                    if pg != tab.group_id() {
                                        els.push(div().w(px(1.)).h(px(18.)).mx(px(2.)).bg(theme.border_subtle).into_any_element());
                                    }
                                }
                                prev_grp = Some(tab.group_id());
                            }
                            let active = active_tab == Some(tab);
                            let xfer_badge = if tab == NavTab::Transfers { active_xfers } else { 0 };
                            els.push(
                                div()
                                    .id(("fdock-nav", i))
                                    .flex()
                                    .items_center()
                                    .gap(px(5.))
                                    .h(px(34.))
                                    .px(px(if active { 11. } else { 9. }))
                                    .rounded_full()
                                    .cursor_pointer()
                                    .bg(if active { theme.accent_surface } else { transparent() })
                                    .border_1()
                                    .border_color(if active { theme.accent_border } else { transparent() })
                                    .text_size(px(12.))
                                    .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                    .text_color(if active { theme.accent } else { theme.text_secondary })
                                    .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                                    .tooltip(Tooltip::text(tab.label()))
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.navigate(tab.default_route(), cx);
                                    }))
                                    .child(icon(tab.icon(), 14., if active { theme.accent } else { theme.text_muted }))
                                    .when(active, |d| d.child(tab.label()))
                                    .when(xfer_badge > 0, |d| {
                                        d.child(
                                            div()
                                                .px(px(5.))
                                                .py(px(1.))
                                                .rounded_full()
                                                .bg(theme.accent)
                                                .text_size(px(9.5))
                                                .font_weight(FontWeight::BOLD)
                                                .text_color(theme.accent_fg)
                                                .child(format!("{xfer_badge}")),
                                        )
                                    })
                                    .into_any_element(),
                            );
                        }
                        els
                    })
                    .when(theme.config.show_sidebar_pins && !self.pinned_items.is_empty(), |d| {
                        let active_fid = self.active_folder_id();
                        d.child(div().w(px(1.)).h(px(22.)).bg(theme.border_subtle))
                            .children(self.pinned_items.iter().take(2).enumerate().map(|(pi, item)| {
                                let n = item.node.clone();
                                let is_act = active_fid.as_deref() == Some(n.id.as_str());
                                div()
                                    .id(("fdock-pin", pi))
                                    .flex()
                                    .items_center()
                                    .gap(px(5.))
                                    .h(px(32.))
                                    .px(px(10.))
                                    .rounded_full()
                                    .cursor_pointer()
                                    .bg(if is_act { theme.accent_soft } else { theme.bg_inset })
                                    .border_1()
                                    .border_color(if is_act { theme.accent_border } else { theme.border_subtle })
                                    .text_size(px(11.5))
                                    .text_color(if is_act { theme.accent } else { theme.text_secondary })
                                    .hover(|st| st.text_color(theme.text_primary))
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.open_folder(n.id.clone(), TransitionKind::Forward, cx);
                                    }))
                                    .child(icon(IconName::Pin, 11., theme.accent))
                                    .child(item.node.name.clone())
                            }))
                    })
                    .child(div().w(px(1.)).h(px(22.)).bg(theme.border_subtle))
                    .child(
                        Button::icon_only("fdock-cmdk", IconName::Search)
                            .variant(ButtonVariant::Ghost)
                            .size(ButtonSize::Sm)
                            .on_click(cx.listener(|this, _, w, cx| this.open_palette(w, cx))),
                    )
                    .child(
                        Button::icon_only("fdock-upload", IconName::Upload)
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Sm)
                            .on_click(cx.listener(move |this, _, _, _| {
                                this.upload_target_folder = active_folder.clone();
                                crate::browser_bridge::open_file_picker();
                            })),
                    )
                    .child(
                        Button::icon_only("fdock-appearance", IconName::Sparkles)
                            .variant(if matches!(self.route, Route::Settings { tab: SettingsTab::Appearance }) { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                            .size(ButtonSize::Sm)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(Route::Settings { tab: SettingsTab::Appearance }, cx);
                            })),
                    )
                    .child(
                        Button::icon_only("fdock-settings", IconName::Sliders)
                            .variant(if on_settings && !matches!(self.route, Route::Settings { tab: SettingsTab::Appearance }) { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                            .size(ButtonSize::Sm)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(Route::Settings { tab: SettingsTab::Account }, cx);
                            })),
                    ),
            )
    }

    #[inline]
    fn is_mac_merged_titlebar(window: &Window) -> bool {
        #[cfg(target_os = "macos")]
        {
            !window.is_fullscreen()
        }
        #[cfg(not(target_os = "macos"))]
        {
            let _ = window;
            false
        }
    }

    #[inline]
    fn is_native_merged_titlebar() -> bool {
        #[cfg(not(target_family = "wasm"))]
        {
            true
        }
        #[cfg(target_family = "wasm")]
        {
            false
        }
    }

    /// Native Minimize / Maximize / Close caption buttons for Windows & Linux
    /// (macOS uses native left traffic lights; Web/WASM needs none).
    fn render_win_caption_buttons(&self, theme: &Theme) -> Option<Div> {
        #[cfg(all(not(target_family = "wasm"), not(target_os = "macos")))]
        {
            Some(
                div()
                    .flex()
                    .items_center()
                    .h_full()
                    .ml(px(6.))
                    .pl(px(6.))
                    .border_l_1()
                    .border_color(theme.border_subtle)
                    .child(
                        div()
                            .id("win-ctrl-min")
                            .window_control_area(WindowControlArea::Min)
                            .flex()
                            .items_center()
                            .justify_center()
                            .w(px(36.))
                            .h(px(30.))
                            .rounded(theme.radii.sm)
                            .cursor_pointer()
                            .hover(|st| st.bg(theme.bg_surface_hover))
                            .on_click(|_, w, _| w.minimize_window())
                            .child(icon(IconName::Minus, 13., theme.text_secondary)),
                    )
                    .child(
                        div()
                            .id("win-ctrl-max")
                            .window_control_area(WindowControlArea::Max)
                            .flex()
                            .items_center()
                            .justify_center()
                            .w(px(36.))
                            .h(px(30.))
                            .rounded(theme.radii.sm)
                            .cursor_pointer()
                            .hover(|st| st.bg(theme.bg_surface_hover))
                            .on_click(|_, w, _| w.zoom_window())
                            .child(
                                div()
                                    .size(px(10.))
                                    .rounded(px(1.5))
                                    .border_1()
                                    .border_color(theme.text_secondary),
                            ),
                    )
                    .child(
                        div()
                            .id("win-ctrl-close")
                            .window_control_area(WindowControlArea::Close)
                            .flex()
                            .items_center()
                            .justify_center()
                            .w(px(36.))
                            .h(px(30.))
                            .rounded(theme.radii.sm)
                            .cursor_pointer()
                            .hover(|st| st.bg(theme.danger).text_color(hex(0xFFFFFF)))
                            .on_click(|_, w, _| w.remove_window())
                            .child(icon(IconName::X, 13., theme.text_secondary)),
                    ),
            )
        }
        #[cfg(any(target_family = "wasm", target_os = "macos"))]
        {
            let _ = theme;
            None
        }
    }

    fn render_top_dock_bar(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let active_folder = self.active_folder_id();
        let active_tab = self.route.nav_tab();
        let on_settings = matches!(self.route, Route::Settings { .. });
        let brand = self
            .config
            .as_ref()
            .map(|c| c.brand_name().to_string())
            .unwrap_or_else(|| "Pock Drive".into());
        let vw = f32::from(window.viewport_size().width);
        let is_compact = vw < 980.;

        let mac_tl = Self::is_mac_merged_titlebar(window);
        let is_native_tb = Self::is_native_merged_titlebar();
        div()
            .flex()
            .items_center()
            .justify_between()
            .gap(px(12.))
            .h(px(if is_native_tb { 48. } else { 54. }))
            .pl(px(if mac_tl { 84. } else { 24. }))
            .pr(px(if is_native_tb { 12. } else { 24. }))
            .border_b_1()
            .border_color(theme.border_subtle)
            .bg(with_alpha(theme.bg_surface, if theme.is_dark { 0.80 } else { 0.88 }))
            .when(is_native_tb, |d| {
                d.window_control_area(WindowControlArea::Drag)
                    .on_mouse_down(MouseButton::Left, |ev, w, _| {
                        if ev.click_count == 2 {
                            w.titlebar_double_click();
                        }
                    })
            })
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(16.))
                    .min_w_0()
                    .child(
                        div()
                            .id("topdock-brand")
                            .flex()
                            .items_center()
                            .gap(px(9.))
                            .cursor_pointer()
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(Route::Drive { folder_id: None }, cx);
                            }))
                            .child(self.render_brand_logo(26., cx))
                            .child(
                                div()
                                    .font_family(theme.font_display)
                                    .text_size(px(18.))
                                    .font_weight(FontWeight::BOLD)
                                    .text_color(theme.text_primary)
                                    .child(brand),
                            ),
                    )
                    .child(div().w(px(1.)).h(px(18.)).bg(theme.border_subtle))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(3.))
                            .children({
                                let dock_tabs = self.visible_nav_tabs(&theme);
                                let active_xfers = self
                                    .transfers
                                    .iter()
                                    .filter(|t| matches!(t.status, TransferStatus::Uploading | TransferStatus::Hashing | TransferStatus::Converting))
                                    .count();
                                let nested = theme.config.nav_nested;
                                let mut prev_grp: Option<&str> = None;
                                let mut els: Vec<AnyElement> = Vec::new();
                                for (i, tab) in dock_tabs.into_iter().enumerate() {
                                    if nested {
                                        if let Some(pg) = prev_grp {
                                            if pg != tab.group_id() {
                                                els.push(div().w(px(1.)).h(px(14.)).mx(px(2.)).bg(theme.border_subtle).into_any_element());
                                            }
                                        }
                                        prev_grp = Some(tab.group_id());
                                    }
                                    let active = active_tab == Some(tab);
                                    let xfer_badge = if tab == NavTab::Transfers { active_xfers } else { 0 };
                                    els.push(
                                        div()
                                            .id(("td-nav", i))
                                            .flex()
                                            .items_center()
                                            .gap(px(5.))
                                            .px(px(9.))
                                            .py(px(5.))
                                            .rounded(theme.radii.pill)
                                            .cursor_pointer()
                                            .bg(if active { theme.accent_surface } else { transparent() })
                                            .text_size(px(12.))
                                            .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                            .text_color(if active { theme.accent } else { theme.text_secondary })
                                            .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                                            .tooltip(Tooltip::text(tab.label()))
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.navigate(tab.default_route(), cx);
                                            }))
                                            .child(icon(tab.icon(), 13., if active { theme.accent } else { theme.text_muted }))
                                            .when(!is_compact || active, |d| d.child(tab.label()))
                                            .when(xfer_badge > 0, |d| {
                                                d.child(Badge::new(format!("{xfer_badge}")).tone(Tone::Accent).dot(true))
                                            })
                                            .into_any_element(),
                                    );
                                }
                                els
                            }),
                    )
                    .when(!self.pinned_items.is_empty() && !is_compact, |d| {
                        let active_fid = self.active_folder_id();
                        d.child(div().w(px(1.)).h(px(16.)).bg(theme.border_subtle))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(5.))
                                    .children(self.pinned_items.iter().take(3).enumerate().map(|(pi, item)| {
                                        let n = item.node.clone();
                                        let is_act = active_fid.as_deref() == Some(n.id.as_str());
                                        div()
                                            .id(("td-pin", pi))
                                            .flex()
                                            .items_center()
                                            .gap(px(5.))
                                            .px(px(9.))
                                            .py(px(4.))
                                            .rounded(theme.radii.pill)
                                            .cursor_pointer()
                                            .bg(if is_act { theme.accent_soft } else { theme.bg_inset })
                                            .border_1()
                                            .border_color(if is_act { theme.accent_border } else { theme.border_subtle })
                                            .text_size(px(11.5))
                                            .text_color(if is_act { theme.accent } else { theme.text_secondary })
                                            .hover(|st| st.text_color(theme.text_primary))
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.open_folder(n.id.clone(), TransitionKind::Forward, cx);
                                            }))
                                            .child(icon(IconName::Pin, 11., theme.accent))
                                            .child(item.node.name.clone())
                                    })),
                            )
                    }),
            )
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(8.))
                    .flex_none()
                    .child(
                        div()
                            .id("topdock-cmdk")
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .h(px(30.))
                            .px(px(10.))
                            .rounded(theme.radii.pill)
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .cursor_pointer()
                            .hover(|st| st.border_color(theme.accent_border))
                            .on_click(cx.listener(|this, _, w, cx| this.open_palette(w, cx)))
                            .child(icon(IconName::Search, 12.5, theme.text_muted))
                            .child(Kbd::chord(["⌘", "K"])),
                    )
                    .child(
                        Button::new("topdock-upload", "Upload")
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Xs)
                            .leading_icon(IconName::Upload)
                            .on_click(cx.listener(move |this, _, _, _| {
                                this.upload_target_folder = active_folder.clone();
                                crate::browser_bridge::open_file_picker();
                            })),
                    )
                    .child(
                        Button::icon_only("topdock-settings", IconName::Sliders)
                            .variant(if on_settings { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                            .size(ButtonSize::Xs)
                            .tooltip("Settings & Theme Studio")
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(Route::Settings { tab: SettingsTab::Appearance }, cx);
                            })),
                    )
                    .when_some(self.render_win_caption_buttons(&theme), |d, ctrls| d.child(ctrls)),
            )
    }

    fn render_top_bar(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let active_folder = self.active_folder_id();
        let vw = f32::from(window.viewport_size().width);
        let is_mobile = vw < 860.;
        let is_phone = vw < 600.;
        let on_search_route = matches!(self.route, Route::Search { .. });

        let has_left_sidebar = !is_mobile
            && matches!(theme.config.shell_layout, ShellLayout::Classic | ShellLayout::ArcFrame);
        let mac_tl_in_topbar = Self::is_mac_merged_titlebar(window) && !has_left_sidebar;
        let is_native_tb = Self::is_native_merged_titlebar();

        div()
            .flex()
            .items_center()
            .justify_between()
            .gap(px(8.))
            .h(px(if is_phone { 54. } else { 44. }))
            .pl(px(if mac_tl_in_topbar { 82. } else if is_phone { 10. } else { 20. }))
            .pr(px(if is_phone { 10. } else if is_native_tb { 12. } else { 20. }))
            .border_b_1()
            .border_color(theme.border_subtle)
            .bg(theme.bg_canvas)
            .when(is_native_tb, |d| {
                d.window_control_area(WindowControlArea::Drag)
                    .on_mouse_down(MouseButton::Left, |ev, w, _| {
                        if ev.click_count == 2 {
                            w.titlebar_double_click();
                        }
                    })
            })
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(8.))
                    .flex_1()
                    .min_w_0()
                    .when(is_mobile, |d| {
                        d.child(
                            Button::icon_only("top-menu-btn", IconName::List)
                                .variant(ButtonVariant::Ghost)
                                .size(if is_phone { ButtonSize::Sm } else { ButtonSize::Xs })
                                .tooltip("Toggle navigation sidebar")
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.mobile_sidebar_open = !this.mobile_sidebar_open;
                                    cx.notify();
                                })),
                        )
                    })
                    .when(is_phone && on_search_route, |d| {
                        // Avoid duplicate search inputs on phone when already on the Search route
                        d.child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .min_w_0()
                                .child(icon(IconName::PockLogo, 17., theme.accent))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(16.5))
                                        .font_weight(FontWeight::BOLD)
                                        .text_color(theme.text_primary)
                                        .child("Search"),
                                ),
                        )
                    })
                    .when(!(is_phone && on_search_route), |d| {
                        d.child(
                            div()
                                .id("app-toolbox-pill")
                                .opacity((1.0 - self.palette_anim.value(cx) * 2.5).clamp(0.0, 1.0))
                                .tooltip_show_delay(PROLONGED_HOVER_DELAY)
                                .tooltip(Tooltip::with_shortcut("Open Command Center", ["⌘", "K"]))
                                .flex()
                                .items_center()
                                .justify_between()
                                .flex_1()
                                .min_w_0()
                                .when(!is_phone, |d| d.max_w(px(340.)))
                                .h(px(if is_phone { 38. } else { 28. }))
                                .px(px(if is_phone { 12. } else { 9. }))
                                .rounded(if is_phone { theme.radii.pill } else { theme.radii.sm })
                                .rounded_smoothing_ios()
                                .bg(theme.bg_surface)
                                .border_1()
                                .border_color(theme.border_subtle)
                                .cursor_pointer()
                                .hover(|st| st.border_color(theme.accent_border))
                                .on_click(cx.listener(move |this, _, w, cx| {
                                    if is_phone {
                                        this.navigate(Route::Search { query: String::new(), tag: None }, cx);
                                    } else {
                                        this.open_palette(w, cx);
                                    }
                                }))
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(8.))
                                        .min_w_0()
                                        .child(icon(IconName::Search, if is_phone { 14.5 } else { 12.5 }, theme.text_muted))
                                        .child(
                                            div()
                                                .truncate()
                                                .text_size(px(if is_phone { 13.5 } else { 12. }))
                                                .text_color(theme.text_muted)
                                                .child(if is_phone {
                                                    "Search Drive…"
                                                } else {
                                                    "Search or run command…"
                                                }),
                                        ),
                                )
                                .when(!is_phone, |d| d.child(Kbd::chord(["⌘", "K"]))),
                        )
                    }),
            )
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(6.))
                    .flex_none()
                    .child(
                        Button::new("top-upload-btn", if is_phone { "" } else { "Upload" })
                            .variant(if is_phone { ButtonVariant::Primary } else { ButtonVariant::Soft })
                            .size(if is_phone { ButtonSize::Sm } else { ButtonSize::Xs })
                            .tooltip("Upload files (or drag & drop anywhere on the page)")
                            .leading_icon(IconName::Upload)
                            .on_click(cx.listener(move |this, _, _, _| {
                                this.upload_target_folder = active_folder.clone();
                                crate::browser_bridge::open_file_picker();
                            })),
                    )
                    .when_some(self.render_win_caption_buttons(&theme), |d, ctrls| d.child(ctrls)),
            )
    }

    fn render_mobile_bottom_nav(&mut self, cx: &mut Context<Self>) -> Stateful<Div> {
        let theme = cx.theme().clone();
        let has_active_transfers = self.transfers.iter().any(|t| matches!(t.status, TransferStatus::Uploading));
        let is_drive = matches!(self.route, Route::Drive { .. });
        let is_search = matches!(self.route, Route::Search { .. });
        let is_transfers = matches!(self.route, Route::Transfers);
        let is_settings = matches!(self.route, Route::Settings { .. });
        let is_more = self.mobile_sidebar_open
            || matches!(self.route, Route::Recent | Route::Shared | Route::Tags | Route::Activity | Route::Trash);

        let nav_item = |id: &'static str, lbl: &'static str, ic: IconName, active: bool, badge_dot: bool| {
            div()
                .id(id)
                .flex_1()
                .min_w_0()
                .h_full()
                .flex()
                .flex_col()
                .items_center()
                .justify_center()
                .gap(px(3.))
                .cursor_pointer()
                .relative()
                .child(
                    div()
                        .relative()
                        .flex()
                        .items_center()
                        .justify_center()
                        .px(px(14.))
                        .py(px(4.))
                        .rounded(theme.radii.pill)
                        .when(active, |d| d.bg(theme.accent_soft))
                        .child(icon(ic, 18., if active { theme.accent } else { theme.text_muted }))
                        .when(badge_dot, |d| {
                            d.child(
                                div()
                                    .absolute()
                                    .top(px(2.))
                                    .right(px(8.))
                                    .size(px(7.))
                                    .rounded_full()
                                    .bg(theme.accent),
                            )
                        }),
                )
                .child(
                    div()
                        .font_family(theme.font_family)
                        .text_size(px(10.5))
                        .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                        .text_color(if active { theme.text_primary } else { theme.text_muted })
                        .child(lbl),
                )
        };

        div()
            .id("mobile-bottom-nav")
            .flex_none()
            .h(px(62.))
            .pb(px(4.))
            .w_full()
            .px(px(6.))
            .flex()
            .items_center()
            .justify_around()
            .bg(theme.bg_sidebar)
            .border_t_1()
            .border_color(theme.border_subtle)
            .child(
                nav_item("mob-nav-drive", "Drive", IconName::Folder, is_drive, false)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.mobile_sidebar_open = false;
                        let rid = this.root_id().unwrap_or_default();
                        this.open_folder(rid, TransitionKind::CrossLayout, cx);
                    })),
            )
            .child(
                nav_item("mob-nav-search", "Search", IconName::Search, is_search, false)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.mobile_sidebar_open = false;
                        this.navigate(Route::Search { query: String::new(), tag: None }, cx);
                    })),
            )
            .child(
                nav_item("mob-nav-transfers", "Uploads", IconName::Upload, is_transfers, has_active_transfers)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.mobile_sidebar_open = false;
                        this.navigate(Route::Transfers, cx);
                    })),
            )
            .child(
                nav_item("mob-nav-settings", "Settings", IconName::Sliders, is_settings, false)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.mobile_sidebar_open = false;
                        this.navigate(Route::Settings { tab: SettingsTab::Account }, cx);
                    })),
            )
            .child(
                nav_item("mob-nav-more", "Menu", IconName::List, is_more, false)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.mobile_sidebar_open = !this.mobile_sidebar_open;
                        cx.notify();
                    })),
            )
    }

    fn render_find_bar(&self, is_narrow: bool, cx: &mut Context<Self>) -> Stateful<Div> {
        let theme = cx.theme().clone();
        let query = self.find_input.read(cx).as_str().trim().to_string();
        let (matched, total) = match &self.route {
            Route::Search { .. } => {
                let total = self.search_hits.len();
                let m = if query.is_empty() {
                    total
                } else {
                    self.search_page_find_matches(&query).len()
                };
                (m, total)
            }
            _ => self
                .browser_plan
                .as_ref()
                .map(|p| (p.matched_count, p.total_count))
                .unwrap_or((0, 0)),
        };
        let find_placeholder = match &self.route {
            Route::Drive { .. } => "Find in folder (name, type, #tag)…",
            _ => "Find in page…",
        };
        let counter_text = if query.is_empty() {
            format!("{total} items")
        } else if matched == 0 {
            "0 matches".into()
        } else {
            let cur = (self.find_match_cursor % matched) + 1;
            format!("{cur} / {matched}")
        };

        div()
            .id("browser-find-floating")
            .absolute()
            .top(px(64.))
            .right(px(if is_narrow { 10. } else { 24. }))
            .when(is_narrow, |d| d.left(px(10.)))
            .when(!is_narrow, |d| d.w(px(420.)))
            .flex()
            .items_center()
            .gap(px(6.))
            .px(px(10.))
            .py(px(7.))
            .rounded(theme.radii.lg)
            .bg(theme.bg_surface_elevated)
            .border_1()
            .border_color(theme.accent)
            .shadow(theme.shadow_lg())
            .on_mouse_down(MouseButton::Left, |_, _, cx| cx.stop_propagation())
            .child(
                div().flex_1().min_w_0().child(
                    Input::new("browser-find-input", self.find_input.downgrade())
                        .placeholder(find_placeholder)
                        .leading_icon(IconName::Search)
                        .size(InputSize::Sm),
                ),
            )
            .child(
                div()
                    .flex_none()
                    .px(px(6.))
                    .py(px(2.))
                    .rounded(theme.radii.sm)
                    .bg(if !query.is_empty() && matched == 0 {
                        with_alpha(theme.danger, 0.16)
                    } else {
                        theme.bg_inset
                    })
                    .font_family(theme.font_mono)
                    .text_size(px(11.))
                    .text_color(if !query.is_empty() && matched == 0 {
                        theme.danger
                    } else {
                        theme.text_secondary
                    })
                    .child(counter_text),
            )
            .child(
                div()
                    .id("find-prev")
                    .flex()
                    .items_center()
                    .justify_center()
                    .size(px(24.))
                    .rounded(theme.radii.sm)
                    .cursor_pointer()
                    .text_size(px(12.))
                    .text_color(theme.text_secondary)
                    .hover(|s| s.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.step_find_match(true, cx);
                    }))
                    .child("↑"),
            )
            .child(
                div()
                    .id("find-next")
                    .flex()
                    .items_center()
                    .justify_center()
                    .size(px(24.))
                    .rounded(theme.radii.sm)
                    .cursor_pointer()
                    .text_size(px(12.))
                    .text_color(theme.text_secondary)
                    .hover(|s| s.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.step_find_match(false, cx);
                    }))
                    .child("↓"),
            )
            .child(
                div()
                    .id("find-close")
                    .flex()
                    .items_center()
                    .justify_center()
                    .size(px(24.))
                    .rounded(theme.radii.sm)
                    .cursor_pointer()
                    .hover(|s| s.bg(theme.bg_surface_hover))
                    .on_click(cx.listener(|this, _, w, cx| {
                        this.close_find(w, cx);
                    }))
                    .child(icon(IconName::X, 13., theme.text_secondary)),
            )
    }

    fn render_overlays(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let modal_p = self.modal_anim.sample(window, cx);
        let drawer_p = self.drawer_anim.sample(window, cx);
        let palette_p = self.palette_anim.sample(window, cx);
        let ctx_p = self.context_anim.sample(window, cx);
        let viewer_p = self.viewer_anim.sample(window, cx);
        let dock_p = self.transfer_dock_anim.sample(window, cx);
        let dock_exp_p = self.dock_expand_anim.sample(window, cx);

        let mut layer = div().absolute().inset_0();

        // Full-page drag-and-drop upload overlay (appears only while dragging files over the window)
        if self.dropzone_drag_active && self.me.is_some() {
            let dest_name = self
                .current_folder_node
                .as_ref()
                .map(|n| n.name.clone())
                .filter(|n| !n.is_empty())
                .unwrap_or_else(|| "Drive".into());
            layer = layer.child(
                div()
                    .id("global-drop-overlay")
                    .absolute()
                    .inset_0()
                    .p(px(24.))
                    .flex()
                    .items_center()
                    .justify_center()
                    .bg(with_alpha(hex(0x050706), 0.72))
                    .backdrop_blur(px(10.))
                    .child(
                        div()
                            .w_full()
                            .h_full()
                            .rounded(theme.radii.xl)
                            .rounded_smoothing_ios()
                            .border_2()
                            .border_color(theme.accent)
                            .bg(with_alpha(theme.accent, 0.06))
                            .flex()
                            .flex_col()
                            .items_center()
                            .justify_center()
                            .gap(px(14.))
                            .child(
                                div()
                                    .size(px(56.))
                                    .rounded_full()
                                    .bg(theme.accent_soft)
                                    .border_1()
                                    .border_color(theme.accent_border)
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .child(icon(IconName::Upload, 24., theme.accent)),
                            )
                            .child(
                                div()
                                    .text_size(px(20.))
                                    .font_weight(FontWeight::BOLD)
                                    .text_color(theme.text_primary)
                                    .child(format!("Drop files or folders into {dest_name}")),
                            )
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .text_color(theme.text_secondary)
                                    .child("Release anywhere on the page to start uploading"),
                            ),
                    ),
            );
        }

        // 0. Mobile Off-Canvas Sidebar Drawer (< 860px)
        let vw_ov = f32::from(window.viewport_size().width);
        if self.mobile_sidebar_open && vw_ov < 860. {
            let sb = self.render_sidebar(window, cx);
            layer = layer.child(
                div()
                    .id("mobile-sidebar-backdrop")
                    .absolute()
                    .inset_0()
                    .occlude()
                    .on_mouse_down(MouseButton::Right, |_, _, cx| cx.stop_propagation())
                    .on_scroll_wheel(|_, _, cx| cx.stop_propagation())
                    .bg(with_alpha(hex(0x000000), 0.58))
                    .backdrop_blur(px(8.))
                    .flex()
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.mobile_sidebar_open = false;
                        cx.notify();
                    }))
                    .child(
                        div()
                            .id("mobile-sidebar-sheet")
                            .occlude()
                            .h_full()
                            .w(px((vw_ov - 48.).min(272.).max(220.)))
                            .shadow(theme.shadow_lg())
                            .on_click(|_, _, cx| cx.stop_propagation())
                            .child(sb),
                    ),
            );
        }

        // 1. Inspector Drawer
        if (self.drawer_open || drawer_p > 0.01) && self.inspector_node.is_some() {
            let node = self.inspector_node.clone().unwrap();
            let meta = views::node_to_meta(&node);
            let tint = meta.kind.tint(&theme);
            let n_dl = node.clone();
            let n_sh = node.clone();
            let n_seal = node.clone();
            let n_trash = node.clone();
            let n_ren = node.clone();
            let is_folder = node.is_folder();

            layer = layer.child(
                InspectorDrawer::new(node.name.clone(), drawer_p)
                    .subtitle(format!(
                        "{} · {}",
                        if is_folder {
                            "Folder".into()
                        } else {
                            format_bytes(node.size)
                        },
                        short_time(&node.updated_at)
                    ))
                    .on_close(cx.listener(|this, _, _, cx| this.close_inspector(cx)))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_center()
                            .h(px(120.))
                            .w_full()
                            .rounded(theme.radii.lg)
                            .rounded_smoothing_ios()
                            .bg(linear_gradient(
                                140.,
                                linear_color_stop(with_alpha(tint, 0.20), 0.),
                                linear_color_stop(with_alpha(tint, 0.03), 1.),
                            )
                            .color_space(ColorSpace::Oklab))
                            .border_1()
                            .border_color(with_alpha(tint, 0.28))
                            .child(icon(meta.kind.icon(), 36., tint)),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .gap(px(8.))
                            .when(!is_folder, |d| {
                                let n_view = node.clone();
                                let vf = ViewerFile::from_node(&node, ViewerSurface::Drive, true);
                                let v_label = self
                                    .viewer_registry
                                    .resolve(&vf, None, self.server_disabled_viewers(), &self.disabled_viewers)
                                    .map(|e| format!("Open in {}", e.manifest().name))
                                    .unwrap_or_else(|| "Open viewer".into());
                                d.child(
                                    Button::new("insp-view", v_label)
                                        .variant(ButtonVariant::Primary)
                                        .size(ButtonSize::Xs)
                                        .leading_icon(IconName::Eye)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.close_inspector(cx);
                                            this.open_viewer(n_view.clone(), None, cx);
                                        })),
                                )
                                .child(
                                    Button::new("insp-dl", "Download")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .leading_icon(IconName::Download)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.start_real_download(n_dl.clone(), cx);
                                        })),
                                )
                            })
                            .child(
                                Button::new("insp-share", "Share link")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Share)
                                    .on_click(cx.listener(move |this, _, w, cx| {
                                        this.open_share_modal(n_sh.clone(), w, cx);
                                    })),
                            )
                            .child(
                                Button::new("insp-rename", "Rename")
                                    .variant(ButtonVariant::Secondary)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, w, cx| {
                                        this.open_rename_modal(n_ren.clone(), w, cx);
                                    })),
                            )
                            .when(is_folder, |d| {
                                d.child(
                                    Button::new(
                                        "insp-seal",
                                        if node.sealed { "Unseal" } else { "Seal" },
                                    )
                                    .variant(ButtonVariant::Secondary)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Lock)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.toggle_seal(n_seal.clone(), cx);
                                    })),
                                )
                            })
                            .child(
                                Button::new("insp-trash", "Trash")
                                    .variant(ButtonVariant::Danger)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Trash)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.trash_node(n_trash.clone(), cx);
                                    })),
                            ),
                    )
                    // Tags editor
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(8.))
                            .pt(px(10.))
                            .border_t_1()
                            .border_color(theme.border_subtle)
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.5))
                                    .text_color(theme.text_muted)
                                    .child("Tags"),
                            )
                            .child(div().flex().flex_wrap().gap(px(6.)).children(
                                node.tags.iter().enumerate().map(|(ti, t)| {
                                    let tag_rem = t.clone();
                                    let nid = node.id.clone();
                                    TagChip::parse(("insp-tag", ti), t)
                                        .tone(Tone::Accent)
                                        .on_remove(cx.listener(move |this, _, _, cx| {
                                            let api = this.api.clone();
                                            let tr = tag_rem.clone();
                                            let id = nid.clone();
                                            cx.spawn(async move |weak, cx| {
                                                if api.remove_tag(&id, &tr).await.is_ok() {
                                                    let _ = weak.update(cx, |this, cx| {
                                                        if let Some(n) = &mut this.inspector_node {
                                                            n.tags.retain(|x| x != &tr);
                                                        }
                                                        cx.notify();
                                                    });
                                                }
                                            })
                                            .detach();
                                        }))
                                }),
                            ))
                            .child(
                                div()
                                    .flex()
                                    .gap(px(6.))
                                    .child(
                                        div().flex_1().child(
                                            Input::new("insp-tag-in", self.tag_add_input.downgrade())
                                                .placeholder("Add tag (e.g. approved or phase:v2)")
                                                .size(InputSize::Sm),
                                        ),
                                    )
                                    .child(
                                        Button::new("insp-tag-add", "Add")
                                            .variant(ButtonVariant::Soft)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.add_tag_to_inspected(cx);
                                            })),
                                    ),
                            ),
                    )
                    // Versions list
                    .when(!self.inspector_versions.is_empty(), |d| {
                        d.child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(6.))
                                .pt(px(10.))
                                .border_t_1()
                                .border_color(theme.border_subtle)
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .text_color(theme.text_muted)
                                        .child(format!("Versions ({})", self.inspector_versions.len())),
                                )
                                .children(self.inspector_versions.iter().take(5).map(|v| {
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .child(div().text_color(theme.text_primary).child(format!("v{}", v.number)))
                                        .child(div().text_color(theme.text_muted).child(format!("{} · {}", format_bytes(v.size), short_time(&v.created_at))))
                                })),
                        )
                    }),
            );
        }

        // 2. Active Modal (New Folder / Rename / Share Link)
        if modal_p > 0.01 {
            if let Some(modal_kind) = self.modal.clone() {
                match modal_kind {
                    ActiveModal::NewFolder { parent_id } => {
                        let pid = parent_id.clone();
                        layer = layer.child(
                            Modal::new("New folder", modal_p)
                                .subtitle("Create a subfolder in the selected Drive directory.")
                                .on_close(cx.listener(|this, _, _, cx| this.close_modal(cx)))
                                .child(
                                    Input::new("nf-input", self.modal_text_input.downgrade())
                                        .placeholder("Folder name")
                                        .leading_icon(IconName::FolderPlus)
                                        .size(InputSize::Lg),
                                )
                                .footer(
                                    div()
                                        .flex()
                                        .gap(px(8.))
                                        .child(
                                            Button::new("nf-cancel", "Cancel")
                                                .variant(ButtonVariant::Ghost)
                                                .on_click(cx.listener(|this, _, _, cx| this.close_modal(cx))),
                                        )
                                        .child(
                                            Button::new("nf-submit", "Create folder")
                                                .variant(ButtonVariant::Primary)
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    this.submit_create_folder(pid.clone(), cx);
                                                })),
                                        ),
                                ),
                        );
                    }
                    ActiveModal::PluginAction { action, trigger } => {
                        let act_sub = action.clone();
                        let trig_sub = trigger.clone();
                        let mut form = div().flex().flex_col().gap(px(10.));

                        // Sleek target destination & plugin context pill
                        form = form.child(
                            div()
                                .flex()
                                .items_center()
                                .justify_between()
                                .gap(px(10.))
                                .px(px(12.))
                                .py(px(9.))
                                .rounded(theme.radii.md)
                                .bg(theme.bg_inset)
                                .border_1()
                                .border_color(theme.border_subtle)
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(8.))
                                        .min_w_0()
                                        .child(
                                            div()
                                                .size(px(24.))
                                                .rounded(theme.radii.sm)
                                                .bg(theme.accent_soft)
                                                .flex()
                                                .items_center()
                                                .justify_center()
                                                .child(icon(IconName::Folder, 13., theme.accent)),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_col()
                                                .min_w_0()
                                                .child(
                                                    div()
                                                        .text_size(px(10.5))
                                                        .text_color(theme.text_muted)
                                                        .child("Destination folder"),
                                                )
                                                .child(
                                                    div()
                                                        .truncate()
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(12.5))
                                                        .font_weight(FontWeight::SEMIBOLD)
                                                        .text_color(theme.text_primary)
                                                        .child(action.scope_path.clone()),
                                                ),
                                        ),
                                )
                                .child(
                                    Badge::new(action.plugin_name.clone())
                                        .tone(Tone::Accent)
                                        .dot(true),
                                ),
                        );

                        let mut text_idx = 0usize;
                        for (fi, field) in action.fields.iter().enumerate() {
                            if field.kind == "boolean" {
                                let fname = field.name.clone();
                                let cur = *self.plugin_modal_bools.get(&fname).unwrap_or(&false);
                                let desc = if field.name == "audio_only" {
                                    "Extract audio stream only (M4A/MP3) instead of MP4 video"
                                } else {
                                    "Toggle option for this run"
                                };
                                form = form.child(
                                    div()
                                        .px(px(12.))
                                        .py(px(10.))
                                        .rounded(theme.radii.md)
                                        .bg(theme.bg_surface)
                                        .border_1()
                                        .border_color(if cur {
                                            theme.accent_border
                                        } else {
                                            theme.border_subtle
                                        })
                                        .child(
                                            Switch::new(("plug-bool", fi), if cur { 1.0 } else { 0.0 })
                                                .label(field.label.clone())
                                                .description(desc)
                                                .on_toggle(cx.listener(move |this, _, _, cx| {
                                                    let entry = this
                                                        .plugin_modal_bools
                                                        .entry(fname.clone())
                                                        .or_insert(false);
                                                    *entry = !*entry;
                                                    cx.notify();
                                                })),
                                        ),
                                );
                            } else if let Some(inp) = self.plugin_modal_inputs.get(text_idx) {
                                let ic = if field.kind == "url" {
                                    IconName::Link
                                } else {
                                    IconName::FileText
                                };
                                form = form.child(
                                    div()
                                        .flex()
                                        .flex_col()
                                        .gap(px(5.))
                                        .child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .justify_between()
                                                .child(
                                                    div()
                                                        .text_size(px(12.))
                                                        .font_weight(FontWeight::MEDIUM)
                                                        .text_color(theme.text_primary)
                                                        .child(field.label.clone()),
                                                )
                                                .when(!field.required, |d| {
                                                    d.child(
                                                        div()
                                                            .text_size(px(11.))
                                                            .text_color(theme.text_muted)
                                                            .child("Optional"),
                                                    )
                                                }),
                                        )
                                        .child(
                                            Input::new(("plug-in", fi), inp.downgrade())
                                                .placeholder(field.placeholder.clone())
                                                .leading_icon(ic)
                                                .size(InputSize::Md),
                                        ),
                                );
                                text_idx += 1;
                            }
                        }

                        // Subtle API / MCP discoverability strip
                        form = form.child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(6.))
                                .px(px(10.))
                                .py(px(7.))
                                .rounded(theme.radii.sm)
                                .bg(theme.bg_inset)
                                .font_family(theme.font_mono)
                                .text_size(px(10.5))
                                .text_color(theme.text_muted)
                                .child(icon(IconName::Command, 11., theme.text_muted))
                                .child(
                                    div().truncate().child(format!(
                                        "POST /api/v1/p/{}/{}",
                                        action.binding_id, action.action_id
                                    )),
                                ),
                        );

                        layer = layer.child(
                            Modal::new(action.cmd_k_title.clone(), modal_p)
                                .width(500.)
                                .subtitle("Runs on your Worker Mesh and saves directly into the scoped folder.")
                                .on_close(cx.listener(|this, _, _, cx| this.close_modal(cx)))
                                .child(form)
                                .footer(
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_end()
                                        .gap(px(8.))
                                        .child(
                                            Button::new("plug-cancel", "Cancel")
                                                .variant(ButtonVariant::Ghost)
                                                .on_click(cx.listener(|this, _, _, cx| this.close_modal(cx))),
                                        )
                                        .child(
                                            Button::new("plug-submit", action.submit_label.clone())
                                                .variant(ButtonVariant::Primary)
                                                .leading_icon(crate::views::plugins::plugin_icon(&action.icon))
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    this.submit_plugin_action(act_sub.clone(), trig_sub.clone(), cx);
                                                })),
                                        ),
                                ),
                        );
                    }
                    ActiveModal::Rename { node } => {
                        let n_ren = node.clone();
                        layer = layer.child(
                            Modal::new(format!("Rename \"{}\"", node.name), modal_p)
                                .on_close(cx.listener(|this, _, _, cx| this.close_modal(cx)))
                                .child(
                                    Input::new("rn-input", self.modal_text_input.downgrade())
                                        .placeholder("New name")
                                        .size(InputSize::Lg),
                                )
                                .footer(
                                    div()
                                        .flex()
                                        .gap(px(8.))
                                        .child(
                                            Button::new("rn-cancel", "Cancel")
                                                .variant(ButtonVariant::Ghost)
                                                .on_click(cx.listener(|this, _, _, cx| this.close_modal(cx))),
                                        )
                                        .child(
                                            Button::new("rn-submit", "Save name")
                                                .variant(ButtonVariant::Primary)
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    this.submit_rename(n_ren.clone(), cx);
                                                })),
                                        ),
                                ),
                        );
                    }
                    ActiveModal::Share { node } => {
                        let nid = node.id.clone();
                        layer = layer.child(
                            Modal::new(format!("Share \"{}\"", node.name), modal_p)
                                .subtitle("Create or revoke public share links with optional password protection.")
                                .on_close(cx.listener(|this, _, _, cx| this.close_modal(cx)))
                                .child(
                                    div()
                                        .flex()
                                        .gap(px(8.))
                                        .children(
                                            ["View", "Download", "Upload"]
                                                .into_iter()
                                                .enumerate()
                                                .map(|(mi, lbl)| {
                                                    Button::new(("sh-mode", mi), lbl)
                                                        .variant(if self.share_mode == mi {
                                                            ButtonVariant::Primary
                                                        } else {
                                                            ButtonVariant::Secondary
                                                        })
                                                        .size(ButtonSize::Xs)
                                                        .on_click(cx.listener(move |this, _, _, cx| {
                                                            this.share_mode = mi;
                                                            cx.notify();
                                                        }))
                                                }),
                                        ),
                                )
                                .when(
                                    self.config.as_ref().map(|c| !c.web_domain_available).unwrap_or(false),
                                    |d| {
                                        d.child(
                                            div()
                                                .p(px(10.))
                                                .rounded(theme.radii.sm)
                                                .bg(with_alpha(theme.warning, if theme.is_dark { 0.14 } else { 0.10 }))
                                                .border_1()
                                                .border_color(with_alpha(theme.warning, 0.42))
                                                .flex()
                                                .items_start()
                                                .gap(px(8.))
                                                .child(icon(IconName::AlertTriangle, 15., theme.warning))
                                                .child(
                                                    div()
                                                        .flex_1()
                                                        .text_size(px(12.))
                                                        .text_color(theme.text_primary)
                                                        .child("Built-in web server is disabled and no edge DRIVE_WEB_URL is configured. Public share links will not resolve unless you set an edge web domain or Custom Subdomain below."),
                                                ),
                                        )
                                    },
                                )
                                .child(
                                    Input::new("sh-lbl", self.share_label_input.downgrade())
                                        .label("Share Title")
                                        .placeholder("e.g. Sea Shanties Archive"),
                                )
                                .child({
                                    let base_dom = self
                                        .config
                                        .as_ref()
                                        .and_then(|c| c.share_base_domain.clone())
                                        .unwrap_or_else(|| "harrison-lisa.com".into());
                                    let slug_now = self.share_slug_input.read(cx).as_str().trim().to_lowercase();
                                    let host_now = self.share_custom_host_input.read(cx).as_str().trim().to_lowercase();
                                    let sub_preview = if !host_now.is_empty() {
                                        if host_now.contains('.') { host_now } else { format!("{host_now}.{base_dom}") }
                                    } else if slug_now.len() >= 3 {
                                        format!("{slug_now}.{base_dom}")
                                    } else {
                                        format!("shanties.{base_dom}")
                                    };
                                    div()
                                        .flex()
                                        .flex_col()
                                        .gap(px(8.))
                                        .child(
                                            div()
                                                .flex()
                                                .flex_wrap()
                                                .gap(px(8.))
                                                .child(
                                                    div().flex_1().min_w(px(170.)).child(
                                                        Input::new("sh-slug", self.share_slug_input.downgrade())
                                                            .label("Custom Address (/s/<name>)")
                                                            .placeholder("shanties")
                                                            .leading_icon(IconName::Link),
                                                    ),
                                                )
                                                .child(
                                                    div().flex_1().min_w(px(190.)).child(
                                                        Input::new("sh-host", self.share_custom_host_input.downgrade())
                                                            .label("Custom Subdomain (optional)")
                                                            .placeholder(format!("shanties.{base_dom}"))
                                                            .leading_icon(IconName::Cloud),
                                                    ),
                                                ),
                                        )
                                        .child(
                                            div()
                                                .px(px(10.))
                                                .py(px(7.))
                                                .rounded(theme.radii.sm)
                                                .bg(theme.bg_inset)
                                                .border_1()
                                                .border_color(theme.border_subtle)
                                                .flex()
                                                .flex_col()
                                                .gap(px(2.))
                                                .child(
                                                    div()
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(10.5))
                                                        .text_color(theme.accent)
                                                        .child(format!("Subdomain ready: https://{sub_preview}")),
                                                )
                                                .child(
                                                    div()
                                                        .text_size(px(10.5))
                                                        .text_color(theme.text_muted)
                                                        .child(format!("One wildcard DNS/Tunnel rule (*.{base_dom}) automatically routes every custom slug or host here.")),
                                                ),
                                        )
                                })
                                .child(
                                    div()
                                        .flex()
                                        .flex_col()
                                        .gap(px(6.))
                                        .child(
                                            div()
                                                .font_family(theme.font_mono)
                                                .text_size(px(10.5))
                                                .text_color(theme.text_muted)
                                                .child("SHARE STYLE (OVERRIDABLE BY VISITORS WITH THEIR OWN THEME)"),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_wrap()
                                                .gap(px(6.))
                                                .children(
                                                    [
                                                        "Server Default",
                                                        "Use My Current Theme",
                                                        "Evlog Noir",
                                                        "Arc Aurora",
                                                        "Atelier Paper",
                                                        "CAD Blueprint",
                                                    ]
                                                    .into_iter()
                                                    .enumerate()
                                                    .map(|(ti, tlbl)| {
                                                        Button::new(("sh-th", ti), tlbl)
                                                            .variant(if self.share_theme_mode == ti {
                                                                ButtonVariant::Primary
                                                            } else {
                                                                ButtonVariant::Secondary
                                                            })
                                                            .size(ButtonSize::Xs)
                                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                                this.share_theme_mode = ti;
                                                                cx.notify();
                                                            }))
                                                    }),
                                                ),
                                        ),
                                )
                                .child(
                                    Input::new("sh-pw", self.share_pw_input.downgrade())
                                        .placeholder("Optional link password (min 6 chars)")
                                        .leading_icon(IconName::Lock),
                                )
                                .when(!self.share_links.is_empty(), |d| {
                                    d.child(
                                        div()
                                            .flex()
                                            .flex_col()
                                            .gap(px(6.))
                                            .pt(px(8.))
                                            .border_t_1()
                                            .border_color(theme.border_subtle)
                                            .children(self.share_links.iter().enumerate().map(|(li, l)| {
                                                let url = l
                                                    .url
                                                    .clone()
                                                    .or_else(|| l.token_url.clone())
                                                    .unwrap_or_default();
                                                let u_copy = url.clone();
                                                let lid = l.id.clone();
                                                div()
                                                    .id(("sh-lnk", li))
                                                    .flex()
                                                    .items_center()
                                                    .justify_between()
                                                    .gap(px(8.))
                                                    .px(px(10.))
                                                    .py(px(7.))
                                                    .rounded(theme.radii.sm)
                                                    .bg(theme.bg_inset)
                                                    .child(
                                                        div()
                                                            .flex()
                                                            .flex_col()
                                                            .min_w_0()
                                                            .child(
                                                                div()
                                                                    .font_family(theme.font_mono)
                                                                    .text_size(px(11.5))
                                                                    .text_color(theme.accent)
                                                                    .truncate()
                                                                    .child(url),
                                                            )
                                                            .child(
                                                                div()
                                                                    .font_family(theme.font_mono)
                                                                    .text_size(px(10.5))
                                                                    .text_color(theme.text_muted)
                                                                    .child(format!(
                                                                        "{} · {} uses{}{}",
                                                                        l.mode,
                                                                        l.uses,
                                                                        l.custom_host.as_deref().map(|h| format!(" · {h}")).unwrap_or_default(),
                                                                        if l.theme_json.is_some() { " · custom style" } else { "" }
                                                                    )),
                                                            ),
                                                    )
                                                    .child(
                                                        div()
                                                            .flex()
                                                            .gap(px(6.))
                                                            .flex_none()
                                                            .child(
                                                                Button::new(("sh-cp", li), "Copy")
                                                                    .variant(ButtonVariant::Soft)
                                                                    .size(ButtonSize::Xs)
                                                                    .on_click(cx.listener(move |this, _, _, cx| {
                                                                        copy_to_clipboard(&u_copy);
                                                                        this.push_toast("Copied", "Share link copied.", Tone::Success, cx);
                                                                    })),
                                                            )
                                                            .child(
                                                                Button::new(("sh-rv", li), "Revoke")
                                                                    .variant(ButtonVariant::Danger)
                                                                    .size(ButtonSize::Xs)
                                                                    .on_click(cx.listener(move |this, _, _, cx| {
                                                                        this.revoke_share_link(lid.clone(), cx);
                                                                    })),
                                                            ),
                                                    )
                                            })),
                                    )
                                })
                                .footer(
                                    div()
                                        .flex()
                                        .gap(px(8.))
                                        .child(
                                            Button::new("sh-close", "Close")
                                                .variant(ButtonVariant::Ghost)
                                                .on_click(cx.listener(|this, _, _, cx| this.close_modal(cx))),
                                        )
                                        .child(
                                            Button::new("sh-create", "Create & copy link")
                                                .variant(ButtonVariant::Primary)
                                                .leading_icon(IconName::Link)
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    this.submit_create_share_link(nid.clone(), cx);
                                                })),
                                        ),
                                ),
                        );
                    }
                }
            }
        }

        // 3. Right-click ContextMenuOverlay (supports both Item and Folder Canvas right-click!)
        if let Some((pos, target)) = self.context_menu.clone() {
            let entries = match target {
                ContextMenuTarget::FolderCanvas(folder_id) => {
                    let f_new = folder_id.clone();
                    let f_up = folder_id.clone();
                    let f_ref = folder_id.clone();
                    vec![
                        MenuEntry::section("Folder actions"),
                        MenuEntry::item(
                            "ctx-bg-newfolder",
                            "New folder",
                            Some(IconName::FolderPlus),
                            None,
                            cx.listener(move |this, _, w, cx| {
                                this.close_context_menu(cx);
                                this.open_new_folder_modal(f_new.clone(), w, cx);
                            }),
                        ),
                        MenuEntry::item(
                            "ctx-bg-upload",
                            "Upload files...",
                            Some(IconName::Upload),
                            None,
                            cx.listener(move |this, _, _, cx| {
                                this.close_context_menu(cx);
                                this.upload_target_folder = Some(f_up.clone());
                                crate::browser_bridge::open_file_picker();
                            }),
                        ),
                        MenuEntry::item(
                            "ctx-bg-sample",
                            "Upload sample asset",
                            Some(IconName::Plus),
                            None,
                            cx.listener(move |this, _, _, cx| {
                                this.close_context_menu(cx);
                                this.upload_synthetic_sample(cx);
                            }),
                        ),
                        MenuEntry::separator(),
                        MenuEntry::item(
                            "ctx-bg-refresh",
                            "Refresh folder",
                            Some(IconName::RefreshCw),
                            None,
                            cx.listener(move |this, _, _, cx| {
                                this.close_context_menu(cx);
                                this.fetch_folder(f_ref.clone(), cx);
                            }),
                        ),
                        MenuEntry::checkable(
                            "ctx-bg-list",
                            "View as List",
                            self.folder_mode == 0,
                            cx.listener(|this, _, _, cx| {
                                this.close_context_menu(cx);
                                this.folder_mode = 0;
                                this.folder_mode_anim.set_target(0., cx);
                                cx.notify();
                            }),
                        ),
                        MenuEntry::checkable(
                            "ctx-bg-grid",
                            "View as Grid",
                            self.folder_mode == 1,
                            cx.listener(|this, _, _, cx| {
                                this.close_context_menu(cx);
                                this.folder_mode = 1;
                                this.folder_mode_anim.set_target(1., cx);
                                cx.notify();
                            }),
                        ),
                        MenuEntry::checkable(
                            "ctx-bg-cols",
                            "View as Miller Columns",
                            self.folder_mode == 2,
                            cx.listener(|this, _, _, cx| {
                                this.close_context_menu(cx);
                                this.folder_mode = 2;
                                this.folder_mode_anim.set_target(2., cx);
                                this.ensure_miller_chain_loaded(cx);
                                cx.notify();
                            }),
                        ),
                    ]
                }
                ContextMenuTarget::Node(node) => {
                    let is_folder = node.is_folder();
                    let n_open = node.clone();
                    let n_sub = node.id.clone();
                    let n_dl = node.clone();
                    let n_sh = node.clone();
                    let n_ren = node.clone();
                    let n_pin = node.clone();
                    let n_seal = node.clone();
                    let n_trash = node.clone();

                    let mut list = vec![
                        MenuEntry::section(node.name.clone()),
                        {
                            let open_label = if is_folder {
                                "Open folder".to_string()
                            } else {
                                let vf = ViewerFile::from_node(&node, ViewerSurface::Drive, true);
                                if let Some(ext) = self.viewer_registry.resolve(
                                    &vf,
                                    None,
                                    self.server_disabled_viewers(),
                                    &self.disabled_viewers,
                                ) {
                                    format!("Open in {}", ext.manifest().name)
                                } else {
                                    "Open preview".to_string()
                                }
                            };
                            MenuEntry::item(
                                "ctx-open",
                                open_label,
                                Some(if is_folder { IconName::Folder } else { IconName::Eye }),
                                Some(vec!["Enter"]),
                                cx.listener(move |this, _, _, cx| {
                                    this.close_context_menu(cx);
                                    if is_folder {
                                        this.open_folder(n_open.id.clone(), TransitionKind::Forward, cx);
                                    } else {
                                        this.open_viewer(n_open.clone(), None, cx);
                                    }
                                }),
                            )
                        },
                    ];
                    if is_folder {
                        list.push(MenuEntry::item(
                            "ctx-sub",
                            "New subfolder inside...",
                            Some(IconName::FolderPlus),
                            None,
                            cx.listener(move |this, _, w, cx| {
                                this.close_context_menu(cx);
                                this.open_new_folder_modal(n_sub.clone(), w, cx);
                            }),
                        ));
                    } else {
                        list.push(MenuEntry::item(
                            "ctx-dl",
                            "Download file",
                            Some(IconName::Download),
                            None,
                            cx.listener(move |this, _, _, cx| {
                                this.close_context_menu(cx);
                                this.start_real_download(n_dl.clone(), cx);
                            }),
                        ));
                    }
                    list.push(MenuEntry::item(
                        "ctx-share",
                        "Share public link",
                        Some(IconName::Share),
                        None,
                        cx.listener(move |this, _, w, cx| {
                            this.close_context_menu(cx);
                            this.open_share_modal(n_sh.clone(), w, cx);
                        }),
                    ));
                    list.push(MenuEntry::item(
                        "ctx-rename",
                        "Rename",
                        None,
                        None,
                        cx.listener(move |this, _, w, cx| {
                            this.close_context_menu(cx);
                            this.open_rename_modal(n_ren.clone(), w, cx);
                        }),
                    ));
                    let is_pinned_ctx = self.is_node_pinned(&node.id) || node.pinned;
                    list.push(MenuEntry::checkable(
                        "ctx-pin",
                        if is_pinned_ctx { "Pinned" } else { "Pin to sidebar" },
                        is_pinned_ctx,
                        cx.listener(move |this, _, _, cx| {
                            this.close_context_menu(cx);
                            this.toggle_pin(n_pin.clone(), cx);
                        }),
                    ));
                    if is_folder {
                        list.push(MenuEntry::checkable(
                            "ctx-seal",
                            if node.sealed { "Sealed (read-only)" } else { "Seal folder" },
                            node.sealed,
                            cx.listener(move |this, _, _, cx| {
                                this.close_context_menu(cx);
                                this.toggle_seal(n_seal.clone(), cx);
                            }),
                        ));
                    }
                    list.push(MenuEntry::separator());
                    list.push(MenuEntry::danger(
                        "ctx-trash",
                        "Move to trash",
                        Some(IconName::Trash),
                        Some(vec!["⌘", "Del"]),
                        cx.listener(move |this, _, _, cx| {
                            this.close_context_menu(cx);
                            this.trash_node(n_trash.clone(), cx);
                        }),
                    ));
                    list
                }
            };

            layer = layer.child(
                ContextMenuOverlay::new(pos, entries, ctx_p)
                    .selected(self.context_menu_selected)
                    .on_close(cx.listener(|this, _, _, cx| this.close_context_menu(cx))),
            );
        }

        // 3b. Modular File Viewer Extension Host Lightbox
        if let Some(vnode) = self.viewer_node.clone() {
            let vf = if let Some(tok) = &self.viewer_public_token {
                ViewerFile::from_public_node(&vnode, tok, true)
            } else {
                ViewerFile::from_node(&vnode, ViewerSurface::Drive, true)
            };
            let matching_exts = self.viewer_registry.matching(
                &vf,
                self.server_disabled_viewers(),
                &self.disabled_viewers,
            );
            let active_ext = self.viewer_registry.resolve(
                &vf,
                self.viewer_ext_id.as_deref(),
                self.server_disabled_viewers(),
                &self.disabled_viewers,
            );

            let vp = window.viewport_size();
            let vw = f32::from(vp.width);
            let vh = f32::from(vp.height);
            let is_phone_v = vw < 640.;
            let gallery_pos = self.viewer_gallery_position();
            let has_phone_footer = is_phone_v && (gallery_pos.map(|(_, t)| t > 1).unwrap_or(false) || matching_exts.len() > 1);
            let phone_footer_h = if has_phone_footer { 52. } else { 0. };
            let margin_x = if is_phone_v { 0. } else { 72. };
            let margin_y = if is_phone_v { 0. } else { 64. };
            let box_w = if is_phone_v { vw.max(260.) } else { (vw - margin_x).clamp(260., 1380.) };
            let box_h = if is_phone_v { vh.max(240.) } else { (vh - margin_y).clamp(240., 920.) };
            let box_left = if is_phone_v { 0. } else { ((vw - box_w) * 0.5).max(8.) };
            let box_top = if is_phone_v { 0. } else { ((vh - box_h) * 0.5).max(8.) };
            let header_h = if is_phone_v { 54. } else { 56. };
            let pad = if is_phone_v { 8. } else { 12. };

            // Sync DOM media portal when active extension uses a hardware media surface
            // AND no higher overlay (⌘K palette or modal) is covering the stage.
            let show_intel_panel =
                self.viewer_intel_open && self.viewer_public_token.is_none() && box_w >= 820.;
            let intel_reserve = if show_intel_panel { 352.0 } else { 0.0 };
            if let Some(ext) = active_ext {
                if let Some(tag) = ext.surface_kind().portal_tag() {
                    if !self.palette_open && self.modal.is_none() && !self.drawer_open {
                        let portal_url = if crate::disk_mount::is_native_desktop() && !vf.content_url.starts_with("http") {
                            format!("{}{}", self.api.resolved_base_url().trim_end_matches('/'), vf.content_url)
                        } else {
                            vf.content_url.clone()
                        };
                        let portal_tok = self.api.bearer_token().unwrap_or("");
                        let meta_json = self.build_viewer_meta_json(&vnode, &theme);
                        mount_viewer_portal_with_meta(
                            tag,
                            &portal_url,
                            portal_tok,
                            &vf.mime,
                            &vf.name,
                            &meta_json,
                            box_left + pad,
                            box_top + header_h + pad,
                            (box_w - pad * 2. - intel_reserve).max(120.),
                            (box_h - header_h - phone_footer_h - pad * 2.).max(120.),
                        );
                    } else {
                        unmount_viewer_portal();
                    }
                } else {
                    unmount_viewer_portal();
                }
            } else {
                unmount_viewer_portal();
            }

            let active_id = active_ext.map(|e| e.manifest().id).unwrap_or("pock.info");
            let active_icon = active_ext.map(|e| e.manifest().icon).unwrap_or(IconName::File);
            let switcher_pills: Vec<AnyElement> = if matching_exts.len() > 1 {
                matching_exts
                    .iter()
                    .enumerate()
                    .map(|(idx, ext)| {
                        let m = ext.manifest();
                        let is_cur = m.id == active_id;
                        let target_id = m.id.to_string();
                        Button::new(("v-sw", idx), m.name)
                            .variant(if is_cur { ButtonVariant::Primary } else { ButtonVariant::Soft })
                            .size(ButtonSize::Xs)
                            .leading_icon(m.icon)
                            .tooltip(format!("Switch viewer extension ({})", m.id))
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.switch_viewer_extension(target_id.clone(), cx);
                            }))
                            .into_any_element()
                    })
                    .collect()
            } else {
                Vec::new()
            };

            let stage_content: AnyElement = if let Some(ext) = active_ext {
                ext.render_gpui(
                    &vf,
                    self.viewer_text.as_deref(),
                    self.viewer_loading,
                    self.viewer_error.as_deref(),
                    cx,
                )
            } else {
                div().into_any_element()
            };

            let n_dl = vnode.clone();
            let n_insp = vnode.clone();
            let glass = with_alpha(theme.bg_surface_elevated, if theme.is_dark { 0.94 } else { 0.96 });

            layer = layer.child(
                div()
                    .id("viewer-host-backdrop")
                    .absolute()
                    .inset_0()
                    .occlude()
                    .on_mouse_down(MouseButton::Right, |_, _, cx| cx.stop_propagation())
                    .on_scroll_wheel(|_, _, cx| cx.stop_propagation())
                    .bg(with_alpha(hex(0x000000), 0.68 * viewer_p.max(0.2)))
                    .backdrop_blur(px(14.))
                    .on_click(cx.listener(|this, _, _, cx| this.close_viewer(cx)))
                    .child(
                        div()
                            .id("viewer-host-dialog")
                            .occlude()
                            .absolute()
                            .left(px(box_left))
                            .top(px(box_top))
                            .w(px(box_w))
                            .h(px(box_h))
                            .flex()
                            .flex_col()
                            .when(!is_phone_v, |d| {
                                d.rounded(theme.radii.xl)
                                    .rounded_smoothing_ios()
                                    .border_1()
                                    .border_color(theme.border_strong)
                                    .shadow(theme.shadow_lg())
                            })
                            .bg(glass)
                            .overflow_hidden()
                            .on_click(|_, _, cx| cx.stop_propagation())
                            // Header bar: file info + "View as" extension switcher + actions
                            .child(
                                div()
                                    .h(px(header_h))
                                    .flex_none()
                                    .px(px(if is_phone_v { 10. } else { 16. }))
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .gap(px(if is_phone_v { 8. } else { 12. }))
                                    .border_b_1()
                                    .border_color(theme.border_subtle)
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(8.))
                                            .flex_1()
                                            .min_w_0()
                                            .child(icon(active_icon, 16., theme.accent))
                                            .child(
                                                div()
                                                    .text_size(px(14.))
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(vnode.name.clone()),
                                            )
                                            .when(!is_phone_v, |d| d.child(Badge::new(active_id).variant(BadgeVariant::Outline)))
                                            .when_some(if is_phone_v { None } else { gallery_pos }, |d, (pos, total)| {
                                                if total <= 1 {
                                                    return d;
                                                }
                                                d.child(
                                                    div()
                                                        .flex()
                                                        .items_center()
                                                        .gap(px(4.))
                                                        .ml(px(6.))
                                                        .child(
                                                            div()
                                                                .id("viewer-prev-btn")
                                                                .flex()
                                                                .items_center()
                                                                .justify_center()
                                                                .size(px(24.))
                                                                .rounded(theme.radii.sm)
                                                                .bg(theme.bg_inset)
                                                                .border_1()
                                                                .border_color(theme.border_subtle)
                                                                .cursor_pointer()
                                                                .text_size(px(12.))
                                                                .text_color(theme.text_primary)
                                                                .hover(|s| s.bg(theme.bg_surface_hover))
                                                                .on_click(cx.listener(|this, _, _, cx| {
                                                                    this.step_viewer_media(true, cx);
                                                                }))
                                                                .child("←"),
                                                        )
                                                        .child(
                                                            div()
                                                                .font_family(theme.font_mono)
                                                                .text_size(px(11.))
                                                                .text_color(theme.text_secondary)
                                                                .px(px(4.))
                                                                .child(format!("{} / {}", pos + 1, total)),
                                                        )
                                                        .child(
                                                            div()
                                                                .id("viewer-next-btn")
                                                                .flex()
                                                                .items_center()
                                                                .justify_center()
                                                                .size(px(24.))
                                                                .rounded(theme.radii.sm)
                                                                .bg(theme.bg_inset)
                                                                .border_1()
                                                                .border_color(theme.border_subtle)
                                                                .cursor_pointer()
                                                                .text_size(px(12.))
                                                                .text_color(theme.text_primary)
                                                                .hover(|s| s.bg(theme.bg_surface_hover))
                                                                .on_click(cx.listener(|this, _, _, cx| {
                                                                    this.step_viewer_media(false, cx);
                                                                }))
                                                                .child("→"),
                                                        ),
                                                )
                                            })
                                            .child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(11.5))
                                                    .text_color(theme.text_muted)
                                                    .child(format_bytes(vnode.size)),
                                            ),
                                    )
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(6.))
                                            .flex_none()
                                            .when(!is_phone_v, |d| d.children(switcher_pills))
                                            .when(self.viewer_public_token.is_none() && !is_phone_v, |d| {
                                                let v_pid = vnode.parent_id.clone();
                                                let cur_vid = vnode.id.clone();
                                                let sibling_pills: Vec<AnyElement> = v_pid
                                                    .as_ref()
                                                    .and_then(|pid| self.folder_cache.get(pid))
                                                    .map(|items| {
                                                        let files: Vec<&DriveNode> = items.iter().filter(|n| !n.is_folder()).collect();
                                                        if files.len() >= 2 && files.len() <= 5 {
                                                            files
                                                                .into_iter()
                                                                .enumerate()
                                                                .map(|(si, sib)| {
                                                                    let is_cur = sib.id == cur_vid;
                                                                    let sib_c = sib.clone();
                                                                    Button::new(("vh-sib", si), sib.name.clone())
                                                                        .variant(if is_cur { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                                                                        .size(ButtonSize::Xs)
                                                                        .on_click(cx.listener(move |this, _, _, cx| {
                                                                            if !is_cur {
                                                                                this.open_viewer(sib_c.clone(), None, cx);
                                                                            }
                                                                        }))
                                                                        .into_any_element()
                                                                })
                                                                .collect()
                                                        } else {
                                                            Vec::new()
                                                        }
                                                    })
                                                    .unwrap_or_default();
                                                d.children(sibling_pills)
                                                    .when_some(v_pid, |x, pid| {
                                                        x.child(
                                                            Button::new("vh-open-folder", "Open folder")
                                                                .variant(ButtonVariant::Soft)
                                                                .size(ButtonSize::Xs)
                                                                .leading_icon(IconName::Folder)
                                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                                    this.close_viewer(cx);
                                                                    this.open_folder(pid.clone(), TransitionKind::Forward, cx);
                                                                })),
                                                        )
                                                    })
                                                    .child(
                                                        Button::new("vh-intel", "AI Info")
                                                            .variant(if self.viewer_intel_open { ButtonVariant::Primary } else { ButtonVariant::Soft })
                                                            .size(ButtonSize::Xs)
                                                            .leading_icon(IconName::Sparkles)
                                                            .on_click(cx.listener(|this, _, _, cx| {
                                                                this.viewer_intel_open = !this.viewer_intel_open;
                                                                cx.notify();
                                                            })),
                                                    )
                                                    .child(
                                                    Button::new("vh-insp", "Details")
                                                        .variant(ButtonVariant::Ghost)
                                                        .size(ButtonSize::Xs)
                                                        .leading_icon(IconName::Info)
                                                        .on_click(cx.listener(move |this, _, _, cx| {
                                                            this.close_viewer(cx);
                                                            this.open_inspector(n_insp.clone(), cx);
                                                        })),
                                                )
                                            })
                                            .child({
                                                let pub_dl_url = self.viewer_public_token.as_ref().map(|tok| {
                                                    self.api.public_download_url(tok, Some(&n_dl.id))
                                                });
                                                let dl_name = n_dl.name.clone();
                                                let dl_sz = n_dl.size.max(0) as u64;
                                                Button::new("vh-dl", if is_phone_v { "" } else { "Download" })
                                                    .variant(ButtonVariant::Soft)
                                                    .size(if is_phone_v { ButtonSize::Sm } else { ButtonSize::Xs })
                                                    .leading_icon(IconName::Download)
                                                    .on_click(cx.listener(move |this, _, _, cx| {
                                                        if let Some(u) = &pub_dl_url {
                                                            this.start_url_download(
                                                                u.clone(),
                                                                dl_name.clone(),
                                                                dl_sz,
                                                                FileKind::Document,
                                                                cx,
                                                            );
                                                        } else {
                                                            this.start_real_download(n_dl.clone(), cx);
                                                        }
                                                    }))
                                            })
                                            .child(
                                                Button::new("vh-close", "")
                                                    .variant(ButtonVariant::Ghost)
                                                    .size(if is_phone_v { ButtonSize::Sm } else { ButtonSize::Xs })
                                                    .leading_icon(IconName::X)
                                                    .tooltip("Close preview (Esc)")
                                                    .on_click(cx.listener(|this, _, _, cx| this.close_viewer(cx))),
                                            ),
                                    ),
                            )
                            // Stage area (+ optional Extension Intel side panel)
                            .child({
                                let intel_panel = if show_intel_panel {
                                    let enr_clone = self.viewer_enrichment.clone();
                                    Some(crate::views::viewer_enrichment::render_side_panel(
                                        self,
                                        &vnode.id,
                                        enr_clone.as_ref(),
                                        cx,
                                    ))
                                } else {
                                    None
                                };
                                div()
                                    .id("viewer-stage-swipe")
                                    .flex_1()
                                    .min_h_0()
                                    .w_full()
                                    .p(px(pad))
                                    .flex()
                                    .on_mouse_down(MouseButton::Left, cx.listener(|this, ev: &MouseDownEvent, _, _| {
                                        this.viewer_swipe_start_x = Some(f32::from(ev.position.x));
                                    }))
                                    .on_mouse_up(MouseButton::Left, cx.listener(|this, ev: &MouseUpEvent, _, cx| {
                                        if let Some(sx) = this.viewer_swipe_start_x.take() {
                                            let dx = f32::from(ev.position.x) - sx;
                                            if dx.abs() > 48.0 {
                                                this.step_viewer_media(dx > 0.0, cx);
                                            }
                                        }
                                    }))
                                    .gap(px(12.))
                                    .child(
                                        div()
                                            .flex_1()
                                            .min_w_0()
                                            .h_full()
                                            .rounded(theme.radii.md)
                                            .overflow_hidden()
                                            .border_1()
                                            .border_color(theme.border_subtle)
                                            .bg(theme.bg_inset)
                                            .child(stage_content),
                                    )
                                    .when_some(intel_panel, |d, panel| d.child(panel))
                            })
                            .when(has_phone_footer, |card| {
                                let (g_pos, g_tot) = gallery_pos.unwrap_or((1, 1));
                                card.child(
                                    div()
                                        .h(px(52.))
                                        .flex_none()
                                        .px(px(12.))
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .gap(px(8.))
                                        .border_t_1()
                                        .border_color(theme.border_subtle)
                                        .bg(theme.bg_sidebar)
                                        .child(
                                            Button::new("vh-mob-prev", "Prev")
                                                .variant(ButtonVariant::Soft)
                                                .size(ButtonSize::Sm)
                                                .disabled(g_tot <= 1)
                                                .on_click(cx.listener(|this, _, _, cx| {
                                                    this.step_viewer_media(true, cx);
                                                })),
                                        )
                                        .child(
                                            div()
                                                .font_family(theme.font_mono)
                                                .text_size(px(12.5))
                                                .text_color(theme.text_secondary)
                                                .child(if g_tot > 1 { format!("{g_pos} / {g_tot}") } else { active_id.to_string() }),
                                        )
                                        .child(
                                            Button::new("vh-mob-next", "Next")
                                                .variant(ButtonVariant::Soft)
                                                .size(ButtonSize::Sm)
                                                .disabled(g_tot <= 1)
                                                .on_click(cx.listener(|this, _, _, cx| {
                                                    this.step_viewer_media(false, cx);
                                                })),
                                        ),
                                )
                            }),
                    ),
            );
        } else {
            unmount_viewer_portal();
        }

        // 4. Frosted ⌘K Command Palette
        if self.palette_open || palette_p > 0.01 {
            let matches = self.filtered_palette_entries(cx);
            let sel = self.palette_selected.filter(|&i| i < matches.len());
            let has_q = !self.palette_input.read(cx).as_str().trim().is_empty() || !self.palette_tags.is_empty();
            let items: Vec<CommandItem> = matches.iter().map(|(c, _)| c.clone()).collect();
            let cmds: Vec<PaletteCmd> = matches.into_iter().map(|(_, a)| a).collect();
            let vp_w = f32::from(window.viewport_size().width);
            let is_mob_p = vp_w < 860.;
            let is_ph_p = vp_w < 600.;
            let mac_tl_p = Self::is_mac_merged_titlebar(window);
            let (ox, oy, ow, oh) = match theme.config.shell_layout {
                ShellLayout::TopDock if !is_mob_p => {
                    ((vp_w - 236.).max(24.), 9., 96., 30.)
                }
                ShellLayout::Classic | ShellLayout::ArcFrame if !is_mob_p => {
                    let sb_w = theme.config.sidebar_style.width_px();
                    let arc_pad = if theme.config.shell_layout == ShellLayout::ArcFrame { 18. } else { 0. };
                    let arc_top = if theme.config.shell_layout == ShellLayout::ArcFrame { 18. } else { 8. };
                    (sb_w + arc_pad + 20., arc_top, (vp_w - sb_w - 180.).clamp(200., 340.), 28.)
                }
                _ => {
                    let left_pad = if mac_tl_p { 82. } else if is_ph_p { 10. } else { 20. };
                    let menu_w = if is_mob_p { 36. } else { 0. };
                    let pill_h = if is_ph_p { 36. } else { 28. };
                    let pill_y = if is_ph_p { 8. } else { 8. };
                    let pill_w = if is_ph_p { (vp_w - left_pad - menu_w - 64.).max(160.) } else { 340. };
                    (left_pad + menu_w, pill_y, pill_w, pill_h)
                }
            };
            layer = layer.child(
                CommandPalette::new(self.palette_input.downgrade(), items, sel, palette_p)
                    .origin_rect(ox, oy, ow, oh)
                    .active_tags(self.palette_tags.clone())
                    .searching(self.palette_search_busy)
                    .semantic(self.palette_search_semantic)
                    .has_query(has_q)
                    .search_pulse((self.origin.elapsed().as_secs_f32() * 1.35) % 1.0)
                    .reveal_progress(self.palette_reveal_anim.sample(window, cx))
                    .on_close(cx.listener(|this, _, w, cx| this.close_palette(w, cx)))
                    .on_remove_tag(cx.listener(|this, tag: &str, w, cx| {
                        this.remove_palette_tag(tag, w, cx);
                    }))
                    .on_backspace_empty(cx.listener(|this, _: &(), w, cx| {
                        this.pop_palette_tag(w, cx);
                    }))
                    .on_select(cx.listener(move |this, &idx, w, cx| {
                        if let Some(c) = cmds.get(idx).cloned() {
                            this.execute_palette_cmd(c, w, cx);
                        }
                    })),
            );
        }

        // 5. Persistent Corner Transfer Status Dock (Inline <-> Corner View Transition!)
        let show_dock = dock_p > 0.01 && !self.transfers.is_empty();
        if show_dock {
            let pulse = (self.origin.elapsed().as_secs_f32() * 0.72) % 1.0;
            let total_speed: f32 = self
                .transfers
                .iter()
                .filter(|t| t.status == TransferStatus::Uploading)
                .map(|t| t.speed_mbps)
                .sum();
            let tot_b: u64 = self.transfers.iter().map(|t| t.total_bytes).sum::<u64>().max(1);
            let done_b: u64 = self
                .transfers
                .iter()
                .map(|t| {
                    if t.status == TransferStatus::Completed {
                        t.total_bytes
                    } else {
                        t.loaded_bytes
                    }
                })
                .sum();
            let overall = (done_b as f32 / tot_b as f32).clamp(0., 1.);
            let dock_items: Vec<DockTransferItem> = self
                .transfers
                .iter()
                .map(|t| DockTransferItem {
                    id: t.id,
                    name: t.name.clone(),
                    destination: t.destination.clone(),
                    kind: t.kind,
                    direction: t.direction,
                    status: t.status,
                    progress: t.progress,
                    telemetry: match t.status {
                        TransferStatus::Uploading => {
                            format!("{:.0}% · {:.1} MB/s", t.progress * 100., t.speed_mbps).into()
                        }
                        TransferStatus::Hashing => "Finalizing".into(),
                        TransferStatus::Completed => "Done".into(),
                        TransferStatus::Failed => "Failed".into(),
                        _ => "Paused".into(),
                    },
                })
                .collect();

            layer = layer.child(
                TransferDock::new(dock_items, self.throughput_history.clone(), total_speed, overall)
                    .morph(dock_p)
                    .expanded(self.dock_expanded, dock_exp_p)
                    .pulse_phase(pulse)
                    .on_toggle_expand(cx.listener(|this, _, _, cx| {
                        this.dock_expanded = !this.dock_expanded;
                        this.dock_expand_anim
                            .set_target(if this.dock_expanded { 1. } else { 0. }, cx);
                        cx.notify();
                    }))
                    .on_open_page(cx.listener(|this, _, _, cx| {
                        this.navigate(Route::Transfers, cx);
                    }))
                    .on_dismiss(cx.listener(|this, _, _, cx| {
                        this.dock_dismissed = true;
                        this.dock_expanded = false;
                        this.dock_expand_anim.set_target(0., cx);
                        this.sync_transfer_dock(cx);
                        cx.notify();
                    }))
                    .on_cancel(cx.listener(|this, &tid, _, cx| {
                        this.transfers.retain(|x| x.id != tid);
                        this.sync_transfer_dock(cx);
                        cx.notify();
                    })),
            );
        }

        // 6. Transient Toasts (offset cleanly above TransferDock when active)
        if !self.toasts.is_empty() {
            let mut cards = Vec::with_capacity(self.toasts.len());
            for t in &mut self.toasts {
                let p = t.enter.sample(window, cx);
                let tid = t.id;
                cards.push(
                    ToastCard::new(("app-toast", tid), t.title.clone())
                        .body(t.body.clone())
                        .tone(t.tone)
                        .enter_progress(p)
                        .on_dismiss(cx.listener(move |this, _, _, cx| {
                            this.dismiss_toast(tid, cx);
                        })),
                );
            }
            let mob_offset = if vw_ov < 860. { 58.0 } else { 0.0 };
            let bottom_y = mob_offset + if show_dock {
                92.0 + dock_exp_p * 268.0
            } else {
                18.0
            };
            let toast_right = if vw_ov < 640. { 12. } else { 20. };
            layer = layer.child(
                div()
                    .absolute()
                    .bottom(px(bottom_y))
                    .right(px(toast_right))
                    .flex()
                    .flex_col()
                    .gap(px(8.))
                    .children(cards),
            );
        }

        // 7. Global AirDrop-style Incoming Browser-to-Browser Wi-Fi Drop Banner
        if let Some(offer) = self.nearby_browsers.offers.first().cloned() {
            let oid_acc = offer.offer_id.clone();
            let oid_dec = offer.offer_id.clone();
            let code_acc = offer.code.clone();
            let is_mob = vw_ov < 860.;
            let bw = (vw_ov - 24.).clamp(260., 440.);
            layer = layer.child(
                div()
                    .id("incoming-wifi-drop-banner")
                    .absolute()
                    .bottom(px(if is_mob { 70. } else { 24. }))
                    .left(px(((vw_ov - bw) * 0.5).max(12.)))
                    .w(px(bw))
                    .p(px(14.))
                    .rounded(theme.radii.md)
                    .bg(theme.bg_surface_elevated)
                    .border_1()
                    .border_color(theme.accent)
                    .shadow(theme.shadow_lg())
                    .flex()
                    .flex_col()
                    .gap(px(10.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .child(div().size(px(8.)).rounded_full().bg(theme.accent))
                            .child(
                                div()
                                    .text_size(px(13.5))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_primary)
                                    .truncate()
                                    .child(format!("{} wants to send a file", offer.from_name)),
                            ),
                    )
                    .child(
                        div()
                            .px(px(10.))
                            .py(px(7.))
                            .rounded(theme.radii.sm)
                            .bg(theme.bg_inset)
                            .font_family(theme.font_mono)
                            .text_size(px(12.))
                            .text_color(theme.text_secondary)
                            .truncate()
                            .child(format!("{} ({})", offer.file_name, format_bytes(offer.file_size))),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_end()
                            .gap(px(8.))
                            .child(
                                Button::new("wifi-drop-decline", "Decline")
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Sm)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.dismiss_nearby_browser_offer_action(oid_dec.clone(), cx);
                                    })),
                            )
                            .child(
                                Button::new("wifi-drop-accept", "Accept & Save")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(IconName::Download)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.accept_nearby_browser_offer_action(oid_acc.clone(), code_acc.clone(), cx);
                                    })),
                            ),
                    ),
            );
        }

        layer
    }
}

impl Render for PockApp {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let perf_t0 = if perf_bridge::is_active() {
            self.perf.view_kind = 0;
            self.perf.mounted = 0;
            self.perf.total = 0;
            Some(Instant::now())
        } else {
            None
        };
        let theme = cx.theme().clone();
        let has_active_xfers = self.transfers.iter().any(|t| {
            matches!(
                t.status,
                TransferStatus::Uploading | TransferStatus::Hashing | TransferStatus::Converting
            )
        });
        if motion_scale(cx) > 0.001 && has_active_xfers {
            window.request_animation_frame();
        }

        // Public zero-email invite acceptance bypasses auth gate
        if let Route::AcceptInvite { code } = self.route.clone() {
            self.focus_guard.sync(&self.focus, window, cx);
            let page = views::accept_invite::render(self, &code, window, cx);
            let overlays = self.render_overlays(window, cx);
            return self
                .attach_nav_handlers(
                    div()
                        .id("pock-invite-root")
                        .size_full()
                        .relative()
                        .bg(theme.bg_canvas)
                        .font_family(theme.font_mono)
                        .text_color(theme.text_primary)
                        .child(page)
                        .when(!self.toasts.is_empty(), |d| d.child(overlays)),
                    cx,
                );
        }

        // Public share route bypasses auth gate
        if let Route::PublicShare { token } = self.route.clone() {
            self.focus_guard.sync(&self.focus, window, cx);
            let page = views::public_share::render(self, &token, window, cx);
            let overlays = self.render_overlays(window, cx);
            let has_ov = self.viewer_node.is_some()
                || !self.toasts.is_empty()
                || (self.transfer_dock_anim.value(cx) > 0.01 && !self.transfers.is_empty());
            return self
                .attach_nav_handlers(
                    div()
                        .id("pock-pub-root")
                        .relative()
                        .size_full()
                        .bg(theme.bg_canvas)
                        .text_color(theme.text_primary)
                        .font_family(theme.font_family)
                        .track_focus(&self.focus),
                    cx,
                )
                .child(page)
                .when(Self::is_native_merged_titlebar(), |d| {
                    d.child(
                        div()
                            .absolute()
                            .top_0()
                            .left_0()
                            .right_0()
                            .h(px(34.))
                            .window_control_area(WindowControlArea::Drag)
                            .on_mouse_down(MouseButton::Left, |ev, w, _| {
                                if ev.click_count == 2 {
                                    w.titlebar_double_click();
                                }
                            }),
                    )
                })
                .when(self.find_open, |d| {
                    let is_narrow = f32::from(window.viewport_size().width) < 640.;
                    d.child(self.render_find_bar(is_narrow, cx))
                })
                .when(has_ov, |d| d.child(overlays));
        }

        // Animated Logo A ("Pocket Monolith") Shader Boot Sequence (runs on cold launch & on-demand replay)
        let now_boot = Instant::now();
        let replay_active = self
            .boot_replay_until
            .map(|until| now_boot < until)
            .unwrap_or(false);
        if self.booting || replay_active {
            if !replay_active && !self.booting {
                self.boot_replay_until = None;
            } else {
                window.request_animation_frame();
            }
            let elapsed = now_boot.saturating_duration_since(self.boot_started_at).as_secs_f32();
            let brand = self
                .config
                .as_ref()
                .map(|c| c.brand_name().to_string())
                .unwrap_or_else(|| "Pock Drive".into());
            let status_txt = if self.booting {
                if elapsed < 0.45 {
                    "connecting…"
                } else if elapsed < 0.95 {
                    "loading workspace…"
                } else {
                    "connecting…"
                }
            } else if elapsed < 0.7 {
                "pock drive"
            } else if elapsed < 1.35 {
                "ready"
            } else {
                "workspace ready · click anywhere to continue"
            };
            let fade_in = ((elapsed - 0.18) / 0.45).clamp(0.0, 1.0);
            return div()
                .id("pock-boot-root")
                .flex()
                .flex_col()
                .items_center()
                .justify_center()
                .gap(px(16.))
                .size_full()
                .bg(theme.bg_canvas)
                .text_color(theme.text_primary)
                .font_family(theme.font_family)
                .cursor_pointer()
                .on_click(cx.listener(|this, _, _, cx| {
                    this.boot_replay_until = None;
                    cx.notify();
                }))
                .child(pock_ui::render_boot_monolith(
                    elapsed,
                    76.,
                    theme.accent,
                    theme.is_dark,
                ))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .items_center()
                        .gap(px(6.))
                        .opacity(fade_in)
                        .child(
                            div()
                                .text_size(px(20.))
                                .font_weight(FontWeight::BOLD)
                                .text_color(theme.text_primary)
                                .child(brand),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .text_color(theme.text_muted)
                                .child(status_txt),
                        ),
                );
        }

        if let Some(err) = self.boot_error.clone() {
            return div()
                .id("pock-err-root")
                .flex()
                .items_center()
                .justify_center()
                .size_full()
                .bg(theme.bg_canvas)
                .text_color(theme.text_primary)
                .font_family(theme.font_family)
                .child(
                    EmptyState::new(IconName::AlertTriangle, "Could not reach Pock Drive API", err)
                        .action(
                            Button::new("boot-retry", "Retry connection")
                                .variant(ButtonVariant::Primary)
                                .on_click(cx.listener(|this, _, _, cx| this.boot_session(cx))),
                        ),
                );
        }

        if self.me.is_none() {
            if !self.auth_focused_once {
                self.auth_focused_once = true;
                let id_fh = self.login_id_input.focus_handle(cx);
                self.focus_guard.request_now(id_fh, window, cx);
            }
            self.focus_guard.sync(&self.focus, window, cx);
            let sign_in = views::sign_in::render(self, window, cx);
            return self
                .attach_nav_handlers(
                    div()
                        .id("pock-auth-root")
                        .size_full()
                        .bg(theme.bg_canvas)
                        .text_color(theme.text_primary)
                        .font_family(theme.font_family)
                        .track_focus(&self.focus),
                    cx,
                )
                .child(sign_in);
        }

        // Apply deferred overlay/modal focus targets without clobbering newly mounted inputs,
        // and reclaim focus to root whenever an unmounted view leaves focus in limbo.
        self.focus_guard.sync(&self.focus, window, cx);

        // Main authenticated Drive Shell
        let main_content = match self.route.clone() {
            Route::Drive { .. } => views::browser::render(self, window, cx),
            Route::Photos => views::photos::render(self, window, cx),
            Route::Recent => views::collections::render_collection(
                self,
                "Recent",
                "Files you recently uploaded, opened, or modified.",
                &self.recent_items.clone(),
                window,
                cx,
            ),
            Route::Shared => views::collections::render_collection(
                self,
                "Shared with me",
                "Folders and files shared with you directly or via team access.",
                &self.shared_items.clone(),
                window,
                cx,
            ),
            Route::Trash => views::collections::render_trash(self, cx),
            Route::Search { .. } => views::search::render(self, window, cx),
            Route::Tags => views::tags::render(self, cx),
            Route::Transfers => views::transfers::render(self, window, cx),
            Route::Activity => views::activity::render(self, cx),
            Route::Settings { tab } => views::settings::render(self, tab, window, cx),
            Route::PublicShare { .. } | Route::AcceptInvite { .. } => div(),
        };

        let vw_main = f32::from(window.viewport_size().width);
        let is_mobile_shell = vw_main < 860.;
        let main_pad = if vw_main < 600. {
            12.
        } else if vw_main < 1024. {
            18.
        } else {
            26.
        };
        let is_fluid_route = matches!(
            self.route,
            Route::Drive { .. } | Route::Recent | Route::Shared | Route::Trash | Route::Search { .. }
        );
        let content_wrap = if is_fluid_route {
            div().w_full().pb(px(96.)).child(main_content)
        } else {
            div().w_full().max_w(px(1240.)).mx_auto().pb(px(96.)).child(main_content)
        };
        let animated = self.route_transition.apply(content_wrap, window, cx);
        let shell_layout = theme.config.shell_layout;
        let is_right_sidebar = shell_layout == ShellLayout::RightSidebar && !is_mobile_shell;
        let is_floating_dock = shell_layout == ShellLayout::FloatingDock && !is_mobile_shell;
        let mut sidebar_opt = if is_mobile_shell {
            None
        } else {
            match shell_layout {
                ShellLayout::TopDock | ShellLayout::FloatingDock => None,
                ShellLayout::MinimalRail => Some(self.render_minimal_rail(cx)),
                ShellLayout::Classic | ShellLayout::RightSidebar | ShellLayout::ArcFrame => {
                    Some(self.render_sidebar(window, cx))
                }
            }
        };
        let floating_dock_el = if is_floating_dock {
            Some(self.render_floating_dock(cx))
        } else {
            None
        };
        let top_bar = if shell_layout == ShellLayout::TopDock && !is_mobile_shell {
            self.render_top_dock_bar(window, cx)
        } else {
            self.render_top_bar(window, cx)
        };
        let backdrop_el = self.render_backdrop(&theme);
        let overlays = self.render_overlays(window, cx);

        let has_overlay = (self.mobile_sidebar_open && is_mobile_shell)
            || self.modal.is_some()
            || self.drawer_open
            || self.viewer_node.is_some()
            || self.palette_open
            || self.context_menu.is_some()
            || self.modal_anim.value(cx) > 0.01
            || self.drawer_anim.value(cx) > 0.01
            || self.palette_anim.value(cx) > 0.01
            || (self.transfer_dock_anim.value(cx) > 0.01 && !self.transfers.is_empty())
            || !self.nearby_browsers.offers.is_empty()
            || !self.toasts.is_empty();

        let is_arc_frame = shell_layout == ShellLayout::ArcFrame && !is_mobile_shell;
        let arc_outer_bg = linear_gradient(
            135.,
            linear_color_stop(lerp_color(theme.bg_sidebar, theme.accent, if theme.is_dark { 0.28 } else { 0.18 }), 0.0),
            linear_color_stop(lerp_color(theme.bg_sidebar, theme.info, if theme.is_dark { 0.16 } else { 0.10 }), 1.0),
        )
        .color_space(ColorSpace::Oklab);

        let stage_backdrop = if is_arc_frame { self.render_backdrop(&theme) } else { None };
        let main_stage = div()
            .relative()
            .flex_1()
            .min_w_0()
            .h_full()
            .flex()
            .flex_col()
            .when(is_arc_frame, |d| {
                d.rounded(px(16.))
                    .bg(theme.bg_canvas)
                    .border_1()
                    .border_color(with_alpha(theme.border_strong, 0.55))
                    .shadow(theme.shadow_lg())
                    .overflow_hidden()
            })
            .when_some(stage_backdrop, |d, bg| d.child(bg))
            .child(top_bar)
            .child(
                div()
                    .id("app-main-scroll")
                    .flex_1()
                    .overflow_y_scroll()
                    .track_scroll(&self.scroll)
                    .p(px(main_pad))
                    .on_mouse_down(MouseButton::Right, cx.listener(|this, ev: &MouseDownEvent, _, cx| {
                        if matches!(this.route, Route::Drive { .. }) {
                            if let Some(fid) = this.active_folder_id() {
                                this.open_folder_canvas_menu(ev.position, fid, cx);
                            }
                        }
                    }))
                    .child(animated),
            )
            .when(self.find_open, |col| {
                let is_narrow = f32::from(window.viewport_size().width) < 640.;
                col.child(self.render_find_bar(is_narrow, cx))
            })
            .when(!self.selected_node_ids.is_empty() && matches!(self.route, Route::Drive { .. }), |col| {
                col.child(self.render_bulk_bar(is_mobile_shell, vw_main < 600., cx))
            })
            .when_some(self.render_scrollbar(window, cx), |col, sb| col.child(sb))
            .when(is_mobile_shell, |col| col.child(self.render_mobile_bottom_nav(cx)));

        let root_el = self.attach_nav_handlers(
            div()
                .id("pock-app-root")
                .relative()
                .flex()
                .size_full()
                .when(is_arc_frame, |d| d.bg(arc_outer_bg).p(px(10.)).gap(px(8.)))
                .when(!is_arc_frame, |d| d.bg(theme.bg_canvas))
                .text_color(theme.text_primary)
                .font_family(theme.font_family)
                .track_focus(&self.focus)
                .on_mouse_up(MouseButton::Left, cx.listener(|this, _, _, cx| {
                    if this.scrollbar_dragging {
                        this.scrollbar_dragging = false;
                        cx.notify();
                    }
                })),
            cx,
        )
            .when_some(if !is_arc_frame { backdrop_el } else { None }, |d, bg| d.child(bg))
            .when_some(if !is_right_sidebar { sidebar_opt.take() } else { None }, |d, sb| d.child(sb))
            .child(main_stage)
            .when_some(if is_right_sidebar { sidebar_opt } else { None }, |d, sb| d.child(sb))
            .when_some(floating_dock_el, |d, dock| d.child(dock))
            .when(has_overlay, |d| d.child(overlays));

        if let Some(t0) = perf_t0 {
            let ms = t0.elapsed().as_secs_f64() * 1000.0;
            let vp = window.viewport_size();
            perf_bridge::push_frame(
                ms,
                &self.perf,
                self.thumb_lru.len(),
                320,
                self.thumb_inflight,
                self.thumb_queue.len(),
                f32::from(vp.width),
                f32::from(vp.height),
            );
        }

        root_el
    }
}

fn launch(cx: &mut App) {
    let saved_theme = load_saved_theme().unwrap_or_default();
    init_pock_ui(cx, saved_theme);
    bind_default_nav_keys(cx);

    let bounds = Bounds::centered(None, size(px(1320.), px(860.)), cx);
    let options = WindowOptions {
        window_bounds: Some(WindowBounds::Windowed(bounds)),
        titlebar: Some(TitlebarOptions {
            title: Some("Pock Drive".into()),
            appears_transparent: true,
            traffic_light_position: Some(point(px(14.), px(15.))),
        }),
        ..Default::default()
    };
    cx.open_window(options, |window, cx| cx.new(|cx| PockApp::new(window, cx)))
        .unwrap();
    cx.activate(true);
}

#[cfg(target_family = "wasm")]
#[wasm_bindgen::prelude::wasm_bindgen]
pub fn start_app() {
    install_drop_bridge();
    gpui_platform::application()
        .with_assets(PockAssets)
        .run(launch);
}

#[cfg(not(target_family = "wasm"))]
pub fn run_native() {
    gpui_platform::application()
        .with_assets(PockAssets)
        .with_quit_mode(QuitMode::LastWindowClosed)
        .run(|cx| {
            cx.spawn(async |cx| {
                cx.update(launch);
            })
            .detach();
        });
}

#[cfg(not(target_family = "wasm"))]
async fn smol_sleep_ms(ms: u64) {
    crate::disk_mount::run_bg(move || {
        std::thread::sleep(std::time::Duration::from_millis(ms));
    })
    .await;
}
