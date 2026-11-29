//! Formal File Viewer Extension architecture (inspired by `docs/viewers.md`).
//!
//! Every file viewer — video (`pock.video`), audio (`pock.audio`), image (`pock.image`),
//! PDF (`pock.pdf`), Markdown (`pock.markdown`), code/text (`pock.code`), and universal
//! metadata fallback (`pock.info`) — is registered as a self-contained [`ViewerExtension`]
//! inside [`ViewerRegistry`]. Extensions declare their `id`, `priority`, `surfaces`,
//! `small` panel behavior, and declarative `MatchRule` (extensions + MIME types/prefixes).
//! Server policy (`DRIVE_VIEWERS_DISABLED`) and user toggles (Settings -> Extensions)
//! control which extensions participate in resolution, with a live "View as" switcher
//! whenever multiple extensions match the same file.

use gpui::{prelude::*, *};
use pock_api::DriveNode;
use pock_ui::*;

/// Surface where a viewer is hosted (matches `docs/viewers.md`).
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ViewerSurface {
    Drive,
    PublicShare,
    InspectorPanel,
}

/// How an extension behaves inside compact side panels vs the full lightbox stage.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SmallMode {
    Live,
    Picture,
    Skip,
}

/// Rendering surface required by an extension.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ViewerSurfaceKind {
    /// Rendered 100% natively on GPUI's WebGPU canvas.
    GpuiOnly,
    /// Hardware-accelerated browser `<video>` portal aligned to GPUI stage bounds.
    HtmlVideo,
    /// Browser `<audio>` portal aligned to GPUI stage bounds.
    HtmlAudio,
    /// Crisp high-DPI `<img>` portal aligned to GPUI stage bounds.
    HtmlImage,
    /// Embedded PDF `<iframe>` portal aligned to GPUI stage bounds.
    HtmlPdf,
}

impl ViewerSurfaceKind {
    pub fn portal_tag(self) -> Option<&'static str> {
        match self {
            Self::GpuiOnly => None,
            Self::HtmlVideo => Some("video"),
            Self::HtmlAudio => Some("audio"),
            Self::HtmlImage => Some("image"),
            Self::HtmlPdf => Some("pdf"),
        }
    }

    pub fn label(self) -> &'static str {
        match self {
            Self::GpuiOnly => "GPUI Native",
            Self::HtmlVideo => "Hardware Video",
            Self::HtmlAudio => "Web Audio",
            Self::HtmlImage => "Image Surface",
            Self::HtmlPdf => "PDF Frame",
        }
    }
}

/// Declarative file matching rule for a viewer extension.
#[derive(Clone, Debug, Default)]
pub struct MatchRule {
    pub extensions: &'static [&'static str],
    pub mimes: &'static [&'static str],
    pub mime_prefixes: &'static [&'static str],
    pub wildcard: bool,
}

impl MatchRule {
    pub fn matches(&self, file: &ViewerFile) -> bool {
        if self.wildcard {
            return true;
        }
        if !file.extension.is_empty()
            && self.extensions.iter().any(|ext| ext.eq_ignore_ascii_case(&file.extension))
        {
            return true;
        }
        if !file.mime.is_empty() {
            if self.mimes.iter().any(|m| m.eq_ignore_ascii_case(&file.mime)) {
                return true;
            }
            if self.mime_prefixes.iter().any(|p| file.mime.starts_with(p)) {
                return true;
            }
        }
        false
    }
}

/// Immutable extension manifest displayed in Settings -> Extensions and the "View as" switcher.
#[derive(Clone, Debug)]
pub struct ViewerManifest {
    pub id: &'static str,
    pub name: &'static str,
    pub description: &'static str,
    pub version: &'static str,
    pub author: &'static str,
    pub icon: IconName,
    pub priority: u32,
    pub surfaces: &'static [ViewerSurface],
    pub small: SmallMode,
    pub match_rule: MatchRule,
}

/// Normalized file descriptor passed to viewer matchers and renderers.
#[derive(Clone, Debug)]
pub struct ViewerFile {
    pub node_id: String,
    pub version_id: Option<String>,
    pub name: String,
    pub extension: String,
    pub mime: String,
    pub size: i64,
    pub content_url: String,
    pub download_url: String,
    pub surface: ViewerSurface,
    pub is_large_stage: bool,
}

impl ViewerFile {
    pub fn from_node(node: &DriveNode, surface: ViewerSurface, is_large_stage: bool) -> Self {
        let ext = node
            .name
            .rsplit_once('.')
            .map(|(_, e)| e.to_ascii_lowercase())
            .unwrap_or_default();
        let mime = node.mime.trim().to_ascii_lowercase();
        let id = &node.id;
        Self {
            node_id: node.id.clone(),
            version_id: node.current_version.as_ref().map(|v| v.id.clone()),
            name: node.name.clone(),
            extension: ext,
            mime,
            size: node.size,
            content_url: format!("/api/v1/nodes/{id}/content?disposition=inline"),
            download_url: format!("/api/v1/nodes/{id}/download"),
            surface,
            is_large_stage,
        }
    }

    pub fn from_public_node(node: &DriveNode, token: &str, is_large_stage: bool) -> Self {
        let mut vf = Self::from_node(node, ViewerSurface::PublicShare, is_large_stage);
        let id = &node.id;
        vf.content_url = format!("/api/public/links/{token}/content?node_id={id}&disposition=inline");
        vf.download_url = format!("/api/public/links/{token}/download?node_id={id}");
        vf
    }
}

