use gpui::{prelude::*, *};
use pock_api::{format_bytes, short_time, DriveNode};
use pock_ui::*;

use crate::{
    views::browser_plan::{
        BrowserFilterKind, BrowserGroupBy, BrowserSortBy, FolderDisplayPlan, VirtualRow,
    },
    views::node_to_meta,
    PockApp,
};

pub fn render(app: &mut PockApp, window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let mode_pos = app.folder_mode_anim.sample(window, cx);
    let root_id = app.root_id().unwrap_or_default();
    let current_id = app.active_folder_id().unwrap_or_else(|| root_id.clone());

    let items_arc: std::sync::Arc<Vec<DriveNode>> = app
        .folder_cache
        .get(&current_id)
        .cloned()
        .unwrap_or_else(|| std::sync::Arc::new(Vec::new()));
    let metas_arc: Option<std::sync::Arc<Vec<(DriveItemMeta, SharedString)>>> =
        app.folder_meta_cache.get(&current_id).cloned();
    let items: &[DriveNode] = items_arc.as_slice();

    // Build breadcrumb chain from app.current_path (or fallback to root)
    let mut crumbs: Vec<(String, SharedString)> = vec![(root_id.clone(), "Drive".into())];
    for seg in &app.current_path {
        if seg.id != root_id && !seg.name.is_empty() {
            crumbs.push((seg.id.clone(), seg.name.clone().into()));
        }
    }
    if let Some(cur_node) = &app.current_folder_node {
        if cur_node.id != root_id && crumbs.last().map(|(id, _)| id) != Some(&cur_node.id) {
            crumbs.push((cur_node.id.clone(), cur_node.name.clone().into()));
        }
    }

    let vw = f32::from(window.viewport_size().width);
    let is_phone = vw < 640.;
    let can_go_up = crumbs.len() > 1;
    let parent_id = if crumbs.len() >= 2 {
        Some(crumbs[crumbs.len() - 2].0.clone())
    } else {
        None
    };
    let folder_for_create = current_id.clone();
    let folder_for_refresh = current_id.clone();
    let is_pinned_cur = !current_id.is_empty() && current_id != root_id && app.is_node_pinned(&current_id);
    let cur_pin_node = if !current_id.is_empty() && current_id != root_id {
        app.current_folder_node.clone().or_else(|| {
            Some(DriveNode {
                id: current_id.clone(),
                kind: "folder".into(),
                name: crumbs
                    .last()
                    .map(|(_, n)| n.to_string())
                    .unwrap_or_else(|| "Folder".into()),
                ..Default::default()
            })
        })
    } else {
        None
    };
    let scoped_actions = app.scoped_actions_for_folder(&current_id);

    // Single unified slim folder chrome on desktop; clean 2-row header + toolbar on phone.
    let folder_bar = div()
        .flex()
        .when(is_phone, |d| d.flex_col().items_stretch().gap(px(8.)))
        .when(!is_phone, |d| d.flex_wrap().items_center().justify_between().gap(px(10.)).min_h(px(36.)))
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(6.))
                .min_w_0()
                .when(!is_phone, |d| d.flex_1())
                .when(can_go_up, |d| {
                    let pid = parent_id.clone().unwrap_or_default();
                    d.child(
                        Button::new("drive-up", "←")
                            .variant(if is_phone { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                            .size(if is_phone { ButtonSize::Sm } else { ButtonSize::Xs })
                            .tooltip("Up to parent folder")
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.open_folder(pid.clone(), TransitionKind::Back, cx);
                            })),
                    )
                })
                .child({
                    let visible_crumbs: Vec<(usize, (String, SharedString))> = if is_phone && crumbs.len() > 2 {
                        crumbs.iter().cloned().enumerate().skip(crumbs.len() - 2).collect()
                    } else {
                        crumbs.iter().cloned().enumerate().collect()
                    };
                    div()
                        .flex()
                        .items_center()
                        .gap(px(3.))
                        .flex_1()
                        .min_w_0()
                        .overflow_hidden()
                        .children(visible_crumbs.into_iter().enumerate().map(|(vis_i, (ci, (cid, label)))| {
                            let ci = if is_phone && vis_i == 0 { 0 } else { ci };
                            let is_last = cid == current_id;
                            let id_click = cid.clone();
                            div()
                                .flex()
                                .items_center()
                                .gap(px(3.))
                                .min_w_0()
                                .when(ci > 0, |d| {
                                    d.child(icon(IconName::ChevronRight, 11., theme.text_muted))
                                })
                                .child(
                                    div()
                                        .id(("dcrumb", ci))
                                        .flex()
                                        .items_center()
                                        .gap(px(5.))
                                        .px(px(if is_last { 4. } else { 6. }))
                                        .py(px(2.))
                                        .rounded(theme.radii.sm)
                                        .cursor_pointer()
                                        .min_w_0()
                                        .when(is_last, |d| d.font_family(theme.font_display))
                                        .text_size(if is_last {
                                            if is_phone {
                                                px(17.5)
                                            } else if theme.config.font_pairing == FontPairing::Editorial {
                                                px(22.)
                                            } else {
                                                px(18.5)
                                            }
                                        } else {
                                            px(13.)
                                        })
                                        .font_weight(if is_last {
                                            FontWeight::BOLD
                                        } else {
                                            FontWeight::MEDIUM
                                        })
                                        .text_color(if is_last {
                                            theme.text_primary
                                        } else {
                                            theme.text_muted
                                        })
                                        .hover(|st| {
                                            st.bg(theme.bg_surface_hover)
                                                .text_color(theme.text_primary)
                                        })
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.open_folder(
                                                id_click.clone(),
                                                TransitionKind::Back,
                                                cx,
                                            );
                                        }))
                                        .when(ci == 0, |d| {
                                            d.child(icon(IconName::PockLogo, 14., theme.accent))
                                        })
                                        .child(div().truncate().child(label)),
                                )
                        }))
                })
                .child(
                    div()
                        .ml(px(4.))
                        .px(px(7.))
                        .py(px(2.))
                        .rounded_full()
                        .bg(theme.bg_surface)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .flex_none()
                        .child(format!("{}", items.len())),
                )
                .when_some(cur_pin_node, |d, pnode| {
                    d.child(
                        Button::icon_only("drive-pin-cur", IconName::Pin)
                            .variant(if is_pinned_cur {
                                ButtonVariant::Soft
                            } else {
                                ButtonVariant::Ghost
                            })
                            .size(ButtonSize::Xs)
                            .tooltip(if is_pinned_cur {
                                "Pinned to sidebar (click to unpin)"
                            } else {
                                "Pin folder to sidebar"
                            })
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.toggle_pin(pnode.clone(), cx);
                            })),
                    )
                }),
        )
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .when(is_phone, |d| d.justify_between())
                .gap(px(6.))
                .flex_none()
                .children(scoped_actions.into_iter().enumerate().map(|(ai, act)| {
                    let act_click = act.clone();
                    let active_for_act: Vec<&pock_api::PluginRun> = app
                        .active_plugin_runs
                        .iter()
                        .filter(|r| r.binding_id == act.binding_id || r.target_node_id == current_id)
                        .collect();
                    let (btn_lbl, btn_tip, is_busy) = if let Some(first) = active_for_act.first() {
                        let pct = first.progress.min(99);
                        let lbl = if active_for_act.len() > 1 {
                            format!("{} downloading · {}%", active_for_act.len(), pct)
                        } else if pct > 0 {
                            format!("Downloading {}%", pct)
                        } else {
                            "Downloading…".into()
                        };
                        let stage = if first.stage.is_empty() {
                            "Downloading on Worker Mesh…".into()
                        } else {
                            format!("{} — {}", first.display_name, first.stage)
                        };
                        (lbl, stage, true)
                    } else {
                        (act.label.clone(), act.description.clone(), false)
                    };
                    Button::new(("plugin-bar-act", ai), btn_lbl)
                        .variant(ButtonVariant::Primary)
                        .size(ButtonSize::Xs)
                        .leading_icon(crate::views::plugins::plugin_icon(&act.icon))
                        .loading(is_busy, 0.0)
                        .tooltip(btn_tip)
                        .on_click(cx.listener(move |this, _, w, cx| {
                            this.open_plugin_action_modal(act_click.clone(), "ui".into(), w, cx);
                        }))
                }))
                .child(
                    Button::new("drive-new-folder", if is_phone { "" } else { "New folder" })
                        .variant(ButtonVariant::Soft)
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::FolderPlus)
                        .tooltip("Create a new folder here")
                        .on_click(cx.listener(move |this, _, w, cx| {
                            this.open_new_folder_modal(folder_for_create.clone(), w, cx);
                        })),
                )
                .child(
                    Button::icon_only("drive-refresh", IconName::RefreshCw)
                        .variant(ButtonVariant::Ghost)
                        .size(ButtonSize::Xs)
                        .tooltip("Refresh current folder")
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.fetch_folder(folder_for_refresh.clone(), cx);
                        })),
                )
                .when(is_phone && !items.is_empty(), |d| {
                    let has_filter = app.browser_filter_kind != BrowserFilterKind::All
                        || app.browser_filter_starred
                        || app.browser_filter_tag.is_some()
                        || !app.find_input.read(cx).as_str().trim().is_empty()
                        || app.browser_sort != BrowserSortBy::Name
                        || app.browser_group != BrowserGroupBy::None;
                    d.child(
                        Button::new("drive-mob-filter", if has_filter { "Filters •" } else { "Filters" })
                            .variant(if app.mobile_filters_open || has_filter {
                                ButtonVariant::Soft
                            } else {
                                ButtonVariant::Ghost
                            })
                            .size(ButtonSize::Xs)
                            .leading_icon(IconName::Sliders)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.mobile_filters_open = !this.mobile_filters_open;
                                cx.notify();
                            })),
                    )
                })
                .child({
                    let (seg_items, seg_active, seg_pos) = if is_phone {
                        let mapped_idx = match app.folder_mode {
                            0 => 0,
                            1 => 1,
                            _ => 2,
                        };
                        (
                            vec![
                                SegmentItem::new("List").icon(IconName::List),
                                SegmentItem::new("Grid").icon(IconName::Grid),
                                SegmentItem::new("Map").icon(IconName::Sparkles),
                            ],
                            mapped_idx,
                            mapped_idx as f32,
                        )
                    } else {
                        (
                            vec![
                                SegmentItem::new("List").icon(IconName::List),
                                SegmentItem::new("Grid").icon(IconName::Grid),
                                SegmentItem::new("Cols").icon(IconName::Layers),
                                SegmentItem::new("Map").icon(IconName::Sparkles),
                            ],
                            app.folder_mode,
                            mode_pos,
                        )
                    };
                    SegmentedControl::new("drive-view-mode", seg_items, seg_active, seg_pos)
                        .item_width(if is_phone { 56. } else { 72. })
                        .on_select(cx.listener(move |this, &idx, _, cx| {
                            let target = if is_phone && idx == 2 { 3 } else { idx };
                            if this.folder_mode != target {
                                this.folder_mode = target;
                                this.folder_mode_anim.set_target(target as f32, cx);
                                this.folder_transition
                                    .trigger(TransitionKind::CrossLayout, cx);
                                if target == 2 {
                                    this.ensure_miller_chain_loaded(cx);
                                }
                                cx.notify();
                            }
                        }))
                }),
        );

        // Compute responsive grid geometry once so cached FolderDisplayPlan and toolbar share it
    let sidebar_w = if vw < 860. {
        0.
    } else {
        match theme.config.shell_layout {
            ShellLayout::TopDock | ShellLayout::FloatingDock => 0.,
            ShellLayout::MinimalRail => 64.,
            ShellLayout::ArcFrame => theme.config.sidebar_style.width_px() + 28.,
            ShellLayout::Classic | ShellLayout::RightSidebar => {
                let extra = if theme.config.sidebar_material == SidebarMaterial::Floating { 24. } else { 12. };
                theme.config.sidebar_style.width_px() + extra
            }
        }
    };
    let pad = if vw < 600. {
        12.
    } else if vw < 1024. {
        18.
    } else {
        24.
    };
    let avail = (vw - sidebar_w - pad * 2.).max(260.);
    let extra_gap = if theme.config.card_style == CardStyle::Neobrutalist { 4. } else { 0. };
    let gap = ((if vw < 600. { 10. } else { 14. }) * theme.density_scale + extra_gap).round();
    let target_w = theme.config.card_size.grid_target_width(vw < 600.);
    let cols = ((avail + gap) / (target_w + gap))
        .floor()
        .clamp(2.0, 10.0) as usize;
    let card_h = theme.config.card_size.card_height();
    let list_row_h = ((if is_phone { 64.0 } else { 58.0 }) * theme.density_scale).round();
    let row_stride = card_h + gap;

    let plan_opt: Option<std::sync::Arc<FolderDisplayPlan>> = if !items.is_empty() && app.folder_mode != 2 {
        Some(
            app.ensure_browser_plan(
                &current_id,
                items,
                metas_arc.as_deref().map(|v| v.as_slice()),
                app.folder_mode,
                cols,
                row_stride,
                list_row_h,
                cx,
            ),
        )
    } else {
        None
    };

    let controls_bar = if !items.is_empty() && app.folder_mode != 2 && (!is_phone || app.mobile_filters_open) {
        Some(render_controls_bar(
            app,
            plan_opt.as_deref(),
            is_phone,
            cx,
        ))
    } else {
        None
    };

    let body = if app.loading_folder && items.is_empty() {
        div()
            .flex()
            .flex_col()
            .gap(px(10.))
            .child(Skeleton::new(relative(1.0), px(54.), 0.5))
            .child(Skeleton::new(relative(1.0), px(54.), 0.5))
            .child(Skeleton::new(relative(1.0), px(54.), 0.5))
    } else {
        match app.folder_mode {
            0 => render_list(
                app,
                &items_arc,
                metas_arc.as_deref(),
                plan_opt.as_deref(),
                is_phone,
                window,
                cx,
            ),
            1 => render_grid(
                app,
                &items_arc,
                metas_arc.as_deref(),
                plan_opt.as_deref(),
                cols,
                gap,
                window,
                cx,
            ),
            2 => render_miller_columns(app, window, cx),
            _ => crate::views::cluster_map::render(app, &current_id, &root_id, window, cx),
        }
    };

    let folder_live_runs: Vec<pock_api::PluginRun> = app
        .active_plugin_runs
        .iter()
        .filter(|r| r.target_node_id == current_id)
        .cloned()
        .collect();

    let live_downloads_strip: Option<Div> = if !folder_live_runs.is_empty() && app.folder_mode != 2 {
        if app.folder_mode == 1 {
            // Grid View: Live Downloading File Preview Cards matching FileCard geometry!
            let card_h = theme.config.card_size.card_height();
            Some(
                div()
                    .flex()
                    .flex_wrap()
                    .gap(px(gap))
                    .children(folder_live_runs.into_iter().enumerate().map(|(ri, run)| {
                        let pct = (run.progress as f32).clamp(2.0, 99.0);
                        let name = if !run.display_name.is_empty() {
                            run.display_name.clone()
                        } else if !run.created_filename.is_empty() {
                            run.created_filename.clone()
                        } else {
                            "Downloading media…".into()
                        };
                        let stage = if run.stage.is_empty() {
                            "Downloading on Worker Mesh…".into()
                        } else {
                            run.stage.clone()
                        };
                        div()
                            .id(("live-dl-card", ri))
                            .w(px(232.))
                            .h(px(card_h))
                            .flex()
                            .flex_col()
                            .rounded(theme.radii.md)
                            .rounded_smoothing_ios()
                            .bg(theme.bg_surface)
                            .border_1()
                            .border_color(theme.accent_border)
                            .overflow_hidden()
                            .child(
                                // Live preview area showing download progress!
                                div()
                                    .relative()
                                    .flex_1()
                                    .w_full()
                                    .rounded_t(theme.radii.md)
                                    .bg(linear_gradient(
                                        140.,
                                        linear_color_stop(with_alpha(theme.accent, if theme.is_dark { 0.22 } else { 0.14 }), 0.0),
                                        linear_color_stop(theme.bg_inset, 1.0),
                                    ))
                                    .flex()
                                    .flex_col()
                                    .items_center()
                                    .justify_center()
                                    .gap(px(8.))
                                    .px(px(14.))
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(6.))
                                            .child(icon(IconName::Download, 18., theme.accent))
                                            .child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(22.))
                                                    .font_weight(FontWeight::BOLD)
                                                    .text_color(theme.text_primary)
                                                    .child(format!("{}%", run.progress.min(99))),
                                            ),
                                    )
                                    .child(
                                        div()
                                            .w_full()
                                            .h(px(5.))
                                            .rounded_full()
                                            .bg(with_alpha(theme.text_primary, 0.12))
                                            .overflow_hidden()
                                            .child(
                                                div()
                                                    .h_full()
                                                    .w(relative(pct / 100.0))
                                                    .rounded_full()
                                                    .bg(theme.accent),
                                            ),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.5))
                                            .text_color(theme.text_secondary)
                                            .truncate()
                                            .max_w_full()
                                            .child(stage),
                                    ),
                            )
                            .child(
                                div()
                                    .px(px(10.))
                                    .py(px(8.))
                                    .border_t_1()
                                    .border_color(theme.border_subtle)
                                    .bg(theme.bg_surface)
                                    .rounded_b(theme.radii.md)
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .gap(px(6.))
                                    .child(
                                        div()
                                            .flex_1()
                                            .min_w_0()
                                            .text_size(px(12.5))
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .truncate()
                                            .child(name),
                                    )
                                    .child(Badge::new("Live").tone(Tone::Accent).dot(true)),
                            )
                    })),
            )
        } else {
            // List View: Live Downloading File Rows right above the file list!
            Some(
                div()
                    .flex()
                    .flex_col()
                    .w_full()
                    .rounded(theme.radii.md)
                    .border_1()
                    .border_color(theme.accent_border)
                    .bg(theme.accent_surface)
                    .overflow_hidden()
                    .children(folder_live_runs.into_iter().enumerate().map(|(ri, run)| {
                        let pct = (run.progress as f32).clamp(2.0, 99.0);
                        let name = if !run.display_name.is_empty() {
                            run.display_name.clone()
                        } else {
                            "Downloading media…".into()
                        };
                        let stage = if run.stage.is_empty() {
                            "Downloading on Worker Mesh…".into()
                        } else {
                            run.stage.clone()
                        };
                        div()
                            .id(("live-dl-row", ri))
                            .flex()
                            .items_center()
                            .justify_between()
                            .gap(px(12.))
                            .px(px(14.))
                            .py(px(10.))
                            .when(ri > 0, |d| d.border_t_1().border_color(theme.border_subtle))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(10.))
                                    .flex_1()
                                    .min_w_0()
                                    .child(icon(IconName::Download, 16., theme.accent))
                                    .child(
                                        div()
                                            .flex()
                                            .flex_col()
                                            .gap(px(2.))
                                            .flex_1()
                                            .min_w_0()
                                            .child(
                                                div()
                                                    .text_size(px(13.5))
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(name),
                                            )
                                            .child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(11.))
                                                    .text_color(theme.text_secondary)
                                                    .truncate()
                                                    .child(stage),
                                            ),
                                    ),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(10.))
                                    .flex_none()
                                    .child(
                                        div()
                                            .w(px(120.))
                                            .h(px(5.))
                                            .rounded_full()
                                            .bg(with_alpha(theme.text_primary, 0.12))
                                            .overflow_hidden()
                                            .child(
                                                div()
                                                    .h_full()
                                                    .w(relative(pct / 100.0))
                                                    .rounded_full()
                                                    .bg(theme.accent),
                                            ),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(12.))
                                            .font_weight(FontWeight::BOLD)
                                            .text_color(theme.accent)
                                            .child(format!("{}%", run.progress.min(99))),
                                    ),
                            )
                    })),
            )
        }
    } else {
        None
    };

    let body_with_live = if let Some(strip) = live_downloads_strip {
        div().flex().flex_col().gap(px(10.)).child(strip).child(body)
    } else {
        body
    };

    let transitioned = app.folder_transition.apply(body_with_live, window, cx);

    let canvas_folder_id = current_id.clone();
    div()
        .flex()
        .flex_col()
        .gap(px(10.))
        .min_h(px(620.))
        .on_mouse_down(MouseButton::Left, cx.listener(|this, _, _, cx| {
            if this.selected_node_id.is_some() {
                this.selected_node_id = None;
                cx.notify();
            }
        }))
        .on_mouse_down(MouseButton::Right, cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
            cx.stop_propagation();
            this.open_folder_canvas_menu(ev.position, canvas_folder_id.clone(), cx);
        }))
        .child(folder_bar)
        .when_some(controls_bar, |d, bar| d.child(bar))
        .child(transitioned)
}

