use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::{
    components::button::{Button, ButtonSize, ButtonVariant},
    icon::{icon, IconName},
    theme::{hex, with_alpha, ThemeExt},
};

type ClickCb = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App) + 'static>;

/// Visual layout density for `Dropzone`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum DropzoneSize {
    Hero,
    Compact,
}

/// Architectural GPU-rendered file dropzone with dashed squircle border,
/// blueprint dot field, Oklab hover bloom, and quick upload/download actions.
#[derive(IntoElement)]
pub struct Dropzone {
    id: SharedString,
    title: SharedString,
    destination: SharedString,
    formats_hint: SharedString,
    size: DropzoneSize,
    drag_active: bool,
    on_upload_primary: Option<(SharedString, ClickCb)>,
    on_upload_secondary: Option<(SharedString, ClickCb)>,
    on_download_sample: Option<(SharedString, ClickCb)>,
    on_toggle_drag_preview: Option<ClickCb>,
}

impl Dropzone {
    pub fn new(id: impl Into<SharedString>, destination: impl Into<SharedString>) -> Self {
        Self {
            id: id.into(),
            title: "Drop files or folders to stream directly to vault".into(),
            destination: destination.into(),
            formats_hint: "RVT · USDZ · EXR · MP4 · PDF · ZIP · chunked SHA-256".into(),
            size: DropzoneSize::Hero,
            drag_active: false,
            on_upload_primary: None,
            on_upload_secondary: None,
            on_download_sample: None,
            on_toggle_drag_preview: None,
        }
    }

    pub fn title(mut self, title: impl Into<SharedString>) -> Self {
        self.title = title.into();
        self
    }

    pub fn formats_hint(mut self, hint: impl Into<SharedString>) -> Self {
        self.formats_hint = hint.into();
        self
    }

    pub fn size(mut self, size: DropzoneSize) -> Self {
        self.size = size;
        self
    }

    pub fn drag_active(mut self, active: bool) -> Self {
        self.drag_active = active;
        self
    }

    pub fn on_upload_primary(
        mut self,
        label: impl Into<SharedString>,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_upload_primary = Some((label.into(), Rc::new(handler)));
        self
    }

    pub fn on_upload_secondary(
        mut self,
        label: impl Into<SharedString>,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_upload_secondary = Some((label.into(), Rc::new(handler)));
        self
    }

    pub fn on_download_sample(
        mut self,
        label: impl Into<SharedString>,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_download_sample = Some((label.into(), Rc::new(handler)));
        self
    }

    pub fn on_toggle_drag_preview(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_toggle_drag_preview = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for Dropzone {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let active = self.drag_active;
        let is_hero = self.size == DropzoneSize::Hero;

        let border_col = if active {
            theme.accent
        } else {
            theme.border_strong
        };
        let dot_col = if active {
            with_alpha(theme.accent, if theme.is_dark { 0.28 } else { 0.24 })
        } else {
            with_alpha(theme.text_muted, if theme.is_dark { 0.16 } else { 0.18 })
        };
        let corner_len = 14.0_f32;
        let accent = theme.accent;

        // GPU dashed perimeter + blueprint dot field + corner registration reticles
        let shader_bg = canvas(
            |bounds, _, _| bounds,
            move |bounds, _, window, _| {
                let bx = f32::from(bounds.origin.x);
                let by = f32::from(bounds.origin.y);
                let bw = f32::from(bounds.size.width).max(1.);
                let bh = f32::from(bounds.size.height).max(1.);

                // Subtle blueprint dot matrix
                let step = 20.0_f32;
                let cols = (bw / step) as i32;
                let rows = (bh / step) as i32;
                for r in 1..rows {
                    for c in 1..cols {
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(bx + c as f32 * step), px(by + r as f32 * step)),
                                size(px(1.5), px(1.5)),
                            ))
                            .background(dot_col),
                        );
                    }
                }

                // Dashed inset perimeter line
                let inset = 1.5_f32;
                let x0 = bx + inset;
                let y0 = by + inset;
                let x1 = bx + bw - inset;
                let y1 = by + bh - inset;
                let mut pb = PathBuilder::stroke(px(if active { 1.8 } else { 1.25 }));
                pb = pb.dash_array(&[px(7.), px(6.)]);
                pb.move_to(point(px(x0 + 10.), px(y0)));
                pb.line_to(point(px(x1 - 10.), px(y0)));
                pb.move_to(point(px(x1), px(y0 + 10.)));
                pb.line_to(point(px(x1), px(y1 - 10.)));
                pb.move_to(point(px(x1 - 10.), px(y1)));
                pb.line_to(point(px(x0 + 10.), px(y1)));
                pb.move_to(point(px(x0), px(y1 - 10.)));
                pb.line_to(point(px(x0), px(y0 + 10.)));
                if let Ok(path) = pb.build() {
                    window.paint_path(path, border_col);
                }

