use std::rc::Rc;

use gpui::{prelude::*, *};
use gpui_ce_elements::editable_text::{EditableTextState, text_input};

use crate::components::kbd::Kbd;
use crate::icon::{IconName, icon};
use crate::theme::{ThemeExt, with_alpha};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum InputSize {
    Sm,
    #[default]
    Md,
    Lg,
}

type ClickHandler = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>;

/// Themeable text & search input with animated focus ring, leading icon,
/// password masking with optional Show/Hide toggle, clear button, shortcut badge,
/// label, and helper/error state.
#[derive(IntoElement)]
pub struct Input {
    id: ElementId,
    state: WeakEntity<EditableTextState>,
    focused: bool,
    has_value: bool,
    placeholder: SharedString,
    label: Option<SharedString>,
    helper: Option<SharedString>,
    error: Option<SharedString>,
    leading: Option<IconName>,
    shortcut: Option<Vec<&'static str>>,
    size: InputSize,
    pill: bool,
    masked: bool,
    on_clear: Option<ClickHandler>,
    on_toggle_mask: Option<ClickHandler>,
}

impl Input {
    pub fn new(id: impl Into<ElementId>, state: WeakEntity<EditableTextState>) -> Self {
        Self {
            id: id.into(),
            state,
            focused: false,
            has_value: false,
            placeholder: "".into(),
            label: None,
            helper: None,
            error: None,
            leading: None,
            shortcut: None,
            size: InputSize::Md,
            pill: false,
            masked: false,
            on_clear: None,
            on_toggle_mask: None,
        }
    }

    pub fn focused(mut self, focused: bool) -> Self {
        self.focused = focused;
        self
    }

    pub fn has_value(mut self, has_value: bool) -> Self {
        self.has_value = has_value;
        self
    }

    pub fn placeholder(mut self, placeholder: impl Into<SharedString>) -> Self {
        self.placeholder = placeholder.into();
        self
    }

    pub fn label(mut self, label: impl Into<SharedString>) -> Self {
        self.label = Some(label.into());
        self
    }

    pub fn helper(mut self, helper: impl Into<SharedString>) -> Self {
        self.helper = Some(helper.into());
        self
    }

    pub fn error(mut self, error: impl Into<SharedString>) -> Self {
        self.error = Some(error.into());
        self
    }

    pub fn leading_icon(mut self, ic: IconName) -> Self {
        self.leading = Some(ic);
        self
    }

    pub fn shortcut(mut self, keys: Vec<&'static str>) -> Self {
        self.shortcut = Some(keys);
        self
    }

    pub fn size(mut self, size: InputSize) -> Self {
        self.size = size;
        self
    }

    pub fn pill(mut self, pill: bool) -> Self {
        self.pill = pill;
        self
    }

    /// Hide input characters with bullets (`•`) when `masked` is true.
    pub fn masked(mut self, masked: bool) -> Self {
        self.masked = masked;
        self
    }

    /// Configure as a password field with an integrated Show/Hide toggle button.
    pub fn password(
        mut self,
        masked: bool,
        on_toggle: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.masked = masked;
        self.on_toggle_mask = Some(Rc::new(on_toggle));
        self
    }