fn render_controls_bar(
    app: &PockApp,
    plan: Option<&FolderDisplayPlan>,
    is_phone: bool,
    cx: &mut Context<PockApp>,
) -> Div {
    let theme = cx.theme().clone();
    let find_q = app.find_input.read(cx).as_str().trim().to_string();
    let has_active_filter = app.browser_filter_kind != BrowserFilterKind::All
        || app.browser_filter_starred
        || app.browser_filter_tag.is_some()
        || !find_q.is_empty();

    let kind_mask = plan.map(|p| p.available_kinds_mask).unwrap_or(0);
    let top_tags: Vec<(SharedString, usize)> = plan
        .map(|p| p.top_tags.clone())
        .unwrap_or_default();
    let matched = plan.map(|p| p.matched_count).unwrap_or(0);
    let total = plan.map(|p| p.total_count).unwrap_or(0);

    // Row 1: Sort + Direction | Group | Find (⌘F)
    let sort_bar = div()
        .flex()
        .items_center()
        .flex_wrap()
        .gap(px(4.))
        .child(
            div()
                .text_size(px(11.))
                .font_weight(FontWeight::MEDIUM)
                .text_color(theme.text_muted)
                .mr(px(2.))
                .child("Sort"),
        )
        .children(BrowserSortBy::ALL.into_iter().map(|s| {
            let active = app.browser_sort == s;
            let dir = if active {
                if app.browser_sort_asc { " ↑" } else { " ↓" }
            } else {
                ""
            };
            div()
                .id(("bsort", s as usize))
                .px(px(7.))
                .py(px(2.5))
                .rounded(theme.radii.sm)
                .cursor_pointer()
                .text_size(px(12.))
                .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                .bg(if active { theme.accent_surface } else { theme.bg_inset })
                .border_1()
                .border_color(if active { theme.accent_border } else { theme.border_subtle })
                .text_color(if active { theme.accent } else { theme.text_secondary })
                .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                .on_click(cx.listener(move |this, _, _, cx| {
                    this.set_browser_sort(s, cx);
                }))
                .child(format!("{}{}", s.label(), dir))
        }));

    let group_bar = div()
        .flex()
        .items_center()
        .flex_wrap()
        .gap(px(4.))
        .child(
            div()
                .text_size(px(11.))
                .font_weight(FontWeight::MEDIUM)
                .text_color(theme.text_muted)
                .mr(px(2.))
                .child("Group"),
        )
        .children(BrowserGroupBy::ALL.into_iter().map(|g| {
            let active = app.browser_group == g;
            div()
                .id(("bgrp", g as usize))
                .px(px(7.))
                .py(px(2.5))
                .rounded(theme.radii.sm)
                .cursor_pointer()
                .text_size(px(12.))
                .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                .bg(if active { theme.accent_surface } else { theme.bg_inset })
                .border_1()
                .border_color(if active { theme.accent_border } else { theme.border_subtle })
                .text_color(if active { theme.accent } else { theme.text_secondary })
                .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                .on_click(cx.listener(move |this, _, _, cx| {
                    this.set_browser_group(g, cx);
                }))
                .child(g.label())
        }));

    let find_btn = div()
        .id("browser-open-find")
        .flex()
        .items_center()
        .gap(px(5.))
        .px(px(8.))
        .py(px(2.5))
        .rounded(theme.radii.sm)
        .cursor_pointer()
        .bg(if app.find_open || !find_q.is_empty() {
            theme.accent_surface
        } else {
            theme.bg_inset
        })
        .border_1()
        .border_color(if app.find_open || !find_q.is_empty() {
            theme.accent_border
        } else {
            theme.border_subtle
        })
        .text_size(px(12.))
        .text_color(if app.find_open || !find_q.is_empty() {
            theme.accent
        } else {
            theme.text_secondary
        })
        .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
        .on_click(cx.listener(|this, _, w, cx| {
            if this.find_open {
                this.close_find(w, cx);
            } else {
                this.open_find(w, cx);
            }
        }))
        .child(icon(
            IconName::Search,
            12.,
            if app.find_open || !find_q.is_empty() {
                theme.accent
            } else {
                theme.text_muted
            },
        ))
        .child(if !find_q.is_empty() {
            format!("\"{find_q}\"")
        } else if is_phone {
            "Find".into()
        } else {
            "Find ⌘F".into()
        });

    let top_row = div()
        .flex()
        .flex_wrap()
        .items_center()
        .justify_between()
        .gap(px(10.))
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .gap(px(12.))
                .child(sort_bar)
                .child(group_bar),
        )
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(8.))
                .when(has_active_filter, |d| {
                    d.child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(11.))
                            .text_color(theme.text_secondary)
                            .child(format!("{matched} / {total}")),
                    )
                })
                .child(
                    div()
                        .id("browser-warm-thumbs")
                        .flex()
                        .items_center()
                        .gap(px(5.))
                        .px(px(8.))
                        .py(px(4.))
                        .rounded(theme.radii.sm)
                        .cursor_pointer()
                        .bg(theme.bg_inset)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .text_size(px(12.))
                        .text_color(if app.warming_thumbs { theme.accent } else { theme.text_secondary })
                        .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.warm_current_folder_thumbnails(cx);
                        }))
                        .child(icon(IconName::Sparkles, 12., if app.warming_thumbs { theme.accent } else { theme.text_muted }))
                        .when(!is_phone, |d| d.child(if app.warming_thumbs { "Warming…" } else { "Warm thumbs" })),
                )
                .child(find_btn),
        );

    // Row 2: Type filters + Starred + Folder Tags (shown whenever folder has >1 kinds, tags, or active filter)
    let present_kind_count = kind_mask.count_ones();
    let show_filter_row = present_kind_count > 1 || !top_tags.is_empty() || has_active_filter;

    div()
        .flex()
        .flex_wrap()
        .items_center()
        .justify_between()
        .gap(px(8.))
        .py(px(5.))
        .border_b_1()
        .border_color(theme.border_subtle)
        .child(top_row)
        .when(show_filter_row, |d| {
            let mut filter_row = div()
                .flex()
                .flex_wrap()
                .items_center()
                .gap(px(4.))
                .child(
                    div()
                        .text_size(px(11.))
                        .font_weight(FontWeight::MEDIUM)
                        .text_color(theme.text_muted)
                        .mr(px(2.))
                        .child("Filter"),
                );

            for fk in BrowserFilterKind::ALL {
                if fk != BrowserFilterKind::All
                    && (kind_mask & fk.bit()) == 0
                    && app.browser_filter_kind != fk
                {
                    continue;
                }
                let active = app.browser_filter_kind == fk;
                filter_row = filter_row.child(
                    div()
                        .id(("bfk", fk as usize))
                        .px(px(8.))
                        .py(px(3.))
                        .rounded(theme.radii.pill)
                        .cursor_pointer()
                        .text_size(px(11.5))
                        .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                        .bg(if active { theme.accent_surface } else { theme.bg_inset })
                        .border_1()
                        .border_color(if active { theme.accent_border } else { theme.border_subtle })
                        .text_color(if active { theme.accent } else { theme.text_secondary })
                        .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.browser_filter_kind = fk;
                            this.scroll.set_offset(point(px(0.), px(0.)));
                            cx.notify();
                        }))
                        .child(fk.label()),
                );
            }

            // Starred toggle pill
            let star_active = app.browser_filter_starred;
            filter_row = filter_row.child(
                div()
                    .id("bf-starred")
                    .flex()
                    .items_center()
                    .gap(px(4.))
                    .px(px(8.))
                    .py(px(3.))
                    .rounded(theme.radii.pill)
                    .cursor_pointer()
                    .text_size(px(11.5))
                    .font_weight(if star_active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                    .bg(if star_active {
                        with_alpha(theme.warning, 0.16)
                    } else {
                        theme.bg_inset
                    })
                    .border_1()
                    .border_color(if star_active {
                        with_alpha(theme.warning, 0.45)
                    } else {
                        theme.border_subtle
                    })
                    .text_color(if star_active { theme.warning } else { theme.text_secondary })
                    .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.browser_filter_starred = !this.browser_filter_starred;
                        this.scroll.set_offset(point(px(0.), px(0.)));
                        cx.notify();
                    }))
                    .child(icon(
                        IconName::Star,
                        11.,
                        if star_active { theme.warning } else { theme.text_muted },
                    ))
                    .child("Starred"),
            );

            // Top folder tag chips
            for (ti, (tag_name, tag_count)) in top_tags.iter().enumerate() {
                let t_str = tag_name.to_string();
                let active = app
                    .browser_filter_tag
                    .as_deref()
                    .map(|cur| cur.eq_ignore_ascii_case(&t_str))
                    .unwrap_or(false);
                filter_row = filter_row.child(
                    div()
                        .id(("bftag", ti))
                        .flex()
                        .items_center()
                        .gap(px(4.))
                        .px(px(8.))
                        .py(px(3.))
                        .rounded(theme.radii.pill)
                        .cursor_pointer()
                        .text_size(px(11.5))
                        .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                        .bg(if active { theme.accent_surface } else { theme.bg_inset })
                        .border_1()
                        .border_color(if active { theme.accent_border } else { theme.border_subtle })
                        .text_color(if active { theme.accent } else { theme.text_secondary })
                        .hover(|st| st.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            if this
                                .browser_filter_tag
                                .as_deref()
                                .map(|c| c.eq_ignore_ascii_case(&t_str))
                                .unwrap_or(false)
                            {
                                this.browser_filter_tag = None;
                            } else {
                                this.browser_filter_tag = Some(t_str.clone());
                            }
                            this.scroll.set_offset(point(px(0.), px(0.)));
                            cx.notify();
                        }))
                        .child(format!("#{tag_name}"))
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(10.))
                                .text_color(theme.text_muted)
                                .child(format!("{tag_count}")),
                        ),
                );
            }

            if has_active_filter {
                filter_row = filter_row.child(
                    div()
                        .id("bf-clear")
                        .flex()
                        .items_center()
                        .gap(px(3.))
                        .px(px(8.))
                        .py(px(3.))
                        .rounded(theme.radii.pill)
                        .cursor_pointer()
                        .text_size(px(11.5))
                        .text_color(theme.danger)
                        .bg(with_alpha(theme.danger, 0.10))
                        .border_1()
                        .border_color(with_alpha(theme.danger, 0.28))
                        .hover(|st| st.bg(with_alpha(theme.danger, 0.18)))
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.clear_browser_filters(cx);
                        }))
                        .child(icon(IconName::X, 11., theme.danger))
                        .child("Clear"),
                );
            }

            d.child(filter_row)
        })
}

