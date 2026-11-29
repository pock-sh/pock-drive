use pock_ui::IconName;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SettingsTab {
    Account,
    Appearance,
    Extensions,
    Plugins,
    Federation,
    Mounts,
    Storage,
    Tokens,
    Admin,
    Workers,
}

impl SettingsTab {
    pub fn tabs(is_admin: bool) -> Vec<SettingsTab> {
        let mut v = vec![Self::Account, Self::Appearance, Self::Extensions, Self::Plugins, Self::Federation, Self::Mounts, Self::Storage, Self::Tokens];
        if is_admin {
            v.push(Self::Admin);
            v.push(Self::Workers);
        }
        v
    }

    pub fn label(self) -> &'static str {
        match self {
            Self::Account => "Account",
            Self::Appearance => "Appearance",
            Self::Extensions => "Extensions",
            Self::Plugins => "Plugins",
            Self::Federation => "Federation",
            Self::Mounts => "Mounts & Sync",
            Self::Storage => "Storage & Backups",
            Self::Tokens => "Tokens",
            Self::Admin => "Admin",
            Self::Workers => "Workers",
        }
    }

    pub fn icon(self) -> IconName {
        match self {
            Self::Account => IconName::User,
            Self::Appearance => IconName::Palette,
            Self::Extensions => IconName::Layers,
            Self::Plugins => IconName::Sparkles,
            Self::Federation => IconName::Cloud,
            Self::Mounts => IconName::HardDrive,
            Self::Storage => IconName::Database,
            Self::Tokens => IconName::Link,
            Self::Admin => IconName::Sliders,
            Self::Workers => IconName::Activity,
        }
    }

    pub fn slug(self) -> &'static str {
        match self {
            Self::Account => "account",
            Self::Appearance => "appearance",
            Self::Extensions => "extensions",
            Self::Plugins => "plugins",
            Self::Federation => "federation",
            Self::Mounts => "mounts",
            Self::Storage => "storage",
            Self::Tokens => "tokens",
            Self::Admin => "admin",
            Self::Workers => "workers",
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Route {
    Drive { folder_id: Option<String> },
    Photos,
    Recent,
    Shared,
    Trash,
    Search { query: String, tag: Option<String> },
    Tags,
    Transfers,
    Activity,
    Settings { tab: SettingsTab },
    PublicShare { token: String },
    AcceptInvite { code: String },
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum NavTab {
    Drive,
    Photos,
    Recent,
    Shared,
    Search,
    Tags,
    Transfers,
    Activity,
    Trash,
}

impl NavTab {
    pub const PRIMARY: &'static [NavTab] = &[
        Self::Drive,
        Self::Photos,
        Self::Recent,
        Self::Shared,
        Self::Tags,
        Self::Transfers,
        Self::Activity,
        Self::Trash,
    ];

    pub fn slug(self) -> &'static str {
        match self {
            Self::Drive => "drive",
            Self::Photos => "photos",
            Self::Recent => "recent",
            Self::Shared => "shared",
            Self::Search => "search",
            Self::Tags => "tags",
            Self::Transfers => "transfers",
            Self::Activity => "activity",
            Self::Trash => "trash",
        }
    }

    pub fn group_id(self) -> &'static str {
        match self {
            Self::Drive | Self::Photos | Self::Recent | Self::Tags => "library",
            Self::Shared | Self::Transfers | Self::Activity => "connect",
            Self::Trash | Self::Search => "system",
        }
    }

    pub fn group_label(group: &str) -> &'static str {
        match group {
            "library" => "Library",
            "connect" => "Network & Sync",
            _ => "System",
        }
    }

    pub fn label(self) -> &'static str {
        match self {
            Self::Drive => "Files",
            Self::Photos => "Photos",
            Self::Recent => "Recent",
            Self::Shared => "Shared",
            Self::Search => "Search",
            Self::Tags => "Tags",
            Self::Transfers => "Transfers",
            Self::Activity => "Activity",
            Self::Trash => "Trash",
        }
    }

    pub fn icon(self) -> IconName {
        match self {
            Self::Drive => IconName::Folder,
            Self::Photos => IconName::Image,
            Self::Recent => IconName::Sparkles,
            Self::Shared => IconName::Share,
            Self::Search => IconName::Search,
            Self::Tags => IconName::Tag,
            Self::Transfers => IconName::Upload,
            Self::Activity => IconName::Activity,
            Self::Trash => IconName::Trash,
        }
    }

    pub fn default_route(self) -> Route {
        match self {
            Self::Drive => Route::Drive { folder_id: None },
            Self::Photos => Route::Photos,
            Self::Recent => Route::Recent,
            Self::Shared => Route::Shared,
            Self::Search => Route::Search {
                query: String::new(),
                tag: None,
            },
            Self::Tags => Route::Tags,
            Self::Transfers => Route::Transfers,
            Self::Activity => Route::Activity,
            Self::Trash => Route::Trash,
        }
    }
}

