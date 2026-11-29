use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::icon::{IconName, icon};
use crate::theme::ThemeExt;

#[derive(Clone)]
pub struct SegmentItem {
    pub label: SharedString,
    pub icon: Option<IconName>,
    pub count: Option<usize>,
}

impl SegmentItem {
    pub fn new(label: impl Into<SharedString>) -> Self {
        Self {
            label: label.into(),
            icon: None,
            count: None,
        }
    }

    pub fn icon(mut self, ic: IconName) -> Self {
        self.icon = Some(ic);
        self
    }

    pub fn count(mut self, n: usize) -> Self {
        self.count = Some(n);
        self
    }
}

type SelectHandler = Rc<dyn Fn(&usize, &mut Window, &mut App)>;

/// Tactile segmented control with smoothly gliding active pill (`active_pos`
/// animated from old index to new index via `AnimatedFloat`).
#[derive(IntoElement)]
pub struct SegmentedControl {
    id: ElementId,
    items: Vec<SegmentItem>,
    selected: usize,
    active_pos: f32,
    item_width: f32,
    on_select: Option<SelectHandler>,
}

impl SegmentedControl {
    pub fn new(
        id: impl Into<ElementId>,
        items: Vec<SegmentItem>,
        selected: usize,
        active_pos: f32,
    ) -> Self {
        Self {
            id: id.into(),
            items,
            selected,
            active_pos,
            item_width: 96.,
            on_select: None,
        }
    }

    pub fn item_width(mut self, w: f32) -> Self {
        self.item_width = w;
        self
    }

    pub fn on_select(
        mut self,
        handler: impl Fn(&usize, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_select = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for SegmentedControl {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let pad = 3.0_f32;
        let h = (32. * theme.density_scale).round();
        let item_w = self.item_width;
        let total_w = item_w * (self.items.len() as f32) + pad * 2. + 2.;
        let thumb_x = pad + self.active_pos * item_w;
        let inner_r = px((f32::from(theme.radii.md) - 2.).max(2.));

        div()
            .id(self.id)
            .relative()
            .inline_flex()
            .flex_none()
            .w(px(total_w))
            .items_center()
            .p(px(pad))
            .rounded(theme.radii.md)
            .bg(theme.bg_inset)
            .border_1()
            .border_color(theme.border_subtle)
            // Gliding elevated thumb
            .child(
                div()
                    .absolute()
                    .top(px(pad))
                    .left(px(thumb_x))
                    .w(px(item_w))
                    .h(px(h))
                    .whitespace_nowrap()
                    .rounded(inner_r)
                    .bg(theme.bg_surface_elevated)
                    .border_1()
                    .border_color(theme.border_default)
                    .shadow(theme.shadow_sm()),
            )
            .children(self.items.into_iter().enumerate().map(|(i, item)| {
                let is_sel = i == self.selected;
                let handler = self.on_select.clone();
                let fg = if is_sel {
                    theme.text_primary
                } else {
                    theme.text_secondary
                };
                div()
                    .id(("seg", i))
                    .relative()
                    .flex()
                    .items_center()
                    .justify_center()
                    .gap(px(5.))
                    .w(px(item_w))
                    .h(px(h))
                    .whitespace_nowrap()
                    .rounded(inner_r)
                    .cursor_pointer()
                    .text_size(theme.ty.sm)
                    .font_weight(if is_sel {
                        FontWeight::SEMIBOLD
                    } else {
                        FontWeight::MEDIUM
                    })
                    .text_color(fg)
                    .when(!is_sel, |d| d.hover(|s| s.text_color(theme.text_primary)))
                    .when_some(handler, |d, h| {
                        d.on_click(move |_, w, cx| h(&i, w, cx))
                    })
                    .when_some(item.icon, |d, ic| d.child(icon(ic, 14., fg)))
                    .child(item.label)
            }))
    }
}

/// Horizontal tab bar with animated accent underline & optional count pills.
#[derive(IntoElement)]
pub struct TabBar {
    id: ElementId,
    items: Vec<SegmentItem>,
    selected: usize,
    active_pos: f32,
    tab_width: f32,
    on_select: Option<SelectHandler>,
}

impl TabBar {
    pub fn new(
        id: impl Into<ElementId>,
        items: Vec<SegmentItem>,
        selected: usize,
        active_pos: f32,
    ) -> Self {
        Self {
            id: id.into(),
            items,
            selected,
            active_pos,
            tab_width: 112.,
            on_select: None,
        }
    }

    pub fn tab_width(mut self, w: f32) -> Self {
        self.tab_width = w;
        self
    }

    pub fn on_select(
        mut self,
        handler: impl Fn(&usize, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_select = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for TabBar {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let tab_w = self.tab_width;
        let indicator_x = self.active_pos * tab_w + 12.;

        div()
            .id(self.id)
            .relative()
            .flex()
            .items_center()
            .w_full()
            .border_b_1()
            .border_color(theme.border_subtle)
            .children(self.items.into_iter().enumerate().map(|(i, item)| {
                let is_sel = i == self.selected;
                let handler = self.on_select.clone();
                let fg = if is_sel {
                    theme.text_primary
                } else {
                    theme.text_muted
                };
                div()
                    .id(("tab", i))
                    .flex()
                    .items_center()
                    .justify_center()
                    .gap(px(6.))
                    .w(px(tab_w))
                    .h(px(40.))
                    .px(px(10.))
                    .whitespace_nowrap()
                    .cursor_pointer()
                    .text_size(theme.ty.body)
                    .font_weight(if is_sel {
                        FontWeight::SEMIBOLD
                    } else {
                        FontWeight::MEDIUM
                    })
                    .text_color(fg)
                    .hover(|s| s.text_color(theme.text_primary))
                    .when_some(handler, |d, h| d.on_click(move |_, w, cx| h(&i, w, cx)))
                    .when_some(item.icon, |d, ic| {
                        d.child(icon(ic, 14., if is_sel { theme.accent } else { fg }))
                    })
                    .child(item.label)
                    .when_some(item.count, |d, c| {
                        d.child(
                            div()
                                .px(px(6.))
                                .py(px(1.))
                                .rounded_full()
                                .bg(if is_sel {
                                    theme.accent_soft
                                } else {
                                    theme.bg_surface_hover
                                })
                                .text_size(theme.ty.sm)
                                .text_color(if is_sel {
                                    theme.accent
                                } else {
                                    theme.text_muted
                                })
                                .child(c.to_string()),
                        )
                    })
            }))
            // Smoothly gliding accent indicator bar
            .child(
                div()
                    .absolute()
                    .bottom(px(-1.))
                    .left(px(indicator_x))
                    .w(px(tab_w - 24.))
                    .h(px(2.5))
                    .rounded_full()
                    .bg(theme.accent),
            )
    }
}
