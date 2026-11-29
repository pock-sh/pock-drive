pub mod components;
pub mod focus;
pub mod icon;
pub mod motion;
pub mod theme;

use std::borrow::Cow;

use gpui::{App, AssetSource, SharedString};
use rust_embed::RustEmbed;

pub use components::{
    avatar::{Avatar, AvatarSize, AvatarStack},
    badge::{Badge, BadgeVariant, TagChip, Tone},
    breadcrumb::Breadcrumb,
    button::{Button, ButtonGroup, ButtonSize, ButtonVariant},
    charts::{AreaChart, BarChart, BarColumn, ChartSeries, DonutChart, DonutSlice, Sparkline, TransferDirection, TransferRow, TransferStatus, TransferTelemetryChart},
    command_palette::{CommandItem, CommandPalette},
    dropzone::{Dropzone, DropzoneSize},
    transfer_dock::{DockTransferItem, TransferDock},
    feedback::{EmptyState, Skeleton},
    file_item::{DriveItemMeta, FileCard, FileKind, FileRow},
    graph::{EdgeKind, GraphCanvas, GraphEdge, GraphNode},
    input::{Input, InputSize},
    kbd::Kbd,
    menu::{ContextMenuOverlay, DropdownMenu, MenuEntry},
    overlay::{InspectorDrawer, Modal},
    progress::{ProgressBar, StorageMeter, StorageSegment},
    slider::Slider,
    surface::{Card, Elevation, divider, section_heading, v_divider},
    tabs::{SegmentItem, SegmentedControl, TabBar},
    toast::{Banner, ToastCard},
    toggle::{CheckState, Checkbox, RadioOption, Switch},
    tooltip::{CHART_HOVER_DELAY, PROLONGED_HOVER_DELAY, Tooltip, TooltipMetric, TooltipView},
};
pub use focus::{FocusGuard, FocusRing, bind_default_nav_keys, cycle_index, pock_nav};
pub use icon::{IconName, brand_logo, brand_logo_accent, render_boot_monolith, icon, icon_px, icon_with_pack, render_brand_mark};
pub use motion::{AnimatedFloat, Ease, TransitionKind, ViewTransition, loop_phase, motion_scale, pulse_wave};
pub use theme::{
    AccentPreset, BorderContrast, ButtonStyle, ActiveTheme, CanvasBackdrop, CardSize, CardStyle, Density, FontPairing, IconPack, LogoMark, LogoShape, MotionProfile, RadiusScale, ShaderIntensity, ShaderPreset, ShellLayout, SidebarMaterial, SidebarStyle, SurfaceStyle, Theme, ThemeConfig, ThemeExt, ThemeSkin, format_hex_rgb, hsla_to_rgb_f32, parse_hex_rgb,
    ThemePreset, ThemeType, hex, lerp_color, rgba_hex, transparent, with_alpha,
};

/// Embedded fonts & Lucide-style SVG icons bundled directly into both native and WASM builds.
#[derive(RustEmbed)]
#[folder = "assets/"]
pub struct PockAssets;

impl AssetSource for PockAssets {
    fn load(&self, path: &str) -> anyhow::Result<Option<Cow<'static, [u8]>>> {
        if let Some(rest) = path.strip_prefix("icons/") {
            if let Some((pack, file)) = rest.split_once('/') {
                let base_path = format!("icons/{file}");
                if let Some(f) = PockAssets::get(&base_path) {
                    if let Ok(svg_str) = std::str::from_utf8(&f.data) {
                        let styled = crate::icon::transform_svg_for_pack(svg_str, pack);
                        return Ok(Some(Cow::Owned(styled.into_bytes())));
                    }
                    return Ok(Some(f.data));
                }
            }
        }
        Ok(PockAssets::get(path).map(|f| f.data))
    }

    fn list(&self, path: &str) -> anyhow::Result<Vec<SharedString>> {
        Ok(PockAssets::iter()
            .filter(|p| p.starts_with(path))
            .map(|p| p.into_owned().into())
            .collect())
    }
}

/// Register fonts and initialize the default white-label theme on a GPUI `App`.
pub fn init_pock_ui(cx: &mut App, config: ThemeConfig) {
    let mut fonts = Vec::new();
    if let Some(f) = PockAssets::get("fonts/Inter.ttf") {
        fonts.push(f.data);
    }
    if let Some(f) = PockAssets::get("fonts/JetBrainsMono.ttf") {
        fonts.push(f.data);
    }
    if let Some(f) = PockAssets::get("fonts/PlayfairDisplay.ttf") {
        fonts.push(f.data);
    }
    if let Some(f) = PockAssets::get("fonts/SpaceGrotesk.ttf") {
        fonts.push(f.data);
    }
    if !fonts.is_empty() {
        let _ = cx.text_system().add_fonts(fonts);
    }
    cx.set_theme_config(config);
}

pub use components::progress::{LiveSpinner, ProcessingBanner, ProcessingBar, live_anim_phase};
