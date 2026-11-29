use gpui::{prelude::*, *};
use pock_ui::*;

use crate::{Showcase, UploadJob};

pub fn render(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let tab_pos = s.charts_tab_anim.sample(window, cx);

    let header = div()
        .flex()
        .items_end()
        .justify_between()
        .gap(px(16.))
        .child(
            div()
                .flex_1()
                .min_w_0()
                .flex()
                .flex_col()
                .gap(px(5.))
                .child(
                    div()
                        .text_size(theme.ty.display)
                        .font_weight(FontWeight::BOLD)
                        .text_color(theme.text_primary)
                        .child("Charts and uploads"),
                )
                .child(
                    div()
                        .text_size(theme.ty.body)
                        .text_color(theme.text_secondary)
                        .child("Spline plots, ingest metrics, vault allocation, and live upload telemetry."),
                ),
        )
        .child(
            SegmentedControl::new(
                "charts-subtab",
                vec![
                    SegmentItem::new("Charts").icon(IconName::Activity),
                    SegmentItem::new("Uploads").icon(IconName::Upload),
                    SegmentItem::new("Lineage").icon(IconName::Share),
                ],
                s.charts_tab,
                tab_pos,
            )
            .item_width(106.)
            .on_select(cx.listener(|this, &idx, _, cx| {
                this.set_charts_tab(idx, cx);
            })),
        );

    let body = match s.charts_tab {
        0 => render_analytics(s, window, cx),
        1 => render_uploads(s, window, cx),
        _ => crate::sections::graph::render_canvas_panel(s, window, cx),
    };

    let transitioned = s.charts_transition.apply(body, window, cx);

    div()
        .flex()
        .flex_col()
        .gap(px(22.))
        .child(header)
        .child(transitioned)
}

