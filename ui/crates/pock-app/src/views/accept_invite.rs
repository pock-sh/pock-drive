use gpui::{prelude::*, *};
use pock_ui::*;

use crate::PockApp;

pub fn render(app: &mut PockApp, code: &str, window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let inspect = app.invite_inspect.clone();
    let code_owned = code.to_string();

    let (server_name, server_id, role_lbl, note_lbl, valid) = if let Some(ref info) = inspect {
        (
            if info.server_name.is_empty() { "Pock Drive".into() } else { info.server_name.clone() },
            info.server_id.clone(),
            if info.role.is_empty() { "member".into() } else { info.role.clone() },
            info.note.clone(),
            info.valid,
        )
    } else {
        ("Pock Drive".into(), String::new(), "member".into(), String::new(), true)
    };

    let card = Card::new()
        .elevation(Elevation::Raised)
        .padding(px(28.))
        .child(
            div()
                .w(px(420.)).max_w(relative(0.94))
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
                                .flex()
                                .items_center()
                                .gap(px(10.))
                                .child(icon(IconName::Cloud, 20., theme.accent))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(19.))
                                        .font_weight(FontWeight::BOLD)
                                        .text_color(theme.text_primary)
                                        .child(server_name),
                                ),
                        )
                        .child(Badge::new(format!("Role: {role_lbl}")).tone(Tone::Accent).variant(BadgeVariant::Soft)),
                )
                .when(!server_id.is_empty(), |d| {
                    d.child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(11.))
                            .text_color(theme.text_muted)
                            .child(format!("Verified Ed25519 Server ID: {server_id}")),
                    )
                })
                .child(
                    div()
                        .text_size(px(13.))
                        .text_color(theme.text_secondary)
                        .child(if !valid {
                            "This invitation link is invalid, expired, or has already been claimed.".to_string()
                        } else if !note_lbl.is_empty() {
                            format!("You've been invited to join this Drive — {note_lbl}")
                        } else {
                            "Zero-email invite: pick a username and password to create your local Drive account.".to_string()
                        }),
                )
                .when(valid, |d| {
                    let c = code_owned.clone();
                    d.child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(10.))
                            .child(
                                Input::new("inv-user", app.invite_user_input.downgrade())
                                    .placeholder("Username (e.g. alex)"),
                            )
                            .child(
                                Input::new("inv-name", app.invite_name_input.downgrade())
                                    .placeholder("Display name (optional)"),
                            )
                            .child(
                                Input::new("inv-pw", app.invite_pw_input.downgrade())
                                    .placeholder("Password (min 8 characters)")
                                            .password(!app.show_login_pw, cx.listener(|this, _, _, cx| { this.show_login_pw = !this.show_login_pw; cx.notify(); })),
                            )
                            .child(
                                Button::new("inv-submit", if app.invite_submitting { "Creating account..." } else { "Create Account & Sign In" })
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Md)
                                    .disabled(app.invite_submitting)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.submit_accept_invite_action(c.clone(), cx);
                                    })),
                            ),
                    )
                })
                .child(
                    div()
                        .pt(px(6.))
                        .flex()
                        .items_center()
                        .justify_between()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child(format!("Invite code: {}", code))
                        .child(
                            Button::new("inv-go-login", "Already have an account?")
                                .variant(ButtonVariant::Ghost)
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.navigate(crate::router::Route::Drive { folder_id: None }, cx);
                                })),
                        ),
                ),
        );

    let _ = window;
    div()
        .size_full()
        .flex()
        .items_center()
        .justify_center()
        .bg(theme.bg_canvas)
        .p(px(24.))
        .child(card)
}
