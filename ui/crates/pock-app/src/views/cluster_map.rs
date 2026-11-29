use gpui::{prelude::*, *};
use pock_api::{ClusterPoint, DriveNode};
use pock_ui::*;

use crate::PockApp;

const CLUSTER_PALETTE: [u32; 10] = [
    0x10B981, // Emerald
    0x38BDF8, // Cyan
    0xA855F7, // Violet
    0xF59E0B, // Amber
    0xF43F5E, // Rose
    0x84CC16, // Lime
    0x3B82F6, // Marine
    0xFB923C, // Coral
    0x14B8A6, // Teal
    0xE879F9, // Fuchsia
];

fn cluster_color(id: i32) -> Hsla {
    let idx = (id.max(0) as usize) % CLUSTER_PALETTE.len();
    hex(CLUSTER_PALETTE[idx])
}

fn point_to_drive_node(pt: &ClusterPoint) -> DriveNode {
    DriveNode {
        id: pt.id.clone(),
        parent_id: if pt.parent_id.is_empty() { None } else { Some(pt.parent_id.clone()) },
        kind: "file".into(),
        name: pt.name.clone(),
        size: pt.size,
        mime: pt.mime.clone(),
        tags: pt.tags.clone(),
        ..Default::default()
    }
}

pub fn render(
    app: &mut PockApp,
    current_folder_id: &str,
    root_id: &str,
    window: &mut Window,
    cx: &mut Context<PockApp>,
) -> Div {
    let theme = cx.theme().clone();
    // Scope automatically: Root folder -> entire drive (folder_id = None), subfolder -> folder_id, plus active #tag filter!
    let folder_scope = if current_folder_id.is_empty() || current_folder_id == root_id {
        None
    } else {
        Some(current_folder_id.to_string())
    };
    let tag_scope = app.browser_filter_tag.clone();

    app.ensure_cluster_map_loaded(folder_scope.clone(), tag_scope.clone(), cx);

    let vw = f32::from(window.viewport_size().width);
    let sidebar_w = if vw < 860. {
        0.
    } else {
        match theme.config.shell_layout {
            ShellLayout::TopDock | ShellLayout::FloatingDock => 0.,
            ShellLayout::MinimalRail => 64.,
            ShellLayout::ArcFrame => theme.config.sidebar_style.width_px() + 28.,
            ShellLayout::Classic | ShellLayout::RightSidebar => theme.config.sidebar_style.width_px() + 20.,
        }
    };
    let map_w = (vw - sidebar_w - 72.).clamp(320., 1160.);
    let map_h = 468.0_f32;

    // Header bar: algorithm badge, scope, k selector, refresh
    let k_opts: [(Option<usize>, &str); 5] = [
        (None, "Auto"),
        (Some(4), "4"),
        (Some(6), "6"),
        (Some(8), "8"),
        (Some(10), "10"),
    ];

    let fs_refresh = folder_scope.clone();
    let ts_refresh = tag_scope.clone();
    let mut top_bar = div()
        .flex()
        .items_center()
        .justify_between()
        .flex_wrap()
        .gap(px(10.))
        .p(px(14.))
        .rounded(theme.radii.lg)
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_subtle);

    let scope_text = app
        .cluster_map_data
        .as_ref()
        .map(|d| format!("{} · {} docs", d.scope_label, d.total_docs))
        .unwrap_or_else(|| "Computing semantic map...".into());

    let perf_text = app
        .cluster_map_data
        .as_ref()
        .map(|d| format!("{} · {} · {:.0} epochs · {} ms", d.algorithm, d.projection, d.epochs, d.elapsed_ms))
        .unwrap_or_else(|| "e-means · UMAP-2D · EmbeddingGemma 2".into());

    let avail_spaces: Vec<String> = app
        .cluster_map_data
        .as_ref()
        .map(|d| d.available_spaces.clone())
        .unwrap_or_default();
    let cur_space = app
        .cluster_map_space
        .clone()
        .or_else(|| app.cluster_map_data.as_ref().map(|d| d.space.clone()))
        .unwrap_or_else(|| "text_semantic".to_string());
    let fs_sp = folder_scope.clone();
    let ts_sp = tag_scope.clone();
    let space_switcher = if avail_spaces.len() > 1 {
        let opts = [
            ("text_semantic", "Semantic · Gemma 2"),
            ("visual_clip", "Visual · SigLIP2"),
        ];
        Some(
            div()
                .flex()
                .items_center()
                .gap(px(5.))
                .child(
                    div()
                        .text_size(px(11.5))
                        .text_color(theme.text_muted)
                        .child("Space:"),
                )
                .children(opts.into_iter().enumerate().map(|(si, (sp_id, sp_lbl))| {
                    let active = cur_space == sp_id;
                    let fs_c = fs_sp.clone();
                    let ts_c = ts_sp.clone();
                    div()
                        .id(("cm-space-", si))
                        .px(px(9.))
                        .py(px(3.5))
                        .rounded(theme.radii.pill)
                        .cursor_pointer()
                        .bg(if active { theme.accent_soft } else { theme.bg_inset })
                        .border_1()
                        .border_color(if active { theme.accent_border } else { theme.border_subtle })
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(if active { theme.accent } else { theme.text_secondary })
                        .hover(|st| st.text_color(theme.text_primary))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.cluster_map_space = Some(sp_id.to_string());
                            this.cluster_map_key.clear();
                            this.cluster_map_selected_cluster = None;
                            this.ensure_cluster_map_loaded(fs_c.clone(), ts_c.clone(), cx);
                        }))
                        .child(sp_lbl)
                })),
        )
    } else {
        None
    };

    top_bar = top_bar
        .child(
            div()
                .flex()
                .items_center()
                .flex_wrap()
                .gap(px(8.))
                .child(Badge::new("e-means + UMAP 2D").tone(Tone::Accent))
                .child(
                    div()
                        .font_family(theme.font_display)
                        .text_size(px(14.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child(scope_text),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child(perf_text),
                ),
        )
        .child(
            div()
                .flex()
                .items_center()
                .flex_wrap()
                .gap(px(8.))
                .when_some(space_switcher, |d, sw| d.child(sw))
                .child(
                    div()
                        .text_size(px(11.5))
                        .text_color(theme.text_muted)
                        .child("Clusters:"),
                )
                .children(k_opts.into_iter().enumerate().map(|(ki, (kval, lbl))| {
                    let active = app.cluster_map_k == kval;
                    let fs_c = folder_scope.clone();
                    let ts_c = tag_scope.clone();
                    div()
                        .id(("cm-k", ki))
                        .px(px(9.))
                        .py(px(3.5))
                        .rounded(theme.radii.pill)
                        .cursor_pointer()
                        .bg(if active { theme.accent_soft } else { theme.bg_inset })
                        .border_1()
                        .border_color(if active { theme.accent_border } else { theme.border_subtle })
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(if active { theme.accent } else { theme.text_secondary })
                        .hover(|st| st.text_color(theme.text_primary))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.cluster_map_k = kval;
                            this.cluster_map_key.clear();
                            this.cluster_map_selected_cluster = None;
                            this.ensure_cluster_map_loaded(fs_c.clone(), ts_c.clone(), cx);
                        }))
                        .child(lbl)
                }))
                .child(
                    Button::icon_only("cm-refresh", IconName::RefreshCw)
                        .variant(ButtonVariant::Ghost)
                        .size(ButtonSize::Xs)
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.cluster_map_key.clear();
                            this.cluster_map_data = None;
                            this.ensure_cluster_map_loaded(fs_refresh.clone(), ts_refresh.clone(), cx);
                        })),
                ),
        );

    let tag_labels: Vec<(String, i64)> = app
        .tag_facets
        .as_ref()
        .map(|f| {
            f.labels
                .iter()
                .filter(|t| t.count > 0)
                .take(10)
                .map(|t| (t.name.clone(), t.count))
                .collect()
        })
        .unwrap_or_default();

    let scope_tags_bar = if !tag_labels.is_empty() {
        let cur_tag = app.browser_filter_tag.clone();
        let fs_all = folder_scope.clone();
        Some(
            div()
                .flex()
                .items_center()
                .flex_wrap()
                .gap(px(6.))
                .child(
                    div()
                        .text_size(px(11.5))
                        .text_color(theme.text_muted)
                        .child("Tag scope:"),
                )
                .child(
                    div()
                        .id("cm-tag-all")
                        .px(px(9.))
                        .py(px(3.))
                        .rounded(theme.radii.pill)
                        .cursor_pointer()
                        .bg(if cur_tag.is_none() { theme.accent_soft } else { theme.bg_inset })
                        .border_1()
                        .border_color(if cur_tag.is_none() { theme.accent_border } else { theme.border_subtle })
                        .text_size(px(11.5))
                        .font_weight(if cur_tag.is_none() { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                        .text_color(if cur_tag.is_none() { theme.accent } else { theme.text_secondary })
                        .on_click(cx.listener(move |this, _, _, cx| {
                            if this.browser_filter_tag.is_some() {
                                this.browser_filter_tag = None;
                                this.cluster_map_selected_cluster = None;
                                this.ensure_cluster_map_loaded(fs_all.clone(), None, cx);
                                cx.notify();
                            }
                        }))
                        .child(if folder_scope.is_some() { "All in folder" } else { "Entire drive" }),
                )
                .children(tag_labels.into_iter().enumerate().map(|(ti, (tname, _cnt))| {
                    let is_act = cur_tag
                        .as_deref()
                        .map(|c| c.eq_ignore_ascii_case(&tname))
                        .unwrap_or(false);
                    let fs_t = folder_scope.clone();
                    let t_click = tname.clone();
                    div()
                        .id(("cm-tag", ti))
                        .px(px(9.))
                        .py(px(3.))
                        .rounded(theme.radii.pill)
                        .cursor_pointer()
                        .bg(if is_act { theme.accent_soft } else { theme.bg_inset })
                        .border_1()
                        .border_color(if is_act { theme.accent_border } else { theme.border_subtle })
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(if is_act { theme.accent } else { theme.text_secondary })
                        .hover(|st| st.text_color(theme.text_primary))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            let next = if this
                                .browser_filter_tag
                                .as_deref()
                                .map(|c| c.eq_ignore_ascii_case(&t_click))
                                .unwrap_or(false)
                            {
                                None
                            } else {
                                Some(t_click.clone())
                            };
                            this.browser_filter_tag = next.clone();
                            this.cluster_map_selected_cluster = None;
                            this.ensure_cluster_map_loaded(fs_t.clone(), next, cx);
                            cx.notify();
                        }))
                        .child(format!("#{tname}"))
                })),
        )
    } else {
        None
    };

    if app.cluster_map_loading && app.cluster_map_data.is_none() {
        return div()
            .flex()
            .flex_col()
            .gap(px(12.))
            .child(top_bar)
            .child(Skeleton::new(relative(1.0), px(map_h), 0.45));
    }

    let Some(data) = app.cluster_map_data.clone() else {
        return div()
            .flex()
            .flex_col()
            .gap(px(12.))
            .child(top_bar)
            .child(EmptyState::new(
                IconName::Sparkles,
                "No embedded documents in this scope",
                "Navigate to a folder with indexed Markdown/text documents (like shanties) or root Drive to view the semantic cluster map.",
            ));
    };

    if data.points.is_empty() {
        return div()
            .flex()
            .flex_col()
            .gap(px(12.))
            .child(top_bar)
            .when_some(scope_tags_bar, |d, b| d.child(b))
            .child(EmptyState::new(
                IconName::Sparkles,
                "No embedded documents in this scope",
                "This folder/tag filter has no EmbeddingGemma 2 vectors yet. Try opening shanties or clearing the filter to map the entire Drive.",
            ));
    }

    let active_cluster = app.cluster_map_selected_cluster;

    // Cluster topic pills strip
    let cluster_strip = div()
        .flex()
        .flex_wrap()
        .items_center()
        .gap(px(6.))
        .child(
            div()
                .id("cm-cl-all")
                .flex()
                .items_center()
                .gap(px(6.))
                .px(px(10.))
                .py(px(4.))
                .rounded(theme.radii.pill)
                .cursor_pointer()
                .bg(if active_cluster.is_none() { theme.accent_soft } else { theme.bg_surface })
                .border_1()
                .border_color(if active_cluster.is_none() { theme.accent_border } else { theme.border_subtle })
                .text_size(px(12.))
                .font_weight(if active_cluster.is_none() { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                .text_color(if active_cluster.is_none() { theme.accent } else { theme.text_secondary })
                .on_click(cx.listener(|this, _, _, cx| {
                    this.cluster_map_selected_cluster = None;
                    cx.notify();
                }))
                .child(format!("All clusters ({})", data.total_docs)),
        )
        .children(data.clusters.iter().map(|cl| {
            let cid = cl.id;
            let col = cluster_color(cid);
            let is_act = active_cluster == Some(cid);
            div()
                .id(("cm-cl-pill", cid as usize))
                .flex()
                .items_center()
                .gap(px(6.))
                .px(px(10.))
                .py(px(4.))
                .rounded(theme.radii.pill)
                .cursor_pointer()
                .bg(if is_act { with_alpha(col, 0.20) } else { theme.bg_surface })
                .border_1()
                .border_color(if is_act { col } else { theme.border_subtle })
                .text_size(px(12.))
                .font_weight(if is_act { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                .text_color(if is_act { theme.text_primary } else { theme.text_secondary })
                .hover(|st| st.border_color(col).text_color(theme.text_primary))
                .on_click(cx.listener(move |this, _, _, cx| {
                    if this.cluster_map_selected_cluster == Some(cid) {
                        this.cluster_map_selected_cluster = None;
                    } else {
                        this.cluster_map_selected_cluster = Some(cid);
                    }
                    cx.notify();
                }))
                .child(div().size(px(8.)).rounded_full().bg(col))
                .child(cl.label.clone())
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(10.5))
                        .text_color(theme.text_muted)
                        .child(format!("{}", cl.count)),
                )
        }));

    // Subtle 2D coordinate grid + e-means centroid halos + interactive UMAP dots + floating cluster labels
    let grid_line_col = with_alpha(theme.text_primary, if theme.is_dark { 0.04 } else { 0.05 });
    let mut canvas_box = div()
        .id("cm-scatter-canvas")
        .relative()
        .w(px(map_w))
        .h(px(map_h))
        .rounded(theme.radii.xl)
        .bg(if theme.is_dark { with_alpha(theme.bg_inset, 0.92) } else { theme.bg_surface })
        .border_1()
        .border_color(theme.border_subtle)
        .overflow_hidden();

    // Subtle quadrant grid lines
    for gi in 1..4 {
        let frac = gi as f32 * 0.25;
        canvas_box = canvas_box
            .child(
                div()
                    .absolute()
                    .left(px(map_w * frac))
                    .top_0()
                    .bottom_0()
                    .w(px(1.))
                    .bg(grid_line_col),
            )
            .child(
                div()
                    .absolute()
                    .top(px(map_h * frac))
                    .left_0()
                    .right_0()
                    .h(px(1.))
                    .bg(grid_line_col),
            );
    }

    // Soft glowing e-means centroid halos
    for cl in &data.clusters {
        let col = cluster_color(cl.id);
        let dimmed = active_cluster.is_some() && active_cluster != Some(cl.id);
        let r = (56.0 + (cl.count as f32).sqrt() * 14.0).clamp(64.0, 145.0);
        let cx_px = (cl.cx as f32) * map_w - r;
        let cy_px = (cl.cy as f32) * map_h - r;
        canvas_box = canvas_box.child(
            div()
                .absolute()
                .left(px(cx_px))
                .top(px(cy_px))
                .size(px(r * 2.0))
                .rounded_full()
                .bg(with_alpha(col, if dimmed { 0.025 } else { 0.11 }))
                .border_1()
                .border_color(with_alpha(col, if dimmed { 0.05 } else { 0.22 })),
        );
    }

    // Interactive UMAP scatter points
    let hovered_idx = app.cluster_map_hovered_idx;
    for (pi, pt) in data.points.iter().enumerate() {
        let col = cluster_color(pt.cluster);
        let dimmed = active_cluster.is_some() && active_cluster != Some(pt.cluster);
        let is_hov = hovered_idx == Some(pi);
        let dot_sz = if is_hov { 14.0 } else if dimmed { 6.5 } else { 9.5 };
        let px_x = (pt.x as f32) * map_w - dot_sz * 0.5;
        let px_y = (pt.y as f32) * map_h - dot_sz * 0.5;
        let pt_click = pt.clone();

        canvas_box = canvas_box.child(
            div()
                .id(("cm-pt", pi))
                .absolute()
                .left(px(px_x))
                .top(px(px_y))
                .size(px(dot_sz))
                .rounded_full()
                .cursor_pointer()
                .bg(if dimmed { with_alpha(col, 0.25) } else { col })
                .when(is_hov, |d| {
                    d.border_2()
                        .border_color(theme.text_primary)
                        .shadow(theme.shadow_md())
                })
                .on_hover(cx.listener(move |this, hovered: &bool, _, cx| {
                    if *hovered {
                        if this.cluster_map_hovered_idx != Some(pi) {
                            this.cluster_map_hovered_idx = Some(pi);
                            cx.notify();
                        }
                    }
                }))
                .on_click(cx.listener(move |this, _, _, cx| {
                    let node = point_to_drive_node(&pt_click);
                    this.open_file_default(node, cx);
                })),
        );
    }

    // Floating cluster topic labels at centroids
    for cl in &data.clusters {
        let col = cluster_color(cl.id);
        let dimmed = active_cluster.is_some() && active_cluster != Some(cl.id);
        let lx = ((cl.cx as f32) * map_w - 58.0).clamp(10.0, (map_w - 150.0).max(10.0));
        let ly = ((cl.cy as f32) * map_h - 14.0).clamp(10.0, (map_h - 32.0).max(10.0));
        let cid = cl.id;
        canvas_box = canvas_box.child(
            div()
                .id(("cm-cl-lbl", cid as usize))
                .absolute()
                .left(px(lx))
                .top(px(ly))
                .px(px(8.))
                .py(px(3.))
                .rounded(theme.radii.pill)
                .cursor_pointer()
                .bg(with_alpha(theme.bg_surface, if dimmed { 0.45 } else { 0.88 }))
                .border_1()
                .border_color(with_alpha(col, if dimmed { 0.25 } else { 0.72 }))
                .text_size(px(11.))
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(if dimmed { theme.text_muted } else { theme.text_primary })
                .on_click(cx.listener(move |this, _, _, cx| {
                    if this.cluster_map_selected_cluster == Some(cid) {
                        this.cluster_map_selected_cluster = None;
                    } else {
                        this.cluster_map_selected_cluster = Some(cid);
                    }
                    cx.notify();
                }))
                .child(format!("{} ({})", cl.label, cl.count)),
        );
    }

    // Hovered / Inspector preview card right below the scatter canvas
    let active_pt = hovered_idx
        .and_then(|i| data.points.get(i))
        .or_else(|| {
            active_cluster.and_then(|cid| data.points.iter().find(|p| p.cluster == cid))
        })
        .or_else(|| data.points.first());

    let inspector_bar = if let Some(pt) = active_pt {
        let col = cluster_color(pt.cluster);
        let cl_label = data
            .clusters
            .iter()
            .find(|c| c.id == pt.cluster)
            .map(|c| c.label.clone())
            .unwrap_or_else(|| format!("Cluster {}", pt.cluster + 1));
        let pt_open = pt.clone();
        let pid_open = pt.parent_id.clone();

        div()
            .w_full()
            .p(px(14.))
            .rounded(theme.radii.lg)
            .bg(theme.bg_surface)
            .border_1()
            .border_color(theme.border_subtle)
            .flex()
            .items_start()
            .justify_between()
            .gap(px(14.))
            .child(
                div()
                    .flex_1()
                    .min_w_0()
                    .flex()
                    .flex_col()
                    .gap(px(5.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .flex_wrap()
                            .gap(px(8.))
                            .child(div().size(px(10.)).rounded_full().bg(col))
                            .child(
                                div()
                                    .font_family(theme.font_display)
                                    .text_size(px(15.5))
                                    .font_weight(FontWeight::BOLD)
                                    .text_color(theme.text_primary)
                                    .child(pt.display_title.clone()),
                            )
                            .child(
                                div()
                                    .px(px(6.))
                                    .py(px(1.5))
                                    .rounded(px(4.))
                                    .bg(theme.bg_inset)
                                    .border_1()
                                    .border_color(theme.border_subtle)
                                    .font_family(theme.font_mono)
                                    .text_size(px(10.5))
                                    .text_color(theme.text_secondary)
                                    .child(pt.name.clone()),
                            )
                            .child(
                                div()
                                    .px(px(8.))
                                    .py(px(2.))
                                    .rounded(theme.radii.pill)
                                    .bg(with_alpha(col, 0.16))
                                    .border_1()
                                    .border_color(with_alpha(col, 0.5))
                                    .text_size(px(11.))
                                    .font_weight(FontWeight::MEDIUM)
                                    .text_color(theme.text_primary)
                                    .child(cl_label),
                            )
                            .child(
                                div()
                                    .text_size(px(11.5))
                                    .text_color(theme.text_muted)
                                    .child(pt.location.replace('/', " / ")),
                            ),
                    )
                    .when(!pt.snippet.is_empty(), |d| {
                        d.child(
                            div()
                                .text_size(px(12.5))
                                .line_height(px(18.5))
                                .text_color(theme.text_secondary)
                                .child(pt.snippet.clone()),
                        )
                    }),
            )
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(6.))
                    .flex_none()
                    .child(
                        Button::new("cm-open-file", "Open File")
                            .variant(ButtonVariant::Primary)
                            .size(ButtonSize::Xs)
                            .leading_icon(IconName::Eye)
                            .on_click(cx.listener(move |this, _, _, cx| {
                                let node = point_to_drive_node(&pt_open);
                                this.open_file_default(node, cx);
                            })),
                    )
                    .when(!pid_open.is_empty(), |d| {
                        d.child(
                            Button::new("cm-open-folder", "Open Folder")
                                .variant(ButtonVariant::Soft)
                                .size(ButtonSize::Xs)
                                .leading_icon(IconName::Folder)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.folder_mode = 1;
                                    this.folder_mode_anim.set_target(1., cx);
                                    this.open_folder(pid_open.clone(), TransitionKind::Forward, cx);
                                })),
                        )
                    }),
            )
    } else {
        div()
    };

    div()
        .flex()
        .flex_col()
        .gap(px(12.))
        .child(top_bar)
        .when_some(scope_tags_bar, |d, b| d.child(b))
        .child(cluster_strip)
        .child(canvas_box)
        .child(inspector_bar)
}