fn render_analytics(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let range_pos = s.chart_range_anim.sample(window, cx);

    let cobalt = hex(0x5AA2FF);
    let violet = hex(0xA78BFA);
    let amber = hex(0xFFA828);

    // 1. Flush 3-column KPI strip with GPU Sparklines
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
            "Storage used",
            "842.6 GB",
            "+14.2% · 2 TB vault",
            vec![520., 548., 575., 610., 638., 690., 740., 772., 808., 842.6],
            theme.accent,
            true,
            &theme,
        ))
        .child(kpi_cell(
            "Transfer throughput",
            "94.8 MB/s",
            "peak 142 MB/s · TLS",
            vec![44., 62., 58., 88., 74., 112., 96., 128., 104., 94.8],
            cobalt,
            true,
            &theme,
        ))
        .child(kpi_cell(
            "Rosetta transforms",
            "1,284 jobs",
            "99.4% ok · 1.8s avg",
            vec![82., 95., 110., 102., 124., 140., 136., 158., 172., 165.],
            violet,
            false,
            &theme,
        ));

    // 2. Time-series AreaChart dataset keyed by 7D / 30D / 90D
    let (labels, uploads, downloads): (Vec<SharedString>, Vec<f32>, Vec<f32>) = match s.chart_range
    {
        0 => (
            vec![
                "Mon".into(),
                "Tue".into(),
                "Wed".into(),
                "Thu".into(),
                "Fri".into(),
                "Sat".into(),
                "Sun".into(),
            ],
            vec![32.4, 48.2, 41.6, 68.5, 59.0, 24.8, 38.2],
            vec![18.1, 29.4, 34.0, 42.2, 36.8, 19.5, 22.4],
        ),
        1 => (
            vec![
                "W1".into(),
                "W2".into(),
                "W3".into(),
                "W4".into(),
                "W5".into(),
                "W6".into(),
                "W7".into(),
                "W8".into(),
                "W9".into(),
                "W10".into(),
            ],
            vec![42., 56., 49., 74., 88., 64., 92., 81., 106., 95.],
            vec![26., 34., 31., 45., 52., 48., 61., 54., 68., 59.],
        ),
        _ => (
            vec![
                "Sep".into(),
                "Oct".into(),
                "Nov".into(),
                "Dec".into(),
                "Jan".into(),
                "Feb".into(),
                "Mar".into(),
                "Apr".into(),
            ],
            vec![180., 224., 268., 242., 312., 348., 386., 428.],
            vec![112., 148., 176., 162., 210., 234., 258., 284.],
        ),
    };

    let sel_pt = s.chart_point.min(labels.len().saturating_sub(1));
    let pt_lbl = labels[sel_pt].clone();
    let pt_up = uploads[sel_pt];
    let pt_dn = downloads[sel_pt];

    let area_panel = div()
        .flex()
        .flex_col()
        .gap(px(16.))
        .p(px(20.))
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
                .gap(px(12.))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(4.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Ingress and egress throughput"),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(14.))
                                .font_family(theme.font_mono)
                                .text_size(px(12.))
                                .child(div().text_color(theme.text_primary).child(pt_lbl))
                                .child(legend_val("Uploads", format!("{pt_up:.1} GB"), theme.accent, &theme))
                                .child(legend_val("Downloads", format!("{pt_dn:.1} GB"), cobalt, &theme)),
                        ),
                )
                .child(
                    SegmentedControl::new(
                        "chart-range-seg",
                        vec![
                            SegmentItem::new("7D"),
                            SegmentItem::new("30D"),
                            SegmentItem::new("90D"),
                        ],
                        s.chart_range,
                        range_pos,
                    )
                    .item_width(58.)
                    .on_select(cx.listener(|this, &idx, _, cx| {
                        this.chart_range = idx;
                        this.chart_range_anim.set_target(idx as f32, cx);
                        this.chart_point = 3;
                        cx.notify();
                    })),
                ),
        )
        .child(
            AreaChart::new(
                "throughput-area",
                labels,
                vec![
                    ChartSeries {
                        name: "Uploads".into(),
                        color: theme.accent,
                        values: uploads,
                    },
                    ChartSeries {
                        name: "Downloads".into(),
                        color: cobalt,
                        values: downloads,
                    },
                ],
            )
            .unit("G")
            .selected(Some(sel_pt))
            .height(px(224.))
            .on_select(cx.listener(|this, &idx, _, cx| {
                this.chart_point = idx;
                cx.notify();
            })),
        );

    // 3. Bottom split: Stacked Daily Ingest BarChart + Vault Composition DonutChart
    let bar_cols = vec![
        BarColumn {
            label: "Mon".into(),
            segments: vec![(22., theme.accent), (14., cobalt), (8., violet)],
        },
        BarColumn {
            label: "Tue".into(),
            segments: vec![(30., theme.accent), (18., cobalt), (12., violet)],
        },
        BarColumn {
            label: "Wed".into(),
            segments: vec![(19., theme.accent), (24., cobalt), (11., violet)],
        },
        BarColumn {
            label: "Thu".into(),
            segments: vec![(42., theme.accent), (26., cobalt), (18., violet)],
        },
        BarColumn {
            label: "Fri".into(),
            segments: vec![(34., theme.accent), (21., cobalt), (15., violet)],
        },
        BarColumn {
            label: "Sat".into(),
            segments: vec![(12., theme.accent), (10., cobalt), (6., violet)],
        },
        BarColumn {
            label: "Sun".into(),
            segments: vec![(18., theme.accent), (15., cobalt), (9., violet)],
        },
    ];

    let bar_sel = s.bar_selected;
    let bar_summary = if let Some(bi) = bar_sel.and_then(|i| bar_cols.get(i)) {
        let tot = bi.total();
        format!(
            "{} · {:.0} GB total (CAD {:.0}G · Video {:.0}G · Renders {:.0}G)",
            bi.label, tot, bi.segments[0].0, bi.segments[1].0, bi.segments[2].0
        )
    } else {
        "Click any day column to inspect class breakdown".into()
    };

    let bar_panel = div()
        .flex()
        .flex_col()
        .flex_1()
        .min_w_0()
        .gap(px(14.))
        .p(px(20.))
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .child(
            div()
                .flex()
                .items_start()
                .justify_between()
                .gap(px(10.))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(4.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Daily ingest by asset class"),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .text_color(theme.text_secondary)
                                .child(bar_summary),
                        ),
                ),
        )
        .child(
            BarChart::new("ingest-bars", bar_cols)
                .threshold(80., "80G soft quota")
                .selected(bar_sel)
                .height(px(196.))
                .on_select(cx.listener(|this, &idx, _, cx| {
                    this.bar_selected = if this.bar_selected == Some(idx) {
                        None
                    } else {
                        Some(idx)
                    };
                    cx.notify();
                })),
        )
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(14.))
                .child(legend_dot("3D / CAD", theme.accent, &theme))
                .child(legend_dot("Video", cobalt, &theme))
                .child(legend_dot("Renders", violet, &theme)),
        );

    let donut_slices = vec![
        DonutSlice {
            label: "3D & CAD".into(),
            value: 348.,
            display: "348 GB".into(),
            color: theme.accent,
        },
        DonutSlice {
            label: "Video reels".into(),
            value: 242.,
            display: "242 GB".into(),
            color: cobalt,
        },
        DonutSlice {
            label: "Renders".into(),
            value: 164.,
            display: "164 GB".into(),
            color: violet,
        },
        DonutSlice {
            label: "Projects".into(),
            value: 88.6,
            display: "88.6 GB".into(),
            color: amber,
        },
    ];

    let donut_panel = div()
        .w(px(432.))
        .flex_none()
        .flex()
        .flex_col()
        .justify_between()
        .gap(px(14.))
        .p(px(20.))
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(4.))
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Vault allocation"),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.5))
                        .text_color(theme.text_secondary)
                        .child("842.6 GB allocated · 1.16 TB free"),
                ),
        )
        .child(
            DonutChart::new("vault-donut", donut_slices, "842 GB", "of 2.0 TB")
                .selected(s.donut_selected)
                .size_px(142.)
                .on_select(cx.listener(|this, &idx, _, cx| {
                    this.donut_selected = if this.donut_selected == Some(idx) {
                        None
                    } else {
                        Some(idx)
                    };
                    cx.notify();
                })),
        );

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(kpis)
        .child(area_panel)
        .child(
            div()
                .flex()
                .gap(px(18.))
                .child(bar_panel)
                .child(donut_panel),
        )
}

