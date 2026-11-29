use std::time::Duration;

use gpui::{prelude::*, *};

use crate::{
    components::kbd::Kbd,
    theme::{with_alpha, ThemeExt},
};

/// Default prolonged-hover delay for standard UI tooltips (buttons, icons, controls).
pub const PROLONGED_HOVER_DELAY: Duration = Duration::from_millis(480);

/// Snappy hover delay for data-inspection tooltips on charts, plots, and graphs.
pub const CHART_HOVER_DELAY: Duration = Duration::from_millis(60);

/// A single key/value row inside a rich chart or graph tooltip.
#[derive(Clone, Debug)]
pub struct TooltipMetric {
    pub label: SharedString,
    pub value: SharedString,
    pub color: Option<Hsla>,
}

impl TooltipMetric {
    pub fn new(
        label: impl Into<SharedString>,
        value: impl Into<SharedString>,
        color: Option<Hsla>,
    ) -> Self {
        Self {
            label: label.into(),
            value: value.into(),
            color,
        }
    }
}

/// Frosted WebGPU tooltip view rendered via GPUI's native tooltip layer.
pub struct TooltipView {
    title: SharedString,
    subtitle: Option<SharedString>,
    shortcut: Option<Vec<&'static str>>,
    metrics: Vec<TooltipMetric>,
    footer: Option<SharedString>,
}

impl Render for TooltipView {
    fn render(&mut self, _window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let theme = cx.theme().clone();
        let glass_bg = with_alpha(
            theme.bg_surface_elevated,
            if theme.is_dark { 0.92 } else { 0.96 },
        );

        let is_rich = !self.metrics.is_empty();

        div()
            .font_family(theme.font_family)
            .text_color(theme.text_primary)
            .flex()
            .flex_col()
            .gap(px(if is_rich { 6. } else { 3. }))
            .px(px(if is_rich { 12. } else { 10. }))
            .py(px(if is_rich { 9. } else { 6. }))
            .min_w(px(if is_rich { 164. } else { 0. }))
            .max_w(px(280.))
            .rounded(theme.radii.md)
            .rounded_smoothing_ios()
            .bg(glass_bg)
            .backdrop_blur(px(18.))
            .border_1()
            .border_color(theme.border_strong)
            .shadow(theme.shadow_md())
            // Header row (title + optional shortcut chord)
            .child(
                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .child(
                        div()
                            .when(is_rich, |d| d.font_family(theme.font_mono))
                            .text_size(px(12.))
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.text_primary)
                            .child(self.title.clone()),
                    )
                    .when_some(self.shortcut.clone(), |d, keys| d.child(Kbd::chord(keys))),
            )
            .when_some(self.subtitle.clone(), |d, sub| {
                d.child(
                    div()
                        .text_size(px(11.5))
                        .text_color(theme.text_secondary)
                        .child(sub),
                )
            })
            // Optional structured metric rows for charts / plots / graphs
            .when(is_rich, |d| {
                d.child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(4.))
                        .pt(px(4.))
                        .border_t_1()
                        .border_color(theme.border_subtle)
                        .children(self.metrics.iter().map(|m| {
                            div()
                                .flex()
                                .items_center()
                                .justify_between()
                                .gap(px(14.))
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(6.))
                                        .when_some(m.color, |d, c| {
                                            d.child(div().size(px(7.)).rounded_full().bg(c))
                                        })
                                        .child(
                                            div()
                                                .text_size(px(11.5))
                                                .text_color(theme.text_secondary)
                                                .child(m.label.clone()),
                                        ),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(m.value.clone()),
                                )
                        })),
                )
            })
            .when_some(self.footer.clone(), |d, foot| {
                d.child(
                    div()
                        .pt(px(4.))
                        .border_t_1()
                        .border_color(theme.border_subtle)
                        .font_family(theme.font_mono)
                        .text_size(px(10.5))
                        .text_color(theme.text_muted)
                        .child(foot),
                )
            })
    }
}

/// Ergonomic constructors for GPUI `.tooltip(...)` builders.
pub struct Tooltip;

impl Tooltip {
    pub fn text(
        title: impl Into<SharedString>,
    ) -> impl Fn(&mut Window, &mut App) -> AnyView + 'static {
        let title = title.into();
        move |_, cx| {
            let t = title.clone();
            cx.new(|_| TooltipView {
                title: t,
                subtitle: None,
                shortcut: None,
                metrics: Vec::new(),
                footer: None,
            })
            .into()
        }
    }

    pub fn detail(
        title: impl Into<SharedString>,
        subtitle: impl Into<SharedString>,
    ) -> impl Fn(&mut Window, &mut App) -> AnyView + 'static {
        let title = title.into();
        let subtitle = subtitle.into();
        move |_, cx| {
            let t = title.clone();
            let s = subtitle.clone();
            cx.new(|_| TooltipView {
                title: t,
                subtitle: Some(s),
                shortcut: None,
                metrics: Vec::new(),
                footer: None,
            })
            .into()
        }
    }

    pub fn with_shortcut(
        title: impl Into<SharedString>,
        keys: impl IntoIterator<Item = &'static str>,
    ) -> impl Fn(&mut Window, &mut App) -> AnyView + 'static {
        let title = title.into();
        let shortcut: Vec<&'static str> = keys.into_iter().collect();
        move |_, cx| {
            let t = title.clone();
            let sc = shortcut.clone();
            cx.new(|_| TooltipView {
                title: t,
                subtitle: None,
                shortcut: Some(sc),
                metrics: Vec::new(),
                footer: None,
            })
            .into()
        }
    }

    pub fn chart(
        header: impl Into<SharedString>,
        metrics: Vec<TooltipMetric>,
        footer: Option<SharedString>,
    ) -> impl Fn(&mut Window, &mut App) -> AnyView + 'static {
        let title = header.into();
        move |_, cx| {
            let t = title.clone();
            let m = metrics.clone();
            let f = footer.clone();
            cx.new(|_| TooltipView {
                title: t,
                subtitle: None,
                shortcut: None,
                metrics: m,
                footer: f,
            })
            .into()
        }
    }
}