/// Formal contract implemented by every file viewer extension.
pub trait ViewerExtension: Send + Sync {
    fn manifest(&self) -> ViewerManifest;

    fn matches(&self, file: &ViewerFile) -> bool {
        self.manifest().match_rule.matches(file)
    }

    fn surface_kind(&self) -> ViewerSurfaceKind {
        ViewerSurfaceKind::GpuiOnly
    }

    /// True when the host should fetch UTF-8 text bytes for GPUI rendering.
    fn needs_text_body(&self) -> bool {
        false
    }

    fn render_gpui(
        &self,
        file: &ViewerFile,
        text_content: Option<&str>,
        loading: bool,
        error: Option<&str>,
        cx: &App,
    ) -> AnyElement;
}

/// Central registry of all installed viewer extensions.
pub struct ViewerRegistry {
    extensions: Vec<Box<dyn ViewerExtension>>,
}

impl ViewerRegistry {
    pub fn new() -> Self {
        Self {
            extensions: Vec::new(),
        }
    }

    /// Register a viewer extension (built-in or custom).
    pub fn register(&mut self, ext: Box<dyn ViewerExtension>) {
        self.extensions.push(ext);
    }

    /// Standard Pock Drive built-in extension suite.
    pub fn default_registry() -> Self {
        let mut r = Self::new();
        r.register(Box::new(VideoViewerExtension));
        r.register(Box::new(AudioViewerExtension));
        r.register(Box::new(ImageViewerExtension));
        r.register(Box::new(PdfViewerExtension));
        r.register(Box::new(MarkdownViewerExtension));
        r.register(Box::new(CodeTextViewerExtension));
        r.register(Box::new(FileInfoViewerExtension));
        r
    }

    /// All registered extensions sorted by priority descending (for Settings -> Extensions).
    pub fn all(&self) -> Vec<&dyn ViewerExtension> {
        let mut out: Vec<&dyn ViewerExtension> = self.extensions.iter().map(|e| e.as_ref()).collect();
        out.sort_by(|a, b| b.manifest().priority.cmp(&a.manifest().priority));
        out
    }

    /// All matching enabled extensions for `file`, sorted by priority descending.
    pub fn matching(
        &self,
        file: &ViewerFile,
        server_disabled: &[String],
        user_disabled: &[String],
    ) -> Vec<&dyn ViewerExtension> {
        let mut matches: Vec<&dyn ViewerExtension> = self
            .extensions
            .iter()
            .map(|e| e.as_ref())
            .filter(|ext| {
                let m = ext.manifest();
                // Universal fallback info viewer is always available as last resort.
                let is_fallback = m.id == "pock.info";
                if !is_fallback
                    && (server_disabled.iter().any(|d| d == m.id)
                        || user_disabled.iter().any(|d| d == m.id))
                {
                    return false;
                }
                if !m.surfaces.contains(&file.surface) {
                    return false;
                }
                if !file.is_large_stage && m.small == SmallMode::Skip {
                    return false;
                }
                ext.matches(file)
            })
            .collect();
        matches.sort_by(|a, b| b.manifest().priority.cmp(&a.manifest().priority));
        matches
    }

    /// Resolve the active extension for `file`, honoring an explicit `requested_id`
    /// (from the "View as" switcher) when it matches.
    pub fn resolve<'a>(
        &'a self,
        file: &ViewerFile,
        requested_id: Option<&str>,
        server_disabled: &[String],
        user_disabled: &[String],
    ) -> Option<&'a dyn ViewerExtension> {
        let matches = self.matching(file, server_disabled, user_disabled);
        if let Some(req) = requested_id {
            if let Some(found) = matches.iter().find(|e| e.manifest().id == req) {
                return Some(*found);
            }
        }
        matches.into_iter().next()
    }

    /// True if a rich (non-fallback) viewer extension is enabled and matches `file`.
    pub fn has_rich_viewer(
        &self,
        file: &ViewerFile,
        server_disabled: &[String],
        user_disabled: &[String],
    ) -> bool {
        self.matching(file, server_disabled, user_disabled)
            .iter()
            .any(|e| e.manifest().id != "pock.info")
    }
}

const ALL_SURFACES: &[ViewerSurface] = &[
    ViewerSurface::Drive,
    ViewerSurface::PublicShare,
    ViewerSurface::InspectorPanel,
];

// ============================================================================
// Built-in Extensions
// ============================================================================

/// `pock.video` — Hardware-accelerated HTML5 Video Player (.mp4, .webm, .mov, .m4v, .ogv)
pub struct VideoViewerExtension;

impl ViewerExtension for VideoViewerExtension {
    fn manifest(&self) -> ViewerManifest {
        ViewerManifest {
            id: "pock.video",
            name: "Video Player",
            description: "Hardware-accelerated video playback with HTTP Range seeking, audio, and fullscreen for MP4, WebM, and MOV.",
            version: "1.0.0",
            author: "Pock Core",
            icon: IconName::Video,
            priority: 180,
            surfaces: ALL_SURFACES,
            small: SmallMode::Picture,
            match_rule: MatchRule {
                extensions: &["mp4", "webm", "mov", "m4v", "ogv"],
                mimes: &["video/mp4", "video/webm", "video/quicktime", "video/ogg"],
                mime_prefixes: &["video/"],
                wildcard: false,
            },
        }
    }

