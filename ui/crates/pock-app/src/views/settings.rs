use gpui::{prelude::*, *};
use pock_api::short_time;
use pock_ui::*;

use crate::{
    router::{Route, SettingsTab},
    views, PockApp,
};

pub fn render(
    app: &mut PockApp,
    active_tab: SettingsTab,
    window: &mut Window,
    cx: &mut Context<PockApp>,
) -> Div {
    let theme = cx.theme().clone();
    let is_phone = f32::from(window.viewport_size().width) < 600.;
    let is_admin = app
        .me
        .as_ref()
        .map(|m| m.user.is_admin())
        .unwrap_or(false);
    let tabs = SettingsTab::tabs(is_admin);
    let tab_bar = div()
        .flex()
        .flex_wrap()
        .items_center()
        .gap(px(if is_phone { 5. } else { 6. }))
        .pb(px(if is_phone { 10. } else { 14. }))
        .border_b_1()
        .border_color(theme.border_subtle)
        .children(tabs.iter().enumerate().map(|(idx, &tab)| {
            let active = tab == active_tab;
            div()
                .id(("settings-tab-pill", idx))
                .flex()
                .items_center()
                .gap(px(if is_phone { 5. } else { 7. }))
                .px(px(if is_phone { 9. } else { 12. }))
                .py(px(if is_phone { 6. } else { 7. }))
                .rounded(theme.radii.md)
                .cursor_pointer()
                .whitespace_nowrap()
                .border_1()
                .border_color(if active {
                    theme.accent_border
                } else {
                    gpui::transparent_black()
                })
                .bg(if active {
                    theme.accent_surface
                } else if is_phone {
                    theme.bg_surface
                } else {
                    gpui::transparent_black()
                })
                .text_size(px(if is_phone { 12. } else { 13. }))
                .font_weight(if active {
                    FontWeight::SEMIBOLD
                } else {
                    FontWeight::MEDIUM
                })
                .text_color(if active {
                    theme.text_primary
                } else {
                    theme.text_secondary
                })
                .hover(|s| {
                    if active {
                        s
                    } else {
                        s.bg(theme.bg_surface_hover).text_color(theme.text_primary)
                    }
                })
                .on_click(cx.listener(move |this, _, _, cx| {
                    this.settings_tab_anim.set_target(idx as f32, cx);
                    this.navigate(Route::Settings { tab }, cx);
                }))
                .child(icon(
                    tab.icon(),
                    if is_phone { 13. } else { 14. },
                    if active { theme.accent } else { theme.text_muted },
                ))
                .child(tab.label())
        }));

    let header = div()
        .flex()
        .flex_col()
        .gap(px(if is_phone { 10. } else { 14. }))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(4.))
                .child(
                    div()
                        .text_size(if is_phone { px(20.) } else { theme.ty.display })
                        .font_weight(FontWeight::BOLD)
                        .text_color(theme.text_primary)
                        .child("Settings"),
                )
                .when(!is_phone, |d| {
                    d.child(
                        div()
                            .text_size(theme.ty.body)
                            .text_color(theme.text_secondary)
                            .child("Manage your account, appearance, disk mounts, federation, personal tokens, and workspace administration."),
                    )
                }),
        )
        .child(tab_bar);

    let body = match active_tab {
        SettingsTab::Account => render_account(app, cx),
        SettingsTab::Appearance => views::appearance::render(app, cx),
        SettingsTab::Extensions => render_extensions(app, cx),
        SettingsTab::Plugins => views::plugins::render(app, window, cx),
        SettingsTab::Federation => views::federation::render(app, window, cx),
        SettingsTab::Mounts => views::mounts::render(app, window, cx),
        SettingsTab::Storage => views::storage::render(app, window, cx),
        SettingsTab::Tokens => views::tokens::render(app, window, cx),
        SettingsTab::Admin => views::admin::render(app, window, cx),
        SettingsTab::Workers => views::workers::render(app, window, cx),
    };

    div()
        .flex()
        .flex_col()
        .gap(px(22.))
        .child(header)
        .child(body)
}

