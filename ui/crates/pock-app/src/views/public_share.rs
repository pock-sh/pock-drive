use gpui::{prelude::*, *};
use pock_api::{format_bytes, short_time};
use pock_ui::*;

use crate::router::Route;
use crate::views::browser_plan::{
    build_display_plan, BrowserFilterKind, BrowserPlanKey, BrowserSortBy,
    VirtualRow,
};
use crate::views::node_to_meta;
use crate::PockApp;

fn pub_to_drive(p: &pock_api::PublicNode) -> pock_api::DriveNode {
    pock_api::DriveNode {
        id: p.id.clone(),
        kind: p.kind.clone(),
        name: p.name.clone(),
        size: p.size,
        mime: p.mime.clone(),
        updated_at: p.updated_at.clone(),
        ..Default::default()
    }
}

pub fn render(app: &mut PockApp, token: &str, window: &mut Window, cx: &mut Context<PockApp>) -> Stateful<Div> {
    let theme = cx.theme().clone();
    let tok = token.to_string();
    let is_signed_in = app.me.is_some();
    let vw = f32::from(window.viewport_size().width);
    let vh = f32::from(window.viewport_size().height).max(420.0);
    let is_phone = vw < 640.;
    let is_compact = vw < 960.;

    let info_opt = app.public_link.clone();
    let root_node = info_opt.as_ref().and_then(|i| i.node.clone());
    let is_folder = root_node.as_ref().map(|n| n.kind == "folder").unwrap_or(false);
    let is_locked = info_opt
        .as_ref()
        .map(|i| i.requires_password && i.node.is_none())
        .unwrap_or(false);
    let share_title = info_opt
        .as_ref()
        .and_then(|i| i.label.as_deref())
        .filter(|s| !s.trim().is_empty())
        .map(|s| s.to_string())
        .or_else(|| root_node.as_ref().map(|n| n.name.clone()))
        .or_else(|| info_opt.as_ref().and_then(|i| i.name.clone()))
        .unwrap_or_else(|| tok.clone());

    let cur_folder_id = app.public_path.last().map(|(id, _)| id.clone());
    let cur_title = app
        .public_path
        .last()
        .map(|(_, name)| name.clone())
        .unwrap_or_else(|| share_title.clone());
    let zip_url = app.api.public_zip_url(&tok, cur_folder_id.as_deref());
    let zip_name = format!("{cur_title}.zip");
    let can_zip = is_folder
        && info_opt
            .as_ref()
            .map(|i| i.mode == "download")
            .unwrap_or(false);
    let show_theme_toggle = app.has_personal_theme()
        && info_opt
            .as_ref()
            .map(|i| i.theme.is_some() || app.has_server_or_share_theme())
            .unwrap_or(false);

    // 1. Clean full-bleed top navigation bar (no nested outer card!)
    let tok_bar_home = tok.clone();
    let tok_s_go = tok.clone();
    let tok_s_ent = tok.clone();
    let has_search_q = !app.public_search_query.is_empty();

    let top_nav = div()
        .flex_none()
        .w_full()
        .bg(with_alpha(theme.bg_surface, if theme.is_dark { 0.88 } else { 0.94 }))
        .border_b_1()
        .border_color(theme.border_subtle)
        .px(px(if is_phone { 12. } else { 24. }))
        .py(px(if is_phone { 10. } else { 11. }))
        .child(
            div()
                .w_full()
                .max_w(px(1440.))
                .mx_auto()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(12.))
                .child(
                    div()
                        .id("pub-nav-brand")
                        .flex()
                        .items_center()
                        .gap(px(10.))
                        .cursor_pointer()
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.clear_public_search(cx);
                            this.navigate_public_crumb(tok_bar_home.clone(), None, cx);
                        }))
                        .child(app.render_brand_logo(28., cx))
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(16.5))
                                        .font_weight(FontWeight::BOLD)
                                        .text_color(theme.text_primary)
                                        .child(share_title.clone()),
                                )
                                .when(!is_phone && is_folder && !app.public_loading, |d| {
                                    d.child(
                                        div()
                                            .px(px(7.))
                                            .py(px(2.))
                                            .rounded(theme.radii.pill)
                                            .bg(theme.bg_inset)
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.5))
                                            .text_color(theme.text_muted)
                                            .child(format!("{} items", app.public_children.len())),
                                    )
                                }),
                        ),
                )
                .when(is_folder && !is_locked, |d| {
                    d.child(
                        div()
                            .flex_1()
                            .min_w(px(if is_phone { 220. } else { 280. }))
                            .max_w(px(520.))
                            .flex()
                            .items_center()
                            .gap(px(6.))
                            .child(
                                div()
                                    .flex_1()
                                    .min_w_0()
                                    .on_key_down(cx.listener(move |this, ev: &KeyDownEvent, _, cx| {
                                        if ev.keystroke.key == "enter" {
                                            cx.stop_propagation();
                                            this.submit_public_search(tok_s_ent.clone(), cx);
                                        }
                                    }))
                                    .child(
                                        Input::new("pub-search-in", app.public_search_input.downgrade())
                                            .placeholder(format!("Search inside {} (names, lyrics, text)…", share_title))
                                            .leading_icon(IconName::Search)
                                            .size(InputSize::Sm),
                                    ),
                            )
                            .child(
                                Button::new("pub-search-go", if app.public_search_busy { "…" } else { "Search" })
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Sm)
                                    .loading(app.public_search_busy, 0.)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.submit_public_search(tok_s_go.clone(), cx);
                                    })),
                            )
                            .when(has_search_q, |r| {
                                r.child(
                                    Button::icon_only("pub-search-clr", IconName::X)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Sm)
                                        .tooltip("Clear search")
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.clear_public_search(cx);
                                        })),
                                )
                            }),
                    )
                })
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .flex_none()
                        .when(show_theme_toggle, |d| {
                            d.child(
                                Button::new(
                                    "pub-theme-toggle",
                                    if app.use_server_theme { "Share Style" } else { "My Style" },
                                )
                                .variant(ButtonVariant::Secondary)
                                .size(ButtonSize::Sm)
                                .leading_icon(IconName::Palette)
                                .tooltip("Toggle between this share's style and your own theme")
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.toggle_theme_source_action(cx);
                                })),
                            )
                        })
                        .when(can_zip && !is_phone, |d| {
                            let zu = zip_url.clone();
                            let zn = zip_name.clone();
                            d.child(
                                Button::new("pub-dl-zip", "Download ZIP")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(IconName::Download)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.start_url_download(
                                            zu.clone(),
                                            zn.clone(),
                                            0,
                                            FileKind::Document,
                                            cx,
                                        );
                                    })),
                            )
                        })
                        .child(
                            Button::new(
                                "pub-signin",
                                if is_signed_in { "Open Drive" } else { "Sign in" },
                            )
                            .variant(ButtonVariant::Ghost)
                            .size(ButtonSize::Sm)
                            .leading_icon(IconName::User)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.navigate(Route::Drive { folder_id: None }, cx);
                            })),
                        ),
                ),
        );

    // 2. Main Open Canvas Body (zero box-in-box nesting!)
    let body: Div = if let Some(err) = &app.public_error {
        div()
            .max_w(px(540.))
            .mx_auto()
            .mt(px(48.))
            .child(
                Banner::new("Link unavailable")
                    .body(err.clone())
                    .tone(Tone::Danger),
            )
    } else if let Some(info) = info_opt {
        if is_locked {
            let tok_u = tok.clone();
            div()
                .max_w(px(420.))
                .mx_auto()
                .mt(px(56.))
                .child(
                    Card::new().child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(14.))
                            .child(
                                div()
                                    .text_size(theme.ty.heading)
                                    .font_weight(FontWeight::BOLD)
                                    .text_color(theme.text_primary)
                                    .child(share_title.clone()),
                            )
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .text_color(theme.text_secondary)
                                    .child("Enter the password to access this shared folder."),
                            )
                            .child(
                                Input::new("pub-pw", app.public_pw_input.downgrade())
                                    .placeholder("Link password")
                                    .leading_icon(IconName::Lock)
                                    .size(InputSize::Lg)
                                    .password(
                                        !app.show_login_pw,
                                        cx.listener(|this, _, _, cx| {
                                            this.show_login_pw = !this.show_login_pw;
                                            cx.notify();
                                        }),
                                    ),
                            )
                            .child(
                                Button::new("pub-unlock", "Unlock share")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Lg)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.unlock_public_link(tok_u.clone(), cx);
                                    })),
                            ),
                    ),
                )
        } else if let Some(node) = root_node {
            if !is_folder {
                let dl_url = app.api.public_download_url(&tok, None);
                let dl_name = node.name.clone();
                let dl_size = node.size.max(0) as u64;
                let tok_view = tok.clone();
                let node_v = node.clone();
                div()
                    .max_w(px(620.))
                    .mx_auto()
                    .mt(px(48.))
                    .child(
                        Card::new().child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(16.))
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(12.))
                                        .child(icon(IconName::File, 28., theme.accent))
                                        .child(
                                            div()
                                                .flex()
                                                .flex_col()
                                                .gap(px(2.))
                                                .child(
                                                    div()
                                                        .text_size(theme.ty.heading)
                                                        .font_weight(FontWeight::BOLD)
                                                        .text_color(theme.text_primary)
                                                        .child(node.name.clone()),
                                                )
                                                .child(
                                                    div()
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(12.))
                                                        .text_color(theme.text_muted)
                                                        .child(format!(
                                                            "{} · updated {}",
                                                            format_bytes(node.size),
                                                            short_time(&node.updated_at)
                                                        )),
                                                ),
                                        ),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .gap(px(10.))
                                        .child(
                                            Button::new("pub-view-root", "Preview")
                                                .variant(ButtonVariant::Soft)
                                                .size(ButtonSize::Md)
                                                .leading_icon(IconName::Eye)
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    this.open_public_viewer(tok_view.clone(), node_v.clone(), cx);
                                                })),
                                        )
                                        .child(
                                            Button::new("pub-dl-root", "Download")
                                                .variant(ButtonVariant::Primary)
                                                .size(ButtonSize::Md)
                                                .leading_icon(IconName::Download)
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    this.start_url_download(
                                                        dl_url.clone(),
                                                        dl_name.clone(),
                                                        dl_size,
                                                        FileKind::Document,
                                                        cx,
                                                    );
                                                })),
                                        ),
                                ),
                        ),
                    )
            } else if has_search_q {
                let q_str = app.public_search_query.clone();
                let hits = app.public_search_results.clone();
                let mut rows: Vec<AnyElement> = Vec::with_capacity(hits.len() * 2);
                for (i, h) in hits.iter().enumerate() {
                    if i > 0 {
                        rows.push(divider(cx).into_any_element());
                    }
                    let is_dir = h.kind == "folder";
                    let title_raw = h
                        .display_title
                        .as_deref()
                        .filter(|s| !s.trim().is_empty())
                        .unwrap_or(&h.name);
                    let find_q_pub = if app.find_open {
                        app.find_input.read(cx).as_str().trim().to_string()
                    } else {
                        String::new()
                    };
                    let (title_styled, _) = crate::views::search::highlight_terms(title_raw, &q_str, &find_q_pub, &theme);
                    let snip_styled = h
                        .snippet
                        .as_deref()
                        .filter(|s| !s.trim().is_empty())
                        .map(|s| crate::views::search::highlight_terms(s, &q_str, &find_q_pub, &theme).0);
                    let match_raw = h.r#match.as_deref().unwrap_or("");
                    let is_exact = match_raw.starts_with("exact") || match_raw == "name" || match_raw == "content";
                    let is_partial = match_raw.starts_with("partial") || match_raw.starts_with("fuzzy");
                    let sib_count = h.sibling_count;
                    let rel_loc = h.rel_path.clone().unwrap_or_default();
                    let h_id = h.id.clone();
                    let h_name = h.name.clone();
                    let h_node = h.clone();
                    let tok_open = tok.clone();

                    rows.push(
                        div()
                            .id(("pub-sr-row", i))
                            .flex()
                            .items_start()
                            .justify_between()
                            .gap(px(12.))
                            .px(px(16.))
                            .py(px(13.))
                            .cursor_pointer()
                            .hover(|st| st.bg(theme.bg_surface_hover))
                            .on_click(cx.listener(move |this, _, _, cx| {
                                if is_dir {
                                    this.clear_public_search(cx);
                                    this.open_public_folder(tok_open.clone(), h_id.clone(), h_name.clone(), cx);
                                } else {
                                    this.open_public_viewer(tok_open.clone(), h_node.clone(), cx);
                                }
                            }))
                            .child(
                                div()
                                    .flex_1()
                                    .min_w_0()
                                    .flex()
                                    .flex_col()
                                    .gap(px(4.))
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .flex_wrap()
                                            .gap(px(8.))
                                            .child(icon(
                                                if is_dir { IconName::Folder } else { IconName::FileText },
                                                15.,
                                                if is_exact { theme.success } else { theme.accent },
                                            ))
                                            .child(
                                                div()
                                                    .font_family(theme.font_display)
                                                    .text_size(px(15.))
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(theme.text_primary)
                                                    .child(title_styled),
                                            )
                                            .when(!is_dir && title_raw != h.name, |d| {
                                                d.child(
                                                    div()
                                                        .px(px(6.))
                                                        .py(px(1.5))
                                                        .rounded(px(4.))
                                                        .bg(theme.bg_inset)
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(10.5))
                                                        .text_color(theme.text_secondary)
                                                        .child(h.name.clone()),
                                                )
                                            })
                                            .when(!rel_loc.is_empty(), |d| {
                                                d.child(
                                                    div()
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(11.))
                                                        .text_color(theme.text_muted)
                                                        .child(rel_loc),
                                                )
                                            })
                                            .when(sib_count > 0, |d| {
                                                d.child(
                                                    div()
                                                        .px(px(6.))
                                                        .py(px(1.5))
                                                        .rounded(theme.radii.pill)
                                                        .bg(theme.bg_inset)
                                                        .border_1()
                                                        .border_color(theme.border_subtle)
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(10.5))
                                                        .text_color(theme.text_secondary)
                                                        .child(format!("+{sib_count} in folder")),
                                                )
                                            }),
                                    )
                                    .when_some(snip_styled, |d, sn| {
                                        d.child(
                                            div()
                                                .text_size(px(13.))
                                                .text_color(theme.text_secondary)
                                                .child(sn),
                                        )
                                    }),
                            )
                            .when(!match_raw.is_empty(), |d| {
                                let (bg_c, brd_c, fg_c) = if is_exact {
                                    (theme.success_soft, with_alpha(theme.success, 0.35), theme.success)
                                } else if is_partial {
                                    (with_alpha(theme.warning, if theme.is_dark { 0.16 } else { 0.12 }), with_alpha(theme.warning, 0.38), theme.warning)
                                } else {
                                    (theme.accent_soft, theme.accent_border, theme.accent)
                                };
                                d.child(
                                    div()
                                        .flex_none()
                                        .px(px(8.))
                                        .py(px(2.5))
                                        .rounded(theme.radii.pill)
                                        .bg(bg_c)
                                        .border_1()
                                        .border_color(brd_c)
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(fg_c)
                                        .child(match_raw.to_string()),
                                )
                            })
                            .into_any_element(),
                    );
                }

                div()
                    .flex()
                    .flex_col()
                    .gap(px(12.))
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .justify_between()
                            .gap(px(8.))
                            .child(
                                div()
                                    .text_size(px(13.))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_primary)
                                    .child(format!(
                                        "{} match{} for \"{}\" inside {}",
                                        hits.len(),
                                        if hits.len() == 1 { "" } else { "es" },
                                        q_str,
                                        share_title
                                    )),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_wrap()
                                    .items_center()
                                    .gap(px(6.))
                                    .children(
                                        [(0u8, "All"), (1u8, "Exact"), (2u8, "AI")]
                                            .into_iter()
                                            .map(|(m, lbl)| {
                                                let active = app.public_search_mode == m;
                                                let tok_m = tok.clone();
                                                Button::new(("pub-sr-mode", m as usize), lbl)
                                                    .variant(if active { ButtonVariant::Primary } else { ButtonVariant::Secondary })
                                                    .size(ButtonSize::Xs)
                                                    .on_click(cx.listener(move |this, _, _, cx| {
                                                        if this.public_search_mode != m {
                                                            this.public_search_mode = m;
                                                            this.submit_public_search(tok_m.clone(), cx);
                                                        }
                                                    }))
                                            }),
                                    )
                                    .child(
                                        Button::new("pub-sr-back", "Back to folder")
                                            .variant(ButtonVariant::Secondary)
                                            .size(ButtonSize::Xs)
                                            .leading_icon(IconName::X)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.clear_public_search(cx);
                                            })),
                                    ),
                            ),
                    )
                    .child(if app.public_search_busy && hits.is_empty() {
                        div().child(
                            ProcessingBanner::new(format!("Searching inside {}…", share_title))
                                .detail("Checking exact titles, lyrics, text & semantic matches in this share."),
                        )
                    } else if hits.is_empty() {
                        div().child(EmptyState::new(
                            IconName::Search,
                            "No matches inside this share",
                            format!("Nothing inside \"{}\" matched \"{}\".", share_title, q_str),
                        ))
                    } else {
                        div()
                            .flex()
                            .flex_col()
                            .w_full()
                            .rounded(theme.radii.lg)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .bg(theme.bg_surface)
                            .overflow_hidden()
                            .children(rows)
                    })
            } else {
                let avail = (vw - if is_phone { 24. } else { 48. }).min(1440.).max(260.);
                let gap = if is_phone { 10. } else { 16. };
                let target_w = theme.config.card_size.grid_target_width(is_phone);
                let cols = ((avail + gap) / (target_w + gap)).floor().clamp(2.0, 8.0) as usize;
                let card_h = theme.config.card_size.card_height();
                const LIST_ROW_H: f32 = 54.0;
                let row_stride = card_h + gap;
                let pub_mode = if app.folder_mode == 0 { 0 } else { 1 };

                let items_snap = app.public_children.clone();
                let drive_items: Vec<pock_api::DriveNode> = items_snap.iter().map(pub_to_drive).collect();
                let find_q = if app.find_open {
                    app.find_input.read(cx).as_str().trim().to_string()
                } else {
                    String::new()
                };
                let plan_key = BrowserPlanKey {
                    folder_id: format!("pub:{tok}:{:?}", cur_folder_id),
                    data_rev: (items_snap.len() as u64) ^ (card_h as u64),
                    mode: pub_mode,
                    cols,
                    sort: app.browser_sort,
                    sort_asc: app.browser_sort_asc,
                    group: app.browser_group,
                    filter_kind: BrowserFilterKind::All,
                    filter_starred: false,
                    filter_tag: None,
                    find_query: find_q,
                    collapsed_rev: app.collapsed_rev,
                };
                let needs_rebuild = app
                    .browser_plan
                    .as_ref()
                    .map(|p| p.key != plan_key)
                    .unwrap_or(true);
                if needs_rebuild {
                    app.browser_plan = Some(std::sync::Arc::new(build_display_plan(
                        plan_key,
                        &drive_items,
                        None,
                        &app.collapsed_groups,
                        row_stride,
                        LIST_ROW_H,
                    )));
                }
                let plan = app.browser_plan.as_ref().unwrap().clone();

                let crumbs = app.public_path.clone();
                let tok_crumb_root = tok.clone();
                let sub_bar = div()
                    .flex()
                    .flex_wrap()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .flex_wrap()
                            .gap(px(4.))
                            .when(!crumbs.is_empty(), |d| {
                                d.child(
                                    Button::new("pub-crumb-root", share_title.clone())
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .leading_icon(IconName::Folder)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.navigate_public_crumb(tok_crumb_root.clone(), None, cx);
                                        })),
                                )
                                .children(crumbs.into_iter().enumerate().map(|(ci, (_cid, cname))| {
                                    let t_c = tok.clone();
                                    let is_last = ci + 1 == app.public_path.len();
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(4.))
                                        .child(icon(IconName::ChevronRight, 12., theme.text_muted))
                                        .child(
                                            Button::new(("pub-crumb", ci), cname)
                                                .variant(if is_last { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                                                .size(ButtonSize::Xs)
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    this.navigate_public_crumb(t_c.clone(), Some(ci), cx);
                                                })),
                                        )
                                }))
                            })
                            .when(app.public_path.is_empty(), |d| {
                                d.child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .text_color(theme.text_muted)
                                        .child(format!(
                                            "{} · updated {}",
                                            info.mode,
                                            short_time(&node.updated_at)
                                        )),
                                )
                            }),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .flex_wrap()
                            .gap(px(6.))
                            .children(
                                [BrowserSortBy::Name, BrowserSortBy::Date, BrowserSortBy::Size]
                                    .into_iter()
                                    .map(|s| {
                                        let active = app.browser_sort == s;
                                        let dir = if active { if app.browser_sort_asc { " ↑" } else { " ↓" } } else { "" };
                                        div()
                                            .id(("psort", s as usize))
                                            .px(px(8.))
                                            .py(px(4.))
                                            .rounded(theme.radii.sm)
                                            .cursor_pointer()
                                            .text_size(px(11.5))
                                            .bg(if active { theme.accent_surface } else { transparent() })
                                            .border_1()
                                            .border_color(if active { theme.accent_border } else { theme.border_subtle })
                                            .text_color(if active { theme.accent } else { theme.text_secondary })
                                            .hover(|st| st.bg(theme.bg_surface_hover))
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.set_browser_sort(s, cx);
                                            }))
                                            .child(format!("{}{}", s.label(), dir))
                                    }),
                            )
                            .when(!is_compact, |d| d.child(div().w(px(1.)).h(px(16.)).bg(theme.border_subtle)))
                            .child(
                                Button::new("pub-mode-grid", "Grid")
                                    .variant(if pub_mode == 1 { ButtonVariant::Primary } else { ButtonVariant::Ghost })
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Grid)
                                    .on_click(cx.listener(|this, _, _, cx| this.set_folder_mode(1, cx))),
                            )
                            .child(
                                Button::new("pub-mode-list", "List")
                                    .variant(if pub_mode == 0 { ButtonVariant::Primary } else { ButtonVariant::Ghost })
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::List)
                                    .on_click(cx.listener(|this, _, _, cx| this.set_folder_mode(0, cx))),
                            ),
                    );

                if items_snap.is_empty() && !app.public_loading {
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(14.))
                        .child(sub_bar)
                        .child(EmptyState::new(
                            IconName::Folder,
                            "This folder is empty",
                            "No files or subfolders are inside this folder.",
                        ))
                } else {
                    let scroll_y = (-f32::from(app.public_scroll.offset().y)).max(0.0);
                    let overscan = if pub_mode == 1 { row_stride * 1.5 } else { 220.0 };
                    let vis_top = (scroll_y - overscan).max(0.0);
                    let vis_bot = scroll_y + vh + overscan;
                    let first_v = plan.rows.partition_point(|r| r.y() + r.h() < vis_top);
                    let last_v = plan.rows.partition_point(|r| r.y() <= vis_bot);

                    let mut vchildren: Vec<AnyElement> = Vec::with_capacity((last_v - first_v) + 4);
                    let top_h = plan.rows.get(first_v).map(|r| r.y()).unwrap_or(0.0);
                    if top_h > 0.0 {
                        vchildren.push(div().w_full().h(px(top_h)).into_any_element());
                    }
                    let mut prev_end = top_h;
                    for (vo, vrow) in plan.rows[first_v..last_v].iter().enumerate() {
                        let gap_b = (vrow.y() - prev_end).max(0.0);
                        if gap_b > 0.5 {
                            vchildren.push(div().w_full().h(px(gap_b)).into_any_element());
                        }
                        prev_end = vrow.y() + vrow.h();
                        match vrow {
                            VirtualRow::Header { key, label, meta, collapsed, .. } => {
                                let tk = key.to_string();
                                vchildren.push(
                                    div()
                                        .id(("pgh", first_v + vo))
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
                                            this.toggle_group_collapsed(tk.clone(), cx);
                                        }))
                                        .child(icon(if *collapsed { IconName::ChevronRight } else { IconName::ChevronDown }, 14., theme.text_muted))
                                        .child(div().text_size(theme.ty.body).font_weight(FontWeight::SEMIBOLD).text_color(theme.text_primary).child(label.clone()))
                                        .child(div().px(px(7.)).py(px(2.)).rounded(theme.radii.pill).bg(theme.bg_inset).font_family(theme.font_mono).text_size(px(11.)).text_color(theme.text_secondary).child(meta.clone()))
                                        .child(div().flex_1().h(px(1.)).bg(theme.border_subtle))
                                        .into_any_element(),
                                );
                            }
                            VirtualRow::GridRow { items: rids, .. } => {
                                let mut row = div().flex().w_full().h(px(card_h)).gap(px(gap));
                                for &idx in rids {
                                    let child = &items_snap[idx];
                                    let is_dir = child.kind == "folder";
                                    let c_id = child.id.clone();
                                    let c_name = child.name.clone();
                                    let c_node = child.clone();
                                    let tok_open = tok.clone();
                                    row = row.child(
                                        div().flex_1().min_w_0().child(
                                            FileCard::new(node_to_meta(&drive_items[idx]))
                                                .fluid(true)
                                                .thumbnail(app.thumbnail_image(&child.id))
                                                .on_select(cx.listener(move |this, _, _, cx| {
                                                    if is_dir {
                                                        this.open_public_folder(tok_open.clone(), c_id.clone(), c_name.clone(), cx);
                                                    } else {
                                                        this.open_public_viewer(tok_open.clone(), c_node.clone(), cx);
                                                    }
                                                })),
                                        ),
                                    );
                                }
                                for _ in rids.len()..cols {
                                    row = row.child(div().flex_1().min_w_0());
                                }
                                vchildren.push(row.into_any_element());
                            }
                            VirtualRow::ListRow { idx, is_first, is_last, .. } => {
                                let child = &items_snap[*idx];
                                let is_dir = child.kind == "folder";
                                let c_id = child.id.clone();
                                let c_name = child.name.clone();
                                let c_node = child.clone();
                                let tok_open = tok.clone();
                                vchildren.push(
                                    div()
                                        .w_full()
                                        .h(px(LIST_ROW_H))
                                        .bg(theme.bg_surface)
                                        .border_x_1()
                                        .border_color(theme.border_subtle)
                                        .when(*is_first, |d| d.border_t_1().rounded_t(theme.radii.md))
                                        .when(*is_last, |d| d.border_b_1().rounded_b(theme.radii.md))
                                        .when(!*is_first, |d| d.border_t_1())
                                        .child(
                                            FileRow::new(node_to_meta(&drive_items[*idx]))
                                                .thumbnail(app.thumbnail_image(&child.id))
                                                .on_select(cx.listener(move |this, _, _, cx| {
                                                    if is_dir {
                                                        this.open_public_folder(tok_open.clone(), c_id.clone(), c_name.clone(), cx);
                                                    } else {
                                                        this.open_public_viewer(tok_open.clone(), c_node.clone(), cx);
                                                    }
                                                })),
                                        )
                                        .into_any_element(),
                                );
                            }
                        }
                    }
                    let tail_h = (plan.total_height - prev_end).max(0.0);
                    if tail_h > 0.0 {
                        vchildren.push(div().w_full().h(px(tail_h)).into_any_element());
                    }

                    div()
                        .flex()
                        .flex_col()
                        .gap(px(14.))
                        .child(sub_bar)
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .w_full()
                                .pb(px(32.))
                                .children(vchildren),
                        )
                }
            }
        } else {
            div().child(EmptyState::new(
                IconName::Link,
                "Empty share",
                "This link does not point to an accessible file or folder.",
            ))
        }
    } else {
        div()
            .max_w(px(520.))
            .mx_auto()
            .mt(px(48.))
            .child(
                ProcessingBanner::new("Loading shared folder…")
                    .detail("Fetching files and thumbnails."),
            )
    };

    div()
        .id("pub-share-root")
        .flex()
        .flex_col()
        .size_full()
        .bg(theme.bg_canvas)
        .child(top_nav)
        .child(
            div()
                .id("pub-share-scroll")
                .flex_1()
                .min_h_0()
                .overflow_y_scroll()
                .track_scroll(&app.public_scroll)
                .px(px(if is_phone { 12. } else { 24. }))
                .py(px(if is_phone { 14. } else { 20. }))
                .child(
                    div()
                        .w_full()
                        .max_w(px(1440.))
                        .mx_auto()
                        .child(body),
                ),
        )
}
