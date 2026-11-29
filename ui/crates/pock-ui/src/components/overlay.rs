use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::components::button::{Button, ButtonSize, ButtonVariant};
use crate::icon::IconName;
use crate::theme::{ThemeExt, with_alpha};

type CloseHandler = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>;

/// Centered modal dialog with animated backdrop fade & spring elevation slide.
#[derive(IntoElement)]
pub struct Modal {
    title: SharedString,
    subtitle: Option<SharedString>,
    width: f32,
    progress: f32,
    on_close: Option<CloseHandler>,
    body: Vec<AnyElement>,
    footer: Option<AnyElement>,
}

impl Modal {
    pub fn new(title: impl Into<SharedString>, progress: f32) -> Self {
        Self {
            title: title.into(),
            subtitle: None,
            width: 480.,
            progress: progress.clamp(0., 1.),
            on_close: None,
            body: Vec::new(),
            footer: None,
        }
    }

    pub fn subtitle(mut self, sub: impl Into<SharedString>) -> Self {
        self.subtitle = Some(sub.into());
        self
    }

    pub fn width(mut self, w: f32) -> Self {
        self.width = w;
        self
    }

    pub fn on_close(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_close = Some(Rc::new(handler));
        self
    }

    pub fn child(mut self, el: impl IntoElement) -> Self {
        self.body.push(el.into_any_element());
        self
    }

    pub fn footer(mut self, el: impl IntoElement) -> Self {
        self.footer = Some(el.into_any_element());
        self
    }
}

impl RenderOnce for Modal {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let p = self.progress;
        let rem = 1. - p;
        let vw = f32::from(window.viewport_size().width);
        let vh = f32::from(window.viewport_size().height);
        let is_phone = vw < 600.;
        let modal_w = self.width.min((vw - if is_phone { 16. } else { 24. }).max(260.));
        let modal_max_h = (vh - if is_phone { 20. } else { 32. }).max(240.);
        let hdr_px = if is_phone { 15. } else { 22. };
        let hdr_py = if is_phone { 14. } else { 18. };
        let body_p = if is_phone { 15. } else { 22. };
        let close_backdrop = self.on_close.clone();
        let close_btn = self.on_close.clone();

        div()
            .id("modal-backdrop")
            .absolute()
            .inset_0()
            .occlude()
            .on_mouse_down(MouseButton::Right, |_, _, cx| cx.stop_propagation())
            .on_scroll_wheel(|_, _, cx| cx.stop_propagation())
            .flex()
            .items_center()
            .justify_center()
            .bg(with_alpha(theme.bg_backdrop, theme.bg_backdrop.alpha * p))
            .backdrop_blur(px(6. * p))
            .when_some(close_backdrop, |d, h| {
                d.on_click(move |ev, w, cx| h(ev, w, cx))
            })
            .child(
                div()
                    .id("modal-card")
                    .occlude()
                    .relative()
                    .top(px(16. * rem))
                    .opacity(p)
                    .w(px(modal_w))
                    .max_h(px(modal_max_h))
                    .flex()
                    .flex_col()
                    .rounded(theme.radii.xl)
                    .rounded_smoothing_ios()
                    .bg(with_alpha(theme.bg_surface_elevated, if theme.is_dark { 0.88 } else { 0.92 }))
                    .backdrop_blur(px(22.))
                    .border_1()
                    .border_color(theme.border_default)
                    .shadow(theme.shadow_lg())
                    .overflow_hidden()
                    // Stop backdrop dismissal when clicking inside the dialog
                    .on_click(|_, _, cx| cx.stop_propagation())
                    .child(
                        div()
                            .flex()
                            .items_start()
                            .justify_between()
                            .gap(px(12.))
                            .px(px(hdr_px))
                            .py(px(hdr_py))
                            .border_b_1()
                            .border_color(theme.border_subtle)
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(3.))
                                    .child(
                                        div()
                                            .text_size(theme.ty.heading)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child(self.title),
                                    )
                                    .when_some(self.subtitle, |d, s| {
                                        d.child(
                                            div()
                                                .text_size(theme.ty.sm)
                                                .text_color(theme.text_secondary)
                                                .child(s),
                                        )
                                    }),
                            )
                            .when_some(close_btn, |d, h| {
                                d.child(
                                    Button::icon_only("modal-close", IconName::X)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Sm)
                                        .on_click(move |ev, w, cx| h(ev, w, cx)),
                                )
                            }),
                    )
                    .child(
                        div()
                            .id("modal-body-scroll")
                            .flex_1()
                            .min_h_0()
                            .overflow_y_scroll()
                            .flex()
                            .flex_col()
                            .p(px(body_p))
                            .gap(px(14.))
                            .children(self.body),
                    )
                    .when_some(self.footer, |d, f| {
                        d.child(
                            div()
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .justify_end()
                                .gap(px(8.))
                                .px(px(hdr_px))
                                .py(px(12.))
                                .border_t_1()
                                .border_color(theme.border_subtle)
                                .bg(theme.bg_inset)
                                .child(f),
                        )
                    }),
            )
    }
}

