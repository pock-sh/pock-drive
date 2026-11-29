-- SQLite / libSQL baseline schema for Pock Drive (equivalent to Postgres migrations 0001..0113)
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS api_tokens (
    id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    name text NOT NULL,
    token_hash BLOB NOT NULL,
    prefix text NOT NULL,
    read_only INTEGER DEFAULT 0 NOT NULL,
    root_node_id TEXT,
    expires_at TEXT,
    last_used_at TEXT,
    revoked_at TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    kind text DEFAULT 'api' NOT NULL,
    nucleus INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS chunks (
    id INTEGER NOT NULL,
    node_id TEXT NOT NULL,
    version_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL,
    modality text NOT NULL,
    locator TEXT DEFAULT '{}' NOT NULL,
    content text DEFAULT '' NOT NULL,
    tsv TEXT,
    embedding TEXT,
    model_version text,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    tsv_en TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS client_release_artifacts (
    release_id TEXT NOT NULL,
    platform text NOT NULL,
    role text NOT NULL,
    version text NOT NULL,
    file text NOT NULL,
    object_key text NOT NULL,
    size INTEGER NOT NULL,
    sha256 text NOT NULL,
    PRIMARY KEY (release_id, platform, role)
);

CREATE TABLE IF NOT EXISTS client_release_channels (
    channel text NOT NULL,
    release_id TEXT NOT NULL,
    updated_by TEXT,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (channel)
);

CREATE TABLE IF NOT EXISTS client_releases (
    id TEXT NOT NULL,
    channel text NOT NULL,
    version text NOT NULL,
    manifest BLOB NOT NULL,
    key_id text NOT NULL,
    signature BLOB NOT NULL,
    published_at TEXT NOT NULL,
    rollback INTEGER DEFAULT 0 NOT NULL,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS copy_objects (
    object_key text NOT NULL,
    run_id TEXT NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (object_key)
);

CREATE TABLE IF NOT EXISTS copy_requests (
    actor_id TEXT NOT NULL,
    key text NOT NULL,
    request text NOT NULL,
    run_id TEXT NOT NULL,
    result TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    heartbeat_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (actor_id, key)
);

CREATE TABLE IF NOT EXISTS database_commits (
    node_id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    kind text DEFAULT 'commit' NOT NULL,
    operation_id text,
    request_hash text NOT NULL,
    version_id TEXT NOT NULL,
    base_version_id TEXT,
    statements TEXT NOT NULL,
    operations TEXT DEFAULT '{}' NOT NULL,
    how text,
    actor_id TEXT,
    result TEXT,
    result_truncated INTEGER DEFAULT 0 NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (node_id, seq)
);

CREATE TABLE IF NOT EXISTS database_creates (
    scope text NOT NULL,
    operation_id text NOT NULL,
    request_hash text NOT NULL,
    node_id TEXT NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (scope, operation_id)
);

CREATE TABLE IF NOT EXISTS database_inflight (
    id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    kind text NOT NULL,
    state text NOT NULL,
    actor_id TEXT,
    channel text NOT NULL,
    statements TEXT DEFAULT '{}' NOT NULL,
    replica text NOT NULL,
    started_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    heartbeat_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS database_operations (
    id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    kind text NOT NULL,
    actor_id TEXT,
    token_name text,
    channel text NOT NULL,
    statements TEXT DEFAULT '{}' NOT NULL,
    operation_id text,
    outcome text NOT NULL,
    reason text,
    rows_changed INTEGER DEFAULT 0 NOT NULL,
    version_id TEXT,
    attempts INTEGER DEFAULT 0 NOT NULL,
    queue_ms INTEGER DEFAULT 0 NOT NULL,
    duration_ms INTEGER DEFAULT 0 NOT NULL,
    sql_excerpt text,
    at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS database_read_stats (
    node_id TEXT NOT NULL,
    hour TEXT NOT NULL,
    reads INTEGER DEFAULT 0 NOT NULL,
    errors INTEGER DEFAULT 0 NOT NULL,
    duration_ms INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (node_id, hour)
);

CREATE TABLE IF NOT EXISTS database_registered_operations (
    node_id TEXT NOT NULL,
    name text NOT NULL,
    description text DEFAULT '' NOT NULL,
    params TEXT DEFAULT '{}' NOT NULL,
    steps TEXT NOT NULL,
    min_role text DEFAULT 'editor' NOT NULL,
    principals TEXT DEFAULT '[]' NOT NULL,
    updated_by TEXT,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (node_id, name)
);

CREATE TABLE IF NOT EXISTS database_statements (
    node_id TEXT NOT NULL,
    name text NOT NULL,
    sql text NOT NULL,
    description text DEFAULT '' NOT NULL,
    params TEXT DEFAULT '{}' NOT NULL,
    internal INTEGER DEFAULT 0 NOT NULL,
    updated_by TEXT,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (node_id, name)
);

CREATE TABLE IF NOT EXISTS databases (
    node_id TEXT NOT NULL,
    seq INTEGER DEFAULT 0 NOT NULL,
    protected INTEGER DEFAULT 0 NOT NULL,
    editors_edit_rows INTEGER DEFAULT 0 NOT NULL,
    registry_seq INTEGER DEFAULT 0 NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (node_id)
);

CREATE TABLE IF NOT EXISTS dav_locks (
    token TEXT NOT NULL,
    node_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    exclusive INTEGER DEFAULT 1 NOT NULL,
    deep INTEGER DEFAULT 0 NOT NULL,
    owner text DEFAULT '' NOT NULL,
    expires_at TEXT NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (token)
);

CREATE TABLE IF NOT EXISTS deferred_folders (
    folder_id TEXT NOT NULL,
    quiet_until TEXT NOT NULL,
    waiting_since TEXT,
    PRIMARY KEY (folder_id)
);

CREATE TABLE IF NOT EXISTS derivatives (
    version_id TEXT NOT NULL,
    kind text NOT NULL,
    object_key text NOT NULL,
    mime text NOT NULL,
    size INTEGER NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (version_id, kind)
);

CREATE TABLE IF NOT EXISTS dev_access (
    email text NOT NULL,
    name text NOT NULL,
    is_staff INTEGER NOT NULL,
    expires_at TEXT,
    reason text DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (email)
);

CREATE TABLE IF NOT EXISTS device_links (
    id TEXT NOT NULL,
    device_code_hash BLOB NOT NULL,
    user_code text NOT NULL,
    client text NOT NULL,
    machine text NOT NULL,
    app_version text DEFAULT '' NOT NULL,
    ip text DEFAULT '' NOT NULL,
    status text DEFAULT 'pending' NOT NULL,
    user_id TEXT,
    read_only INTEGER DEFAULT 0 NOT NULL,
    device_id TEXT,
    expires_at TEXT NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    platform text DEFAULT '' NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS devices (
    id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    token_id TEXT NOT NULL,
    client text NOT NULL,
    machine text NOT NULL,
    app_version text DEFAULT '' NOT NULL,
    state text DEFAULT 'linked' NOT NULL,
    mount_path text DEFAULT '' NOT NULL,
    error_code text DEFAULT '' NOT NULL,
    last_heartbeat_at TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    revoked_at TEXT,
    platform text DEFAULT '' NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS events (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    id TEXT NOT NULL,
    type text NOT NULL,
    routine INTEGER DEFAULT 0 NOT NULL,
    actor_id TEXT,
    actor_kind text NOT NULL,
    link_id TEXT,
    channel text NOT NULL,
    node_id TEXT,
    data TEXT DEFAULT '{}' NOT NULL,
    client TEXT DEFAULT '{}' NOT NULL,
    at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);

CREATE TABLE IF NOT EXISTS folder_policies (
    node_id TEXT NOT NULL,
    retention_days INTEGER,
    quota_bytes INTEGER,
    updated_by TEXT,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    indexing text,
    archive_after_days INTEGER,
    deep_archive_after_days INTEGER,
    PRIMARY KEY (node_id)
);

CREATE TABLE IF NOT EXISTS generated_refs (
    id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    rel_path text NOT NULL,
    last_size INTEGER,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS grants (
    id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    principal_type text NOT NULL,
    principal_id TEXT,
    role text NOT NULL,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    expires_at TEXT,
    reviewed_at TEXT,
    reviewed_by TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS group_members (
    group_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    PRIMARY KEY (group_id, user_id)
);

CREATE TABLE IF NOT EXISTS groups (
    id TEXT NOT NULL,
    name text NOT NULL,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS incidents (
    id TEXT NOT NULL,
    actor_id TEXT NOT NULL,
    rules TEXT NOT NULL,
    status text DEFAULT 'open' NOT NULL,
    window_start TEXT NOT NULL,
    window_end TEXT NOT NULL,
    counts TEXT DEFAULT '{}' NOT NULL,
    samples TEXT DEFAULT '[]' NOT NULL,
    paused INTEGER DEFAULT 0 NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    resolved_at TEXT,
    resolved_by TEXT,
    resolution text,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS jobs (
    id INTEGER NOT NULL,
    kind text NOT NULL,
    payload TEXT NOT NULL,
    status text DEFAULT 'queued' NOT NULL,
    attempts INTEGER DEFAULT 0 NOT NULL,
    max_attempts INTEGER DEFAULT 8 NOT NULL,
    run_after TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    locked_by text,
    locked_at TEXT,
    last_error text,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    finished_at TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS legal_holds (
    id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    reason text NOT NULL,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    released_at TEXT,
    released_by TEXT,
    release_reason text,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS link_upload_session_files (
    version_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    state text DEFAULT 'pending' NOT NULL,
    size INTEGER DEFAULT 0 NOT NULL,
    at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (version_id)
);

CREATE TABLE IF NOT EXISTS link_upload_sessions (
    id TEXT NOT NULL,
    link_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    visitor text NOT NULL,
    visitor_no INTEGER NOT NULL,
    member_id TEXT,
    given_name text,
    contact_email text,
    place TEXT,
    agent text DEFAULT '' NOT NULL,
    files_started INTEGER DEFAULT 0 NOT NULL,
    files_done INTEGER DEFAULT 0 NOT NULL,
    files_aborted INTEGER DEFAULT 0 NOT NULL,
    bytes_done INTEGER DEFAULT 0 NOT NULL,
    client_claimed_files INTEGER,
    started_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    last_activity_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    last_file_at TEXT,
    finished_at TEXT,
    ended_by text,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS near_duplicates (
    a TEXT NOT NULL,
    b TEXT NOT NULL,
    similarity REAL NOT NULL,
    PRIMARY KEY (a, b)
);

CREATE TABLE IF NOT EXISTS node_locations (
    node_id TEXT NOT NULL,
    source text NOT NULL,
    lat REAL NOT NULL,
    lon REAL NOT NULL,
    alt REAL,
    label text,
    read_from text,
    version_id TEXT,
    set_by TEXT,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    heading REAL,
    scale REAL,
    anchor text,
    PRIMARY KEY (node_id, source)
);

CREATE TABLE IF NOT EXISTS node_paths (
    ancestor_id TEXT NOT NULL,
    descendant_id TEXT NOT NULL,
    depth INTEGER NOT NULL,
    PRIMARY KEY (ancestor_id, descendant_id)
);

CREATE TABLE IF NOT EXISTS nodes (
    id TEXT NOT NULL,
    parent_id TEXT,
    kind text NOT NULL,
    name text NOT NULL,
    restricted INTEGER DEFAULT 0 NOT NULL,
    current_version_id TEXT,
    size INTEGER DEFAULT 0 NOT NULL,
    mime text DEFAULT '' NOT NULL,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    trashed_at TEXT,
    trashed_by TEXT,
    trashed_root INTEGER DEFAULT 0 NOT NULL,
    target_id TEXT,
    cover_id TEXT,
    cover_mime text,
    auto_thumbnail INTEGER DEFAULT 1 NOT NULL,
    target_uri text,
    target_folder INTEGER,
    managed_by_user_id TEXT,
    managed_by_token_id TEXT,
    managed_at TEXT,
    read_at TEXT,
    sealed_at TEXT,
    sealed_by TEXT,
    managed_tree_by TEXT,
    managed_tree_at TEXT,
    managed_tree_message text,
    modified_at TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS notification_items (
    notification_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    node_id TEXT,
    at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (notification_id, event_id)
);

CREATE TABLE IF NOT EXISTS notification_prefs (
    user_id TEXT NOT NULL,
    tz text,
    quiet_from TEXT,
    quiet_to TEXT,
    matrix TEXT DEFAULT '{}' NOT NULL,
    addresses TEXT DEFAULT '{}' NOT NULL,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (user_id)
);

CREATE TABLE IF NOT EXISTS notification_queue (
    id INTEGER NOT NULL,
    kind text NOT NULL,
    event_id TEXT,
    recipients TEXT,
    actor_id TEXT,
    link_id TEXT,
    node_id TEXT,
    session_id TEXT,
    payload TEXT DEFAULT '{}' NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS notification_subscriptions (
    id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    kind text NOT NULL,
    link_id TEXT,
    node_id TEXT,
    subtree INTEGER DEFAULT 0 NOT NULL,
    level text DEFAULT 'all' NOT NULL,
    delivery text DEFAULT 'instant' NOT NULL,
    muted_until TEXT,
    added_by TEXT,
    reason text NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS notifications (
    id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    kind text NOT NULL,
    group_key text NOT NULL,
    node_id TEXT,
    link_id TEXT,
    session_id TEXT,
    actor_kind text NOT NULL,
    actor_id TEXT,
    payload TEXT DEFAULT '{}' NOT NULL,
    item_count INTEGER DEFAULT 0 NOT NULL,
    total_bytes INTEGER DEFAULT 0 NOT NULL,
    stage text DEFAULT 'open' NOT NULL,
    reason text NOT NULL,
    subscription_id TEXT,
    count_at_read INTEGER,
    muted INTEGER DEFAULT 0 NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    first_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    last_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    seen_at TEXT,
    read_at TEXT,
    archived_at TEXT,
    snooze_until TEXT,
    settled_at TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS object_tier_checks (
    id INTEGER NOT NULL,
    object_key text NOT NULL,
    noted_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS object_tiers (
    object_key text NOT NULL,
    tier text NOT NULL,
    reason text NOT NULL,
    set_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    set_by TEXT,
    confirmed_class text,
    confirmed_at TEXT,
    restore_status text,
    restore_requested_at TEXT,
    restore_requested_by TEXT,
    restore_expires_at TEXT,
    restore_days INTEGER,
    restore_speed text,
    attempted_at TEXT,
    settled INTEGER DEFAULT 0 NOT NULL,
    release_after TEXT,
    PRIMARY KEY (object_key)
);

CREATE TABLE IF NOT EXISTS outbox_cursors (
    name text NOT NULL,
    seq INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (name)
);

CREATE TABLE IF NOT EXISTS pins (
    user_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    "position" INTEGER NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (user_id, node_id)
);

CREATE TABLE IF NOT EXISTS purged_grants (
    root_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    principal_type text NOT NULL,
    principal_id TEXT,
    purged_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    ancestors TEXT
);

CREATE TABLE IF NOT EXISTS recent_visit_prefs (
    user_id TEXT NOT NULL,
    seeded_at TEXT,
    paused INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (user_id)
);

CREATE TABLE IF NOT EXISTS recent_visits (
    user_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    visited_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    visits INTEGER DEFAULT 1 NOT NULL,
    score REAL DEFAULT 1 NOT NULL,
    scored_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (user_id, node_id)
);

CREATE TABLE IF NOT EXISTS saved_search_pins (
    user_id TEXT NOT NULL,
    search_id TEXT NOT NULL,
    "position" INTEGER NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (user_id, search_id)
);

CREATE TABLE IF NOT EXISTS saved_search_shares (
    search_id TEXT NOT NULL,
    principal_type text NOT NULL,
    principal_id TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);

CREATE TABLE IF NOT EXISTS saved_searches (
    id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    name text NOT NULL,
    q text DEFAULT '' NOT NULL,
    types TEXT DEFAULT '{}' NOT NULL,
    modified_within_days INTEGER,
    owner_me INTEGER DEFAULT 0 NOT NULL,
    owner_id TEXT,
    folder_id TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    tags TEXT DEFAULT '{}' NOT NULL,
    columns TEXT DEFAULT '{}' NOT NULL,
    group_by text DEFAULT '' NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS script_automation_bindings (
    binding_id TEXT NOT NULL,
    last_started_at TEXT,
    window_start TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    window_runs INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (binding_id)
);

CREATE TABLE IF NOT EXISTS script_binding_reach (
    binding_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    PRIMARY KEY (binding_id, node_id)
);

CREATE TABLE IF NOT EXISTS script_bindings (
    id TEXT NOT NULL,
    script_id TEXT NOT NULL,
    anchor_id TEXT NOT NULL,
    version_id TEXT,
    grant_id TEXT,
    state text DEFAULT 'on' NOT NULL,
    state_reason text,
    state_by TEXT,
    state_at TEXT,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    bound_with_override INTEGER DEFAULT 0 NOT NULL,
    paused_reason_code text,
    confirmed_by TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS script_bundles (
    id TEXT NOT NULL,
    sha256 text NOT NULL,
    repo text NOT NULL,
    tag text,
    commit_sha text,
    version text,
    release TEXT,
    files TEXT NOT NULL,
    size INTEGER NOT NULL,
    content BLOB NOT NULL,
    origin text DEFAULT 'upload' NOT NULL,
    uploaded_by TEXT,
    uploaded_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS script_chains (
    id TEXT NOT NULL,
    root_kind text NOT NULL,
    root_run_id TEXT,
    person_id TEXT,
    event_id INTEGER,
    runs INTEGER DEFAULT 0 NOT NULL,
    writes INTEGER DEFAULT 0 NOT NULL,
    run_ms INTEGER DEFAULT 0 NOT NULL,
    max_depth INTEGER DEFAULT 0 NOT NULL,
    limited text,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS script_deliveries (
    id TEXT NOT NULL,
    subscription_id TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    event_id INTEGER,
    event_seq INTEGER,
    tick_at TEXT,
    missed_ticks INTEGER DEFAULT 0 NOT NULL,
    chain_id TEXT,
    depth INTEGER DEFAULT 0 NOT NULL,
    state text DEFAULT 'queued' NOT NULL,
    reason text,
    attempts INTEGER DEFAULT 0 NOT NULL,
    next_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    lease_owner text,
    lease_until TEXT,
    last_run_id TEXT,
    last_error TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    finished_at TEXT,
    over_runs INTEGER DEFAULT 0 NOT NULL,
    version_id TEXT,
    filter TEXT,
    lineage TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS script_event_lineage (
    event_seq INTEGER NOT NULL,
    run_id TEXT NOT NULL,
    lineage TEXT NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (event_seq)
);

CREATE TABLE IF NOT EXISTS script_event_namespaces (
    namespace text NOT NULL,
    source text NOT NULL,
    claimed_by TEXT,
    claimed_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (namespace)
);

CREATE TABLE IF NOT EXISTS script_grants (
    version_id TEXT NOT NULL,
    right_name text NOT NULL,
    scope text NOT NULL,
    granted_by TEXT,
    granted_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    only_values TEXT DEFAULT '{}' NOT NULL,
    PRIMARY KEY (version_id, right_name, scope)
);

CREATE TABLE IF NOT EXISTS script_runs (
    id TEXT NOT NULL,
    script_id TEXT NOT NULL,
    version_id TEXT NOT NULL,
    binding_id TEXT,
    release_id TEXT,
    trigger text NOT NULL,
    dry_run INTEGER DEFAULT 0 NOT NULL,
    wizard_run_id TEXT,
    step_id text,
    entry text NOT NULL,
    folder_id TEXT,
    key text NOT NULL,
    caller_id TEXT,
    on_behalf_of TEXT,
    depth INTEGER DEFAULT 0 NOT NULL,
    request_id text,
    state text NOT NULL,
    attempts INTEGER DEFAULT 0 NOT NULL,
    input TEXT,
    input_sha256 text,
    result TEXT,
    result_private INTEGER DEFAULT 0 NOT NULL,
    revealed TEXT DEFAULT '[]' NOT NULL,
    error TEXT,
    log TEXT DEFAULT '[]' NOT NULL,
    log_dropped INTEGER DEFAULT 0 NOT NULL,
    calls TEXT DEFAULT '[]' NOT NULL,
    writes TEXT DEFAULT '[]' NOT NULL,
    counts TEXT DEFAULT '{}' NOT NULL,
    peak_rss_kib INTEGER,
    duration_ms INTEGER,
    change_set_id TEXT,
    lease_owner text,
    lease_until TEXT,
    queued_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    started_at TEXT,
    finished_at TEXT,
    chain_id TEXT,
    parent_run_id TEXT,
    cause_event_id INTEGER,
    delivery_id TEXT,
    plan TEXT,
    lineage TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS script_store (
    binding_id TEXT NOT NULL,
    key text NOT NULL,
    value TEXT NOT NULL,
    size INTEGER NOT NULL,
    updated_by_run TEXT,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    beyond INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (binding_id, key)
);

CREATE TABLE IF NOT EXISTS script_subscriptions (
    id TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    version_id TEXT NOT NULL,
    kind text NOT NULL,
    name text NOT NULL,
    event_type text,
    filter TEXT DEFAULT '{}' NOT NULL,
    reentrant INTEGER DEFAULT 0 NOT NULL,
    cron text,
    tz text,
    next_at TEXT,
    missed_ticks INTEGER DEFAULT 0 NOT NULL,
    skipped_self INTEGER DEFAULT 0 NOT NULL,
    skipped_paused INTEGER DEFAULT 0 NOT NULL,
    dropped INTEGER DEFAULT 0 NOT NULL,
    fell_behind_at TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    max_repeats INTEGER DEFAULT 1 NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS script_versions (
    id TEXT NOT NULL,
    script_id TEXT NOT NULL,
    bundle_id TEXT NOT NULL,
    sha256 text NOT NULL,
    source text NOT NULL,
    declaration TEXT,
    problems TEXT,
    state text NOT NULL,
    fetched_by TEXT,
    fetched_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    decided_by TEXT,
    decided_at TEXT,
    note text,
    group_refs TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS scripts (
    id TEXT NOT NULL,
    source text NOT NULL,
    path text NOT NULL,
    principal_id TEXT NOT NULL,
    owner_id TEXT,
    approved_version_id TEXT,
    revoked_at TEXT,
    revoked_by TEXT,
    revoke_reason text,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS sessions (
    id_hash BLOB NOT NULL,
    user_id TEXT NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    expires_at TEXT NOT NULL,
    user_agent text DEFAULT '' NOT NULL,
    ip text DEFAULT '' NOT NULL,
    PRIMARY KEY (id_hash)
);

CREATE TABLE IF NOT EXISTS settings (
    key text NOT NULL,
    value TEXT NOT NULL,
    updated_by TEXT,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (key)
);

CREATE TABLE IF NOT EXISTS share_links (
    id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    token_hash BLOB NOT NULL,
    mode text NOT NULL,
    password_hash text,
    expires_at TEXT,
    max_uses INTEGER,
    uses INTEGER DEFAULT 0 NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    revoked_at TEXT,
    revoked_by TEXT,
    token_enc BLOB,
    reviewed_at TEXT,
    reviewed_by TEXT,
    slug text,
    message text,
    label text,
    custom_host text,
    theme_json text,
    host_rel text,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS tag_rules (
    prefix text NOT NULL,
    write text DEFAULT 'anyone' NOT NULL,
    service_id TEXT,
    single INTEGER DEFAULT 0 NOT NULL,
    description text DEFAULT '' NOT NULL,
    updated_by TEXT,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (prefix)
);

CREATE TABLE IF NOT EXISTS tags (
    node_id TEXT NOT NULL,
    name text NOT NULL,
    value text DEFAULT '' NOT NULL,
    value_key text DEFAULT '' NOT NULL,
    num REAL,
    set_by TEXT,
    token_id TEXT,
    channel text NOT NULL,
    source text NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (node_id, name, value_key)
);

CREATE TABLE IF NOT EXISTS transform_bindings (
    id TEXT NOT NULL,
    anchor_id TEXT NOT NULL,
    pattern text NOT NULL,
    selector_regex text NOT NULL,
    transform_id TEXT NOT NULL,
    folder_name text NOT NULL,
    params TEXT DEFAULT '{}' NOT NULL,
    build TEXT DEFAULT '["on_read"]' NOT NULL,
    settings TEXT DEFAULT '{}' NOT NULL,
    on_miss text DEFAULT 'wait' NOT NULL,
    wait_seconds INTEGER DEFAULT 30 NOT NULL,
    keep_days INTEGER,
    outputs_public INTEGER DEFAULT 0 NOT NULL,
    never_archive INTEGER DEFAULT 0 NOT NULL,
    labels TEXT DEFAULT '{}' NOT NULL,
    state text DEFAULT 'on' NOT NULL,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    write_back TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS transforms (
    id TEXT NOT NULL,
    name text NOT NULL,
    graph TEXT NOT NULL,
    input_regexes TEXT NOT NULL,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS transform_built_folders (
    item_id TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    concrete_name text NOT NULL,
    PRIMARY KEY (item_id, binding_id, concrete_name)
);

CREATE TABLE IF NOT EXISTS transform_eager_backoff (
    binding_id TEXT NOT NULL,
    kinds TEXT NOT NULL,
    seconds INTEGER NOT NULL,
    retry_at TEXT NOT NULL,
    PRIMARY KEY (binding_id)
);

CREATE TABLE IF NOT EXISTS transform_eager_changes (
    parent_id TEXT,
    name text NOT NULL,
    directory INTEGER NOT NULL,
    node_id TEXT NOT NULL,
    subtree INTEGER DEFAULT 0 NOT NULL,
    changed_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);

CREATE TABLE IF NOT EXISTS transform_eager_items (
    binding_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    due_at TEXT NOT NULL,
    dispatched_all INTEGER DEFAULT 0 NOT NULL,
    after_key text DEFAULT '' NOT NULL,
    waiting TEXT DEFAULT '{}' NOT NULL,
    retry_seconds INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (binding_id, item_id)
);

CREATE TABLE IF NOT EXISTS transform_eager_scans (
    binding_id TEXT NOT NULL,
    PRIMARY KEY (binding_id)
);

CREATE TABLE IF NOT EXISTS transform_failures (
    key text NOT NULL,
    step_id text NOT NULL,
    error text NOT NULL,
    failed_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    retry_after TEXT NOT NULL,
    PRIMARY KEY (key)
);

CREATE TABLE IF NOT EXISTS transform_freeze_keys (
    freeze_id TEXT NOT NULL,
    key text NOT NULL,
    PRIMARY KEY (key, freeze_id)
);

CREATE TABLE IF NOT EXISTS transform_freeze_reach (
    freeze_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    via TEXT NOT NULL,
    PRIMARY KEY (freeze_id, node_id, via)
);

CREATE TABLE IF NOT EXISTS transform_freeze_rules (
    freeze_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    concrete_name text NOT NULL,
    listed INTEGER NOT NULL,
    sources TEXT NOT NULL,
    snapshot TEXT NOT NULL,
    complete INTEGER DEFAULT 0 NOT NULL,
    failure text,
    pending text,
    checked_at TEXT,
    last_error text,
    attempts INTEGER DEFAULT 0 NOT NULL,
    retry_at TEXT,
    PRIMARY KEY (freeze_id, item_id, binding_id, concrete_name)
);

CREATE TABLE IF NOT EXISTS transform_freeze_sources (
    freeze_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    parent_id TEXT,
    locked INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (freeze_id, node_id)
);

CREATE TABLE IF NOT EXISTS transform_freezes (
    id TEXT NOT NULL,
    folder_id TEXT NOT NULL,
    state text NOT NULL,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    require_sealed INTEGER DEFAULT 1 NOT NULL,
    phase text DEFAULT 'reach' NOT NULL,
    items_after TEXT,
    outputs INTEGER DEFAULT 0 NOT NULL,
    files INTEGER DEFAULT 0 NOT NULL,
    captured_at TEXT,
    next_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    progress INTEGER DEFAULT 0 NOT NULL,
    progress_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    error text,
    failures TEXT,
    final_built INTEGER,
    final_total INTEGER,
    problem text,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS transform_frozen (
    freeze_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    concrete_name text NOT NULL,
    rel_path text NOT NULL,
    id TEXT NOT NULL,
    parent_id TEXT NOT NULL,
    kind text NOT NULL,
    result_key text NOT NULL,
    sha256 text,
    run_id TEXT,
    failure text,
    PRIMARY KEY (freeze_id, item_id, binding_id, concrete_name, rel_path)
);

CREATE TABLE IF NOT EXISTS transform_object_deletes (
    sha256 text NOT NULL,
    object_key text NOT NULL,
    attempts INTEGER DEFAULT 0 NOT NULL,
    next_attempt_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (sha256)
);

CREATE TABLE IF NOT EXISTS transform_objects (
    sha256 text NOT NULL,
    object_key text NOT NULL,
    unreferenced_since TEXT,
    thumbnail INTEGER,
    size INTEGER NOT NULL,
    mime text DEFAULT '' NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (sha256)
);

CREATE TABLE IF NOT EXISTS transform_providers (
    id text NOT NULL,
    digest text NOT NULL,
    manifest TEXT NOT NULL,
    seen_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS transform_publication_entries (
    id TEXT NOT NULL,
    freeze_id TEXT NOT NULL,
    path TEXT NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS transform_result_bindings (
    key text NOT NULL,
    binding_id TEXT NOT NULL,
    PRIMARY KEY (key, binding_id)
);

CREATE TABLE IF NOT EXISTS transform_results (
    key text NOT NULL,
    provider_id text NOT NULL,
    digest text NOT NULL,
    outputs TEXT DEFAULT '[]' NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    probe_names TEXT DEFAULT '{}' NOT NULL,
    last_read_at TEXT,
    build_ms INTEGER,
    PRIMARY KEY (key)
);

CREATE TABLE IF NOT EXISTS transform_runs (
    id TEXT NOT NULL,
    binding_id TEXT,
    item_id TEXT,
    key text NOT NULL,
    class text NOT NULL,
    state text DEFAULT 'queued' NOT NULL,
    error text,
    plan TEXT NOT NULL,
    worker text,
    handed_off_at TEXT,
    promoted_at TEXT,
    unserved_since TEXT,
    concrete_folder text,
    eager INTEGER DEFAULT 0 NOT NULL,
    queued_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    started_at TEXT,
    finished_at TEXT,
    started_by TEXT,
    metrics_reported INTEGER DEFAULT 0 NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS transform_step_runs (
    run_id TEXT NOT NULL,
    step_id text NOT NULL,
    key text NOT NULL,
    provider_id text NOT NULL,
    digest text NOT NULL,
    state text NOT NULL,
    started_at TEXT,
    finished_at TEXT,
    cache_hit INTEGER DEFAULT 0 NOT NULL,
    bytes_in INTEGER,
    bytes_out INTEGER,
    error text,
    percent INTEGER,
    PRIMARY KEY (run_id, step_id)
);

CREATE TABLE IF NOT EXISTS transform_workers (
    id text NOT NULL,
    kinds TEXT NOT NULL,
    eager_slots TEXT DEFAULT '{}' NOT NULL,
    providers TEXT NOT NULL,
    started_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    seen_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS transform_writeback_held (
    id TEXT NOT NULL,
    actor_id TEXT NOT NULL,
    binding_id TEXT,
    item_id TEXT NOT NULL,
    folder_name text NOT NULL,
    path text NOT NULL,
    kind text NOT NULL,
    surface text NOT NULL,
    event_id TEXT,
    object_key text,
    size INTEGER DEFAULT 0 NOT NULL,
    sha256 text,
    mime text,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    expires_at TEXT NOT NULL,
    upload_id text,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS transform_writebacks (
    id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    binding_id TEXT,
    item_id TEXT NOT NULL,
    folder_name text NOT NULL,
    path text NOT NULL,
    op text NOT NULL,
    destination text,
    actor_id TEXT,
    token_id TEXT,
    surface text NOT NULL,
    mode text NOT NULL,
    size INTEGER,
    sha256 text,
    mime text,
    object_key text,
    base_sha256 text,
    state text DEFAULT 'new' NOT NULL,
    repeats INTEGER DEFAULT 0 NOT NULL,
    superseded_by TEXT,
    claimed_by TEXT,
    claimed_at TEXT,
    claim_expires_at TEXT,
    resolved_by TEXT,
    resolved_at TEXT,
    note text,
    result TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    last_seen_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    expires_at TEXT NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS users (
    id TEXT NOT NULL,
    subject text NOT NULL,
    workos_id text,
    email text NOT NULL,
    name text DEFAULT '' NOT NULL,
    is_staff INTEGER DEFAULT 0 NOT NULL,
    base_role text NOT NULL,
    capabilities TEXT DEFAULT '{}' NOT NULL,
    disabled_at TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    last_seen_at TEXT,
    writes_paused_at TEXT,
    writes_paused_reason text,
    kind text DEFAULT 'person' NOT NULL,
    description text DEFAULT '' NOT NULL,
    created_by TEXT,
    guard_exempt INTEGER DEFAULT 0 NOT NULL,
    username text,
    password_hash text,
    password_changed_at TEXT,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS version_vectors (
    version_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    embedding TEXT NOT NULL,
    paired INTEGER DEFAULT 0 NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    PRIMARY KEY (version_id)
);

CREATE TABLE IF NOT EXISTS versions (
    id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    number INTEGER NOT NULL,
    object_key text NOT NULL,
    size INTEGER NOT NULL,
    mime text DEFAULT '' NOT NULL,
    sha256 text,
    status text NOT NULL,
    upload_id text,
    created_by TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    ready_at TEXT,
    link_id TEXT,
    part_size INTEGER,
    fingerprint text,
    crc32 INTEGER,
    upload_tags TEXT DEFAULT '{}' NOT NULL,
    immutable_object INTEGER DEFAULT 0 NOT NULL,
    base_version_id TEXT,
    modified_at TEXT,
    claimed_sha256 text,
    checksum_state text,
    processing text,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS webhook_deliveries (
    id TEXT NOT NULL,
    webhook_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    status text NOT NULL,
    attempts INTEGER DEFAULT 0 NOT NULL,
    response_code INTEGER,
    last_error text,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    delivered_at TEXT,
    payload BLOB,
    PRIMARY KEY (id)
);

CREATE TABLE IF NOT EXISTS webhooks (
    id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    url text NOT NULL,
    secret text NOT NULL,
    event_types TEXT NOT NULL,
    include_descendants INTEGER DEFAULT 1 NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
    disabled_at TEXT,
    PRIMARY KEY (id)
);

CREATE UNIQUE INDEX IF NOT EXISTS api_tokens_token_hash_key ON api_tokens (token_hash);
CREATE UNIQUE INDEX IF NOT EXISTS chunks_version_id_ordinal_key ON chunks (version_id, ordinal);
CREATE UNIQUE INDEX IF NOT EXISTS database_commits_node_id_operation_id_key ON database_commits (node_id, operation_id);
CREATE UNIQUE INDEX IF NOT EXISTS device_links_device_code_hash_key ON device_links (device_code_hash);
CREATE UNIQUE INDEX IF NOT EXISTS device_links_user_code_key ON device_links (user_code);
CREATE UNIQUE INDEX IF NOT EXISTS events_id_key ON events (id);
CREATE UNIQUE INDEX IF NOT EXISTS generated_refs_item_id_binding_id_rel_path_key ON generated_refs (item_id, binding_id, rel_path);
CREATE UNIQUE INDEX IF NOT EXISTS notification_items_user_id_event_id_key ON notification_items (user_id, event_id);
CREATE UNIQUE INDEX IF NOT EXISTS script_bindings_script_id_anchor_id_key ON script_bindings (script_id, anchor_id);
CREATE UNIQUE INDEX IF NOT EXISTS script_bundles_sha256_key ON script_bundles (sha256);
CREATE UNIQUE INDEX IF NOT EXISTS script_deliveries_subscription_id_event_id_key ON script_deliveries (subscription_id, event_id);
CREATE UNIQUE INDEX IF NOT EXISTS script_deliveries_subscription_id_tick_at_key ON script_deliveries (subscription_id, tick_at);
CREATE UNIQUE INDEX IF NOT EXISTS script_runs_caller_id_request_id_key ON script_runs (caller_id, request_id);
CREATE UNIQUE INDEX IF NOT EXISTS script_subscriptions_binding_id_kind_name_key ON script_subscriptions (binding_id, kind, name);
CREATE UNIQUE INDEX IF NOT EXISTS script_versions_script_id_bundle_id_key ON script_versions (script_id, bundle_id);
CREATE UNIQUE INDEX IF NOT EXISTS scripts_principal_id_key ON scripts (principal_id);
CREATE UNIQUE INDEX IF NOT EXISTS scripts_source_path_key ON scripts (source, path);
CREATE UNIQUE INDEX IF NOT EXISTS share_links_token_hash_key ON share_links (token_hash);
CREATE UNIQUE INDEX IF NOT EXISTS transform_bindings_anchor_id_pattern_folder_name_key ON transform_bindings (anchor_id, pattern, folder_name);
CREATE UNIQUE INDEX IF NOT EXISTS transform_frozen_id_key ON transform_frozen (id);
CREATE UNIQUE INDEX IF NOT EXISTS transform_writeback_held_object_key_key ON transform_writeback_held (object_key);
CREATE UNIQUE INDEX IF NOT EXISTS transform_writebacks_object_key_key ON transform_writebacks (object_key);
CREATE UNIQUE INDEX IF NOT EXISTS transform_writebacks_seq_key ON transform_writebacks (seq);
CREATE UNIQUE INDEX IF NOT EXISTS transforms_name_key ON transforms (name);
CREATE UNIQUE INDEX IF NOT EXISTS users_subject_key ON users (subject);
CREATE UNIQUE INDEX IF NOT EXISTS users_workos_id_key ON users (workos_id);
CREATE UNIQUE INDEX IF NOT EXISTS versions_node_id_number_key ON versions (node_id, number);
CREATE UNIQUE INDEX IF NOT EXISTS webhook_deliveries_webhook_id_event_id_key ON webhook_deliveries (webhook_id, event_id);
CREATE INDEX IF NOT EXISTS api_tokens_user ON api_tokens (user_id);
CREATE INDEX IF NOT EXISTS chunks_node ON chunks (node_id);
CREATE INDEX IF NOT EXISTS client_release_artifacts_file ON client_release_artifacts (version, file);
CREATE INDEX IF NOT EXISTS client_releases_channel ON client_releases (channel, created_at DESC);
CREATE INDEX IF NOT EXISTS copy_objects_age ON copy_objects (created_at);
CREATE INDEX IF NOT EXISTS copy_objects_run ON copy_objects (run_id);
CREATE INDEX IF NOT EXISTS copy_requests_age ON copy_requests (created_at);
CREATE INDEX IF NOT EXISTS database_commits_result_at ON database_commits (created_at) WHERE (result IS NOT NULL);
CREATE INDEX IF NOT EXISTS database_operations_at ON database_operations (at DESC);
CREATE INDEX IF NOT EXISTS database_operations_node_at ON database_operations (node_id, at DESC);
CREATE INDEX IF NOT EXISTS dav_locks_node ON dav_locks (node_id);
CREATE INDEX IF NOT EXISTS deferred_folders_waiting ON deferred_folders (waiting_since) WHERE (waiting_since IS NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS devices_token ON devices (token_id);
CREATE INDEX IF NOT EXISTS devices_user ON devices (user_id);
CREATE INDEX IF NOT EXISTS events_actor ON events (actor_id, seq DESC);
CREATE INDEX IF NOT EXISTS events_at ON events (at);
CREATE INDEX IF NOT EXISTS events_link ON events (link_id, seq DESC) WHERE (link_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS events_node ON events (node_id, seq DESC);
CREATE INDEX IF NOT EXISTS events_nucleus_mcp ON events (((data ->> 'nucleus_account')), at DESC) WHERE ((data ->> 'via') = 'mcp');
CREATE INDEX IF NOT EXISTS events_significant ON events (seq DESC) WHERE (NOT routine);
CREATE INDEX IF NOT EXISTS generated_refs_binding ON generated_refs (binding_id);
CREATE INDEX IF NOT EXISTS grants_expiring ON grants (expires_at) WHERE (expires_at IS NOT NULL);
CREATE INDEX IF NOT EXISTS grants_principal ON grants (principal_type, principal_id);
CREATE UNIQUE INDEX IF NOT EXISTS grants_unique ON grants (node_id, principal_type, COALESCE(principal_id, '00000000-0000-0000-0000-000000000000'));
CREATE INDEX IF NOT EXISTS group_members_user ON group_members (user_id);
CREATE UNIQUE INDEX IF NOT EXISTS groups_name_lower ON groups (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS incidents_open_actor ON incidents (actor_id) WHERE (status = 'open');
CREATE INDEX IF NOT EXISTS incidents_recent ON incidents (created_at DESC);
CREATE INDEX IF NOT EXISTS jobs_ordinary_ready ON jobs (id) WHERE ((status = 'queued') AND ((payload ->> 'priority') IS DISTINCT FROM 'deferred'));
CREATE INDEX IF NOT EXISTS jobs_ready ON jobs (kind, run_after) WHERE (status = 'queued');
CREATE INDEX IF NOT EXISTS legal_holds_active ON legal_holds (node_id) WHERE (released_at IS NULL);
CREATE INDEX IF NOT EXISTS link_upload_session_files_session ON link_upload_session_files (session_id, at);
CREATE INDEX IF NOT EXISTS link_upload_sessions_link ON link_upload_sessions (link_id, started_at DESC);
CREATE INDEX IF NOT EXISTS link_upload_sessions_open ON link_upload_sessions (last_activity_at) WHERE (finished_at IS NULL);
CREATE INDEX IF NOT EXISTS link_upload_sessions_visitor ON link_upload_sessions (link_id, visitor);
CREATE INDEX IF NOT EXISTS near_duplicates_b ON near_duplicates (b);
CREATE INDEX IF NOT EXISTS node_locations_point ON node_locations (lat, lon);
CREATE INDEX IF NOT EXISTS node_paths_descendant ON node_paths (descendant_id, depth);
CREATE INDEX IF NOT EXISTS nodes_managed ON nodes (managed_by_user_id) WHERE (managed_by_user_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS nodes_managed_tree ON nodes (id) WHERE (managed_tree_by IS NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS nodes_one_root ON nodes (((parent_id IS NULL))) WHERE (parent_id IS NULL);
CREATE INDEX IF NOT EXISTS nodes_parent ON nodes (parent_id) WHERE (trashed_at IS NULL);
CREATE INDEX IF NOT EXISTS nodes_recent ON nodes (updated_at DESC) WHERE ((kind = 'file') AND (trashed_at IS NULL) AND (current_version_id IS NOT NULL));
CREATE INDEX IF NOT EXISTS nodes_sealed ON nodes (id) WHERE (sealed_at IS NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS nodes_sibling_name ON nodes (parent_id, lower(name)) WHERE (trashed_at IS NULL);
CREATE INDEX IF NOT EXISTS nodes_target ON nodes (target_id) WHERE (target_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS nodes_target_uri ON nodes (target_uri ) WHERE (target_uri IS NOT NULL);
CREATE INDEX IF NOT EXISTS nodes_trashed ON nodes (trashed_at) WHERE (trashed_at IS NOT NULL);
CREATE INDEX IF NOT EXISTS nodes_trashed_by ON nodes (trashed_by, trashed_at) WHERE (trashed_root AND (trashed_at IS NOT NULL));
CREATE INDEX IF NOT EXISTS notification_items_recent ON notification_items (notification_id, at DESC);
CREATE INDEX IF NOT EXISTS notification_subscriptions_link ON notification_subscriptions (link_id) WHERE (link_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS notification_subscriptions_node ON notification_subscriptions (node_id) WHERE (node_id IS NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS notification_subscriptions_unique ON notification_subscriptions (user_id, kind, COALESCE(link_id, node_id));
CREATE INDEX IF NOT EXISTS notifications_age ON notifications (last_at);
CREATE INDEX IF NOT EXISTS notifications_done ON notifications (user_id, last_at DESC, id) WHERE (archived_at IS NOT NULL);
CREATE INDEX IF NOT EXISTS notifications_group ON notifications (user_id, kind, group_key) WHERE (read_at IS NULL);
CREATE INDEX IF NOT EXISTS notifications_inbox ON notifications (user_id, last_at DESC, id) WHERE (archived_at IS NULL);
CREATE INDEX IF NOT EXISTS notifications_link_rate ON notifications (user_id, link_id, created_at) WHERE (link_id IS NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS notifications_session ON notifications (user_id, session_id) WHERE (session_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS notifications_snoozed ON notifications (snooze_until) WHERE (snooze_until IS NOT NULL);
CREATE INDEX IF NOT EXISTS notifications_unseen ON notifications (user_id) WHERE ((seen_at IS NULL) AND (archived_at IS NULL));
CREATE INDEX IF NOT EXISTS object_tier_checks_noted ON object_tier_checks (noted_at);
CREATE INDEX IF NOT EXISTS object_tiers_restoring ON object_tiers (restore_status) WHERE (restore_status IS NOT NULL);
CREATE INDEX IF NOT EXISTS object_tiers_unsettled ON object_tiers (attempted_at ) WHERE (NOT settled);
CREATE INDEX IF NOT EXISTS purged_grants_purged_at ON purged_grants (purged_at);
CREATE INDEX IF NOT EXISTS purged_grants_root ON purged_grants (root_id);
CREATE INDEX IF NOT EXISTS recent_visits_node ON recent_visits (node_id);
CREATE INDEX IF NOT EXISTS recent_visits_user ON recent_visits (user_id, visited_at DESC);
CREATE INDEX IF NOT EXISTS saved_search_shares_principal ON saved_search_shares (principal_type, principal_id);
CREATE UNIQUE INDEX IF NOT EXISTS saved_search_shares_unique ON saved_search_shares (search_id, principal_type, COALESCE(principal_id, '00000000-0000-0000-0000-000000000000'));
CREATE INDEX IF NOT EXISTS saved_searches_user ON saved_searches (user_id);
CREATE INDEX IF NOT EXISTS script_binding_reach_node ON script_binding_reach (node_id);
CREATE INDEX IF NOT EXISTS script_bindings_anchor ON script_bindings (anchor_id);
CREATE INDEX IF NOT EXISTS script_chains_created ON script_chains (created_at DESC);
CREATE INDEX IF NOT EXISTS script_chains_limited ON script_chains (created_at DESC) WHERE (limited IS NOT NULL);
CREATE INDEX IF NOT EXISTS script_deliveries_binding ON script_deliveries (binding_id, created_at DESC);
CREATE INDEX IF NOT EXISTS script_deliveries_chain_depth ON script_deliveries (chain_id, depth) WHERE (chain_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS script_deliveries_claim ON script_deliveries (next_at, event_seq) WHERE (state = 'queued');
CREATE INDEX IF NOT EXISTS script_deliveries_dead ON script_deliveries (created_at DESC) WHERE (state = 'dead');
CREATE UNIQUE INDEX IF NOT EXISTS script_deliveries_one_running ON script_deliveries (binding_id) WHERE (state = 'running');
CREATE INDEX IF NOT EXISTS script_deliveries_queued_binding ON script_deliveries (binding_id) WHERE (state = 'queued');
CREATE INDEX IF NOT EXISTS script_event_lineage_created ON script_event_lineage (created_at);
CREATE INDEX IF NOT EXISTS script_runs_binding ON script_runs (binding_id, queued_at DESC);
CREATE INDEX IF NOT EXISTS script_runs_caller_running ON script_runs (caller_id) WHERE (state = 'running');
CREATE INDEX IF NOT EXISTS script_runs_chain ON script_runs (chain_id) WHERE (chain_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS script_runs_delivery ON script_runs (delivery_id) WHERE (delivery_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS script_runs_script ON script_runs (script_id, queued_at DESC);
CREATE INDEX IF NOT EXISTS script_subscriptions_due ON script_subscriptions (next_at) WHERE (kind = 'every');
CREATE INDEX IF NOT EXISTS script_subscriptions_type ON script_subscriptions (event_type) WHERE (kind = 'on');
CREATE INDEX IF NOT EXISTS script_versions_script ON script_versions (script_id, fetched_at DESC);
CREATE INDEX IF NOT EXISTS sessions_user ON sessions (user_id);
CREATE INDEX IF NOT EXISTS share_links_creator ON share_links (created_by);
CREATE INDEX IF NOT EXISTS share_links_node ON share_links (node_id);
CREATE UNIQUE INDEX IF NOT EXISTS share_links_slug ON share_links (lower(slug)) WHERE ((slug IS NOT NULL) AND (revoked_at IS NULL));
CREATE INDEX IF NOT EXISTS tags_name ON tags (name , value_key);
CREATE INDEX IF NOT EXISTS tags_num ON tags (name, num) WHERE (num IS NOT NULL);
CREATE INDEX IF NOT EXISTS tags_value ON tags (value_key) WHERE (value_key <> '');
CREATE INDEX IF NOT EXISTS transform_bindings_transform ON transform_bindings (transform_id);
CREATE INDEX IF NOT EXISTS transform_eager_dispatched ON transform_eager_items (binding_id, item_id) WHERE dispatched_all;
CREATE INDEX IF NOT EXISTS transform_eager_due ON transform_eager_items (due_at, binding_id, item_id);
CREATE INDEX IF NOT EXISTS transform_eager_recent ON transform_runs (binding_id, queued_at) WHERE eager;
CREATE INDEX IF NOT EXISTS transform_freeze_rules_open ON transform_freeze_rules (freeze_id, checked_at ) WHERE (NOT complete);
CREATE INDEX IF NOT EXISTS transform_freeze_sources_node ON transform_freeze_sources (node_id);
CREATE INDEX IF NOT EXISTS transform_freeze_sources_parent ON transform_freeze_sources (parent_id);
CREATE INDEX IF NOT EXISTS transform_freezes_due ON transform_freezes (next_at) WHERE (state = 'building');
CREATE INDEX IF NOT EXISTS transform_freezes_folder ON transform_freezes (folder_id);
CREATE UNIQUE INDEX IF NOT EXISTS transform_freezes_live ON transform_freezes (folder_id) WHERE (state <> 'failed');
CREATE INDEX IF NOT EXISTS transform_frozen_children ON transform_frozen (freeze_id, parent_id);
CREATE INDEX IF NOT EXISTS transform_frozen_sha ON transform_frozen (sha256) WHERE (sha256 IS NOT NULL);
CREATE INDEX IF NOT EXISTS transform_job_run ON jobs (((payload ->> 'run_id'))) WHERE ((payload ->> 'run_id') IS NOT NULL);
CREATE INDEX IF NOT EXISTS transform_object_deletes_due ON transform_object_deletes (next_attempt_at, sha256);
CREATE INDEX IF NOT EXISTS transform_objects_unreferenced ON transform_objects (unreferenced_since, sha256);
CREATE INDEX IF NOT EXISTS transform_publication_entries_freeze ON transform_publication_entries (freeze_id);
CREATE INDEX IF NOT EXISTS transform_result_bindings_binding ON transform_result_bindings (binding_id);
CREATE INDEX IF NOT EXISTS transform_runs_binding ON transform_runs (binding_id);
CREATE INDEX IF NOT EXISTS transform_runs_item ON transform_runs (item_id, queued_at DESC);
CREATE INDEX IF NOT EXISTS transform_runs_queued ON transform_runs (queued_at DESC);
CREATE INDEX IF NOT EXISTS transform_runs_state ON transform_runs (state, queued_at DESC);
CREATE INDEX IF NOT EXISTS transform_runs_unreported ON transform_runs (finished_at) WHERE ((NOT metrics_reported) AND (finished_at IS NOT NULL) AND (started_at IS NOT NULL));
CREATE INDEX IF NOT EXISTS transform_runs_unserved ON transform_runs (id) WHERE (unserved_since IS NOT NULL);
CREATE INDEX IF NOT EXISTS transform_step_runs_key_finished ON transform_step_runs (key, finished_at);
CREATE INDEX IF NOT EXISTS transform_writeback_held_binding ON transform_writeback_held (binding_id, expires_at);
CREATE INDEX IF NOT EXISTS transform_writeback_held_expiry ON transform_writeback_held (expires_at);
CREATE INDEX IF NOT EXISTS transform_writeback_held_path ON transform_writeback_held (actor_id, item_id, lower(folder_name), lower(path));
CREATE INDEX IF NOT EXISTS transform_writebacks_actor ON transform_writebacks (actor_id, created_at);
CREATE INDEX IF NOT EXISTS transform_writebacks_binding ON transform_writebacks (binding_id, seq);
CREATE INDEX IF NOT EXISTS transform_writebacks_claims ON transform_writebacks (claim_expires_at) WHERE (state = 'claimed');
CREATE INDEX IF NOT EXISTS transform_writebacks_expiry ON transform_writebacks (expires_at);
CREATE INDEX IF NOT EXISTS transform_writebacks_item ON transform_writebacks (item_id, seq);
CREATE INDEX IF NOT EXISTS transform_writebacks_same ON transform_writebacks (binding_id, item_id, actor_id, lower(folder_name), lower(path), seq);
CREATE INDEX IF NOT EXISTS transform_writebacks_unbound ON transform_writebacks (id) WHERE (binding_id IS NULL);
CREATE UNIQUE INDEX IF NOT EXISTS users_email_lower ON users (lower(email));
CREATE INDEX IF NOT EXISTS users_services ON users (name) WHERE (kind = 'service');
CREATE UNIQUE INDEX IF NOT EXISTS users_username_lower ON users (lower(username)) WHERE ((username IS NOT NULL) AND (username <> ''));
CREATE INDEX IF NOT EXISTS version_vectors_node ON version_vectors (node_id);
CREATE INDEX IF NOT EXISTS version_vectors_unpaired ON version_vectors (version_id) WHERE (NOT paired);
CREATE INDEX IF NOT EXISTS versions_created_by ON versions (created_by, created_at) WHERE (status = 'ready');
CREATE INDEX IF NOT EXISTS versions_object_key ON versions (object_key);
CREATE INDEX IF NOT EXISTS versions_pending ON versions (created_by, created_at) WHERE (status = 'pending');
CREATE INDEX IF NOT EXISTS versions_sha256 ON versions (sha256) WHERE (sha256 IS NOT NULL);
CREATE INDEX IF NOT EXISTS webhooks_node ON webhooks (node_id) WHERE (disabled_at IS NULL);
CREATE UNIQUE INDEX IF NOT EXISTS events_id_uniq ON events (id);
CREATE TABLE IF NOT EXISTS vault_folders (
    folder_id TEXT PRIMARY KEY,
    salt_b64 TEXT NOT NULL,
    verify_token_b64 TEXT NOT NULL,
    kdf TEXT NOT NULL DEFAULT 'argon2id',
    cipher TEXT NOT NULL DEFAULT 'xchacha20poly1305',
    created_by TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS webauthn_credentials (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    label TEXT NOT NULL,
    cred_id_b64 TEXT NOT NULL UNIQUE,
    pubkey_alg INTEGER NOT NULL,
    pubkey_spki_b64 TEXT NOT NULL,
    sign_count INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT 0,
    last_used_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS webauthn_credentials_user ON webauthn_credentials (user_id);

CREATE TABLE IF NOT EXISTS webauthn_challenges (
    challenge TEXT PRIMARY KEY,
    user_id TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL,
    rp_id TEXT NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS webauthn_challenges_expiry ON webauthn_challenges (expires_at);

INSERT OR IGNORE INTO settings (key, value) VALUES ('archive_after_days', '0'), ('deep_archive_after_days', '0');
CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(content, content='chunks', content_rowid='id');