fn render_group_header(
    idx: usize,
    key: SharedString,
    label: SharedString,
    meta: SharedString,
    collapsed: bool,
    cx: &mut Context<PockApp>,
) -> AnyElement {
    let theme = cx.theme().clone();
    let toggle_key = key.to_string();
    div()
        .id(("grp-hdr", idx))
        .flex()
        .items_center()
        .gap(px(8.))
        .w_full()
        .h(px(38.))
        .px(px(4.))
        .rounded(theme.radii.sm)
        .cursor_pointer()
        .hover(|s| s.bg(theme.bg_surface_hover))
        .on_click(cx.listener(move |this, _, _, cx| {
            this.toggle_group_collapsed(toggle_key.clone(), cx);
        }))
        .child(icon(
            if collapsed {
                IconName::ChevronRight
            } else {
                IconName::ChevronDown
            },
            14.,
            theme.text_muted,
        ))
        .child(
            div()
                .text_size(theme.ty.body)
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(theme.text_primary)
                .child(label),
        )
        .child(
            div()
                .px(px(7.))
                .py(px(2.))
                .rounded(theme.radii.pill)
                .bg(theme.bg_inset)
                .border_1()
                .border_color(theme.border_subtle)
                .font_family(theme.font_mono)
                .text_size(px(11.))
                .text_color(theme.text_secondary)
                .child(meta),
        )
        .child(div().flex_1().h(px(1.)).bg(theme.border_subtle))
        .into_any_element()
}

