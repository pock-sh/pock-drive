use std::sync::atomic::{AtomicU8, Ordering};
use gpui::{prelude::*, *};

static ACTIVE_ICON_PACK: AtomicU8 = AtomicU8::new(0);

pub fn set_active_icon_pack(pack: crate::theme::IconPack) {
    ACTIVE_ICON_PACK.store(pack.to_u8(), Ordering::Relaxed);
}

pub fn active_icon_pack() -> crate::theme::IconPack {
    crate::theme::IconPack::from_u8(ACTIVE_ICON_PACK.load(Ordering::Relaxed))
}

/// Transform a base Lucide SVG string on-the-fly for the chosen IconPack.
pub fn transform_svg_for_pack(svg: &str, pack_slug: &str) -> String {
    match pack_slug {
        "minimal" => svg
            .replace("stroke-width=\"1.65\"", "stroke-width=\"1.15\"")
            .replace("stroke-width=\"1.75\"", "stroke-width=\"1.15\"")
            .replace("stroke-width=\"2\"", "stroke-width=\"1.15\""),
        "bold" => svg
            .replace("stroke-width=\"1.65\"", "stroke-width=\"2.35\"")
            .replace("stroke-width=\"1.75\"", "stroke-width=\"2.35\"")
            .replace("stroke-width=\"2\"", "stroke-width=\"2.45\""),
        "duotone" => svg
            .replace("fill=\"none\"", "fill=\"black\" fill-opacity=\"0.20\"")
            .replace("stroke-width=\"1.65\"", "stroke-width=\"1.7\""),
        "sharp" => svg
            .replace("stroke-linecap=\"round\"", "stroke-linecap=\"square\"")
            .replace("stroke-linejoin=\"round\"", "stroke-linejoin=\"miter\"")
            .replace("stroke-width=\"1.65\"", "stroke-width=\"1.8\"")
            .replace("rx=\"2\"", "rx=\"0\"")
            .replace("rx=\"3\"", "rx=\"0\""),
        "solid" => svg
            .replace("fill=\"none\"", "fill=\"black\" fill-opacity=\"0.86\"")
            .replace("stroke-width=\"1.65\"", "stroke-width=\"1.35\""),
        _ => svg.to_string(),
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum IconName {
    Folder,
    FolderPlus,
    File,
    FileText,
    Image,
    Video,
    Cube,
    Database,
    Search,
    Upload,
    Download,
    Share,
    Link,
    Star,
    Pin,
    Tag,
    Trash,
    Lock,
    Check,
    Minus,
    X,
    Plus,
    ChevronRight,
    ChevronDown,
    MoreHorizontal,
    Grid,
    List,
    Sliders,
    Sun,
    Moon,
    Palette,
    Sparkles,
    Copy,
    Eye,
    Info,
    AlertTriangle,
    CheckCircle,
    Bell,
    User,
    HardDrive,
    Cloud,
    RefreshCw,
    Command,
    Layers,
    Activity,
    Pause,
    Play,
    PockLogo,
}

impl IconName {
    pub fn path(self) -> &'static str {
        match self {
            Self::Folder => "icons/folder.svg",
            Self::FolderPlus => "icons/folder-plus.svg",
            Self::File => "icons/file.svg",
            Self::FileText => "icons/file-text.svg",
            Self::Image => "icons/image.svg",
            Self::Video => "icons/video.svg",
            Self::Cube => "icons/cube.svg",
            Self::Database => "icons/database.svg",
            Self::Search => "icons/search.svg",
            Self::Upload => "icons/upload.svg",
            Self::Download => "icons/download.svg",
            Self::Share => "icons/share.svg",
            Self::Link => "icons/link.svg",
            Self::Star => "icons/star.svg",
            Self::Pin => "icons/pin.svg",
            Self::Tag => "icons/tag.svg",
            Self::Trash => "icons/trash.svg",
            Self::Lock => "icons/lock.svg",
            Self::Check => "icons/check.svg",
            Self::Minus => "icons/minus.svg",
            Self::X => "icons/x.svg",
            Self::Plus => "icons/plus.svg",
            Self::ChevronRight => "icons/chevron-right.svg",
            Self::ChevronDown => "icons/chevron-down.svg",
            Self::MoreHorizontal => "icons/more-horizontal.svg",
            Self::Grid => "icons/grid.svg",
            Self::List => "icons/list.svg",
            Self::Sliders => "icons/sliders.svg",
            Self::Sun => "icons/sun.svg",
            Self::Moon => "icons/moon.svg",
            Self::Palette => "icons/palette.svg",
            Self::Sparkles => "icons/sparkles.svg",
            Self::Copy => "icons/copy.svg",
            Self::Eye => "icons/eye.svg",
            Self::Info => "icons/info.svg",
            Self::AlertTriangle => "icons/alert-triangle.svg",
            Self::CheckCircle => "icons/check-circle.svg",
            Self::Bell => "icons/bell.svg",
            Self::User => "icons/user.svg",
            Self::HardDrive => "icons/hard-drive.svg",
            Self::Cloud => "icons/cloud.svg",
            Self::RefreshCw => "icons/refresh-cw.svg",
            Self::Command => "icons/command.svg",
            Self::Layers => "icons/layers.svg",
            Self::Activity => "icons/activity.svg",
            Self::Pause => "icons/pause.svg",
            Self::Play => "icons/play.svg",
            Self::PockLogo => "icons/pock-logo.svg",
        }
    }
}

impl IconName {
    pub fn path_for_pack(self, pack: crate::theme::IconPack) -> SharedString {
        if self == Self::PockLogo || pack == crate::theme::IconPack::Lucide {
            return SharedString::from(self.path());
        }
        let file = self.path().strip_prefix("icons/").unwrap_or(self.path());
        SharedString::from(format!("icons/{}/{file}", pack.slug()))
    }
}

pub fn icon_with_pack(name: IconName, pack: crate::theme::IconPack, size: f32, color: Hsla) -> Svg {
    svg()
        .path(name.path_for_pack(pack))
        .size(px(size))
        .flex_none()
        .text_color(color)
}

pub fn icon(name: IconName, size: f32, color: Hsla) -> Svg {
    icon_with_pack(name, active_icon_pack(), size, color)
}

pub fn icon_px(name: IconName, size: Pixels, color: Hsla) -> Svg {
    svg()
        .path(name.path_for_pack(active_icon_pack()))
        .size(size)
        .flex_none()
        .text_color(color)
}

/// Render the signature Logo A ("Pocket Monolith") as pure crisp SVG inside an obsidian squircle.
/// Uses the default emerald accent (`#10B981`); use `brand_logo_accent` or `render_brand_mark`
/// for live theme-accent customization.
pub fn brand_logo(size: f32) -> Div {
    brand_logo_accent(size, hsla(228. / 360., 1.0, 0.58, 1.0))
}

/// Pure vector SVG Logo A ("Pocket Monolith") dynamically colored by any customizable accent color.
pub fn brand_logo_accent(size: f32, accent: Hsla) -> Div {
    use crate::theme::with_alpha;
    let radius = (size * 0.24).clamp(5.0, 18.0);
    let glyph = (size * 0.68).max(12.0);
    let bg = linear_gradient(
        145.,
        linear_color_stop(rgb(0x14141a), 0.0),
        linear_color_stop(rgb(0x08080b), 1.0),
    );
    let sheen = linear_gradient(
        135.,
        linear_color_stop(with_alpha(accent, 0.24), 0.0),
        linear_color_stop(with_alpha(accent, 0.0), 0.62),
    );
    div()
        .relative()
        .flex_none()
        .size(px(size))
        .rounded(px(radius))
        .overflow_hidden()
        .bg(bg)
        .border_1()
        .border_color(with_alpha(accent, 0.36))
        .flex()
        .items_center()
        .justify_center()
        .child(div().absolute().inset(px(1.)).rounded(px((radius - 1.0).max(0.0))).bg(sheen))
        .child(
            svg()
                .path(IconName::PockLogo.path())
                .size(px(glyph))
                .flex_none()
                .text_color(accent),
        )
}

/// Live 60fps GPU-animated Logo A ("Pocket Monolith") Boot Sequence.
/// Renders procedural orbital calibration rings, radial volumetric bloom, 45-degree specular shader beam,
/// and progressive pocket-slit ignition — 100% pure vector + SVG, dynamically colored by `accent`.
pub fn render_boot_monolith(
    elapsed_secs: f32,
    logo_size: f32,
    accent: Hsla,
    is_dark: bool,
) -> Div {
    use crate::theme::with_alpha;

    let t = elapsed_secs.max(0.0);
    let fade = (t / 0.22).clamp(0.0, 1.0);
    // Smooth architectural 2px hairline indeterminate progress bar
    let track_w = (logo_size * 2.1).clamp(116.0, 180.0);
    let bar_w = track_w * 0.34;
    let cycle = (t * 0.95) % 1.0;
    // Cubic ease-in-out sweep across the hairline track
    let eased = if cycle < 0.5 {
        4.0 * cycle * cycle * cycle
    } else {
        1.0 - (-2.0 * cycle + 2.0).powi(3) * 0.5
    };
    let bar_x = (track_w - bar_w) * eased;

    let card_sz = (logo_size * 0.72).clamp(44.0, 60.0);
    let glyph = card_sz * 0.58;
    let bg_tile = if is_dark { rgb(0x0E0E12) } else { rgb(0xF4F4F5) };
    let border_col = if is_dark { rgb(0x27272A) } else { rgb(0xD4D4D8) };
    let track_bg = if is_dark { rgb(0x18181F) } else { rgb(0xE4E4E7) };

    div()
        .flex()
        .flex_col()
        .items_center()
        .gap(px(16.))
        .opacity(fade)
        .child(
            div()
                .flex()
                .items_center()
                .justify_center()
                .size(px(card_sz))
                .rounded(px(8.))
                .bg(bg_tile)
                .border_1()
                .border_color(border_col)
                .child(
                    svg()
                        .path(IconName::PockLogo.path())
                        .size(px(glyph))
                        .flex_none()
                        .text_color(if is_dark { rgb(0xFAFAFA) } else { rgb(0x09090B) }),
                ),
        )
        .child(
            div()
                .relative()
                .w(px(track_w))
                .h(px(2.))
                .rounded_full()
                .overflow_hidden()
                .bg(track_bg)
                .child(
                    div()
                        .absolute()
                        .top_0()
                        .bottom_0()
                        .left(px(bar_x))
                        .w(px(bar_w))
                        .rounded_full()
                        .bg(with_alpha(accent, 0.95)),
                ),
        )
}

/// Render the customizable workspace brand emblem (pure SVG Logo A, geometric marks, or custom image).
pub fn render_brand_mark(
    mark: crate::theme::LogoMark,
    shape: crate::theme::LogoShape,
    size: f32,
    brand_name: &str,
    custom_img: Option<std::sync::Arc<gpui::RenderImage>>,
    theme: &crate::theme::Theme,
) -> Div {
    use crate::theme::{LogoMark, LogoShape, with_alpha};

    let radius = match shape {
        LogoShape::Rounded => (size * 0.24).clamp(4.0, 14.0),
        LogoShape::Circle => size * 0.5,
        LogoShape::Square => 2.0,
        LogoShape::Bare => 0.0,
    };

    let mut frame = div()
        .flex_none()
        .size(px(size))
        .flex()
        .items_center()
        .justify_center()
        .overflow_hidden();

    if shape != LogoShape::Bare {
        frame = frame.rounded(px(radius));
    }

    if mark == LogoMark::Custom {
        if let Some(img_arc) = custom_img {
            return frame
                .when(shape != LogoShape::Bare, |d| {
                    d.border_1().border_color(theme.border_strong)
                })
                .child(img(img_arc).size_full().rounded(px(radius)).object_fit(ObjectFit::Cover));
        }
    }

    match mark {
        LogoMark::PockTesseract | LogoMark::Custom => {
            let glyph = (size * 0.68).max(12.0);
            if shape == LogoShape::Bare {
                return frame.child(
                    svg()
                        .path(IconName::PockLogo.path())
                        .size(px(size * 0.86))
                        .flex_none()
                        .text_color(theme.accent),
                );
            }
            let bg = linear_gradient(
                145.,
                linear_color_stop(rgb(0x14141a), 0.0),
                linear_color_stop(rgb(0x08080b), 1.0),
            );
            let sheen = linear_gradient(
                135.,
                linear_color_stop(with_alpha(theme.accent, 0.24), 0.0),
                linear_color_stop(with_alpha(theme.accent, 0.0), 0.62),
            );
            frame
                .relative()
                .bg(bg)
                .border_1()
                .border_color(with_alpha(theme.accent, 0.36))
                .child(div().absolute().inset(px(1.)).rounded(px((radius - 1.0).max(0.0))).bg(sheen))
                .child(
                    svg()
                        .path(IconName::PockLogo.path())
                        .size(px(glyph))
                        .flex_none()
                        .text_color(theme.accent),
                )
        }
        LogoMark::Monogram => {
            let initials: String = brand_name
                .split_whitespace()
                .filter_map(|w| w.chars().next())
                .take(2)
                .collect::<String>()
                .to_uppercase();
            let glyph = if initials.is_empty() { "P".to_string() } else { initials };
            let bg = if shape == LogoShape::Bare {
                crate::theme::transparent()
            } else {
                theme.accent
            };
            let fg = if shape == LogoShape::Bare {
                theme.accent
            } else {
                theme.accent_fg
            };
            frame
                .bg(bg)
                .font_family(theme.font_display)
                .text_size(px((size * 0.46).max(11.)))
                .font_weight(gpui::FontWeight::BOLD)
                .text_color(fg)
                .child(glyph)
        }
        LogoMark::Prism => {
            let inner = (size * 0.46).max(10.);
            frame
                .when(shape != LogoShape::Bare, |d| {
                    d.bg(with_alpha(theme.accent, 0.16))
                        .border_1()
                        .border_color(with_alpha(theme.accent, 0.55))
                })
                .child(
                    div()
                        .relative()
                        .size(px(inner))
                        .child(
                            div()
                                .absolute()
                                .inset_0()
                                .rounded(px(2.))
                                .border_2()
                                .border_color(theme.accent),
                        )
                        .child(
                            div()
                                .absolute()
                                .top(px(inner * 0.28))
                                .left(px(inner * 0.28))
                                .size(px(inner * 0.44))
                                .rounded(px(1.5))
                                .bg(theme.accent),
                        ),
                )
        }
        LogoMark::Orbit => {
            let outer = (size * 0.64).max(14.);
            let core = (size * 0.24).max(5.);
            frame
                .when(shape != LogoShape::Bare, |d| {
                    d.bg(with_alpha(theme.bg_surface, 0.9))
                        .border_1()
                        .border_color(with_alpha(theme.accent, 0.45))
                })
                .child(
                    div()
                        .relative()
                        .size(px(outer))
                        .rounded_full()
                        .border_2()
                        .border_color(theme.accent)
                        .flex()
                        .items_center()
                        .justify_center()
                        .child(div().size(px(core)).rounded_full().bg(theme.accent)),
                )
        }
        LogoMark::Terminal => {
            frame
                .when(shape != LogoShape::Bare, |d| {
                    d.bg(if theme.is_dark { theme.bg_surface } else { theme.text_primary })
                        .border_1()
                        .border_color(theme.accent)
                })
                .font_family(theme.font_mono)
                .text_size(px((size * 0.42).max(10.)))
                .font_weight(gpui::FontWeight::BOLD)
                .text_color(theme.accent)
                .child(">_")
        }
        LogoMark::Aperture => {
            let dot = (size * 0.18).max(4.);
            let dot_col = if shape == LogoShape::Bare { theme.accent } else { theme.accent_fg };
            frame
                .when(shape != LogoShape::Bare, |d| {
                    d.bg(theme.accent)
                })
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(2.5))
                        .child(
                            div()
                                .flex()
                                .gap(px(2.5))
                                .child(div().size(px(dot)).rounded_full().bg(dot_col))
                                .child(div().size(px(dot)).rounded_full().bg(with_alpha(dot_col, 0.45))),
                        )
                        .child(
                            div()
                                .flex()
                                .gap(px(2.5))
                                .child(div().size(px(dot)).rounded_full().bg(with_alpha(dot_col, 0.45)))
                                .child(div().size(px(dot)).rounded_full().bg(dot_col)),
                        ),
                )
        }
    }
}
