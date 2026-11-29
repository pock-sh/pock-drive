use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::icon::{IconName, icon};
use crate::theme::{ThemeExt, lerp_color, with_alpha};

type ToggleHandler = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>;

/// Tactile animated switch: pass a continuous `progress` in `0.0..=1.0`
/// (driven by `AnimatedFloat`) for fluid spring thumb travel & track tinting.
#[derive(IntoElement)]
pub struct Switch {
    id: ElementId,
    progress: f32,
    label: Option<SharedString>,
    description: Option<SharedString>,
    disabled: bool,
    on_toggle: Option<ToggleHandler>,
}

impl Switch {
    pub fn new(id: impl Into<ElementId>, progress: f32) -> Self {
        Self {
            id: id.into(),
            progress: progress.clamp(0., 1.),
            label: None,
            description: None,
            disabled: false,
            on_toggle: None,
        }
    }

    pub fn label(mut self, label: impl Into<SharedString>) -> Self {
        self.label = Some(label.into());
        self
    }

    pub fn description(mut self, desc: impl Into<SharedString>) -> Self {
        self.description = Some(desc.into());
        self
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        self.disabled = disabled;
        self
    }

    pub fn on_toggle(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_toggle = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for Switch {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let t = self.progress;
        let track_w = 40.0_f32;
        let track_h = 22.0_f32;
        let thumb_sz = 16.0_f32;
        let pad = 3.0_f32;
        let travel = track_w - thumb_sz - pad * 2.0;

        let track_off = if theme.is_dark {
            theme.bg_surface_active
        } else {
            theme.border_strong
        };
        let track_bg = lerp_color(track_off, theme.accent, t);
        let border = lerp_color(theme.border_default, theme.accent_border, t);

        // Slight horizontal stretch mid-flight for tactile spring feel!
        let stretch = (t * (1. - t) * 4.).clamp(0., 1.) * 3.0;
        let thumb_w = thumb_sz + stretch;
        let thumb_x = pad + travel * t - stretch * t;

        let mut row = div()
            .id(self.id)
            .flex()
            .items_center()
            .gap(px(10.))
            .when(self.disabled, |d| d.opacity(0.5))
            .when(!self.disabled, |d| d.cursor_pointer());

        if let (Some(handler), false) = (self.on_toggle, self.disabled) {
            row = row.on_click(move |ev, w, cx| handler(ev, w, cx));
        }

        row.child(
            div()
                .relative()
                .flex_none()
                .w(px(track_w))
                .h(px(track_h))
                .rounded_full()
                .bg(track_bg)
                .border_1()
                .border_color(border)
                .child(
                    div()
                        .absolute()
                        .top(px(pad - 1.))
                        .left(px(thumb_x))
                        .w(px(thumb_w))
                        .h(px(thumb_sz))
                        .rounded_full()
                        .bg(gpui::white())
                        .shadow(theme.shadow_sm()),
                ),
        )
        .when(self.label.is_some() || self.description.is_some(), |d| {
            d.child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(1.))
                    .when_some(self.label, |c, l| {
                        c.child(
                            div()
                                .text_size(theme.ty.body)
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(theme.text_primary)
                                .child(l),
                        )
                    })
                    .when_some(self.description, |c, desc| {
                        c.child(
                            div()
                                .text_size(theme.ty.sm)
                                .text_color(theme.text_muted)
                                .child(desc),
                        )
                    }),
            )
        })
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum CheckState {
    Unchecked,
    Checked,
    Indeterminate,
}

/// Crisp checkbox supporting Checked, Unchecked, and Indeterminate states.
#[derive(IntoElement)]
pub struct Checkbox {
    id: ElementId,
    state: CheckState,
    label: Option<SharedString>,
    disabled: bool,
    on_click: Option<ToggleHandler>,
}

impl Checkbox {
    pub fn new(id: impl Into<ElementId>, state: CheckState) -> Self {
        Self {
            id: id.into(),
            state,
            label: None,
            disabled: false,
            on_click: None,
        }
    }