impl Route {
    pub fn from_path(path: &str) -> Self {
        let clean = path.split('?').next().unwrap_or("/");
        let trimmed = clean.trim_matches('/');
        if trimmed.is_empty() {
            return Self::Drive { folder_id: None };
        }
        let parts: Vec<&str> = trimmed.split('/').collect();
        match parts[0] {
            "f" if parts.len() >= 2 => Self::Drive {
                folder_id: Some(parts[1].to_string()),
            },
            "s" | "embed" if parts.len() >= 2 => Self::PublicShare {
                token: parts[1].to_string(),
            },
            "invite" if parts.len() >= 2 => Self::AcceptInvite {
                code: parts[1].to_string(),
            },
            "public" => Self::PublicShare {
                token: "public".into(),
            },
            "photos" | "gallery" => Self::Photos,
            "recent" => Self::Recent,
            "shared" => Self::Shared,
            "trash" => Self::Trash,
            "search" => Self::Search {
                query: String::new(),
                tag: None,
            },
            "tags" => Self::Tags,
            "transfers" | "uploads" => Self::Transfers,
            "activity" => Self::Activity,
            "tokens" | "connect" => Self::Settings {
                tab: SettingsTab::Tokens,
            },
            "admin" => Self::Settings {
                tab: SettingsTab::Admin,
            },
            "workers" => Self::Settings {
                tab: SettingsTab::Workers,
            },
            "plugins" => Self::Settings {
                tab: SettingsTab::Plugins,
            },
            "appearance" | "theme" => Self::Settings {
                tab: SettingsTab::Appearance,
            },
            "settings" => {
                let tab = match parts.get(1).copied() {
                    Some("appearance") => SettingsTab::Appearance,
                    Some("extensions") | Some("viewers") => SettingsTab::Extensions,
                    Some("plugins") => SettingsTab::Plugins,
                    Some("federation") | Some("peers") => SettingsTab::Federation,
                    Some("mounts") | Some("sync") => SettingsTab::Mounts,
                    Some("storage") | Some("backups") => SettingsTab::Storage,
                    Some("tokens") | Some("connect") => SettingsTab::Tokens,
                    Some("admin") => SettingsTab::Admin,
                    Some("workers") => SettingsTab::Workers,
                    _ => SettingsTab::Account,
                };
                Self::Settings { tab }
            }
            _ => Self::Drive { folder_id: None },
        }
    }

    pub fn to_path(&self) -> String {
        match self {
            Self::Drive { folder_id: None } => "/".into(),
            Self::Drive {
                folder_id: Some(id),
            } => format!("/f/{id}"),
            Self::Photos => "/photos".into(),
            Self::Recent => "/recent".into(),
            Self::Shared => "/shared".into(),
            Self::Trash => "/trash".into(),
            Self::Search { .. } => "/search".into(),
            Self::Tags => "/tags".into(),
            Self::Transfers => "/transfers".into(),
            Self::Activity => "/activity".into(),
            Self::Settings { tab } => format!("/settings/{}", tab.slug()),
            Self::PublicShare { token } => format!("/s/{token}"),
            Self::AcceptInvite { code } => format!("/invite/{code}"),
        }
    }

    pub fn nav_tab(&self) -> Option<NavTab> {
        match self {
            Self::Drive { .. } => Some(NavTab::Drive),
            Self::Photos => Some(NavTab::Photos),
            Self::Recent => Some(NavTab::Recent),
            Self::Shared => Some(NavTab::Shared),
            Self::Trash => Some(NavTab::Trash),
            Self::Search { .. } => Some(NavTab::Search),
            Self::Tags => Some(NavTab::Tags),
            Self::Transfers => Some(NavTab::Transfers),
            Self::Activity => Some(NavTab::Activity),
            Self::Settings { .. } | Self::PublicShare { .. } | Self::AcceptInvite { .. } => None,
        }
    }
}
