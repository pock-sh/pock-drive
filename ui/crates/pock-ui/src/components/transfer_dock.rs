use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::{
    components::{
        button::{Button, ButtonSize, ButtonVariant},
        charts::{Sparkline, TransferDirection, TransferStatus},
        file_item::FileKind,
    },
    icon::{icon, IconName},
    theme::{hex, with_alpha, ThemeExt},
};

type ClickCb = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App) + 'static>;
type IdCb = Rc<dyn Fn(&u64, &mut Window, &mut App) + 'static>;

/// Compact item descriptor shown inside `TransferDock`.
#[derive(Clone)]
pub struct DockTransferItem {
    pub id: u64,
    pub name: SharedString,
    pub destination: SharedString,
    pub kind: FileKind,
    pub direction: TransferDirection,
    pub status: TransferStatus,
    pub progress: f32,
    pub telemetry: SharedString,
}

/// Persistent Upload / Download Status Dock that smoothly morphs via View Transition
/// from the inline Uploads page (`morph = 0.0`) into a frosted WebGPU corner status dock
/// (`morph = 1.0`), proving transfers continue uninterrupted across navigation.
#[derive(IntoElement)]
pub struct TransferDock {
    items: Vec<DockTransferItem>,
    throughput_history: Vec<f32>,
    total_speed_mbps: f32,
    overall_progress: f32,
    /// `0.0` = inline page origin, `1.0` = settled bottom-right corner dock.
    morph: f32,
    /// `0.0` = compact pill/card, `1.0` = expanded per-file list.
    expanded: bool,
    expand_progress: f32,
    pulse_phase: f32,
    on_toggle_expand: Option<ClickCb>,
    on_open_page: Option<ClickCb>,
    on_dismiss: Option<ClickCb>,
    on_toggle_pause: Option<IdCb>,
    on_retry: Option<IdCb>,
    on_cancel: Option<IdCb>,
}

impl TransferDock {
    pub fn new(
        items: Vec<DockTransferItem>,
        throughput_history: Vec<f32>,
        total_speed_mbps: f32,
        overall_progress: f32,
    ) -> Self {
        Self {
            items,
            throughput_history,
            total_speed_mbps,
            overall_progress: overall_progress.clamp(0., 1.),
            morph: 1.,
            expanded: false,
            expand_progress: 0.,
            pulse_phase: 0.,
            on_toggle_expand: None,
            on_open_page: None,
            on_dismiss: None,
            on_toggle_pause: None,
            on_retry: None,
            on_cancel: None,
        }
    }

    pub fn morph(mut self, m: f32) -> Self {
        self.morph = m.clamp(0., 1.);
        self
    }

    pub fn expanded(mut self, exp: bool, progress: f32) -> Self {
        self.expanded = exp;
        self.expand_progress = progress.clamp(0., 1.);
        self
    }

    pub fn pulse_phase(mut self, phase: f32) -> Self {
        self.pulse_phase = phase;
        self
    }

    pub fn on_toggle_expand(
        mut self,
        h: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_toggle_expand = Some(Rc::new(h));
        self
    }

    pub fn on_open_page(
        mut self,
        h: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_open_page = Some(Rc::new(h));
        self
    }

    pub fn on_dismiss(
        mut self,
        h: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_dismiss = Some(Rc::new(h));
        self
    }

    pub fn on_toggle_pause(mut self, h: impl Fn(&u64, &mut Window, &mut App) + 'static) -> Self {
        self.on_toggle_pause = Some(Rc::new(h));
        self
    }

    pub fn on_retry(mut self, h: impl Fn(&u64, &mut Window, &mut App) + 'static) -> Self {
        self.on_retry = Some(Rc::new(h));
        self
    }

    pub fn on_cancel(mut self, h: impl Fn(&u64, &mut Window, &mut App) + 'static) -> Self {
        self.on_cancel = Some(Rc::new(h));
        self
    }
}

impl RenderOnce for TransferDock {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let t = self.morph;
        let rem = 1.0 - t;
        let cobalt = hex(0x5AA2FF);