    pub fn label(mut self, label: impl Into<SharedString>) -> Self {
        self.label = Some(label.into());
        self
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        self.disabled = disabled;
        self
    }

    pub fn on_click(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_click = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for Checkbox {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let active = self.state != CheckState::Unchecked;
        let radius = px((f32::from(theme.radii.sm) * 0.75).clamp(2., 6.));

        let mut row = div()
            .id(self.id)
            .inline_flex()
            .items_center()
            .gap(px(8.))
            .when(self.disabled, |d| d.opacity(0.5))
            .when(!self.disabled, |d| d.cursor_pointer());

        if let (Some(handler), false) = (self.on_click, self.disabled) {
            row = row.on_click(move |ev, w, cx| handler(ev, w, cx));
        }

        row.child(
            div()
                .flex()
                .items_center()
                .justify_center()
                .size(px(18.))
                .rounded(radius)
                .bg(if active { theme.accent } else { theme.bg_inset })
                .border_1()
                .border_color(if active {
                    theme.accent
                } else {
                    theme.border_strong
                })
                .when(!active && !self.disabled, |d| {
                    d.hover(|s| s.border_color(theme.accent))
                })
                .when(self.state == CheckState::Checked, |d| {
                    d.child(icon(IconName::Check, 12.5, theme.accent_fg))
                })
                .when(self.state == CheckState::Indeterminate, |d| {
                    d.child(icon(IconName::Minus, 12., theme.accent_fg))
                }),
        )
        .when_some(self.label, |d, lbl| {
            d.child(
                div()
                    .text_size(theme.ty.body)
                    .text_color(theme.text_primary)
                    .child(lbl),
            )
        })
    }
}

/// Radio option button with crisp concentric active ring.
#[derive(IntoElement)]
pub struct RadioOption {
    id: ElementId,
    selected: bool,
    label: SharedString,
    description: Option<SharedString>,
    on_select: Option<ToggleHandler>,
}

impl RadioOption {
    pub fn new(id: impl Into<ElementId>, selected: bool, label: impl Into<SharedString>) -> Self {
        Self {
            id: id.into(),
            selected,
            label: label.into(),
            description: None,
            on_select: None,
        }
    }

    pub fn description(mut self, desc: impl Into<SharedString>) -> Self {
        self.description = Some(desc.into());
        self
    }

    pub fn on_select(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_select = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for RadioOption {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let mut row = div()
            .id(self.id)
            .flex()
            .items_center()
            .gap(px(10.))
            .px(px(10.))
            .py(px(8.))
            .rounded(theme.radii.md)
            .cursor_pointer()
            .bg(if self.selected {
                theme.accent_soft
            } else {
                crate::theme::transparent()
            })
            .border_1()
            .border_color(if self.selected {
                theme.accent_border
            } else {
                theme.border_subtle
            })
            .hover(|s| {
                s.bg(if self.selected {
                    theme.accent_soft
                } else {
                    theme.bg_surface_hover
                })
            });

        if let Some(handler) = self.on_select {
            row = row.on_click(move |ev, w, cx| handler(ev, w, cx));
        }

        row.child(
            div()
                .flex()
                .items_center()
                .justify_center()
                .size(px(18.))
                .rounded_full()
                .border_1()
                .border_color(if self.selected {
                    theme.accent
                } else {
                    theme.border_strong
                })
                .bg(if self.selected {
                    with_alpha(theme.accent, 0.14)
                } else {
                    theme.bg_inset
                })
                .when(self.selected, |d| {
                    d.child(div().size(px(8.)).rounded_full().bg(theme.accent))
                }),
        )
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(1.))
                .child(
                    div()
                        .text_size(theme.ty.body)
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(theme.text_primary)
                        .child(self.label),
                )
                .when_some(self.description, |d, desc| {
                    d.child(
                        div()
                            .text_size(theme.ty.sm)
                            .text_color(theme.text_muted)
                            .child(desc),
                    )
                }),
        )
    }
}