    fn surface_kind(&self) -> ViewerSurfaceKind {
        ViewerSurfaceKind::HtmlVideo
    }

    fn render_gpui(&self, file: &ViewerFile, _: Option<&str>, _: bool, _: Option<&str>, cx: &App) -> AnyElement {
        render_portal_backdrop("Video Player", &file.name, cx)
    }
}

/// `pock.audio` — Web Audio Player (.mp3, .wav, .ogg, .flac, .m4a, .aac)
pub struct AudioViewerExtension;

impl ViewerExtension for AudioViewerExtension {
    fn manifest(&self) -> ViewerManifest {
        ViewerManifest {
            id: "pock.audio",
            name: "Audio Player",
            description: "Streaming audio playback with scrubbing for MP3, WAV, OGG, FLAC, and M4A.",
            version: "1.0.0",
            author: "Pock Core",
            icon: IconName::Activity,
            priority: 170,
            surfaces: ALL_SURFACES,
            small: SmallMode::Picture,
            match_rule: MatchRule {
                extensions: &["mp3", "wav", "ogg", "flac", "m4a", "aac", "opus"],
                mimes: &["audio/mpeg", "audio/wav", "audio/ogg", "audio/flac", "audio/mp4"],
                mime_prefixes: &["audio/"],
                wildcard: false,
            },
        }
    }

    fn surface_kind(&self) -> ViewerSurfaceKind {
        ViewerSurfaceKind::HtmlAudio
    }

    fn render_gpui(&self, file: &ViewerFile, _: Option<&str>, _: bool, _: Option<&str>, cx: &App) -> AnyElement {
        render_portal_backdrop("Audio Player", &file.name, cx)
    }
}

/// `pock.image` — High-DPI Image Viewer (.png, .jpg, .webp, .gif, .avif, .svg)
pub struct ImageViewerExtension;

impl ViewerExtension for ImageViewerExtension {
    fn manifest(&self) -> ViewerManifest {
        ViewerManifest {
            id: "pock.image",
            name: "Image Viewer",
            description: "Full-resolution raster and vector image preview for PNG, JPEG, WebP, GIF, AVIF, and SVG.",
            version: "1.0.0",
            author: "Pock Core",
            icon: IconName::Image,
            priority: 160,
            surfaces: ALL_SURFACES,
            small: SmallMode::Picture,
            match_rule: MatchRule {
                extensions: &["png", "jpg", "jpeg", "webp", "gif", "avif", "svg", "bmp", "ico"],
                mimes: &["image/png", "image/jpeg", "image/webp", "image/gif", "image/svg+xml"],
                mime_prefixes: &["image/"],
                wildcard: false,
            },
        }
    }

    fn surface_kind(&self) -> ViewerSurfaceKind {
        ViewerSurfaceKind::HtmlImage
    }

    fn render_gpui(&self, file: &ViewerFile, _: Option<&str>, _: bool, _: Option<&str>, cx: &App) -> AnyElement {
        render_portal_backdrop("Image Viewer", &file.name, cx)
    }
}

/// `pock.pdf` — Embedded PDF Document Viewer (.pdf)
pub struct PdfViewerExtension;

impl ViewerExtension for PdfViewerExtension {
    fn manifest(&self) -> ViewerManifest {
        ViewerManifest {
            id: "pock.pdf",
            name: "PDF Document",
            description: "Interactive PDF document viewer with page navigation and text selection.",
            version: "1.0.0",
            author: "Pock Core",
            icon: IconName::FileText,
            priority: 150,
            surfaces: ALL_SURFACES,
            small: SmallMode::Skip,
            match_rule: MatchRule {
                extensions: &["pdf"],
                mimes: &["application/pdf"],
                mime_prefixes: &[],
                wildcard: false,
            },
        }
    }

    fn surface_kind(&self) -> ViewerSurfaceKind {
        ViewerSurfaceKind::HtmlPdf
    }

    fn render_gpui(&self, file: &ViewerFile, _: Option<&str>, _: bool, _: Option<&str>, cx: &App) -> AnyElement {
        render_portal_backdrop("PDF Document", &file.name, cx)
    }
}

/// `pock.markdown` — GPUI-Native Rich Editorial Markdown Reader (.md, .mdx, .markdown)
pub struct MarkdownViewerExtension;