/// Right-hand slide-over inspector sheet (ideal for Drive file details, versions, sharing).
#[derive(IntoElement)]
pub struct InspectorDrawer {
    title: SharedString,
    subtitle: Option<SharedString>,
    width: f32,
    progress: f32,
    on_close: Option<CloseHandler>,
    body: Vec<AnyElement>,
}

impl InspectorDrawer {
    pub fn new(title: impl Into<SharedString>, progress: f32) -> Self {
        Self {
            title: title.into(),
            subtitle: None,
            width: 390.,
            progress: progress.clamp(0., 1.),
            on_close: None,
            body: Vec::new(),
        }
    }

    pub fn subtitle(mut self, sub: impl Into<SharedString>) -> Self {
        self.subtitle = Some(sub.into());
        self
    }

    pub fn width(mut self, w: f32) -> Self {
        self.width = w;
        self
    }

    pub fn on_close(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_close = Some(Rc::new(handler));
        self
    }

    pub fn child(mut self, el: impl IntoElement) -> Self {
        self.body.push(el.into_any_element());
        self
    }
}

impl RenderOnce for InspectorDrawer {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let p = self.progress;
        let rem = 1. - p;
        let vw = f32::from(window.viewport_size().width);
        let is_phone = vw < 600.;
        let drawer_w = if is_phone { (vw - 8.).max(260.) } else { self.width.min((vw - 16.).max(260.)) };
        let close_bg = self.on_close.clone();
        let close_btn = self.on_close.clone();

        div()
            .id("drawer-backdrop")
            .absolute()
            .inset_0()
            .occlude()
            .on_mouse_down(MouseButton::Right, |_, _, cx| cx.stop_propagation())
            .on_scroll_wheel(|_, _, cx| cx.stop_propagation())
            .flex()
            .justify_end()
            .bg(with_alpha(theme.bg_backdrop, theme.bg_backdrop.alpha * p * 0.75))
            .when_some(close_bg, |d, h| d.on_click(move |ev, w, cx| h(ev, w, cx)))
            .child(
                div()
                    .id("drawer-sheet")
                    .occlude()
                    .relative()
                    .right(px(-drawer_w * 0.25 * rem))
                    .opacity(p)
                    .w(px(drawer_w))
                    .h_full()
                    .flex()
                    .flex_col()
                    .bg(with_alpha(theme.bg_surface_elevated, if theme.is_dark { 0.88 } else { 0.93 }))
                    .backdrop_blur(px(22.))
                    .border_l_1()
                    .border_color(theme.border_default)
                    .shadow(theme.shadow_lg())
                    .on_click(|_, _, cx| cx.stop_propagation())
                    .child(
                        div()
                            .flex()
                            .items_start()
                            .justify_between()
                            .gap(px(10.))
                            .px(px(20.))
                            .py(px(18.))
                            .border_b_1()
                            .border_color(theme.border_subtle)
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(3.))
                                    .child(
                                        div()
                                            .text_size(theme.ty.heading)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child(self.title),
                                    )
                                    .when_some(self.subtitle, |d, sub| {
                                        d.child(
                                            div()
                                                .text_size(theme.ty.sm)
                                                .text_color(theme.text_muted)
                                                .child(sub),
                                        )
                                    }),
                            )
                            .when_some(close_btn, |d, h| {
                                d.child(
                                    Button::icon_only("drawer-close", IconName::X)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Sm)
                                        .on_click(move |ev, w, cx| h(ev, w, cx)),
                                )
                            }),
                    )
                    .child(
                        div()
                            .flex_1()
                            .flex()
                            .flex_col()
                            .p(px(20.))
                            .gap(px(16.))
                            .overflow_hidden()
                            .children(self.body),
                    ),
            )
    }
}