fn render_uploads(s: &mut Showcase, _window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let cobalt = hex(0x5AA2FF);
    let violet = hex(0xA78BFA);
    let elapsed = s.origin.elapsed().as_secs_f32();
    let pulse = (elapsed * 0.72) % 1.0;

    let up_speed: f32 = s
        .uploads
        .iter()
        .filter(|u| u.status == TransferStatus::Uploading && u.direction == TransferDirection::Upload)
        .map(|u| u.speed_mbps)
        .sum();
    let dn_speed: f32 = s
        .uploads
        .iter()
        .filter(|u| u.status == TransferStatus::Uploading && u.direction == TransferDirection::Download)
        .map(|u| u.speed_mbps)
        .sum();
    let up_peak = s.upload_history.iter().copied().fold(up_speed, f32::max);
    let dn_peak = s.download_history.iter().copied().fold(dn_speed, f32::max);

    let active_up = s
        .uploads
        .iter()
        .filter(|u| u.direction == TransferDirection::Upload && matches!(u.status, TransferStatus::Uploading | TransferStatus::Hashing | TransferStatus::Converting))
        .count();
    let active_dn = s
        .uploads
        .iter()
        .filter(|u| u.direction == TransferDirection::Download && u.status == TransferStatus::Uploading)
        .count();

    let total_mb: f32 = s.uploads.iter().map(|u| u.size_mb).sum::<f32>().max(0.01);
    let completed_mb: f32 = s
        .uploads
        .iter()
        .filter(|u| u.status == TransferStatus::Completed)
        .map(|u| u.size_mb)
        .sum();
    let uploading_mb: f32 = s
        .uploads
        .iter()
        .filter(|u| u.direction == TransferDirection::Upload && matches!(u.status, TransferStatus::Uploading | TransferStatus::Paused))
        .map(|u| u.size_mb * u.progress)
        .sum();
    let downloading_mb: f32 = s
        .uploads
        .iter()
        .filter(|u| u.direction == TransferDirection::Download && matches!(u.status, TransferStatus::Uploading | TransferStatus::Paused))
        .map(|u| u.size_mb * u.progress)
        .sum();
    let processing_mb: f32 = s
        .uploads
        .iter()
        .filter(|u| matches!(u.status, TransferStatus::Hashing | TransferStatus::Converting))
        .map(|u| u.size_mb)
        .sum();
    let done_mb = (completed_mb + uploading_mb + downloading_mb + processing_mb).min(total_mb);
    let rem_mb = (total_mb - done_mb).max(0.);
    let total_speed = up_speed + dn_speed;
    let eta_s = if total_speed > 0.5 {
        (rem_mb / total_speed).ceil() as u32
    } else {
        0
    };
    let done_count = s
        .uploads
        .iter()
        .filter(|u| u.status == TransferStatus::Completed)
        .count();
    let any_uploading = s
        .uploads
        .iter()
        .any(|u| u.status == TransferStatus::Uploading);

    let pct_comp = (completed_mb / total_mb).clamp(0., 1.);
    let pct_up = (uploading_mb / total_mb).clamp(0., 1. - pct_comp);
    let pct_dn = (downloading_mb / total_mb).clamp(0., 1. - pct_comp - pct_up);
    let pct_proc = (processing_mb / total_mb).clamp(0., 1. - pct_comp - pct_up - pct_dn);

    // Rich Live Transfer Oscilloscope & Multi-Stage Breakdown Card
    let telemetry_card = div()
        .flex()
        .flex_col()
        .gap(px(16.))
        .p(px(20.))
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        // Top 3-column live speed & ETA strip
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(16.))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(22.))
                        .child(speed_metric(
                            IconName::Upload,
                            "Upload stream",
                            format!("{up_speed:.1} MB/s"),
                            format!("{active_up} active · peak {up_peak:.0} MB/s"),
                            theme.accent,
                            &theme,
                        ))
                        .child(div().w(px(1.)).h(px(38.)).bg(theme.border_subtle))
                        .child(speed_metric(
                            IconName::Download,
                            "Download stream",
                            format!("{dn_speed:.1} MB/s"),
                            format!("{active_dn} active · peak {dn_peak:.0} MB/s"),
                            cobalt,
                            &theme,
                        ))
                        .child(div().w(px(1.)).h(px(38.)).bg(theme.border_subtle))
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(3.))
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child("Batch remaining"),
                                )
                                .child(
                                    div()
                                        .text_size(px(20.))
                                        .font_weight(FontWeight::BOLD)
                                        .text_color(theme.text_primary)
                                        .child(if eta_s > 0 {
                                            format!("{rem_mb:.0} MB · ~{eta_s}s")
                                        } else {
                                            format!("{rem_mb:.0} MB left")
                                        }),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_secondary)
                                        .child(format!(
                                            "{done_count}/{} complete · {:.0}/{:.0} MB",
                                            s.uploads.len(),
                                            done_mb,
                                            total_mb
                                        )),
                                ),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .child(
                            Button::new(
                                "pause-resume-all",
                                if any_uploading { "Pause all" } else { "Resume all" },
                            )
                            .variant(ButtonVariant::Secondary)
                            .size(ButtonSize::Sm)
                            .leading_icon(if any_uploading {
                                IconName::Pause
                            } else {
                                IconName::Play
                            })
                            .on_click(cx.listener(move |this, _, _, cx| {
                                for u in &mut this.uploads {
                                    if any_uploading && u.status == TransferStatus::Uploading {
                                        u.status = TransferStatus::Paused;
                                    } else if !any_uploading && u.status == TransferStatus::Paused {
                                        u.status = TransferStatus::Uploading;
                                    }
                                }
                                cx.notify();
                            })),
                        )
                        .child(
                            Button::new("clear-done", "Clear done")
                                .variant(ButtonVariant::Ghost)
                                .size(ButtonSize::Sm)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.uploads
                                        .retain(|u| u.status != TransferStatus::Completed);
                                    this.sync_transfer_dock(cx);
                                    cx.notify();
                                })),
                        ),
                ),
        )
        // Full-width live dual-stream GPU TransferTelemetryChart
        .child(
            TransferTelemetryChart::new(s.upload_history.clone(), s.download_history.clone())
                .height(px(164.)),
        )
        // Multi-stage segmented batch breakdown bar + legend
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(8.))
                .child(
                    div()
                        .flex()
                        .w_full()
                        .h(px(8.))
                        .gap(px(2.))
                        .rounded(px(4.))
                        .bg(theme.bg_inset)
                        .overflow_hidden()
                        .when(pct_comp > 0.004, |d| {
                            d.child(div().h_full().w(relative(pct_comp)).bg(theme.success))
                        })
                        .when(pct_up > 0.004, |d| {
                            d.child(
                                div()
                                    .h_full()
                                    .w(relative(pct_up))
                                    .bg(linear_gradient(
                                        90.,
                                        linear_color_stop(with_alpha(theme.accent, 0.72), 0.0),
                                        linear_color_stop(theme.accent, 1.0),
                                    )
                                    .color_space(ColorSpace::Oklab)),
                            )
                        })
                        .when(pct_dn > 0.004, |d| {
                            d.child(
                                div()
                                    .h_full()
                                    .w(relative(pct_dn))
                                    .bg(linear_gradient(
                                        90.,
                                        linear_color_stop(with_alpha(cobalt, 0.72), 0.0),
                                        linear_color_stop(cobalt, 1.0),
                                    )
                                    .color_space(ColorSpace::Oklab)),
                            )
                        })
                        .when(pct_proc > 0.004, |d| {
                            d.child(div().h_full().w(relative(pct_proc)).bg(violet))
                        }),
                )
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
                                .gap(px(14.))
                                .child(legend_dot("Uploaded", theme.accent, &theme))
                                .child(legend_dot("Downloaded", cobalt, &theme))
                                .child(legend_dot("Hashing / Rosetta", violet, &theme))
                                .child(legend_dot("Verified", theme.success, &theme)),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .text_color(theme.text_primary)
                                .child(format!("{:.0}% transferred", (done_mb / total_mb) * 100.)),
                        ),
                ),
        );

    // Flush hairline queue of upgraded chunked TransferRow items
    let queue_list: Div = if s.uploads.is_empty() {
        div().child(
            EmptyState::new(
                IconName::Upload,
                "Transfer queue is clear",
                "Drop files above or right-click any item in Folders to stream live uploads and downloads.",
            )
            .action(
                Button::new("empty-sim-up", "Simulate upload")
                    .variant(ButtonVariant::Primary)
                    .size(ButtonSize::Sm)
                    .leading_icon(IconName::Upload)
                    .on_click(cx.listener(|this, _, _, cx| this.enqueue_demo_upload(2, cx))),
            ),
        )
    } else {
        let mut rows = Vec::with_capacity(s.uploads.len() * 2);
        for (i, u) in s.uploads.iter().enumerate() {
            if i > 0 {
                rows.push(divider(cx).into_any_element());
            }
            let uid = u.id;
            let telemetry = format_transfer_telemetry(u);
            let chunks = ((u.size_mb / 24.0).ceil() as u32).clamp(6, 16);
            rows.push(
                TransferRow::new(
                    format!("xfer-row-{uid}"),
                    u.name.clone(),
                    u.destination.clone(),
                    u.kind,
                    u.status,
                    u.progress,
                    telemetry,
                )
                .direction(u.direction)
                .chunks_total(chunks)
                .needs_rosetta(u.needs_rosetta)
                .mini_history(u.speed_history.clone())
                .pulse_phase(pulse)
                .on_toggle_pause(cx.listener(move |this, _, _, cx| {
                    if let Some(job) = this.uploads.iter_mut().find(|j| j.id == uid) {
                        job.status = match job.status {
                            TransferStatus::Uploading => TransferStatus::Paused,
                            TransferStatus::Paused => TransferStatus::Uploading,
                            other => other,
                        };
                        cx.notify();
                    }
                }))
                .on_retry(cx.listener(move |this, _, _, cx| {
                    if let Some(job) = this.uploads.iter_mut().find(|j| j.id == uid) {
                        job.status = TransferStatus::Uploading;
                        job.progress = 0.08;
                        cx.notify();
                    }
                }))
                .on_cancel(cx.listener(move |this, _, _, cx| {
                    this.uploads.retain(|j| j.id != uid);
                    this.sync_transfer_dock(cx);
                    cx.notify();
                }))
                .into_any_element(),
            );
        }

        div()
            .flex()
            .flex_col()
            .w_full()
            .rounded(theme.radii.lg)
            .rounded_smoothing_ios()
            .border_1()
            .border_color(theme.border_subtle)
            .bg(theme.bg_surface)
            .overflow_hidden()
            .children(rows)
    };

    let hero_dropzone = Dropzone::new("uploads-hero-dropzone", "pock/drive/Projects/Tower Alpha")
        .drag_active(s.dropzone_drag_active)
        .on_upload_primary("Drop CAD batch", cx.listener(|this, _, _, cx| {
            this.dropzone_drag_active = false;
            this.enqueue_demo_upload(1, cx);
        }))
        .on_upload_secondary("Burst (+3)", cx.listener(|this, _, _, cx| {
            this.dropzone_drag_active = false;
            this.enqueue_demo_upload(3, cx);
        }))
        .on_download_sample("Download archive", cx.listener(|this, _, _, cx| {
            this.enqueue_demo_download(None, cx);
        }))
        .on_toggle_drag_preview(cx.listener(|this, _, _, cx| {
            this.dropzone_drag_active = !this.dropzone_drag_active;
            cx.notify();
        }));

    let handoff_hint = div()
        .flex()
        .items_center()
        .justify_between()
        .gap(px(12.))
        .px(px(14.))
        .py(px(10.))
        .rounded(theme.radii.md)
        .bg(theme.accent_surface)
        .border_1()
        .border_color(theme.accent_border)
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(8.))
                .child(icon(IconName::Sparkles, 14., theme.accent))
                .child(
                    div()
                        .text_size(theme.ty.sm)
                        .text_color(theme.text_primary)
                        .child("Navigate anywhere while transfers run — this queue morphs smoothly into the bottom-right status dock without interrupting."),
                ),
        )
        .child(
            Button::new("test-dock-handoff", "Browse Folders")
                .variant(ButtonVariant::Soft)
                .size(ButtonSize::Xs)
                .leading_icon(IconName::Folder)
                .on_click(cx.listener(|this, _, _, cx| {
                    this.set_section(crate::sections::Section::Folders, cx);
                })),
        );

    div()
        .flex()
        .flex_col()
        .gap(px(16.))
        .child(hero_dropzone)
        .child(handoff_hint)
        .child(telemetry_card)
        .child(queue_list)
}