                // Precision corner ticks (accented when active)
                let tick_col = if active {
                    accent
                } else {
                    with_alpha(accent, 0.55)
                };
                let mut ticks = PathBuilder::stroke(px(2.0));
                // Top-left
                ticks.move_to(point(px(x0), px(y0 + corner_len)));
                ticks.line_to(point(px(x0), px(y0)));
                ticks.line_to(point(px(x0 + corner_len), px(y0)));
                // Top-right
                ticks.move_to(point(px(x1 - corner_len), px(y0)));
                ticks.line_to(point(px(x1), px(y0)));
                ticks.line_to(point(px(x1), px(y0 + corner_len)));
                // Bottom-left
                ticks.move_to(point(px(x0), px(y1 - corner_len)));
                ticks.line_to(point(px(x0), px(y1)));
                ticks.line_to(point(px(x0 + corner_len), px(y1)));
                // Bottom-right
                ticks.move_to(point(px(x1 - corner_len), px(y1)));
                ticks.line_to(point(px(x1), px(y1)));
                ticks.line_to(point(px(x1), px(y1 - corner_len)));
                if let Ok(path) = ticks.build() {
                    window.paint_path(path, tick_col);
                }
            },
        )
        .size_full();

        let surface_bg: Background = if active {
            linear_gradient(
                135.,
                linear_color_stop(
                    with_alpha(theme.accent, if theme.is_dark { 0.18 } else { 0.12 }),
                    0.0,
                ),
                linear_color_stop(
                    with_alpha(theme.accent, if theme.is_dark { 0.05 } else { 0.03 }),
                    1.0,
                ),
            )
            .color_space(ColorSpace::Oklab)
        } else {
            linear_gradient(
                160.,
                linear_color_stop(theme.bg_surface, 0.0),
                linear_color_stop(with_alpha(theme.bg_inset, 0.92), 1.0),
            )
            .color_space(ColorSpace::Oklab)
        };

        let icon_badge = div()
            .flex()
            .items_center()
            .justify_center()
            .flex_none()
            .size(px(if is_hero { 44. } else { 36. }))
            .rounded(theme.radii.md)
            .rounded_smoothing_ios()
            .bg(if active {
                theme.accent
            } else {
                theme.accent_surface
            })
            .border_1()
            .border_color(if active {
                theme.accent
            } else {
                theme.accent_border
            })
            .child(icon(
                IconName::Upload,
                if is_hero { 20. } else { 16. },
                if active { theme.bg_canvas } else { theme.accent },
            ));

        let actions_row = div()
            .flex()
            .items_center()
            .gap(px(8.))
            .flex_wrap()
            .when_some(self.on_upload_primary, |d, (lbl, cb)| {
                d.child(
                    Button::new((self.id.clone(), 1usize), lbl)
                        .variant(ButtonVariant::Primary)
                        .size(if is_hero { ButtonSize::Sm } else { ButtonSize::Xs })
                        .leading_icon(IconName::Upload)
                        .on_click(move |ev, w, cx| cb(ev, w, cx)),
                )
            })
            .when_some(self.on_upload_secondary, |d, (lbl, cb)| {
                d.child(
                    Button::new((self.id.clone(), 2usize), lbl)
                        .variant(ButtonVariant::Soft)
                        .size(if is_hero { ButtonSize::Sm } else { ButtonSize::Xs })
                        .leading_icon(IconName::Plus)
                        .on_click(move |ev, w, cx| cb(ev, w, cx)),
                )
            })
            .when_some(self.on_download_sample, |d, (lbl, cb)| {
                d.child(
                    Button::new((self.id.clone(), 3usize), lbl)
                        .variant(ButtonVariant::Secondary)
                        .size(if is_hero { ButtonSize::Sm } else { ButtonSize::Xs })
                        .leading_icon(IconName::Download)
                        .on_click(move |ev, w, cx| cb(ev, w, cx)),
                )
            })
            .when_some(self.on_toggle_drag_preview, |d, cb| {
                d.child(
                    Button::new(
                        (self.id.clone(), 4usize),
                        if active { "Release drag" } else { "Preview drag-over" },
                    )
                    .variant(ButtonVariant::Ghost)
                    .size(if is_hero { ButtonSize::Sm } else { ButtonSize::Xs })
                    .on_click(move |ev, w, cx| cb(ev, w, cx)),
                )
            });

        let inner = if is_hero {
            div()
                .relative()
                .flex()
                .flex_col()
                .items_center()
                .justify_center()
                .gap(px(12.))
                .px(px(24.))
                .py(px(24.))
                .child(icon_badge)
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .items_center()
                        .gap(px(4.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child(if active {
                                    SharedString::from("Release to stream into vault")
                                } else {
                                    self.title
                                }),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .child(div().text_color(theme.accent).child(self.destination))
                                .child(div().text_color(theme.border_strong).child("·"))
                                .child(div().text_color(theme.text_muted).child(self.formats_hint)),
                        ),
                )
                .child(actions_row)
        } else {
            div()
                .relative()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(14.))
                .px(px(16.))
                .py(px(13.))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(12.))
                        .flex_1()
                        .min_w_0()
                        .child(icon_badge)
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(2.))
                                .min_w_0()
                                .child(
                                    div()
                                        .text_size(theme.ty.body)
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .truncate()
                                        .child(if active {
                                            SharedString::from("Release to upload here")
                                        } else {
                                            self.title
                                        }),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .text_color(if active {
                                            theme.accent
                                        } else {
                                            theme.text_muted
                                        })
                                        .truncate()
                                        .child(self.destination),
                                ),
                        ),
                )
                .child(actions_row)
        };

        // Extra crisp cobalt tint accent tag if needed is available via hex
        let _ = hex(0x5AA2FF);

        div()
            .id(self.id.clone())
            .relative()
            .w_full()
            .rounded(theme.radii.lg)
            .rounded_smoothing_ios()
            .bg(surface_bg)
            .overflow_hidden()
            .child(div().absolute().inset_0().child(shader_bg))
            .child(inner)
    }
}