fn render_list(
    app: &mut PockApp,
    items_arc: &std::sync::Arc<Vec<DriveNode>>,
    metas: Option<&Vec<(DriveItemMeta, SharedString)>>,
    plan_opt: Option<&FolderDisplayPlan>,
    is_phone: bool,
    window: &mut Window,
    cx: &mut Context<PockApp>,
) -> Div {
    let theme = cx.theme().clone();
    let items: &[DriveNode] = items_arc.as_slice();
    if items.is_empty() {
        let cur = app.active_folder_id().unwrap_or_default();
        return div().child(
            EmptyState::new(
                IconName::Folder,
                "This folder is empty",
                "Drop files above or create a subfolder to get started.",
            )
            .action(
                Button::new("empty-new-folder", "New folder")
                    .variant(ButtonVariant::Primary)
                    .leading_icon(IconName::FolderPlus)
                    .on_click(cx.listener(move |this, _, w, cx| {
                        this.open_new_folder_modal(cur.clone(), w, cx);
                    })),
            ),
        );
    }

    let Some(plan) = plan_opt else {
        return div();
    };
    if plan.matched_count == 0 {
        return div().child(
            EmptyState::new(
                IconName::Search,
                "No matching items",
                "Try adjusting your search query or active filters.",
            )
            .action(
                Button::new("empty-clear-filters", "Clear filters")
                    .variant(ButtonVariant::Soft)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.clear_browser_filters(cx);
                    })),
            ),
        );
    }

    const HEADER_OFFSET: f32 = 280.0;
    const OVERSCAN_PX: f32 = 180.0;

    let scroll_y = (-f32::from(app.scroll.offset().y)).max(0.0);
    let vh = f32::from(window.viewport_size().height).max(400.0);
    let rel_top = (scroll_y - HEADER_OFFSET - OVERSCAN_PX).max(0.0);
    let rel_bot = (scroll_y - HEADER_OFFSET + vh + OVERSCAN_PX).max(vh + OVERSCAN_PX);

    let total_vrows = plan.rows.len();
    let first_vrow = plan.rows.partition_point(|r| r.y() + r.h() < rel_top).min(total_vrows);
    let last_vrow = plan.rows.partition_point(|r| r.y() <= rel_bot).min(total_vrows);

    let is_scrolling = app.note_scroll_position(scroll_y, cx);
    let mut mounted_items: u32 = 0;
    for r in &plan.rows[first_vrow..last_vrow] {
        if matches!(r, VirtualRow::ListRow { .. }) {
            mounted_items += 1;
        }
    }
    app.perf.view_kind = 2;
    app.perf.mounted = mounted_items;
    app.perf.total = plan.matched_count as u32;
    app.perf.cols = 1;
    app.perf.first_row = first_vrow as u32;
    app.perf.last_row = last_vrow as u32;
    app.perf.total_rows = total_vrows as u32;
    app.perf.scroll_y = scroll_y;
    app.perf.scrolling = is_scrolling;

    if !is_scrolling {
        let mut vis_nodes: Vec<DriveNode> = Vec::with_capacity(mounted_items as usize);
        for r in &plan.rows[first_vrow..last_vrow] {
            if let VirtualRow::ListRow { idx, .. } = r {
                if let Some(n) = items.get(*idx) {
                    vis_nodes.push(n.clone());
                }
            }
        }
        app.ensure_visible_drive_thumbnails(&vis_nodes, cx);
    }

    let top_h = plan.rows.get(first_vrow).map(|r| r.y()).unwrap_or(0.0);
    let rendered_end_y = if last_vrow > 0 {
        plan.rows.get(last_vrow - 1).map(|r| r.y() + r.h()).unwrap_or(0.0)
    } else {
        0.0
    };
    let bottom_h = (plan.total_height - rendered_end_y).max(0.0);

    let mut children: Vec<AnyElement> = Vec::with_capacity(last_vrow.saturating_sub(first_vrow) + 2);
    if top_h > 0.0 {
        children.push(div().w_full().h(px(top_h)).into_any_element());
    }

    let mut prev_end_y = top_h;
    for (v_off, vrow) in plan.rows[first_vrow..last_vrow].iter().enumerate() {
        let gap_before = (vrow.y() - prev_end_y).max(0.0);
        if gap_before > 0.5 {
            children.push(div().w_full().h(px(gap_before)).into_any_element());
        }
        prev_end_y = vrow.y() + vrow.h();

        match vrow {
            VirtualRow::Header {
                key,
                label,
                meta,
                collapsed,
                ..
            } => {
                children.push(render_group_header(
                    first_vrow + v_off,
                    key.clone(),
                    label.clone(),
                    meta.clone(),
                    *collapsed,
                    cx,
                ));
            }
            VirtualRow::ListRow {
                idx,
                is_first,
                is_last,
                ..
            } => {
                let abs_idx = *idx;
                let node = &items[abs_idx];
                let is_sel = app.is_node_highlighted(&node.id);
                let meta = metas
                    .and_then(|m| m.get(abs_idx))
                    .map(|(m, _)| m.clone())
                    .unwrap_or_else(|| node_to_meta(node));
                let a1 = items_arc.clone();
                let a2 = items_arc.clone();
                let a3 = items_arc.clone();
                let a4 = items_arc.clone();

                children.push(
                    div()
                        .w_full()
                        .bg(theme.bg_surface)
                        .border_x_1()
                        .border_color(theme.border_subtle)
                        .when(*is_first, |d| {
                            d.border_t_1().rounded_t(theme.radii.md).overflow_hidden()
                        })
                        .when(!*is_first, |d| d.border_t_1())
                        .when(*is_last, |d| {
                            d.border_b_1().rounded_b(theme.radii.md).overflow_hidden()
                        })
                        .child(
                            FileRow::new(meta)
                                .flush(true)
                                .compact(is_phone)
                                .selected(is_sel)
                                .thumbnail(app.thumbnail_image(&node.id))
                                .on_select(cx.listener(move |this, ev: &ClickEvent, _, cx| {
                                    if let Some(n) = a1.get(abs_idx).cloned() {
                                        let pos = this
                                            .browser_plan
                                            .as_ref()
                                            .and_then(|p| p.match_targets.iter().position(|&(i, _)| i == abs_idx));
                                        this.handle_item_click(n, pos, ev.modifiers(), cx);
                                    }
                                }))
                                .on_star(cx.listener(move |this, _, _, cx| {
                                    if let Some(n) = a2.get(abs_idx) {
                                        this.toggle_pin(n.clone(), cx);
                                    }
                                }))
                                .on_inspect(cx.listener(move |this, _, _, cx| {
                                    if let Some(n) = a3.get(abs_idx) {
                                        this.open_inspector(n.clone(), cx);
                                    }
                                }))
                                .on_context_menu(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                                    if let Some(n) = a4.get(abs_idx) {
                                        this.open_context_menu(ev.position, n.clone(), cx);
                                    }
                                })),
                        )
                        .into_any_element(),
                );
            }
            VirtualRow::GridRow { .. } => {}
        }
    }
    if bottom_h > 0.0 {
        children.push(div().w_full().h(px(bottom_h)).into_any_element());
    }

    let active_fid = app.active_folder_id();
    let has_more = active_fid
        .as_ref()
        .map(|fid| app.folder_next_cursor.contains_key(fid))
        .unwrap_or(false);

    div()
        .flex()
        .flex_col()
        .w_full()
        .children(children)
        .when(has_more, |d| {
            let fid = active_fid.clone().unwrap_or_default();
            d.child(
                div().pt(px(10.)).flex().justify_center().child(
                    Button::new(
                        "list-load-more",
                        if app.folder_loading_more {
                            "Loading more..."
                        } else {
                            "Load more items"
                        },
                    )
                    .variant(ButtonVariant::Soft)
                    .size(ButtonSize::Md)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.load_more_folder(fid.clone(), cx);
                    })),
                ),
            )
        })
}