/// Parse inline Markdown (`**bold**`, `*italic*`, `` `code` ``, `[label](url)`, `~~strike~~`)
/// into GPUI `StyledText` with true rich typography highlights and native word wrapping.
fn render_md_inline(input: &str, theme: &Theme) -> StyledText {
    let bytes = input.as_bytes();
    let n = bytes.len();
    let mut out = String::with_capacity(n);
    let mut highlights: Vec<(std::ops::Range<usize>, HighlightStyle)> = Vec::new();
    let mut i = 0;

    while i < n {
        // 1. Inline code: `...`
        if bytes[i] == b'`' {
            if let Some(rel_end) = input[i + 1..].find('`') {
                let start = out.len();
                let inner = &input[i + 1..i + 1 + rel_end];
                out.push(' ');
                out.push_str(inner);
                out.push(' ');
                let end = out.len();
                highlights.push((
                    start..end,
                    HighlightStyle {
                        color: Some(theme.accent),
                        background_color: Some(theme.bg_inset),
                        font_weight: Some(FontWeight::MEDIUM),
                        ..Default::default()
                    },
                ));
                i += rel_end + 2;
                continue;
            }
        }
        // 2. Link: [label](url)
        if bytes[i] == b'[' {
            if let Some(close_br) = input[i + 1..].find("](") {
                let after_open_paren = i + 1 + close_br + 2;
                if let Some(close_paren) = input[after_open_paren..].find(')') {
                    let label = &input[i + 1..i + 1 + close_br];
                    let start = out.len();
                    out.push_str(label);
                    let end = out.len();
                    highlights.push((
                        start..end,
                        HighlightStyle {
                            color: Some(theme.accent),
                            font_weight: Some(FontWeight::MEDIUM),
                            underline: Some(UnderlineStyle {
                                thickness: px(1.),
                                color: Some(with_alpha(theme.accent, 0.55)),
                                wavy: false,
                            }),
                            ..Default::default()
                        },
                    ));
                    i = after_open_paren + close_paren + 1;
                    continue;
                }
            }
        }
        // 3. Bold: **...**
        if i + 1 < n && bytes[i] == b'*' && bytes[i + 1] == b'*' {
            if let Some(rel_end) = input[i + 2..].find("**") {
                let inner = &input[i + 2..i + 2 + rel_end];
                if !inner.is_empty() {
                    let start = out.len();
                    out.push_str(inner);
                    let end = out.len();
                    highlights.push((
                        start..end,
                        HighlightStyle {
                            color: Some(theme.text_primary),
                            font_weight: Some(FontWeight::BOLD),
                            ..Default::default()
                        },
                    ));
                    i += rel_end + 4;
                    continue;
                }
            }
        }
        // 4. Strikethrough: ~~...~~
        if i + 1 < n && bytes[i] == b'~' && bytes[i + 1] == b'~' {
            if let Some(rel_end) = input[i + 2..].find("~~") {
                let inner = &input[i + 2..i + 2 + rel_end];
                if !inner.is_empty() {
                    let start = out.len();
                    out.push_str(inner);
                    let end = out.len();
                    highlights.push((
                        start..end,
                        HighlightStyle {
                            color: Some(theme.text_muted),
                            strikethrough: Some(StrikethroughStyle {
                                thickness: px(1.),
                                color: Some(theme.text_muted),
                            }),
                            ..Default::default()
                        },
                    ));
                    i += rel_end + 4;
                    continue;
                }
            }
        }
        // 5. Italic: *...*
        if bytes[i] == b'*' {
            if let Some(rel_end) = input[i + 1..].find('*') {
                let inner = &input[i + 1..i + 1 + rel_end];
                if !inner.is_empty() && !inner.starts_with(' ') {
                    let start = out.len();
                    out.push_str(inner);
                    let end = out.len();
                    highlights.push((
                        start..end,
                        HighlightStyle {
                            color: Some(theme.text_primary),
                            font_style: Some(FontStyle::Italic),
                            ..Default::default()
                        },
                    ));
                    i += rel_end + 2;
                    continue;
                }
            }
        }
        // Plain UTF-8 character
        let ch = input[i..].chars().next().unwrap();
        out.push(ch);
        i += ch.len_utf8();
    }

    StyledText::new(out).with_highlights(highlights)
}

#[derive(Default)]
struct MdFrontmatter {
    scalars: Vec<(String, String)>,
    tags: Vec<String>,
}

fn parse_yaml_frontmatter<'a>(body: &'a str) -> (Option<MdFrontmatter>, &'a str) {
    let trimmed = body.trim_start_matches('\u{feff}');
    if !trimmed.starts_with("---\n") && !trimmed.starts_with("---\r\n") {
        return (None, body);
    }
    let after_open = if let Some(rest) = trimmed.strip_prefix("---\r\n") {
        rest
    } else if let Some(rest) = trimmed.strip_prefix("---\n") {
        rest
    } else {
        return (None, body);
    };
    let mut fm = MdFrontmatter::default();
    let mut in_tags = false;
    let mut offset = 0usize;
    let mut found_end = false;

    for raw_line in after_open.split_inclusive('\n') {
        let line = raw_line.trim_end_matches(&['\r', '\n'][..]);
        offset += raw_line.len();
        if line.trim() == "---" {
            found_end = true;
            break;
        }
        let tl = line.trim();
        if tl.is_empty() || tl.starts_with('#') {
            continue;
        }
        if in_tags && tl.starts_with("- ") {
            let v = tl[2..].trim().trim_matches('"').trim_matches('\'').to_string();
            if !v.is_empty() {
                fm.tags.push(v);
            }
            continue;
        }
        in_tags = false;
        if let Some((k, v)) = tl.split_once(':') {
            let key = k.trim().to_string();
            let val = v.trim().trim_matches('"').trim_matches('\'').to_string();
            if key == "tags" {
                if val.starts_with('[') && val.ends_with(']') {
                    for part in val[1..val.len() - 1].split(',') {
                        let t = part.trim().trim_matches('"').trim_matches('\'');
                        if !t.is_empty() {
                            fm.tags.push(t.to_string());
                        }
                    }
                } else if val.is_empty() {
                    in_tags = true;
                } else {
                    fm.tags.push(val);
                }
            } else if !val.is_empty() && key != "audio_cover" {
                fm.scalars.push((key, val));
            }
        }
    }

    if !found_end || (fm.scalars.is_empty() && fm.tags.is_empty()) {
        return (None, body);
    }
    (Some(fm), &after_open[offset..])
}

