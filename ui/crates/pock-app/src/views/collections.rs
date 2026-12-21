use gpui::{prelude::*, *};
use pock_api::{format_bytes, short_time, DriveNode};
use pock_ui::*;

use crate::{views::node_to_meta, PockApp};

pub fn render_collection(
    app: &PockApp,
    title: &'static str,
    subtitle: &'static str,
    items: &[DriveNode],
    window: &mut Window,
    cx: &mut Context<PockApp>,
) -> Div {
    let theme = cx.theme().clone();
    let is_phone = f32::from(window.viewport_size().width) < 600.;
    let list = if items.is_empty() {
        div().child(EmptyState::new(
            IconName::Folder,
            format!("No items in {title}"),
            "Items will appear here automatically as you work in Drive.",
        ))
    } else {
        let mut rows = Vec::with_capacity(items.len() * 2);
        for (pos, node) in items.iter().enumerate() {
            if pos > 0 {
                rows.push(divider(cx).into_any_element());
            }
            let n_sel = node.clone();
            let n_pin = node.clone();
            let n_insp = node.clone();
            let n_ctx = node.clone();
            rows.push(
                FileRow::new(node_to_meta(node))
                    .flush(true)
                    .compact(is_phone)
                    .selected(app.selected_node_id.as_deref() == Some(node.id.as_str()))
                    .on_select(cx.listener(move |this, _, _, cx| {
                        if n_sel.is_folder() {
                            this.open_folder(n_sel.id.clone(), TransitionKind::Forward, cx);
                        } else {
                            this.open_file_default(n_sel.clone(), cx);
                        }
                    }))
                    .on_star(cx.listener(move |this, _, _, cx| {
                        this.toggle_pin(n_pin.clone(), cx);
                    }))
                    .on_inspect(cx.listener(move |this, _, _, cx| {
                        this.open_inspector(n_insp.clone(), cx);
                    }))
                    .on_context_menu(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                        this.open_context_menu(ev.position, n_ctx.clone(), cx);
                    }))
                    .into_any_element(),
            );
        }
        div()
            .flex()
            .flex_col()
            .w_full()
            .rounded(theme.radii.md)
            .rounded_smoothing_ios()
            .border_1()
            .border_color(theme.border_subtle)
            .bg(theme.bg_surface)
            .overflow_hidden()
            .children(rows)
    };

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(section_heading(title, subtitle, cx))
        .child(list)
}

pub fn render_trash(app: &PockApp, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let items = &app.trash_items;

    let body = if items.is_empty() {
        div().child(EmptyState::new(
            IconName::Trash,
            "Trash is empty",
            "Deleted files and folders stay recoverable here until purged.",
        ))
    } else {
        let mut rows = Vec::with_capacity(items.len() * 2);
        for (pos, node) in items.iter().enumerate() {
            if pos > 0 {
                rows.push(divider(cx).into_any_element());
            }
            let meta = node_to_meta(node);
            let tint = meta.kind.tint(&theme);
            let id_restore = node.id.clone();
            let id_purge = node.id.clone();
            rows.push(
                div()
                    .id(("trash-row", pos))
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(12.))
                    .px(px(16.))
                    .py(px(12.))
                    .bg(theme.bg_surface)
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(11.))
                            .min_w_0()
                            .child(icon(meta.kind.icon(), 16., tint))
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .min_w_0()
                                    .child(
                                        div()
                                            .text_size(theme.ty.body)
                                            .font_weight(FontWeight::MEDIUM)
                                            .text_color(theme.text_primary)
                                            .truncate()
                                            .child(node.name.clone()),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.5))
                                            .text_color(theme.text_muted)
                                            .child(format!(
                                                "{} · {}",
                                                if node.is_folder() {
                                                    "Folder".into()
                                                } else {
                                                    format_bytes(node.size)
                                                },
                                                short_time(&node.updated_at)
                                            )),
                                    ),
                            ),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .flex_none()
                            .child(
                                Button::new(("tr-res", pos), "Restore")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::RefreshCw)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.restore_trashed(id_restore.clone(), cx);
                                    })),
                            )
                            .child(
                                Button::new(("tr-prg", pos), "Purge")
                                    .variant(ButtonVariant::Danger)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Trash)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.purge_trashed(id_purge.clone(), cx);
                                    })),
                            ),
                    )
                    .into_any_element(),
            );
        }
        div()
            .flex()
            .flex_col()
            .w_full()
            .rounded(theme.radii.md)
            .rounded_smoothing_ios()
            .border_1()
            .border_color(theme.border_subtle)
            .bg(theme.bg_surface)
            .overflow_hidden()
            .children(rows)
    };

    let header = div()
        .flex()
        .items_end()
        .justify_between()
        .gap(px(12.))
        .child(section_heading(
            "Trash",
            "Restore deleted items back to their original folder or permanently purge them.",
            cx,
        ))
        .when(!items.is_empty(), |d| {
            d.child(
                Button::new("empty-trash-btn", format!("Empty trash ({})", items.len()))
                    .variant(ButtonVariant::Danger)
                    .size(ButtonSize::Sm)
                    .leading_icon(IconName::Trash)
                    .tooltip("Permanently purge all items currently in Trash")
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.empty_trash(cx);
                    })),
            )
        });

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(header)
        .child(body)
}
