use gpui::{prelude::*, *};

use crate::components::badge::Tone;
use crate::theme::{ThemeExt, with_alpha};

/// Smooth linear progress bar with optional specular shimmer sweep.
#[derive(IntoElement)]
pub struct ProgressBar {
    value: f32,
    tone: Tone,
    height: f32,
    shimmer_phase: Option<f32>,
    label: Option<SharedString>,
    detail: Option<SharedString>,
}

impl ProgressBar {
    pub fn new(value: f32) -> Self {
        Self {
            value: value.clamp(0., 1.),
            tone: Tone::Accent,
            height: 7.,
            shimmer_phase: None,
            label: None,
            detail: None,
        }
    }

    pub fn tone(mut self, tone: Tone) -> Self {
        self.tone = tone;
        self
    }

    pub fn height(mut self, h: f32) -> Self {
        self.height = h;
        self
    }

    /// Pass `0.0..1.0` from `motion::loop_phase` to enable a live specular highlight sweep.
    pub fn shimmer(mut self, phase: f32) -> Self {
        self.shimmer_phase = Some(phase);
        self
    }

    pub fn label(mut self, label: impl Into<SharedString>, detail: impl Into<SharedString>) -> Self {
        self.label = Some(label.into());
        self.detail = Some(detail.into());
        self
    }
}

impl RenderOnce for ProgressBar {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        let (_, fill, _) = self.tone.colors(theme);
        let fill = if self.tone == Tone::Neutral {
            theme.text_secondary
        } else {
            fill
        };

        div()
            .flex()
            .flex_col()
            .gap(px(6.))
            .w_full()
            .when(self.label.is_some(), |d| {
                d.child(
                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .text_size(theme.ty.sm)
                        .child(
                            div()
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(theme.text_primary)
                                .child(self.label.unwrap_or_default()),
                        )
                        .child(
                            div()
                                .text_color(theme.text_muted)
                                .child(self.detail.unwrap_or_default()),
                        ),
                )
            })
            .child(
                div()
                    .relative()
                    .w_full()
                    .h(px(self.height))
                    .rounded_full()
                    .bg(theme.bg_inset)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .overflow_hidden()
                    .child(
                        div()
                            .relative()
                            .h_full()
                            .w(relative(self.value))
                            .rounded_full()
                            .bg(fill)
                            .overflow_hidden()
                            .when_some(self.shimmer_phase, |bar, phase| {
                                bar.child(
                                    div()
                                        .absolute()
                                        .top_0()
                                        .bottom_0()
                                        .left(relative(-0.35 + phase * 1.65))
                                        .w(relative(0.32))
                                        .bg(with_alpha(gpui::white(), 0.28)),
                                )
                            }),
                    ),
            )
    }
}

#[derive(Clone)]
pub struct StorageSegment {
    pub label: SharedString,
    pub bytes_label: SharedString,
    pub fraction: f32,
    pub color: Hsla,
}

/// Multi-segment Drive storage quota bar with crisp legend pills.
#[derive(IntoElement)]
pub struct StorageMeter {
    title: SharedString,
    used_label: SharedString,
    segments: Vec<StorageSegment>,
}

impl StorageMeter {
    pub fn new(
        title: impl Into<SharedString>,
        used_label: impl Into<SharedString>,
        segments: Vec<StorageSegment>,
    ) -> Self {
        Self {
            title: title.into(),
            used_label: used_label.into(),
            segments,
        }
    }
}

impl RenderOnce for StorageMeter {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        div()
            .flex()
            .flex_col()
            .gap(px(10.))
            .w_full()
            .child(
                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .child(
                        div()
                            .text_size(theme.ty.body)
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.text_primary)
                            .child(self.title),
                    )
                    .child(
                        div()
                            .text_size(theme.ty.sm)
                            .text_color(theme.text_secondary)
                            .child(self.used_label),
                    ),
            )
            .child(
                div()
                    .flex()
                    .w_full()
                    .h(px(10.))
                    .gap(px(2.))
                    .p(px(1.5))
                    .rounded_full()
                    .bg(theme.bg_inset)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .overflow_hidden()
                    .children(self.segments.iter().map(|seg| {
                        div()
                            .h_full()
                            .w(relative(seg.fraction.clamp(0.01, 1.)))
                            .rounded_full()
                            .bg(seg.color)
                    })),
            )
            .child(
                div()
                    .flex()
                    .flex_wrap()
                    .gap(px(14.))
                    .children(self.segments.into_iter().map(|seg| {
                        div()
                            .flex()
                            .items_center()
                            .gap(px(6.))
                            .text_size(theme.ty.sm)
                            .child(div().size(px(8.)).rounded_full().bg(seg.color))
                            .child(
                                div()
                                    .font_weight(FontWeight::MEDIUM)
                                    .text_color(theme.text_primary)
                                    .child(seg.label),
                            )
                            .child(div().text_color(theme.text_muted).child(seg.bytes_label))
                    })),
            )
    }
}


/// Global monotonic 60fps animation phase in `[0.0, 1.0)` driven by `web_time::Instant`.
pub fn live_anim_phase(cycles_per_sec: f32) -> f32 {
    static CLOCK_START: std::sync::OnceLock<web_time::Instant> = std::sync::OnceLock::new();
    let t0 = CLOCK_START.get_or_init(web_time::Instant::now);
    let secs = web_time::Instant::now().saturating_duration_since(*t0).as_secs_f32();
    (secs * cycles_per_sec).fract()
}

