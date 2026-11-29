use gpui::{prelude::*, *};
use pock_api::format_bytes;
use pock_ui::*;

use crate::{PockApp, RealTransfer};

pub fn render(app: &mut PockApp, window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let vw = f32::from(window.viewport_size().width);
    let is_phone = vw < 640.;
    let is_native = crate::disk_mount::is_native_desktop();
    let cobalt = hex(0x5AA2FF);
    let violet = hex(0xA78BFA);
    let elapsed = app.origin.elapsed().as_secs_f32();
    let pulse = (elapsed * 0.72) % 1.0;

    let up_speed: f32 = app
        .transfers
        .iter()
        .filter(|t| t.status == TransferStatus::Uploading && t.direction == TransferDirection::Upload)
        .map(|t| t.speed_mbps)
        .sum();
    let dn_speed: f32 = app
        .transfers
        .iter()
        .filter(|t| t.status == TransferStatus::Uploading && t.direction == TransferDirection::Download)
        .map(|t| t.speed_mbps)
        .sum();
    let up_peak = app.upload_history.iter().copied().fold(up_speed, f32::max);
    let dn_peak = app.download_history.iter().copied().fold(dn_speed, f32::max);

    let active_count = app
        .transfers
        .iter()
        .filter(|t| {
            matches!(
                t.status,
                TransferStatus::Uploading | TransferStatus::Hashing | TransferStatus::Converting
            )
        })
        .count();
    let done_count = app
        .transfers
        .iter()
        .filter(|t| t.status == TransferStatus::Completed)
        .count();

    let dest_label = app
        .current_folder_node
        .as_ref()
        .map(|n| {
            if Some(&n.id) == app.root_id().as_ref() {
                "Drive".into()
            } else {
                format!("Drive / {}", n.name)
            }
        })
        .unwrap_or_else(|| "Drive".into());

    let lan = app.lan_snapshot.clone();
    let matched_srv = app.matched_lan_server();
    let lan_fast_on = app.lan_fast_path_enabled;
    let p2p_st = app.p2p_bridge_state.clone().or_else(crate::browser_bridge::p2p_poll_state);
    let pending_inbox_count = app.federated_inbox.iter().filter(|i| i.read_at == 0).count();

    let tab = app.transfers_tab.min(2);

    // ── Header + Clean 3-Tab Switcher ──
    let tab_labels: [(&str, Option<usize>); 3] = [
        ("Queue", (active_count > 0).then_some(active_count)),
        (
            "Direct Send",
            {
                let cnt = pending_inbox_count + app.nearby_browsers.offers.len() + app.nearby_browsers.peers.len() + if is_native { lan.peers.len() } else { 0 };
                (cnt > 0).then_some(cnt)
            },
        ),
        ("Speed", None),
    ];

    let tab_bar = div()
        .flex()
        .items_center()
        .gap(px(6.))
        .w_full()
        .children(tab_labels.into_iter().enumerate().map(|(idx, (lbl, badge_n))| {
            let active = tab == idx;
            div()
                .id(("xfer-tab", idx))
                .when(is_phone, |d| d.flex_1().justify_center())
                .flex()
                .items_center()
                .gap(px(6.))
                .px(px(if is_phone { 10. } else { 14. }))
                .py(px(if is_phone { 9. } else { 7. }))
                .rounded(theme.radii.sm)
                .cursor_pointer()
                .border_1()
                .border_color(if active { theme.accent_border } else { theme.border_subtle })
                .bg(if active { theme.accent_surface } else { theme.bg_surface })
                .font_family(theme.font_mono)
                .text_size(px(12.))
                .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                .text_color(if active { theme.text_primary } else { theme.text_secondary })
                .hover(|s| if active { s } else { s.bg(theme.bg_surface_hover).text_color(theme.text_primary) })
                .on_click(cx.listener(move |this, _, _, cx| {
                    this.transfers_tab = idx;
                    cx.notify();
                }))
                .when(active, |d| d.child(div().size(px(5.)).bg(theme.accent)))
                .child(lbl)
                .when_some(badge_n, |d, n| {
                    d.child(
                        div()
                            .px(px(5.))
                            .py(px(1.))
                            .rounded_full()
                            .bg(if active { theme.accent } else { theme.bg_inset })
                            .text_size(px(10.))
                            .text_color(if active { hex(0xFFFFFF) } else { theme.text_muted })
                            .child(format!("{n}")),
                    )
                })
        }));

    let header = div()
        .flex()
        .flex_col()
        .gap(px(10.))
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(8.))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .child(div().size(px(7.)).bg(theme.accent))
                        .child(
                            div()
                                .text_size(if is_phone { px(20.) } else { theme.ty.display })
                                .font_weight(FontWeight::BOLD)
                                .text_color(theme.text_primary)
                                .child("Transfers"),
                        ),
                )
                .when(is_native && matched_srv.is_some() && tab != 1, |d| {
                    d.child(
                        Button::new(
                            "xfer-lan-fp-pill",
                            if lan_fast_on { "LAN Fast-Path ON" } else { "Enable LAN Fast-Path" },
                        )
                        .variant(if lan_fast_on { ButtonVariant::Primary } else { ButtonVariant::Soft })
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::Sparkles)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.toggle_lan_fast_path_action(cx);
                        })),
                    )
                }),
        )
        .child(tab_bar);

    // ── Active LAN Direct Transfer Banner (always visible if active/completed) ──
    let lan_xfer_banner = if lan.transfer.active || lan.transfer.saved_path.is_some() || lan.transfer.error.is_some() {
        let pct = if lan.transfer.bytes_total > 0 {
            (lan.transfer.bytes_done as f32 / lan.transfer.bytes_total as f32).clamp(0.0, 1.0)
        } else {
            0.0
        };
        let saved = lan.transfer.saved_path.clone();
        Some(
            Card::new().padding(px(14.)).child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(8.))
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .justify_between()
                            .gap(px(8.))
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .flex_1()
                                    .min_w(px(160.))
                                    .child(
                                        div()
                                            .text_size(px(13.))
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .truncate()
                                            .child(format!("{} · {}", lan.transfer.file_name, lan.transfer.peer_name)),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(if lan.transfer.error.is_some() { theme.danger } else { theme.text_muted })
                                            .child(lan.transfer.error.clone().unwrap_or_else(|| {
                                                format!("{} · {:.1} MB/s", lan.transfer.status, lan.transfer.mb_per_sec)
                                            })),
                                    ),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(6.))
                                    .when_some(saved, |d, sp| {
                                        let dir_path = std::path::Path::new(&sp)
                                            .parent()
                                            .map(|p| p.to_string_lossy().into_owned())
                                            .unwrap_or(sp);
                                        d.child(
                                            Button::new("lan-reveal", "Reveal")
                                                .variant(ButtonVariant::Soft)
                                                .size(ButtonSize::Xs)
                                                .on_click(cx.listener(move |_, _, _, _| {
                                                    let _ = crate::disk_mount::open_mount_in_os(&dir_path);
                                                })),
                                        )
                                    })
                                    .child(
                                        Button::icon_only("lan-dismiss", IconName::X)
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                crate::lan_drop::clear_transfer_banner();
                                                this.lan_snapshot = crate::lan_drop::poll_snapshot();
                                                cx.notify();
                                            })),
                                    ),
                            ),
                    )
                    .when(lan.transfer.active, |d| {
                        d.child(
                            div()
                                .w_full()
                                .h(px(4.))
                                .rounded_full()
                                .bg(theme.bg_inset)
                                .overflow_hidden()
                                .child(div().h_full().w(relative(pct)).bg(theme.accent)),
                        )
                    }),
            ),
        )
    } else {
        None
    };

    // ── Incoming Friend Drops Banner (if any unread) ──
    let unread_drops: Vec<_> = app
        .federated_inbox
        .iter()
        .filter(|i| i.read_at == 0)
        .cloned()
        .collect();
    let friend_inbox_banner = if !unread_drops.is_empty() {
        Some(
            Card::new().padding(px(14.)).child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(8.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(6.))
                            .child(div().size(px(6.)).bg(theme.accent))
                            .child(
                                div()
                                    .text_size(px(13.))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_primary)
                                    .child("Incoming Drops"),
                            ),
                    )
                    .children(unread_drops.into_iter().enumerate().map(|(ii, it)| {
                        let code = it.payload.get("code").and_then(|v| v.as_str()).unwrap_or("").to_string();
                        let ep = it.payload.get("sender_endpoint").and_then(|v| v.as_str()).unwrap_or("").to_string();
                        let id_accept = it.id.clone();
                        let id_dismiss = it.id.clone();
                        div()
                            .id(("inbox-drop", ii))
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .justify_between()
                            .gap(px(8.))
                            .p(px(10.))
                            .rounded(theme.radii.sm)
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .flex_1()
                                    .min_w(px(150.))
                                    .child(div().text_size(px(12.5)).font_weight(FontWeight::MEDIUM).text_color(theme.text_primary).truncate().child(it.title))
                                    .child(div().font_family(theme.font_mono).text_size(px(11.)).text_color(theme.text_muted).truncate().child(it.detail)),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(6.))
                                    .child(
                                        Button::new(("accept-drop", ii), "Accept")
                                            .variant(ButtonVariant::Primary)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.accept_friend_drop_action(id_accept.clone(), ep.clone(), code.clone(), cx);
                                            })),
                                    )
                                    .child(
                                        Button::new(("dismiss-drop", ii), "Dismiss")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.dismiss_federated_inbox_action(id_dismiss.clone(), cx);
                                            })),
                                    ),
                            )
                    })),
            ),
        )
    } else {
        None
    };

    // ── TAB CONTENT ──
    let tab_body: Div = match tab {
        // ═══════════════════════════════════════════════════════════
        // TAB 0: QUEUE (Clean Upload CTA + Active & Recent Queue)
        // ═══════════════════════════════════════════════════════════
        0 => {
            let upload_card = Card::new()
                .padding(px(if is_phone { 14. } else { 18. }))
                .child(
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
                                .min_w(px(180.))
                                .child(
                                    div()
                                        .text_size(px(14.5))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(format!("Upload to {dest_label}")),
                                )
                                .child(
                                    div()
                                        .text_size(px(12.))
                                        .text_color(theme.text_muted)
                                        .child(if is_phone {
                                            "Pick photos, videos, or files from your phone."
                                        } else {
                                            "Choose files or drag and drop anywhere on the window."
                                        }),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .gap(px(8.))
                                .when(is_phone, |d| d.w_full())
                                .child(
                                    div()
                                        .when(is_phone, |d| d.flex_1())
                                        .child(
                                            Button::new("xfer-upload-cta", "Upload Files")
                                                .variant(ButtonVariant::Primary)
                                                .size(ButtonSize::Sm)
                                                .leading_icon(IconName::Upload)
                                                .on_click(cx.listener(|this, _, _, _| {
                                                    this.upload_target_folder = this.active_folder_id();
                                                    crate::browser_bridge::open_file_picker();
                                                })),
                                        ),
                                )
                                .when(done_count > 0, |d| {
                                    d.child(
                                        Button::new("xfer-clear-done", "Clear Done")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Sm)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.transfers.retain(|x| x.status != TransferStatus::Completed);
                                                this.sync_transfer_dock(cx);
                                                cx.notify();
                                            })),
                                    )
                                }),
                        ),
                );

            let queue_card: Div = if app.transfers.is_empty() {
                div().child(EmptyState::new(
                    IconName::Upload,
                    "No active transfers",
                    "Tap Upload Files above, or download any file from Drive to track progress here.",
                ))
            } else if is_phone {
                // Mobile-native compact transfer rows (zero clipping on 375px screens!)
                div()
                    .flex()
                    .flex_col()
                    .w_full()
                    .rounded(theme.radii.md)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .bg(theme.bg_surface)
                    .overflow_hidden()
                    .children(app.transfers.iter().enumerate().map(|(i, t)| {
                        let tid = t.id;
                        let pct = (t.progress * 100.0).clamp(0.0, 100.0);
                        let is_done = t.status == TransferStatus::Completed;
                        let is_err = t.status == TransferStatus::Failed;
                        let bar_col = if is_err {
                            theme.danger
                        } else if is_done {
                            theme.success
                        } else {
                            theme.accent
                        };
                        let sub = format_telem(t);
                        div()
                            .id(("mob-xfer-row", tid))
                            .flex()
                            .flex_col()
                            .gap(px(6.))
                            .p(px(12.))
                            .when(i > 0, |d| d.border_t_1().border_color(theme.border_subtle))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .gap(px(8.))
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(8.))
                                            .flex_1()
                                            .min_w_0()
                                            .child(icon(
                                                if t.direction == TransferDirection::Upload {
                                                    IconName::Upload
                                                } else {
                                                    IconName::Download
                                                },
                                                14.,
                                                bar_col,
                                            ))
                                            .child(
                                                div()
                                                    .text_size(px(13.))
                                                    .font_weight(FontWeight::MEDIUM)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(t.name.clone()),
                                            ),
                                    )
                                    .child(
                                        Button::icon_only(("mob-xfer-rm", tid), IconName::X)
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.transfers.retain(|x| x.id != tid);
                                                this.sync_transfer_dock(cx);
                                                cx.notify();
                                            })),
                                    ),
                            )
                            .child(
                                div()
                                    .w_full()
                                    .h(px(3.))
                                    .rounded_full()
                                    .bg(theme.bg_inset)
                                    .overflow_hidden()
                                    .child(div().h_full().w(relative((pct / 100.0).clamp(0.0, 1.0))).bg(bar_col)),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(theme.text_muted)
                                    .child(sub)
                                    .child(format!("{:.0}%", pct)),
                            )
                    }))
            } else {
                let mut rows = Vec::with_capacity(app.transfers.len() * 2);
                for (i, t) in app.transfers.iter().enumerate() {
                    if i > 0 {
                        rows.push(divider(cx).into_any_element());
                    }
                    let tid = t.id;
                    let telem = format_telem(t);
                    let chunks = ((t.total_bytes as f64 / (512. * 1024.)).ceil() as u32).clamp(4, 16);
                    rows.push(
                        TransferRow::new(
                            format!("real-xfer-{tid}"),
                            t.name.clone(),
                            t.destination.clone(),
                            t.kind,
                            t.status,
                            t.progress,
                            telem,
                        )
                        .direction(t.direction)
                        .chunks_total(chunks)
                        .needs_rosetta(false)
                        .mini_history(t.speed_history.clone())
                        .pulse_phase(pulse)
                        .on_cancel(cx.listener(move |this, _, _, cx| {
                            this.transfers.retain(|x| x.id != tid);
                            this.sync_transfer_dock(cx);
                            cx.notify();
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
            };

            div()
                .flex()
                .flex_col()
                .gap(px(14.))
                .child(upload_card)
                .child(queue_card)
        }

        // ═══════════════════════════════════════════════════════════
        // TAB 1: DIRECT SEND (Streamlined 2-card mobile-first layout)
        // ═══════════════════════════════════════════════════════════
        1 => {
            let desktop_peers: Vec<_> = if is_native {
                lan.peers.iter().filter(|p| p.kind == "desktop").cloned().collect()
            } else {
                Vec::new()
            };
            let server_peers: Vec<_> = if is_native {
                lan.peers.iter().filter(|p| p.kind == "server").cloned().collect()
            } else {
                Vec::new()
            };
            let nb = app.nearby_browsers.clone();
            let self_lbl = if nb.self_name.is_empty() {
                "This device".into()
            } else {
                nb.self_name.clone()
            };
            let total_nearby = nb.peers.len() + desktop_peers.len() + server_peers.len();
            let auto_acc = lan.auto_accept;

            // ── CARD 1: Unified Nearby Devices (Browser Wi-Fi + Local LAN Peers + Home Server) ──
            let nearby_devices_card = Card::new().padding(px(if is_phone { 14. } else { 16. })).child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(10.))
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .justify_between()
                            .gap(px(8.))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(8.))
                                    .child(div().size(px(7.)).rounded_full().bg(theme.success))
                                    .child(
                                        div()
                                            .text_size(px(14.5))
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child("Nearby Devices"),
                                    )
                                    .when(total_nearby > 0, |d| {
                                        d.child(
                                            Badge::new(format!("{total_nearby} found"))
                                                .tone(Tone::Neutral),
                                        )
                                    }),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_wrap()
                                    .items_center()
                                    .gap(px(6.))
                                    .max_w_full()
                                    .child(
                                        div()
                                            .px(px(8.))
                                            .py(px(3.))
                                            .rounded_full()
                                            .bg(theme.bg_inset)
                                            .border_1()
                                            .border_color(theme.border_subtle)
                                            .max_w(px(if is_phone { 200. } else { 260. }))
                                            .truncate()
                                            .text_size(px(11.))
                                            .text_color(theme.text_secondary)
                                            .child(format!("You: {self_lbl}")),
                                    )
                                    .when(is_native, |d| {
                                        d.child(
                                            Button::new(
                                                "lan-auto-acc",
                                                if auto_acc { "Auto-Accept: ON" } else { "Auto-Accept: OFF" },
                                            )
                                            .variant(if auto_acc { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                crate::lan_drop::set_auto_accept(!auto_acc);
                                                this.lan_snapshot = crate::lan_drop::poll_snapshot();
                                                cx.notify();
                                            })),
                                        )
                                    }),
                            ),
                    )
                    .when(total_nearby == 0, |d| {
                        d.child(
                            div()
                                .p(px(12.))
                                .rounded(theme.radii.sm)
                                .bg(theme.bg_inset)
                                .border_1()
                                .border_color(theme.border_subtle)
                                .text_size(px(12.))
                                .text_color(theme.text_muted)
                                .child("Open Pock Drive on another phone, tablet, or laptop on this Wi-Fi — nearby devices and local servers appear here automatically."),
                        )
                    })
                    // 1) Cross-device Wi-Fi / WebRTC peers
                    .children(nb.peers.into_iter().enumerate().map(|(pi, peer)| {
                        let pid = peer.device_id.clone();
                        let pname = peer.name.clone();
                        let kind_label = if peer.kind == "desktop" { "Desktop" } else { "Browser" };
                        let route_sub = if peer.kind == "desktop" || is_native {
                            "E2E Post-Quantum Wi-Fi Bridge"
                        } else if peer.same_wifi {
                            "Direct Wi-Fi · PQ Encrypted"
                        } else {
                            "Direct WebRTC · PQ Encrypted"
                        };
                        div()
                            .id(("nb-peer", pi))
                            .flex()
                            .when(is_phone, |d| d.flex_col().items_stretch().gap(px(8.)))
                            .when(!is_phone, |d| d.items_center().justify_between().gap(px(10.)))
                            .p(px(10.))
                            .rounded(theme.radii.sm)
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(if peer.same_wifi { theme.accent_border } else { theme.border_subtle })
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(4.))
                                    .flex_1()
                                    .min_w_0()
                                    .child(
                                        div()
                                            .flex()
                                            .flex_wrap()
                                            .items_center()
                                            .gap(px(6.))
                                            .min_w_0()
                                            .child(
                                                div()
                                                    .text_size(px(13.5))
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(peer.name.clone()),
                                            )
                                            .child(Badge::new(kind_label).tone(if peer.kind == "desktop" { Tone::Accent } else { Tone::Neutral }))
                                            .when(peer.same_wifi, |b| b.child(Badge::new("Same Wi-Fi").tone(Tone::Success).dot(true)))
                                            .when(!peer.same_wifi, |b| b.child(Badge::new("WebRTC").tone(Tone::Neutral))),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_muted)
                                            .truncate()
                                            .child(route_sub),
                                    ),
                            )
                            .child(
                                Button::new(("nb-send", pi), "Send File")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(IconName::Upload)
                                    .full_width(is_phone)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.start_p2p_send_to_peer_action(pid.clone(), pname.clone(), cx);
                                    })),
                            )
                    }))
                    // 2) Direct LAN mDNS desktop peers (native)
                    .children(desktop_peers.into_iter().enumerate().map(|(i, peer)| {
                        let p_send = peer.clone();
                        let rtt = peer.rtt_ms.map(|r| format!("{r:.1}ms")).unwrap_or_else(|| "LAN".into());
                        div()
                            .id(("lan-peer", i))
                            .flex()
                            .when(is_phone, |d| d.flex_col().items_stretch().gap(px(8.)))
                            .when(!is_phone, |d| d.items_center().justify_between().gap(px(10.)))
                            .p(px(10.))
                            .rounded(theme.radii.sm)
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(4.))
                                    .flex_1()
                                    .min_w_0()
                                    .child(
                                        div()
                                            .flex()
                                            .flex_wrap()
                                            .items_center()
                                            .gap(px(6.))
                                            .min_w_0()
                                            .child(
                                                div()
                                                    .text_size(px(13.5))
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(peer.name),
                                            )
                                            .child(Badge::new("Local LAN").tone(Tone::Success).dot(true))
                                            .child(Badge::new("Desktop").tone(Tone::Accent)),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_muted)
                                            .truncate()
                                            .child(format!("{} · {} · Direct Gigabit TCP", peer.ip, rtt)),
                                    ),
                            )
                            .child(
                                Button::new(("lan-send-btn", i), "Send File")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(IconName::Upload)
                                    .full_width(is_phone)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.send_lan_drop_action(p_send.clone(), cx);
                                    })),
                            )
                    }))
                    // 3) Local LAN Home Server (native)
                    .children(server_peers.into_iter().enumerate().map(|(i, srv)| {
                        let rtt = srv.rtt_ms.map(|r| format!("{r:.1}ms")).unwrap_or_else(|| "LAN".into());
                        div()
                            .id(("lan-srv", i))
                            .flex()
                            .when(is_phone, |d| d.flex_col().items_stretch().gap(px(8.)))
                            .when(!is_phone, |d| d.items_center().justify_between().gap(px(10.)))
                            .p(px(10.))
                            .rounded(theme.radii.sm)
                            .bg(if lan_fast_on { theme.accent_surface } else { theme.bg_inset })
                            .border_1()
                            .border_color(if lan_fast_on { theme.accent } else { theme.border_subtle })
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(4.))
                                    .flex_1()
                                    .min_w_0()
                                    .child(
                                        div()
                                            .flex()
                                            .flex_wrap()
                                            .items_center()
                                            .gap(px(6.))
                                            .min_w_0()
                                            .child(
                                                div()
                                                    .text_size(px(13.5))
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(srv.name),
                                            )
                                            .child(Badge::new("Home Server").tone(Tone::Accent))
                                            .child(
                                                Badge::new(format!("LAN · {rtt}"))
                                                    .tone(if lan_fast_on { Tone::Success } else { Tone::Neutral })
                                                    .dot(lan_fast_on),
                                            ),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_muted)
                                            .truncate()
                                            .child(format!("http://{}:{}", srv.ip, srv.lan_http_port)),
                                    ),
                            )
                            .child(
                                Button::new(
                                    ("lan-srv-fp", i),
                                    if lan_fast_on { "Fast-Path ON" } else { "Use LAN Fast-Path" },
                                )
                                .variant(if lan_fast_on { ButtonVariant::Primary } else { ButtonVariant::Soft })
                                .size(ButtonSize::Sm)
                                .full_width(is_phone)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.toggle_lan_fast_path_action(cx);
                                })),
                            )
                    })),
            );

            // ── Embedded Active P2P Transfer Panel (lives inside Card 2 when active) ──
            let active_p2p_panel = p2p_st.clone().filter(|s| s.active).map(|st| {
                let pct = if st.file_size > 0 {
                    (st.bytes_done as f32 / st.file_size as f32).clamp(0.0, 1.0)
                } else {
                    0.0
                };
                let copy_code = st.code.clone();
                let drop_link = if !st.code.is_empty() {
                    let base = app.api.base_url().trim_end_matches('/');
                    let origin = if base.is_empty() { "https://drive.harrison-lisa.com" } else { base };
                    format!("{origin}/?drop={}", st.code)
                } else {
                    String::new()
                };
                let copy_link = drop_link.clone();
                let show_qr = st.role == "sender"
                    && !drop_link.is_empty()
                    && matches!(st.status.as_str(), "waiting_peer" | "ringing_peer");
                let qr_widget = if show_qr {
                    qrcodegen::QrCode::encode_text(&drop_link, qrcodegen::QrCodeEcc::Low).ok().map(|qr| {
                        let sz = qr.size() as usize;
                        let mut mods = Vec::with_capacity(sz * sz);
                        for y in 0..sz {
                            for x in 0..sz {
                                mods.push(qr.get_module(x as i32, y as i32));
                            }
                        }
                        div()
                            .flex_none()
                            .p(px(5.))
                            .rounded(theme.radii.sm)
                            .bg(hex(0xFFFFFF))
                            .child(
                                canvas(
                                    |bounds, _, _| bounds,
                                    move |bounds, _, window, _| {
                                        window.paint_quad(PaintQuad::new(bounds).background(hex(0xFFFFFF)));
                                        let quiet = 2usize;
                                        let total = (sz + quiet * 2) as f32;
                                        let cell = (f32::from(bounds.size.width).min(f32::from(bounds.size.height)) / total).floor().max(1.0);
                                        let grid_px = cell * total;
                                        let ox = f32::from(bounds.origin.x) + ((f32::from(bounds.size.width) - grid_px) * 0.5).floor();
                                        let oy = f32::from(bounds.origin.y) + ((f32::from(bounds.size.height) - grid_px) * 0.5).floor();
                                        for y in 0..sz {
                                            for x in 0..sz {
                                                if mods[y * sz + x] {
                                                    let r = Bounds::new(
                                                        point(px(ox + (x + quiet) as f32 * cell), px(oy + (y + quiet) as f32 * cell)),
                                                        size(px(cell), px(cell)),
                                                    );
                                                    window.paint_quad(PaintQuad::new(r).background(hex(0x09090B)));
                                                }
                                            }
                                        }
                                    },
                                )
                                .size(px(108.)),
                            )
                    })
                } else {
                    None
                };

                div()
                    .p(px(12.))
                    .rounded(theme.radii.sm)
                    .bg(theme.bg_inset)
                    .border_1()
                    .border_color(theme.accent_border)
                    .flex()
                    .flex_col()
                    .gap(px(10.))
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .justify_between()
                            .gap(px(8.))
                            .child(
                                div()
                                    .flex()
                                    .flex_wrap()
                                    .items_center()
                                    .gap(px(6.))
                                    .child(Badge::new(st.status.replace('_', " ")).tone(
                                        if st.status == "completed" {
                                            Tone::Success
                                        } else if st.status == "failed" {
                                            Tone::Danger
                                        } else {
                                            Tone::Accent
                                        },
                                    ))
                                    .when(!st.transport.is_empty(), |b| {
                                        b.child(Badge::new(st.transport.clone()).tone(Tone::Success).dot(true))
                                    }),
                            )
                            .child(
                                Button::icon_only("p2p-clear-st", IconName::X)
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        crate::browser_bridge::p2p_clear_state();
                                        this.p2p_bridge_state = None;
                                        cx.notify();
                                    })),
                            ),
                    )
                    .when(!st.code.is_empty() && st.role == "sender", |dd| {
                        dd.child(
                            div()
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .gap(px(12.))
                                .when_some(qr_widget, |r, q| r.child(q))
                                .child(
                                    div()
                                        .flex()
                                        .flex_col()
                                        .gap(px(6.))
                                        .flex_1()
                                        .min_w(px(150.))
                                        .child(
                                            div()
                                                .font_family(theme.font_mono)
                                                .text_size(px(18.))
                                                .font_weight(FontWeight::BOLD)
                                                .text_color(theme.accent)
                                                .child(st.code.clone()),
                                        )
                                        .child(
                                            div()
                                                .text_size(px(11.5))
                                                .text_color(theme.text_muted)
                                                .child("Scan QR on the receiving device, or share the link or code."),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_wrap()
                                                .gap(px(6.))
                                                .child(
                                                    Button::new("p2p-copy-link", "Copy Link")
                                                        .variant(ButtonVariant::Soft)
                                                        .size(ButtonSize::Xs)
                                                        .leading_icon(IconName::Link)
                                                        .on_click(cx.listener(move |this, _, _, cx| {
                                                            crate::browser_bridge::copy_to_clipboard(&copy_link);
                                                            this.push_toast("Copied link", "Share this link to receive directly", Tone::Success, cx);
                                                        })),
                                                )
                                                .child(
                                                    Button::new("p2p-copy-code", "Copy Code")
                                                        .variant(ButtonVariant::Ghost)
                                                        .size(ButtonSize::Xs)
                                                        .leading_icon(IconName::Copy)
                                                        .on_click(cx.listener(move |this, _, _, cx| {
                                                            crate::browser_bridge::copy_to_clipboard(&copy_code);
                                                            this.push_toast("Copied", format!("Code {copy_code} copied"), Tone::Success, cx);
                                                        })),
                                                ),
                                        ),
                                ),
                        )
                    })
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_between()
                            .gap(px(8.))
                            .text_size(px(12.5))
                            .text_color(theme.text_primary)
                            .child(div().flex_1().min_w_0().truncate().child(st.file_name.clone()))
                            .child(
                                div()
                                    .flex_none()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.5))
                                    .text_color(theme.text_muted)
                                    .child(format!("{:.0}% · {:.1} MB/s", pct * 100.0, st.speed_mbps)),
                            ),
                    )
                    .child(
                        div()
                            .w_full()
                            .h(px(4.))
                            .rounded_full()
                            .bg(theme.bg_surface)
                            .overflow_hidden()
                            .child(div().h_full().w(relative(pct)).bg(if st.status == "completed" { theme.success } else { theme.accent })),
                    )
                    .when(st.has_saved_blob, |dd| {
                        dd.child(
                            Button::new("p2p-save-again", "Save File to Device")
                                .variant(ButtonVariant::Primary)
                                .size(ButtonSize::Sm)
                                .leading_icon(IconName::Download)
                                .full_width(is_phone)
                                .on_click(cx.listener(|_, _, _, _| {
                                    crate::browser_bridge::p2p_save_last_received();
                                })),
                        )
                    })
                    .when(!st.error.is_empty(), |dd| {
                        dd.child(div().text_size(px(12.)).text_color(theme.danger).child(st.error))
                    })
            });

            // ── Integrated Phone → Mac Wi-Fi Beam strip (inside Card 2 on native desktop) ──
            let phone_beam_section = if is_native && !lan.phone_drop_url.is_empty() && lan.qr_size > 0 {
                let qr_sz = lan.qr_size;
                let qr_mods = lan.qr_modules.clone();
                let copy_url = lan.phone_drop_url.clone();
                let qr_canvas = canvas(
                    |bounds, _, _| bounds,
                    move |bounds, _, window, _| {
                        window.paint_quad(PaintQuad::new(bounds).background(hex(0xFFFFFF)));
                        if qr_sz == 0 || qr_mods.len() != qr_sz * qr_sz {
                            return;
                        }
                        let quiet = 2usize;
                        let total = (qr_sz + quiet * 2) as f32;
                        let cell = (f32::from(bounds.size.width).min(f32::from(bounds.size.height)) / total).floor().max(1.0);
                        let grid_px = cell * total;
                        let ox = f32::from(bounds.origin.x) + ((f32::from(bounds.size.width) - grid_px) * 0.5).floor();
                        let oy = f32::from(bounds.origin.y) + ((f32::from(bounds.size.height) - grid_px) * 0.5).floor();
                        for y in 0..qr_sz {
                            for x in 0..qr_sz {
                                if qr_mods[y * qr_sz + x] {
                                    let r = Bounds::new(
                                        point(px(ox + (x + quiet) as f32 * cell), px(oy + (y + quiet) as f32 * cell)),
                                        size(px(cell), px(cell)),
                                    );
                                    window.paint_quad(PaintQuad::new(r).background(hex(0x09090B)));
                                }
                            }
                        }
                    },
                )
                .size(px(92.));

                Some(
                    div()
                        .pt(px(12.))
                        .border_t_1()
                        .border_color(theme.border_subtle)
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(14.))
                        .child(
                            div()
                                .flex_none()
                                .p(px(5.))
                                .rounded(theme.radii.sm)
                                .bg(hex(0xFFFFFF))
                                .child(qr_canvas),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(6.))
                                .flex_1()
                                .min_w(px(180.))
                                .child(
                                    div()
                                        .flex()
                                        .flex_wrap()
                                        .items_center()
                                        .gap(px(6.))
                                        .child(
                                            div()
                                                .text_size(px(13.5))
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(theme.text_primary)
                                                .child("Phone → Mac Wi-Fi Beam"),
                                        )
                                        .child(Badge::new("Local Wi-Fi").tone(Tone::Success).dot(true)),
                                )
                                .child(
                                    div()
                                        .text_size(px(12.))
                                        .text_color(theme.text_secondary)
                                        .child("Scan with your phone camera to beam files straight into ~/Downloads."),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .flex_wrap()
                                        .gap(px(6.))
                                        .child(
                                            Button::new("qr-copy-url", "Copy Link")
                                                .variant(ButtonVariant::Soft)
                                                .size(ButtonSize::Xs)
                                                .leading_icon(IconName::Copy)
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    crate::browser_bridge::copy_to_clipboard(&copy_url);
                                                    this.push_toast("Copied", "Phone Beam URL copied", Tone::Success, cx);
                                                })),
                                        )
                                        .child(
                                            Button::new("qr-rotate", "New Code")
                                                .variant(ButtonVariant::Ghost)
                                                .size(ButtonSize::Xs)
                                                .leading_icon(IconName::RefreshCw)
                                                .on_click(cx.listener(|this, _, _, cx| {
                                                    crate::lan_drop::rotate_phone_drop_token();
                                                    this.lan_snapshot = crate::lan_drop::poll_snapshot();
                                                    cx.notify();
                                                })),
                                        ),
                                ),
                        ),
                )
            } else {
                None
            };

            // ── CARD 2: Unified Share & Receive (QR / Link / 7-Char Code + Phone Beam) ──
            let share_receive_card = Card::new().padding(px(if is_phone { 14. } else { 16. })).child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(12.))
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(2.))
                            .child(
                                div()
                                    .text_size(px(14.5))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_primary)
                                    .child("Share & Receive"),
                            )
                            .child(
                                div()
                                    .text_size(px(12.))
                                    .text_color(theme.text_secondary)
                                    .child("Send via QR, link, or 7-character code — works in any browser, no sign-in required."),
                            ),
                    )
                    .when_some(active_p2p_panel, |d, p| d.child(p))
                    // Unified Send + Receive bar (horizontal on desktop, stacked on mobile)
                    .child(if is_phone {
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(10.))
                            .child(
                                Button::new("p2p-send-file", "Choose File to Send")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Md)
                                    .leading_icon(IconName::Upload)
                                    .full_width(true)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.start_p2p_send_action(cx);
                                    })),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(8.))
                                    .child(div().flex_1().h(px(1.)).bg(theme.border_subtle))
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.5))
                                            .text_color(theme.text_muted)
                                            .child("OR RECEIVE WITH CODE"),
                                    )
                                    .child(div().flex_1().h(px(1.)).bg(theme.border_subtle)),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(8.))
                                    .child(
                                        div().flex_1().min_w_0().child(
                                            Input::new("p2p-recv-code", app.p2p_code_input.downgrade())
                                                .size(InputSize::Md)
                                                .placeholder("e.g. VSS3Q4K"),
                                        ),
                                    )
                                    .child(
                                        Button::new("p2p-recv-go", "Receive")
                                            .variant(ButtonVariant::Soft)
                                            .size(ButtonSize::Md)
                                            .leading_icon(IconName::Download)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.start_p2p_receive_action(cx);
                                            })),
                                    ),
                            )
                    } else {
                        div()
                            .flex()
                            .items_center()
                            .gap(px(10.))
                            .child(
                                Button::new("p2p-send-file", "Choose File to Send")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Md)
                                    .leading_icon(IconName::Upload)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.start_p2p_send_action(cx);
                                    })),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(6.))
                                    .px(px(2.))
                                    .child(div().w(px(1.)).h(px(22.)).bg(theme.border_subtle))
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.))
                                            .text_color(theme.text_muted)
                                            .child("or"),
                                    ),
                            )
                            .child(
                                div().flex_1().min_w(px(160.)).child(
                                    Input::new("p2p-recv-code", app.p2p_code_input.downgrade())
                                        .size(InputSize::Md)
                                        .placeholder("Enter 7-char code (e.g. VSS3Q4K)"),
                                ),
                            )
                            .child(
                                Button::new("p2p-recv-go", "Receive")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Md)
                                    .leading_icon(IconName::Download)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.start_p2p_receive_action(cx);
                                    })),
                            )
                    })
                    .when_some(phone_beam_section, |d, s| d.child(s))
                    .when(!is_native, |d| {
                        d.child(
                            div()
                                .pt(px(8.))
                                .border_t_1()
                                .border_color(theme.border_subtle)
                                .font_family(theme.font_mono)
                                .text_size(px(11.))
                                .text_color(theme.text_muted)
                                .child("Tip: Open Pock Drive.app on Mac → Direct Send to scan its QR for Gigabit local Wi-Fi drops."),
                        )
                    }),
            );

            div()
                .flex()
                .flex_col()
                .gap(px(14.))
                .child(nearby_devices_card)
                .child(share_receive_card)
        }

        // ═══════════════════════════════════════════════════════════
        // TAB 2: SPEED & STATS (Responsive metrics + live graph)
        // ═══════════════════════════════════════════════════════════
        _ => {
            let stats_row = div()
                .flex()
                .flex_wrap()
                .gap(px(10.))
                .child(stat_tile("UPLOAD", format!("{up_speed:.1} MB/s"), format!("peak {up_peak:.1}"), cobalt, &theme))
                .child(stat_tile("DOWNLOAD", format!("{dn_speed:.1} MB/s"), format!("peak {dn_peak:.1}"), violet, &theme))
                .child(stat_tile("COMPLETED", format!("{done_count}"), format!("{} total", app.transfers.len()), theme.success, &theme));

            let chart_card = Card::new()
                .padding(px(if is_phone { 14. } else { 18. }))
                .child(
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
                                        .text_size(px(14.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child("Live Throughput"),
                                )
                                .child(
                                    Button::new("xfer-bench-btn", "Run 4 MB Test")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .leading_icon(IconName::Activity)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.transfers_tab = 0;
                                            this.upload_synthetic_sample(cx);
                                        })),
                                ),
                        )
                        .child(
                            TransferTelemetryChart::new(app.upload_history.clone(), app.download_history.clone())
                                .height(px(if is_phone { 148. } else { 184. })),
                        ),
                );

            div()
                .flex()
                .flex_col()
                .gap(px(14.))
                .child(stats_row)
                .child(chart_card)
        }
    };

    div()
        .flex()
        .flex_col()
        .gap(px(14.))
        .child(header)
        .when_some(lan_xfer_banner, |d, b| d.child(b))
        .when_some(friend_inbox_banner, |d, b| d.child(b))
        .child(tab_body)
}

