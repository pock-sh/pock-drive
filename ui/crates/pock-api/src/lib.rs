pub mod types;
pub use types::*;

use std::collections::HashMap;
use serde::{de::DeserializeOwned, Serialize};

fn encode_uri_component(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for b in s.bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(b as char);
            }
            _ => {
                out.push_str(&format!("%{:02X}", b));
            }
        }
    }
    out
}

#[cfg(not(target_family = "wasm"))]
async fn spawn_blocking_io<T: Send + 'static>(f: impl FnOnce() -> T + Send + 'static) -> T {
    use std::future::Future;
    use std::pin::Pin;
    use std::sync::{Arc, Mutex};
    use std::task::{Context, Poll, Waker};

    struct State<T> {
        val: Option<T>,
        waker: Option<Waker>,
    }
    struct ThreadFut<T>(Arc<Mutex<State<T>>>);
    impl<T> Future for ThreadFut<T> {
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
    let state_bg = Arc::clone(&state);
    std::thread::spawn(move || {
        let res = f();
        let waker = {
            let mut st = state_bg.lock().unwrap();
            st.val = Some(res);
            st.waker.take()
        };
        if let Some(w) = waker {
            w.wake();
        }
    });
    ThreadFut(state).await
}

#[cfg(not(target_family = "wasm"))]
pub fn native_agent() -> &'static ureq::Agent {
    static AGENT: std::sync::OnceLock<ureq::Agent> = std::sync::OnceLock::new();
    AGENT.get_or_init(|| {
        ureq::AgentBuilder::new()
            .timeout_connect(std::time::Duration::from_secs(10))
            .timeout(std::time::Duration::from_secs(60))
            .build()
    })
}

#[derive(Clone, Debug, Default)]
pub struct ApiClient {
    pub base_url: String,
    pub bearer_token: Option<String>,
}

impl ApiClient {
    pub fn base_url(&self) -> &str {
        &self.base_url
    }

    pub fn resolved_base_url(&self) -> String {
        if !self.base_url.is_empty() && self.base_url != "http://127.0.0.1:8080" {
            return self.base_url.clone();
        }
        #[cfg(not(target_family = "wasm"))]
        {
            std::env::var("POCK_SERVER_URL").unwrap_or_else(|_| "https://drive.harrison-lisa.com".into())
        }
        #[cfg(target_family = "wasm")]
        {
            String::new()
        }
    }

    pub fn bearer_token(&self) -> Option<&str> {
        self.bearer_token.as_deref()
    }

    pub fn with_bearer_token(mut self, token: String) -> Self {
        self.bearer_token = if token.is_empty() { None } else { Some(token) };
        self
    }

    pub fn same_origin() -> Self {
        Self {
            base_url: String::new(),
            bearer_token: None,
        }
    }

    pub fn with_base_url(base_url: impl Into<String>) -> Self {
        Self {
            base_url: base_url.into().trim_end_matches('/').to_string(),
            bearer_token: None,
        }
    }

    pub fn with_base_url_and_token(base_url: impl Into<String>, token: Option<String>) -> Self {
        Self {
            base_url: base_url.into().trim_end_matches('/').to_string(),
            bearer_token: token,
        }
    }

    fn url(&self, path: &str) -> String {
        if self.base_url.is_empty() {
            path.to_string()
        } else {
            format!("{}{}", self.base_url, path)
        }
    }

    pub async fn config(&self) -> Result<Config, ApiError> {
        self.request_json("GET", "/api/v1/config", Option::<&()>::None).await
    }

    pub async fn me(&self) -> Result<Me, ApiError> {
        self.request_json("GET", "/api/v1/me", Option::<&()>::None).await
    }

    pub async fn dev_users(&self) -> Result<Vec<User>, ApiError> {
        let val: serde_json::Value = self
            .request_json("GET", "/api/v1/dev/users", Option::<&()>::None)
            .await?;
        if val.is_array() {
            Ok(serde_json::from_value(val).unwrap_or_default())
        } else if let Some(items) = val.get("items") {
            Ok(serde_json::from_value(items.clone()).unwrap_or_default())
        } else if let Some(users) = val.get("users") {
            Ok(serde_json::from_value(users.clone()).unwrap_or_default())
        } else {
            Ok(Vec::new())
        }
    }