/// Self-animating 60fps 8-dot orbital ring spinner in pure GPUI vector quads.
#[derive(IntoElement)]
pub struct LiveSpinner {
    size_px: f32,
    color: Option<Hsla>,
}

impl LiveSpinner {
    pub fn new(size_px: f32) -> Self {
        Self { size_px, color: None }
    }

    pub fn color(mut self, color: Hsla) -> Self {
        self.color = Some(color);
        self
    }
}

impl RenderOnce for LiveSpinner {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        window.request_animation_frame();
        let theme = cx.theme();
        let col = self.color.unwrap_or(theme.accent);
        let phase = live_anim_phase(1.1);
        let sz = self.size_px;
        canvas(
            |bounds, _, _| bounds,
            move |bounds, _, window, _| {
                let cx = f32::from(bounds.origin.x) + f32::from(bounds.size.width) * 0.5;
                let cy = f32::from(bounds.origin.y) + f32::from(bounds.size.height) * 0.5;
                let r = sz * 0.36;
                let dot_r = (sz * 0.105).max(1.4);
                for i in 0..8 {
                    let frac = i as f32 / 8.0;
                    let ang = frac * std::f32::consts::TAU;
                    let dist = (phase - frac).rem_euclid(1.0);
                    let intensity = (1.0 - dist).powi(2);
                    let alpha = 0.16 + 0.84 * intensity;
                    let dr = dot_r * (0.75 + 0.35 * intensity);
                    let dx = cx + r * ang.cos() - dr;
                    let dy = cy + r * ang.sin() - dr;
                    window.paint_quad(
                        PaintQuad::new(Bounds::new(
                            point(px(dx), px(dy)),
                            gpui::size(px(dr * 2.0), px(dr * 2.0)),
                        ))
                        .background(crate::theme::with_alpha(col, alpha))
                        .corner_radii(px(dr)),
                    );
                }
            },
        )
        .flex_none()
        .size(px(sz))
    }
}

/// Sleek 2.5px glowing accent progress beam sweeping smoothly across the container width at 60fps.
#[derive(IntoElement)]
pub struct ProcessingBar {
    active: bool,
    height_px: f32,
}

impl ProcessingBar {
    pub fn new(active: bool) -> Self {
        Self { active, height_px: 2.5 }
    }

    pub fn height(mut self, h: f32) -> Self {
        self.height_px = h;
        self
    }
}

impl RenderOnce for ProcessingBar {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        if !self.active {
            return div().h(px(0.)).w_full().into_any_element();
        }
        window.request_animation_frame();
        let theme = cx.theme().clone();
        let phase = live_anim_phase(0.82);
        let h = self.height_px;
        let accent = theme.accent;
        let track = crate::theme::with_alpha(accent, 0.14);

        canvas(
            |bounds, _, _| bounds,
            move |bounds, _, window, _| {
                let bx = f32::from(bounds.origin.x);
                let by = f32::from(bounds.origin.y);
                let bw = f32::from(bounds.size.width).max(1.0);
                let bh = f32::from(bounds.size.height).max(h);
                // Subtle base track
                window.paint_quad(
                    PaintQuad::new(Bounds::new(point(px(bx), px(by)), gpui::size(px(bw), px(bh))))
                        .background(track),
                );
                // Smooth ease-in-out sweeping beam
                let bar_w = bw * 0.34;
                let travel = bw + bar_w;
                let x = bx + phase * travel - bar_w;
                let vis_l = x.max(bx);
                let vis_r = (x + bar_w).min(bx + bw);
                if vis_r > vis_l {
                    window.paint_quad(
                        PaintQuad::new(Bounds::new(
                            point(px(vis_l), px(by)),
                            gpui::size(px(vis_r - vis_l), px(bh)),
                        ))
                        .background(accent)
                        .corner_radii(px(bh * 0.5)),
                    );
                }
            },
        )
        .w_full()
        .h(px(h))
        .into_any_element()
    }
}

/// Tactile inline processing status strip with a live 60fps orbital spinner and status copy.
#[derive(IntoElement)]
pub struct ProcessingBanner {
    label: SharedString,
    detail: Option<SharedString>,
}

impl ProcessingBanner {
    pub fn new(label: impl Into<SharedString>) -> Self {
        Self { label: label.into(), detail: None }
    }

    pub fn detail(mut self, detail: impl Into<SharedString>) -> Self {
        self.detail = Some(detail.into());
        self
    }
}

impl RenderOnce for ProcessingBanner {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        div()
            .flex()
            .items_center()
            .gap(px(10.))
            .px(px(13.))
            .py(px(10.))
            .rounded(theme.radii.md)
            .bg(theme.accent_surface)
            .border_1()
            .border_color(theme.accent_border)
            .child(LiveSpinner::new(18.).color(theme.accent))
            .child(
                div()
                    .flex_1()
                    .min_w_0()
                    .flex()
                    .flex_col()
                    .gap(px(2.))
                    .child(
                        div()
                            .text_size(px(12.5))
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.text_primary)
                            .child(self.label),
                    )
                    .when_some(self.detail, |d, det| {
                        d.child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.))
                                .text_color(theme.text_secondary)
                                .child(det),
                        )
                    }),
            )
    }
}
