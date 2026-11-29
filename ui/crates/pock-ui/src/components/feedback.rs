use gpui::{prelude::*, *};

use crate::icon::{IconName, icon};
use crate::theme::{ThemeExt, lerp_color, with_alpha};

/// Shimmering skeleton placeholder block (`wave` in 0.0..=1.0 from `motion::pulse_wave`).
#[derive(IntoElement)]
pub struct Skeleton {
    width: Length,
    height: Pixels,
    radius: Option<Pixels>,
    wave: f32,
}

impl Skeleton {
    pub fn new(width: impl Into<Length>, height: Pixels, wave: f32) -> Self {
        Self {
            width: width.into(),
            height,
            radius: None,
            wave: wave.clamp(0., 1.),
        }
    }

    pub fn radius(mut self, r: Pixels) -> Self {
        self.radius = Some(r);
        self
    }

    pub fn circle(size: Pixels, wave: f32) -> Self {
        Self {
            width: size.into(),
            height: size,
            radius: Some(px(999.)),
            wave: wave.clamp(0., 1.),
        }
    }
}

impl RenderOnce for Skeleton {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        let c1 = theme.bg_inset;
        let c2 = theme.bg_surface_active;
        let bg = lerp_color(c1, c2, self.wave * 0.85);

        div()
            .w(self.width)
            .h(self.height)
            .rounded(self.radius.unwrap_or(theme.radii.sm))
            .bg(bg)
    }
}

/// Polished empty-state card with radial icon halo, copy, and optional CTA slot.
#[derive(IntoElement)]
pub struct EmptyState {
    ic: IconName,
    title: SharedString,
    description: SharedString,
    action: Option<AnyElement>,
}

impl EmptyState {
    pub fn new(
        ic: IconName,
        title: impl Into<SharedString>,
        description: impl Into<SharedString>,
    ) -> Self {
        Self {
            ic,
            title: title.into(),
            description: description.into(),
            action: None,
        }
    }

    pub fn action(mut self, el: impl IntoElement) -> Self {
        self.action = Some(el.into_any_element());
        self
    }
}

impl RenderOnce for EmptyState {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        div()
            .flex()
            .flex_col()
            .items_center()
            .justify_center()
            .text_center()
            .gap(px(12.))
            .py(px(36.))
            .px(px(24.))
            .w_full()
            .rounded(theme.radii.lg)
            .bg(theme.bg_inset)
            .border_1()
            .border_color(theme.border_subtle)
            .child(
                div()
                    .flex()
                    .items_center()
                    .justify_center()
                    .size(px(54.))
                    .rounded(theme.radii.xl)
                    .bg(with_alpha(theme.accent, if theme.is_dark { 0.16 } else { 0.10 }))
                    .border_1()
                    .border_color(theme.accent_border)
                    .child(icon(self.ic, 24., theme.accent)),
            )
            .child(
                div()
                    .flex()
                    .flex_col()
                    .items_center()
                    .gap(px(4.))
                    .max_w(px(360.))
                    .child(
                        div()
                            .text_size(theme.ty.heading)
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.text_primary)
                            .child(self.title),
                    )
                    .child(
                        div()
                            .text_size(theme.ty.sm)
                            .text_color(theme.text_secondary)
                            .child(self.description),
                    ),
            )
            .when_some(self.action, |d, a| d.child(div().pt(px(4.)).child(a)))
    }
}