        // Count active uploads, downloads, completed, failed
        let active_items: Vec<&DockTransferItem> = self
            .items
            .iter()
            .filter(|i| {
                matches!(
                    i.status,
                    TransferStatus::Uploading | TransferStatus::Hashing | TransferStatus::Converting
                )
            })
            .collect();
        let active_up = active_items
            .iter()
            .filter(|i| i.direction == TransferDirection::Upload)
            .count();
        let active_dn = active_items
            .iter()
            .filter(|i| i.direction == TransferDirection::Download)
            .count();
        let done_count = self
            .items
            .iter()
            .filter(|i| i.status == TransferStatus::Completed)
            .count();
        let failed_count = self
            .items
            .iter()
            .filter(|i| i.status == TransferStatus::Failed)
            .count();
        let has_active = !active_items.is_empty();

        // Dominant indicator color
        let lead_color = if has_active {
            if active_dn > 0 && active_up == 0 {
                cobalt
            } else {
                theme.accent
            }
        } else if failed_count > 0 {
            theme.danger
        } else {
            theme.success
        };

        let lead_icon = if has_active {
            if active_dn > 0 && active_up == 0 {
                IconName::Download
            } else {
                IconName::Upload
            }
        } else if failed_count > 0 {
            IconName::AlertTriangle
        } else {
            IconName::CheckCircle
        };

        // Crisp concise headline & mono subtitle
        let headline: SharedString = if has_active {
            if active_items.len() == 1 {
                let first = active_items[0];
                let verb = if first.direction == TransferDirection::Download {
                    "Downloading"
                } else {
                    "Uploading"
                };
                format!("{verb} {}", first.name).into()
            } else {
                let mut parts = Vec::new();
                if active_up > 0 {
                    parts.push(format!("{active_up} up"));
                }
                if active_dn > 0 {
                    parts.push(format!("{active_dn} down"));
                }
                format!("{} active ({})", active_items.len(), parts.join(" · ")).into()
            }
        } else if failed_count > 0 {
            format!("{failed_count} transfer failed · {done_count} complete").into()
        } else {
            format!("{done_count} transfers complete").into()
        };

        let subline: SharedString = if has_active {
            format!(
                "{:.1} MB/s · {:.0}% · {done_count}/{} done",
                self.total_speed_mbps,
                self.overall_progress * 100.,
                self.items.len()
            )
            .into()
        } else {
            format!("{} items in queue · uninterrupted", self.items.len()).into()
        };

        // Shared-element morph geometry:
        // t = 0.0 (inline uploads stage center-top) -> t = 1.0 (bottom-right frosted corner dock)
        let target_w = if self.expanded { 424.0 } else { 412.0 };
        let dock_w = target_w + rem * 310.0;
        let vw = f32::from(window.viewport_size().width);
        let is_mobile = vw < 860.0;
        let dock_w = dock_w.min((vw - 24.0).max(240.0));
        let right_px = (if vw < 640.0 { 12.0 } else { 20.0 }) + rem * 180.0;
        let bottom_px = (if is_mobile { 70.0 } else { 20.0 }) + (rem * rem) * 320.0;
        let opacity = (t * 2.2).clamp(0.0, 1.0);

        let glass_bg = with_alpha(
            theme.bg_surface_elevated,
            if theme.is_dark { 0.86 } else { 0.92 },
        );

        let show_list = self.expand_progress > 0.02;
        let list_max_h = 264.0 * self.expand_progress;

        let on_pause = self.on_toggle_pause.clone();
        let on_retry = self.on_retry.clone();
        let on_cancel = self.on_cancel.clone();
        let pulse = self.pulse_phase;

