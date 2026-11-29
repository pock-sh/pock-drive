use gpui::{prelude::*, *};
use pock_ui::*;

use crate::PockApp;

pub fn render(app: &mut PockApp, _window: &mut Window, cx: &mut Context<PockApp>) -> Stateful<Div> {
    let theme = cx.theme().clone();
    let cfg = app.config.clone().unwrap_or_default();
    let brand = cfg.brand_name().to_string();
    let mode = cfg.auth_mode.as_str();

    let dot_col = with_alpha(theme.text_muted, if theme.is_dark { 0.16 } else { 0.20 });
    let bg_grid = canvas(
        |bounds, _, _| bounds,
        move |bounds, _, window, _| {
            let bx = f32::from(bounds.origin.x);
            let by = f32::from(bounds.origin.y);
            let bw = f32::from(bounds.size.width).max(1.);
            let bh = f32::from(bounds.size.height).max(1.);
            let step = 28.0_f32;
            for r in 1..((bh / step) as i32) {
                for c in 1..((bw / step) as i32) {
                    window.paint_quad(
                        PaintQuad::new(Bounds::new(
                            point(px(bx + c as f32 * step), px(by + r as f32 * step)),
                            size(px(1.5), px(1.5)),
                        ))
                        .background(dot_col),
                    );
                }
            }
        },
    )
    .size_full();

    let card_body: Div = if mode == "dev" {
        div()
            .flex()
            .flex_col()
            .gap(px(10.))
            .child(
                div()
                    .text_size(theme.ty.sm)
                    .text_color(theme.text_secondary)
                    .child("Development mode active. Choose an account to enter the workspace:"),
            )
            .when(app.dev_users.is_empty(), |d| {
                d.child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(12.))
                        .text_color(theme.text_muted)
                        .child("Loading dev accounts..."),
                )
            })
            .children(app.dev_users.iter().enumerate().map(|(i, u)| {
                let uid = u.id.clone();
                let name = u.display_name().to_string();
                let sub = format!("{} · {}", u.email, u.base_role);
                div()
                    .id(("dev-u", i))
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(12.))
                    .px(px(14.))
                    .py(px(11.))
                    .rounded(theme.radii.md)
                    .rounded_smoothing_ios()
                    .bg(theme.bg_inset)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .cursor_pointer()
                    .hover(|st| {
                        st.bg(theme.bg_surface_hover)
                            .border_color(theme.accent)
                    })
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.submit_dev_login(uid.clone(), cx);
                    }))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(10.))
                            .child(Avatar::new(name.clone()).size(AvatarSize::Sm))
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .child(
                                        div()
                                            .text_size(theme.ty.body)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child(name),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.5))
                                            .text_color(theme.text_muted)
                                            .child(sub),
                                    ),
                            ),
                    )
                    .child(icon(IconName::ChevronRight, 14., theme.text_muted))
            }))
    } else if mode == "oidc" {
        div()
            .flex()
            .flex_col()
            .gap(px(14.))
            .child(
                div()
                    .text_size(theme.ty.body)
                    .text_color(theme.text_secondary)
                    .child("Authenticate with your organization identity provider to continue."),
            )
            .child(
                Button::new("oidc-go", "Continue with Single Sign-On")
                    .variant(ButtonVariant::Primary)
                    .size(ButtonSize::Lg)
                    .leading_icon(IconName::Lock)
                    .on_click(cx.listener(|this, _, _, cx| {
                        if crate::disk_mount::is_native_desktop() {
                            this.passkey_login_action(cx);
                        } else {
                            crate::browser_bridge::redirect_to("/auth/login");
                        }
                    })),
            )
    } else {
        // Local Argon2id username/email + password form + native in-app Touch ID on macOS
        let is_desktop = crate::disk_mount::is_native_desktop();
        let saved_touch_id = if is_desktop {
            crate::touch_id::has_saved_touch_id()
        } else {
            None
        };
        let has_touch_id = saved_touch_id.is_some();
        div()
            .flex()
            .flex_col()
            .gap(px(14.))
            .when_some(saved_touch_id, |d, meta| {
                d.child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(8.))
                        .p(px(12.))
                        .rounded(theme.radii.md)
                        .rounded_smoothing_ios()
                        .bg(with_alpha(theme.accent, 0.08))
                        .border_1()
                        .border_color(with_alpha(theme.accent, 0.30))
                        .child(
                            Button::new(
                                "login-touchid-native",
                                if app.passkey_busy {
                                    "Waiting for Touch ID..."
                                } else {
                                    "Unlock with Touch ID"
                                },
                            )
                            .variant(ButtonVariant::Primary)
                            .size(ButtonSize::Lg)
                            .leading_icon(IconName::Lock)
                            .loading(app.passkey_busy, 0.)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.unlock_native_touch_id_action(cx);
                            })),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(10.5))
                                .text_color(theme.text_muted)
                                .text_center()
                                .child(format!("{} · In-app macOS Touch ID (no browser)", meta.user_label)),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(10.))
                        .child(div().flex_1().h(px(1.)).bg(theme.border_subtle))
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(10.))
                                .text_color(theme.text_muted)
                                .child("OR SIGN IN MANUALLY"),
                        )
                        .child(div().flex_1().h(px(1.)).bg(theme.border_subtle)),
                )
            })
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(6.))
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(11.5))
                            .text_color(theme.text_secondary)
                            .child("Username or email"),
                    )
                    .child(
                        Input::new("login-id", app.login_id_input.downgrade())
                            .placeholder("admin")
                            .leading_icon(IconName::User)
                            .size(InputSize::Lg),
                    ),
            )
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(6.))
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(11.5))
                            .text_color(theme.text_secondary)
                            .child("Password"),
                    )
                    .child(
                        Input::new("login-pw", app.login_pw_input.downgrade())
                            .placeholder("Enter password")
                            .leading_icon(IconName::Lock)
                            .size(InputSize::Lg)
                            .password(
                                !app.show_login_pw,
                                cx.listener(|this, _, _, cx| {
                                    this.show_login_pw = !this.show_login_pw;
                                    cx.notify();
                                }),
                            ),
                    ),
            )
            .child(
                Button::new(
                    "login-submit",
                    if app.auth_busy {
                        "Signing in..."
                    } else {
                        "Sign in"
                    },
                )
                .variant(ButtonVariant::Primary)
                .size(ButtonSize::Lg)
                .loading(app.auth_busy, 0.35)
                .on_click(cx.listener(|this, _, _, cx| {
                    this.submit_local_login(cx);
                })),
            )
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(10.))
                    .my(px(2.))
                    .child(div().flex_1().h(px(1.)).bg(theme.border_subtle))
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(10.5))
                            .text_color(theme.text_muted)
                            .child("OR"),
                    )
                    .child(div().flex_1().h(px(1.)).bg(theme.border_subtle)),
            )
            .child(
                Button::new(
                    "login-passkey",
                    if app.passkey_busy {
                        "Waiting for Touch ID / Passkey..."
                    } else if is_desktop {
                        "Browser Passkey (YubiKey / iCloud)"
                    } else {
                        "Sign in with Passkey (Touch ID / YubiKey)"
                    },
                )
                .variant(if has_touch_id { ButtonVariant::Ghost } else { ButtonVariant::Secondary })
                .size(if has_touch_id { ButtonSize::Md } else { ButtonSize::Lg })
                .leading_icon(IconName::Lock)
                .loading(app.passkey_busy, 0.)
                .on_click(cx.listener(|this, _, _, cx| {
                    this.passkey_login_action(cx);
                })),
            )
            .when(is_desktop && !has_touch_id, |d| {
                d.child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(10.5))
                        .text_color(theme.text_muted)
                        .text_center()
                        .child("Sign in once to enable instant in-app Touch ID (no browser)."),
                )
            })
            .when(app.auth_busy || app.passkey_busy, |d| {
                let is_pk = app.passkey_busy;
                d.child(
                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(8.))
                        .child(
                            div().flex_1().min_w_0().child(
                                ProcessingBanner::new(if is_pk {
                                    "Waiting for Touch ID / Passkey..."
                                } else {
                                    "Signing in & verifying credentials..."
                                })
                                .detail(if is_pk {
                                    "Complete Touch ID or Passkey verification to continue."
                                } else {
                                    "Deriving Argon2id session & loading workspace..."
                                }),
                            ),
                        )
                        .when(is_pk, |row| {
                            row.child(
                                Button::new("pk-cancel", "Cancel")
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.passkey_busy = false;
                                        cx.notify();
                                    })),
                            )
                        }),
                )
            })
    };

    div()
        .id("sign-in-scroll")
        .relative()
        .flex()
        .items_center()
        .justify_center()
        .size_full()
        .overflow_y_scroll()
        .p(px(14.))
        .bg(theme.bg_canvas)
        .child(div().absolute().inset_0().child(bg_grid))
        .child(
            div()
                .relative()
                .w(px(420.))
                .max_w(relative(0.96))
                .overflow_hidden()
                .p(px(22.))
                .flex()
                .flex_col()
                .gap(px(20.))
                .rounded(theme.radii.xl)
                .rounded_smoothing_ios()
                .bg(with_alpha(
                    theme.bg_surface,
                    if theme.is_dark { 0.94 } else { 0.98 },
                ))
                .backdrop_blur(px(20.))
                .border_1()
                .border_color(theme.border_strong)
                .shadow(theme.shadow_lg())
                .child(div().absolute().top_0().left_0().right_0().child(ProcessingBar::new(app.auth_busy || app.passkey_busy).height(3.)))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(12.))
                        .child(
                            brand_logo_accent(44., theme.accent)
                                .border_1()
                                .border_color(theme.border_strong),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(2.))
                                .child(
                                    div()
                                        .text_size(px(19.))
                                        .font_weight(FontWeight::BOLD)
                                        .text_color(theme.text_primary)
                                        .child(brand),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .text_color(theme.text_muted)
                                        .child(if crate::disk_mount::is_native_desktop() {
                                            "macOS Native · Touch ID & Passkey ready".to_string()
                                        } else if let Some(srv) = crate::browser_bridge::load_online_server() {
                                            format!("server: {}", srv.trim_start_matches("https://").trim_start_matches("http://"))
                                        } else {
                                            format!("auth: {mode} · gpui webgpu")
                                        }),
                                ),
                        ),
                )
                .when_some(app.auth_error.clone(), |d, err| {
                    d.child(Banner::new("Sign-in failed").body(err).tone(Tone::Danger))
                })
                .child(card_body)
                .when(!crate::disk_mount::is_native_desktop() && crate::browser_bridge::load_online_server().is_some(), |d| {
                    d.child(
                        div()
                            .pt(px(8.))
                            .border_t_1()
                            .border_color(theme.border_subtle)
                            .flex()
                            .justify_center()
                            .child(
                                Button::new("signin-switch-server", "Switch server")
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Sm)
                                    .on_click(cx.listener(|_, _, _, _| {
                                        crate::browser_bridge::clear_online_server();
                                        crate::browser_bridge::redirect_to("/app?choose=1");
                                    })),
                            ),
                    )
                })
                .when_some(
                    app.config.as_ref().and_then(|c| c.public_mounts.first().cloned()),
                    |d, first_mount| {
                    let label = format!("Browse /{first_mount} without signing in");
                    d.child(
                        div()
                            .pt(px(8.))
                            .border_t_1()
                            .border_color(theme.border_subtle)
                            .flex()
                            .justify_center()
                            .child(
                                Button::new("signin-browse-public", label)
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(IconName::Folder)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.navigate(
                                            crate::router::Route::PublicShare {
                                                token: first_mount.clone(),
                                            },
                                            cx,
                                        );
                                    })),
                            ),
                    )
                }),
        )
}
