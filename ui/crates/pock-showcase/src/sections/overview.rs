use gpui::{prelude::*, *};
use pock_ui::*;

use crate::Showcase;

pub fn render(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let seg_pos = s.view_mode_anim.sample(window, cx);
    let tab_pos = s.drive_tab_anim.sample(window, cx);
    let upload_val = s.upload_progress.sample(window, cx);
    let shimmer = if s.upload_progress.is_animating(cx) {
        Some(loop_phase(1.1, s.origin, cx))
    } else {
        None
    };

    let search_focused = s.search_input.focus_handle(cx).is_focused(window);
    let search_query = s.search_input.read(cx).as_str().to_string();
    let query_lower = search_query.to_lowercase();

    let filtered_indices: Vec<usize> = s
        .items
        .iter()
        .enumerate()
        .filter(|(_, item)| {
            let tab_ok = match s.drive_tab {
                0 => true,
                1 => item.starred,
                2 => !item.collaborators.is_empty(),
                _ => item.locked,
            };
            let q_ok = query_lower.is_empty()
                || item.name.to_lowercase().contains(&query_lower)
                || item
                    .tags
                    .iter()
                    .any(|t| t.to_lowercase().contains(&query_lower));
            tab_ok && q_ok
        })
        .map(|(i, _)| i)
        .collect();

    let mut crumbs: Vec<String> = vec![format!(
        "{}/{}",
        theme.config.brand_name, theme.config.brand_scope
    )];
    crumbs.extend(s.path_crumbs.iter().cloned());

    let mut progress = ProgressBar::new(upload_val).tone(Tone::Accent).label(
        "Background sync",
        format!("{}% verified on disk", (upload_val * 100.).round() as i32),
    );
    if let Some(phase) = shimmer {
        progress = progress.shimmer(phase);
    }

    div()
        .flex()
        .flex_col()
        .gap(theme.sp(22.))
        // Direct workspace header
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(16.))
                .flex_wrap()
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(4.))
                        .child(
                            div()
                                .text_size(theme.ty.display)
                                .font_weight(FontWeight::BOLD)
                                .text_color(theme.text_primary)
                                .child(
                                    s.path_crumbs
                                        .last()
                                        .cloned()
                                        .unwrap_or_else(|| theme.config.brand_name.clone()),
                                ),
                        )
                        .child(
                            Breadcrumb::new(crumbs).on_select(cx.listener(|this, &idx, _, cx| {
                                if idx == 0 {
                                    this.path_crumbs.clear();
                                } else {
                                    this.path_crumbs.truncate(idx);
                                }
                                cx.notify();
                            })),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(10.))
                        .child(
                            div().w(px(250.)).child(
                                Input::new("overview-search", s.search_input.downgrade())
                                    .size(InputSize::Sm)
                                    .leading_icon(IconName::Search)
                                    .placeholder("Filter files or tags")
                                    .shortcut(vec!["⌘", "K"])
                                    .focused(search_focused)
                                    .has_value(!search_query.is_empty())
                                    .on_clear(cx.listener(|this, _, _, cx| {
                                        this.search_input.update(cx, |st, cx| st.emplace("", cx));
                                        cx.notify();
                                    })),
                            ),
                        )
                        .child(
                            SegmentedControl::new(
                                "overview-view-seg",
                                vec![
                                    SegmentItem::new("List").icon(IconName::List),
                                    SegmentItem::new("Grid").icon(IconName::Grid),
                                ],
                                s.view_mode,
                                seg_pos,
                            )
                            .item_width(82.)
                            .on_select(cx.listener(|this, &idx, _, cx| {
                                this.view_mode = idx;
                                this.view_mode_anim.set_target(idx as f32, cx);
                                cx.notify();
                            })),
                        )
                        .child(
                            Button::new("ws-upload", "Upload")
                                .variant(ButtonVariant::Primary)
                                .size(ButtonSize::Sm)
                                .leading_icon(IconName::Upload)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.bump_upload(cx);
                                    this.push_toast(
                                        "Upload queued",
                                        "Streaming chunks to local disk with SHA-256 verification.",
                                        Tone::Accent,
                                        cx,
                                    );
                                })),
                        ),
                ),
        )
        // Tabs + Flush architectural file list (Anime.js structural hairline grid)
        .child(
            div()
                .flex()
                .flex_col()
                .gap(theme.sp(14.))
                .child(
                    TabBar::new(
                        "overview-tabs",
                        vec![
                            SegmentItem::new("All files")
                                .icon(IconName::Folder)
                                .count(s.items.len()),
                            SegmentItem::new("Starred")
                                .icon(IconName::Star)
                                .count(s.items.iter().filter(|i| i.starred).count()),
                            SegmentItem::new("Shared")
                                .icon(IconName::Share)
                                .count(s.items.iter().filter(|i| !i.collaborators.is_empty()).count()),
                            SegmentItem::new("Sealed")
                                .icon(IconName::Lock)
                                .count(s.items.iter().filter(|i| i.locked).count()),
                        ],
                        s.drive_tab,
                        tab_pos,
                    )
                    .tab_width(142.)
                    .on_select(cx.listener(|this, &idx, _, cx| {
                        this.drive_tab = idx;
                        this.drive_tab_anim.set_target(idx as f32, cx);
                        cx.notify();
                    })),
                )
                .child(if filtered_indices.is_empty() {
                    EmptyState::new(
                        IconName::Search,
                        "No matching files",
                        "Clear the active filter or switch views to browse files in this folder.",
                    )
                    .action(
                        Button::new("reset-filter", "Clear filter")
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Sm)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.search_input.update(cx, |st, cx| st.emplace("", cx));
                                this.drive_tab = 0;
                                this.drive_tab_anim.set_target(0., cx);
                                cx.notify();
                            })),
                    )
                    .into_any_element()
                } else if s.view_mode == 0 {
                    let count = filtered_indices.len();
                    let mut rows = Vec::with_capacity(count * 2);
                    for (pos, idx) in filtered_indices.into_iter().enumerate() {
                        if pos > 0 {
                            rows.push(divider(cx).into_any_element());
                        }
                        let item = s.items[idx].clone();
                        let is_sel = s.selected_item == Some(idx);
                        rows.push(
                            FileRow::new(item)
                                .flush(true)
                                .selected(is_sel)
                                .on_select(cx.listener(move |this, _, _, cx| {
                                    this.selected_item = Some(idx);
                                    cx.notify();
                                }))
                                .on_star(cx.listener(move |this, _, _, cx| {
                                    this.items[idx].starred = !this.items[idx].starred;
                                    cx.notify();
                                }))
                                .on_inspect(cx.listener(move |this, _, _, cx| {
                                    this.selected_item = Some(idx);
                                    this.open_drawer(cx);
                                }))
                                .on_context_menu(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                                    this.selected_item = Some(idx);
                                    this.open_context_menu(ev.position, crate::ContextTarget::Overview(idx), cx);
                                }))
                                .into_any_element(),
                        );
                    }
                    div()
                        .flex()
                        .flex_col()
                        .w_full()
                        .rounded(theme.radii.md)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .bg(theme.bg_surface)
                        .overflow_hidden()
                        .children(rows)
                        .into_any_element()
                } else {
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(14.))
                        .children(filtered_indices.into_iter().map(|idx| {
                            let item = s.items[idx].clone();
                            let is_sel = s.selected_item == Some(idx);
                            FileCard::new(item)
                                .selected(is_sel)
                                .on_select(cx.listener(move |this, _, _, cx| {
                                    this.selected_item = Some(idx);
                                    cx.notify();
                                }))
                                .on_star(cx.listener(move |this, _, _, cx| {
                                    this.items[idx].starred = !this.items[idx].starred;
                                    cx.notify();
                                }))
                                .on_inspect(cx.listener(move |this, _, _, cx| {
                                    this.selected_item = Some(idx);
                                    this.open_drawer(cx);
                                }))
                                .on_context_menu(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                                    this.selected_item = Some(idx);
                                    this.open_context_menu(ev.position, crate::ContextTarget::Overview(idx), cx);
                                }))
                        }))
                        .into_any_element()
                }),
        )
        .child(divider(cx))
        // Operational footer
        .child(
            div()
                .flex()
                .gap(px(28.))
                .flex_wrap()
                .items_start()
                .child(
                    div().flex_1().min_w(px(340.)).child(StorageMeter::new(
                        "Storage capacity",
                        "142.8 GB of 500 GB used",
                        vec![
                            StorageSegment {
                                label: "3D models".into(),
                                bytes_label: "64.2 GB".into(),
                                fraction: 0.36,
                                color: theme.accent,
                            },
                            StorageSegment {
                                label: "Media".into(),
                                bytes_label: "48.1 GB".into(),
                                fraction: 0.27,
                                color: hex(0x5AA2FF),
                            },
                            StorageSegment {
                                label: "Project DBs".into(),
                                bytes_label: "19.5 GB".into(),
                                fraction: 0.14,
                                color: hex(0xFFA828),
                            },
                            StorageSegment {
                                label: "Documents".into(),
                                bytes_label: "11.0 GB".into(),
                                fraction: 0.09,
                                color: hex(0xFF4B4B),
                            },
                        ],
                    )),
                )
                .child(
                    div()
                        .w(px(320.))
                        .flex()
                        .flex_col()
                        .gap(px(12.))
                        .child(progress)
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .justify_between()
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(12.5))
                                        .text_color(theme.text_muted)
                                        .child("sqlite:wal · disk"),
                                )
                                .child(
                                    Button::new("inspect-sel", "Inspect item")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Sm)
                                        .leading_icon(IconName::Eye)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.open_drawer(cx);
                                        })),
                                ),
                        ),
                ),
        )
}