fn pretty_fm_key(k: &str) -> String {
    k.replace('_', " ")
        .split_whitespace()
        .map(|w| {
            let mut c = w.chars();
            match c.next() {
                None => String::new(),
                Some(f) => f.to_uppercase().collect::<String>() + c.as_str(),
            }
        })
        .collect::<Vec<_>>()
        .join(" ")
}

fn is_ordered_list_item(s: &str) -> Option<(&str, &str)> {
    let dot = s.find(". ")?;
    if dot == 0 || dot > 4 {
        return None;
    }
    let num = &s[..dot];
    if num.bytes().all(|b| b.is_ascii_digit()) {
        Some((num, &s[dot + 2..]))
    } else {
        None
    }
}

impl ViewerExtension for MarkdownViewerExtension {
    fn manifest(&self) -> ViewerManifest {
        ViewerManifest {
            id: "pock.markdown",
            name: "Markdown",
            description: "GPUI-native editorial Markdown reader with YAML frontmatter cards, rich inline formatting, tables, task lists, and code blocks.",
            version: "2.0.0",
            author: "Pock Core",
            icon: IconName::FileText,
            priority: 140,
            surfaces: ALL_SURFACES,
            small: SmallMode::Live,
            match_rule: MatchRule {
                extensions: &["md", "mdx", "markdown"],
                mimes: &["text/markdown", "text/x-markdown"],
                mime_prefixes: &[],
                wildcard: false,
            },
        }
    }

    fn needs_text_body(&self) -> bool {
        true
    }

    fn render_gpui(
        &self,
        _file: &ViewerFile,
        text_content: Option<&str>,
        loading: bool,
        error: Option<&str>,
        cx: &App,
    ) -> AnyElement {
        let theme = cx.theme().clone();
        if let Some(err) = error {
            return render_viewer_error(err, cx);
        }
        if loading || text_content.is_none() {
            return render_viewer_loading("Rendering Markdown...", cx);
        }
        let raw_body = text_content.unwrap_or_default();
        let (frontmatter, body) = parse_yaml_frontmatter(raw_body);
        let word_count = body.split_whitespace().count();
        let read_mins = (word_count / 200).max(1);

        let mut blocks: Vec<AnyElement> = Vec::new();

        // Compact document stats strip
        blocks.push(
            div()
                .flex()
                .items_center()
                .gap(px(10.))
                .pb(px(6.))
                .child(Badge::new("Markdown").tone(Tone::Accent))
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child(format!("{} words · ~{} min read", word_count, read_mins)),
                )
                .into_any_element(),
        );

