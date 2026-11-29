use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::icon::{IconName, icon};
use crate::theme::{Theme, ThemeExt, with_alpha};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Tone {
    #[default]
    Neutral,
    Accent,
    Success,
    Warning,
    Danger,
    Info,
}

impl Tone {
    pub fn colors(self, theme: &Theme) -> (Hsla, Hsla, Hsla) {
        match self {
            Self::Neutral => (
                theme.bg_surface_hover,
                theme.text_secondary,
                theme.border_default,
            ),
            Self::Accent => (theme.accent_soft, theme.accent, theme.accent_border),
            Self::Success => (
                theme.success_soft,
                theme.success,
                with_alpha(theme.success, 0.32),
            ),
            Self::Warning => (
                theme.warning_soft,
                theme.warning,
                with_alpha(theme.warning, 0.34),
            ),
            Self::Danger => (
                theme.danger_soft,
                theme.danger,
                with_alpha(theme.danger, 0.34),
            ),
            Self::Info => (theme.info_soft, theme.info, with_alpha(theme.info, 0.34)),
        }
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum BadgeVariant {
    #[default]
    Soft,
    Solid,
    Outline,
}

/// Compact status pill with optional live pulsing indicator dot and icon.
#[derive(IntoElement)]
pub struct Badge {
    label: SharedString,
    tone: Tone,
    variant: BadgeVariant,
    leading_icon: Option<IconName>,
    dot: bool,
    pulse_strength: Option<f32>,
}

impl Badge {
    pub fn new(label: impl Into<SharedString>) -> Self {
        Self {
            label: label.into(),
            tone: Tone::Neutral,
            variant: BadgeVariant::Soft,
            leading_icon: None,
            dot: false,
            pulse_strength: None,
        }
    }

    pub fn tone(mut self, tone: Tone) -> Self {
        self.tone = tone;
        self
    }

    pub fn variant(mut self, variant: BadgeVariant) -> Self {
        self.variant = variant;
        self
    }

    pub fn icon(mut self, ic: IconName) -> Self {
        self.leading_icon = Some(ic);
        self
    }

    pub fn dot(mut self, dot: bool) -> Self {
        self.dot = dot;
        self
    }

    /// Pass a `0.0..=1.0` sine wave from `motion::pulse_wave` for a live breathing dot.
    pub fn pulse(mut self, wave: f32) -> Self {
        self.dot = true;
        self.pulse_strength = Some(wave);
        self
    }
}

impl RenderOnce for Badge {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        let (soft_bg, fg, border) = self.tone.colors(theme);

        let (bg, text_c, border_c) = match self.variant {
            BadgeVariant::Soft => (soft_bg, fg, border),
            BadgeVariant::Solid => (
                if self.tone == Tone::Neutral {
                    theme.text_primary
                } else {
                    fg
                },
                if self.tone == Tone::Neutral {
                    theme.bg_canvas
                } else if theme.is_dark {
                    crate::theme::hex(0x0B0E14)
                } else {
                    gpui::white()
                },
                crate::theme::transparent(),
            ),
            BadgeVariant::Outline => (crate::theme::transparent(), fg, border),
        };

        let dot_color = match self.variant {
            BadgeVariant::Solid => text_c,
            _ => fg,
        };

        div()
            .inline_flex()
            .flex_none()
            .whitespace_nowrap()
            .items_center()
            .gap(px(5.))
            .h(px(22.))
            .px(px(8.))
            .rounded(theme.radii.pill)
            .bg(bg)
            .border_1()
            .border_color(border_c)
            .text_color(text_c)
            .text_size(theme.ty.sm)
            .font_weight(FontWeight::MEDIUM)
            .when(self.dot, |d| {
                let halo_alpha = self
                    .pulse_strength
                    .map(|w| 0.10 + 0.38 * w)
                    .unwrap_or(0.0);
                d.child(
                    div()
                        .relative()
                        .flex()
                        .items_center()
                        .justify_center()
                        .size(px(8.))
                        .when(self.pulse_strength.is_some(), |w| {
                            w.child(
                                div()
                                    .absolute()
                                    .size(px(8. + 4. * self.pulse_strength.unwrap_or(0.)))
                                    .rounded_full()
                                    .bg(with_alpha(dot_color, halo_alpha)),
                            )
                        })
                        .child(div().size(px(6.)).rounded_full().bg(dot_color)),
                )
            })
            .when_some(self.leading_icon, |d, ic| d.child(icon(ic, 12., text_c)))
            .child(self.label)
    }
}

type RemoveHandler = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>;

/// Drive-native tag chip supporting both plain labels (`approved`) and
/// structured `key:value` two-tone split chips (`project:alpha`, `status:final`).
#[derive(IntoElement)]
pub struct TagChip {
    id: ElementId,
    key: Option<SharedString>,
    value: SharedString,
    tone: Tone,
    on_remove: Option<RemoveHandler>,
}

impl TagChip {
    pub fn parse(id: impl Into<ElementId>, raw: &str) -> Self {
        if let Some((k, v)) = raw.split_once(':') {
            Self {
                id: id.into(),
                key: Some(k.to_string().into()),
                value: v.to_string().into(),
                tone: Tone::Neutral,
                on_remove: None,
            }
        } else {
            Self {
                id: id.into(),
                key: None,
                value: raw.to_string().into(),
                tone: Tone::Neutral,
                on_remove: None,
            }
        }
    }

    pub fn tone(mut self, tone: Tone) -> Self {
        self.tone = tone;
        self
    }

    pub fn on_remove(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_remove = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for TagChip {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let (soft_bg, fg, border) = self.tone.colors(&theme);

        div()
            .id(self.id)
            .inline_flex()
            .flex_none()
            .whitespace_nowrap()
            .items_center()
            .h(px(23.))
            .rounded(theme.radii.sm)
            .bg(soft_bg)
            .border_1()
            .border_color(border)
            .overflow_hidden()
            .text_size(theme.ty.sm)
            .when_some(self.key, |d, k| {
                d.child(
                    div()
                        .flex()
                        .items_center()
                        .h_full()
                        .px(px(6.5))
                        .bg(with_alpha(fg, if theme.is_dark { 0.14 } else { 0.08 }))
                        .border_r_1()
                        .border_color(border)
                        .font_family(theme.font_mono)
                        .text_size(px(11.5))
                        .text_color(theme.text_muted)
                        .font_weight(FontWeight::MEDIUM)
                        .child(k),
                )
            })
            .child(
                div()
                    .flex()
                    .items_center()
                    .px(px(7.))
                    .text_color(if self.tone == Tone::Neutral {
                        theme.text_primary
                    } else {
                        fg
                    })
                    .font_weight(FontWeight::MEDIUM)
                    .child(self.value),
            )
            .when_some(self.on_remove, |d, handler| {
                d.child(
                    div()
                        .id("rm")
                        .flex()
                        .items_center()
                        .justify_center()
                        .size(px(20.))
                        .mr(px(2.))
                        .rounded(theme.radii.sm)
                        .cursor_pointer()
                        .hover(|s| s.bg(theme.bg_surface_active))
                        .on_click(move |ev, w, cx| handler(ev, w, cx))
                        .child(icon(IconName::X, 11., theme.text_muted)),
                )
            })
    }
}
