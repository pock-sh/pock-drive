use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::components::badge::Tone;
use crate::components::button::{Button, ButtonSize, ButtonVariant};
use crate::icon::{IconName, icon};
use crate::theme::{ThemeExt, with_alpha};

type ClickFn = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>;

fn tone_icon(tone: Tone) -> IconName {
    match tone {
        Tone::Success => IconName::CheckCircle,
        Tone::Warning => IconName::AlertTriangle,
        Tone::Danger => IconName::AlertTriangle,
        Tone::Info | Tone::Accent => IconName::Info,
        Tone::Neutral => IconName::Bell,
    }
}

/// Floating animated notification toast card with accent rail, action CTA, and dismiss.
#[derive(IntoElement)]
pub struct ToastCard {
    id: ElementId,
    title: SharedString,
    body: Option<SharedString>,
    tone: Tone,
    enter_progress: f32,
    action_label: Option<SharedString>,
    on_action: Option<ClickFn>,
    on_dismiss: Option<ClickFn>,
}

impl ToastCard {
    pub fn new(id: impl Into<ElementId>, title: impl Into<SharedString>) -> Self {
        Self {
            id: id.into(),
            title: title.into(),
            body: None,
            tone: Tone::Info,
            enter_progress: 1.,
            action_label: None,
            on_action: None,
            on_dismiss: None,
        }
    }

    pub fn body(mut self, body: impl Into<SharedString>) -> Self {
        self.body = Some(body.into());
        self
    }

    pub fn tone(mut self, tone: Tone) -> Self {
        self.tone = tone;
        self
    }

    pub fn enter_progress(mut self, p: f32) -> Self {
        self.enter_progress = p.clamp(0., 1.);
        self
    }

    pub fn action(
        mut self,
        label: impl Into<SharedString>,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.action_label = Some(label.into());
        self.on_action = Some(Rc::new(handler));
        self
    }

    pub fn on_dismiss(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_dismiss = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for ToastCard {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let (soft, fg, border) = self.tone.colors(&theme);
        let p = self.enter_progress;
        let rem = 1. - p;
        let vw = f32::from(window.viewport_size().width);
        let toast_w = 348.0_f32.min((vw - 24.).max(240.));

        div()
            .id(self.id)
            .relative()
            .left(px(28. * rem))
            .opacity(p)
            .w(px(toast_w))
            .flex()
            .items_start()
            .gap(px(11.))
            .p(px(13.))
            .occlude()
            .rounded(theme.radii.lg)
            .rounded_smoothing_ios()
            .bg(with_alpha(theme.bg_surface_elevated, if theme.is_dark { 0.88 } else { 0.93 }))
            .backdrop_blur(px(18.))
            .border_1()
            .border_color(border)
            .shadow(theme.shadow_lg())
            .child(
                div()
                    .flex()
                    .items_center()
                    .justify_center()
                    .flex_none()
                    .size(px(30.))
                    .rounded(theme.radii.md)
                    .bg(soft)
                    .child(icon(tone_icon(self.tone), 15., fg)),
            )
            .child(
                div()
                    .flex_1()
                    .min_w_0()
                    .flex()
                    .flex_col()
                    .gap(px(3.))
                    .child(
                        div()
                            .text_size(theme.ty.body)
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.text_primary)
                            .child(self.title),
                    )
                    .when_some(self.body, |d, b| {
                        d.child(
                            div()
                                .text_size(theme.ty.sm)
                                .text_color(theme.text_secondary)
                                .child(b),
                        )
                    })
                    .when(self.action_label.is_some() && self.on_action.is_some(), |d| {
                        let lbl = self.action_label.clone().unwrap();
                        let h = self.on_action.clone().unwrap();
                        d.child(
                            div().pt(px(5.)).child(
                                Button::new("toast-action", lbl)
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .on_click(move |ev, w, cx| h(ev, w, cx)),
                            ),
                        )
                    }),
            )
            .when_some(self.on_dismiss, |d, h| {
                d.child(
                    Button::icon_only("toast-dismiss", IconName::X)
                        .variant(ButtonVariant::Ghost)
                        .size(ButtonSize::Xs)
                        .on_click(move |ev, w, cx| h(ev, w, cx)),
                )
            })
    }
}

/// Inline contextual callout banner.
#[derive(IntoElement)]
pub struct Banner {
    title: SharedString,
    body: Option<SharedString>,
    tone: Tone,
    action: Option<AnyElement>,
}

impl Banner {
    pub fn new(title: impl Into<SharedString>) -> Self {
        Self {
            title: title.into(),
            body: None,
            tone: Tone::Info,
            action: None,
        }
    }

    pub fn body(mut self, body: impl Into<SharedString>) -> Self {
        self.body = Some(body.into());
        self
    }

    pub fn tone(mut self, tone: Tone) -> Self {
        self.tone = tone;
        self
    }

    pub fn action(mut self, el: impl IntoElement) -> Self {
        self.action = Some(el.into_any_element());
        self
    }
}

impl RenderOnce for Banner {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        let (soft, fg, border) = self.tone.colors(theme);

        div()
            .flex()
            .items_center()
            .justify_between()
            .gap(px(14.))
            .w_full()
            .px(px(14.))
            .py(px(11.))
            .rounded(theme.radii.md)
            .bg(with_alpha(soft, if theme.is_dark { 0.14 } else { 0.10 }))
            .border_1()
            .border_color(border)
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(10.))
                    .flex_1()
                    .min_w_0()
                    .child(icon(tone_icon(self.tone), 16., fg))
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(1.))
                            .child(
                                div()
                                    .text_size(theme.ty.body)
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_primary)
                                    .child(self.title),
                            )
                            .when_some(self.body, |d, b| {
                                d.child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .text_color(theme.text_secondary)
                                        .child(b),
                                )
                            }),
                    ),
            )
            .when_some(self.action, |d, a| d.child(a))
    }
}
