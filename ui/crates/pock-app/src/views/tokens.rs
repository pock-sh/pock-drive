use gpui::{prelude::*, *};
use pock_api::short_time;
use pock_ui::*;

use crate::PockApp;

pub fn render(app: &mut PockApp, _window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let origin = crate::browser_bridge::current_origin();
    let dav_url = format!("{origin}/dav");

    let create_row = div()
        .flex()
        .items_center()
        .gap(px(10.))
        .p(px(16.))
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_subtle)
        .child(
            div().flex_1().min_w_0().child(
                Input::new("tok-name-in", app.token_name_input.downgrade())
                    .placeholder("Token label (e.g. Mac Studio WebDAV, CI uploader)")
                    .leading_icon(IconName::Link),
            ),
        )
        .child(
            Button::new("tok-create-rw", "Create token")
                .variant(ButtonVariant::Primary)
                .size(ButtonSize::Md)
                .leading_icon(IconName::Plus)
                .on_click(cx.listener(|this, _, _, cx| {
                    this.create_personal_token(false, cx);
                })),
        )
        .child(
            Button::new("tok-create-ro", "Read-only")
                .variant(ButtonVariant::Secondary)
                .size(ButtonSize::Md)
                .on_click(cx.listener(|this, _, _, cx| {
                    this.create_personal_token(true, cx);
                })),
        );

    let secret_banner = app.newly_created_token.clone().map(|tok| {
        let tok_copy = tok.clone();
        div()
            .flex()
            .items_center()
            .justify_between()
            .gap(px(12.))
            .p(px(14.))
            .rounded(theme.radii.md)
            .bg(theme.accent_surface)
            .border_1()
            .border_color(theme.accent_border)
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(3.))
                    .min_w_0()
                    .child(
                        div()
                            .text_size(theme.ty.sm)
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.accent)
                            .child("Copy this token now — it won't be shown again"),
                    )
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(12.))
                            .text_color(theme.text_primary)
                            .truncate()
                            .child(tok),
                    ),
            )
            .child(
                Button::new("copy-new-tok", "Copy token")
                    .variant(ButtonVariant::Primary)
                    .size(ButtonSize::Xs)
                    .leading_icon(IconName::Copy)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        crate::browser_bridge::copy_to_clipboard(&tok_copy);
                        this.push_toast("Token copied", "Copied secret token to clipboard.", Tone::Success, cx);
                    })),
            )
    });

    let list = if app.tokens.is_empty() {
        div().child(EmptyState::new(
            IconName::Link,
            "No personal tokens yet",
            "Create a token above to mount Pock Drive over WebDAV or authenticate scripts.",
        ))
    } else {
        let mut rows = Vec::with_capacity(app.tokens.len() * 2);
        for (i, t) in app.tokens.iter().enumerate() {
            if i > 0 {
                rows.push(divider(cx).into_any_element());
            }
            let tid = t.id.clone();
            rows.push(
                div()
                    .id(("tok-row", i))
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
                            .flex_col()
                            .gap(px(3.))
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
                                            .child(t.name.clone()),
                                    )
                                    .child(
                                        Badge::new(if t.read_only { "read-only" } else { "read-write" })
                                            .tone(if t.read_only { Tone::Neutral } else { Tone::Accent }),
                                    ),
                            )
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.5))
                                    .text_color(theme.text_muted)
                                    .child(format!(
                                        "{}... · created {}",
                                        t.prefix,
                                        short_time(&t.created_at)
                                    )),
                            ),
                    )
                    .child(
                        Button::new(("tok-rev", i), "Revoke")
                            .variant(ButtonVariant::Danger)
                            .size(ButtonSize::Xs)
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.revoke_personal_token(tid.clone(), cx);
                            })),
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

    let dav_copy = dav_url.clone();
    let connect_card = Card::new()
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
                        .child("WebDAV & Desktop Mount"),
                )
                .child(
                    Button::new("copy-dav", "Copy endpoint")
                        .variant(ButtonVariant::Soft)
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::Copy)
                        .on_click(cx.listener(move |this, _, _, cx| {
                            crate::browser_bridge::copy_to_clipboard(&dav_copy);
                            this.push_toast("Copied", "WebDAV URL copied to clipboard.", Tone::Success, cx);
                        })),
                ),
        )
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(12.))
                .text_color(theme.accent)
                .px(px(12.))
                .py(px(10.))
                .rounded(theme.radii.sm)
                .bg(theme.bg_inset)
                .child(dav_url),
        )
        .child(
            div()
                .text_size(theme.ty.sm)
                .text_color(theme.text_secondary)
                .child("Connect in macOS Finder (⌘K) or Windows Explorer using your email/username and any Personal Token above as password."),
        );

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(create_row)
        .when_some(secret_banner, |d, b| d.child(b))
        .child(list)
        .child(connect_card)
}