#[allow(clippy::too_many_arguments)]
fn render_grid(
    app: &mut PockApp,
    items_arc: &std::sync::Arc<Vec<DriveNode>>,
    metas: Option<&Vec<(DriveItemMeta, SharedString)>>,
    plan_opt: Option<&FolderDisplayPlan>,
    cols: usize,
    gap: f32,
    window: &mut Window,
    cx: &mut Context<PockApp>,
) -> Div {
    let items: &[DriveNode] = items_arc.as_slice();
    if items.is_empty() {
        return div().child(EmptyState::new(
            IconName::Folder,
            "This folder is empty",
            "Drop files above or create a subfolder to get started.",
        ));
    }

    let Some(plan) = plan_opt else {
        return div();
    };
    if plan.matched_count == 0 {
        return div().child(
            EmptyState::new(
                IconName::Search,
                "No matching items",
                "Try adjusting your search query or active filters.",
            )
            .action(
                Button::new("grid-clear-filters", "Clear filters")
                    .variant(ButtonVariant::Soft)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.clear_browser_filters(cx);
                    })),
            ),
        );
    }

    let theme = cx.theme().clone();
    let card_h = theme.config.card_size.card_height();
    const HEADER_OFFSET: f32 = 220.0;
    let overscan_px = card_h + gap;

    let scroll_y = (-f32::from(app.scroll.offset().y)).max(0.0);
    let vh = f32::from(window.viewport_size().height).max(400.0);
    let rel_top = (scroll_y - HEADER_OFFSET - overscan_px).max(0.0);
    let rel_bot = (scroll_y - HEADER_OFFSET + vh + overscan_px).max(vh + overscan_px);

    let total_vrows = plan.rows.len();
    let first_vrow = plan.rows.partition_point(|r| r.y() + r.h() < rel_top).min(total_vrows);
    let last_vrow = plan.rows.partition_point(|r| r.y() <= rel_bot).min(total_vrows);

    let is_scrolling = app.note_scroll_position(scroll_y, cx);
    let mut mounted_cards: u32 = 0;
    for r in &plan.rows[first_vrow..last_vrow] {
        if let VirtualRow::GridRow { items: row_ids, .. } = r {
            mounted_cards += row_ids.len() as u32;
        }
    }
    app.perf.view_kind = 1;
    app.perf.mounted = mounted_cards;
    app.perf.total = plan.matched_count as u32;
    app.perf.cols = cols as u32;
    app.perf.first_row = first_vrow as u32;
    app.perf.last_row = last_vrow as u32;
    app.perf.total_rows = total_vrows as u32;
    app.perf.scroll_y = scroll_y;
    app.perf.scrolling = is_scrolling;

    if !is_scrolling {
        let mut vis_nodes: Vec<DriveNode> = Vec::with_capacity(mounted_cards as usize);
        for r in &plan.rows[first_vrow..last_vrow] {
            if let VirtualRow::GridRow { items: row_ids, .. } = r {
                for &idx in row_ids {
                    if let Some(n) = items.get(idx) {
                        vis_nodes.push(n.clone());
                    }
                }
            }
        }
        app.ensure_visible_drive_thumbnails(&vis_nodes, cx);
    }

    let top_h = plan.rows.get(first_vrow).map(|r| r.y()).unwrap_or(0.0);
    let rendered_end_y = if last_vrow > 0 {
        plan.rows.get(last_vrow - 1).map(|r| r.y() + r.h()).unwrap_or(0.0)
    } else {
        0.0
    };
    let bottom_h = (plan.total_height - rendered_end_y).max(0.0);

    let mut rows: Vec<AnyElement> = Vec::with_capacity(last_vrow.saturating_sub(first_vrow) + 2);
    if top_h > 0.0 {
        rows.push(div().w_full().h(px(top_h)).into_any_element());
    }

    let mut prev_end_y = top_h;
    for (v_off, vrow) in plan.rows[first_vrow..last_vrow].iter().enumerate() {
        let gap_before = (vrow.y() - prev_end_y).max(0.0);
        if gap_before > 0.5 {
            rows.push(div().w_full().h(px(gap_before)).into_any_element());
        }
        prev_end_y = vrow.y() + vrow.h();

        match vrow {
            VirtualRow::Header {
                key,
                label,
                meta,
                collapsed,
                ..
            } => {
                rows.push(render_group_header(
                    first_vrow + v_off,
                    key.clone(),
                    label.clone(),
                    meta.clone(),
                    *collapsed,
                    cx,
                ));
            }
            VirtualRow::GridRow { items: row_ids, .. } => {
                let mut row = div().flex().w_full().h(px(card_h)).mb(px(gap)).gap(px(gap));
                for &abs_idx in row_ids {
                    let node = &items[abs_idx];
                    let is_sel = app.is_node_highlighted(&node.id);
                    let (meta, subtitle) = match metas.and_then(|m| m.get(abs_idx)) {
                        Some((m, sub)) => (m.clone(), Some(sub.clone())),
                        None => (node_to_meta(node), None),
                    };
                    let a1 = items_arc.clone();
                    let a2 = items_arc.clone();
                    let a3 = items_arc.clone();
                    let a4 = items_arc.clone();

                    let mut card = FileCard::new(meta)
                        .fluid(true)
                        .selected(is_sel)
                        .thumbnail(app.thumbnail_image(&node.id))
                        .on_select(cx.listener(move |this, ev: &ClickEvent, _, cx| {
                            if let Some(n) = a1.get(abs_idx).cloned() {
                                let pos = this
                                    .browser_plan
                                    .as_ref()
                                    .and_then(|p| p.match_targets.iter().position(|&(i, _)| i == abs_idx));
                                this.handle_item_click(n, pos, ev.modifiers(), cx);
                            }
                        }))
                        .on_star(cx.listener(move |this, _, _, cx| {
                            if let Some(n) = a2.get(abs_idx) {
                                this.toggle_pin(n.clone(), cx);
                            }
                        }))
                        .on_inspect(cx.listener(move |this, _, _, cx| {
                            if let Some(n) = a3.get(abs_idx) {
                                this.open_inspector(n.clone(), cx);
                            }
                        }))
                        .on_context_menu(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                            if let Some(n) = a4.get(abs_idx) {
                                this.open_context_menu(ev.position, n.clone(), cx);
                            }
                        }));
                    if theme.config.show_file_meta {
                        if let Some(sub) = subtitle {
                            card = card.subtitle(sub);
                        }
                    }
                    row = row.child(div().flex_1().min_w_0().child(card));
                }
                for _ in row_ids.len()..cols {
                    row = row.child(div().flex_1().min_w_0());
                }
                rows.push(row.into_any_element());
            }
            VirtualRow::ListRow { .. } => {}
        }
    }
    if bottom_h > 0.0 {
        rows.push(div().w_full().h(px(bottom_h)).into_any_element());
    }

    let active_fid = app.active_folder_id();
    let has_more = active_fid
        .as_ref()
        .map(|fid| app.folder_next_cursor.contains_key(fid))
        .unwrap_or(false);

    div()
        .flex()
        .flex_col()
        .w_full()
        .children(rows)
        .when(has_more, |d| {
            let fid = active_fid.clone().unwrap_or_default();
            d.child(
                div().pt(px(6.)).flex().justify_center().child(
                    Button::new(
                        "grid-load-more",
                        if app.folder_loading_more {
                            "Loading more..."
                        } else {
                            "Load more items"
                        },
                    )
                    .variant(ButtonVariant::Soft)
                    .size(ButtonSize::Md)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.load_more_folder(fid.clone(), cx);
                    })),
                ),
            )
        })
}

