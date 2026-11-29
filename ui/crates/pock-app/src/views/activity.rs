use gpui::{prelude::*, *};
use pock_api::short_time;
use pock_ui::*;

use crate::PockApp;

pub fn render(app: &PockApp, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let events = &app.activity_events;

    let feed = if events.is_empty() {
        div().child(EmptyState::new(
            IconName::Activity,
            "No recent activity",
            "Uploads, folder changes, shares, and downloads will stream here in real time.",
        ))
    } else {
        let mut rows = Vec::with_capacity(events.len() * 2);
        for (i, ev) in events.iter().enumerate() {
            if i > 0 {
                rows.push(divider(cx).into_any_element());
            }
            let actor = ev
                .actor
                .name
                .clone()
                .unwrap_or_else(|| ev.actor.kind.clone());
            let target = ev
                .node_name
                .clone()
                .unwrap_or_else(|| "Workspace".into());
            rows.push(
                div()
                    .id(("act-ev", i))
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(12.))
                    .px(px(16.))
                    .py(px(11.))
                    .bg(theme.bg_surface)
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(11.))
                            .min_w_0()
                            .child(Avatar::new(actor.clone()).size(AvatarSize::Xs))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(8.))
                                    .min_w_0()
                                    .child(
                                        div()
                                            .text_size(theme.ty.sm)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child(actor),
                                    )
                                    .child(Badge::new(ev.event_type.clone()).tone(Tone::Accent))
                                    .child(
                                        div()
                                            .text_size(theme.ty.sm)
                                            .text_color(theme.text_secondary)
                                            .truncate()
                                            .child(target),
                                    ),
                            ),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .flex_none()
                            .child(Badge::new(ev.channel.clone()).tone(Tone::Neutral))
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.5))
                                    .text_color(theme.text_muted)
                                    .child(short_time(&ev.created_at)),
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

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(
            div()
                .flex()
                .items_end()
                .justify_between()
                .child(section_heading(
                    "Activity",
                    "Audit trail of uploads, edits, shares, and downloads across the vault.",
                    cx,
                ))
                .child(
                    Button::new("act-refresh", "Refresh")
                        .variant(ButtonVariant::Soft)
                        .size(ButtonSize::Sm)
                        .leading_icon(IconName::RefreshCw)
                        .on_click(cx.listener(|this, _, _, cx| this.fetch_activity(cx))),
                ),
        )
        .child(feed)
}
