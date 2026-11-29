use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::components::kbd::Kbd;
use crate::icon::{IconName, icon};
use crate::theme::{ThemeExt, with_alpha};

type ActionHandler = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>;

pub enum MenuEntry {
    Section(SharedString),
    Separator,
    Item {
        id: ElementId,
        label: SharedString,
        icon: Option<IconName>,
        shortcut: Option<Vec<&'static str>>,
        checked: bool,
        danger: bool,
        on_click: Option<ActionHandler>,
    },
}

impl MenuEntry {
    pub fn section(title: impl Into<SharedString>) -> Self {
        Self::Section(title.into())
    }

    pub fn separator() -> Self {
        Self::Separator
    }

    pub fn item(
        id: impl Into<ElementId>,
        label: impl Into<SharedString>,
        ic: Option<IconName>,
        shortcut: Option<Vec<&'static str>>,
        on_click: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        Self::Item {
            id: id.into(),
            label: label.into(),
            icon: ic,
            shortcut,
            checked: false,
            danger: false,
            on_click: Some(Rc::new(on_click)),
        }
    }

    pub fn checkable(
        id: impl Into<ElementId>,
        label: impl Into<SharedString>,
        checked: bool,
        on_click: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        Self::Item {
            id: id.into(),
            label: label.into(),
            icon: if checked { Some(IconName::Check) } else { None },
            shortcut: None,
            checked,
            danger: false,
            on_click: Some(Rc::new(on_click)),
        }
    }

    pub fn danger(
        id: impl Into<ElementId>,
        label: impl Into<SharedString>,
        ic: Option<IconName>,
        shortcut: Option<Vec<&'static str>>,
        on_click: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        Self::Item {
            id: id.into(),
            label: label.into(),
            icon: ic,
            shortcut,
            checked: false,
            danger: true,
            on_click: Some(Rc::new(on_click)),
        }
    }
}

/// Floating contextual / dropdown menu with animated entrance (`enter_progress` in 0..=1).
#[derive(IntoElement)]
pub struct DropdownMenu {
    entries: Vec<MenuEntry>,
    width: f32,
    enter_progress: f32,
    selected: Option<usize>,
}

impl DropdownMenu {
    pub fn new(entries: Vec<MenuEntry>) -> Self {
        Self {
            entries,
            width: 236.,
            enter_progress: 1.,
            selected: None,
        }
    }

    pub fn width(mut self, w: f32) -> Self {
        self.width = w;
        self
    }

    pub fn enter_progress(mut self, p: f32) -> Self {
        self.enter_progress = p.clamp(0., 1.);
        self
    }

    /// Highlight the `idx`-th clickable menu item for keyboard navigation (`↑`/`↓`/`Tab`).
    pub fn selected(mut self, idx: Option<usize>) -> Self {
        self.selected = idx;
        self
    }
}

impl RenderOnce for DropdownMenu {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let rem = 1. - self.enter_progress;
        let vw = f32::from(window.viewport_size().width);
        let menu_w = self.width.min((vw - 16.).max(200.));

