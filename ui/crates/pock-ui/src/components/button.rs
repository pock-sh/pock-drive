use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::icon::{IconName, icon};
use crate::theme::{Theme, ThemeExt, with_alpha};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum ButtonVariant {
    #[default]
    Primary,
    Secondary,
    Soft,
    Outline,
    Ghost,
    Danger,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum ButtonSize {
    Xs,
    Sm,
    #[default]
    Md,
    Lg,
}

type ClickHandler = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>;

/// Highly customizable, tactile button with hover/press feedback, loading state,
/// leading/trailing icons, and theme-token overrides.
#[derive(IntoElement)]
pub struct Button {
    id: ElementId,
    label: Option<SharedString>,
    variant: ButtonVariant,
    size: ButtonSize,
    leading: Option<IconName>,
    trailing: Option<IconName>,
    disabled: bool,
    loading: bool,
    selected: bool,
    full_width: bool,
    pill: bool,
    custom_bg: Option<Hsla>,
    custom_fg: Option<Hsla>,
    custom_radius: Option<Pixels>,
    loading_phase: f32,
    tooltip_text: Option<SharedString>,
    tooltip_shortcut: Option<Vec<&'static str>>,
    on_click: Option<ClickHandler>,
}

impl Button {
    pub fn new(id: impl Into<ElementId>, label: impl Into<SharedString>) -> Self {
        Self {
            id: id.into(),
            label: Some(label.into()),
            variant: ButtonVariant::Primary,
            size: ButtonSize::Md,
            leading: None,
            trailing: None,
            disabled: false,
            loading: false,
            selected: false,
            full_width: false,
            pill: false,
            custom_bg: None,
            custom_fg: None,
            custom_radius: None,
            loading_phase: 0.,
            tooltip_text: None,
            tooltip_shortcut: None,
            on_click: None,
        }
    }

    pub fn icon_only(id: impl Into<ElementId>, ic: IconName) -> Self {
        Self {
            id: id.into(),
            label: None,
            variant: ButtonVariant::Ghost,
            size: ButtonSize::Md,
            leading: Some(ic),
            trailing: None,
            disabled: false,
            loading: false,
            selected: false,
            full_width: false,
            pill: false,
            custom_bg: None,
            custom_fg: None,
            custom_radius: None,
            loading_phase: 0.,
            tooltip_text: None,
            tooltip_shortcut: None,
            on_click: None,
        }
    }

    pub fn variant(mut self, variant: ButtonVariant) -> Self {
        self.variant = variant;
        self
    }

    pub fn size(mut self, size: ButtonSize) -> Self {
        self.size = size;
        self
    }

    pub fn leading_icon(mut self, ic: IconName) -> Self {
        self.leading = Some(ic);
        self
    }

    pub fn trailing_icon(mut self, ic: IconName) -> Self {
        self.trailing = Some(ic);
        self
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        self.disabled = disabled;
        self
    }

    pub fn loading(mut self, loading: bool, phase: f32) -> Self {
        self.loading = loading;
        self.loading_phase = phase;
        self
    }

    pub fn selected(mut self, selected: bool) -> Self {
        self.selected = selected;
        self
    }

    pub fn full_width(mut self, full: bool) -> Self {
        self.full_width = full;
        self
    }

    pub fn pill(mut self, pill: bool) -> Self {
        self.pill = pill;
        self
    }

    pub fn custom_bg(mut self, bg: Hsla) -> Self {
        self.custom_bg = Some(bg);
        self
    }

    pub fn custom_fg(mut self, fg: Hsla) -> Self {
        self.custom_fg = Some(fg);
        self
    }

    pub fn custom_radius(mut self, r: Pixels) -> Self {
        self.custom_radius = Some(r);
        self
    }

    pub fn tooltip(mut self, text: impl Into<SharedString>) -> Self {
        self.tooltip_text = Some(text.into());
        self
    }

    pub fn tooltip_shortcut(
        mut self,
        text: impl Into<SharedString>,
        keys: impl IntoIterator<Item = &'static str>,
    ) -> Self {
        self.tooltip_text = Some(text.into());
        self.tooltip_shortcut = Some(keys.into_iter().collect());
        self
    }

    pub fn on_click(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_click = Some(Rc::new(handler));
        self
    }

    fn metrics(&self, theme: &Theme) -> (Pixels, Pixels, f32, f32) {
        let s = theme.density_scale;
        match self.size {
            ButtonSize::Xs => (px((24. * s).round()), px((8. * s).round()), 13., 13.5),
            ButtonSize::Sm => (px((30. * s).round()), px((11. * s).round()), 13., 14.5),
            ButtonSize::Md => (px((36. * s).round()), px((14. * s).round()), 14., 15.5),
            ButtonSize::Lg => (px((42. * s).round()), px((18. * s).round()), 14., 16.5),
        }
    }
}

impl RenderOnce for Button {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let (h, px_pad, font_px, icon_px) = self.metrics(&theme);
        let is_icon_only = self.label.is_none();
        let radius = if self.pill {
            theme.radii.pill
        } else if let Some(r) = self.custom_radius {
            r
        } else {
            match self.size {
                ButtonSize::Xs | ButtonSize::Sm => theme.radii.sm,
                ButtonSize::Md => theme.radii.md,
                ButtonSize::Lg => theme.radii.lg,
            }
        };

        let (bg, bg_hover, bg_active, fg, border, has_shadow) = match self.variant {
            ButtonVariant::Primary => (
                theme.accent,
                theme.accent_hover,
                with_alpha(theme.accent_hover, 0.88),
                theme.accent_fg,
                with_alpha(theme.accent_fg, 0.14),
                true,
            ),
            ButtonVariant::Secondary => (
                theme.bg_surface_elevated,
                theme.bg_surface_hover,
                theme.bg_surface_active,
                theme.text_primary,
                theme.border_default,
                true,
            ),
            ButtonVariant::Soft => (
                theme.accent_surface,
                with_alpha(theme.accent, if theme.is_dark { 0.24 } else { 0.16 }),
                with_alpha(theme.accent, if theme.is_dark { 0.32 } else { 0.22 }),
                theme.accent,
                theme.accent_border,
                false,
            ),
            ButtonVariant::Outline => (
                crate::theme::transparent(),
                theme.bg_surface_hover,
                theme.bg_surface_active,
                theme.text_primary,
                theme.border_strong,
                false,
            ),
            ButtonVariant::Ghost => (
                if self.selected {
                    theme.accent_soft
                } else {
                    crate::theme::transparent()
                },
                theme.bg_surface_hover,
                theme.bg_surface_active,
                if self.selected {
                    theme.accent
                } else {
                    theme.text_secondary
                },
                crate::theme::transparent(),
                false,
            ),
            ButtonVariant::Danger => (
                theme.danger,
                with_alpha(theme.danger, 0.88),
                with_alpha(theme.danger, 0.78),
                gpui::white(),
                with_alpha(gpui::white(), 0.16),
                true,
            ),
        };

        let bg = self.custom_bg.unwrap_or(bg);
        let fg = self.custom_fg.unwrap_or(fg);
        let interactive = !self.disabled && !self.loading;

        let mut el = div()
            .id(self.id)
            .flex()
            .items_center()
            .justify_center()
            .gap(px(6.))
            .h(h)
            .when(is_icon_only, |d| d.w(h))
            .when(!is_icon_only, |d| d.px(px_pad))
            .when(self.full_width, |d| d.w_full())
            .rounded(radius)
            .rounded_smoothing_ios()
            .when(
                self.variant == ButtonVariant::Primary
                    && self.custom_bg.is_none()
                    && theme.config.button_style == crate::theme::ButtonStyle::Gradient,
                |d| {
                    d.bg(
                        linear_gradient(
                            180.,
                            linear_color_stop(bg_hover, 0.),
                            linear_color_stop(bg, 1.),
                        )
                        .color_space(ColorSpace::Oklab),
                    )
                },
            )
            .when(
                self.variant == ButtonVariant::Primary
                    && self.custom_bg.is_none()
                    && theme.config.button_style == crate::theme::ButtonStyle::Outline,
                |d| d.bg(theme.accent_surface).border_color(theme.accent).text_color(theme.accent),
            )
            .when(
                self.variant != ButtonVariant::Primary
                    || self.custom_bg.is_some()
                    || theme.config.button_style == crate::theme::ButtonStyle::Flat,
                |d| d.bg(bg),
            )
            .border_1()
            .border_color(border)
            .text_color(fg)
            .text_size(px(font_px))
            .font_weight(FontWeight::MEDIUM)
            .when(has_shadow && interactive, |d| d.shadow(theme.shadow_sm()))
            .when(!interactive, |d| d.opacity(if self.loading { 0.86 } else { 0.50 }))
            .when(interactive, |d| {
                d.cursor_pointer()
                    .hover(move |s| {
                        if self.variant == ButtonVariant::Ghost {
                            s.bg(bg_hover).text_color(theme.text_primary)
                        } else {
                            s.bg(bg_hover)
                        }
                    })
                    .active(move |s| s.bg(bg_active).top(px(1.)))
            });
        if let Some(tip) = self.tooltip_text {
            el = el.tooltip_show_delay(crate::components::tooltip::PROLONGED_HOVER_DELAY);
            if let Some(keys) = self.tooltip_shortcut {
                el = el.tooltip(crate::components::tooltip::Tooltip::with_shortcut(tip, keys));
            } else {
                el = el.tooltip(crate::components::tooltip::Tooltip::text(tip));
            }
        }

        if let (Some(handler), true) = (self.on_click, interactive) {
            el = el.on_click(move |ev, window, cx| handler(ev, window, cx));
        }

        if self.loading {
            // Self-driving 60fps tactile wave loader (never frozen!)
            window.request_animation_frame();
            let phase = crate::components::progress::live_anim_phase(1.25);
            let dot = |offset: f32| {
                let p = (phase + offset).fract();
                let wave = 0.5 - 0.5 * (p * std::f32::consts::TAU).cos();
                let a = 0.30 + 0.70 * wave;
                let dy = -2.2 * wave;
                let sz = 4.2 + 1.0 * wave;
                div()
                    .relative()
                    .top(px(dy))
                    .size(px(sz))
                    .rounded_full()
                    .bg(with_alpha(fg, a))
            };
            el = el.child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(3.5))
                    .child(dot(0.0))
                    .child(dot(0.28))
                    .child(dot(0.56)),
            );
        } else if let Some(ic) = self.leading {
            el = el.child(icon(ic, icon_px, fg));
        }

        if let Some(label) = self.label {
            el = el.child(label);
        }

        if !self.loading {
            if let Some(ic) = self.trailing {
                el = el.child(icon(ic, icon_px, fg));
            }
        }

        el
    }
}

/// Visual container grouping related toolbar actions with a shared outer frame.
#[derive(IntoElement)]
pub struct ButtonGroup {
    children: Vec<AnyElement>,
}

impl ButtonGroup {
    pub fn new() -> Self {
        Self { children: Vec::new() }
    }

    pub fn child(mut self, el: impl IntoElement) -> Self {
        self.children.push(el.into_any_element());
        self
    }
}

impl Default for ButtonGroup {
    fn default() -> Self {
        Self::new()
    }
}

impl RenderOnce for ButtonGroup {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        div()
            .flex()
            .items_center()
            .gap(px(2.))
            .p(px(3.))
            .rounded(theme.radii.md)
            .bg(theme.bg_inset)
            .border_1()
            .border_color(theme.border_subtle)
            .children(self.children)
    }
}
