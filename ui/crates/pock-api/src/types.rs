use std::collections::HashMap;
use serde::{Deserialize, Serialize};

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Brand {
    pub name: String,
    pub tagline: String,
    pub logo_url: String,
    pub url: Option<String>,
    pub mcp_name: String,
}

fn default_true_cfg() -> bool { true }

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Config {
    pub auth_mode: String,
    pub oidc: bool,
    pub brand: Option<Brand>,
    pub default_theme: Option<serde_json::Value>,
    pub public_base_url: String,
    pub embedder: bool,
    pub archive: bool,
    pub notifications: bool,
    pub scripts: bool,
    pub viewers_disabled: Vec<String>,
    pub public_mounts: Vec<String>,
    pub share_base_domain: Option<String>,
    pub host_share_token: Option<String>,
    #[serde(default = "default_true_cfg")]
    pub web_enabled: bool,
    #[serde(default)]
    pub web_url: String,
    #[serde(default = "default_true_cfg")]
    pub web_domain_available: bool,
    #[serde(default)]
    pub version: String,
    #[serde(default)]
    pub auto_update: bool,
}

impl Config {
    pub fn brand_name(&self) -> &str {
        self.brand
            .as_ref()
            .map(|b| b.name.as_str())
            .filter(|s| !s.is_empty())
            .unwrap_or("Pock Drive")
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Capabilities {
    pub public_links: bool,
    pub upload_links: bool,
    pub api_access: bool,
    pub webhooks: bool,
    pub mount: bool,
    pub manage_transforms: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct User {
    pub id: String,
    pub username: Option<String>,
    pub email: String,
    pub name: String,
    pub is_staff: bool,
    pub base_role: String,
    pub capabilities: Capabilities,
    pub last_seen_at: Option<String>,
    pub disabled_at: Option<String>,
}

impl User {
    pub fn is_admin(&self) -> bool {
        self.base_role == "admin"
    }

    pub fn display_name(&self) -> &str {
        if !self.name.is_empty() {
            &self.name
        } else if let Some(u) = &self.username {
            u.as_str()
        } else {
            &self.email
        }
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Me {
    pub user: User,
    pub root_id: String,
    pub brand: Option<Brand>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PersonRef {
    pub id: String,
    pub name: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct NodeCan {
    pub read: bool,
    pub write: bool,
    pub manage: bool,
    pub share: bool,
    pub delete: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Version {
    pub id: String,
    pub number: i64,
    pub size: i64,
    pub mime: String,
    pub sha256: Option<String>,
    pub created_at: String,
    pub created_by: Option<PersonRef>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DriveNode {
    pub id: String,
    pub parent_id: Option<String>,
    pub kind: String, // "folder" | "file" | "shortcut"
    pub name: String,
    pub size: i64,
    pub mime: String,
    pub restricted: bool,
    pub sealed: bool,
    pub sealed_at: Option<String>,
    pub created_at: String,
    pub updated_at: String,
    pub created_by: Option<PersonRef>,
    pub updated_by: Option<PersonRef>,
    pub current_version: Option<Version>,
    pub role: String,
    pub can: NodeCan,
    #[serde(default, deserialize_with = "deserialize_tag_strings")]
    pub tags: Vec<String>,
    pub pinned: bool,
    pub index_state: Option<String>,
    pub child_count: Option<i64>,
}

impl DriveNode {
    pub fn is_folder(&self) -> bool {
        self.kind == "folder"
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PathSegment {
    pub id: String,
    pub name: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct NodeWithPath {
    pub node: DriveNode,
    pub path: Vec<PathSegment>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Page<T> {
    pub items: Vec<T>,
    pub next_cursor: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Items<T> {
    pub items: Vec<T>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct UploadIn {
    pub parent_id: String,
    pub name: String,
    pub size: i64,
    pub mime: String,
    pub conflict: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct UploadPartUrl {
    pub number: i32,
    pub url: String,
    pub headers: HashMap<String, String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct UploadInit {
    pub upload_id: String,
    pub node_id: Option<String>,
    pub method: String, // "single" | "multipart"
    pub url: Option<String>,
    pub headers: HashMap<String, String>,
    pub part_size: Option<i64>,
    pub part_count: Option<i32>,
    pub parts: Vec<UploadPartUrl>,
    pub name: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct CompletedPart {
    pub number: i32,
    pub etag: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ShareLink {
    pub id: String,
    pub node_id: String,
    pub mode: String, // "view" | "download" | "upload"
    pub url: Option<String>,
    pub token_url: Option<String>,
    pub slug: Option<String>,
    pub has_password: bool,
    pub expires_at: Option<String>,
    pub max_uses: Option<i64>,
    pub uses: i64,
    pub label: Option<String>,
    pub custom_host: Option<String>,
    pub custom_url: Option<String>,
    pub theme_json: Option<String>,
    pub created_at: String,
    pub revoked_at: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct CreateLinkIn {
    pub mode: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub password: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub label: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub slug: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub custom_host: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub theme_json: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PublicNode {
    pub id: String,
    pub kind: String,
    pub name: String,
    #[serde(default)]
    pub display_title: Option<String>,
    #[serde(default)]
    pub snippet: Option<String>,
    #[serde(default)]
    pub r#match: Option<String>,
    #[serde(default)]
    pub rel_path: Option<String>,
    #[serde(default)]
    pub sibling_count: usize,
    pub size: i64,
    pub mime: String,
    pub updated_at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PublicLinkInfo {
    pub mode: String,
    pub requires_password: bool,
    pub node: Option<PublicNode>,
    pub name: Option<String>,
    pub slug: Option<String>,
    pub label: Option<String>,
    pub custom_host: Option<String>,
    pub theme: Option<serde_json::Value>,
    pub expires_at: Option<String>,
    pub message: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SearchSnippet {
    pub text: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SearchHit {
    pub node: DriveNode,
    pub score: f32,
    pub r#match: String,
    #[serde(default)]
    pub display_title: Option<String>,
    #[serde(default)]
    pub sibling_count: usize,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub snippets: Vec<SearchSnippet>,
    pub matched_moment: Option<MatchedMoment>,
    pub location: Option<PathSegment>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SearchResults {
    pub semantic: bool,
    pub items: Vec<SearchHit>,
    pub next_cursor: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SavedSearch {
    pub id: String,
    pub name: String,
    pub query: String,
    pub pinned: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct TagValueCount {
    pub value: String,
    pub count: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct TagValues {
    pub key: String,
    pub values: Vec<TagValueCount>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct TagNode {
    pub name: String,
    pub count: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct TagFacets {
    pub properties: Vec<TagValues>,
    pub labels: Vec<TagNode>,
    pub total: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct EventActor {
    pub kind: String,
    pub id: Option<String>,
    pub name: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DriveEvent {
    pub id: String,
    pub seq: i64,
    #[serde(rename = "type")]
    pub event_type: String,
    pub routine: bool,
    pub actor: EventActor,
    pub channel: String,
    pub node_id: Option<String>,
    pub node_name: Option<String>,
    pub created_at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PersonalToken {
    pub id: String,
    pub name: String,
    pub prefix: String,
    pub read_only: bool,
    pub created_at: String,
    pub last_used_at: Option<String>,
    pub expires_at: Option<String>,
    pub token: Option<String>, // Present only on creation
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct TokenIn {
    pub name: String,
    pub read_only: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct AdminStats {
    pub storage_bytes: i64,
    pub files: i64,
    pub folders: i64,
    pub users: i64,
    pub guests: i64,
    pub active_links: i64,
    pub jobs_queued: i64,
    pub embed_backlog: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct AdminHealth {
    pub db: String,
    pub s3: String,
    pub embedder: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DayActivity {
    #[serde(alias = "date")]
    pub day: String,
    pub uploads: i64,
    pub downloads: i64,
    pub shares: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DayStorage {
    #[serde(alias = "date")]
    pub day: String,
    pub bytes: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct FolderSize {
    pub id: String,
    pub name: String,
    pub bytes: i64,
    pub files: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct AdminOverview {
    pub totals: Option<AdminStats>,
    pub health: AdminHealth,
    pub daily: Vec<DayActivity>,
    pub storage: Vec<DayStorage>,
    pub top_folders: Vec<FolderSize>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Device {
    pub id: String,
    pub client: String,
    pub machine: String,
    pub app_version: String,
    pub platform: Option<String>,
    pub read_only: bool,
    pub state: String,
    pub mount_path: String,
    pub last_heartbeat_at: Option<String>,
    pub created_at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PinItem {
    pub node: DriveNode,
}

#[derive(Clone, Debug)]
pub struct ApiError {
    pub status: u16,
    pub code: String,
    pub message: String,
}

impl ApiError {
    pub fn is_unauthorized(&self) -> bool {
        self.status == 401
    }
}

impl std::fmt::Display for ApiError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        if self.message.is_empty() {
            write!(f, "HTTP {} ({})", self.status, self.code)
        } else {
            write!(f, "{}", self.message)
        }
    }
}

impl std::error::Error for ApiError {}

/// Human-friendly byte formatter shared across UI views.
pub fn format_bytes(bytes: i64) -> String {
    let b = bytes.max(0) as f64;
    if b < 1024.0 {
        format!("{bytes} B")
    } else if b < 1024.0 * 1024.0 {
        format!("{:.1} KB", b / 1024.0)
    } else if b < 1024.0 * 1024.0 * 1024.0 {
        format!("{:.1} MB", b / (1024.0 * 1024.0))
    } else {
        format!("{:.2} GB", b / (1024.0 * 1024.0 * 1024.0))
    }
}

/// Compact timestamp label (`2026-11-25T14:22:01Z` -> `Nov 25, 14:22` or short ISO).
pub fn short_time(ts: &str) -> String {
    if ts.len() >= 16 {
        let date = &ts[5..10];
        let time = &ts[11..16];
        format!("{date} {time}")
    } else if ts.is_empty() {
        "—".into()
    } else {
        ts.to_string()
    }
}


#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct WorkerMeshSummary {
    pub online_workers: i64,
    pub total_workers: i64,
    pub total_slots: i64,
    pub active_jobs: i64,
    pub queued_jobs: i64,
    pub running_jobs: i64,
    pub done_jobs: i64,
    pub failed_jobs: i64,
    pub avg_run_ms: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct WorkerNodeInfo {
    pub id: String,
    pub name: String,
    pub kind: String,
    pub capabilities: Vec<String>,
    pub local_mounts: Vec<String>,
    pub slots: i64,
    pub active_jobs: i64,
    pub status: String,
    pub cpu_pct: f64,
    pub mem_mb: i64,
    pub jobs_completed: i64,
    pub jobs_failed: i64,
    pub avg_run_ms: i64,
    pub endpoint_url: String,
    pub platform: String,
    pub started_at: String,
    pub seen_at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct WorkerJobInfo {
    pub id: String,
    pub kind: String,
    pub extension_id: String,
    pub op: String,
    pub node_id: String,
    pub file_name: String,
    pub required_caps: Vec<String>,
    pub status: String,
    pub worker_id: String,
    pub worker_name: String,
    pub progress: i64,
    pub result: Option<serde_json::Value>,
    pub error: String,
    pub logs: Vec<String>,
    pub attempts: i64,
    pub max_attempts: i64,
    pub run_ms: i64,
    pub created_at: String,
    pub started_at: String,
    pub finished_at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct WorkerMeshOverview {
    pub summary: WorkerMeshSummary,
    pub workers: Vec<WorkerNodeInfo>,
    pub jobs: Vec<WorkerJobInfo>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct WarmThumbnailsResult {
    pub queued: i64,
    pub already_cached: i64,
    pub total_media: i64,
}


#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PinnedItem {
    #[serde(flatten)]
    pub node: DriveNode,
    pub path: Vec<PathSegment>,
    pub location: Option<PathSegment>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginField {
    pub name: String,
    pub label: String,
    #[serde(rename = "type")]
    pub kind: String,
    pub placeholder: String,
    pub required: bool,
    pub options: Vec<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginUIAction {
    pub id: String,
    pub label: String,
    pub description: String,
    pub icon: String,
    pub placement: String,
    pub cmd_k_template: String,
    pub submit_label: String,
    pub fields: Vec<PluginField>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginRoute {
    pub method: String,
    pub path: String,
    pub kind: String,
    pub action_id: String,
    pub description: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginMCPTool {
    pub name_template: String,
    pub description_template: String,
    pub action_id: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginEventSub {
    pub event: String,
    pub action_id: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginDef {
    pub id: String,
    pub name: String,
    pub description: String,
    pub icon: String,
    pub version: String,
    pub author: String,
    pub builtin: bool,
    pub runtime: String,
    pub required_caps: Vec<String>,
    pub script: String,
    pub webhook_url: String,
    pub ui_actions: Vec<PluginUIAction>,
    pub routes: Vec<PluginRoute>,
    pub mcp_tools: Vec<PluginMCPTool>,
    pub event_subscriptions: Vec<PluginEventSub>,
    pub enabled: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginBinding {
    pub id: String,
    pub plugin_id: String,
    pub plugin_name: String,
    pub plugin_icon: String,
    pub scope_path: String,
    pub folder_name: String,
    pub target_node_id: String,
    pub scope_valid: bool,
    pub recursive: bool,
    pub label: String,
    pub enabled: bool,
    pub rest_base: String,
    pub web_base: String,
    pub mcp_tool_names: Vec<String>,
    pub created_at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ScopedPluginAction {
    pub binding_id: String,
    pub plugin_id: String,
    pub plugin_name: String,
    pub action_id: String,
    pub label: String,
    pub cmd_k_title: String,
    pub description: String,
    pub icon: String,
    pub placement: String,
    pub submit_label: String,
    pub scope_path: String,
    pub folder_name: String,
    pub target_node_id: String,
    pub fields: Vec<PluginField>,
    pub rest_endpoint: String,
    pub mcp_tool_name: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginRun {
    pub id: String,
    pub binding_id: String,
    pub plugin_id: String,
    pub action_id: String,
    pub trigger: String,
    pub scope_path: String,
    pub target_node_id: String,
    pub worker_job_id: String,
    pub status: String,
    #[serde(default)]
    pub progress: u8,
    #[serde(default)]
    pub stage: String,
    #[serde(default)]
    pub display_name: String,
    pub error: String,
    pub created_node_id: String,
    pub created_filename: String,
    pub run_ms: i64,
    pub created_at: String,
    pub finished_at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginEventRecord {
    pub event: String,
    pub binding_id: String,
    pub plugin_id: String,
    pub scope_path: String,
    pub node_id: String,
    pub status: String,
    pub at: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PluginsOverview {
    pub plugins: Vec<PluginDef>,
    pub bindings: Vec<PluginBinding>,
    pub quick_actions: Vec<ScopedPluginAction>,
    pub runs: Vec<PluginRun>,
    pub recent_events: Vec<PluginEventRecord>,
}

fn deserialize_tag_strings<'de, D>(deserializer: D) -> Result<Vec<String>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    #[derive(Deserialize)]
    #[serde(untagged)]
    enum TagEntry {
        Str(String),
        Obj {
            #[serde(default)]
            tag: String,
            #[serde(default)]
            name: String,
        },
    }
    let opt: Option<Vec<TagEntry>> = Option::deserialize(deserializer)?;
    Ok(opt
        .unwrap_or_default()
        .into_iter()
        .filter_map(|e| match e {
            TagEntry::Str(s) if !s.is_empty() => Some(s),
            TagEntry::Obj { tag, name } => {
                if !tag.is_empty() {
                    Some(tag)
                } else if !name.is_empty() {
                    Some(name)
                } else {
                    None
                }
            }
            _ => None,
        })
        .collect())
}

fn deserialize_null_vec<'de, D, T>(deserializer: D) -> Result<Vec<T>, D::Error>
where
    D: serde::Deserializer<'de>,
    T: Deserialize<'de>,
{
    Ok(Option::<Vec<T>>::deserialize(deserializer)?.unwrap_or_default())
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ClusterTopic {
    pub id: i32,
    pub label: String,
    pub count: usize,
    pub cx: f64,
    pub cy: f64,
    pub top_terms: Vec<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ClusterPoint {
    pub id: String,
    pub parent_id: String,
    pub name: String,
    pub display_title: String,
    pub location: String,
    pub mime: String,
    pub size: i64,
    pub snippet: String,
    pub x: f64,
    pub y: f64,
    pub cluster: i32,
    #[serde(default, deserialize_with = "deserialize_tag_strings")]
    pub tags: Vec<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ClusterMapOut {
    pub algorithm: String,
    pub projection: String,
    pub space: String,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub available_spaces: Vec<String>,
    pub model: String,
    pub scope_label: String,
    pub total_docs: usize,
    pub k: usize,
    pub epochs: f64,
    pub elapsed_ms: i64,
    pub clusters: Vec<ClusterTopic>,
    pub points: Vec<ClusterPoint>,
}


#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MatchedMoment {
    pub start: f64,
    pub end: f64,
    pub text: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ExtensionStageDef {
    pub id: String,
    pub label: String,
    pub provider: String,
    pub backend: String,
    pub description: String,
    pub enabled: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ExtensionVectorSpaceDef {
    pub space: String,
    pub model: String,
    pub dim: usize,
    pub modality: String,
    pub description: String,
    pub count: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ExtensionV2Def {
    pub id: String,
    pub name: String,
    pub description: String,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub formats: Vec<String>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub capabilities: Vec<String>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub stages: Vec<ExtensionStageDef>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub spaces: Vec<ExtensionVectorSpaceDef>,
    pub enriched_count: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MLBackendHealth {
    pub ml_server_url: String,
    pub ml_server_ok: bool,
    pub gemma_ok: bool,
    pub gemma_model: String,
    pub ollama_url: String,
    pub ollama_ok: bool,
    pub vlm_model: String,
    pub ffmpeg_ok: bool,
    pub shazam_ok: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct EnrichmentRun {
    pub id: String,
    pub scope_label: String,
    pub extension_id: String,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub stages: Vec<String>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub spaces: Vec<String>,
    pub force: bool,
    pub status: String,
    pub total: usize,
    pub done: usize,
    pub failed: usize,
    pub message: String,
    pub started_at: i64,
    pub finished_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ExtensionsOverviewOut {
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub extensions: Vec<ExtensionV2Def>,
    pub backends: MLBackendHealth,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub runs: Vec<EnrichmentRun>,
    pub entities_count: i64,
    pub music_tracks_count: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct TranscriptSegment {
    pub start: f64,
    pub end: f64,
    pub text: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MusicTrackInfo {
    pub title: String,
    pub artist: String,
    pub album: String,
    pub genre: String,
    pub cover_url: String,
    pub source: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct NodeEntityRef {
    pub cluster_id: i64,
    pub name: String,
    pub score: f64,
    pub crop_url: String,
    pub face_count: usize,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct NodeVectorInfo {
    pub space: String,
    pub model: String,
    pub dim: usize,
    pub updated_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct NodeEnrichmentOut {
    pub node_id: String,
    pub extension_id: String,
    pub status: String,
    pub duration_secs: f64,
    pub width: i32,
    pub height: i32,
    pub has_audio: bool,
    pub loudness_lufs: Option<f64>,
    pub transcript: String,
    pub transcript_lang: String,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub transcript_segments: Vec<TranscriptSegment>,
    pub ocr_text: String,
    pub description: String,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub vlm_tags: Vec<String>,
    pub emotion: String,
    pub template_name: String,
    pub music: Option<MusicTrackInfo>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub entities: Vec<NodeEntityRef>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub vectors: Vec<NodeVectorInfo>,
    pub updated_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SimilarNodesOut {
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub items: Vec<SearchHit>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct StartEnrichmentRunIn {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub folder_id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub tag: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub extension_id: Option<String>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub stages: Vec<String>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub spaces: Vec<String>,
    pub force: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub limit: Option<usize>,
}


#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ServerDocument {
    pub v: u8,
    pub server_id: String,
    pub sign_pubkey: String,
    pub display_name: String,
    pub endpoint_url: String,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub auth_providers: Vec<String>,
    pub issued_at: i64,
    pub sig: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MailProviderConfig {
    pub provider: String,
    pub from_address: String,
    pub endpoint: String,
    pub configured: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct AuthProvidersOut {
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub providers: Vec<String>,
    pub local: bool,
    pub oidc: bool,
    pub federation: bool,
    pub mail: MailProviderConfig,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct UserInviteOut {
    pub code: String,
    pub role: String,
    pub note: String,
    pub invite_url: String,
    pub expires_at: i64,
    pub used_by: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PeerServer {
    pub server_id: String,
    pub sign_pubkey: String,
    pub display_name: String,
    pub endpoint_url: String,
    pub trust_level: String,
    pub quota_bytes: i64,
    pub used_bytes: i64,
    pub last_seen_at: i64,
    pub created_at: i64,
    pub grants_count: usize,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PeerInviteOut {
    pub code: String,
    pub uri: String,
    pub expires_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PeerFolderGrant {
    pub id: String,
    pub peer_server_id: String,
    pub peer_name: String,
    pub scope_type: String,
    pub principal_sub: String,
    pub mount: String,
    pub rel_path: String,
    pub folder_id: String,
    pub folder_label: String,
    pub role: String,
    pub quota_bytes: i64,
    pub created_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MutualBackupJob {
    pub id: String,
    pub name: String,
    pub source_mount: String,
    pub source_rel: String,
    pub source_folder_id: String,
    pub peer_server_id: String,
    pub peer_name: String,
    pub target_subdir: String,
    pub encrypted: bool,
    pub status: String,
    pub last_run_at: i64,
    pub files_synced: usize,
    pub bytes_synced: i64,
    pub last_message: String,
    pub schedule_interval_mins: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DeviceCertificate {
    pub v: u8,
    pub iss: String,
    pub user_sub: String,
    pub handle: String,
    pub device_id: String,
    pub device_sign_pubkey: String,
    pub device_kem_pubkey: String,
    pub iat: i64,
    pub exp: i64,
    pub sig: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct P2PTransferSession {
    pub id: String,
    pub code: String,
    pub sender_handle: String,
    pub sender_server_id: String,
    pub sender_cert: Option<DeviceCertificate>,
    pub receiver_handle: String,
    pub receiver_cert: Option<DeviceCertificate>,
    pub file_name: String,
    pub file_size: i64,
    pub kem_ciphertext: String,
    pub offer_sdp: String,
    pub answer_sdp: String,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub ice_candidates: Vec<String>,
    pub status: String,
    pub created_at: i64,
    pub expires_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct FederationOverviewOut {
    pub server: ServerDocument,
    pub auth: AuthProvidersOut,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub peers: Vec<PeerServer>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub grants: Vec<PeerFolderGrant>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub backups: Vec<MutualBackupJob>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub invites: Vec<UserInviteOut>,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub p2p_sessions: Vec<P2PTransferSession>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct FederationChallengeOut {
    pub nonce: String,
    pub server_id: String,
    pub display_name: String,
    pub expires_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct IdentityAssertion {
    pub v: u8,
    pub iss: String,
    pub aud: String,
    pub sub: String,
    pub handle: String,
    pub display_name: String,
    pub nonce: String,
    pub iat: i64,
    pub exp: i64,
    pub sig: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct FederationExchangeOut {
    pub token: String,
    pub user: User,
    pub server: Option<ServerDocument>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SavedServerProfile {
    pub server_id: String,
    pub display_name: String,
    pub base_url: String,
    pub token: Option<String>,
    pub sign_pubkey: String,
    pub user_handle: String,
    pub is_home: bool,
    pub federated_from: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MutualBackupVerifyResult {
    pub backup_id: String,
    pub ok: bool,
    pub verified_files: usize,
    pub missing_remote: usize,
    pub corrupted_remote: usize,
    pub total_remote_bytes: i64,
    pub message: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MutualBackupRestoreResult {
    pub backup_id: String,
    pub restored_files: usize,
    pub restored_bytes: i64,
    pub restore_mount: String,
    pub restore_rel: String,
    pub verified_aead: bool,
    pub message: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct BackupScheduleOut {
    pub backup_id: String,
    pub interval_mins: i64,
    pub next_run_at: i64,
    pub retention_days: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct UserInviteInspect {
    pub valid: bool,
    pub code: String,
    pub role: String,
    pub note: String,
    pub expires_at: i64,
    pub server_id: String,
    pub server_name: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct AcceptInviteOut {
    pub token: String,
    pub user: User,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct MailTestResult {
    pub ok: bool,
    pub provider: String,
    pub detail: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct AutoIndexConfig {
    pub enabled: bool,
    pub interval_secs: i64,
    pub max_per_tick: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ExtensionQueueOut {
    pub auto_index_enabled: bool,
    pub interval_secs: i64,
    pub running_now: bool,
    pub total_host_files: usize,
    pub indexed_gemma: usize,
    pub indexed_siglip: usize,
    pub indexed_metadata: usize,
    pub pending_enrichment: usize,
    pub last_auto_run_at: i64,
    #[serde(default, deserialize_with = "deserialize_null_vec")]
    pub active_runs: Vec<EnrichmentRun>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct P2PBridgeState {
    pub active: bool,
    pub role: String,
    pub code: String,
    pub session_id: String,
    pub file_name: String,
    pub file_size: i64,
    pub bytes_done: i64,
    pub speed_mbps: f64,
    pub status: String,
    pub pq_cipher: String,
    pub transport: String,
    pub verified: bool,
    pub error: String,
    pub has_saved_blob: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct NearbyBrowserPeer {
    pub device_id: String,
    pub kind: String,
    pub name: String,
    pub os: String,
    pub browser: String,
    pub kem_pub_b64: String,
    pub user_name: String,
    pub same_wifi: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct NearbyBrowserOffer {
    pub offer_id: String,
    pub mode: String,
    pub from_device_id: String,
    pub from_name: String,
    pub to_device_id: String,
    pub code: String,
    pub session_id: String,
    pub kem_ct_b64: String,
    pub file_name: String,
    pub file_size: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct NearbyBrowserState {
    pub self_id: String,
    pub self_name: String,
    pub peers: Vec<NearbyBrowserPeer>,
    pub offers: Vec<NearbyBrowserOffer>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct VaultFolderConfig {
    pub enabled: bool,
    pub folder_id: String,
    pub salt_b64: String,
    pub verify_token_b64: String,
    pub kdf: String,
    pub cipher: String,
    pub created_by: String,
    pub created_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct PasskeyRecord {
    pub id: String,
    pub label: String,
    pub cred_id_b64: String,
    pub pubkey_alg: i32,
    pub sign_count: i64,
    pub created_at: i64,
    pub last_used_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct FederatedInboxItem {
    pub id: String,
    pub kind: String,
    pub from_server_id: String,
    pub from_server_name: String,
    pub from_handle: String,
    pub target_handle: String,
    pub title: String,
    pub detail: String,
    pub payload: serde_json::Value,
    pub read_at: i64,
    pub created_at: i64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DesktopMountTokenOut {
    pub token: String,
    pub dav_url: String,
    #[serde(default)]
    pub sftp_port: u16,
}


#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct StorageCategory {
    pub name: String,
    pub bytes: i64,
    pub count: usize,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct StorageDupGroup {
    pub hash: String,
    pub size: i64,
    pub reclaimable_bytes: i64,
    pub nodes: Vec<DriveNode>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct StorageInsightsOut {
    pub total_bytes: i64,
    pub total_files: usize,
    pub reclaimable_bytes: i64,
    pub categories: Vec<StorageCategory>,
    pub largest: Vec<DriveNode>,
    pub duplicate_groups: Vec<StorageDupGroup>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct BackupConfig {
    pub enabled: bool,
    pub interval_hours: i32,
    pub retention: i32,
    pub external_dir: String,
    pub last_run_at: String,
    pub last_error: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct BackupSnapshot {
    pub name: String,
    pub size: i64,
    pub created_at: String,
    pub path: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct AdminBackupsOut {
    pub config: BackupConfig,
    pub snapshots: Vec<BackupSnapshot>,
    pub dir: String,
    /// False when this server's database can't be snapshotted (PostgreSQL,
    /// remote libSQL); unsupported_reason then says how to back it up.
    pub supported: Option<bool>,
    pub unsupported_reason: String,
}


#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SystemUpdateStatus {
    pub current_version: String,
    pub current_commit: String,
    pub latest_version: String,
    pub latest_commit: String,
    pub update_available: bool,
    pub release_url: String,
    pub asset_name: String,
    pub notes: String,
    pub checked_at: String,
    pub auto_update: bool,
    pub channel: String,
    pub wait_for_idle: bool,
    pub check_interval_minutes: u32,
    pub phase: String,
    pub staged_version: String,
    pub busy_count: i32,
    pub busy_reason: String,
    pub last_error: String,
    pub platform: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct SystemUpdateConfigIn {
    pub auto_update: bool,
    pub channel: String,
    pub wait_for_idle: bool,
    pub check_interval_minutes: u32,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SystemUpdateApplyOut {
    pub ok: bool,
    pub current_version: String,
    pub latest_version: String,
    pub update_available: bool,
    pub restarting: bool,
}
