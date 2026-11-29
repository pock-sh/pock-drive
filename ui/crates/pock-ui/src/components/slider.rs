use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::theme::{ThemeExt, with_alpha};

type StepHandler = Rc<dyn Fn(&f32, &mut Window, &mut App)>;

/// Tactile segmented/stepped slider with smooth animated fill (`display_value` in 0..=1)
/// and interactive click stops along the rail.
#[derive(IntoElement)]
pub struct Slider {
    id: ElementId,
    label: Option<SharedString>,
    value_label: Option<SharedString>,
    display_value: f32,
    steps: usize,
    on_change: Option<StepHandler>,
}

impl Slider {
    pub fn new(id: impl Into<ElementId>, display_value: f32) -> Self {
        Self {
            id: id.into(),
            label: None,
            value_label: None,
            display_value: display_value.clamp(0., 1.),
            steps: 11,
            on_change: None,
        }
    }

    pub fn label(mut self, label: impl Into<SharedString>, value_label: impl Into<SharedString>) -> Self {
        self.label = Some(label.into());
        self.value_label = Some(value_label.into());
        self
    }

    pub fn steps(mut self, steps: usize) -> Self {
        self.steps = steps.max(2);
        self
    }

    pub fn on_change(
        mut self,
        handler: impl Fn(&f32, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_change = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for Slider {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let v = self.display_value;
        let steps = self.steps;

        div()
            .id(self.id)
            .flex()
            .flex_col()
            .gap(px(8.))
            .w_full()
            .when(self.label.is_some(), |d| {
                d.child(
                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .text_size(theme.ty.sm)
                        .child(
                            div()
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(theme.text_primary)
                                .child(self.label.unwrap_or_default()),
                        )
                        .child(
                            div()
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(theme.text_secondary)
                                .child(self.value_label.unwrap_or_default()),
                        ),
                )
            })
            .child(
                div()
                    .relative()
                    .flex()
                    .items_center()
                    .w_full()
                    .h(px(24.))
                    // Base rail
                    .child(
                        div()
                            .relative()
                            .w_full()
                            .h(px(6.))
                            .rounded_full()
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_default)
                            .overflow_hidden()
                            .child(
                                div()
                                    .h_full()
                                    .w(relative(v))
                                    .rounded_full()
                                    .bg(theme.accent),
                            ),
                    )
                    // Interactive click zones across steps
                    .child(
                        div()
                            .absolute()
                            .inset_0()
                            .flex()
                            .items_center()
                            .children((0..steps).map(|i| {
                                let target = i as f32 / (steps - 1) as f32;
                                let h = self.on_change.clone();
                                div()
                                    .id(("sl-step", i))
                                    .flex_1()
                                    .h_full()
                                    .cursor_pointer()
                                    .when_some(h, |d, cb| {
                                        d.on_click(move |_, w, cx| cb(&target, w, cx))
                                    })
                            })),
                    )
                    // Elevated thumb positioned at `v`
                    .child(
                        div()
                            .absolute()
                            .left(relative(v))
                            .ml(px(-9.))
                            .size(px(18.))
                            .rounded_full()
                            .bg(gpui::white())
                            .border_2()
                            .border_color(theme.accent)
                            .shadow(vec![
                                BoxShadow {
                                    color: with_alpha(theme.accent, 0.22).into(),
                                    offset: Point::default(),
                                    blur_radius: px(6.),
                                    spread_radius: px(1.),
                                    inset: false,
                                },
                            ]),
                    ),
            )
    }
}
