use std::collections::{BTreeMap, HashMap, HashSet};

use gpui::SharedString;
use pock_api::{format_bytes, DriveNode};
use pock_ui::{DriveItemMeta, FileKind};
use smallvec::SmallVec;
use web_time::{SystemTime, UNIX_EPOCH};

use crate::views::file_kind_for;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum BrowserSortBy {
    Name,
    Date,
    Size,
    Type,
    Tag,
}

impl BrowserSortBy {
    pub const ALL: [Self; 5] = [Self::Name, Self::Date, Self::Size, Self::Type, Self::Tag];

    pub fn label(self) -> &'static str {
        match self {
            Self::Name => "Name",
            Self::Date => "Date",
            Self::Size => "Size",
            Self::Type => "Type",
            Self::Tag => "Tag",
        }
    }

    pub fn default_asc(self) -> bool {
        match self {
            Self::Name | Self::Type | Self::Tag => true,
            Self::Date | Self::Size => false,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum BrowserGroupBy {
    None,
    Date,
    Tag,
    Type,
    Size,
}

impl BrowserGroupBy {
    pub const ALL: [Self; 5] = [Self::None, Self::Date, Self::Tag, Self::Type, Self::Size];

    pub fn label(self) -> &'static str {
        match self {
            Self::None => "Flat",
            Self::Date => "Date",
            Self::Tag => "Tags",
            Self::Type => "Type",
            Self::Size => "Size",
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum BrowserFilterKind {
    All,
    Folders,
    Video,
    Image,
    Document,
    Model3D,
    Other,
}

impl BrowserFilterKind {
    pub const ALL: [Self; 7] = [
        Self::All,
        Self::Folders,
        Self::Video,
        Self::Image,
        Self::Document,
        Self::Model3D,
        Self::Other,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::All => "All",
            Self::Folders => "Folders",
            Self::Video => "Videos",
            Self::Image => "Images",
            Self::Document => "Docs",
            Self::Model3D => "3D",
            Self::Other => "Other",
        }
    }

    pub fn bit(self) -> u8 {
        match self {
            Self::All => 0,
            Self::Folders => 1 << 0,
            Self::Video => 1 << 1,
            Self::Image => 1 << 2,
            Self::Document => 1 << 3,
            Self::Model3D => 1 << 4,
            Self::Other => 1 << 5,
        }
    }

    pub fn from_file_kind(fk: FileKind) -> Self {
        match fk {
            FileKind::Folder => Self::Folders,
            FileKind::Video => Self::Video,
            FileKind::Image => Self::Image,
            FileKind::Document => Self::Document,
            FileKind::Model3D => Self::Model3D,
            FileKind::ProjectDb | FileKind::Other => Self::Other,
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct BrowserPlanKey {
    pub folder_id: String,
    pub data_rev: u64,
    pub mode: usize, // 0=list, 1=grid
    pub cols: usize,
    pub sort: BrowserSortBy,
    pub sort_asc: bool,
    pub group: BrowserGroupBy,
    pub filter_kind: BrowserFilterKind,
    pub filter_starred: bool,
    pub filter_tag: Option<String>,
    pub find_query: String,
    pub collapsed_rev: u64,
}

#[derive(Clone)]
pub enum VirtualRow {
    Header {
        key: SharedString,
        label: SharedString,
        meta: SharedString,
        collapsed: bool,
        y: f32,
        h: f32,
    },
    GridRow {
        items: SmallVec<[usize; 10]>,
        y: f32,
        h: f32,
    },
    ListRow {
        idx: usize,
        is_first: bool,
        is_last: bool,
        y: f32,
        h: f32,
    },
}

impl VirtualRow {
    #[inline]
    pub fn y(&self) -> f32 {
        match self {
            Self::Header { y, .. } | Self::GridRow { y, .. } | Self::ListRow { y, .. } => *y,
        }
    }

    #[inline]
    pub fn h(&self) -> f32 {
        match self {
            Self::Header { h, .. } | Self::GridRow { h, .. } | Self::ListRow { h, .. } => *h,
        }
    }
}

#[derive(Clone)]
pub struct FolderDisplayPlan {
    pub key: BrowserPlanKey,
    pub rows: Vec<VirtualRow>,
    pub total_height: f32,
    pub matched_count: usize,
    pub total_count: usize,
    pub available_kinds_mask: u8,
    pub top_tags: Vec<(SharedString, usize)>,
    /// Ordered list of (item_idx, row_y) for Cmd+F match stepping / scroll-to-match.
    pub match_targets: Vec<(usize, f32)>,
}

/// Howard Hinnant's civil-from-days / days-from-civil (UTC days since 1970-01-01).
fn days_from_civil(y: i32, m: u32, d: u32) -> i64 {
    let y = y as i64 - if m <= 2 { 1 } else { 0 };
    let era = if y >= 0 { y } else { y - 399 } / 400;
    let yoe = (y - era * 400) as u64;
    let m = m as u64;
    let d = d as u64;
    let doy = (153 * (if m > 2 { m - 3 } else { m + 9 }) + 2) / 5 + d - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    era * 146097 + doe as i64 - 719468
}

fn today_epoch_days() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| (d.as_secs() / 86_400) as i64)
        .unwrap_or(20_400)
}

fn parse_ymd(ts: &str) -> Option<(i32, u32, u32)> {
    if ts.len() < 10 {
        return None;
    }
    let y: i32 = ts[0..4].parse().ok()?;
    let m: u32 = ts[5..7].parse().ok()?;
    let d: u32 = ts[8..10].parse().ok()?;
    if !(1..=12).contains(&m) || !(1..=31).contains(&d) {
        return None;
    }
    Some((y, m, d))
}

fn month_name(m: u32) -> &'static str {
    match m {
        1 => "January",
        2 => "February",
        3 => "March",
        4 => "April",
        5 => "May",
        6 => "June",
        7 => "July",
        8 => "August",
        9 => "September",
        10 => "October",
        11 => "November",
        12 => "December",
        _ => "Unknown",
    }
}

/// Returns a sortable group rank (higher = more recent) and display label.
fn date_bucket(ts: &str, today_days: i64) -> (i64, String) {
    let Some((y, m, d)) = parse_ymd(ts) else {
        return (i64::MIN, "Unknown Date".to_string());
    };
    let item_days = days_from_civil(y, m, d);
    let diff = today_days - item_days;
    if diff <= 0 {
        (9_000_000, "Today".to_string())
    } else if diff == 1 {
        (8_999_999, "Yesterday".to_string())
    } else if diff <= 7 {
        (8_999_990, "This Week".to_string())
    } else if diff <= 30 {
        (8_999_980, "Last 30 Days".to_string())
    } else {
        let rank = (y as i64) * 100 + (m as i64);
        (rank, format!("{} {}", month_name(m), y))
    }
}

fn type_bucket(fk: FileKind) -> (u8, &'static str) {
    match fk {
        FileKind::Folder => (0, "Folders"),
        FileKind::Video => (1, "Videos"),
        FileKind::Image => (2, "Images"),
        FileKind::Document => (3, "Documents"),
        FileKind::Model3D => (4, "3D Models"),
        FileKind::ProjectDb => (5, "Projects & Databases"),
        FileKind::Other => (6, "Other Files"),
    }
}

fn size_bucket(node: &DriveNode) -> (u8, &'static str) {
    if node.is_folder() {
        (0, "Folders")
    } else if node.size >= 100 * 1024 * 1024 {
        (1, "Huge (> 100 MB)")
    } else if node.size >= 10 * 1024 * 1024 {
        (2, "Large (10 – 100 MB)")
    } else if node.size >= 1024 * 1024 {
        (3, "Medium (1 – 10 MB)")
    } else {
        (4, "Small (< 1 MB)")
    }
}

fn kind_of(idx: usize, node: &DriveNode, metas: Option<&[(DriveItemMeta, SharedString)]>) -> FileKind {
    metas
        .and_then(|m| m.get(idx))
        .map(|(m, _)| m.kind)
        .unwrap_or_else(|| file_kind_for(node))
}

fn sort_indices(
    indices: &mut [usize],
    items: &[DriveNode],
    metas: Option<&[(DriveItemMeta, SharedString)]>,
    sort: BrowserSortBy,
    asc: bool,
) {
    indices.sort_by(|&ai, &bi| {
        let a = &items[ai];
        let b = &items[bi];
        // Keep folders grouped at top except when explicitly sorting chronologically by Date.
        if sort != BrowserSortBy::Date && a.is_folder() != b.is_folder() {
            return if a.is_folder() {
                std::cmp::Ordering::Less
            } else {
                std::cmp::Ordering::Greater
            };
        }
        let ord = match sort {
            BrowserSortBy::Name => a
                .name
                .to_ascii_lowercase()
                .cmp(&b.name.to_ascii_lowercase()),
            BrowserSortBy::Date => a.updated_at.cmp(&b.updated_at),
            BrowserSortBy::Size => a.size.cmp(&b.size),
            BrowserSortBy::Type => {
                let ka = type_bucket(kind_of(ai, a, metas)).0;
                let kb = type_bucket(kind_of(bi, b, metas)).0;
                ka.cmp(&kb).then_with(|| {
                    a.name
                        .to_ascii_lowercase()
                        .cmp(&b.name.to_ascii_lowercase())
                })
            }
            BrowserSortBy::Tag => {
                let ta = a.tags.first().map(|s| s.as_str()).unwrap_or("~");
                let tb = b.tags.first().map(|s| s.as_str()).unwrap_or("~");
                ta.cmp(tb).then_with(|| {
                    a.name
                        .to_ascii_lowercase()
                        .cmp(&b.name.to_ascii_lowercase())
                })
            }
        };
        if asc {
            ord
        } else {
            ord.reverse()
        }
    });
}

pub fn build_display_plan(
    key: BrowserPlanKey,
    items: &[DriveNode],
    metas: Option<&[(DriveItemMeta, SharedString)]>,
    collapsed_groups: &HashSet<String>,
    row_stride: f32,
    list_row_h: f32,
) -> FolderDisplayPlan {
    let mut available_kinds_mask: u8 = 0;
    let mut tag_counts: HashMap<&str, usize> = HashMap::new();
    for (idx, n) in items.iter().enumerate() {
        let fk = kind_of(idx, n, metas);
        available_kinds_mask |= BrowserFilterKind::from_file_kind(fk).bit();
        for t in &n.tags {
            if !t.is_empty() {
                *tag_counts.entry(t.as_str()).or_insert(0) += 1;
            }
        }
    }
    let mut top_tags_vec: Vec<(&str, usize)> = tag_counts.into_iter().collect();
    top_tags_vec.sort_by(|a, b| b.1.cmp(&a.1).then_with(|| a.0.cmp(b.0)));
    let top_tags: Vec<(SharedString, usize)> = top_tags_vec
        .into_iter()
        .take(10)
        .map(|(t, c)| (SharedString::from(t.to_string()), c))
        .collect();

    // Filter matching indices
    let q_lower = key.find_query.trim().to_ascii_lowercase();
    let tag_query = q_lower.strip_prefix('#');
    let mut filtered: Vec<usize> = Vec::with_capacity(items.len());

    for (idx, n) in items.iter().enumerate() {
        if key.filter_starred && !n.pinned {
            continue;
        }
        if key.filter_kind != BrowserFilterKind::All {
            let fk = kind_of(idx, n, metas);
            if BrowserFilterKind::from_file_kind(fk) != key.filter_kind {
                continue;
            }
        }
        if let Some(ref ftag) = key.filter_tag {
            if !n.tags.iter().any(|t| t.eq_ignore_ascii_case(ftag)) {
                continue;
            }
        }
        if !q_lower.is_empty() {
            let matched = if let Some(tq) = tag_query {
                n.tags.iter().any(|t| t.to_ascii_lowercase().contains(tq))
            } else {
                n.name.to_ascii_lowercase().contains(&q_lower)
                    || n.mime.to_ascii_lowercase().contains(&q_lower)
                    || n.tags
                        .iter()
                        .any(|t| t.to_ascii_lowercase().contains(&q_lower))
            };
            if !matched {
                continue;
            }
        }
        filtered.push(idx);
    }

    let matched_count = filtered.len();
    sort_indices(&mut filtered, items, metas, key.sort, key.sort_asc);

    const HEADER_H: f32 = 38.0;
    const GROUP_GAP: f32 = 12.0;

    let mut rows: Vec<VirtualRow> = Vec::new();
    let mut match_targets: Vec<(usize, f32)> = Vec::with_capacity(matched_count);
    let mut cur_y: f32 = 0.0;
    let cols = key.cols.max(1);

    let mut emit_group = |group_key: String,
                          label: String,
                          group_items: &[usize],
                          show_header: bool| {
        if group_items.is_empty() {
            return;
        }
        let is_collapsed = show_header && collapsed_groups.contains(&group_key);
        if show_header {
            if cur_y > 0.0 {
                cur_y += GROUP_GAP;
            }
            let total_bytes: i64 = group_items
                .iter()
                .map(|&i| if items[i].is_folder() { 0 } else { items[i].size })
                .sum();
            let meta = if total_bytes > 0 {
                format!(
                    "{} {} · {}",
                    group_items.len(),
                    if group_items.len() == 1 { "item" } else { "items" },
                    format_bytes(total_bytes)
                )
            } else {
                format!(
                    "{} {}",
                    group_items.len(),
                    if group_items.len() == 1 { "item" } else { "items" }
                )
            };
            rows.push(VirtualRow::Header {
                key: SharedString::from(group_key),
                label: SharedString::from(label),
                meta: SharedString::from(meta),
                collapsed: is_collapsed,
                y: cur_y,
                h: HEADER_H,
            });
            cur_y += HEADER_H;
        }
        if is_collapsed {
            return;
        }
        if key.mode == 1 {
            // Grid rows
            for chunk in group_items.chunks(cols) {
                let mut sv = SmallVec::<[usize; 10]>::new();
                for &i in chunk {
                    sv.push(i);
                    match_targets.push((i, cur_y));
                }
                rows.push(VirtualRow::GridRow {
                    items: sv,
                    y: cur_y,
                    h: row_stride,
                });
                cur_y += row_stride;
            }
        } else {
            // List rows
            let glen = group_items.len();
            for (pos, &idx) in group_items.iter().enumerate() {
                match_targets.push((idx, cur_y));
                rows.push(VirtualRow::ListRow {
                    idx,
                    is_first: pos == 0,
                    is_last: pos + 1 == glen,
                    y: cur_y,
                    h: list_row_h,
                });
                cur_y += list_row_h;
            }
        }
    };

    match key.group {
        BrowserGroupBy::None => {
            emit_group(String::new(), String::new(), &filtered, false);
        }
        BrowserGroupBy::Date => {
            let today = today_epoch_days();
            let mut buckets: BTreeMap<i64, (String, Vec<usize>)> = BTreeMap::new();
            for &idx in &filtered {
                let (rank, label) = date_bucket(&items[idx].updated_at, today);
                buckets
                    .entry(rank)
                    .or_insert_with(|| (label, Vec::new()))
                    .1
                    .push(idx);
            }
            if key.sort == BrowserSortBy::Date && key.sort_asc {
                for (rank, (label, vec)) in buckets.into_iter() {
                    emit_group(format!("date:{rank}"), label, &vec, true);
                }
            } else {
                for (rank, (label, vec)) in buckets.into_iter().rev() {
                    emit_group(format!("date:{rank}"), label, &vec, true);
                }
            }
        }
        BrowserGroupBy::Tag => {
            let mut tagged: BTreeMap<String, Vec<usize>> = BTreeMap::new();
            let mut untagged: Vec<usize> = Vec::new();
            for &idx in &filtered {
                if items[idx].tags.is_empty() {
                    untagged.push(idx);
                } else {
                    for t in &items[idx].tags {
                        if !t.is_empty() {
                            tagged.entry(t.clone()).or_default().push(idx);
                        }
                    }
                }
            }
            if key.sort == BrowserSortBy::Tag && !key.sort_asc {
                for (tag, vec) in tagged.into_iter().rev() {
                    emit_group(format!("tag:{tag}"), format!("#{tag}"), &vec, true);
                }
            } else {
                for (tag, vec) in tagged.into_iter() {
                    emit_group(format!("tag:{tag}"), format!("#{tag}"), &vec, true);
                }
            }
            if !untagged.is_empty() {
                emit_group("tag:__untagged".into(), "Untagged".into(), &untagged, true);
            }
        }
        BrowserGroupBy::Type => {
            let mut buckets: BTreeMap<u8, (&'static str, Vec<usize>)> = BTreeMap::new();
            for &idx in &filtered {
                let (rank, label) = type_bucket(kind_of(idx, &items[idx], metas));
                buckets
                    .entry(rank)
                    .or_insert_with(|| (label, Vec::new()))
                    .1
                    .push(idx);
            }
            for (rank, (label, vec)) in buckets {
                emit_group(format!("type:{rank}"), label.to_string(), &vec, true);
            }
        }
        BrowserGroupBy::Size => {
            let mut buckets: BTreeMap<u8, (&'static str, Vec<usize>)> = BTreeMap::new();
            for &idx in &filtered {
                let (rank, label) = size_bucket(&items[idx]);
                buckets
                    .entry(rank)
                    .or_insert_with(|| (label, Vec::new()))
                    .1
                    .push(idx);
            }
            if key.sort == BrowserSortBy::Size && key.sort_asc {
                for (rank, (label, vec)) in buckets.into_iter().rev() {
                    emit_group(format!("size:{rank}"), label.to_string(), &vec, true);
                }
            } else {
                for (rank, (label, vec)) in buckets.into_iter() {
                    emit_group(format!("size:{rank}"), label.to_string(), &vec, true);
                }
            }
        }
    }

    FolderDisplayPlan {
        key,
        rows,
        total_height: cur_y,
        matched_count,
        total_count: items.len(),
        available_kinds_mask,
        top_tags,
        match_targets,
    }
}