fn speed_metric(
    ic: IconName,
    label: &'static str,
    value: String,
    sub: String,
    color: Hsla,
    theme: &Theme,
) -> Div {
    div()
        .flex()
        .flex_col()
        .gap(px(3.))
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(6.))
                .child(icon(ic, 12., color))
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child(label),
                ),
        )
        .child(
            div()
                .text_size(px(21.))
                .font_weight(FontWeight::BOLD)
                .text_color(color)
                .child(value),
        )
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.))
                .text_color(theme.text_secondary)
                .child(sub),
        )
}

fn format_transfer_telemetry(u: &UploadJob) -> String {
    let sent = u.size_mb * u.progress;
    match u.status {
        TransferStatus::Uploading => {
            let rem_mb = (u.size_mb - sent).max(0.);
            let eta_s = if u.speed_mbps > 0.1 {
                (rem_mb / u.speed_mbps).ceil() as u32
            } else {
                0
            };
            format!(
                "{sent:.1} / {:.1} MB · {:.1} MB/s · {eta_s}s",
                u.size_mb, u.speed_mbps
            )
        }
        TransferStatus::Hashing => format!("{:.1} MB · verifying sha256", u.size_mb),
        TransferStatus::Converting => format!("{:.1} MB · rosetta worker", u.size_mb),
        TransferStatus::Paused => format!("{sent:.1} / {:.1} MB · paused", u.size_mb),
        TransferStatus::Completed => if u.direction == TransferDirection::Download { format!("{:.1} MB · saved locally", u.size_mb) } else { format!("{:.1} MB · stored & indexed", u.size_mb) },
        TransferStatus::Failed => format!("{sent:.1} / {:.1} MB · chunk timeout", u.size_mb),
    }
}

