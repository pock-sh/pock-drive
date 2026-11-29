use gpui::{prelude::*, *};
use pock_api::format_bytes;
use pock_ui::*;

use crate::PockApp;

pub fn render(app: &mut PockApp, window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let cobalt = hex(0x5AA2FF);
    let violet = hex(0xA78BFA);
    let amber = hex(0xFFA828);

    let Some(ov) = &app.admin_overview else {
        return div()
            .flex()
            .flex_col()
            .gap(px(16.))
            .child(section_heading("Admin", "Live storage telemetry, system health, and user management.", cx))
            .child(Skeleton::new(relative(1.0), px(120.), 0.5))
            .child(Skeleton::new(relative(1.0), px(240.), 0.5));
    };

    let totals = ov.totals.clone().unwrap_or_default();

    let health_row = div()
        .flex()
        .items_center()
        .gap(px(8.))
        .child(Badge::new(format!("db: {}", if ov.health.db.is_empty() { "ok" } else { &ov.health.db })).tone(Tone::Success).dot(true))
        .child(Badge::new(format!("storage: {}", if ov.health.s3.is_empty() { "disk" } else { &ov.health.s3 })).tone(Tone::Accent).dot(true))
        .child(Badge::new(format!("embedder: {}", if ov.health.embedder.is_empty() { "off" } else { &ov.health.embedder })).tone(Tone::Neutral));

    let kpis = div()
        .flex()
        .w_full()
        .rounded(theme.radii.lg)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .overflow_hidden()
        .child(stat_cell("Vault storage", format_bytes(totals.storage_bytes), format!("{} files · {} folders", totals.files, totals.folders), true, &theme))
        .child(stat_cell("Users", format!("{}", totals.users), format!("{} guests", totals.guests), true, &theme))
        .child(stat_cell("Active shares", format!("{}", totals.active_links), format!("{} queued jobs", totals.jobs_queued), false, &theme));

    // Real AreaChart from overview.daily
    let (labels, up_vals, dn_vals): (Vec<SharedString>, Vec<f32>, Vec<f32>) = if ov.daily.len() >= 2 {
        (
            ov.daily.iter().map(|d| SharedString::from(d.day.chars().skip(5).collect::<String>())).collect(),
            ov.daily.iter().map(|d| d.uploads as f32).collect(),
            ov.daily.iter().map(|d| d.downloads as f32).collect(),
        )
    } else {
        (
            vec!["Day 1".into(), "Today".into()],
            vec![0., totals.files as f32],
            vec![0., totals.active_links as f32],
        )
    };
    let sel_pt = app.admin_chart_pt.min(labels.len().saturating_sub(1));

    let area_card = Card::new()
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
                        .child("Daily uploads and downloads (14d)"),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(12.))
                        .text_color(theme.text_secondary)
                        .child(format!(
                            "{} · ↑ {:.0} · ↓ {:.0}",
                            labels[sel_pt], up_vals[sel_pt], dn_vals[sel_pt]
                        )),
                ),
        )
        .child(
            AreaChart::new(
                "admin-daily-area",
                labels,
                vec![
                    ChartSeries {
                        name: "Uploads".into(),
                        color: theme.accent,
                        values: up_vals,
                    },
                    ChartSeries {
                        name: "Downloads".into(),
                        color: cobalt,
                        values: dn_vals,
                    },
                ],
            )
            .selected(Some(sel_pt))
            .height(px(200.))
            .on_select(cx.listener(|this, &i, _, cx| {
                this.admin_chart_pt = i;
                cx.notify();
            })),
        );

    // Top folders DonutChart
    let palette = [theme.accent, cobalt, violet, amber];
    let slices: Vec<DonutSlice> = if !ov.top_folders.is_empty() {
        ov.top_folders
            .iter()
            .take(4)
            .enumerate()
            .map(|(i, f)| DonutSlice {
                label: f.name.clone().into(),
                value: (f.bytes.max(1)) as f32,
                display: format_bytes(f.bytes).into(),
                color: palette[i % palette.len()],
            })
            .collect()
    } else {
        vec![DonutSlice {
            label: "Root vault".into(),
            value: totals.storage_bytes.max(1) as f32,
            display: format_bytes(totals.storage_bytes).into(),
            color: theme.accent,
        }]
    };

    let donut_card = Card::new()
        .child(
            div()
                .text_size(theme.ty.heading)
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(theme.text_primary)
                .child("Top folders by storage"),
        )
        .child(
            DonutChart::new(
                "admin-top-donut",
                slices,
                format_bytes(totals.storage_bytes),
                "total",
            )
            .size_px(142.),
        );

    // Full Admin User Management Console
    let me_id = app.me.as_ref().map(|m| m.user.id.clone()).unwrap_or_default();
    let role_choice = app.adm_role_choice.clone();

    let create_user_panel = div()
        .flex()
        .flex_col()
        .gap(px(10.))
        .p(px(14.))
        .rounded(theme.radii.md)
        .bg(theme.bg_inset)
        .border_1()
        .border_color(theme.border_subtle)
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(8.))
                .child(
                    div()
                        .text_size(theme.ty.sm)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Add User or Issue Zero-Email Invite"),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(6.))
                        .children(["member", "admin", "guest"].into_iter().enumerate().map(|(ridx, r)| {
                            let active = role_choice == r;
                            let r_own = r.to_string();
                            Button::new(("adm-new-role", ridx), r)
                                .variant(if active {
                                    ButtonVariant::Primary
                                } else {
                                    ButtonVariant::Ghost
                                })
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.adm_role_choice = r_own.clone();
                                    cx.notify();
                                }))
                        })),
                ),
        )
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .gap(px(8.))
                .child(
                    div().flex_1().min_w(px(140.)).child(
                        Input::new("adm-u-in", app.adm_user_input.downgrade())
                            .placeholder("Username (e.g. alex)")
                            .leading_icon(IconName::User),
                    ),
                )
                .child(
                    div().flex_1().min_w(px(150.)).child(
                        Input::new("adm-name-in", app.adm_name_input.downgrade())
                            .placeholder("Display name (optional)"),
                    ),
                )
                .child(
                    div().flex_1().min_w(px(150.)).child(
                        Input::new("adm-pw-in", app.adm_pw_input.downgrade())
                            .placeholder("Initial password (6+ chars)")
                            .leading_icon(IconName::Lock)
                            .password(!app.show_admin_pw, cx.listener(|this, _, _, cx| { this.show_admin_pw = !this.show_admin_pw; cx.notify(); })),
                    ),
                )
                .child(
                    Button::new("adm-create-user-btn", if app.admin_busy { "Working..." } else { "Create User" })
                        .variant(ButtonVariant::Primary)
                        .size(ButtonSize::Sm)
                        .leading_icon(IconName::Plus)
                        .loading(app.admin_busy, 0.)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.admin_create_user_action(cx);
                        })),
                )
                .child(
                    Button::new("adm-gen-invite-btn", "Generate Invite Link")
                        .variant(ButtonVariant::Secondary)
                        .size(ButtonSize::Sm)
                        .leading_icon(IconName::Link)
                        .loading(app.admin_busy, 0.)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.admin_generate_invite_action(cx);
                        })),
                ),
        )
        .children(app.adm_invite_url.clone().map(|inv_url| {
            let cp = inv_url.clone();
            div()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(10.))
                .px(px(12.))
                .py(px(8.))
                .rounded(theme.radii.sm)
                .bg(theme.accent_surface)
                .border_1()
                .border_color(theme.accent_border)
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.5))
                        .text_color(theme.accent)
                        .truncate()
                        .child(format!("Invite ready: {}", inv_url)),
                )
                .child(
                    Button::new("adm-copy-inv", "Copy Link")
                        .variant(ButtonVariant::Primary)
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::Copy)
                        .on_click(cx.listener(move |this, _, _, cx| {
                            crate::browser_bridge::copy_to_clipboard(&cp);
                            this.push_toast("Copied", "Invite link copied to clipboard", Tone::Success, cx);
                        })),
                )
        }));

    let pw_reset_bar = div()
        .flex()
        .flex_wrap()
        .items_center()
        .justify_between()
        .gap(px(10.))
        .mt(px(4.))
        .child(
            div()
                .flex_1()
                .min_w(px(200.))
                .font_family(theme.font_mono)
                .text_size(px(11.))
                .text_color(theme.text_muted)
                .child("Password reset buffer (enter new password, then click 'Set PW' on any user row):"),
        )
        .child(
            div().flex_1().min_w(px(200.)).max_w(px(300.)).child(
                Input::new("adm-reset-pw-in", app.adm_reset_pw_input.downgrade())
                    .placeholder("New password (6+ chars)")
                    .leading_icon(IconName::Lock)
                    .password(!app.show_admin_pw, cx.listener(|this, _, _, cx| { this.show_admin_pw = !this.show_admin_pw; cx.notify(); })),
            ),
        );

    let users_card = Card::new()
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .mb(px(10.))
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child(format!("User Management ({})", app.admin_users.len())),
                )
                .child(
                    Button::new("adm-refresh-users", "Refresh")
                        .variant(ButtonVariant::Ghost)
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::RefreshCw)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.fetch_admin(cx);
                        })),
                ),
        )
        .child(ProcessingBar::new(app.admin_busy))
        .when_some(app.admin_busy_msg.clone(), |d, msg| d.child(ProcessingBanner::new(msg)))
        .child(create_user_panel)
        .child(pw_reset_bar)
        .children(app.admin_users.iter().enumerate().map(|(i, u)| {
            let uid = u.id.clone();
            let uid_role = uid.clone();
            let uid_m = uid.clone();
            let uid_a = uid.clone();
            let uid_l = uid.clone();
            let uid_pw = uid.clone();
            let uid_dis = uid.clone();
            let uid_rev = uid.clone();
            let uid_del = uid.clone();
            let is_self = uid == me_id;
            let is_disabled = u.disabled_at.is_some();
            let is_fed = u.email.starts_with("fed:") || u.id.starts_with("fed_");
            let cur_role = u.base_role.clone();
            let cur_caps = u.capabilities.clone();
            let cur_caps_a = cur_caps.clone();
            let cur_caps_l = cur_caps.clone();
            let sub_line = match &u.username {
                Some(un) if !un.is_empty() => format!("@{} · {}", un, u.email),
                _ => u.email.clone(),
            };

            div()
                .id(("adm-u", i))
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(10.))
                .py(px(10.))
                .border_t_1()
                .border_color(theme.border_subtle)
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(10.))
                        .child(Avatar::new(u.display_name().to_string()).size(AvatarSize::Xs))
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(2.))
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(6.))
                                        .child(
                                            div()
                                                .text_size(theme.ty.sm)
                                                .font_weight(FontWeight::MEDIUM)
                                                .text_color(theme.text_primary)
                                                .child(u.display_name().to_string()),
                                        )
                                        .when(is_self, |d| d.child(Badge::new("You").tone(Tone::Accent)))
                                        .child(
                                            Badge::new(if is_fed { "Federated" } else { "Local" })
                                                .tone(Tone::Neutral),
                                        )
                                        .when(is_disabled, |d| {
                                            d.child(Badge::new("Disabled").tone(Tone::Danger))
                                        }),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child(sub_line),
                                ),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(6.))
                        .child(
                            Button::new(("adm-role", i), format!("Role: {}", u.base_role))
                                .variant(if u.is_admin() {
                                    ButtonVariant::Soft
                                } else {
                                    ButtonVariant::Secondary
                                })
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    if is_self {
                                        this.push_toast("Protected", "Cannot change your own role here", Tone::Warning, cx);
                                        return;
                                    }
                                    this.admin_cycle_role_action(uid_role.clone(), cur_role.clone(), cx);
                                })),
                        )
                        .child(
                            Button::new(("adm-cap-m", i), if cur_caps.mount { "Mount ✓" } else { "Mount" })
                                .variant(if cur_caps.mount { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    let mut c = cur_caps.clone();
                                    c.mount = !c.mount;
                                    this.admin_toggle_cap_action(uid_m.clone(), c, cx);
                                })),
                        )
                        .child(
                            Button::new(("adm-cap-a", i), if cur_caps_a.api_access { "API ✓" } else { "API" })
                                .variant(if cur_caps_a.api_access { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    let mut c = cur_caps_a.clone();
                                    c.api_access = !c.api_access;
                                    this.admin_toggle_cap_action(uid_a.clone(), c, cx);
                                })),
                        )
                        .child(
                            Button::new(("adm-cap-l", i), if cur_caps_l.public_links { "Links ✓" } else { "Links" })
                                .variant(if cur_caps_l.public_links { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    let mut c = cur_caps_l.clone();
                                    c.public_links = !c.public_links;
                                    this.admin_toggle_cap_action(uid_l.clone(), c, cx);
                                })),
                        )
                        .child(
                            Button::new(("adm-pw", i), "Set PW")
                                .variant(ButtonVariant::Ghost)
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.admin_reset_password_action(uid_pw.clone(), cx);
                                })),
                        )
                        .when(!is_self, |d| {
                            d.child(
                                Button::new(("adm-dis", i), if is_disabled { "Enable" } else { "Disable" })
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.admin_toggle_disabled_action(uid_dis.clone(), !is_disabled, cx);
                                    })),
                            )
                            .child(
                                Button::new(("adm-rev", i), "Revoke")
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.admin_revoke_user_action(uid_rev.clone(), cx);
                                    })),
                            )
                            .child(
                                Button::new(("adm-del", i), "Delete")
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.admin_delete_user_action(uid_del.clone(), cx);
                                    })),
                            )
                        }),
                )
                .into_any_element()
        }));

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(12.))
                        .text_color(theme.text_muted)
                        .child("System telemetry & user management"),
                )
                .child(health_row),
        )
        .child(kpis)
        .child({
            let is_narrow = f32::from(window.viewport_size().width) < 860.;
            div()
                .flex()
                .when(is_narrow, |d| d.flex_col())
                .gap(px(18.))
                .child(div().flex_1().min_w_0().child(area_card))
                .child(
                    div()
                        .when(!is_narrow, |d| d.w(px(300.)).flex_none())
                        .when(is_narrow, |d| d.w_full())
                        .child(donut_card),
                )
        })
        .child(users_card)
}

fn stat_cell(
    label: &'static str,
    val: String,
    sub: String,
    border_r: bool,
    theme: &Theme,
) -> Div {
    div()
        .flex_1()
        .min_w(px(140.))
        .flex()
        .flex_col()
        .gap(px(3.))
        .px(px(18.))
        .py(px(16.))
        .when(border_r, |d| d.border_r_1().border_color(theme.border_subtle))
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.5))
                .text_color(theme.text_muted)
                .child(label),
        )
        .child(
            div()
                .text_size(px(22.))
                .font_weight(FontWeight::BOLD)
                .text_color(theme.text_primary)
                .child(val),
        )
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.5))
                .text_color(theme.text_secondary)
                .child(sub),
        )
}