        div()
            .id("transfer-status-dock")
            .absolute()
            .right(px(right_px))
            .bottom(px(bottom_px))
            .w(px(dock_w))
            .opacity(opacity)
            .flex()
            .flex_col()
            .rounded(theme.radii.lg)
            .rounded_smoothing_ios()
            .bg(glass_bg)
            .backdrop_blur(px(22. * t.max(0.4)))
            .border_1()
            .border_color(if has_active {
                with_alpha(lead_color, 0.48)
            } else {
                theme.border_strong
            })
            .shadow(theme.shadow_lg())
            .overflow_hidden()
            .on_click(|_, _, cx| cx.stop_propagation())
            // Living top edge Oklab progress hairline
            .child(
                div()
                    .relative()
                    .w_full()
                    .h(px(3.))
                    .bg(with_alpha(theme.border_subtle, 0.8))
                    .overflow_hidden()
                    .child(
                        div()
                            .relative()
                            .h_full()
                            .w(relative(self.overall_progress))
                            .bg(linear_gradient(
                                90.,
                                linear_color_stop(with_alpha(lead_color, 0.72), 0.0),
                                linear_color_stop(lead_color, 1.0),
                            )
                            .color_space(ColorSpace::Oklab))
                            .when(has_active, |d| {
                                let pos = (pulse % 1.0) * 1.3 - 0.15;
                                d.child(
                                    div()
                                        .absolute()
                                        .top_0()
                                        .bottom_0()
                                        .left(relative(pos))
                                        .w(px(44.))
                                        .bg(linear_gradient(
                                            90.,
                                            linear_color_stop(crate::theme::transparent(), 0.0),
                                            linear_color_stop(
                                                with_alpha(hex(0xFFFFFF), 0.45),
                                                0.5,
                                            ),
                                        )),
                                )
                            }),
                    ),
            )
            // Compact status header bar (always visible in corner)
            .child(
                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .px(px(13.))
                    .py(px(11.))
                    .child(
                        div()
                            .id("dock-toggle-hit")
                            .flex()
                            .items_center()
                            .gap(px(10.))
                            .flex_1()
                            .min_w_0()
                            .cursor_pointer()
                            .when_some(self.on_toggle_expand.clone(), |d, cb| {
                                d.on_click(move |ev, w, cx| cb(ev, w, cx))
                            })
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .flex_none()
                                    .size(px(32.))
                                    .rounded(theme.radii.sm)
                                    .rounded_smoothing_ios()
                                    .bg(with_alpha(
                                        lead_color,
                                        if theme.is_dark { 0.18 } else { 0.12 },
                                    ))
                                    .border_1()
                                    .border_color(with_alpha(lead_color, 0.34))
                                    .child(icon(lead_icon, 15., lead_color)),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .min_w_0()
                                    .child(
                                        div()
                                            .text_size(theme.ty.sm)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .truncate()
                                            .child(headline),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(if has_active {
                                                lead_color
                                            } else {
                                                theme.text_muted
                                            })
                                            .truncate()
                                            .child(subline),
                                    ),
                            ),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(6.))
                            .flex_none()
                            .when(has_active, |d| {
                                d.child(
                                    Sparkline::new(self.throughput_history)
                                        .color(lead_color)
                                        .width(px(52.))
                                        .height(px(22.))
                                        .show_dot(false),
                                )
                            })
                            .when_some(self.on_open_page, |d, cb| {
                                d.child(
                                    Button::new("dock-open-full", "Open")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .tooltip("Open full Transfers view")
                                        .on_click(move |ev, w, cx| cb(ev, w, cx)),
                                )
                            })
                            .when_some(self.on_toggle_expand, |d, cb| {
                                d.child(
                                    Button::icon_only(
                                        "dock-expand-btn",
                                        if self.expanded {
                                            IconName::ChevronDown
                                        } else {
                                            IconName::ChevronRight
                                        },
                                    )
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .tooltip(if self.expanded { "Collapse transfer list" } else { "Expand transfer list" })
                                    .on_click(move |ev, w, cx| cb(ev, w, cx)),
                                )
                            })
                            .when(!has_active, |d| {
                                d.when_some(self.on_dismiss, |d, cb| {
                                    d.child(
                                        Button::icon_only("dock-dismiss-btn", IconName::X)
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .tooltip("Dismiss status dock")
                                            .on_click(move |ev, w, cx| cb(ev, w, cx)),
                                    )
                                })
                            }),
                    ),
            )
            // Smoothly expandable per-file transfer list
            .when(show_list, |d| {
                d.child(
                    div()
                        .id("dock-items-scroll")
                        .w_full()
                        .max_h(px(list_max_h))
                        .opacity(self.expand_progress)
                        .overflow_y_scroll()
                        .border_t_1()
                        .border_color(theme.border_subtle)
                        .bg(with_alpha(theme.bg_surface, 0.72))
                        .flex()
                        .flex_col()
                        .children(self.items.into_iter().enumerate().map(|(idx, item)| {
                            let uid = item.id;
                            let is_active = matches!(
                                item.status,
                                TransferStatus::Uploading
                                    | TransferStatus::Hashing
                                    | TransferStatus::Converting
                            );
                            let dir_color = match item.status {
                                TransferStatus::Uploading => match item.direction {
                                    TransferDirection::Upload => theme.accent,
                                    TransferDirection::Download => cobalt,
                                },
                                TransferStatus::Hashing => theme.warning,
                                TransferStatus::Converting => hex(0xA78BFA),
                                TransferStatus::Completed => theme.success,
                                TransferStatus::Failed => theme.danger,
                                TransferStatus::Paused => theme.text_muted,
                            };
                            let pause_h = on_pause.clone();
                            let retry_h = on_retry.clone();
                            let cancel_h = on_cancel.clone();

                            div()
                                .id(("dock-row", idx))
                                .flex()
                                .flex_col()
                                .gap(px(6.))
                                .px(px(13.))
                                .py(px(9.))
                                .when(idx > 0, |d| {
                                    d.border_t_1().border_color(theme.border_subtle)
                                })
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .gap(px(8.))
                                        .child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .gap(px(8.))
                                                .flex_1()
                                                .min_w_0()
                                                .child(icon(item.direction.icon(), 13., dir_color))
                                                .child(
                                                    div()
                                                        .text_size(px(12.5))
                                                        .font_weight(FontWeight::MEDIUM)
                                                        .text_color(theme.text_primary)
                                                        .truncate()
                                                        .child(item.name),
                                                ),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .gap(px(6.))
                                                .flex_none()
                                                .child(
                                                    div()
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(10.5))
                                                        .text_color(theme.text_muted)
                                                        .child(item.telemetry),
                                                )
                                                .when(
                                                    matches!(
                                                        item.status,
                                                        TransferStatus::Uploading
                                                            | TransferStatus::Paused
                                                    ),
                                                    |d| {
                                                        let ic = if item.status
                                                            == TransferStatus::Paused
                                                        {
                                                            IconName::Play
                                                        } else {
                                                            IconName::Pause
                                                        };
                                                        let mut b = Button::icon_only(
                                                            ("dock-p", idx),
                                                            ic,
                                                        )
                                                        .variant(ButtonVariant::Ghost)
                                                        .size(ButtonSize::Xs);
                                                        if let Some(h) = pause_h {
                                                            b = b.on_click(move |_, w, cx| {
                                                                h(&uid, w, cx)
                                                            });
                                                        }
                                                        d.child(b)
                                                    },
                                                )
                                                .when(item.status == TransferStatus::Failed, |d| {
                                                    let mut b = Button::icon_only(
                                                        ("dock-r", idx),
                                                        IconName::RefreshCw,
                                                    )
                                                    .variant(ButtonVariant::Ghost)
                                                    .size(ButtonSize::Xs);
                                                    if let Some(h) = retry_h {
                                                        b = b.on_click(move |_, w, cx| {
                                                            h(&uid, w, cx)
                                                        });
                                                    }
                                                    d.child(b)
                                                })
                                                .when_some(cancel_h, |d, h| {
                                                    d.child(
                                                        Button::icon_only(
                                                            ("dock-x", idx),
                                                            IconName::X,
                                                        )
                                                        .variant(ButtonVariant::Ghost)
                                                        .size(ButtonSize::Xs)
                                                        .on_click(move |_, w, cx| h(&uid, w, cx)),
                                                    )
                                                }),
                                        ),
                                )
                                .child(
                                    div()
                                        .w_full()
                                        .h(px(3.5))
                                        .rounded_full()
                                        .bg(theme.bg_inset)
                                        .overflow_hidden()
                                        .child(
                                            div()
                                                .h_full()
                                                .w(relative(item.progress.clamp(0., 1.)))
                                                .rounded_full()
                                                .bg(if is_active {
                                                    linear_gradient(
                                                        90.,
                                                        linear_color_stop(
                                                            with_alpha(dir_color, 0.72),
                                                            0.0,
                                                        ),
                                                        linear_color_stop(dir_color, 1.0),
                                                    )
                                                    .color_space(ColorSpace::Oklab)
                                                } else {
                                                    dir_color.into()
                                                }),
                                        ),
                                )
                        })),
                )
            })
    }
}
