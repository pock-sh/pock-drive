use gpui::{prelude::*, *};
use pock_ui::*;

use crate::browser_bridge::copy_to_clipboard;
use crate::{format_bytes, PockApp};

/// Settings -> Federation:
/// 1. Server Crypto Identity (Ed25519 `server_id` from `pock-crypto-core`) + Composable Auth & Mail Plugin + User Invites
/// 2. Server-to-Server Peering (`pock-peer://`), 1-click Federated Cross-Server Login, & Domain Folder Grants
/// 3. Zero-Knowledge Encrypted Mutual Backups (`POCKBKP v1` XChaCha20-Poly1305)
/// 4. Post-Quantum P2P Direct Transfer (`pock-core` X-Wing ML-KEM-768/X25519 + Ed25519 Device Certificate)
pub fn render(app: &mut PockApp, _window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    if app.federation_overview.is_none() && !app.federation_loading && app.federation_error.is_none() {
        app.fetch_federation_overview(cx);
    }

    let is_admin = app.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false);
    let Some(ov) = app.federation_overview.clone() else {
        if let Some(err) = app.federation_error.clone() {
            return div()
                .flex()
                .flex_col()
                .gap(px(12.))
                .child(
                    Card::new().padding(px(20.)).child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(10.))
                            .child(
                                div()
                                    .text_size(px(15.))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.danger)
                                    .child("Could not load Federation overview"),
                            )
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(12.))
                                    .text_color(theme.text_secondary)
                                    .child(err),
                            )
                            .child(
                                Button::new("fed-retry", "Retry")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(IconName::RefreshCw)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.fetch_federation_overview(cx);
                                    })),
                            ),
                    ),
                );
        }
        return div()
            .flex()
            .flex_col()
            .gap(px(12.))
            .child(
                ProcessingBanner::new("Loading Federation & Peers…")
                    .detail("Fetching server identity, paired peers, grants, and mutual backups."),
            );
    };

    // ---- 1. Server Cryptographic Identity + Composable Auth + Mail Plugin ----
    let srv = &ov.server;
    let short_pk = if srv.sign_pubkey.len() > 20 {
        format!("{}…{}", &srv.sign_pubkey[..10], &srv.sign_pubkey[srv.sign_pubkey.len() - 8..])
    } else {
        srv.sign_pubkey.clone()
    };
    let srv_id_copy = srv.server_id.clone();

    let identity_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(14.))
                .child(
                    div()
                        .flex()
                        .items_start()
                        .justify_between()
                        .flex_wrap()
                        .gap(px(12.))
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(4.))
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(8.))
                                        .child(icon(IconName::Lock, 16., theme.accent))
                                        .child(
                                            div()
                                                .font_family(theme.font_display)
                                                .text_size(px(16.))
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(theme.text_primary)
                                                .child(srv.display_name.clone()),
                                        )
                                        .child(Badge::new("Ed25519 Verified").tone(Tone::Accent).variant(BadgeVariant::Soft)),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .flex_wrap()
                                        .gap(px(8.))
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .text_color(theme.text_secondary)
                                        .child(format!("ID: {}", srv.server_id))
                                        .child(format!("· PubKey: {short_pk}"))
                                        .child(format!("· {}", srv.endpoint_url)),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .child(
                                    Button::new("fed-copy-id", "Copy Server ID")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Sm)
                                        .leading_icon(IconName::Copy)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            copy_to_clipboard(&srv_id_copy);
                                            this.push_toast("Copied", "Server cryptographic ID copied", Tone::Success, cx);
                                        })),
                                )
                                .when(is_admin, |d| {
                                    d.child(
                                        Button::new("fed-mk-peer-inv", "Create Peer Invite")
                                            .variant(ButtonVariant::Primary)
                                            .size(ButtonSize::Sm)
                                            .leading_icon(IconName::Link)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.create_peer_invite_action(cx);
                                            })),
                                    )
                                }),
                        ),
                )
                // Latest generated Peer Invite URI banner (copyable!)
                .when_some(app.latest_peer_invite.clone(), |d, inv| {
                    let uri_c = inv.uri.clone();
                    d.child(
                        div()
                            .flex()
                            .items_center()
                            .justify_between()
                            .gap(px(10.))
                            .p(px(10.))
                            .rounded(theme.radii.md)
                            .bg(theme.accent_soft)
                            .border_1()
                            .border_color(theme.accent_border)
                            .child(
                                div()
                                    .flex_1()
                                    .min_w_0()
                                    .truncate()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(theme.text_primary)
                                    .child(inv.uri),
                            )
                            .child(
                                Button::new("fed-copy-peer-uri", "Copy pock-peer://")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        copy_to_clipboard(&uri_c);
                                        this.push_toast("Copied", "Peer invite URI copied to clipboard", Tone::Success, cx);
                                    })),
                            ),
                    )
                })
                // Composable Auth Providers & Plugin Mail Strip
                .child(
                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .flex_wrap()
                        .gap(px(10.))
                        .pt(px(4.))
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .flex_wrap()
                                .gap(px(6.))
                                .child(
                                    div()
                                        .text_size(px(11.5))
                                        .text_color(theme.text_muted)
                                        .child("Auth Providers:"),
                                )
                                .child(Badge::new("Local Password (Default)").tone(Tone::Accent).variant(BadgeVariant::Soft))
                                .child(Badge::new("Federated Ed25519 SSO").tone(Tone::Accent).variant(BadgeVariant::Soft))
                                .child(
                                    Badge::new(if ov.auth.oidc { "OIDC · Active" } else { "OIDC · BYO Ready" })
                                        .tone(if ov.auth.oidc { Tone::Accent } else { Tone::Neutral })
                                        .variant(BadgeVariant::Outline),
                                )
                                .child(
                                    Badge::new(format!("Mail Plugin: {}", ov.auth.mail.provider))
                                        .tone(if ov.auth.mail.configured { Tone::Info } else { Tone::Neutral })
                                        .variant(BadgeVariant::Outline),
                                ),
                        )
                        .when(is_admin, |d| {
                            d.child(
                                Button::new("fed-mk-user-inv", "Create User Invite Link")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::User)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.create_user_invite_action(cx);
                                    })),
                            )
                        }),
                )
                // Optional editable Server Display Name row
                .when(is_admin, |d| {
                    d.child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .child(
                                div().flex_1().min_w(px(200.)).max_w(px(320.)).child(
                                    Input::new("fed-srv-name-in", app.fed_server_name_input.downgrade())
                                        .placeholder("Rename this Drive server…")
                                        .size(InputSize::Sm),
                                ),
                            )
                            .child(
                                Button::new("fed-save-name", "Save Name")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Sm)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.save_server_display_name_action(cx);
                                    })),
                            ),
                    )
                }),
        );

    // ---- 2. Peered Servers, Cross-Server Auth & Domain Folder Grants ----
    let mut peer_rows: Vec<AnyElement> = Vec::new();
    for (pi, peer) in ov.peers.iter().enumerate() {
        let sid_login = peer.server_id.clone();
        let ep_login = peer.endpoint_url.clone();
        let name_login = peer.display_name.clone();
        let pk_login = peer.sign_pubkey.clone();
        let sid_grant = peer.server_id.clone();
        let sid_bkp = peer.server_id.clone();
        let sid_del = peer.server_id.clone();
        let short_peer_pk = if peer.sign_pubkey.len() > 16 {
            format!("{}…", &peer.sign_pubkey[..14])
        } else {
            peer.sign_pubkey.clone()
        };

        peer_rows.push(
            div()
                .flex()
                .items_center()
                .justify_between()
                .flex_wrap()
                .gap(px(10.))
                .p(px(12.))
                .rounded(theme.radii.md)
                .bg(theme.bg_inset)
                .border_1()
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
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_size(px(13.5))
                                        .text_color(theme.text_primary)
                                        .child(peer.display_name.clone()),
                                )
                                .child(
                                    Badge::new(peer.trust_level.clone())
                                        .tone(if peer.trust_level == "trusted" { Tone::Accent } else { Tone::Warning })
                                        .variant(BadgeVariant::Soft),
                                )
                                .child(Badge::new(format!("{} grants", peer.grants_count)).variant(BadgeVariant::Outline)),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.))
                                .text_color(theme.text_muted)
                                .child(format!("{} · {} · key:{}", peer.server_id, peer.endpoint_url, short_peer_pk)),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(6.))
                        .child(
                            Button::new(("peer-sso", pi), "Sign In & Switch")
                                .variant(ButtonVariant::Primary)
                                .size(ButtonSize::Xs)
                                .leading_icon(IconName::ChevronRight)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.federated_login_to_peer(
                                        sid_login.clone(),
                                        name_login.clone(),
                                        ep_login.clone(),
                                        pk_login.clone(),
                                        cx,
                                    );
                                })),
                        )
                        .when(is_admin, |d| {
                            d.child(
                                Button::new(("peer-grant", pi), "Grant /public")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Folder)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.grant_default_folder_to_peer(sid_grant.clone(), "contributor".into(), cx);
                                    })),
                            )
                            .child(
                                Button::new(("peer-bkp", pi), "Create E2EE Backup")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Lock)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.create_default_mutual_backup(sid_bkp.clone(), cx);
                                    })),
                            )
                            .child(
                                Button::icon_only(("peer-del", pi), IconName::Trash)
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.delete_peer_action(sid_del.clone(), cx);
                                    })),
                            )
                        }),
                )
                .into_any_element(),
        );
    }

    let peers_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
        .child(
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
                                .font_family(theme.font_display)
                                .text_size(px(15.))
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child(format!("Peered Drive Domains ({})", ov.peers.len())),
                        )
                        .child(
                            div()
                                .text_size(theme.ty.sm)
                                .text_color(theme.text_secondary)
                                .child("Connect a friend's Pock Drive via their pock-peer:// invite URI to enable cross-server Ed25519 login, domain folder grants, and mutual encrypted backups."),
                        ),
                )
                .when(is_admin, |d| {
                    d.child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .child(
                                div().flex_1().min_w_0().child(
                                    Input::new("fed-peer-uri-in", app.fed_peer_uri_input.downgrade())
                                        .placeholder("Paste pock-peer://… URI or remote server URL…")
                                        .size(InputSize::Sm),
                                ),
                            )
                            .child(
                                Button::new("fed-connect-peer", "Connect Peer")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Sm)
                                    .leading_icon(IconName::Link)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.connect_peer_from_input(cx);
                                    })),
                            ),
                    )
                })
                .when(peer_rows.is_empty(), |d| {
                    d.child(
                        div()
                            .p(px(12.))
                            .rounded(theme.radii.md)
                            .bg(theme.bg_inset)
                            .text_size(px(12.))
                            .text_color(theme.text_muted)
                            .child("No peered servers yet. Generate a Peer Invite above or paste a friend's pock-peer:// URI to link Drives."),
                    )
                })
                .children(peer_rows)
                .when(!ov.grants.is_empty(), |d| {
                    d.child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(6.))
                            .pt(px(6.))
                            .child(
                                div()
                                    .text_size(px(11.5))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_muted)
                                    .child(format!("DOMAIN FOLDER GRANTS ({})", ov.grants.len())),
                            )
                            .children(ov.grants.iter().enumerate().map(|(gi, g)| {
                                let gid = g.id.clone();
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .px(px(10.))
                                    .py(px(7.))
                                    .rounded(theme.radii.sm)
                                    .bg(theme.bg_inset)
                                    .text_size(px(12.))
                                    .child(format!(
                                        "{}  ←  {} ({}, {})",
                                        g.folder_label,
                                        if g.peer_name.is_empty() { &g.peer_server_id } else { &g.peer_name },
                                        g.scope_type,
                                        g.role
                                    ))
                                    .when(is_admin, |x| {
                                        x.child(
                                            Button::icon_only(("pg-del", gi), IconName::X)
                                                .variant(ButtonVariant::Ghost)
                                                .size(ButtonSize::Xs)
                                                .on_click(cx.listener(move |this, _, _, cx| {
                                                    this.delete_peer_grant_action(gid.clone(), cx);
                                                })),
                                        )
                                    })
                            })),
                    )
                }),
        );

    // ---- 3. Zero-Knowledge Encrypted Mutual Backups (`POCKBKP v1`) ----
    let backups_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(10.))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .child(icon(IconName::Lock, 15., theme.accent))
                        .child(
                            div()
                                .font_family(theme.font_display)
                                .text_size(px(15.))
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child(format!("Mutual Encrypted Backups ({})", ov.backups.len())),
                        )
                        .child(Badge::new("POCKBKP v1 · XChaCha20-Poly1305").tone(Tone::Accent).variant(BadgeVariant::Soft)),
                )
                .child(
                    div()
                        .text_size(theme.ty.sm)
                        .text_color(theme.text_secondary)
                        .child("Files are encrypted locally with your server's HKDF-derived backup key before leaving this host, so peered Drives store only blind authenticated ciphertext blobs."),
                )
                .when(ov.backups.is_empty(), |d| {
                    d.child(
                        div()
                            .p(px(12.))
                            .rounded(theme.radii.md)
                            .bg(theme.bg_inset)
                            .text_size(px(12.))
                            .text_color(theme.text_muted)
                            .child("No mutual backup jobs yet. Peer a server above and click 'Create E2EE Backup'."),
                    )
                })
                .children(ov.backups.iter().enumerate().map(|(bi, b)| {
                    let bid = b.id.clone();
                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(10.))
                        .p(px(10.))
                        .rounded(theme.radii.md)
                        .bg(theme.bg_inset)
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
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_size(px(13.))
                                                .text_color(theme.text_primary)
                                                .child(b.name.clone()),
                                        )
                                        .child(Badge::new(b.status.clone()).tone(if b.status == "done" { Tone::Accent } else { Tone::Info }).variant(BadgeVariant::Soft)),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child(format!(
                                            "{}/{} → {} ({}) · {} files · {} · {}",
                                            b.source_mount,
                                            b.source_rel,
                                            if b.peer_name.is_empty() { &b.peer_server_id } else { &b.peer_name },
                                            b.target_subdir,
                                            b.files_synced,
                                            format_bytes(b.bytes_synced),
                                            b.last_message
                                        )),
                                ),
                        )
                        .when(is_admin, |d| {
                            let bid_v = bid.clone();
                            let bid_r = bid.clone();
                            let bid_s = bid.clone();
                            let cur_sched = b.schedule_interval_mins;
                            let sched_lbl = match cur_sched {
                                60 => "Hourly",
                                1440 => "Daily",
                                10080 => "Weekly",
                                _ => "Manual",
                            };
                            d.child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(5.))
                                    .child(
                                        Button::new(("bkp-sched", bi), format!("Sched: {sched_lbl}"))
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.cycle_backup_schedule_action(bid_s.clone(), cur_sched, cx);
                                            })),
                                    )
                                    .child(
                                        Button::new(("bkp-verify", bi), "Verify")
                                            .variant(ButtonVariant::Outline)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.verify_mutual_backup_action(bid_v.clone(), cx);
                                            })),
                                    )
                                    .child(
                                        Button::new(("bkp-restore", bi), "Restore")
                                            .variant(ButtonVariant::Soft)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.restore_mutual_backup_action(bid_r.clone(), cx);
                                            })),
                                    )
                                    .child(
                                        Button::new(("bkp-run", bi), "Sync Now")
                                            .variant(ButtonVariant::Primary)
                                            .size(ButtonSize::Xs)
                                            .leading_icon(IconName::RefreshCw)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.run_mutual_backup_action(bid.clone(), cx);
                                            })),
                                    ),
                            )
                        })
                })),
        );

    // ---- 4. Post-Quantum P2P Direct Transfer (pock-core X-Wing + Device Certificate) ----
    let dev_fp = app.local_device_fingerprint();
    let cert_badge = if app.device_cert.is_some() {
        "Certified by Home Server"
    } else {
        "Uncertified (click Certify)"
    };
    let p2p_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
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
                                .child(icon(IconName::Sparkles, 15., theme.accent))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(15.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child("Post-Quantum P2P Device Identity"),
                                )
                                .child(Badge::new("pock-core · X-Wing + Ed25519").tone(Tone::Accent).variant(BadgeVariant::Soft))
                                .child(Badge::new(cert_badge).tone(if app.device_cert.is_some() { Tone::Accent } else { Tone::Neutral }).variant(BadgeVariant::Outline)),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(6.))
                                .child(
                                    Button::new("p2p-certify", "Certify This Device")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .leading_icon(IconName::Lock)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.certify_local_device_action(cx);
                                        })),
                                )
                                .child(
                                    Button::new("p2p-create-offer", "Start P2P Drop Session")
                                        .variant(ButtonVariant::Primary)
                                        .size(ButtonSize::Xs)
                                        .leading_icon(IconName::Upload)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.create_p2p_demo_session(cx);
                                        })),
                                ),
                        ),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child(format!("Device Key Fingerprint (Ed25519 + ML-KEM-768/X25519): {dev_fp}")),
                )
                .when(!ov.p2p_sessions.is_empty(), |d| {
                    d.child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(5.))
                            .children(ov.p2p_sessions.iter().take(5).map(|ps| {
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .px(px(10.))
                                    .py(px(6.))
                                    .rounded(theme.radii.sm)
                                    .bg(theme.bg_inset)
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .child(format!("Code: {} · {} ({}) · from {}", ps.code, ps.file_name, format_bytes(ps.file_size), ps.sender_handle))
                                    .child(Badge::new(ps.status.clone()).tone(Tone::Info).variant(BadgeVariant::Soft))
                            })),
                    )
                }),
        );

    // ---- 5. Pluggable Mail Provider (Zero-Dep Default + SMTP / Cloudflare / Resend / Webhook) ----
    let active_mail = if app.mail_provider_choice.is_empty() {
        ov.auth.mail.provider.clone()
    } else {
        app.mail_provider_choice.clone()
    };
    let mail_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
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
                                .child(icon(IconName::Share, 15., theme.accent))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(15.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child("Mail Provider Plugin"),
                                )
                                .child(Badge::new(format!("Active: {active_mail}")).tone(Tone::Accent).variant(BadgeVariant::Soft)),
                        )
                        .when(is_admin, |d| {
                            d.child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(6.))
                                    .child(
                                        Button::new("mail-test-btn", "Test Delivery")
                                            .variant(ButtonVariant::Outline)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.test_mail_provider_action(cx);
                                            })),
                                    )
                                    .child(
                                        Button::new("mail-save-btn", "Save Mail Plugin")
                                            .variant(ButtonVariant::Primary)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.save_mail_provider_action(cx);
                                            })),
                                    ),
                            )
                        }),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .flex_wrap()
                        .gap(px(6.))
                        .children(["none", "smtp", "cloudflare", "resend", "webhook"].into_iter().enumerate().map(|(pi, prov)| {
                            let selected = active_mail == prov;
                            let p_str = prov.to_string();
                            Button::new(("mail-prov", pi), prov)
                                .variant(if selected { ButtonVariant::Soft } else { ButtonVariant::Ghost })
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.mail_provider_choice = p_str.clone();
                                    cx.notify();
                                }))
                        })),
                )
                .when(active_mail != "none", |d| {
                    d.child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .child(div().flex_1().child(Input::new("mail-from", app.mail_from_input.downgrade()).size(InputSize::Sm).placeholder("From address (e.g. drive@yourdomain.com)")))
                            .child(div().flex_1().child(Input::new("mail-ep", app.mail_endpoint_input.downgrade()).size(InputSize::Sm).placeholder("SMTP host:port or Webhook / API endpoint..."))),
                    )
                }),
        );


    // ---- 6. Integrated Virtual Disk Mounts (Native Desktop Finder/Files + WebDAV URL) ----
    let native_mode = crate::disk_mount::is_native_desktop();
    let mounts_list = app.mounted_disks.clone();
    let disk_mounts_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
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
                                .child(icon(IconName::Folder, 15., theme.accent))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(15.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child("Integrated Virtual Disk Mounts"),
                                )
                                .child(Badge::new(if native_mode { "Native macOS / Linux Mount" } else { "WebDAV · Finder ⌘K Ready" }).tone(Tone::Accent).variant(BadgeVariant::Soft)),
                        )
                        .child(
                            Button::new("mount-active-srv", if native_mode { "Mount Active Drive in Finder" } else { "Copy Authenticated Finder ⌘K URL" })
                                .variant(ButtonVariant::Primary)
                                .size(ButtonSize::Xs)
                                .leading_icon(IconName::Folder)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.mount_active_server_disk_action(cx);
                                })),
                        ),
                )
                .child(
                    div()
                        .text_size(px(12.))
                        .text_color(theme.text_muted)
                        .child(if native_mode {
                            "Mount your Home Drive or any peered friend's Drive directly as a native Finder volume using scoped odt_ mount tokens."
                        } else {
                            "Mints a scoped odt_ WebDAV mount URL for macOS Finder (⌘K) or Linux Files — or run `pock-desktop` for 1-click integrated OS mounting."
                        }),
                )
                .when(!mounts_list.is_empty(), |d| {
                    d.child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(6.))
                            .children(mounts_list.into_iter().enumerate().map(|(mi, m)| {
                                let mp_open = m.mount_point.clone();
                                let mp_unmount = m.mount_point.clone();
                                let sid = m.server_id.clone();
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .flex_wrap()
                                    .gap(px(8.))
                                    .px(px(12.))
                                    .py(px(8.))
                                    .rounded(theme.radii.md)
                                    .bg(theme.bg_inset)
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
                                                    .child(div().text_size(px(12.5)).font_weight(FontWeight::MEDIUM).text_color(theme.text_primary).child(m.display_name))
                                                    .child(Badge::new(if m.mounted { "Mounted" } else { "Copied" }).tone(if m.mounted { Tone::Accent } else { Tone::Neutral }).variant(BadgeVariant::Soft)),
                                            )
                                            .child(div().font_family(theme.font_mono).text_size(px(11.)).text_color(theme.text_muted).child(format!("{} · {}", m.mount_point, m.status_msg))),
                                    )
                                    .when(m.mounted, |dd| {
                                        dd.child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .gap(px(6.))
                                                .child(
                                                    Button::new(("mount-open", mi), "Open in Finder")
                                                        .variant(ButtonVariant::Soft)
                                                        .size(ButtonSize::Xs)
                                                        .on_click(cx.listener(move |_, _, _, _| {
                                                            crate::disk_mount::open_mount_in_os(&mp_open);
                                                        })),
                                                )
                                                .child(
                                                    Button::new(("mount-unmount", mi), "Unmount")
                                                        .variant(ButtonVariant::Ghost)
                                                        .size(ButtonSize::Xs)
                                                        .on_click(cx.listener(move |this, _, _, cx| {
                                                            this.unmount_disk_action(sid.clone(), mp_unmount.clone(), cx);
                                                        })),
                                                ),
                                        )
                                    })
                            })),
                    )
                }),
        );

    // ---- 7. WebAuthn Passkeys (Touch ID / YubiKey / Hardware Keys) ----
    let passkeys = app.passkeys.clone();
    let passkeys_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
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
                                .child(icon(IconName::Lock, 15., theme.accent))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(15.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(format!("WebAuthn Passkeys ({})", passkeys.len())),
                                )
                                .child(Badge::new("Touch ID · YubiKey · ES256 / Ed25519").tone(Tone::Accent).variant(BadgeVariant::Soft)),
                        )
                        .child(
                            Button::new("passkey-register-btn", "Register Passkey")
                                .variant(ButtonVariant::Primary)
                                .size(ButtonSize::Xs)
                                .leading_icon(IconName::Lock)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.register_passkey_action(cx);
                                })),
                        ),
                )
                .child(
                    div()
                        .text_size(px(12.))
                        .text_color(theme.text_muted)
                        .child("Passwordless hardware authentication verified directly against stored SPKI ES256/Ed25519 public keys with sign-counter rollback protection."),
                )
                .when(!passkeys.is_empty(), |d| {
                    d.child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(5.))
                            .children(passkeys.into_iter().enumerate().map(|(ki, pk)| {
                                let pid = pk.id.clone();
                                let alg_lbl = if pk.pubkey_alg == -8 { "Ed25519" } else { "ES256" };
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .px(px(10.))
                                    .py(px(6.))
                                    .rounded(theme.radii.sm)
                                    .bg(theme.bg_inset)
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(8.))
                                            .child(div().text_size(px(12.5)).text_color(theme.text_primary).child(pk.label))
                                            .child(Badge::new(alg_lbl).tone(Tone::Info).variant(BadgeVariant::Soft))
                                            .child(div().font_family(theme.font_mono).text_size(px(11.)).text_color(theme.text_muted).child(format!("uses: {}", pk.sign_count))),
                                    )
                                    .child(
                                        Button::new(("pk-del", ki), "Revoke")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.delete_passkey_action(pid.clone(), cx);
                                            })),
                                    )
                            })),
                    )
                }),
        );

    // ---- 8. Client-Side Zero-Knowledge Personal Vaults (POCKVLT v1 · XChaCha20-Poly1305) ----
    let vaults = app.vault_folders.clone();
    let unlocked_ids: std::collections::HashSet<String> = app.unlocked_vault_keys.keys().cloned().collect();
    let vaults_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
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
                                .child(icon(IconName::Lock, 15., theme.accent))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(15.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(format!("Zero-Knowledge Personal Vaults ({})", vaults.len())),
                                )
                                .child(Badge::new("POCKVLT v1 · Client-Side E2EE").tone(Tone::Accent).variant(BadgeVariant::Soft)),
                        )
                        .child(
                            Button::new("vault-lock-cur", "Lock Current Folder as E2EE Vault")
                                .variant(ButtonVariant::Soft)
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.enable_vault_current_folder_action(cx);
                                })),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .child(
                            div()
                                .flex_1()
                                .child(Input::new("vault-pass-in", app.vault_pass_input.downgrade()).placeholder("Vault passphrase (local RAM only)").size(InputSize::Sm).password(!app.show_account_pw, cx.listener(|this, _, _, cx| { this.show_account_pw = !this.show_account_pw; cx.notify(); }))),
                        ),
                )
                .when(!vaults.is_empty(), |d| {
                    d.child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(5.))
                            .children(vaults.into_iter().enumerate().map(|(vi, v)| {
                                let is_open = unlocked_ids.contains(&v.folder_id);
                                let fid_u = v.folder_id.clone();
                                let fid_l = v.folder_id.clone();
                                let salt_u = v.salt_b64.clone();
                                let tok_u = v.verify_token_b64.clone();
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_between()
                                    .px(px(10.))
                                    .py(px(6.))
                                    .rounded(theme.radii.sm)
                                    .bg(theme.bg_inset)
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(8.))
                                            .child(div().font_family(theme.font_mono).text_size(px(11.5)).text_color(theme.text_primary).child(format!("Folder {}", &v.folder_id[..v.folder_id.len().min(12)])))
                                            .child(Badge::new(if is_open { "Unlocked in RAM" } else { "Locked" }).tone(if is_open { Tone::Accent } else { Tone::Neutral }).variant(BadgeVariant::Soft)),
                                    )
                                    .child(if is_open {
                                        Button::new(("vlt-lock", vi), "Lock Now")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.lock_vault_folder_action(fid_l.clone(), cx);
                                            }))
                                    } else {
                                        Button::new(("vlt-unlock", vi), "Unlock")
                                            .variant(ButtonVariant::Primary)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.unlock_vault_folder_action(fid_u.clone(), salt_u.clone(), tok_u.clone(), cx);
                                            }))
                                    })
                            })),
                    )
                }),
        );


    // ---- Direct Multi-Server Connection (Any Standalone Drive URL + Login) ----
    let direct_connect_card = Card::new()
        .elevation(Elevation::Flat)
        .padding(px(20.))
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
                                .child(icon(IconName::Cloud, 15., theme.accent))
                                .child(
                                    div()
                                        .font_family(theme.font_display)
                                        .text_size(px(15.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child("Add Standalone Drive Server"),
                                )
                                .child(Badge::new("Direct Multi-Server · No Peering Required").tone(Tone::Accent).variant(BadgeVariant::Soft)),
                        )
                        .child(
                            Button::new("direct-srv-connect", "Connect & Switch")
                                .variant(ButtonVariant::Primary)
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.direct_connect_server_action(cx);
                                })),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .flex_wrap()
                        .gap(px(8.))
                        .child(div().flex_1().min_w(px(220.)).child(Input::new("dir-srv-url", app.direct_srv_url_input.downgrade()).placeholder("https://other-drive.example.com").size(InputSize::Sm)))
                        .child(div().flex_1().min_w(px(130.)).child(Input::new("dir-srv-user", app.direct_srv_user_input.downgrade()).placeholder("Username").size(InputSize::Sm)))
                        .child(div().flex_1().min_w(px(140.)).child(Input::new("dir-srv-pw", app.direct_srv_pw_input.downgrade()).placeholder("Password").size(InputSize::Sm).password(!app.show_login_pw, cx.listener(|this, _, _, cx| { this.show_login_pw = !this.show_login_pw; cx.notify(); })))),
                ),
        );

    div()
        .flex()
        .flex_col()
        .gap(px(16.))
        .child(identity_card)
        .child(peers_card)
        .child(direct_connect_card)
        .child(backups_card)
        .child(p2p_card)
        .child(mail_card)
        .child(disk_mounts_card)
        .child(passkeys_card)
        .child(vaults_card)
}
