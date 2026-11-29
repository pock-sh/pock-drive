use gpui::{prelude::*, *};
use pock_api::{format_bytes, short_time};
use pock_ui::*;

use crate::PockApp;

pub fn render(app: &mut PockApp, _window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let is_admin = app.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false);

    let insights_card = {
        let mut c = Card::new().child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(10.))
                .mb(px(10.))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(2.))
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .child(div().size(px(7.)).bg(theme.accent))
                                .child(
                                    div()
                                        .text_size(theme.ty.heading)
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child("Storage Intelligence"),
                                ),
                        )
                        .child(
                            div()
                                .text_size(theme.ty.sm)
                                .text_color(theme.text_secondary)
                                .child("Category breakdown, exact hash duplicate finder, and largest files."),
                        ),
                )
                .child(
                    Button::new("st-refresh", "Scan Storage")
                        .variant(ButtonVariant::Soft)
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::RefreshCw)
                        .loading(app.storage_loading, 0.)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.fetch_storage_insights(cx);
                        })),
                ),
        )
        .child(ProcessingBar::new(app.storage_loading));

        if let Some(ins) = app.storage_insights.clone() {
            let total = ins.total_bytes.max(1) as f32;
            let palette = [
                theme.accent,
                hex(0x10B981),
                hex(0xF59E0B),
                hex(0x8B5CF6),
                hex(0x06B6D4),
                theme.text_muted,
            ];

            // Stacked horizontal bar
            let mut bar = div()
                .flex()
                .w_full()
                .h(px(12.))
                .rounded(theme.radii.sm)
                .overflow_hidden()
                .bg(theme.bg_inset)
                .border_1()
                .border_color(theme.border_subtle);
            for (i, cat) in ins.categories.iter().enumerate() {
                let frac = (cat.bytes as f32 / total).max(0.015);
                bar = bar.child(
                    div()
                        .h_full()
                        .flex_grow(frac)
                        .bg(palette[i % palette.len()]),
                );
            }

            let legend = div()
                .flex()
                .flex_wrap()
                .gap(px(10.))
                .mt(px(8.))
                .children(ins.categories.iter().enumerate().map(|(i, cat)| {
                    div()
                        .flex()
                        .items_center()
                        .gap(px(6.))
                        .px(px(9.))
                        .py(px(5.))
                        .rounded(theme.radii.sm)
                        .bg(theme.bg_inset)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .child(div().size(px(8.)).rounded_full().bg(palette[i % palette.len()]))
                        .child(
                            div()
                                .text_size(px(12.))
                                .font_weight(FontWeight::MEDIUM)
                                .text_color(theme.text_primary)
                                .child(cat.name.clone()),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .text_color(theme.text_muted)
                                .child(format!("{} ({})", format_bytes(cat.bytes), cat.count)),
                        )
                }));

            c = c
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(18.))
                        .py(px(8.))
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .child(div().font_family(theme.font_mono).text_size(px(11.)).text_color(theme.text_muted).child("TOTAL USED"))
                                .child(div().font_family(theme.font_display).text_size(px(22.)).font_weight(FontWeight::BOLD).text_color(theme.text_primary).child(format_bytes(ins.total_bytes))),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .child(div().font_family(theme.font_mono).text_size(px(11.)).text_color(theme.text_muted).child("FILES SCANNED"))
                                .child(div().font_family(theme.font_display).text_size(px(22.)).font_weight(FontWeight::BOLD).text_color(theme.text_primary).child(format!("{}", ins.total_files))),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .child(div().font_family(theme.font_mono).text_size(px(11.)).text_color(theme.text_muted).child("RECLAIMABLE DUPLICATES"))
                                .child(div().font_family(theme.font_display).text_size(px(22.)).font_weight(FontWeight::BOLD).text_color(if ins.reclaimable_bytes > 0 { theme.warning } else { theme.success }).child(format_bytes(ins.reclaimable_bytes))),
                        ),
                )
                .child(bar)
                .child(legend);
        } else if !app.storage_loading {
            c = c.child(
                div()
                    .text_size(theme.ty.sm)
                    .text_color(theme.text_muted)
                    .child("Click Scan Storage to inspect usage, find duplicate files, and check largest items."),
            );
        }
        c
    };

    // Duplicate Finder Card
    let dups_card = {
        let ins_opt = app.storage_insights.clone();
        let all_extra_ids: Vec<String> = ins_opt
            .as_ref()
            .map(|ins| {
                ins.duplicate_groups
                    .iter()
                    .flat_map(|g| g.nodes.iter().skip(1).map(|n| n.id.clone()))
                    .collect()
            })
            .unwrap_or_default();
        let extra_count = all_extra_ids.len();

        let mut c = Card::new().child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(10.))
                .mb(px(8.))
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
                                .child("Exact Duplicate Finder"),
                        )
                        .child(
                            div()
                                .text_size(theme.ty.sm)
                                .text_color(theme.text_secondary)
                                .child("Byte-identical files detected via cryptographic SHA-256 content hashes."),
                        ),
                )
                .when(extra_count > 0, |d| {
                    let ids_c = all_extra_ids.clone();
                    d.child(
                        Button::new("st-dedupe-all", format!("Trash {extra_count} Duplicates (Keep Originals)"))
                            .variant(ButtonVariant::Primary)
                            .size(ButtonSize::Xs)
                            .leading_icon(IconName::Trash)
                            .loading(app.storage_busy, 0.)
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.dedupe_storage_nodes(ids_c.clone(), cx);
                            })),
                    )
                }),
        );

        if let Some(ins) = ins_opt {
            if ins.duplicate_groups.is_empty() {
                c = c.child(
                    div()
                        .p(px(12.))
                        .rounded(theme.radii.md)
                        .bg(theme.bg_inset)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .text_size(theme.ty.sm)
                        .text_color(theme.success)
                        .child("Zero exact duplicate files found — your Drive storage is clean."),
                );
            } else {
                for (gi, grp) in ins.duplicate_groups.iter().take(15).enumerate() {
                    let extra_ids: Vec<String> = grp.nodes.iter().skip(1).map(|n| n.id.clone()).collect();
                    let names: Vec<String> = grp.nodes.iter().map(|n| n.name.clone()).collect();
                    c = c.child(
                        div()
                            .id(("dup-grp", gi))
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .justify_between()
                            .gap(px(10.))
                            .py(px(9.))
                            .border_t_1()
                            .border_color(theme.border_subtle)
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .flex_1()
                                    .min_w(px(180.))
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(6.))
                                            .child(
                                                div()
                                                    .text_size(theme.ty.sm)
                                                    .font_weight(FontWeight::MEDIUM)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(names.first().cloned().unwrap_or_default()),
                                            )
                                            .child(Badge::new(format!("{} copies", grp.nodes.len())).tone(Tone::Warning)),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_muted)
                                            .truncate()
                                            .child(format!("{} each · save {} · sha256 {}", format_bytes(grp.size), format_bytes(grp.reclaimable_bytes), grp.hash)),
                                    ),
                            )
                            .child(
                                Button::new(("dup-clean-one", gi), "Clean Extras")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Trash)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.dedupe_storage_nodes(extra_ids.clone(), cx);
                                    })),
                            ),
                    );
                }
            }
        }
        c
    };

    // Largest Files Card
    let largest_card = {
        let mut c = Card::new().child(
            div()
                .text_size(theme.ty.heading)
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(theme.text_primary)
                .mb(px(8.))
                .child("Largest Files"),
        );
        if let Some(ins) = app.storage_insights.clone() {
            for (li, node) in ins.largest.into_iter().take(10).enumerate() {
                let n_open = node.clone();
                let n_trash = node.clone();
                c = c.child(
                    div()
                        .id(("lrg-row", li))
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .justify_between()
                        .gap(px(8.))
                        .py(px(8.))
                        .border_t_1()
                        .border_color(theme.border_subtle)
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .flex_1()
                                .min_w(px(160.))
                                .child(icon(IconName::File, 14., theme.text_muted))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .text_color(theme.text_primary)
                                        .truncate()
                                        .child(node.name.clone()),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(12.))
                                        .text_color(theme.accent)
                                        .child(format_bytes(node.size)),
                                )
                                .child(
                                    Button::new(("lrg-open", li), "View")
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.open_viewer(n_open.clone(), None, cx);
                                        })),
                                )
                                .child(
                                    Button::icon_only(("lrg-del", li), IconName::Trash)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.trash_node(n_trash.clone(), cx);
                                        })),
                                ),
                        ),
                );
            }
        }
        c
    };

    // Automated Snapshot Backups Card (Admin)
    let backups_card = if is_admin {
        let binfo = app.admin_backups.clone();
        let enabled = binfo.as_ref().map(|b| b.config.enabled).unwrap_or(false);
        let retention = binfo.as_ref().map(|b| b.config.retention).unwrap_or(14);
        let last_run = binfo
            .as_ref()
            .map(|b| b.config.last_run_at.clone())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "Never".into());
        let snaps = binfo.as_ref().map(|b| b.snapshots.clone()).unwrap_or_default();
        // The server says when its database can't be snapshotted (PostgreSQL).
        let unsupported = binfo
            .as_ref()
            .map(|b| b.unsupported_reason.clone())
            .filter(|s| !s.is_empty());

        let mut c = Card::new()
            .child(
                div()
                    .flex()
                    .flex_wrap()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .mb(px(10.))
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(2.))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(8.))
                                    .child(div().size(px(7.)).bg(theme.success))
                                    .child(
                                        div()
                                            .text_size(theme.ty.heading)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child("Automated Snapshot Backups"),
                                    )
                                    .child(
                                        Badge::new(if enabled { "Daily Schedule ON" } else { "Manual" })
                                            .tone(if enabled { Tone::Success } else { Tone::Neutral }),
                                    ),
                            )
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .text_color(theme.text_secondary)
                                    .child(unsupported.clone().unwrap_or_else(|| {
                                        format!("Compressed SQLite snapshots with {retention}-copy retention + optional external SSD mirror. Last run: {last_run}")
                                    })),
                            ),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .gap(px(8.))
                            .child(
                                Button::new("bk-toggle", if enabled { "Disable Daily Auto" } else { "Enable Daily Auto" })
                                    .variant(if enabled { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.toggle_auto_backups(!enabled, cx);
                                    })),
                            )
                            .child(
                                Button::new("bk-run", "Run Snapshot Now")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::HardDrive)
                                    .loading(app.backups_busy, 0.)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.run_admin_backup_now(cx);
                                    })),
                            ),
                    ),
            )
            .child(
                div()
                    .flex()
                    .flex_wrap()
                    .items_center()
                    .gap(px(8.))
                    .mb(px(10.))
                    .child(
                        div().flex_1().min_w(px(200.)).child(
                            Input::new("bk-ext-dir", app.backup_ext_dir_input.downgrade())
                                .placeholder("Optional off-site / external SSD path (e.g. /Volumes/BackupSSD/pock)")
                                .size(InputSize::Sm),
                        ),
                    )
                    .child(
                        Button::new("bk-save-ext", "Save Target")
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Xs)
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.toggle_auto_backups(enabled, cx);
                            })),
                    ),
            );

        if snaps.is_empty() {
            c = c.child(
                div()
                    .text_size(theme.ty.sm)
                    .text_color(theme.text_muted)
                    .child("No snapshots created yet. Click Run Snapshot Now to create your first compressed backup."),
            );
        } else {
            for (si, snap) in snaps.iter().take(10).enumerate() {
                c = c.child(
                    div()
                        .id(("bk-snap", si))
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .justify_between()
                        .gap(px(8.))
                        .py(px(7.))
                        .border_t_1()
                        .border_color(theme.border_subtle)
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(12.))
                                .text_color(theme.text_primary)
                                .child(snap.name.clone()),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(10.))
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .text_color(theme.text_muted)
                                .child(format_bytes(snap.size))
                                .child(short_time(&snap.created_at)),
                        ),
                );
            }
        }
        Some(c)
    } else {
        None
    };

    div()
        .flex()
        .flex_col()
        .gap(px(16.))
        .child(insights_card)
        .child(dups_card)
        .child(largest_card)
        .when_some(backups_card, |d, b| d.child(b))
}