fn render_account(app: &mut PockApp, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let Some(me) = &app.me else {
        return div();
    };
    let u = &me.user;
    let display_name = u.display_name().to_string();
    let username = u.username.clone().unwrap_or_else(|| "—".into());
    let caps: Vec<(&'static str, bool)> = vec![
        ("Public links", u.capabilities.public_links),
        ("Upload links", u.capabilities.upload_links),
        ("API & WebDAV", u.capabilities.api_access),
        ("Webhooks", u.capabilities.webhooks),
        ("Desktop mount", u.capabilities.mount),
        ("Transforms", u.capabilities.manage_transforms),
    ];

    let profile_card = Card::new()
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(14.))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(14.))
                        .child(Avatar::new(display_name.clone()).size(AvatarSize::Lg))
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
                                                .text_size(theme.ty.heading)
                                                .font_weight(FontWeight::BOLD)
                                                .text_color(theme.text_primary)
                                                .child(display_name),
                                        )
                                        .child(Badge::new(u.base_role.clone()).tone(Tone::Accent)),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(12.))
                                        .text_color(theme.text_muted)
                                        .child(format!("@{username} · {}", u.email)),
                                ),
                        ),
                )
                .child(
                    Button::new("acct-signout", "Sign out")
                        .variant(ButtonVariant::Secondary)
                        .size(ButtonSize::Sm)
                        .on_click(cx.listener(|this, _, _, cx| this.sign_out(cx))),
                ),
        )
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(8.))
                .pt(px(12.))
                .border_t_1()
                .border_color(theme.border_subtle)
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child("Account capabilities"),
                )
                .child(div().flex().flex_wrap().gap(px(8.)).children(
                    caps.into_iter().map(|(label, enabled)| {
                        Badge::new(label)
                            .tone(if enabled { Tone::Success } else { Tone::Neutral })
                            .dot(enabled)
                    }),
                )),
        );

    let password_card = Card::new()
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(3.))
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Change password"),
                )
                .child(
                    div()
                        .text_size(theme.ty.sm)
                        .text_color(theme.text_secondary)
                        .child("Update your local Argon2id sign-in password. Use Tab to move between fields."),
                ),
        )
        .when_some(app.pw_error.clone(), |d, err| {
            d.child(Banner::new("Password update failed").body(err).tone(Tone::Danger))
        })
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(12.))
                .max_w(px(440.))
                .child(field_group(
                    "Current password",
                    Input::new("pw-cur", app.pw_cur_input.downgrade())
                        .placeholder("Current password")
                        .leading_icon(IconName::Lock),
                    &theme,
                ))
                .child(field_group(
                    "New password",
                    Input::new("pw-new", app.pw_new_input.downgrade())
                        .placeholder("At least 8 characters")
                        .leading_icon(IconName::Lock),
                    &theme,
                ))
                .child(field_group(
                    "Confirm new password",
                    Input::new("pw-cfm", app.pw_confirm_input.downgrade())
                        .placeholder("Repeat new password")
                        .leading_icon(IconName::Lock),
                    &theme,
                ))
                .child(
                    div().pt(px(4.)).child(
                        Button::new(
                            "pw-save-btn",
                            if app.pw_busy {
                                "Updating..."
                            } else {
                                "Update password"
                            },
                        )
                        .variant(ButtonVariant::Primary)
                        .size(ButtonSize::Sm)
                        .loading(app.pw_busy, 0.35)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.submit_change_password(cx);
                        })),
                    ),
                ),
        );

    let devices_card = Card::new()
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
                        .child(format!("Linked devices ({})", app.devices.len())),
                )
                .child(
                    Button::new("dev-refresh", "Refresh")
                        .variant(ButtonVariant::Ghost)
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::RefreshCw)
                        .on_click(cx.listener(|this, _, _, cx| this.fetch_devices(cx))),
                ),
        )
        .when(app.devices.is_empty(), |d| {
            d.child(
                div()
                    .font_family(theme.font_mono)
                    .text_size(px(12.))
                    .text_color(theme.text_muted)
                    .child("No desktop mount devices linked yet. Pair one from the native client or WebDAV."),
            )
        })
        .children(app.devices.iter().enumerate().map(|(i, dev)| {
            let did = dev.id.clone();
            div()
                .id(("dev-row", i))
                .flex()
                .items_center()
                .justify_between()
                .py(px(8.))
                .when(i > 0, |d| d.border_t_1().border_color(theme.border_subtle))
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
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(if dev.machine.is_empty() {
                                            dev.client.clone()
                                        } else {
                                            dev.machine.clone()
                                        }),
                                )
                                .child(Badge::new(dev.state.clone()).tone(Tone::Accent)),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.))
                                .text_color(theme.text_muted)
                                .child(format!(
                                    "{} · linked {}",
                                    dev.platform.as_deref().unwrap_or("desktop"),
                                    short_time(&dev.created_at)
                                )),
                        ),
                )
                .child(
                    Button::new(("dev-rev", i), "Revoke")
                        .variant(ButtonVariant::Danger)
                        .size(ButtonSize::Xs)
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.revoke_device(did.clone(), cx);
                        })),
                )
                .into_any_element()
        }));

    let is_admin = u.is_admin();
    let is_desktop = cfg!(not(target_family = "wasm"));
    let srv_ver = app
        .server_update
        .as_ref()
        .map(|s| s.current_version.clone())
        .or_else(|| app.config.as_ref().map(|c| c.version.clone()).filter(|v| !v.is_empty()))
        .unwrap_or_else(|| "0.4.0".into());
    let srv_auto = app
        .server_update
        .as_ref()
        .map(|s| s.auto_update)
        .or_else(|| app.config.as_ref().map(|c| c.auto_update))
        .unwrap_or(false);
    let srv_avail = app.server_update.as_ref().map(|s| s.update_available).unwrap_or(false);
    let srv_latest = app
        .server_update
        .as_ref()
        .map(|s| s.latest_version.clone())
        .unwrap_or_else(|| srv_ver.clone());
    let srv_platform = app
        .server_update
        .as_ref()
        .map(|s| s.platform.clone())
        .unwrap_or_default();

    let desk_ver = crate::updater::normalize_version(crate::updater::APP_VERSION);
    let desk_avail = app.desktop_update.as_ref().map(|d| d.update_available).unwrap_or(false);
    let desk_latest = app
        .desktop_update
        .as_ref()
        .map(|d| d.latest_version.clone())
        .unwrap_or_else(|| desk_ver.clone());

    let updates_card = Card::new()
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(10.))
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
                                .child("Software & Updates"),
                        )
                        .child(
                            div()
                                .text_size(theme.ty.sm)
                                .text_color(theme.text_secondary)
                                .child("Verify release versions and apply signed SHA-256 updates for desktop and server."),
                        ),
                )
                .child(
                    Button::new(
                        "upd-check-btn",
                        if app.server_update_busy || app.desktop_update_busy {
                            "Checking..."
                        } else {
                            "Check for updates"
                        },
                    )
                    .variant(ButtonVariant::Secondary)
                    .size(ButtonSize::Xs)
                    .leading_icon(IconName::RefreshCw)
                    .on_click(cx.listener(|this, _, _, cx| this.check_updates(true, cx))),
                ),
        )
        .when(is_desktop, |d| {
            d.child(
                div()
                    .flex()
                    .flex_wrap()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .pt(px(10.))
                    .border_t_1()
                    .border_color(theme.border_subtle)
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
                                            .text_size(theme.ty.sm)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child("Desktop App"),
                                    )
                                    .child(Badge::new(format!("v{desk_ver}")).tone(Tone::Neutral))
                                    .child(if desk_avail {
                                        Badge::new(format!("v{desk_latest} available")).tone(Tone::Accent)
                                    } else if app.desktop_update.is_some() {
                                        Badge::new("Up to date").tone(Tone::Success)
                                    } else {
                                        Badge::new("Not checked").tone(Tone::Neutral)
                                    }),
                            )
                            .when_some(app.desktop_update_msg.clone(), |col, msg| {
                                col.child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child(msg),
                                )
                            }),
                    )
                    .when(desk_avail, |row| {
                        row.child(
                            Button::new(
                                "upd-desk-apply",
                                if app.desktop_update_busy {
                                    "Updating..."
                                } else {
                                    "Update & Restart"
                                },
                            )
                            .variant(ButtonVariant::Primary)
                            .size(ButtonSize::Xs)
                            .on_click(cx.listener(|this, _, _, cx| this.apply_desktop_update(cx))),
                        )
                    }),
            )
        })
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(10.))
                .pt(px(10.))
                .border_t_1()
                .border_color(theme.border_subtle)
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(3.))
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child("Drive Server"),
                                )
                                .child(Badge::new(format!("v{srv_ver}")).tone(Tone::Neutral))
                                .child(if srv_avail {
                                    Badge::new(format!("v{srv_latest} available")).tone(Tone::Accent)
                                } else if app.server_update.is_some() {
                                    Badge::new("Up to date").tone(Tone::Success)
                                } else {
                                    Badge::new(if srv_auto { "Auto-update on" } else { "Manual" }).tone(Tone::Neutral)
                                })
                                .when(!srv_platform.is_empty(), |r| {
                                    r.child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_muted)
                                            .child(srv_platform.clone()),
                                    )
                                }),
                        )
                        .when_some(app.server_update_msg.clone(), |col, msg| {
                            col.child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(theme.text_muted)
                                    .child(msg),
                            )
                        }),
                )
                .when(is_admin && srv_avail, |row| {
                    row.child(
                        Button::new(
                            "upd-srv-apply",
                            if app.server_update_busy {
                                "Updating..."
                            } else {
                                "Update Server"
                            },
                        )
                        .variant(ButtonVariant::Primary)
                        .size(ButtonSize::Xs)
                        .on_click(cx.listener(|this, _, _, cx| this.apply_server_update(cx))),
                    )
                }),
        )
        .when(is_admin, |card| {
            let cur_auto = srv_auto;
            let cur_channel = app
                .server_update
                .as_ref()
                .map(|s| s.channel.clone())
                .filter(|c| !c.is_empty())
                .unwrap_or_else(|| "stable".into());
            let cur_idle = app
                .server_update
                .as_ref()
                .map(|s| s.wait_for_idle)
                .unwrap_or(true);
            let phase = app
                .server_update
                .as_ref()
                .map(|s| s.phase.clone())
                .unwrap_or_else(|| "idle".into());
            let busy_reason = app
                .server_update
                .as_ref()
                .map(|s| s.busy_reason.clone())
                .unwrap_or_default();
            let staged_ver = app
                .server_update
                .as_ref()
                .map(|s| s.staged_version.clone())
                .unwrap_or_default();
            let ch_for_auto = cur_channel.clone();
            let ch_for_idle = cur_channel.clone();

            let status_line = match phase.as_str() {
                "downloading" => "Downloading & SHA-256 verifying new release in background…".to_string(),
                "staged_waiting_idle" => {
                    if busy_reason.is_empty() {
                        format!("Staged {staged_ver} — verifying 5s quiet window before sub-second swap…")
                    } else {
                        format!("Staged {staged_ver} — waiting for idle ({busy_reason})…")
                    }
                }
                "applying" | "restarting" => format!("Applying {staged_ver} & restarting cleanly…"),
                _ => {
                    if cur_auto {
                        format!(
                            "Smart Auto-Update active · polling GitHub ({cur_channel}) with zero-quota ETag checks{}",
                            if cur_idle { " · waits until all uploads/jobs finish" } else { "" }
                        )
                    } else {
                        "Enable Smart Auto-Update to pre-stage verified GitHub Releases and swap cleanly when idle.".to_string()
                    }
                }
            };

            card.child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(10.))
                    .pt(px(12.))
                    .border_t_1()
                    .border_color(theme.border_subtle)
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .justify_between()
                            .gap(px(10.))
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .child(
                                        div()
                                            .text_size(theme.ty.sm)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child("Smart Auto-Update"),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_muted)
                                            .child(status_line),
                                    ),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_wrap()
                                    .items_center()
                                    .gap(px(6.))
                                    .child(
                                        Button::new(
                                            "upd-auto-toggle",
                                            if cur_auto { "Auto-Update: On" } else { "Auto-Update: Off" },
                                        )
                                        .variant(if cur_auto { ButtonVariant::Primary } else { ButtonVariant::Secondary })
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.save_server_update_config(!cur_auto, ch_for_auto.clone(), cur_idle, cx);
                                        })),
                                    )
                                    .child(
                                        Button::new("upd-ch-stable", "Stable")
                                            .variant(if cur_channel != "nightly" { ButtonVariant::Secondary } else { ButtonVariant::Ghost })
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.save_server_update_config(cur_auto, "stable".into(), cur_idle, cx);
                                            })),
                                    )
                                    .child(
                                        Button::new("upd-ch-nightly", "Nightly (main)")
                                            .variant(if cur_channel == "nightly" { ButtonVariant::Secondary } else { ButtonVariant::Ghost })
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.save_server_update_config(cur_auto, "nightly".into(), cur_idle, cx);
                                            })),
                                    )
                                    .child(
                                        Button::new(
                                            "upd-idle-toggle",
                                            if cur_idle { "Wait for idle: On" } else { "Wait for idle: Off" },
                                        )
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.save_server_update_config(cur_auto, ch_for_idle.clone(), !cur_idle, cx);
                                        })),
                                    ),
                            ),
                    ),
            )
        });

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(profile_card)
        .child(updates_card)
        .child(password_card)
        .child(devices_card)
}