        // Structured YAML Frontmatter Metadata Card
        if let Some(fm) = frontmatter {
            let mut card = div()
                .w_full()
                .p(px(16.))
                .mb(px(10.))
                .rounded(theme.radii.lg)
                .bg(theme.bg_inset)
                .border_1()
                .border_color(theme.border_subtle)
                .flex()
                .flex_col()
                .gap(px(10.));

            if !fm.scalars.is_empty() {
                let mut rows = div().flex().flex_col().gap(px(6.));
                for (k, v) in fm.scalars {
                    let is_url = v.starts_with("http://") || v.starts_with("https://");
                    rows = rows.child(
                        div()
                            .flex()
                            .items_baseline()
                            .gap(px(12.))
                            .child(
                                div()
                                    .w(px(120.))
                                    .flex_none()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(theme.text_muted)
                                    .child(pretty_fm_key(&k)),
                            )
                            .child(
                                div()
                                    .flex_1()
                                    .min_w_0()
                                    .text_size(px(13.))
                                    .font_weight(if k == "title" { FontWeight::SEMIBOLD } else { FontWeight::NORMAL })
                                    .text_color(if is_url { theme.accent } else { theme.text_primary })
                                    .child(v),
                            ),
                    );
                }
                card = card.child(rows);
            }

            if !fm.tags.is_empty() {
                card = card.child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(6.))
                        .pt(px(6.))
                        .border_t_1()
                        .border_color(theme.border_subtle)
                        .children(fm.tags.into_iter().map(|t| {
                            div()
                                .px(px(9.))
                                .py(px(3.))
                                .rounded(theme.radii.pill)
                                .bg(theme.accent_soft)
                                .border_1()
                                .border_color(theme.accent_border)
                                .text_size(px(11.5))
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(theme.accent)
                                .child(format!("#{t}"))
                        })),
                );
            }
            blocks.push(card.into_any_element());
        }

        let lines: Vec<&str> = body.lines().take(3000).collect();
        let mut idx = 0usize;
        let mut in_code = false;
        let mut code_lang = String::new();
        let mut code_lines: Vec<&str> = Vec::new();

        while idx < lines.len() {
            let raw_line = lines[idx];
            let trimmed = raw_line.trim_end();
            idx += 1;

            // Fenced code blocks
            if let Some(fence_rest) = trimmed.strip_prefix("```") {
                if in_code {
                    let snippet = code_lines.join("\n");
                    code_lines.clear();
                    let lang_label = if code_lang.is_empty() { "code".to_string() } else { code_lang.clone() };
                    code_lang.clear();
                    blocks.push(
                        div()
                            .w_full()
                            .my(px(6.))
                            .rounded(theme.radii.md)
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .overflow_hidden()
                            .child(
                                div()
                                    .px(px(12.))
                                    .py(px(5.))
                                    .border_b_1()
                                    .border_color(theme.border_subtle)
                                    .bg(with_alpha(theme.bg_surface, 0.5))
                                    .font_family(theme.font_mono)
                                    .text_size(px(10.5))
                                    .text_color(theme.text_muted)
                                    .child(lang_label),
                            )
                            .child(
                                div()
                                    .p(px(14.))
                                    .font_family(theme.font_mono)
                                    .text_size(px(12.5))
                                    .line_height(px(19.))
                                    .text_color(theme.text_primary)
                                    .child(snippet),
                            )
                            .into_any_element(),
                    );
                } else {
                    code_lang = fence_rest.trim().to_string();
                }
                in_code = !in_code;
                continue;
            }
            if in_code {
                code_lines.push(trimmed);
                continue;
            }

            // Markdown tables: `| a | b |` followed by `| --- | --- |`
            if trimmed.starts_with('|') && trimmed.ends_with('|') && idx < lines.len() {
                let next_t = lines[idx].trim();
                if next_t.starts_with('|') && next_t.contains("---") {
                    let parse_cells = |ln: &str| -> Vec<String> {
                        ln.trim()
                            .trim_matches('|')
                            .split('|')
                            .map(|c| c.trim().to_string())
                            .collect()
                    };
                    let headers = parse_cells(trimmed);
                    idx += 1; // skip separator
                    let mut table_rows: Vec<Vec<String>> = Vec::new();
                    while idx < lines.len() {
                        let rl = lines[idx].trim();
                        if rl.starts_with('|') && rl.ends_with('|') {
                            table_rows.push(parse_cells(rl));
                            idx += 1;
                        } else {
                            break;
                        }
                    }
                    let mut tbl = div()
                        .w_full()
                        .my(px(8.))
                        .rounded(theme.radii.md)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .overflow_hidden()
                        .child(
                            div()
                                .flex()
                                .bg(theme.bg_inset)
                                .border_b_1()
                                .border_color(theme.border_subtle)
                                .children(headers.into_iter().map(|h| {
                                    div()
                                        .flex_1()
                                        .min_w_0()
                                        .px(px(12.))
                                        .py(px(8.))
                                        .text_size(px(12.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(render_md_inline(&h, &theme))
                                })),
                        );
                    for (ri, rcells) in table_rows.into_iter().enumerate() {
                        tbl = tbl.child(
                            div()
                                .flex()
                                .when(ri % 2 == 1, |d| d.bg(with_alpha(theme.bg_inset, 0.45)))
                                .border_t_1()
                                .border_color(theme.border_subtle)
                                .children(rcells.into_iter().map(|c| {
                                    div()
                                        .flex_1()
                                        .min_w_0()
                                        .px(px(12.))
                                        .py(px(7.))
                                        .text_size(px(13.))
                                        .text_color(theme.text_secondary)
                                        .child(render_md_inline(&c, &theme))
                                })),
                        );
                    }
                    blocks.push(tbl.into_any_element());
                    continue;
                }
            }

            if trimmed.is_empty() {
                blocks.push(div().h(px(12.)).into_any_element());
            } else if let Some(h1) = trimmed.strip_prefix("# ") {
                blocks.push(
                    div()
                        .pt(px(8.))
                        .pb(px(8.))
                        .mb(px(4.))
                        .border_b_1()
                        .border_color(theme.border_subtle)
                        .font_family(theme.font_display)
                        .text_size(px(26.))
                        .line_height(px(34.))
                        .font_weight(FontWeight::BOLD)
                        .text_color(theme.text_primary)
                        .child(render_md_inline(h1, &theme))
                        .into_any_element(),
                );
            } else if let Some(h2) = trimmed.strip_prefix("## ") {
                blocks.push(
                    div()
                        .pt(px(14.))
                        .pb(px(4.))
                        .font_family(theme.font_display)
                        .text_size(px(19.5))
                        .line_height(px(26.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child(render_md_inline(h2, &theme))
                        .into_any_element(),
                );
            } else if let Some(h3) = trimmed.strip_prefix("### ") {
                blocks.push(
                    div()
                        .pt(px(10.))
                        .pb(px(2.))
                        .text_size(px(15.5))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.accent)
                        .child(render_md_inline(h3, &theme))
                        .into_any_element(),
                );
            } else if let Some(h4) = trimmed.strip_prefix("#### ") {
                blocks.push(
                    div()
                        .pt(px(8.))
                        .text_size(px(13.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_muted)
                        .child(render_md_inline(h4, &theme))
                        .into_any_element(),
                );
            } else if let Some(task) = trimmed
                .strip_prefix("- [x] ")
                .or_else(|| trimmed.strip_prefix("- [X] "))
            {
                blocks.push(
                    div()
                        .flex()
                        .items_start()
                        .gap(px(9.))
                        .pl(px(6.))
                        .py(px(2.))
                        .child(icon(IconName::Check, 14., theme.accent))
                        .child(
                            div()
                                .flex_1()
                                .text_size(px(14.5))
                                .line_height(px(22.))
                                .text_color(theme.text_muted)
                                .child(render_md_inline(task, &theme)),
                        )
                        .into_any_element(),
                );
            } else if let Some(task) = trimmed.strip_prefix("- [ ] ") {
                blocks.push(
                    div()
                        .flex()
                        .items_start()
                        .gap(px(9.))
                        .pl(px(6.))
                        .py(px(2.))
                        .child(
                            div()
                                .mt(px(4.))
                                .size(px(13.))
                                .rounded(px(3.))
                                .border_1()
                                .border_color(theme.border_strong),
                        )
                        .child(
                            div()
                                .flex_1()
                                .text_size(px(14.5))
                                .line_height(px(22.))
                                .text_color(theme.text_primary)
                                .child(render_md_inline(task, &theme)),
                        )
                        .into_any_element(),
                );
            } else if let Some(item) = trimmed
                .trim_start()
                .strip_prefix("- ")
                .or_else(|| trimmed.trim_start().strip_prefix("* "))
            {
                let indent = (trimmed.len() - trimmed.trim_start().len()) as f32;
                blocks.push(
                    div()
                        .flex()
                        .items_start()
                        .gap(px(10.))
                        .pl(px(8. + indent * 6.))
                        .py(px(2.))
                        .child(
                            div()
                                .mt(px(8.))
                                .size(px(5.))
                                .rounded_full()
                                .bg(theme.accent)
                                .flex_none(),
                        )
                        .child(
                            div()
                                .flex_1()
                                .min_w_0()
                                .text_size(px(14.5))
                                .line_height(px(22.))
                                .text_color(theme.text_secondary)
                                .child(render_md_inline(item, &theme)),
                        )
                        .into_any_element(),
                );
            } else if let Some((num, item)) = is_ordered_list_item(trimmed.trim_start()) {
                blocks.push(
                    div()
                        .flex()
                        .items_start()
                        .gap(px(10.))
                        .pl(px(8.))
                        .py(px(2.))
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(12.5))
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.accent)
                                .child(format!("{num}.")),
                        )
                        .child(
                            div()
                                .flex_1()
                                .min_w_0()
                                .text_size(px(14.5))
                                .line_height(px(22.))
                                .text_color(theme.text_secondary)
                                .child(render_md_inline(item, &theme)),
                        )
                        .into_any_element(),
                );
            } else if let Some(quote) = trimmed.strip_prefix("> ") {
                blocks.push(
                    div()
                        .my(px(4.))
                        .px(px(14.))
                        .py(px(8.))
                        .rounded_r(theme.radii.md)
                        .bg(theme.bg_inset)
                        .border_l_2()
                        .border_color(theme.accent)
                        .text_size(px(14.))
                        .line_height(px(22.))
                        .text_color(theme.text_secondary)
                        .child(render_md_inline(quote, &theme))
                        .into_any_element(),
                );
            } else if trimmed == "---" || trimmed == "***" || trimmed == "___" {
                blocks.push(div().my(px(10.)).child(divider(cx)).into_any_element());
            } else {
                // Full-line bold (e.g. CHORUS or call-and-response lines in shanty lyrics) gets subtle left accent bar!
                let is_chorus_line = trimmed.starts_with("**")
                    && trimmed.ends_with("**")
                    && trimmed.len() > 4
                    && !trimmed[2..trimmed.len() - 2].contains("**");
                blocks.push(
                    div()
                        .when(is_chorus_line, |d| {
                            d.pl(px(10.))
                                .border_l_2()
                                .border_color(with_alpha(theme.accent, 0.55))
                        })
                        .text_size(px(15.))
                        .line_height(px(24.))
                        .text_color(if is_chorus_line { theme.text_primary } else { theme.text_secondary })
                        .child(render_md_inline(trimmed, &theme))
                        .into_any_element(),
                );
            }
        }

        div()
            .id("md-viewer-scroll")
            .size_full()
            .overflow_y_scroll()
            .px(px(32.))
            .py(px(24.))
            .child(
                div()
                    .max_w(px(740.))
                    .mx_auto()
                    .pb(px(48.))
                    .flex()
                    .flex_col()
                    .gap(px(3.))
                    .children(blocks),
            )
            .into_any_element()
    }
}