    pub fn on_clear(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_clear = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for Input {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let s = theme.density_scale;
        let (h, font_px, icon_px) = match self.size {
            InputSize::Sm => (px((32. * s).round()), 13., 14.),
            InputSize::Md => (px((38. * s).round()), 13.5, 15.),
            InputSize::Lg => (px((44. * s).round()), 14., 16.),
        };
        let radius = if self.pill {
            theme.radii.pill
        } else {
            theme.radii.md
        };

        let char_count = self
            .state
            .upgrade()
            .map(|e| e.read(cx).as_str().chars().count())
            .unwrap_or(0);
        let hide_glyphs = self.masked && char_count > 0;
        let toggle_id = SharedString::from(format!("{}-pw-toggle", self.id));

        let has_error = self.error.is_some();
        let border = if has_error {
            theme.danger
        } else if self.focused {
            theme.accent
        } else {
            theme.border_default
        };

        let bg = if self.focused {
            theme.bg_surface_elevated
        } else {
            theme.bg_inset
        };

        let ring = if has_error && self.focused {
            vec![BoxShadow {
                color: with_alpha(theme.danger, 0.30).into(),
                offset: Point::default(),
                blur_radius: px(0.),
                spread_radius: px(3.),
                inset: false,
            }]
        } else if self.focused {
            theme.focus_ring()
        } else {
            vec![]
        };

        let text_col = if hide_glyphs {
            hsla(0., 0., 0., 0.)
        } else {
            theme.text_primary
        };

        div()
            .flex()
            .flex_col()
            .gap(px(6.))
            .w_full()
            .when_some(self.label, |d, lbl| {
                d.child(
                    div()
                        .text_size(px(12.))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(theme.text_secondary)
                        .child(lbl),
                )
            })
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(9.))
                    .h(h)
                    .px(px(12.))
                    .rounded(radius)
                    .bg(bg)
                    .border_1()
                    .border_color(border)
                    .when(!ring.is_empty(), |d| d.shadow(ring))
                    .when(!self.focused, |d| {
                        d.hover(|st| st.border_color(theme.border_strong))
                    })
                    .when_some(self.leading, |d, ic| {
                        d.child(icon(
                            ic,
                            icon_px,
                            if self.focused {
                                theme.accent
                            } else {
                                theme.text_muted
                            },
                        ))
                    })
                    .child(
                        div()
                            .relative()
                            .flex_1()
                            .min_w_0()
                            .h_full()
                            .flex()
                            .items_center()
                            .overflow_hidden()
                            .when(hide_glyphs, |d| {
                                d.child(
                                    div()
                                        .absolute()
                                        .inset_0()
                                        .flex()
                                        .items_center()
                                        .overflow_hidden()
                                        .whitespace_nowrap()
                                        .font_family(theme.font_mono)
                                        .text_size(px(font_px))
                                        .text_color(theme.text_primary)
                                        .child("•".repeat(char_count)),
                                )
                            })
                            .child(
                                text_input(self.id)
                                    .w_full()
                                    .whitespace_nowrap()
                                    .when(self.masked && char_count > 0, |t| t.font_family(theme.font_mono))
                                    .state(self.state)
                                    .placeholder(self.placeholder)
                                    .placeholder_color(theme.text_muted)
                                    .text_color(text_col)
                                    .text_size(px(font_px))
                                    .selection_color(theme.accent_soft)
                                    .caret_color(theme.accent),
                            ),
                    )
                    .when_some(self.on_toggle_mask, |d, handler| {
                        let is_masked = self.masked;
                        d.child(
                            div()
                                .id(toggle_id)
                                .flex()
                                .items_center()
                                .gap(px(4.))
                                .px(px(7.))
                                .py(px(3.))
                                .rounded(theme.radii.sm)
                                .cursor_pointer()
                                .font_family(theme.font_mono)
                                .text_size(px(11.))
                                .text_color(if is_masked {
                                    theme.text_muted
                                } else {
                                    theme.accent
                                })
                                .hover(|st| {
                                    st.bg(theme.bg_surface_hover)
                                        .text_color(theme.text_primary)
                                })
                                .on_click(move |ev, w, cx| handler(ev, w, cx))
                                .child(icon(
                                    IconName::Eye,
                                    13.,
                                    if is_masked {
                                        theme.text_muted
                                    } else {
                                        theme.accent
                                    },
                                ))
                                .child(if is_masked { "Show" } else { "Hide" }),
                        )
                    })
                    .when(self.has_value && self.on_clear.is_some(), |d| {
                        let handler = self.on_clear.clone().unwrap();
                        d.child(
                            div()
                                .id("clear")
                                .flex()
                                .items_center()
                                .justify_center()
                                .size(px(20.))
                                .rounded_full()
                                .cursor_pointer()
                                .hover(|st| st.bg(theme.bg_surface_active))
                                .on_click(move |ev, w, cx| handler(ev, w, cx))
                                .child(icon(IconName::X, 12., theme.text_muted)),
                        )
                    })
                    .when(!self.has_value, |d| {
                        d.when_some(self.shortcut, |d, keys| d.child(Kbd::chord(keys)))
                    }),
            )
            .when_some(self.error, |d, err| {
                d.child(
                    div()
                        .text_size(theme.ty.sm)
                        .text_color(theme.danger)
                        .child(err),
                )
            })
            .when(!has_error, |d| {
                d.when_some(self.helper, |d, h| {
                    d.child(
                        div()
                            .text_size(theme.ty.sm)
                            .text_color(theme.text_muted)
                            .child(h),
                    )
                })
            })
    }
}