    pub async fn dev_login(&self, user_id: &str) -> Result<(), ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            user_id: &'a str,
        }
        self.request_empty("POST", "/api/v1/dev/login", Some(&Body { user_id }))
            .await
    }

    pub async fn login_with_token(&self, identifier: &str, password: &str) -> Result<FederationExchangeOut, ApiError> {
        let body = serde_json::json!({
            "username": identifier,
            "identifier": identifier,
            "password": password,
            "issue_token": true,
        });
        self.request_json("POST", "/auth/login", Some(&body)).await
    }

    pub async fn local_login(&self, identifier: &str, password: &str) -> Result<(), ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            identifier: &'a str,
            password: &'a str,
        }
        self.request_empty(
            "POST",
            "/auth/login",
            Some(&Body {
                identifier,
                password,
            }),
        )
        .await
    }

    pub async fn change_password(
        &self,
        current_password: &str,
        new_password: &str,
    ) -> Result<(), ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            current_password: &'a str,
            new_password: &'a str,
        }
        self.request_empty(
            "POST",
            "/api/v1/me/password",
            Some(&Body {
                current_password,
                new_password,
            }),
        )
        .await
    }

    pub async fn list_devices(&self) -> Result<Items<Device>, ApiError> {
        self.request_json("GET", "/api/v1/devices", Option::<&()>::None)
            .await
    }

    pub async fn revoke_device(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "DELETE",
            &format!("/api/v1/devices/{}", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn logout(&self) -> Result<(), ApiError> {
        self.request_empty("POST", "/api/v1/logout", Option::<&()>::None)
            .await
    }

    // ---- Nodes & Folders ----

    pub async fn node(&self, id: &str) -> Result<NodeWithPath, ApiError> {
        self.request_json(
            "GET",
            &format!("/api/v1/nodes/{}", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn children(&self, id: &str) -> Result<Page<DriveNode>, ApiError> {
        self.children_page(id, None, 200).await
    }

    pub async fn children_page(
        &self,
        id: &str,
        cursor: Option<&str>,
        limit: usize,
    ) -> Result<Page<DriveNode>, ApiError> {
        let mut path = format!(
            "/api/v1/nodes/{}/children?limit={}",
            encode_uri_component(id),
            limit
        );
        if let Some(c) = cursor {
            if !c.is_empty() {
                path.push_str(&format!("&cursor={}", encode_uri_component(c)));
            }
        }
        self.request_json("GET", &path, Option::<&()>::None).await
    }

    pub async fn create_folder(&self, parent_id: &str, name: &str) -> Result<DriveNode, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            name: &'a str,
            conflict: &'a str,
        }
        self.request_json(
            "POST",
            &format!("/api/v1/nodes/{}/folders", encode_uri_component(parent_id)),
            Some(&Body {
                name,
                conflict: "rename",
            }),
        )
        .await
    }

    pub async fn rename_node(&self, id: &str, name: &str) -> Result<DriveNode, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            name: &'a str,
        }
        self.request_json(
            "PATCH",
            &format!("/api/v1/nodes/{}", encode_uri_component(id)),
            Some(&Body { name }),
        )
        .await
    }

    pub async fn trash_node(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "DELETE",
            &format!("/api/v1/nodes/{}", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn restore_node(&self, id: &str) -> Result<DriveNode, ApiError> {
        self.request_json(
            "POST",
            &format!("/api/v1/nodes/{}/restore", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn purge_trash(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "DELETE",
            &format!("/api/v1/trash/{}", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn seal_node(&self, id: &str, sealed: bool) -> Result<(), ApiError> {
        let method = if sealed { "POST" } else { "DELETE" };
        self.request_empty(
            method,
            &format!("/api/v1/nodes/{}/seal", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn pin_node(&self, id: &str, pinned: bool) -> Result<(), ApiError> {
        let method = if pinned { "PUT" } else { "DELETE" };
        self.request_empty(
            method,
            &format!("/api/v1/pins/{}", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn pins(&self) -> Result<Vec<PinnedItem>, ApiError> {
        let val: serde_json::Value = self
            .request_json("GET", "/api/v1/pins", Option::<&()>::None)
            .await?;
        let mut out = Vec::new();
        if let Some(arr) = val.get("items").and_then(|x| x.as_array()) {
            for item in arr {
                if let Ok(mut pi) = serde_json::from_value::<PinnedItem>(item.clone()) {
                    if pi.node.id.is_empty() {
                        if let Some(n) = item.get("node") {
                            if let Ok(node) = serde_json::from_value::<DriveNode>(n.clone()) {
                                pi.node = node;
                            }
                        }
                    }
                    if !pi.node.id.is_empty() {
                        out.push(pi);
                    }
                }
            }
        }
        Ok(out)
    }

    pub async fn plugins_overview(&self) -> Result<PluginsOverview, ApiError> {
        self.request_json("GET", "/api/v1/plugins", Option::<&()>::None)
            .await
    }

    pub async fn node_plugins(&self, node_id: &str) -> Result<Vec<ScopedPluginAction>, ApiError> {
        let res: Items<ScopedPluginAction> = self
            .request_json(
                "GET",
                &format!("/api/v1/nodes/{}/plugins", encode_uri_component(node_id)),
                Option::<&()>::None,
            )
            .await?;
        Ok(res.items)
    }

    pub async fn create_plugin_binding(
        &self,
        plugin_id: &str,
        scope_path: &str,
        label: &str,
        recursive: bool,
    ) -> Result<PluginBinding, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            plugin_id: &'a str,
            scope_path: &'a str,
            label: &'a str,
            recursive: bool,
        }
        self.request_json(
            "POST",
            "/api/v1/plugins/bindings",
            Some(&Body {
                plugin_id,
                scope_path,
                label,
                recursive,
            }),
        )
        .await
    }

    pub async fn set_plugin_binding_enabled(
        &self,
        id: &str,
        enabled: bool,
    ) -> Result<PluginBinding, ApiError> {
        #[derive(Serialize)]
        struct Body {
            enabled: bool,
        }
        self.request_json(
            "PATCH",
            &format!("/api/v1/plugins/bindings/{}", encode_uri_component(id)),
            Some(&Body { enabled }),
        )
        .await
    }

    pub async fn delete_plugin_binding(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "DELETE",
            &format!("/api/v1/plugins/bindings/{}", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn invoke_plugin_action(
        &self,
        binding_id: &str,
        action_id: &str,
        trigger: &str,
        input: serde_json::Value,
    ) -> Result<PluginRun, ApiError> {
        let mut obj = match input {
            serde_json::Value::Object(m) => m,
            _ => serde_json::Map::new(),
        };
        obj.insert(
            "trigger".into(),
            serde_json::Value::String(trigger.to_string()),
        );
        self.request_json(
            "POST",
            &format!(
                "/api/v1/plugins/{}/actions/{}",
                encode_uri_component(binding_id),
                encode_uri_component(action_id)
            ),
            Some(&serde_json::Value::Object(obj)),
        )
        .await
    }

    pub async fn update_branding(
        &self,
        name: &str,
        tagline: &str,
        logo_url: &str,
        default_theme: Option<serde_json::Value>,
    ) -> Result<serde_json::Value, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            name: &'a str,
            tagline: &'a str,
            logo_url: &'a str,
            #[serde(skip_serializing_if = "Option::is_none")]
            default_theme: Option<serde_json::Value>,
        }
        self.request_json(
            "PUT",
            "/api/v1/admin/branding",
            Some(&Body {
                name,
                tagline,
                logo_url,
                default_theme,
            }),
        )
        .await
    }

    pub async fn get_plugin_run(&self, run_id: &str) -> Result<PluginRun, ApiError> {
        self.request_json(
            "GET",
            &format!("/api/v1/plugins/runs/{}", encode_uri_component(run_id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn list_plugin_runs(&self, limit: usize) -> Result<Items<PluginRun>, ApiError> {
        self.request_json(
            "GET",
            &format!("/api/v1/plugins/runs?limit={limit}"),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn recent(&self) -> Result<Page<DriveNode>, ApiError> {
        self.request_json("GET", "/api/v1/recent", Option::<&()>::None)
            .await
    }

    pub async fn shared(&self) -> Result<Page<DriveNode>, ApiError> {
        self.request_json("GET", "/api/v1/shared", Option::<&()>::None)
            .await
    }

    pub async fn trash(&self) -> Result<Page<DriveNode>, ApiError> {
        self.request_json("GET", "/api/v1/trash", Option::<&()>::None)
            .await
    }

    pub async fn versions(&self, id: &str) -> Result<Items<Version>, ApiError> {
        self.request_json(
            "GET",
            &format!("/api/v1/nodes/{}/versions", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn add_tag(&self, id: &str, tag: &str) -> Result<(), ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            add: Vec<&'a str>,
        }
        self.request_empty(
            "POST",
            &format!("/api/v1/nodes/{}/tags", encode_uri_component(id)),
            Some(&Body { add: vec![tag] }),
        )
        .await
    }

    pub async fn remove_tag(&self, id: &str, tag: &str) -> Result<(), ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            remove: Vec<&'a str>,
        }
        self.request_empty(
            "POST",
            &format!("/api/v1/nodes/{}/tags", encode_uri_component(id)),
            Some(&Body { remove: vec![tag] }),
        )
        .await
    }

    // ---- Search & Tags ----

    pub async fn search(&self, q: &str, tag: Option<&str>) -> Result<SearchResults, ApiError> {
        self.search_with_mode(q, tag, false, "").await
    }

    pub async fn search_mode(&self, q: &str, tag: Option<&str>, mode: &str) -> Result<SearchResults, ApiError> {
        self.search_with_mode(q, tag, false, mode).await
    }

    pub async fn search_quick(&self, q: &str, tag: Option<&str>) -> Result<SearchResults, ApiError> {
        self.search_with_mode(q, tag, true, "exact").await
    }

    async fn search_with_mode(&self, q: &str, tag: Option<&str>, quick: bool, mode: &str) -> Result<SearchResults, ApiError> {
        let mut path = format!("/api/v1/search?q={}", encode_uri_component(q));
        if quick {
            path.push_str("&quick=1");
        }
        if !mode.is_empty() {
            path.push_str(&format!("&mode={}", encode_uri_component(mode)));
        }
        if let Some(t) = tag {
            if !t.is_empty() {
                path.push_str(&format!("&tag={}", encode_uri_component(t)));
            }
        }
        self.request_json("GET", &path, Option::<&()>::None).await
    }

    pub async fn saved_searches(&self) -> Result<Items<SavedSearch>, ApiError> {
        self.request_json("GET", "/api/v1/saved-searches", Option::<&()>::None)
            .await
    }


    pub async fn cluster_map(
        &self,
        folder_id: Option<&str>,
        tag: Option<&str>,
        space: Option<&str>,
        k: Option<usize>,
    ) -> Result<ClusterMapOut, ApiError> {
        let mut qs = Vec::new();
        if let Some(f) = folder_id {
            if !f.is_empty() {
                qs.push(format!("folder_id={}", encode_uri_component(f)));
            }
        }
        if let Some(t) = tag {
            if !t.is_empty() {
                qs.push(format!("tag={}", encode_uri_component(t)));
            }
        }
        if let Some(sp) = space {
            if !sp.is_empty() {
                qs.push(format!("space={}", encode_uri_component(sp)));
            }
        }
        if let Some(kv) = k {
            if kv > 0 {
                qs.push(format!("k={kv}"));
            }
        }
        let path = if qs.is_empty() {
            "/api/v1/clusters/map".to_string()
        } else {
            format!("/api/v1/clusters/map?{}", qs.join("&"))
        };
        self.request_json::<(), ClusterMapOut>("GET", &path, None)
            .await
    }

    pub async fn extensions_overview(&self) -> Result<ExtensionsOverviewOut, ApiError> {
        self.request_json::<(), ExtensionsOverviewOut>("GET", "/api/v1/extensions", None)
            .await
    }

    pub async fn update_extension_stage(
        &self,
        ext_id: &str,
        stage_id: &str,
        enabled: bool,
    ) -> Result<ExtensionsOverviewOut, ApiError> {
        #[derive(Serialize)]
        struct Body {
            stages: std::collections::HashMap<String, bool>,
        }
        let mut stages = std::collections::HashMap::new();
        stages.insert(stage_id.to_string(), enabled);
        let path = format!("/api/v1/extensions/{}", encode_uri_component(ext_id));
        self.request_json("PATCH", &path, Some(&Body { stages })).await
    }

    pub async fn start_enrichment_run(
        &self,
        input: &StartEnrichmentRunIn,
    ) -> Result<EnrichmentRun, ApiError> {
        self.request_json("POST", "/api/v1/extensions/runs", Some(input))
            .await
    }

    pub async fn node_enrichment(&self, node_id: &str) -> Result<NodeEnrichmentOut, ApiError> {
        let path = format!("/api/v1/nodes/{}/enrichment", encode_uri_component(node_id));
        self.request_json::<(), NodeEnrichmentOut>("GET", &path, None)
            .await
    }

    pub async fn enrich_node(
        &self,
        node_id: &str,
        force: bool,
    ) -> Result<NodeEnrichmentOut, ApiError> {
        #[derive(Serialize)]
        struct Body {
            force: bool,
        }
        let path = format!("/api/v1/nodes/{}/enrich", encode_uri_component(node_id));
        self.request_json("POST", &path, Some(&Body { force })).await
    }

    pub async fn well_known_server(&self) -> Result<ServerDocument, ApiError> {
        self.request_json::<(), ServerDocument>("GET", "/.well-known/pock-server.json", None)
            .await
    }

    pub async fn federation_overview(&self) -> Result<FederationOverviewOut, ApiError> {
        self.request_json::<(), FederationOverviewOut>("GET", "/api/v1/federation", None)
            .await
    }

    pub async fn update_server_display_name(&self, display_name: &str) -> Result<ServerDocument, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            display_name: &'a str,
        }
        self.request_json("PATCH", "/api/v1/federation/server", Some(&Body { display_name }))
            .await
    }

    pub async fn update_mail_provider(&self, cfg: &MailProviderConfig) -> Result<AuthProvidersOut, ApiError> {
        self.request_json("PATCH", "/api/v1/federation/mail", Some(cfg))
            .await
    }

    pub async fn create_user_invite(&self, role: &str, note: &str) -> Result<UserInviteOut, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            role: &'a str,
            note: &'a str,
        }
        self.request_json("POST", "/api/v1/auth/invites", Some(&Body { role, note }))
            .await
    }

    pub async fn create_peer_invite(&self) -> Result<PeerInviteOut, ApiError> {
        self.request_json::<serde_json::Value, PeerInviteOut>(
            "POST",
            "/api/v1/peers/invite",
            Some(&serde_json::json!({ "ttl_hours": 48 })),
        )
        .await
    }

    pub async fn connect_peer(&self, uri: &str) -> Result<PeerServer, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            uri: &'a str,
        }
        self.request_json("POST", "/api/v1/peers/connect", Some(&Body { uri }))
            .await
    }

    pub async fn delete_peer(&self, server_id: &str) -> Result<(), ApiError> {
        let path = format!("/api/v1/peers/{}", encode_uri_component(server_id));
        self.request_empty::<()>("DELETE", &path, None).await
    }

    pub async fn create_peer_grant(
        &self,
        server_id: &str,
        folder_id: &str,
        role: &str,
        quota_bytes: i64,
    ) -> Result<PeerFolderGrant, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            scope_type: &'a str,
            folder_id: &'a str,
            role: &'a str,
            quota_bytes: i64,
        }
        let path = format!("/api/v1/peers/{}/grants", encode_uri_component(server_id));
        self.request_json(
            "POST",
            &path,
            Some(&Body {
                scope_type: "peer_server",
                folder_id,
                role,
                quota_bytes,
            }),
        )
        .await
    }

    pub async fn delete_peer_grant(&self, grant_id: &str) -> Result<(), ApiError> {
        let path = format!("/api/v1/peers/grants/{}", encode_uri_component(grant_id));
        self.request_empty::<()>("DELETE", &path, None).await
    }

    pub async fn federation_challenge(&self) -> Result<FederationChallengeOut, ApiError> {
        self.request_json::<serde_json::Value, FederationChallengeOut>(
            "POST",
            "/api/v1/federation/challenge",
            Some(&serde_json::json!({})),
        )
        .await
    }

    pub async fn federation_assert(
        &self,
        target_server_id: &str,
        nonce: &str,
    ) -> Result<IdentityAssertion, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            target_server_id: &'a str,
            nonce: &'a str,
        }
        self.request_json(
            "POST",
            "/api/v1/federation/assert",
            Some(&Body {
                target_server_id,
                nonce,
            }),
        )
        .await
    }

    pub async fn federation_exchange(
        &self,
        assertion: &IdentityAssertion,
    ) -> Result<FederationExchangeOut, ApiError> {
        self.request_json("POST", "/api/v1/federation/exchange", Some(assertion))
            .await
    }

    pub async fn issue_device_cert(
        &self,
        device_id: &str,
        device_sign_pubkey: &str,
        device_kem_pubkey: &str,
    ) -> Result<DeviceCertificate, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            device_id: &'a str,
            device_sign_pubkey: &'a str,
            device_kem_pubkey: &'a str,
        }
        self.request_json(
            "POST",
            "/api/v1/federation/device-cert",
            Some(&Body {
                device_id,
                device_sign_pubkey,
                device_kem_pubkey,
            }),
        )
        .await
    }

    pub async fn create_mutual_backup(
        &self,
        name: &str,
        source_folder_id: &str,
        peer_server_id: &str,
        target_subdir: &str,
        encrypted: bool,
    ) -> Result<MutualBackupJob, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            name: &'a str,
            source_folder_id: &'a str,
            peer_server_id: &'a str,
            target_subdir: &'a str,
            encrypted: bool,
        }
        self.request_json(
            "POST",
            "/api/v1/backups",
            Some(&Body {
                name,
                source_folder_id,
                peer_server_id,
                target_subdir,
                encrypted,
            }),
        )
        .await
    }

    pub async fn run_mutual_backup(&self, backup_id: &str) -> Result<MutualBackupJob, ApiError> {
        let path = format!("/api/v1/backups/{}/run", encode_uri_component(backup_id));
        self.request_json::<serde_json::Value, MutualBackupJob>(
            "POST",
            &path,
            Some(&serde_json::json!({})),
        )
        .await
    }

    pub async fn create_p2p_session(
        &self,
        file_name: &str,
        file_size: i64,
        sender_cert: Option<&DeviceCertificate>,
        offer_sdp: &str,
    ) -> Result<P2PTransferSession, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            file_name: &'a str,
            file_size: i64,
            sender_cert: Option<&'a DeviceCertificate>,
            offer_sdp: &'a str,
        }
        self.request_json(
            "POST",
            "/api/v1/p2p/sessions",
            Some(&Body {
                file_name,
                file_size,
                sender_cert,
                offer_sdp,
            }),
        )
        .await
    }

    pub async fn similar_nodes(
        &self,
        node_id: &str,
        space: &str,
        limit: usize,
    ) -> Result<Vec<SearchHit>, ApiError> {
        let path = format!(
            "/api/v1/nodes/{}/similar?space={}&limit={}",
            encode_uri_component(node_id),
            encode_uri_component(space),
            limit
        );
        let out: SimilarNodesOut = self.request_json::<(), SimilarNodesOut>("GET", &path, None).await?;
        Ok(out.items)
    }

    pub async fn tag_facets(&self) -> Result<TagFacets, ApiError> {
        self.request_json("GET", "/api/v1/tags/facets", Option::<&()>::None)
            .await
    }

    // ---- Uploads ----

    pub async fn init_upload(&self, req: &UploadIn) -> Result<UploadInit, ApiError> {
        self.request_json("POST", "/api/v1/uploads", Some(req)).await
    }

    pub async fn upload_part_urls(
        &self,
        upload_id: &str,
        numbers: &[i32],
    ) -> Result<Vec<UploadPartUrl>, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            numbers: &'a [i32],
        }
        #[derive(serde::Deserialize, Default)]
        #[serde(default)]
        struct Resp {
            parts: Vec<UploadPartUrl>,
        }
        let r: Resp = self
            .request_json(
                "POST",
                &format!("/api/v1/uploads/{}/parts", encode_uri_component(upload_id)),
                Some(&Body { numbers }),
            )
            .await?;
        Ok(r.parts)
    }

    pub async fn complete_upload(
        &self,
        upload_id: &str,
        parts: Option<&[CompletedPart]>,
    ) -> Result<DriveNode, ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            #[serde(skip_serializing_if = "Option::is_none")]
            parts: Option<&'a [CompletedPart]>,
        }
        self.request_json(
            "POST",
            &format!(
                "/api/v1/uploads/{}/complete",
                encode_uri_component(upload_id)
            ),
            Some(&Body { parts }),
        )
        .await
    }

    pub async fn abort_upload(&self, upload_id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "DELETE",
            &format!("/api/v1/uploads/{}", encode_uri_component(upload_id)),
            Option::<&()>::None,
        )
        .await
    }

    // ---- Sharing & Public Links ----

    pub async fn list_links(&self, node_id: &str) -> Result<Items<ShareLink>, ApiError> {
        self.request_json(
            "GET",
            &format!("/api/v1/nodes/{}/links", encode_uri_component(node_id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn create_link(
        &self,
        node_id: &str,
        body: &CreateLinkIn,
    ) -> Result<ShareLink, ApiError> {
        self.request_json(
            "POST",
            &format!("/api/v1/nodes/{}/links", encode_uri_component(node_id)),
            Some(body),
        )
        .await
    }

    pub async fn revoke_link(&self, link_id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "DELETE",
            &format!("/api/v1/links/{}", encode_uri_component(link_id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn public_link(&self, token: &str) -> Result<PublicLinkInfo, ApiError> {
        self.request_json(
            "GET",
            &format!("/api/public/links/{}/", encode_uri_component(token)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn public_unlock(&self, token: &str, password: &str) -> Result<(), ApiError> {
        #[derive(Serialize)]
        struct Body<'a> {
            password: &'a str,
        }
        self.request_empty(
            "POST",
            &format!("/api/public/links/{}/unlock", encode_uri_component(token)),
            Some(&Body { password }),
        )
        .await
    }

    pub async fn public_children(
        &self,
        token: &str,
        folder_id: Option<&str>,
    ) -> Result<Page<PublicNode>, ApiError> {
        let mut path = format!("/api/public/links/{}/children", encode_uri_component(token));
        if let Some(fid) = folder_id {
            path.push_str(&format!("?folder_id={}", encode_uri_component(fid)));
        }
        self.request_json("GET", &path, Option::<&()>::None).await
    }

    pub async fn public_search(
        &self,
        token: &str,
        q: &str,
    ) -> Result<Page<PublicNode>, ApiError> {
        self.public_search_mode(token, q, "hybrid").await
    }

    pub async fn public_search_mode(
        &self,
        token: &str,
        q: &str,
        mode: &str,
    ) -> Result<Page<PublicNode>, ApiError> {
        let path = format!(
            "/api/public/links/{}/search?q={}&mode={}",
            encode_uri_component(token),
            encode_uri_component(q),
            encode_uri_component(mode)
        );
        self.request_json("GET", &path, Option::<&()>::None).await
    }

    // ---- Activity, Tokens & Admin ----

    pub async fn live_activity(&self) -> Result<Items<DriveEvent>, ApiError> {
        self.request_json("GET", "/api/v1/activity/live", Option::<&()>::None)
            .await
    }

    pub async fn list_tokens(&self) -> Result<Items<PersonalToken>, ApiError> {
        self.request_json("GET", "/api/v1/tokens", Option::<&()>::None)
            .await
    }

    pub async fn create_token(&self, body: &TokenIn) -> Result<PersonalToken, ApiError> {
        self.request_json("POST", "/api/v1/tokens", Some(body)).await
    }

    pub async fn revoke_token(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "DELETE",
            &format!("/api/v1/tokens/{}", encode_uri_component(id)),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn admin_overview(&self, days: i32) -> Result<AdminOverview, ApiError> {
        self.request_json(
            "GET",
            &format!("/api/v1/admin/overview?days={days}"),
            Option::<&()>::None,
        )
        .await
    }

    pub async fn admin_users(&self) -> Result<Page<User>, ApiError> {
        self.request_json("GET", "/api/v1/admin/users", Option::<&()>::None)
            .await
    }

    pub async fn admin_workers(&self) -> Result<WorkerMeshOverview, ApiError> {
        self.request_json("GET", "/api/v1/admin/workers", Option::<&()>::None)
            .await
    }

    pub async fn pause_worker(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "POST",
            &format!("/api/v1/admin/workers/{}/pause", encode_uri_component(id)),
            Some(&serde_json::json!({})),
        )
        .await
    }

    pub async fn resume_worker(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "POST",
            &format!("/api/v1/admin/workers/{}/resume", encode_uri_component(id)),
            Some(&serde_json::json!({})),
        )
        .await
    }

    pub async fn retry_worker_job(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "POST",
            &format!("/api/v1/admin/jobs/{}/retry", encode_uri_component(id)),
            Some(&serde_json::json!({})),
        )
        .await
    }

    pub async fn cancel_worker_job(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty(
            "POST",
            &format!("/api/v1/admin/jobs/{}/cancel", encode_uri_component(id)),
            Some(&serde_json::json!({})),
        )
        .await
    }

    pub async fn run_psychoscript_job(&self, name: &str, script: &str) -> Result<serde_json::Value, ApiError> {
        self.request_json(
            "POST",
            "/api/v1/admin/jobs/run-script",
            Some(&serde_json::json!({ "name": name, "script": script })),
        )
        .await
    }

    pub fn download_url(&self, node_id: &str) -> String {
        self.url(&format!(
            "/api/v1/nodes/{}/download",
            encode_uri_component(node_id)
        ))
    }

    pub fn public_download_url(&self, token: &str, node_id: Option<&str>) -> String {
        let mut path = format!("/api/public/links/{}/download", encode_uri_component(token));
        if let Some(nid) = node_id {
            path.push_str(&format!("?node_id={}", encode_uri_component(nid)));
        }
        self.url(&path)
    }

    pub fn public_content_url(&self, token: &str, node_id: Option<&str>) -> String {
        let mut path = format!(
            "/api/public/links/{}/content?disposition=inline",
            encode_uri_component(token)
        );
        if let Some(nid) = node_id {
            path.push_str(&format!("&node_id={}", encode_uri_component(nid)));
        }
        self.url(&path)
    }

    pub fn public_zip_url(&self, token: &str, folder_id: Option<&str>) -> String {
        let mut path = format!("/api/public/links/{}/zip", encode_uri_component(token));
        if let Some(fid) = folder_id {
            path.push_str(&format!("?folder_id={}", encode_uri_component(fid)));
        }
        self.url(&path)
    }

    // ---- Platform HTTP transport ----

    #[cfg(target_family = "wasm")]
    async fn request_raw<B: Serialize>(
        &self,
        method: &str,
        path: &str,
        body: Option<&B>,
    ) -> Result<(u16, String), ApiError> {
        use wasm_bindgen::JsCast;
        use wasm_bindgen_futures::JsFuture;
        use web_sys::{Headers, Request, RequestCredentials, RequestInit, Response};

        let window = web_sys::window().ok_or_else(|| ApiError {
            status: 0,
            code: "no_window".into(),
            message: "Browser window unavailable".into(),
        })?;

        let opts = RequestInit::new();
        opts.set_method(method);
        if self.bearer_token.is_some() {
            opts.set_credentials(RequestCredentials::Omit);
        } else {
            opts.set_credentials(RequestCredentials::Include);
        }

        let headers = Headers::new().map_err(|_| ApiError {
            status: 0,
            code: "headers".into(),
            message: "Failed to build request headers".into(),
        })?;
        let _ = headers.set("Accept", "application/json");
        let _ = headers.set("X-Drive-Request", "1");
        if let Some(ref tok) = self.bearer_token {
            let _ = headers.set("Authorization", &format!("Bearer {tok}"));
        }
        if let Some(b) = body {
            let json = serde_json::to_string(b).map_err(|e| ApiError {
                status: 0,
                code: "encode".into(),
                message: e.to_string(),
            })?;
            let _ = headers.set("Content-Type", "application/json");
            opts.set_body(&wasm_bindgen::JsValue::from_str(&json));
        }
        opts.set_headers(&headers);

        let url = self.url(path);
        let req = Request::new_with_str_and_init(&url, &opts).map_err(|e| ApiError {
            status: 0,
            code: "request".into(),
            message: format!("{e:?}"),
        })?;

        let resp_val = JsFuture::from(window.fetch_with_request(&req))
            .await
            .map_err(|e| ApiError {
                status: 0,
                code: "network".into(),
                message: format!("Network error: {e:?}"),
            })?;
        let resp: Response = resp_val.dyn_into().map_err(|_| ApiError {
            status: 0,
            code: "response".into(),
            message: "Invalid fetch response".into(),
        })?;

        let status = resp.status();
        let text_val = JsFuture::from(resp.text().map_err(|e| ApiError {
            status,
            code: "body".into(),
            message: format!("{e:?}"),
        })?)
        .await
        .map_err(|e| ApiError {
            status,
            code: "body".into(),
            message: format!("{e:?}"),
        })?;
        let text = text_val.as_string().unwrap_or_default();

        if !(200..300).contains(&status) {
            let mut code = format!("http_{status}");
            let mut message = text.clone();
            if let Ok(v) = serde_json::from_str::<serde_json::Value>(&text) {
                if let Some(c) = v.get("error").and_then(|x| x.as_str()) {
                    code = c.to_string();
                }
                if let Some(m) = v.get("message").and_then(|x| x.as_str()) {
                    message = m.to_string();
                }
            }
            if message.trim().is_empty() {
                message = format!("Request failed ({status})");
            }
            return Err(ApiError {
                status,
                code,
                message,
            });
        }
        Ok((status, text))
    }

    #[cfg(not(target_family = "wasm"))]
    async fn request_raw<B: Serialize>(
        &self,
        method: &str,
        path: &str,
        body: Option<&B>,
    ) -> Result<(u16, String), ApiError> {
        let base = if self.base_url.is_empty() {
            std::env::var("POCK_SERVER_URL").unwrap_or_else(|_| "https://drive.harrison-lisa.com".into())
        } else {
            self.base_url.clone()
        };
        let url = if path.starts_with("http://") || path.starts_with("https://") {
            path.to_string()
        } else {
            format!("{}{}", base.trim_end_matches('/'), path)
        };
        let method_owned = method.to_string();
        let token_owned = self.bearer_token.clone();
        let json_body = match body {
            Some(b) => Some(serde_json::to_string(b).map_err(|e| ApiError {
                status: 0, code: "serialize".into(), message: e.to_string(),
            })?),
            None => None,
        };
        spawn_blocking_io(move || {
            let mut req = native_agent().request(&method_owned, &url);
            if let Some(ref tok) = token_owned {
                req = req.set("Authorization", &format!("Bearer {tok}"));
            }
            let resp = if let Some(ref json_str) = json_body {
                req.set("Content-Type", "application/json").send_string(json_str)
            } else {
                req.call()
            };
            match resp {
                Ok(r) => {
                    let status = r.status();
                    let text = r.into_string().unwrap_or_default();
                    Ok((status, text))
                }
                Err(ureq::Error::Status(status, r)) => {
                    let text = r.into_string().unwrap_or_default();
                    let mut code = "error".to_string();
                    let mut message = format!("HTTP {status}");
                    if let Ok(v) = serde_json::from_str::<serde_json::Value>(&text) {
                        if let Some(c) = v.get("error").and_then(|x| x.as_str()) { code = c.to_string(); }
                        if let Some(m) = v.get("message").and_then(|x| x.as_str()) { message = m.to_string(); }
                    }
                    Err(ApiError { status, code, message })
                }
                Err(e) => Err(ApiError {
                    status: 0, code: "network".into(), message: e.to_string(),
                }),
            }
        }).await
    }

    async fn request_json<B: Serialize, T: DeserializeOwned>(
        &self,
        method: &str,
        path: &str,
        body: Option<&B>,
    ) -> Result<T, ApiError> {
        let (status, text) = self.request_raw(method, path, body).await?;
        serde_json::from_str(&text).map_err(|e| ApiError {
            status,
            code: "decode".into(),
            message: format!("JSON decode failed on {path}: {e}"),
        })
    }

    async fn request_empty<B: Serialize>(
        &self,
        method: &str,
        path: &str,
        body: Option<&B>,
    ) -> Result<(), ApiError> {
        let _ = self.request_raw(method, path, body).await?;
        Ok(())
    }

    /// Real browser PUT upload with live `xhr.upload.onprogress` callbacks, returning ETag header.
    #[cfg(target_family = "wasm")]
    pub async fn put_blob_with_progress(
        &self,
        url: &str,
        headers: &HashMap<String, String>,
        blob: web_sys::Blob,
        on_progress: impl Fn(u64, u64) + 'static,
    ) -> Result<String, ApiError> {
        use std::cell::RefCell;
        use std::rc::Rc;
        use wasm_bindgen::closure::Closure;
        use wasm_bindgen::JsCast;
        use web_sys::{ProgressEvent, XmlHttpRequest};

        let on_prog = Rc::new(on_progress);
        let promise = js_sys::Promise::new(&mut |resolve, reject| {
            let xhr = match XmlHttpRequest::new() {
                Ok(x) => x,
                Err(e) => {
                    let _ = reject.call1(&wasm_bindgen::JsValue::NULL, &e);
                    return;
                }
            };
            let _ = xhr.open("PUT", url);
            // Only send cookies to same-origin relative URLs (avoid CORS wildcard errors on S3)
            xhr.set_with_credentials(url.starts_with('/'));
            for (k, v) in headers {
                let _ = xhr.set_request_header(k, v);
            }

            if let Ok(up) = xhr.upload() {
                let cb = on_prog.clone();
                let prog_closure = Closure::wrap(Box::new(move |ev: ProgressEvent| {
                    if ev.length_computable() {
                        cb(ev.loaded() as u64, ev.total() as u64);
                    }
                }) as Box<dyn FnMut(ProgressEvent)>);
                up.set_onprogress(Some(prog_closure.as_ref().unchecked_ref()));
                prog_closure.forget();
            }

            let xhr_load = xhr.clone();
            let res_cell = Rc::new(RefCell::new(Some(resolve)));
            let rej_cell = Rc::new(RefCell::new(Some(reject)));

            let res_ok = res_cell.clone();
            let rej_ok = rej_cell.clone();
            let load_closure = Closure::wrap(Box::new(move || {
                let status = xhr_load.status().unwrap_or(0);
                if (200..300).contains(&status) {
                    let etag = xhr_load
                        .get_response_header("ETag")
                        .ok()
                        .flatten()
                        .or_else(|| xhr_load.get_response_header("etag").ok().flatten())
                        .unwrap_or_default();
                    if let Some(r) = res_ok.borrow_mut().take() {
                        let _ = r.call1(&wasm_bindgen::JsValue::NULL, &wasm_bindgen::JsValue::from_str(&etag));
                    }
                } else if let Some(r) = rej_ok.borrow_mut().take() {
                    let _ = r.call1(
                        &wasm_bindgen::JsValue::NULL,
                        &wasm_bindgen::JsValue::from_str(&format!("PUT failed ({status})")),
                    );
                }
            }) as Box<dyn FnMut()>);
            xhr.set_onload(Some(load_closure.as_ref().unchecked_ref()));
            load_closure.forget();

            let rej_err = rej_cell.clone();
            let err_closure = Closure::wrap(Box::new(move || {
                if let Some(r) = rej_err.borrow_mut().take() {
                    let _ = r.call1(
                        &wasm_bindgen::JsValue::NULL,
                        &wasm_bindgen::JsValue::from_str("Network error during upload PUT"),
                    );
                }
            }) as Box<dyn FnMut()>);
            xhr.set_onerror(Some(err_closure.as_ref().unchecked_ref()));
            err_closure.forget();

            let _ = xhr.send_with_opt_blob(Some(&blob));
        });

        let val = wasm_bindgen_futures::JsFuture::from(promise)
            .await
            .map_err(|e| ApiError {
                status: 0,
                code: "upload_put".into(),
                message: e.as_string().unwrap_or_else(|| format!("{e:?}")),
            })?;
        Ok(val.as_string().unwrap_or_default())
    }

    /// Real streamed browser download with live byte progress and automatic file save.
    #[cfg(target_family = "wasm")]
    pub async fn download_with_progress(
        &self,
        url: &str,
        filename: &str,
        expected_bytes: u64,
        on_progress: impl Fn(u64, u64) + 'static,
    ) -> Result<u64, ApiError> {
        use wasm_bindgen::JsCast;
        use wasm_bindgen_futures::JsFuture;
        use web_sys::{
            Blob, HtmlAnchorElement, ReadableStreamDefaultReader, Request, RequestCredentials,
            RequestInit, Response, Url,
        };

        let window = web_sys::window().ok_or_else(|| ApiError {
            status: 0,
            code: "no_window".into(),
            message: "Browser window unavailable".into(),
        })?;

        let opts = RequestInit::new();
        opts.set_method("GET");
        opts.set_credentials(RequestCredentials::Include);
        let req = Request::new_with_str_and_init(url, &opts).map_err(|e| ApiError {
            status: 0,
            code: "request".into(),
            message: format!("{e:?}"),
        })?;
        let resp_val = JsFuture::from(window.fetch_with_request(&req))
            .await
            .map_err(|e| ApiError {
                status: 0,
                code: "network".into(),
                message: format!("{e:?}"),
            })?;
        let resp: Response = resp_val.dyn_into().map_err(|_| ApiError {
            status: 0,
            code: "response".into(),
            message: "Invalid response".into(),
        })?;
        let status = resp.status();
        if !(200..300).contains(&status) {
            return Err(ApiError {
                status,
                code: "download".into(),
                message: format!("Download failed ({status})"),
            });
        }

        let header_len = resp
            .headers()
            .get("content-length")
            .ok()
            .flatten()
            .and_then(|s| s.parse::<u64>().ok())
            .unwrap_or(expected_bytes);
        let total = header_len.max(1);

        let chunks = js_sys::Array::new();
        let mut received: u64 = 0;

        if let Some(body) = resp.body() {
            let reader: ReadableStreamDefaultReader = body
                .get_reader()
                .dyn_into()
                .map_err(|_| ApiError {
                    status,
                    code: "stream".into(),
                    message: "Unable to read download stream".into(),
                })?;
            loop {
                let next = JsFuture::from(reader.read()).await.map_err(|e| ApiError {
                    status,
                    code: "stream".into(),
                    message: format!("{e:?}"),
                })?;
                let done = js_sys::Reflect::get(&next, &"done".into())
                    .ok()
                    .and_then(|v| v.as_bool())
                    .unwrap_or(true);
                if done {
                    break;
                }
                if let Ok(val) = js_sys::Reflect::get(&next, &"value".into()) {
                    if let Ok(arr) = val.dyn_into::<js_sys::Uint8Array>() {
                        received += arr.byte_length() as u64;
                        chunks.push(&arr);
                        on_progress(received, total.max(received));
                    }
                }
            }
        } else {
            let blob = JsFuture::from(resp.blob().map_err(|e| ApiError {
                status,
                code: "blob".into(),
                message: format!("{e:?}"),
            })?)
            .await
            .map_err(|e| ApiError {
                status,
                code: "blob".into(),
                message: format!("{e:?}"),
            })?;
            chunks.push(&blob);
            received = total;
            on_progress(received, total);
        }

        if let Ok(blob) = Blob::new_with_u8_array_sequence(&chunks) {
            if let (Ok(obj_url), Some(doc)) = (Url::create_object_url_with_blob(&blob), window.document()) {
                if let Ok(el) = doc.create_element("a") {
                    if let Ok(a) = el.dyn_into::<HtmlAnchorElement>() {
                        a.set_href(&obj_url);
                        a.set_download(filename);
                        a.click();
                    }
                }
                let _ = Url::revoke_object_url(&obj_url);
            }
        }
        Ok(received)
    }
}


impl ApiClient {
    /// Fetch a file's UTF-8 text preview (capped at 512 KiB) via the permission-checked
    /// download route for GPUI-native text/code/markdown viewer extensions.
    #[cfg(target_family = "wasm")]
    pub async fn fetch_text_preview(&self, node_id: &str) -> Result<String, ApiError> {
        let path = format!("/api/v1/nodes/{}/download", encode_uri_component(node_id));
        self.fetch_text_path(&path).await
    }

    #[cfg(target_family = "wasm")]
    pub async fn fetch_text_path(&self, rel_path: &str) -> Result<String, ApiError> {
        use wasm_bindgen::JsCast;
        use wasm_bindgen_futures::JsFuture;
        use web_sys::{Request, RequestCredentials, RequestInit, Response};

        let window = web_sys::window().ok_or_else(|| ApiError {
            status: 0,
            code: "no_window".into(),
            message: "Browser window unavailable".into(),
        })?;
        let url = if rel_path.starts_with("http://") || rel_path.starts_with("https://") {
            rel_path.to_string()
        } else {
            format!("{}{}", self.base_url, rel_path)
        };
        let opts = RequestInit::new();
        opts.set_method("GET");
        opts.set_credentials(RequestCredentials::Include);
        let req = Request::new_with_str_and_init(&url, &opts).map_err(|e| ApiError {
            status: 0,
            code: "request".into(),
            message: format!("{e:?}"),
        })?;
        let resp_val = JsFuture::from(window.fetch_with_request(&req))
            .await
            .map_err(|e| ApiError {
                status: 0,
                code: "network".into(),
                message: format!("{e:?}"),
            })?;
        let resp: Response = resp_val.dyn_into().map_err(|_| ApiError {
            status: 0,
            code: "response".into(),
            message: "Invalid response".into(),
        })?;
        if !resp.ok() {
            return Err(ApiError {
                status: resp.status(),
                code: "http".into(),
                message: format!("HTTP {}", resp.status()),
            });
        }
        let ab = JsFuture::from(resp.array_buffer().map_err(|e| ApiError {
            status: 0,
            code: "body".into(),
            message: format!("{e:?}"),
        })?)
        .await
        .map_err(|e| ApiError {
            status: 0,
            code: "body".into(),
            message: format!("{e:?}"),
        })?;
        let arr = js_sys::Uint8Array::new(&ab);
        let max_len = (arr.length() as usize).min(512 * 1024);
        let mut buf = vec![0u8; max_len];
        arr.subarray(0, max_len as u32).copy_to(&mut buf);
        Ok(String::from_utf8_lossy(&buf).into_owned())
    }

    /// Fetch raw WebP thumbnail bytes. Returns Ok(Some(bytes)) on 200, Ok(None) on 202 (queued).
    #[cfg(target_family = "wasm")]
    pub async fn fetch_thumbnail_bytes(&self, rel_path: &str) -> Result<Option<Vec<u8>>, ApiError> {
        use wasm_bindgen::JsCast;
        use wasm_bindgen_futures::JsFuture;
        use web_sys::{Request, RequestCredentials, RequestInit, Response};

        let window = web_sys::window().ok_or_else(|| ApiError {
            status: 0,
            code: "no_window".into(),
            message: "Browser window unavailable".into(),
        })?;
        let url = if rel_path.starts_with("http://") || rel_path.starts_with("https://") {
            rel_path.to_string()
        } else {
            format!("{}{}", self.base_url, rel_path)
        };
        let opts = RequestInit::new();
        opts.set_method("GET");
        opts.set_credentials(RequestCredentials::Include);
        let req = Request::new_with_str_and_init(&url, &opts).map_err(|e| ApiError {
            status: 0,
            code: "request".into(),
            message: format!("{e:?}"),
        })?;
        let resp_val = JsFuture::from(window.fetch_with_request(&req))
            .await
            .map_err(|e| ApiError {
                status: 0,
                code: "network".into(),
                message: format!("{e:?}"),
            })?;
        let resp: Response = resp_val.dyn_into().map_err(|_| ApiError {
            status: 0,
            code: "response".into(),
            message: "Invalid response".into(),
        })?;
        let status = resp.status();
        if status == 202 {
            return Ok(None);
        }
        if !resp.ok() {
            return Err(ApiError {
                status,
                code: "http".into(),
                message: format!("HTTP {status}"),
            });
        }
        let ab = JsFuture::from(resp.array_buffer().map_err(|e| ApiError {
            status: 0,
            code: "body".into(),
            message: format!("{e:?}"),
        })?)
        .await
        .map_err(|e| ApiError {
            status: 0,
            code: "body".into(),
            message: format!("{e:?}"),
        })?;
        let arr = js_sys::Uint8Array::new(&ab);
        let mut buf = vec![0u8; arr.length() as usize];
        arr.copy_to(&mut buf);
        if buf.len() < 12 {
            return Ok(None);
        }
        Ok(Some(buf))
    }

    pub async fn warm_folder_thumbnails(
        &self,
        folder_id: &str,
        limit: usize,
    ) -> Result<WarmThumbnailsResult, ApiError> {
        let path = format!("/api/v1/nodes/{folder_id}/warm-thumbnails?limit={limit}");
        self.request_json::<(), WarmThumbnailsResult>("POST", &path, None)
            .await
    }

    #[cfg(not(target_family = "wasm"))]
    pub async fn fetch_thumbnail_bytes(&self, rel_path: &str) -> Result<Option<Vec<u8>>, ApiError> {
        use std::io::Read;
        let base = if self.base_url.is_empty() {
            std::env::var("POCK_SERVER_URL").unwrap_or_else(|_| "https://drive.harrison-lisa.com".into())
        } else {
            self.base_url.clone()
        };
        let url = if rel_path.starts_with("http://") || rel_path.starts_with("https://") {
            rel_path.to_string()
        } else {
            format!("{}{}", base.trim_end_matches('/'), rel_path)
        };
        let token_owned = self.bearer_token.clone();
        spawn_blocking_io(move || {
            let mut req = native_agent().get(&url);
            if let Some(ref tok) = token_owned {
                req = req.set("Authorization", &format!("Bearer {tok}"));
            }
            match req.call() {
                Ok(r) if r.status() == 200 => {
                    let mut buf = Vec::new();
                    let _ = r.into_reader().take(8 * 1024 * 1024).read_to_end(&mut buf);
                    if buf.len() < 12 { Ok(None) } else { Ok(Some(buf)) }
                }
                _ => Ok(None),
            }
        }).await
    }

    #[cfg(not(target_family = "wasm"))]
    pub async fn fetch_text_preview(&self, node_id: &str) -> Result<String, ApiError> {
        self.fetch_text_path(&format!("/api/v1/nodes/{node_id}/content")).await
    }

    #[cfg(not(target_family = "wasm"))]
    pub async fn fetch_text_path(&self, rel_path: &str) -> Result<String, ApiError> {
        let (_st, txt) = self.request_raw::<()>("GET", rel_path, None).await?;
        Ok(txt)
    }

    pub async fn verify_mutual_backup(&self, backup_id: &str) -> Result<MutualBackupVerifyResult, ApiError> {
        let path = format!("/api/v1/backups/{backup_id}/verify");
        self.request_json("POST", &path, Some(&serde_json::json!({}))).await
    }

    pub async fn restore_mutual_backup(&self, backup_id: &str, restore_rel: Option<&str>) -> Result<MutualBackupRestoreResult, ApiError> {
        let path = format!("/api/v1/backups/{backup_id}/restore");
        let body = serde_json::json!({ "restore_rel": restore_rel.unwrap_or("") });
        self.request_json("POST", &path, Some(&body)).await
    }

    pub async fn update_mutual_backup_schedule(&self, backup_id: &str, interval_mins: i64, retention_days: i64) -> Result<BackupScheduleOut, ApiError> {
        let path = format!("/api/v1/backups/{backup_id}/schedule");
        let body = serde_json::json!({ "interval_mins": interval_mins, "retention_days": retention_days });
        self.request_json("PATCH", &path, Some(&body)).await
    }

    pub async fn inspect_user_invite(&self, code: &str) -> Result<UserInviteInspect, ApiError> {
        let path = format!("/api/v1/auth/invites/{code}");
        self.request_json::<(), UserInviteInspect>("GET", &path, None).await
    }

    pub async fn accept_user_invite(&self, code: &str, username: &str, name: &str, password: &str) -> Result<AcceptInviteOut, ApiError> {
        let body = serde_json::json!({
            "code": code,
            "username": username,
            "name": name,
            "password": password,
        });
        self.request_json("POST", "/api/v1/auth/accept-invite", Some(&body)).await
    }

    pub async fn test_mail_provider(&self, to: &str) -> Result<MailTestResult, ApiError> {
        let body = serde_json::json!({ "to": to });
        self.request_json("POST", "/api/v1/federation/mail/test", Some(&body)).await
    }

    pub async fn extension_queue_status(&self) -> Result<ExtensionQueueOut, ApiError> {
        self.request_json::<(), ExtensionQueueOut>("GET", "/api/v1/extensions/queue", None).await
    }

    pub async fn set_auto_index_config(&self, enabled: bool, interval_secs: i64, max_per_tick: i64) -> Result<AutoIndexConfig, ApiError> {
        let body = serde_json::json!({
            "enabled": enabled,
            "interval_secs": interval_secs,
            "max_per_tick": max_per_tick,
        });
        self.request_json("POST", "/api/v1/extensions/auto-index", Some(&body)).await
    }


    pub async fn list_vault_folders(&self) -> Result<Vec<VaultFolderConfig>, ApiError> {
        #[derive(serde::Deserialize)]
        struct Resp { #[serde(default)] items: Vec<VaultFolderConfig> }
        let r: Resp = self.request_json::<(), Resp>("GET", "/api/v1/vaults", None).await?;
        Ok(r.items)
    }

    pub async fn get_vault_folder(&self, folder_id: &str) -> Result<VaultFolderConfig, ApiError> {
        self.request_json::<(), VaultFolderConfig>("GET", &format!("/api/v1/nodes/{folder_id}/vault"), None).await
    }

    pub async fn enable_vault_folder(&self, folder_id: &str, salt_b64: &str, verify_token_b64: &str) -> Result<VaultFolderConfig, ApiError> {
        let body = serde_json::json!({ "salt_b64": salt_b64, "verify_token_b64": verify_token_b64 });
        self.request_json("POST", &format!("/api/v1/nodes/{folder_id}/vault"), Some(&body)).await
    }

    pub async fn delete_vault_folder(&self, folder_id: &str) -> Result<(), ApiError> {
        self.request_empty::<()>("DELETE", &format!("/api/v1/nodes/{folder_id}/vault"), None).await
    }

    pub async fn list_passkeys(&self) -> Result<Vec<PasskeyRecord>, ApiError> {
        #[derive(serde::Deserialize)]
        struct Resp { #[serde(default)] items: Vec<PasskeyRecord> }
        let r: Resp = self.request_json::<(), Resp>("GET", "/api/v1/auth/passkeys", None).await?;
        Ok(r.items)
    }

    pub async fn delete_passkey(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty::<()>("DELETE", &format!("/api/v1/auth/passkeys/{id}"), None).await
    }

    pub async fn list_federated_inbox(&self) -> Result<Vec<FederatedInboxItem>, ApiError> {
        #[derive(serde::Deserialize)]
        struct Resp { #[serde(default)] items: Vec<FederatedInboxItem> }
        let r: Resp = self.request_json::<(), Resp>("GET", "/api/v1/federation/inbox", None).await?;
        Ok(r.items)
    }

    pub async fn mark_federated_inbox_read(&self, id: &str) -> Result<(), ApiError> {
        self.request_empty("POST", &format!("/api/v1/federation/inbox/{id}/read"), Some(&serde_json::json!({}))).await
    }

    pub async fn notify_peer_p2p_drop(&self, peer_server_id: &str, target_handle: &str, code: &str, file_name: &str, file_size: i64) -> Result<(), ApiError> {
        let body = serde_json::json!({
            "peer_server_id": peer_server_id,
            "target_handle": target_handle,
            "code": code,
            "file_name": file_name,
            "file_size": file_size,
        });
        self.request_empty("POST", "/api/v1/p2p/notify-peer", Some(&body)).await
    }

    pub async fn issue_desktop_mount_token(&self, label: &str) -> Result<DesktopMountTokenOut, ApiError> {
        let body = serde_json::json!({ "label": label });
        self.request_json("POST", "/api/v1/mount/token", Some(&body)).await
    }

    #[cfg(target_family = "wasm")]
    pub async fn upload_raw_bytes(&self, parent_id: &str, filename: &str, data: &[u8]) -> Result<serde_json::Value, ApiError> {
        use wasm_bindgen::JsCast;
        use wasm_bindgen_futures::JsFuture;
        use web_sys::{Request, RequestCredentials, RequestInit, Response};
        let window = web_sys::window().ok_or_else(|| ApiError { status: 0, code: "no_window".into(), message: "No browser window".into() })?;
        let url = self.url(&format!("/api/v1/nodes/{parent_id}/files?name={}", encode_uri_component(filename)));
        let opts = RequestInit::new();
        opts.set_method("POST");
        opts.set_credentials(if self.bearer_token.is_some() { RequestCredentials::Omit } else { RequestCredentials::Include });
        let arr = js_sys::Uint8Array::from(data);
        opts.set_body(&arr.buffer());
        let req = Request::new_with_str_and_init(&url, &opts).map_err(|e| ApiError { status: 0, code: "req".into(), message: format!("{e:?}") })?;
        let _ = req.headers().set("Content-Type", "application/octet-stream");
        if let Some(ref tok) = self.bearer_token {
            let _ = req.headers().set("Authorization", &format!("Bearer {tok}"));
        }
        let rv = JsFuture::from(window.fetch_with_request(&req)).await.map_err(|e| ApiError { status: 0, code: "net".into(), message: format!("{e:?}") })?;
        let resp: Response = rv.dyn_into().map_err(|_| ApiError { status: 0, code: "resp".into(), message: "Invalid response".into() })?;
        let st = resp.status();
        let text = JsFuture::from(resp.text().map_err(|e| ApiError { status: st, code: "body".into(), message: format!("{e:?}") })?)
            .await.ok().and_then(|v| v.as_string()).unwrap_or_default();
        if !resp.ok() {
            return Err(ApiError { status: st, code: "http".into(), message: format!("Upload failed ({st}): {text}") });
        }
        serde_json::from_str(&text).map_err(|e| ApiError { status: st, code: "parse".into(), message: e.to_string() })
    }

    #[cfg(not(target_family = "wasm"))]
    pub async fn upload_raw_bytes(&self, parent_id: &str, filename: &str, data: &[u8]) -> Result<serde_json::Value, ApiError> {
        let base = if self.base_url.is_empty() {
            std::env::var("POCK_SERVER_URL").unwrap_or_else(|_| "https://drive.harrison-lisa.com".into())
        } else {
            self.base_url.clone()
        };
        let url = format!("{}/api/v1/nodes/{parent_id}/files?name={}", base.trim_end_matches('/'), encode_uri_component(filename));
        let token_owned = self.bearer_token.clone();
        let payload = data.to_vec();
        spawn_blocking_io(move || {
            let mut req = native_agent().post(&url).set("Content-Type", "application/octet-stream");
            if let Some(ref tok) = token_owned {
                req = req.set("Authorization", &format!("Bearer {tok}"));
            }
            let resp = req.send_bytes(&payload).map_err(|e| ApiError { status: 0, code: "net".into(), message: e.to_string() })?;
            let st = resp.status();
            let text = resp.into_string().unwrap_or_default();
            serde_json::from_str(&text).map_err(|e| ApiError { status: st, code: "parse".into(), message: e.to_string() })
        }).await
    }


    pub async fn admin_create_user(
        &self,
        username: &str,
        name: &str,
        email: &str,
        password: &str,
        base_role: &str,
    ) -> Result<User, ApiError> {
        let body = serde_json::json!({
            "username": username,
            "name": name,
            "email": email,
            "password": password,
            "base_role": base_role,
        });
        self.request_json("POST", "/api/v1/admin/invites", Some(&body)).await
    }

    pub async fn admin_update_user_role(&self, user_id: &str, base_role: &str) -> Result<User, ApiError> {
        let body = serde_json::json!({ "base_role": base_role });
        self.request_json("PATCH", &format!("/api/v1/admin/users/{user_id}"), Some(&body)).await
    }

    pub async fn admin_update_user_caps(&self, user_id: &str, caps: serde_json::Value) -> Result<User, ApiError> {
        let body = serde_json::json!({ "capabilities": caps });
        self.request_json("PATCH", &format!("/api/v1/admin/users/{user_id}"), Some(&body)).await
    }

    pub async fn admin_set_user_password(&self, user_id: &str, password: &str) -> Result<(), ApiError> {
        let body = serde_json::json!({ "password": password });
        self.request_empty("POST", &format!("/api/v1/admin/users/{user_id}/password"), Some(&body)).await
    }

    pub async fn admin_set_user_disabled(&self, user_id: &str, disabled: bool) -> Result<(), ApiError> {
        let body = serde_json::json!({ "disabled": disabled });
        self.request_empty("POST", &format!("/api/v1/admin/users/{user_id}/disabled"), Some(&body)).await
    }

    pub async fn admin_revoke_user(&self, user_id: &str) -> Result<(), ApiError> {
        let body = serde_json::json!({ "reason": "Revoked by admin" });
        self.request_empty("POST", &format!("/api/v1/admin/users/{user_id}/revoke"), Some(&body)).await
    }

    pub async fn admin_delete_user(&self, user_id: &str) -> Result<(), ApiError> {
        self.request_empty::<()>("DELETE", &format!("/api/v1/admin/users/{user_id}"), None).await
    }


    pub async fn photos(&self, kind: &str, limit: usize) -> Result<Page<DriveNode>, ApiError> {
        let mut path = format!("/api/v1/photos?limit={limit}");
        if !kind.is_empty() && kind != "all" {
            path.push_str("&kind=");
            path.push_str(kind);
        }
        self.request_json::<(), Page<DriveNode>>("GET", &path, None).await
    }

    pub async fn storage_insights(&self) -> Result<StorageInsightsOut, ApiError> {
        self.request_json::<(), StorageInsightsOut>("GET", "/api/v1/storage/insights", None).await
    }

    pub async fn storage_dedupe(&self, node_ids: Vec<String>) -> Result<serde_json::Value, ApiError> {
        let body = serde_json::json!({ "node_ids": node_ids });
        self.request_json("POST", "/api/v1/storage/dedupe", Some(&body)).await
    }

    pub async fn admin_list_backups(&self) -> Result<AdminBackupsOut, ApiError> {
        self.request_json::<(), AdminBackupsOut>("GET", "/api/v1/admin/backups", None).await
    }

    pub async fn admin_update_backup_config(&self, cfg: &BackupConfig) -> Result<serde_json::Value, ApiError> {
        self.request_json("POST", "/api/v1/admin/backups/config", Some(cfg)).await
    }

    pub async fn admin_run_backup(&self) -> Result<AdminBackupsOut, ApiError> {
        let body = serde_json::json!({});
        self.request_json("POST", "/api/v1/admin/backups/run", Some(&body)).await
    }


    pub async fn system_update_check(&self, force: bool) -> Result<SystemUpdateStatus, ApiError> {
        let path = if force {
            "/api/v1/system/update?force=1"
        } else {
            "/api/v1/system/update"
        };
        self.request_json::<(), SystemUpdateStatus>("GET", path, None).await
    }

    pub async fn system_update_set_config(&self, cfg: &SystemUpdateConfigIn) -> Result<SystemUpdateStatus, ApiError> {
        self.request_json("PUT", "/api/v1/system/update/config", Some(cfg)).await
    }

    pub async fn system_update_apply(&self) -> Result<SystemUpdateApplyOut, ApiError> {
        let body = serde_json::json!({});
        self.request_json("POST", "/api/v1/system/update", Some(&body)).await
    }
}
