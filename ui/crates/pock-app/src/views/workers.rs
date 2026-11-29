use gpui::{prelude::*, *};
use pock_api::short_time;
use pock_ui::*;

use crate::PockApp;

pub fn render(app: &mut PockApp, _window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();

    let Some(ov) = app.worker_mesh.clone() else {
        return div()
            .flex()
            .flex_col()
            .gap(px(16.))
            .child(
                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(12.))
                            .text_color(theme.text_muted)
                            .child("Loading worker mesh telemetry..."),
                    )
                    .child(
                        Button::new("wk-init-refresh", "Refresh")
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Xs)
                            .on_click(cx.listener(|this, _, _, cx| this.fetch_workers(cx))),
                    ),
            )
            .child(Skeleton::new(relative(1.0), px(96.), 0.5))
            .child(Skeleton::new(relative(1.0), px(220.), 0.5));
    };

    let s = &ov.summary;

    let kpis = div()
        .flex()
        .w_full()
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .overflow_hidden()
        .child(kpi_cell(
            "Online workers",
            format!("{} / {}", s.online_workers, s.total_workers),
            format!("{} slots · {} active", s.total_slots, s.active_jobs),
            true,
            &theme,
        ))
        .child(kpi_cell(
            "Queue",
            format!("{}", s.queued_jobs + s.running_jobs),
            format!("{} queued · {} running", s.queued_jobs, s.running_jobs),
            true,
            &theme,
        ))
        .child(kpi_cell(
            "Completed",
            format!("{}", s.done_jobs),
            format!("{} failed", s.failed_jobs),
            true,
            &theme,
        ))
        .child(kpi_cell(
            "Avg latency",
            if s.avg_run_ms > 0 {
                format!("{} ms", s.avg_run_ms)
            } else {
                "—".into()
            },
            "Psychoscript + HW".into(),
            false,
            &theme,
        ));

    let nodes_card = div()
        .flex()
        .flex_col()
        .gap(px(12.))
        .p(px(18.))
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(2.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Compute Nodes"),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .text_color(theme.text_muted)
                                .child("Native (M4 / RTX), Remote Pull, Browser, AWS Lambda & Firecracker Push workers"),
                        ),
                )
                .child(
                    Button::new("wk-refresh", if app.worker_mesh_loading { "Refreshing..." } else { "Refresh" })
                        .variant(ButtonVariant::Soft)
                        .size(ButtonSize::Xs)
                        .on_click(cx.listener(|this, _, _, cx| this.fetch_workers(cx))),
                ),
        )
        .when(ov.workers.is_empty(), |d| {
            d.child(
                div()
                    .p(px(16.))
                    .rounded(theme.radii.md)
                    .bg(theme.bg_inset)
                    .font_family(theme.font_mono)
                    .text_size(px(12.))
                    .text_color(theme.text_muted)
                    .child("No workers connected yet. Start `pock-worker daemon` with POCK_API_URL & POCK_WORKER_TOKEN."),
            )
        })
        .children(ov.workers.iter().enumerate().map(|(i, w)| {
            let tone = match w.status.as_str() {
                "online" => Tone::Success,
                "paused" => Tone::Warning,
                _ => Tone::Neutral,
            };
            let is_paused = w.status == "paused";
            let wid = w.id.clone();
            div()
                .flex()
                .flex_col()
                .gap(px(10.))
                .p(px(14.))
                .rounded(theme.radii.md)
                .bg(theme.bg_inset)
                .border_1()
                .border_color(theme.border_subtle)
                .child(
                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(12.))
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .text_size(theme.ty.body)
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(w.name.clone()),
                                )
                                .child(Badge::new(w.status.clone()).tone(tone).dot(true))
                                .child(Badge::new(w.kind.clone()).tone(Tone::Accent))
                                .when(!w.platform.is_empty(), |d| {
                                    d.child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_muted)
                                            .child(w.platform.clone()),
                                    )
                                }),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(10.))
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .text_color(theme.text_secondary)
                                        .child(format!(
                                            "{}/{} slots · {:.0}% CPU · {} MB · {} done · {}ms avg",
                                            w.active_jobs,
                                            w.slots,
                                            w.cpu_pct,
                                            w.mem_mb,
                                            w.jobs_completed,
                                            w.avg_run_ms
                                        )),
                                )
                                .child(
                                    Button::new(("wk-pause", i), if is_paused { "Resume" } else { "Pause" })
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.toggle_worker_pause(wid.clone(), is_paused, cx);
                                        })),
                                ),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(6.))
                        .children(w.capabilities.iter().map(|cap| {
                            let cap_tone = if cap.contains("videotoolbox") || cap.contains("nvenc") || cap.contains("sips") {
                                Tone::Success
                            } else if cap.contains("psychoscript") {
                                Tone::Accent
                            } else {
                                Tone::Neutral
                            };
                            Badge::new(cap.clone()).tone(cap_tone)
                        })),
                )
        }));

    let script_card = div()
        .flex()
        .flex_col()
        .gap(px(10.))
        .p(px(18.))
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Psychoscript Sandbox Dispatch"),
                )
                .child(Badge::new("psychoscript@0.3").tone(Tone::Accent)),
        )
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(10.))
                .child(
                    div().flex_1().min_w_0().child(
                        Input::new("wk-script-in", app.worker_script_input.downgrade())
                            .placeholder("return { hw: runtime.hwVideoAccel };")
                            .size(InputSize::Md),
                    ),
                )
                .child(
                    Button::new("wk-run-script", "Run on Mesh")
                        .variant(ButtonVariant::Primary)
                        .size(ButtonSize::Md)
                        .leading_icon(IconName::Play)
                        .on_click(cx.listener(|this, _, _, cx| this.run_psychoscript_probe(cx))),
                ),
        );

    let jobs_card = div()
        .flex()
        .flex_col()
        .gap(px(10.))
        .p(px(18.))
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Recent Jobs"),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.5))
                        .text_color(theme.text_muted)
                        .child(format!("showing last {}", ov.jobs.len())),
                ),
        )
        .child(
            div()
                .flex()
                .flex_col()
                .rounded(theme.radii.md)
                .border_1()
                .border_color(theme.border_subtle)
                .bg(theme.bg_inset)
                .overflow_hidden()
                .when(ov.jobs.is_empty(), |d| {
                    d.child(
                        div()
                            .p(px(18.))
                            .text_center()
                            .font_family(theme.font_mono)
                            .text_size(px(12.))
                            .text_color(theme.text_muted)
                            .child("No jobs executed yet."),
                    )
                })
                .children(ov.jobs.iter().take(25).enumerate().map(|(i, j)| {
                    let st_tone = match j.status.as_str() {
                        "done" => Tone::Success,
                        "running" | "queued" => Tone::Accent,
                        "suspended" => Tone::Warning,
                        "failed" => Tone::Danger,
                        _ => Tone::Neutral,
                    };
                    let can_retry = j.status == "failed" || j.status == "cancelled";
                    let can_cancel = j.status == "queued" || j.status == "running" || j.status == "suspended";
                    let jid_r = j.id.clone();
                    let jid_c = j.id.clone();
                    let detail = if !j.error.is_empty() {
                        j.error.clone()
                    } else if let Some(res) = &j.result {
                        let s = res.to_string();
                        if s == "{}" || s == "null" {
                            String::new()
                        } else if s.len() > 72 {
                            format!("{}…", &s[..72])
                        } else {
                            s
                        }
                    } else {
                        String::new()
                    };

                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(10.))
                        .px(px(12.))
                        .py(px(9.))
                        .when(i > 0, |d| d.border_t_1().border_color(theme.border_subtle))
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(2.))
                                .min_w_0()
                                .flex_1()
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(6.))
                                        .child(Badge::new(j.extension_id.clone()).tone(Tone::Neutral))
                                        .child(
                                            div()
                                                .truncate()
                                                .text_size(theme.ty.sm)
                                                .font_weight(FontWeight::MEDIUM)
                                                .text_color(theme.text_primary)
                                                .child(if !j.file_name.is_empty() {
                                                    format!("{} · {}", j.op, j.file_name)
                                                } else {
                                                    j.op.clone()
                                                }),
                                        ),
                                )
                                .when(!detail.is_empty(), |d| {
                                    d.child(
                                        div()
                                            .truncate()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(if !j.error.is_empty() {
                                                theme.danger
                                            } else {
                                                theme.text_muted
                                            })
                                            .child(detail),
                                    )
                                }),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .flex_none()
                                .when(!j.worker_name.is_empty(), |d| {
                                    d.child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_secondary)
                                            .child(j.worker_name.clone()),
                                    )
                                })
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child(if j.run_ms > 0 {
                                            format!("{} ms", j.run_ms)
                                        } else {
                                            short_time(&j.created_at)
                                        }),
                                )
                                .child(Badge::new(j.status.clone()).tone(st_tone).dot(true))
                                .when(can_retry, |d| {
                                    d.child(
                                        Button::new(("wk-retry", i), "Retry")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.retry_worker_job(jid_r.clone(), cx);
                                            })),
                                    )
                                })
                                .when(can_cancel, |d| {
                                    d.child(
                                        Button::new(("wk-cancel", i), "Cancel")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.cancel_worker_job(jid_c.clone(), cx);
                                            })),
                                    )
                                }),
                        )
                })),
        );

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(kpis)
        .child(nodes_card)
        .child(script_card)
        .child(jobs_card)
}

fn kpi_cell(
    label: &'static str,
    val: String,
    sub: String,
    border_r: bool,
    theme: &Theme,
) -> Div {
    div()
        .flex_1()
        .flex()
        .flex_col()
        .gap(px(3.))
        .px(px(16.))
        .py(px(14.))
        .when(border_r, |d| d.border_r_1().border_color(theme.border_subtle))
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.5))
                .text_color(theme.text_muted)
                .child(label),
        )
        .child(
            div()
                .text_size(px(21.))
                .font_weight(FontWeight::BOLD)
                .text_color(theme.text_primary)
                .child(val),
        )
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.))
                .text_color(theme.text_secondary)
                .child(sub),
        )
}