/// `pock.code` — GPUI-Native Monospace Code & Plain-Text Viewer
pub struct CodeTextViewerExtension;

impl ViewerExtension for CodeTextViewerExtension {
    fn manifest(&self) -> ViewerManifest {
        ViewerManifest {
            id: "pock.code",
            name: "Code & Text",
            description: "Line-numbered monospace source and plain-text viewer for JSON, Rust, Go, TypeScript, YAML, SQL, CSV, and logs.",
            version: "1.0.0",
            author: "Pock Core",
            icon: IconName::Command,
            priority: 100,
            surfaces: ALL_SURFACES,
            small: SmallMode::Live,
            match_rule: MatchRule {
                extensions: &[
                    "txt", "md", "mdx", "json", "rs", "go", "ts", "tsx", "js", "jsx", "py",
                    "toml", "yaml", "yml", "sql", "css", "html", "xml", "csv", "tsv", "log",
                    "sh", "env", "dockerfile", "makefile", "lua",
                ],
                mimes: &["application/json", "application/xml", "application/javascript"],
                mime_prefixes: &["text/"],
                wildcard: false,
            },
        }
    }

    fn needs_text_body(&self) -> bool {
        true
    }

    fn render_gpui(
        &self,
        _file: &ViewerFile,
        text_content: Option<&str>,
        loading: bool,
        error: Option<&str>,
        cx: &App,
    ) -> AnyElement {
        let theme = cx.theme();
        if let Some(err) = error {
            return render_viewer_error(err, cx);
        }
        if loading || text_content.is_none() {
            return render_viewer_loading("Loading text content...", cx);
        }
        let body = text_content.unwrap_or_default();
        let rows: Vec<AnyElement> = body
            .lines()
            .take(800)
            .enumerate()
            .map(|(i, line)| {
                div()
                    .flex()
                    .gap(px(16.))
                    .py(px(1.))
                    .font_family(theme.font_mono)
                    .text_size(px(12.5))
                    .child(
                        div()
                            .w(px(40.))
                            .flex_none()
                            .text_color(theme.text_muted)
                            .child(format!("{:>4}", i + 1)),
                    )
                    .child(
                        div()
                            .flex_1()
                            .min_w_0()
                            .text_color(theme.text_primary)
                            .child(if line.is_empty() {
                                " ".to_string()
                            } else {
                                line.to_string()
                            }),
                    )
                    .into_any_element()
            })
            .collect();

        div()
            .id("code-viewer-scroll")
            .size_full()
            .overflow_y_scroll()
            .bg(theme.bg_inset)
            .p(px(18.))
            .child(div().flex().flex_col().children(rows))
            .into_any_element()
    }
}