fn field_group(label: &'static str, input: Input, theme: &Theme) -> Div {
    div()
        .flex()
        .flex_col()
        .gap(px(5.))
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.5))
                .text_color(theme.text_secondary)
                .child(label),
        )
        .child(input)
}


fn render_extensions(app: &mut PockApp, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    if app.extensions_overview.is_none() && !app.extensions_loading {
        app.fetch_extensions_overview(cx);
    }
    if app.ext_queue.is_none() && !app.extensions_loading {
        app.fetch_extension_queue(cx);
    }

    let server_disabled = app
        .config
        .as_ref()
        .map(|c| c.viewers_disabled.clone())
        .unwrap_or_default();
    let user_disabled = app.disabled_viewers.clone();
    let overview = app.extensions_overview.clone();

    // Top ML Provider Health & Re-embed v2 Control Card
    let backend_bar = if let Some(ref ov) = overview {
        let b = &ov.backends;
        let pills = [
            ("ML Sidecar (Whisper/OCR/SigLIP2/Faces)", b.ml_server_ok),
            ("EmbeddingGemma 2", b.gemma_ok),
            ("Qwen3-VL (Ollama)", b.ollama_ok),
            ("Shazam Audio ID", b.shazam_ok),
            ("FFmpeg Probe/LUFS", b.ffmpeg_ok),
        ];
        let is_admin = app.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false);
        Card::new()
            .elevation(Elevation::Flat)
            .padding(px(18.))
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(12.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_between()
                            .flex_wrap()
                            .gap(px(10.))
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .child(
                                        div()
                                            .font_family(theme.font_display)
                                            .text_size(px(15.))
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child("Extension Providers & Embedding v2 Engine"),
                                    )
                                    .child(
                                        div()
                                            .text_size(theme.ty.sm)
                                            .text_color(theme.text_secondary)
                                            .child(format!(
                                                "{} detected people clusters · {} identified music tracks · multi-space visual + semantic vectors",
                                                ov.entities_count, ov.music_tracks_count
                                            )),
                                    ),
                            )
                            .when(is_admin, |d| {
                                d.child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(8.))
                                        .child(
                                            Button::new("ext-run-enrich", "Enrich New Media")
                                                .variant(ButtonVariant::Soft)
                                                .size(ButtonSize::Sm)
                                                .leading_icon(IconName::Sparkles)
                                                .on_click(cx.listener(|this, _, _, cx| {
                                                    this.start_extension_run(
                                                        pock_api::StartEnrichmentRunIn {
                                                            extension_id: Some("pock.video".into()),
                                                            force: false,
                                                            limit: Some(25),
                                                            ..Default::default()
                                                        },
                                                        cx,
                                                    );
                                                })),
                                        )
                                        .child(
                                            Button::new("ext-run-reembed", "Re-embed v2 (Gemma 2)")
                                                .variant(ButtonVariant::Primary)
                                                .size(ButtonSize::Sm)
                                                .leading_icon(IconName::RefreshCw)
                                                .on_click(cx.listener(|this, _, _, cx| {
                                                    this.start_extension_run(
                                                        pock_api::StartEnrichmentRunIn {
                                                            spaces: vec!["text_semantic".into()],
                                                            force: true,
                                                            limit: Some(50),
                                                            ..Default::default()
                                                        },
                                                        cx,
                                                    );
                                                })),
                                        ),
                                )
                            }),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .gap(px(6.))
                            .children(pills.into_iter().map(|(lbl, ok)| {
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(5.))
                                    .px(px(9.))
                                    .py(px(3.5))
                                    .rounded(theme.radii.pill)
                                    .bg(theme.bg_inset)
                                    .border_1()
                                    .border_color(if ok { theme.accent_border } else { theme.border_subtle })
                                    .text_size(px(11.))
                                    .text_color(if ok { theme.text_primary } else { theme.text_muted })
                                    .child(div().size(px(7.)).rounded_full().bg(if ok { theme.accent } else { theme.text_muted }))
                                    .child(lbl)
                            })),
                    )
                    .when(!ov.runs.is_empty(), |d| {
                        d.child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(5.))
                                .pt(px(4.))
                                .children(ov.runs.iter().take(3).map(|run| {
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .gap(px(10.))
                                        .px(px(10.))
                                        .py(px(6.))
                                        .rounded(theme.radii.sm)
                                        .bg(theme.bg_inset)
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .child(format!("{} · {} ({}/{})", run.scope_label, run.status, run.done, run.total))
                                        .child(
                                            div()
                                                .text_color(theme.text_muted)
                                                .child(run.message.clone()),
                                        )
                                })),
                        )
                    }),
            )
            .into_any_element()
    } else {
        Skeleton::new(relative(1.0), px(92.), 0.45).into_any_element()
    };

    let mut cards: Vec<AnyElement> = Vec::new();
    for (i, ext) in app.viewer_registry.all().into_iter().enumerate() {
        let m = ext.manifest();
        let surf = ext.surface_kind();
        let is_fallback = m.id == "pock.info";
        let admin_off = !is_fallback && server_disabled.iter().any(|d| d == m.id);
        let user_off = !is_fallback && user_disabled.iter().any(|d| d == m.id);
        let enabled = !admin_off && !user_off;
        let ext_id = m.id.to_string();

        let backend_def = overview
            .as_ref()
            .and_then(|ov| ov.extensions.iter().find(|e| e.id == m.id))
            .cloned();

        let formats_summary = if m.match_rule.wildcard {
            "* (universal fallback)".to_string()
        } else {
            let exts: Vec<String> = m.match_rule.extensions.iter().take(10).map(|e| format!(".{e}")).collect();
            let mut s = exts.join("  ");
            if m.match_rule.extensions.len() > 10 {
                s.push_str(&format!("  +{} more", m.match_rule.extensions.len() - 10));
            }
            s
        };

        let is_admin = app.me.as_ref().map(|u| u.user.is_admin()).unwrap_or(false);

        cards.push(
            Card::new()
                .elevation(Elevation::Flat)
                .padding(px(18.))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(12.))
                        .child(
                            div()
                                .flex()
                                .items_start()
                                .justify_between()
                                .gap(px(16.))
                                .child(
                                    div()
                                        .flex()
                                        .items_start()
                                        .gap(px(14.))
                                        .flex_1()
                                        .min_w_0()
                                        .child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .justify_center()
                                                .size(px(40.))
                                                .rounded(theme.radii.md)
                                                .bg(if enabled { theme.accent_surface } else { theme.bg_inset })
                                                .border_1()
                                                .border_color(if enabled { theme.accent_border } else { theme.border_subtle })
                                                .flex_none()
                                                .child(icon(m.icon, 18., if enabled { theme.accent } else { theme.text_muted })),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_col()
                                                .gap(px(5.))
                                                .flex_1()
                                                .min_w_0()
                                                .child(
                                                    div()
                                                        .flex()
                                                        .items_center()
                                                        .flex_wrap()
                                                        .gap(px(6.))
                                                        .child(
                                                            div()
                                                                .text_size(px(14.5))
                                                                .font_weight(FontWeight::SEMIBOLD)
                                                                .text_color(theme.text_primary)
                                                                .child(m.name),
                                                        )
                                                        .child(Badge::new(m.id).variant(BadgeVariant::Outline))
                                                        .child(
                                                            Badge::new(surf.label())
                                                                .tone(if surf == crate::viewers::ViewerSurfaceKind::GpuiOnly { Tone::Accent } else { Tone::Info })
                                                                .variant(BadgeVariant::Soft),
                                                        )
                                                        .when_some(backend_def.as_ref(), |d, bd| {
                                                            d.children(bd.capabilities.iter().map(|cap| {
                                                                let tone = match cap.as_str() {
                                                                    "embedding" => Tone::Accent,
                                                                    "metadata" => Tone::Info,
                                                                    _ => Tone::Neutral,
                                                                };
                                                                Badge::new(cap.clone()).tone(tone).variant(BadgeVariant::Soft)
                                                            }))
                                                            .when(bd.enriched_count > 0, |x| {
                                                                x.child(
                                                                    Badge::new(format!("{} indexed", bd.enriched_count))
                                                                        .tone(Tone::Accent)
                                                                        .variant(BadgeVariant::Outline),
                                                                )
                                                            })
                                                        })
                                                        .when(admin_off, |d| {
                                                            d.child(Badge::new("Disabled by server").tone(Tone::Danger).variant(BadgeVariant::Soft))
                                                        }),
                                                )
                                                .child(
                                                    div()
                                                        .text_size(theme.ty.sm)
                                                        .text_color(theme.text_secondary)
                                                        .child(
                                                            backend_def
                                                                .as_ref()
                                                                .map(|bd| bd.description.clone())
                                                                .unwrap_or_else(|| m.description.to_string()),
                                                        ),
                                                )
                                                .child(
                                                    div()
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(11.5))
                                                        .text_color(theme.text_muted)
                                                        .child(format!("Matches: {formats_summary}  ·  by {}", m.author)),
                                                ),
                                        ),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(8.))
                                        .flex_none()
                                        .when(is_fallback, |d| {
                                            d.child(Badge::new("Required").tone(Tone::Accent).variant(BadgeVariant::Soft))
                                        })
                                        .when(!is_fallback && !admin_off, |d| {
                                            d.child(
                                                Switch::new(("ext-toggle", i), if enabled { 1. } else { 0. }).on_toggle(
                                                    cx.listener(move |this, _, _, cx| {
                                                        this.toggle_viewer_extension(&ext_id, cx);
                                                    }),
                                                ),
                                            )
                                        }),
                                ),
                        )
                        .when_some(backend_def, |d, bd| {
                            if bd.stages.is_empty() {
                                return d;
                            }
                            let eid_st = bd.id.clone();
                            d.child(
                                div()
                                    .flex()
                                    .flex_wrap()
                                    .items_center()
                                    .gap(px(6.))
                                    .pt(px(4.))
                                    .children(bd.stages.into_iter().enumerate().map(|(si, st)| {
                                        let eid_c = eid_st.clone();
                                        let sid_c = st.id.clone();
                                        let next_en = !st.enabled;
                                        div()
                                            .id(("ext-st", i * 32 + si))
                                            .flex()
                                            .items_center()
                                            .gap(px(5.))
                                            .px(px(8.5))
                                            .py(px(3.5))
                                            .rounded(theme.radii.pill)
                                            .bg(if st.enabled { theme.accent_soft } else { theme.bg_inset })
                                            .border_1()
                                            .border_color(if st.enabled { theme.accent_border } else { theme.border_subtle })
                                            .text_size(px(11.))
                                            .text_color(if st.enabled { theme.text_primary } else { theme.text_muted })
                                            .when(is_admin, |el| {
                                                el.cursor_pointer().on_click(cx.listener(move |this, _, _, cx| {
                                                    this.toggle_extension_stage(eid_c.clone(), sid_c.clone(), next_en, cx);
                                                }))
                                            })
                                            .child(div().size(px(6.)).rounded_full().bg(if st.enabled { theme.accent } else { theme.text_muted }))
                                            .child(st.label)
                                            .child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(9.5))
                                                    .text_color(theme.text_muted)
                                                    .child(st.provider),
                                            )
                                    })),
                            )
                        }),
                )
                .into_any_element(),
        );
    }

    div()
        .flex()
        .flex_col()
        .gap(px(14.))
        .child(backend_bar)
        .when_some(app.ext_queue.clone(), |d, q| {
            let is_admin = app.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false);
            let en = q.auto_index_enabled;
            d.child(
                Card::new()
                    .elevation(Elevation::Flat)
                    .padding(px(16.))
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(10.))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .flex_wrap()
                                    .gap(px(8.))
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(8.))
                                            .child(icon(IconName::Activity, 14., theme.accent))
                                            .child(
                                                div()
                                                    .font_family(theme.font_display)
                                                    .text_size(px(14.))
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(theme.text_primary)
                                                    .child("Auto-Indexing Worker Pipeline"),
                                            )
                                            .child(Badge::new(if en { "Auto-Index ON" } else { "Auto-Index PAUSED" }).tone(if en { Tone::Accent } else { Tone::Neutral }).variant(BadgeVariant::Soft))
                                            .when(q.running_now, |dd| dd.child(Badge::new("Processing batch...").tone(Tone::Info).variant(BadgeVariant::Outline))),
                                    )
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(6.))
                                            .when(is_admin, |dd| {
                                                dd.child(
                                                    Button::new("ext-toggle-auto", if en { "Pause Auto-Index" } else { "Enable Auto-Index" })
                                                        .variant(ButtonVariant::Soft)
                                                        .size(ButtonSize::Xs)
                                                        .on_click(cx.listener(move |this, _, _, cx| {
                                                            this.toggle_auto_index_action(!en, cx);
                                                        })),
                                                )
                                            })
                                            .child(
                                                Button::new("ext-refresh-q", "Refresh Queue")
                                                    .variant(ButtonVariant::Ghost)
                                                    .size(ButtonSize::Xs)
                                                    .on_click(cx.listener(|this, _, _, cx| {
                                                        this.fetch_extension_queue(cx);
                                                    })),
                                            ),
                                    ),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .flex_wrap()
                                    .gap(px(12.))
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.5))
                                    .text_color(theme.text_secondary)
                                    .child(format!("Host files: {}", q.total_host_files))
                                    .child(format!("Gemma 2: {}", q.indexed_gemma))
                                    .child(format!("SigLIP2: {}", q.indexed_siglip))
                                    .child(format!("Enriched: {}", q.indexed_metadata))
                                    .child(format!("Pending: {}", q.pending_enrichment)),
                            ),
                    ),
            )
        })
        .children(cards)
}