fn kpi_cell(
    label: &'static str,
    value: &'static str,
    delta: &'static str,
    series: Vec<f32>,
    color: Hsla,
    border_right: bool,
    theme: &Theme,
) -> Div {
    div()
        .flex_1()
        .min_w_0()
        .flex()
        .items_center()
        .justify_between()
        .gap(px(12.))
        .px(px(18.))
        .py(px(16.))
        .when(border_right, |d| {
            d.border_r_1().border_color(theme.border_subtle)
        })
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(3.))
                .min_w_0()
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
                        .child(value),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_secondary)
                        .truncate()
                        .child(delta),
                ),
        )
        .child(Sparkline::new(series).color(color).width(px(94.)).height(px(36.)))
}

fn legend_val(label: &'static str, value: String, color: Hsla, theme: &Theme) -> Div {
    div()
        .flex()
        .items_center()
        .gap(px(6.))
        .child(div().size(px(7.)).rounded_full().bg(color))
        .child(div().text_color(theme.text_muted).child(label))
        .child(div().text_color(theme.text_primary).child(value))
}

fn legend_dot(label: &'static str, color: Hsla, theme: &Theme) -> Div {
    div()
        .flex()
        .items_center()
        .gap(px(6.))
        .child(div().size(px(8.)).rounded_full().bg(color))
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.5))
                .text_color(theme.text_secondary)
                .child(label),
        )
}