        div()
            .relative()
            .top(px(-6. * rem))
            .opacity(self.enter_progress)
            .flex()
            .flex_col()
            .w(px(menu_w))
            .p(px(5.))
            .gap(px(2.))
            .rounded(theme.radii.lg)
            .rounded_smoothing_ios()
            .bg(with_alpha(theme.bg_surface_elevated, if theme.is_dark { 0.88 } else { 0.92 }))
            .backdrop_blur(px(20.))
            .border_1()
            .border_color(theme.border_strong)
            .shadow(theme.shadow_lg())
            .children({
                let selected_idx = self.selected;
                let mut item_idx = 0usize;
                self.entries.into_iter().map(move |entry| match entry {
                MenuEntry::Section(title) => div()
                    .px(px(9.))
                    .pt(px(6.))
                    .pb(px(3.))
                    .text_size(theme.ty.sm)
                    .font_weight(FontWeight::SEMIBOLD)
                    .text_color(theme.text_muted)
                    .child(title)
                    .into_any_element(),
                MenuEntry::Separator => div()
                    .w_full()
                    .h(px(1.))
                    .my(px(4.))
                    .bg(theme.border_subtle)
                    .into_any_element(),
                MenuEntry::Item {
                    id,
                    label,
                    icon: ic,
                    shortcut,
                    checked,
                    danger,
                    on_click,
                } => {
                    let is_sel = selected_idx == Some(item_idx);
                    item_idx += 1;
                    let fg = if danger {
                        theme.danger
                    } else if checked || is_sel {
                        theme.accent
                    } else {
                        theme.text_primary
                    };
                    let hover_bg = if danger {
                        theme.danger_soft
                    } else if is_sel {
                        theme.accent_surface
                    } else {
                        theme.bg_surface_hover
                    };
                    let base_bg = if is_sel {
                        if danger {
                            theme.danger_soft
                        } else {
                            theme.accent_surface
                        }
                    } else {
                        crate::theme::transparent()
                    };
                    let mut row = div()
                        .id(id)
                        .relative()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(8.))
                        .h(px(32.))
                        .px(px(9.))
                        .rounded(theme.radii.sm)
                        .bg(base_bg)
                        .cursor_pointer()
                        .text_size(theme.ty.sm)
                        .font_weight(if is_sel { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                        .text_color(fg)
                        .hover(move |s| s.bg(hover_bg))
                        .active(|s| s.bg(theme.bg_surface_active))
                        .when(is_sel, |d| {
                            d.child(
                                div()
                                    .absolute()
                                    .top(px(5.))
                                    .bottom(px(5.))
                                    .left(px(0.))
                                    .w(px(2.5))
                                    .rounded_full()
                                    .bg(if danger { theme.danger } else { theme.accent }),
                            )
                        });
                    if let Some(h) = on_click {
                        row = row.on_click(move |ev, w, cx| h(ev, w, cx));
                    }
                    row.child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .child(div().w(px(15.)).flex().items_center().justify_center().when_some(
                                ic,
                                |d, icon_name| {
                                    d.child(icon(
                                        icon_name,
                                        14.,
                                        if danger {
                                            theme.danger
                                        } else if checked {
                                            theme.accent
                                        } else {
                                            theme.text_secondary
                                        },
                                    ))
                                },
                            ))
                            .child(label),
                    )
                    .when_some(shortcut, |d, keys| d.child(Kbd::chord(keys)))
                    .into_any_element()
                }
            })})
    }
}


/// Cursor-anchored right-click context menu overlay with click-away dismiss.
#[derive(IntoElement)]
pub struct ContextMenuOverlay {
    position: Point<Pixels>,
    entries: Vec<MenuEntry>,
    width: f32,
    enter_progress: f32,
    selected: Option<usize>,
    on_close: Option<ActionHandler>,
}

impl ContextMenuOverlay {
    pub fn new(position: Point<Pixels>, entries: Vec<MenuEntry>, enter_progress: f32) -> Self {
        Self {
            position,
            entries,
            width: 244.,
            enter_progress: enter_progress.clamp(0., 1.),
            selected: None,
            on_close: None,
        }
    }

    pub fn width(mut self, w: f32) -> Self {
        self.width = w;
        self
    }

    pub fn selected(mut self, idx: Option<usize>) -> Self {
        self.selected = idx;
        self
    }

    pub fn on_close(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_close = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for ContextMenuOverlay {
    fn render(self, window: &mut Window, _cx: &mut App) -> impl IntoElement {
        let vp = window.viewport_size();
        let max_x = (f32::from(vp.width) - self.width - 14.).max(12.);
        let max_y = (f32::from(vp.height) - 290.).max(12.);
        let x = f32::from(self.position.x).clamp(12., max_x);
        let y = f32::from(self.position.y).clamp(12., max_y);

        div()
            .id("ctx-menu-backdrop")
            .absolute()
            .inset_0()
            .occlude()
            .on_mouse_down(MouseButton::Right, |_, _, cx| cx.stop_propagation())
            .on_scroll_wheel(|_, _, cx| cx.stop_propagation())
            .when_some(self.on_close, |d, h| {
                d.on_click(move |ev, w, cx| h(ev, w, cx))
            })
            .child(
                div()
                    .id("ctx-menu-anchor")
                    .occlude()
                    .absolute()
                    .left(px(x))
                    .top(px(y))
                    .on_click(|_, _, cx| cx.stop_propagation())
                    .child(
                        DropdownMenu::new(self.entries)
                            .width(self.width)
                            .enter_progress(self.enter_progress)
                            .selected(self.selected),
                    ),
            )
    }
}