/// `pock.info` — Universal File Inspector Fallback (matches any file when no rich viewer applies)
pub struct FileInfoViewerExtension;

impl ViewerExtension for FileInfoViewerExtension {
    fn manifest(&self) -> ViewerManifest {
        ViewerManifest {
            id: "pock.info",
            name: "File Inspector",
            description: "Universal metadata card and download panel for binary, 3D, CAD, or unrecognized file types.",
            version: "1.0.0",
            author: "Pock Core",
            icon: IconName::File,
            priority: 10,
            surfaces: ALL_SURFACES,
            small: SmallMode::Live,
            match_rule: MatchRule {
                extensions: &[],
                mimes: &[],
                mime_prefixes: &[],
                wildcard: true,
            },
        }
    }

    fn render_gpui(&self, file: &ViewerFile, _: Option<&str>, _: bool, _: Option<&str>, cx: &App) -> AnyElement {
        let theme = cx.theme();
        div()
            .size_full()
            .flex()
            .items_center()
            .justify_center()
            .p(px(28.))
            .child(
                div()
                    .w(px(420.))
                    .max_w(relative(0.92))
                    .p(px(24.))
                    .rounded(theme.radii.lg)
                    .rounded_smoothing_ios()
                    .bg(theme.bg_surface)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .flex()
                    .flex_col()
                    .items_center()
                    .gap(px(12.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_center()
                            .size(px(48.))
                            .rounded(theme.radii.md)
                            .bg(theme.accent_surface)
                            .border_1()
                            .border_color(theme.accent_border)
                            .child(icon(IconName::File, 22., theme.accent)),
                    )
                    .child(
                        div()
                            .text_size(px(16.))
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.text_primary)
                            .child(file.name.clone()),
                    )
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(12.))
                            .text_color(theme.text_muted)
                            .child(format!(
                                "{} · {}",
                                if file.mime.is_empty() { "application/octet-stream" } else { file.mime.as_str() },
                                pock_api::format_bytes(file.size)
                            )),
                    )
                    .child(
                        div()
                            .text_size(px(12.5))
                            .text_color(theme.text_secondary)
                            .child("Use Download above, or enable a matching viewer extension in Settings → Extensions."),
                    ),
            )
            .into_any_element()
    }
}

fn render_portal_backdrop(label: &str, name: &str, cx: &App) -> AnyElement {
    let theme = cx.theme();
    div()
        .size_full()
        .flex()
        .flex_col()
        .items_center()
        .justify_center()
        .gap(px(8.))
        .bg(hex(0x0D0D0C))
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(12.))
                .text_color(theme.text_muted)
                .child(format!("{label} · {name}")),
        )
        .into_any_element()
}

fn render_viewer_loading(msg: &str, cx: &App) -> AnyElement {
    let theme = cx.theme();
    div()
        .size_full()
        .flex()
        .items_center()
        .justify_center()
        .text_size(px(13.))
        .text_color(theme.text_muted)
        .child(msg.to_string())
        .into_any_element()
}

fn render_viewer_error(err: &str, cx: &App) -> AnyElement {
    let theme = cx.theme();
    div()
        .size_full()
        .flex()
        .items_center()
        .justify_center()
        .p(px(24.))
        .child(
            div()
                .p(px(16.))
                .rounded(theme.radii.md)
                .bg(theme.danger_soft)
                .border_1()
                .border_color(theme.danger)
                .text_size(px(13.))
                .text_color(theme.danger)
                .child(format!("Viewer error: {err}")),
        )
        .into_any_element()
}