fn stat_tile(label: &'static str, value: String, sub: String, color: Hsla, theme: &Theme) -> Div {
    div()
        .flex_1()
        .min_w(px(130.))
        .p(px(12.))
        .rounded(theme.radii.md)
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_subtle)
        .flex()
        .flex_col()
        .gap(px(3.))
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(10.5))
                .text_color(theme.text_muted)
                .child(label),
        )
        .child(
            div()
                .text_size(px(19.))
                .font_weight(FontWeight::BOLD)
                .text_color(color)
                .child(value),
        )
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.))
                .text_color(theme.text_secondary)
                .child(sub),
        )
}

fn format_telem(t: &RealTransfer) -> String {
    match t.status {
        TransferStatus::Completed => format!("Done · {}", format_bytes(t.total_bytes as i64)),
        TransferStatus::Failed => t.error.clone().unwrap_or_else(|| "Failed".into()),
        TransferStatus::Paused => "Paused".into(),
        TransferStatus::Hashing => "Hashing…".into(),
        TransferStatus::Converting => "Finalizing…".into(),
        TransferStatus::Uploading => {
            if t.speed_mbps > 0.01 {
                format!(
                    "{} / {} · {:.1} MB/s",
                    format_bytes(t.loaded_bytes as i64),
                    format_bytes(t.total_bytes as i64),
                    t.speed_mbps
                )
            } else {
                format!(
                    "{} / {}",
                    format_bytes(t.loaded_bytes as i64),
                    format_bytes(t.total_bytes as i64)
                )
            }
        }
    }
}