fn render_miller_columns(app: &mut PockApp, window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let Some(root_id) = app.root_id() else {
        return div();
    };

    let vh = f32::from(window.viewport_size().height).max(520.);
    let col_h = (vh - 210.).clamp(460., 840.);
    let list_h = (col_h - 36.).max(180.);
    let outer_r = theme.radii.lg;

    // Build column chain: [(folder_id, title), ...] starting at root_id
    let mut columns: Vec<(String, SharedString)> = vec![(root_id.clone(), "Drive".into())];
    for seg in &app.current_path {
        if seg.id != root_id && !seg.name.is_empty() {
            columns.push((seg.id.clone(), seg.name.clone().into()));
        }
    }
    if let Some(cur) = &app.current_folder_node {
        if cur.id != root_id && columns.last().map(|(id, _)| id) != Some(&cur.id) {
            columns.push((cur.id.clone(), cur.name.clone().into()));
        }
    }

    let col_count = columns.len();
    let depth = col_count.saturating_sub(1);

    // Resolve preview node (selected node if present, otherwise current folder)
    let preview_node: Option<DriveNode> = app
        .selected_node_id
        .as_ref()
        .and_then(|sid| {
            app.folder_cache
                .values()
                .flat_map(|v| v.iter())
                .find(|n| &n.id == sid)
                .cloned()
        })
        .or_else(|| app.current_folder_node.clone());

    // Proactively queue thumbnail for the selected preview node so the Inspector shows real media immediately!
    if let Some(ref pnode) = preview_node {
        if !pnode.is_folder() && app.thumbnail_image(&pnode.id).is_none() {
            app.queue_drive_thumbnails(std::slice::from_ref(pnode), false, cx);
        }
    }

    // Ensure every column has a persistent ScrollHandle for silky 120fps windowed virtualization
    let col_handles: Vec<ScrollHandle> = columns
        .iter()
        .map(|(fid, _)| {
            app.miller_col_scrolls
                .entry(fid.clone())
                .or_insert_with(ScrollHandle::new)
                .clone()
        })
        .collect();

    const ROW_H: f32 = 34.0;
    const ROW_GAP: f32 = 2.0;
    const STRIDE: f32 = ROW_H + ROW_GAP;
    const OVERSCAN: usize = 6;

    let col_elements: Vec<Div> = columns
        .iter()
        .enumerate()
        .map(|(col_idx, (fid, title))| {
            let items_arc = app
                .folder_cache
                .get(fid)
                .cloned()
                .unwrap_or_else(|| std::sync::Arc::new(Vec::new()));
            let items = items_arc.as_slice();
            let total = items.len();
            let next_open_id = columns.get(col_idx + 1).map(|(id, _)| id.clone());
            let fid_add = fid.clone();
            let col_scroll = col_handles[col_idx].clone();

            // Windowed virtualization: render ONLY the ~18-28 visible rows instead of 5,000+!
            let scroll_y = (-f32::from(col_scroll.offset().y)).max(0.0);
            let start_idx = ((scroll_y / STRIDE).floor() as usize)
                .saturating_sub(OVERSCAN)
                .min(total);
            let end_idx = (((scroll_y + list_h) / STRIDE).ceil() as usize + OVERSCAN).min(total);
            let top_spacer = start_idx as f32 * STRIDE;
            let bottom_spacer = (total.saturating_sub(end_idx)) as f32 * STRIDE;

            let col_live_runs: Vec<&pock_api::PluginRun> = app
                .active_plugin_runs
                .iter()
                .filter(|r| r.target_node_id == *fid)
                .collect();
            let mut visible_rows: Vec<AnyElement> =
                Vec::with_capacity(end_idx.saturating_sub(start_idx) + col_live_runs.len() + 2);
            for (lri, lrun) in col_live_runs.into_iter().enumerate() {
                let pct = (lrun.progress as f32).clamp(2.0, 99.0);
                let lname = if !lrun.display_name.is_empty() {
                    lrun.display_name.clone()
                } else {
                    "Downloading…".into()
                };
                visible_rows.push(
                    div()
                        .id(("mc-live", col_idx * 100 + lri))
                        .relative()
                        .flex_none()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(6.))
                        .h(px(ROW_H))
                        .mb(px(ROW_GAP))
                        .px(px(9.))
                        .rounded(theme.radii.sm)
                        .bg(theme.accent_surface)
                        .border_1()
                        .border_color(theme.accent_border)
                        .overflow_hidden()
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(7.))
                                .flex_1()
                                .min_w_0()
                                .child(icon(IconName::Download, 13.5, theme.accent))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .truncate()
                                        .child(lname),
                                ),
                        )
                        .child(
                            div()
                                .flex_none()
                                .font_family(theme.font_mono)
                                .text_size(px(10.5))
                                .font_weight(FontWeight::BOLD)
                                .text_color(theme.accent)
                                .child(format!("{}%", lrun.progress.min(99))),
                        )
                        .child(
                            div()
                                .absolute()
                                .left_0()
                                .right_0()
                                .bottom_0()
                                .h(px(2.5))
                                .bg(with_alpha(theme.text_primary, 0.08))
                                .child(div().h_full().w(relative(pct / 100.0)).bg(theme.accent)),
                        )
                        .into_any_element(),
                );
            }
            if top_spacer > 0.0 {
                visible_rows.push(div().w_full().h(px(top_spacer)).flex_none().into_any_element());
            }

            for node in &items[start_idx..end_idx] {
                let meta = node_to_meta(node);
                let tint = meta.kind.tint(&theme);
                let is_focused = app.is_node_highlighted(&node.id);
                let is_ancestor =
                    !is_focused && next_open_id.as_deref() == Some(node.id.as_str());
                let is_folder = node.is_folder();
                let n_click = node.clone();
                let n_ctx = node.clone();
                let parent_col_id = fid.clone();

                visible_rows.push(
                    div()
                        .id(SharedString::from(format!("mc-{col_idx}-{}", node.id)))
                        .relative()
                        .flex_none()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(7.))
                        .h(px(ROW_H))
                        .mb(px(ROW_GAP))
                        .px(px(9.))
                        .rounded(theme.radii.sm)
                        .cursor_pointer()
                        .bg(if is_focused {
                            theme.accent_surface
                        } else if is_ancestor {
                            theme.bg_surface_elevated
                        } else {
                            transparent()
                        })
                        .hover(|st| {
                            st.bg(if is_focused {
                                theme.accent_surface
                            } else {
                                theme.bg_surface_hover
                            })
                        })
                        .when(is_focused, |d| {
                            d.child(
                                div()
                                    .absolute()
                                    .top(px(5.))
                                    .bottom(px(5.))
                                    .left(px(0.))
                                    .w(px(2.5))
                                    .rounded_full()
                                    .bg(theme.accent),
                            )
                        })
                        .on_click(cx.listener(move |this, ev: &ClickEvent, _, cx| {
                            let was_selected = this.selected_node_id.as_deref() == Some(n_click.id.as_str());
                            this.selected_node_id = Some(n_click.id.clone());
                            if is_folder {
                                this.open_folder(
                                    n_click.id.clone(),
                                    TransitionKind::Forward,
                                    cx,
                                );
                                this.miller_scroll.set_offset(point(px(-2000.), px(0.)));
                            } else if ev.click_count() >= 2 && was_selected {
                                this.open_file_default(n_click.clone(), cx);
                            } else {
                                if this.active_folder_id().as_deref() != Some(parent_col_id.as_str()) {
                                    this.open_folder(parent_col_id.clone(), TransitionKind::Back, cx);
                                }
                                this.queue_drive_thumbnails(std::slice::from_ref(&n_click), false, cx);
                                cx.notify();
                            }
                        }))
                        .on_mouse_down(
                            MouseButton::Right,
                            cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                                cx.stop_propagation();
                                this.open_context_menu(ev.position, n_ctx.clone(), cx);
                            }),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .flex_1()
                                .min_w_0()
                                .child(icon(
                                    meta.kind.icon(),
                                    14.5,
                                    if is_focused { theme.accent } else { tint },
                                ))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(if is_focused || is_ancestor {
                                            FontWeight::SEMIBOLD
                                        } else {
                                            FontWeight::MEDIUM
                                        })
                                        .text_color(if is_focused || is_ancestor {
                                            theme.text_primary
                                        } else {
                                            theme.text_secondary
                                        })
                                        .truncate()
                                        .child(node.name.clone()),
                                ),
                        )
                        .when(is_folder, |d| {
                            d.child(icon(
                                IconName::ChevronRight,
                                12.,
                                if is_focused {
                                    theme.accent
                                } else {
                                    theme.text_muted
                                },
                            ))
                        })
                        .into_any_element(),
                );
            }

            if bottom_spacer > 0.0 {
                visible_rows.push(div().w_full().h(px(bottom_spacer)).flex_none().into_any_element());
            }

            div()
                .flex_none()
                .w(px(236.))
                .h(px(col_h))
                .flex()
                .flex_col()
                .border_r_1()
                .border_color(theme.border_subtle)
                .when(col_idx == 0, |d| d.rounded_tl(outer_r))
                .bg(if col_idx % 2 == 1 {
                    with_alpha(theme.bg_canvas, 0.28)
                } else {
                    transparent()
                })
                .child(
                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(6.))
                        .h(px(36.))
                        .px(px(11.))
                        .border_b_1()
                        .border_color(theme.border_subtle)
                        .bg(theme.bg_inset)
                        .when(col_idx == 0, |d| d.rounded_tl(outer_r))
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(6.))
                                .min_w_0()
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(theme.accent)
                                        .child(format!("L{col_idx}")),
                                )
                                .child(
                                    div()
                                        .text_size(px(12.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .truncate()
                                        .child(title.clone()),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(4.))
                                .flex_none()
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(theme.text_muted)
                                        .child(format!("{total}")),
                                )
                                .child(
                                    div()
                                        .id(("mcol-add", col_idx))
                                        .tooltip_show_delay(PROLONGED_HOVER_DELAY)
                                        .tooltip(Tooltip::text(format!("New subfolder in {}", title)))
                                        .flex()
                                        .items_center()
                                        .justify_center()
                                        .size(px(20.))
                                        .rounded(px(4.))
                                        .cursor_pointer()
                                        .hover(|st| st.bg(theme.bg_surface_hover))
                                        .on_click(cx.listener(move |this, _, w, cx| {
                                            this.open_new_folder_modal(fid_add.clone(), w, cx);
                                        }))
                                        .child(icon(IconName::Plus, 12., theme.text_muted)),
                                ),
                        ),
                )
                .child(
                    div()
                        .id(("mcol-scroll", col_idx))
                        .flex_1()
                        .overflow_y_scroll()
                        .track_scroll(&col_scroll)
                        .p(px(6.))
                        .flex()
                        .flex_col()
                        .when(total == 0, |d| {
                            d.items_center().justify_center().child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.5))
                                    .text_color(theme.text_muted)
                                    .child("Empty folder"),
                            )
                        })
                        .children(visible_rows),
                )
        })
        .collect();

    // ── Redesigned Rich QuickLook-Style Inspector Pane ──
    let preview_pane = div()
        .flex_1()
        .min_w(px(310.))
        .h(px(col_h))
        .flex()
        .flex_col()
        .rounded_tr(outer_r)
        .bg(transparent())
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .h(px(36.))
                .px(px(14.))
                .border_b_1()
                .border_color(theme.border_subtle)
                .bg(theme.bg_inset)
                .rounded_tr(outer_r)
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child("QuickLook Inspector"),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(10.5))
                        .text_color(theme.accent)
                        .child(format!("depth {depth}")),
                ),
        )
        .child(
            div()
                .id("mc-inspector-scroll")
                .flex_1()
                .overflow_y_scroll()
                .p(px(16.))
                .flex()
                .flex_col()
                .gap(px(14.))
                .when_some(preview_node, |d, node| {
                    let meta = node_to_meta(&node);
                    let tint = meta.kind.tint(&theme);
                    let thumb_img = app.thumbnail_image(&node.id);
                    let is_folder = node.is_folder();
                    let is_video = node.mime.starts_with("video/")
                        || matches!(
                            node.name.rsplit('.').next().map(|s| s.to_lowercase()).as_deref(),
                            Some("mp4" | "mov" | "mkv" | "webm" | "m4v")
                        );
                    let is_audio = node.mime.starts_with("audio/");
                    let ext_label = if is_folder {
                        "FOLDER".to_string()
                    } else {
                        node.name
                            .rsplit_once('.')
                            .map(|(_, e)| e.to_uppercase())
                            .unwrap_or_else(|| "FILE".into())
                    };
                    let folder_child_count = if is_folder {
                        app.folder_cache.get(&node.id).map(|v| v.len())
                    } else {
                        None
                    };
                    let path_str = {
                        let mut parts: Vec<String> = columns.iter().map(|(_, t)| t.to_string()).collect();
                        if !is_folder {
                            parts.push(node.name.clone());
                        }
                        parts.join(" / ")
                    };

                    let n_open = node.clone();
                    let n_open_btn = node.clone();
                    let n_dl = node.clone();
                    let n_insp = node.clone();
                    let n_share = node.clone();
                    let n_ren = node.clone();
                    let n_del = node.clone();

                    let hero_bg: Background = if node.sealed {
                        pattern_slash(
                            with_alpha(tint, if theme.is_dark { 0.14 } else { 0.10 }),
                            2.0,
                            10.0,
                        )
                    } else {
                        linear_gradient(
                            140.,
                            linear_color_stop(
                                with_alpha(tint, if theme.is_dark { 0.22 } else { 0.14 }),
                                0.0,
                            ),
                            linear_color_stop(with_alpha(tint, 0.04), 1.0),
                        )
                        .color_space(ColorSpace::Oklab)
                    };

                    let open_cta = if is_video || is_audio {
                        "Play"
                    } else if is_folder {
                        "Open Folder"
                    } else {
                        "Preview"
                    };

                    let hero_h = (col_h * 0.44).clamp(210., 330.);
                    d.child(
                        // Clickable Media QuickLook Stage (uncropped ObjectFit::Contain for portrait, square & widescreen!)
                        div()
                            .id("mc-hero-preview")
                            .relative()
                            .h(px(hero_h))
                            .w_full()
                            .p(px(if thumb_img.is_some() { 6. } else { 0. }))
                            .flex()
                            .items_center()
                            .justify_center()
                            .rounded(theme.radii.md)
                            .rounded_smoothing_ios()
                            .bg(if thumb_img.is_some() { hex(0x09090B).into() } else { hero_bg })
                            .border_1()
                            .border_color(if thumb_img.is_some() {
                                theme.border_subtle
                            } else {
                                with_alpha(tint, 0.30)
                            })
                            .overflow_hidden()
                            .cursor_pointer()
                            .hover(|st| st.border_color(theme.accent))
                            .on_click(cx.listener(move |this, _, _, cx| {
                                if is_folder {
                                    this.open_folder(n_open.id.clone(), TransitionKind::Forward, cx);
                                } else {
                                    this.open_file_default(n_open.clone(), cx);
                                }
                            }))
                            .when_some(thumb_img, |box_d, img_arc| {
                                box_d.child(
                                    img(img_arc)
                                        .w_full()
                                        .h_full()
                                        .rounded(theme.radii.sm)
                                        .object_fit(ObjectFit::Contain),
                                )
                            })
                            .when(app.thumbnail_image(&node.id).is_none(), |box_d| {
                                box_d.child(icon(meta.kind.icon(), 36., tint))
                            })
                            // Subtle Play / Open pill overlay on video/media hero
                            .when(is_video || is_audio, |box_d| {
                                box_d.child(
                                    div()
                                        .absolute()
                                        .bottom(px(10.))
                                        .right(px(10.))
                                        .px(px(10.))
                                        .py(px(5.))
                                        .rounded(theme.radii.pill)
                                        .bg(with_alpha(hex(0x09090B), 0.78))
                                        .border_1()
                                        .border_color(with_alpha(hex(0xFFFFFF), 0.16))
                                        .flex()
                                        .items_center()
                                        .gap(px(5.))
                                        .text_size(px(11.5))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(hex(0xFFFFFF))
                                        .child("▶ Play"),
                                )
                            }),
                    )
                    // Title + Type badge + Tags
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(6.))
                            .child(
                                div()
                                    .text_size(px(15.5))
                                    .font_weight(FontWeight::BOLD)
                                    .text_color(theme.text_primary)
                                    .child(node.name.clone()),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_wrap()
                                    .items_center()
                                    .gap(px(6.))
                                    .child(Badge::new(ext_label).tone(Tone::Accent))
                                    .when(!node.mime.is_empty(), |row| {
                                        row.child(
                                            div()
                                                .font_family(theme.font_mono)
                                                .text_size(px(11.))
                                                .text_color(theme.text_muted)
                                                .child(node.mime.clone()),
                                        )
                                    })
                                    .when(node.sealed, |row| {
                                        row.child(Badge::new("Sealed").tone(Tone::Warning).dot(true))
                                    }),
                            )
                            .when(!node.tags.is_empty(), |col| {
                                col.child(
                                    div()
                                        .flex()
                                        .flex_wrap()
                                        .gap(px(5.))
                                        .pt(px(2.))
                                        .children(node.tags.iter().enumerate().map(|(ti, t)| {
                                            TagChip::parse(("mc-tag", ti), t).tone(Tone::Neutral)
                                        })),
                                )
                            }),
                    )
                    // Primary Action Bar
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .gap(px(7.))
                            .child(
                                Button::new("mc-open-primary", open_cta)
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(if is_video || is_audio { IconName::Play } else { IconName::Eye })
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        if is_folder {
                                            this.open_folder(n_open_btn.id.clone(), TransitionKind::Forward, cx);
                                        } else {
                                            this.open_file_default(n_open_btn.clone(), cx);
                                        }
                                    })),
                            )
                            .when(!is_folder, |d| {
                                d.child(
                                    Button::new("mc-dl", "Download")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Sm)
                                        .leading_icon(IconName::Download)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.start_real_download(n_dl.clone(), cx);
                                        })),
                                )
                            })
                            .child(
                                Button::new("mc-share", "Share")
                                    .variant(ButtonVariant::Secondary)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(IconName::Share)
                                    .on_click(cx.listener(move |this, _, w, cx| {
                                        this.open_share_modal(n_share.clone(), w, cx);
                                    })),
                            )
                            .child(
                                Button::icon_only("mc-inspect", IconName::Info)
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Sm)
                                    .tooltip("Full details & versions")
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.open_inspector(n_insp.clone(), cx);
                                    })),
                            )
                            .child(
                                Button::icon_only("mc-rename", IconName::Tag)
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Sm)
                                    .tooltip("Rename")
                                    .on_click(cx.listener(move |this, _, w, cx| {
                                        this.open_rename_modal(n_ren.clone(), w, cx);
                                    })),
                            )
                            .child(
                                Button::icon_only("mc-trash", IconName::Trash)
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Sm)
                                    .tooltip("Move to trash")
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.trash_node(n_del.clone(), cx);
                                    })),
                            ),
                    )
                    // Clean Structured Metadata Card
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(7.))
                            .p(px(12.))
                            .rounded(theme.radii.md)
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .child(kv(
                                "Size",
                                if let Some(cnt) = folder_child_count {
                                    format!("{cnt} items")
                                } else if is_folder {
                                    "Folder".into()
                                } else {
                                    format_bytes(node.size)
                                },
                                &theme,
                            ))
                            .child(kv("Updated", short_time(&node.updated_at), &theme))
                            .child(kv("Location", path_str, &theme)),
                    )
                }),
        );

    div()
        .flex()
        .flex_col()
        .w_full()
        .rounded(outer_r)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .overflow_hidden()
        .on_mouse_down(MouseButton::Left, |_, _, cx| cx.stop_propagation())
        .child(
            div()
                .id("app-miller-hscroll")
                .w_full()
                .rounded_t(outer_r)
                .overflow_x_scroll()
                .track_scroll(&app.miller_scroll)
                .child(
                    div()
                        .flex()
                        .flex_row()
                        .min_w_full()
                        .w(px((col_count as f32) * 236. + 310.))
                        .children(col_elements)
                        .child(preview_pane),
                ),
        )
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .px(px(14.))
                .py(px(8.))
                .border_t_1()
                .border_color(theme.border_subtle)
                .bg(theme.bg_inset)
                .rounded_b(outer_r)
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.5))
                        .text_color(theme.text_muted)
                        .child(format!(
                            "{col_count} nested columns · depth {depth} · virtualized"
                        )),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child("Double-click file or preview to open"),
                ),
        )
}

fn kv(k: &'static str, v: String, theme: &Theme) -> Div {
    div()
        .flex()
        .items_center()
        .justify_between()
        .gap(px(10.))
        .font_family(theme.font_mono)
        .text_size(px(11.5))
        .child(div().flex_none().text_color(theme.text_muted).child(k))
        .child(div().min_w_0().truncate().text_color(theme.text_primary).child(v))
}
