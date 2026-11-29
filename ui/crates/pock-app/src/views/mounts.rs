use gpui::{prelude::*, *};
use pock_api::format_bytes;
use pock_ui::*;

use crate::disk_mount::MountBackend;
use crate::PockApp;

pub fn render(app: &mut PockApp, window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let is_native = crate::disk_mount::is_native_desktop();
    let stats = crate::disk_mount::bridge_stats();
    let nfs_stats = crate::nfs_mount::nfs_cache_stats();
    let env = app.mount_env.clone();
    let selected = app.selected_mount_backend;
    let effective = selected.resolve_effective(&env);

    let active_srv_name = app
        .federation_overview
        .as_ref()
        .map(|o| o.server.display_name.clone())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| "Pock Drive".into());
    let active_srv_url = app.api.base_url().to_string();

    let legacy_dav_mounts: Vec<_> = app
        .live_os_mounts
        .iter()
        .filter(|m| m.is_legacy_dav)
        .cloned()
        .collect();

    let lan_fast_banner = app.matched_lan_server().map(|srv| {
        let on = app.lan_fast_path_enabled;
        div()
            .id("lan-mounts-fastpath")
            .flex()
            .items_center()
            .justify_between()
            .gap(px(12.))
            .p(px(13.))
            .rounded(theme.radii.md)
            .bg(if on { theme.accent_surface } else { theme.bg_surface })
            .border_1()
            .border_color(if on { theme.accent } else { theme.border_default })
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(2.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(7.))
                            .child(div().size(px(6.)).bg(if on { theme.success } else { theme.accent }))
                            .child(
                                div()
                                    .text_size(px(13.))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_primary)
                                    .child(if on {
                                        format!("Gigabit LAN Fast-Path Active ({}:{})", srv.ip, srv.lan_http_port)
                                    } else {
                                        format!("Home Server Detected on Local LAN ({}:{})", srv.ip, srv.lan_http_port)
                                    }),
                            )
                            .child(
                                Badge::new(format!("{:.1}ms LAN", srv.rtt_ms.unwrap_or(0.5)))
                                    .tone(Tone::Success)
                                    .dot(true),
                            ),
                    )
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(11.))
                            .text_color(theme.text_muted)
                            .child("Streams NFSv3 / WebDAV / SFTP mounts directly over Wi-Fi/Ethernet, bypassing Cloudflare WAN."),
                    ),
            )
            .child(
                Button::new("mnt-lan-fp-btn", if on { "Switch to WAN" } else { "Enable LAN Fast-Path" })
                    .variant(if on { ButtonVariant::Secondary } else { ButtonVariant::Primary })
                    .size(ButtonSize::Sm)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.toggle_lan_fast_path_action(cx);
                    })),
            )
    });

    let legacy_banner = if !legacy_dav_mounts.is_empty() {
        let legacy_mp = legacy_dav_mounts[0].mount_point.clone();
        let legacy_src = legacy_dav_mounts[0].source.clone();
        Some(
            div()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(14.))
                .p(px(14.))
                .rounded(theme.radii.lg)
                .bg(theme.bg_surface)
                .border_1()
                .border_color(theme.accent_border)
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(10.))
                        .child(icon(IconName::AlertTriangle, 18., theme.accent))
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
                                        .child(format!("Legacy mount detected at {}", legacy_mp)),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child(format!("{} — eject and remount cleanly below.", legacy_src)),
                                ),
                        ),
                )
                .child(
                    Button::new("eject-legacy-dav", "Eject /Volumes/dav")
                        .variant(ButtonVariant::Primary)
                        .size(ButtonSize::Sm)
                        .loading(app.mount_busy, 0.)
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.eject_os_mount_action(legacy_mp.clone(), cx);
                        })),
                ),
        )
    } else {
        None
    };

    // Header + live telemetry (SSD Cache + Bridge + Refresh)
    let hit_rate = if nfs_stats.hits + nfs_stats.misses > 0 {
        format!(
            "{:.0}% hit",
            (nfs_stats.hits as f64 / (nfs_stats.hits + nfs_stats.misses) as f64) * 100.0
        )
    } else {
        "cold".into()
    };

    let header_bar = div()
        .flex()
        .flex_wrap()
        .items_center()
        .justify_between()
        .gap(px(14.))
        .child(
            div()
                .flex_1()
                .min_w(px(160.))
                .flex()
                .flex_col()
                .gap(px(3.))
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Smart Local Disk Mounts"),
                )
                .child(
                    div()
                        .text_size(theme.ty.sm)
                        .text_color(theme.text_secondary)
                        .child(if is_native {
                            "Choose the optimal filesystem protocol for your workflow — NFSv3 + Local SSD Cache, WebDAV, FUSE/SSHFS, Rclone VFS, SFTP, SMB3, or Apple File Provider."
                        } else {
                            "Use the native Pock Drive.app desktop client for zero-install NFSv3 + Local SSD Cache, FUSE, and Finder mounts."
                        }),
                ),
        )
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .gap(px(8.))
                .child(
                    Badge::new(format!(
                        "SSD Cache: {} ({})",
                        format_bytes(nfs_stats.cached_bytes as i64),
                        hit_rate
                    ))
                    .tone(if nfs_stats.cached_bytes > 0 { Tone::Success } else { Tone::Neutral }),
                )
                .child(
                    Badge::new(format!(
                        "Bridge: {} req · {}",
                        stats.requests,
                        format_bytes(stats.bytes_proxied as i64)
                    ))
                    .tone(if stats.requests > 0 { Tone::Accent } else { Tone::Neutral }),
                )
                .when(is_native && nfs_stats.cached_bytes > 0, |d| {
                    d.child(
                        Button::new("mounts-clear-cache", "Clear Cache")
                            .variant(ButtonVariant::Ghost)
                            .size(ButtonSize::Sm)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.clear_ssd_cache_action(cx);
                            })),
                    )
                })
                .child(
                    Button::new("mounts-refresh-btn", if app.mount_busy { "Scanning..." } else { "Refresh OS" })
                        .variant(ButtonVariant::Secondary)
                        .size(ButtonSize::Sm)
                        .leading_icon(IconName::RefreshCw)
                        .loading(app.mount_busy, 0.)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.refresh_live_mounts_action(cx);
                        })),
                ),
        );

    // Smart Engine Picker Card
    let setup_cmd = selected.setup_hint(&env);
    let vw_m = f32::from(window.viewport_size().width);
    let eng_cols: u16 = if vw_m >= 1120. {
        4
    } else if vw_m >= 680. {
        2
    } else {
        1
    };
    let backend_cards = div()
        .grid()
        .grid_cols(eng_cols)
        .gap(px(10.))
        .children(MountBackend::ALL.iter().copied().enumerate().map(|(idx, b)| {
            let is_sel = selected == b;
            let ready = if is_native { b.is_ready(&env) } else { matches!(b, MountBackend::WebDav | MountBackend::SftpDirect) };
            let is_auto_resolved = selected == MountBackend::Auto && b == effective && b != MountBackend::Auto;

            div()
                .id(("mnt-eng", idx))
                .min_w_0()
                .overflow_hidden()
                .p(px(13.))
                .rounded(theme.radii.md)
                .cursor_pointer()
                .bg(if is_sel {
                    theme.accent_surface
                } else {
                    theme.bg_inset
                })
                .border_1()
                .border_color(if is_sel {
                    theme.accent
                } else if is_auto_resolved {
                    theme.accent_border
                } else {
                    theme.border_subtle
                })
                .hover(|s| {
                    if is_sel {
                        s
                    } else {
                        s.bg(theme.bg_surface_hover).border_color(theme.border_strong)
                    }
                })
                .on_click(cx.listener(move |this, _, _, cx| {
                    this.selected_mount_backend = b;
                    cx.notify();
                }))
                .flex()
                .flex_col()
                .justify_between()
                .gap(px(8.))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(6.))
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .justify_between()
                                .gap(px(6.))
                                .child(
                                    div()
                                        .min_w_0()
                                        .text_size(px(13.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(if is_sel { theme.accent } else { theme.text_primary })
                                        .child(b.label()),
                                )
                                .child(
                                    div().flex_none().child(
                                        Badge::new(if is_auto_resolved {
                                            "AUTO PICK"
                                        } else if ready {
                                            b.badge()
                                        } else {
                                            "SETUP"
                                        })
                                        .tone(if is_sel || is_auto_resolved {
                                            Tone::Accent
                                        } else if ready {
                                            Tone::Success
                                        } else {
                                            Tone::Neutral
                                        })
                                        .dot(is_sel || is_auto_resolved),
                                    ),
                                ),
                        )
                        .child(
                            div()
                                .text_size(px(11.5))
                                .text_color(theme.text_muted)
                                .child(b.best_for()),
                        ),
                )
        }));

    let engine_picker_card = Card::new()
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(10.))
                .mb(px(12.))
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
                                .child("Mount Protocol & Engine"),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.))
                                .text_color(theme.text_muted)
                                .child(if selected == MountBackend::Auto {
                                    format!("Auto selected -> {} (fastest ready engine on this machine)", effective.label())
                                } else {
                                    format!("Selected -> {}", selected.label())
                                }),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(6.))
                        .when(env.has_nfs, |d| d.child(Badge::new("NFSv3").tone(Tone::Success).dot(true)))
                        .when(env.has_macfuse || env.has_fuse_t, |d| {
                            d.child(Badge::new(if env.has_fuse_t { "FUSE-T" } else { "macFUSE" }).tone(Tone::Success).dot(true))
                        })
                        .when(env.has_sshfs, |d| d.child(Badge::new("SSHFS").tone(Tone::Success).dot(true)))
                        .when(env.has_rclone, |d| d.child(Badge::new("Rclone").tone(Tone::Success).dot(true)))
                        .child(Badge::new("SFTP :2222").tone(Tone::Accent).dot(true)),
                ),
        )
        .child(backend_cards)
        .when_some(setup_cmd, |d, cmd| {
            let cmd_cp = cmd.to_string();
            d.child(
                div()
                    .mt(px(10.))
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .px(px(12.))
                    .py(px(9.))
                    .rounded(theme.radii.md)
                    .bg(theme.bg_inset)
                    .border_1()
                    .border_color(theme.border_default)
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(11.5))
                            .text_color(theme.text_secondary)
                            .child(format!("Setup command: {}", cmd)),
                    )
                    .child(
                        Button::new("copy-setup-cmd", "Copy Command")
                            .variant(ButtonVariant::Secondary)
                            .size(ButtonSize::Xs)
                            .leading_icon(IconName::Copy)
                            .on_click(cx.listener(move |this, _, _, cx| {
                                crate::browser_bridge::copy_to_clipboard(&cmd_cp);
                                this.push_toast("Copied", "Setup command copied to clipboard", Tone::Success, cx);
                            })),
                    ),
            )
        });

    // Mount Custom Volume Form
    let cta_label = if app.mount_busy {
        "Mounting...".to_string()
    } else if !is_native {
        if selected == MountBackend::SftpDirect { "Copy SFTP URL".into() } else { "Copy WebDAV URL".into() }
    } else {
        match effective {
            MountBackend::SftpDirect => "Copy SFTP URL".into(),
            MountBackend::Smb3 => "Open SMB3 in Finder".into(),
            MountBackend::FileProvider => "Copy File Provider Setup".into(),
            other => format!("Mount via {}", other.label()),
        }
    };

    let mount_form = Card::new()
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(10.))
                .mb(px(14.))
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
                                .child("Mount a Custom Volume"),
                        )
                        .child(
                            div()
                                .text_size(px(12.))
                                .text_color(theme.text_muted)
                                .child("Mounts cleanly at ~/PockMounts/<Volume Name> — tip: set Subfolder to /public/memes to mount your media library directly."),
                        ),
                )
                .child(
                    Badge::new(format!(
                        "Active: {}{}",
                        active_srv_name,
                        if active_srv_url.is_empty() {
                            String::new()
                        } else {
                            format!(" · {}", active_srv_url.trim_start_matches("https://").trim_start_matches("http://"))
                        }
                    ))
                    .tone(Tone::Accent),
                ),
        )
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_end()
                .gap(px(12.))
                .child(
                    div().flex_1().min_w(px(150.)).child(
                        Input::new("mount-vol-name", app.mount_vol_name_input.downgrade())
                            .label("Volume name")
                            .placeholder(format!("e.g. {}", active_srv_name))
                            .leading_icon(IconName::HardDrive),
                    ),
                )
                .child(
                    div().flex_1().min_w(px(150.)).child(
                        Input::new("mount-subpath", app.mount_subpath_input.downgrade())
                            .label("Subfolder (optional)")
                            .placeholder("e.g. /public/memes")
                            .leading_icon(IconName::Folder),
                    ),
                )
                .child(
                    Button::new("mount-custom-go", cta_label)
                        .variant(ButtonVariant::Primary)
                        .size(ButtonSize::Md)
                        .leading_icon(IconName::HardDrive)
                        .loading(app.mount_busy, 0.)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.mount_custom_disk_action(cx);
                        })),
                ),
        );

    // Managed Volumes List
    let managed_card = if app.mounted_disks.is_empty() {
        Card::new().child(EmptyState::new(
            IconName::HardDrive,
            "No managed disk mounts yet",
            "Pick an engine above (Auto uses NFSv3 + SSD Cache), enter a volume name, and click Mount.",
        ))
    } else {
        let mut rows = Vec::new();
        for (i, m) in app.mounted_disks.iter().enumerate() {
            let live = app
                .live_os_mounts
                .iter()
                .any(|o| o.mount_point == m.mount_point);
            let mp_open = m.mount_point.clone();
            let mp_unmount = m.mount_point.clone();
            let srv_id_unmount = m.server_id.clone();
            let mount_id_unmount = m.id.clone();
            let remount_vol = if m.volume_name.is_empty() { m.display_name.clone() } else { m.volume_name.clone() };
            let remount_sub = m.subpath.clone();
            let vol_title = if m.volume_name.is_empty() { m.display_name.clone() } else { m.volume_name.clone() };
            let eng_badge = MountBackend::from_str_id(&m.backend).label();
            let sub_info = if live && m.local_port > 0 {
                if m.subpath.is_empty() {
                    format!("{} · {} · :{}", m.mount_point, eng_badge, m.local_port)
                } else {
                    format!("{} · root {} · {} · :{}", m.mount_point, m.subpath, eng_badge, m.local_port)
                }
            } else if live {
                format!("{} · {}", m.mount_point, eng_badge)
            } else {
                format!("{} · click Remount to attach via {}", m.mount_point, effective.label())
            };

            rows.push(
                div()
                    .id(("mnt-row", i))
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(14.))
                    .py(px(12.))
                    .when(i > 0, |d| d.border_t_1().border_color(theme.border_subtle))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(12.))
                            .min_w_0()
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .size(px(34.))
                                    .rounded(theme.radii.md)
                                    .bg(if live { theme.accent_surface } else { theme.bg_inset })
                                    .border_1()
                                    .border_color(if live { theme.accent_border } else { theme.border_subtle })
                                    .child(icon(
                                        IconName::HardDrive,
                                        16.,
                                        if live { theme.accent } else { theme.text_muted },
                                    )),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(3.))
                                    .min_w_0()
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
                                                    .child(vol_title),
                                            )
                                            .child(
                                                Badge::new(if live {
                                                    "Mounted"
                                                } else if is_native {
                                                    "Offline"
                                                } else {
                                                    "Copied URL"
                                                })
                                                .tone(if live { Tone::Success } else { Tone::Warning })
                                                .dot(true),
                                            )
                                            .when(!m.backend.is_empty(), |d| {
                                                d.child(Badge::new(eng_badge).tone(Tone::Neutral))
                                            }),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.5))
                                            .text_color(theme.text_muted)
                                            .child(sub_info),
                                    ),
                            ),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .flex_shrink_0()
                            .when(is_native && live, |d| {
                                d.child(
                                    Button::new(("mnt-open", i), "Open in Finder")
                                        .variant(ButtonVariant::Secondary)
                                        .size(ButtonSize::Sm)
                                        .leading_icon(IconName::Folder)
                                        .on_click(cx.listener(move |_, _, _, _| {
                                            crate::disk_mount::open_mount_in_os(&mp_open);
                                        })),
                                )
                            })
                            .when(is_native && !live, |d| {
                                d.child(
                                    Button::new(("mnt-remount", i), if app.mount_busy { "Mounting..." } else { "Remount" })
                                        .variant(ButtonVariant::Primary)
                                        .size(ButtonSize::Sm)
                                        .leading_icon(IconName::RefreshCw)
                                        .loading(app.mount_busy, 0.)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.remount_disk_action(
                                                remount_vol.clone(),
                                                remount_sub.clone(),
                                                cx,
                                            );
                                        })),
                                )
                            })
                            .child(
                                Button::new(("mnt-unmount", i), if live { "Unmount" } else { "Remove" })
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Sm)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.unmount_disk_by_id_action(
                                            mount_id_unmount.clone(),
                                            srv_id_unmount.clone(),
                                            mp_unmount.clone(),
                                            cx,
                                        );
                                    })),
                            ),
                    )
                    .into_any_element(),
            );
        }

        Card::new()
            .child(
                div()
                    .text_size(theme.ty.body)
                    .font_weight(FontWeight::SEMIBOLD)
                    .text_color(theme.text_primary)
                    .mb(px(8.))
                    .child(format!("Managed Volumes ({})", app.mounted_disks.len())),
            )
            .children(rows)
    };

    let unmanaged: Vec<_> = app
        .live_os_mounts
        .iter()
        .filter(|o| !app.mounted_disks.iter().any(|m| m.mount_point == o.mount_point))
        .cloned()
        .collect();

    let unmanaged_card = if !unmanaged.is_empty() {
        Some(
            Card::new()
                .child(
                    div()
                        .text_size(theme.ty.body)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .mb(px(8.))
                        .child(format!("Other Active OS Mounts ({})", unmanaged.len())),
                )
                .children(unmanaged.into_iter().enumerate().map(|(i, o)| {
                    let mp_open = o.mount_point.clone();
                    let mp_eject = o.mount_point.clone();
                    div()
                        .id(("os-mnt", i))
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(10.))
                        .py(px(10.))
                        .when(i > 0, |d| d.border_t_1().border_color(theme.border_subtle))
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(2.))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(theme.text_primary)
                                        .child(o.mount_point),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child(o.source),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(6.))
                                .child(
                                    Button::new(("os-open", i), "Open")
                                        .variant(ButtonVariant::Secondary)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |_, _, _, _| {
                                            crate::disk_mount::open_mount_in_os(&mp_open);
                                        })),
                                )
                                .child(
                                    Button::new(("os-eject", i), "Eject")
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.eject_os_mount_action(mp_eject.clone(), cx);
                                        })),
                                ),
                        )
                        .into_any_element()
                })),
        )
    } else {
        None
    };


    // ── 2-Way Offline Folder Sync Card (Dropbox / Syncthing Mode) ──
    let sync_snap = app.sync_snapshot.clone();
    let sync_card = if is_native {
        let mut c = Card::new()
            .child(
                div()
                    .flex()
                    .flex_wrap()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .mb(px(8.))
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
                                    .child(div().size(px(7.)).bg(theme.accent))
                                    .child(
                                        div()
                                            .text_size(theme.ty.heading)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child("2-Way Offline Folder Sync"),
                                    )
                                    .child(
                                        Badge::new(if sync_snap.running { "Syncing…" } else { "Offline Ready" })
                                            .tone(if sync_snap.running { Tone::Accent } else { Tone::Success }),
                                    ),
                            )
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .text_color(theme.text_secondary)
                                    .child("Pair any local folder with Pock Drive for automatic background 2-way sync and full offline access when away from Wi-Fi."),
                            ),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .gap(px(8.))
                            .child(
                                Button::new("sync-now-all", "Sync Now")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::RefreshCw)
                                    .loading(sync_snap.running, 0.)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        crate::folder_sync::trigger_sync_now(None);
                                        this.push_toast("Syncing", "Running 2-way delta sync across paired folders…", Tone::Accent, cx);
                                    })),
                            )
                            .child(
                                Button::new("sync-add-pair", "Pair Local Folder…")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::FolderPlus)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.add_sync_pair_action(cx);
                                    })),
                            ),
                    ),
            );

        if sync_snap.pairs.is_empty() {
            c = c.child(
                div()
                    .p(px(12.))
                    .rounded(theme.radii.md)
                    .bg(theme.bg_inset)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .text_size(theme.ty.sm)
                    .text_color(theme.text_muted)
                    .child("No offline sync folders paired yet. Click Pair Local Folder… to keep a local folder continuously synced with your current Drive folder."),
            );
        } else {
            for (si, pair) in sync_snap.pairs.iter().enumerate() {
                let id_dir = pair.id.clone();
                let id_tog = pair.id.clone();
                let id_now = pair.id.clone();
                let id_rm = pair.id.clone();
                let lp_open = pair.local_path.clone();
                c = c.child(
                    div()
                        .id(("sync-pair", si))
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
                                .flex_col()
                                .gap(px(2.))
                                .flex_1()
                                .min_w(px(180.))
                                .child(
                                    div()
                                        .flex()
                                        .flex_wrap()
                                        .items_center()
                                        .gap(px(6.))
                                        .child(icon(IconName::Folder, 14., theme.accent))
                                        .child(
                                            div()
                                                .font_family(theme.font_mono)
                                                .text_size(px(12.5))
                                                .font_weight(FontWeight::MEDIUM)
                                                .text_color(theme.text_primary)
                                                .truncate()
                                                .child(pair.local_path.clone()),
                                        )
                                        .child(Badge::new(format!("↔ {}", pair.remote_folder_name)).tone(Tone::Neutral)),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(if pair.last_error.is_some() { theme.danger } else { theme.text_muted })
                                        .child(pair.last_error.clone().unwrap_or_else(|| pair.status.clone())),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .gap(px(6.))
                                .child(
                                    Button::new(("sp-dir", si), pair.direction.label())
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            crate::folder_sync::cycle_direction(&id_dir);
                                            this.sync_snapshot = crate::folder_sync::snapshot();
                                            cx.notify();
                                        })),
                                )
                                .child(
                                    Button::new(("sp-now", si), "Sync")
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |_, _, _, _| {
                                            crate::folder_sync::trigger_sync_now(Some(id_now.clone()));
                                        })),
                                )
                                .child(
                                    Button::new(("sp-open", si), "Open")
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |_, _, _, _| {
                                            let _ = crate::disk_mount::open_mount_in_os(&lp_open);
                                        })),
                                )
                                .child(
                                    Button::new(("sp-tog", si), if pair.enabled { "Pause" } else { "Resume" })
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            crate::folder_sync::toggle_pair(&id_tog);
                                            this.sync_snapshot = crate::folder_sync::snapshot();
                                            cx.notify();
                                        })),
                                )
                                .child(
                                    Button::icon_only(("sp-rm", si), IconName::Trash)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            crate::folder_sync::remove_pair(&id_rm);
                                            this.sync_snapshot = crate::folder_sync::snapshot();
                                            cx.notify();
                                        })),
                                ),
                        ),
                );
            }
        }
        Some(c)
    } else {
        None
    };

    // ── macOS Menubar Companion & Quick-Drop Tray Card ──
    let menubar_card = if cfg!(target_os = "macos") && is_native {
        let running = sync_snap.menubar_running;
        Some(
            Card::new().child(
                div()
                    .flex()
                    .flex_wrap()
                    .items_center()
                    .justify_between()
                    .gap(px(12.))
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(3.))
                            .flex_1()
                            .min_w(px(200.))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(8.))
                                    .child(div().size(px(7.)).bg(if running { theme.success } else { theme.text_muted }))
                                    .child(
                                        div()
                                            .text_size(theme.ty.heading)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child("macOS Menubar Companion & Quick-Drop Tray"),
                                    )
                                    .child(
                                        Badge::new(if running { "Active in Menubar" } else { "Stopped" })
                                            .tone(if running { Tone::Success } else { Tone::Neutral }),
                                    ),
                            )
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .text_color(theme.text_secondary)
                                    .child("Pins the Pocket Monolith icon to your macOS menu bar. Drag any file onto the icon or click Upload Clipboard Image to upload & copy a share link instantly."),
                            ),
                    )
                    .child(
                        Button::new("menubar-toggle", if running { "Stop Menubar Companion" } else { "Launch Menubar Companion" })
                            .variant(if running { ButtonVariant::Soft } else { ButtonVariant::Primary })
                            .size(ButtonSize::Sm)
                            .leading_icon(IconName::Sparkles)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.toggle_menubar_action(cx);
                            })),
                    ),
            ),
        )
    } else {
        None
    };

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(header_bar)
        .child(ProcessingBar::new(app.mount_busy))
        .when_some(app.mount_busy_msg.clone(), |d, msg| {
            d.child(
                ProcessingBanner::new(msg)
                    .detail("Running non-blocking mount engine in background — UI stays responsive."),
            )
        })
        .children(lan_fast_banner)
        .children(legacy_banner)
        .child(engine_picker_card)
        .child(mount_form)
        .child(managed_card)
        .when_some(sync_card, |d, c| d.child(c))
        .when_some(menubar_card, |d, c| d.child(c))
        .children(unmanaged_card)
}
