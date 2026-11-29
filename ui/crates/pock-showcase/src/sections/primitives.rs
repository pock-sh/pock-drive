use gpui::{prelude::*, *};
use pock_ui::*;

use crate::Showcase;

pub fn render_buttons(s: &mut Showcase, _window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let spin_phase = if s.demo_loading {
        loop_phase(1.0, s.origin, cx)
    } else {
        0.
    };

    div()
        .flex()
        .flex_col()
        .gap(theme.sp(24.))
        .child(section_heading(
            "Buttons and actions",
            "Six semantic variants, four density-aware sizes, active press feedback, icon clusters, and live loading pulse.",
            cx,
        ))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(12.))
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Variants"),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(10.))
                        .child(
                            Button::new("bv-primary", "Upload files")
                                .variant(ButtonVariant::Primary)
                                .leading_icon(IconName::Upload)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.push_toast("Upload ready", "Select files to stream directly to disk.", Tone::Accent, cx);
                                })),
                        )
                        .child(
                            Button::new("bv-secondary", "New folder")
                                .variant(ButtonVariant::Secondary)
                                .leading_icon(IconName::FolderPlus)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.push_toast("Folder created", "Added a new folder in current directory.", Tone::Neutral, cx);
                                })),
                        )
                        .child(
                            Button::new("bv-soft", "Share link")
                                .variant(ButtonVariant::Soft)
                                .leading_icon(IconName::Link),
                        )
                        .child(
                            Button::new("bv-outline", "Download")
                                .variant(ButtonVariant::Outline)
                                .leading_icon(IconName::Download),
                        )
                        .child(
                            Button::new("bv-ghost", "Inspect")
                                .variant(ButtonVariant::Ghost)
                                .leading_icon(IconName::Eye),
                        )
                        .child(
                            Button::new("bv-danger", "Move to trash")
                                .variant(ButtonVariant::Danger)
                                .leading_icon(IconName::Trash)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.push_toast("Moved to trash", "Recoverable from trash for 30 days.", Tone::Danger, cx);
                                })),
                        ),
                ),
        )
        .child(divider(cx))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(12.))
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Sizes, loading, and disabled states"),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(10.))
                        .child(Button::new("bs-xs", "Extra small").variant(ButtonVariant::Secondary).size(ButtonSize::Xs))
                        .child(Button::new("bs-sm", "Small").variant(ButtonVariant::Secondary).size(ButtonSize::Sm))
                        .child(Button::new("bs-md", "Medium").variant(ButtonVariant::Secondary).size(ButtonSize::Md))
                        .child(Button::new("bs-lg", "Large").variant(ButtonVariant::Secondary).size(ButtonSize::Lg))
                        .child(
                            Button::new(
                                "bs-loading",
                                if s.demo_loading { "Syncing" } else { "Start sync" },
                            )
                            .variant(ButtonVariant::Soft)
                            .loading(s.demo_loading, spin_phase)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.demo_loading = !this.demo_loading;
                                cx.notify();
                            })),
                        )
                        .child(
                            Button::new("bs-disabled", "Disabled")
                                .variant(ButtonVariant::Outline)
                                .disabled(true),
                        ),
                ),
        )
        .child(divider(cx))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(12.))
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Toolbar button groups"),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(14.))
                        .child(
                            ButtonGroup::new()
                                .child(
                                    Button::icon_only("bg-list", IconName::List)
                                        .size(ButtonSize::Sm)
                                        .selected(s.toolbar_mode == 0)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.toolbar_mode = 0;
                                            cx.notify();
                                        })),
                                )
                                .child(
                                    Button::icon_only("bg-grid", IconName::Grid)
                                        .size(ButtonSize::Sm)
                                        .selected(s.toolbar_mode == 1)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.toolbar_mode = 1;
                                            cx.notify();
                                        })),
                                )
                                .child(
                                    Button::icon_only("bg-layers", IconName::Layers)
                                        .size(ButtonSize::Sm)
                                        .selected(s.toolbar_mode == 2)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.toolbar_mode = 2;
                                            cx.notify();
                                        })),
                                ),
                        )
                        .child(
                            ButtonGroup::new()
                                .child(Button::icon_only("bg-star", IconName::Star).size(ButtonSize::Sm))
                                .child(Button::icon_only("bg-pin", IconName::Pin).size(ButtonSize::Sm))
                                .child(Button::icon_only("bg-tag", IconName::Tag).size(ButtonSize::Sm))
                                .child(Button::icon_only("bg-share", IconName::Share).size(ButtonSize::Sm)),
                        )
                        .child(
                            Button::icon_only("bg-plus", IconName::Plus)
                                .variant(ButtonVariant::Primary)
                                .pill(true),
                        ),
                ),
        )
}

pub fn render_controls(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let sw1 = s.switch_sync.sample(window, cx);
    let sw2 = s.switch_rosetta.sample(window, cx);
    let sw3 = s.switch_webhooks.sample(window, cx);
    let seg_pos = s.ctrl_seg_anim.sample(window, cx);
    let tab_pos = s.ctrl_tab_anim.sample(window, cx);
    let slider_val = s.zoom_slider.sample(window, cx);
    let zoom_pct = (80. + slider_val * 80.).round() as i32;

    let folder_focused = s.folder_input.focus_handle(cx).is_focused(window);
    let folder_text = s.folder_input.read(cx).as_str().to_string();
    let folder_error = if folder_text.contains('/') {
        Some("Folder names cannot contain '/' characters.")
    } else {
        None
    };

    div()
        .flex()
        .flex_col()
        .gap(theme.sp(24.))
        .child(section_heading(
            "Inputs and controls",
            "Focus-ring inputs, spring switches, checkboxes, interactive sliders, radio cards, and gliding segmented toggles.",
            cx,
        ))
        .child(
            div()
                .flex()
                .gap(px(28.))
                .flex_wrap()
                .items_start()
                .child(
                    div()
                        .flex_1()
                        .min_w(px(320.))
                        .flex()
                        .flex_col()
                        .gap(px(16.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Text fields and sliders"),
                        )
                        .child({
                            let mut inp = Input::new("ctrl-folder-input", s.folder_input.downgrade())
                                .label("Folder name")
                                .helper("Type a '/' character to see live error validation.")
                                .leading_icon(IconName::Folder)
                                .placeholder("Architecture 2026")
                                .focused(folder_focused)
                                .has_value(!folder_text.is_empty())
                                .on_clear(cx.listener(|this, _, _, cx| {
                                    this.folder_input.update(cx, |st, cx| st.emplace("", cx));
                                    cx.notify();
                                }));
                            if let Some(err) = folder_error {
                                inp = inp.error(err);
                            }
                            inp
                        })
                        .child(
                            Input::new("ctrl-search-pill", s.search_input.downgrade())
                                .label("Global drive search")
                                .pill(true)
                                .leading_icon(IconName::Search)
                                .placeholder("Search files, tags, or passages")
                                .shortcut(vec!["⌘", "K"])
                                .focused(s.search_input.focus_handle(cx).is_focused(window))
                                .has_value(!s.search_input.read(cx).as_str().is_empty()),
                        )
                        .child(
                            Slider::new("zoom-slider", slider_val)
                                .label("Thumbnail scale", format!("{zoom_pct}%"))
                                .steps(9)
                                .on_change(cx.listener(|this, &target, _, cx| {
                                    this.zoom_slider.set_target(target, cx);
                                    cx.notify();
                                })),
                        ),
                )
                .child(
                    div()
                        .flex_1()
                        .min_w(px(320.))
                        .flex()
                        .flex_col()
                        .gap(px(16.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Spring switches and checkboxes"),
                        )
                        .child(
                            Switch::new("sw-sync", sw1)
                                .label("Instant LAN and Tailscale sync")
                                .description("Stream changes over SSE with embedded SQLite WAL.")
                                .on_toggle(cx.listener(|this, _, _, cx| {
                                    let next = if this.switch_sync.target() > 0.5 { 0. } else { 1. };
                                    this.switch_sync.set_target(next, cx);
                                    cx.notify();
                                })),
                        )
                        .child(
                            Switch::new("sw-rosetta", sw2)
                                .label("Modular Rosetta 3D previews")
                                .description("Load USD and Revit WASM renderer on demand when present.")
                                .on_toggle(cx.listener(|this, _, _, cx| {
                                    let next = if this.switch_rosetta.target() > 0.5 { 0. } else { 1. };
                                    this.switch_rosetta.set_target(next, cx);
                                    cx.notify();
                                })),
                        )
                        .child(
                            Switch::new("sw-webhooks", sw3)
                                .label("Signed webhook delivery")
                                .description("Dispatch HMAC-SHA256 events for uploads and share links.")
                                .on_toggle(cx.listener(|this, _, _, cx| {
                                    let next = if this.switch_webhooks.target() > 0.5 { 0. } else { 1. };
                                    this.switch_webhooks.set_target(next, cx);
                                    cx.notify();
                                })),
                        )
                        .child(divider(cx))
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .gap(px(16.))
                                .child(
                                    Checkbox::new("chk-1", s.check_a)
                                        .label("Verify SHA-256")
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.check_a = match this.check_a {
                                                CheckState::Checked => CheckState::Unchecked,
                                                _ => CheckState::Checked,
                                            };
                                            cx.notify();
                                        })),
                                )
                                .child(
                                    Checkbox::new("chk-2", s.check_b)
                                        .label("Partial selection")
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.check_b = match this.check_b {
                                                CheckState::Indeterminate => CheckState::Checked,
                                                CheckState::Checked => CheckState::Unchecked,
                                                CheckState::Unchecked => CheckState::Indeterminate,
                                            };
                                            cx.notify();
                                        })),
                                )
                                .child(
                                    Checkbox::new("chk-3", CheckState::Unchecked)
                                        .label("Disabled")
                                        .disabled(true),
                                ),
                        ),
                ),
        )
        .child(divider(cx))
        .child(
            div()
                .flex()
                .gap(px(28.))
                .flex_wrap()
                .items_start()
                .child(
                    div()
                        .flex_1()
                        .min_w(px(320.))
                        .flex()
                        .flex_col()
                        .gap(px(16.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Gliding segmented controls and tabs"),
                        )
                        .child(
                            SegmentedControl::new(
                                "ctrl-seg",
                                vec![
                                    SegmentItem::new("Local disk").icon(IconName::HardDrive),
                                    SegmentItem::new("Cloud R2").icon(IconName::Cloud),
                                    SegmentItem::new("Hybrid").icon(IconName::Layers),
                                ],
                                s.ctrl_seg,
                                seg_pos,
                            )
                            .item_width(114.)
                            .on_select(cx.listener(|this, &i, _, cx| {
                                this.ctrl_seg = i;
                                this.ctrl_seg_anim.set_target(i as f32, cx);
                                cx.notify();
                            })),
                        )
                        .child(
                            TabBar::new(
                                "ctrl-tabs",
                                vec![
                                    SegmentItem::new("Files").icon(IconName::File).count(42),
                                    SegmentItem::new("Tags").icon(IconName::Tag).count(14),
                                    SegmentItem::new("Activity").icon(IconName::Bell).count(3),
                                ],
                                s.ctrl_tab,
                                tab_pos,
                            )
                            .tab_width(120.)
                            .on_select(cx.listener(|this, &i, _, cx| {
                                this.ctrl_tab = i;
                                this.ctrl_tab_anim.set_target(i as f32, cx);
                                cx.notify();
                            })),
                        ),
                )
                .child(
                    div()
                        .flex_1()
                        .min_w(px(320.))
                        .flex()
                        .flex_col()
                        .gap(px(10.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Database backend selector"),
                        )
                        .child(
                            RadioOption::new("rad-sqlite", s.db_choice == 0, "SQLite (default)")
                                .description("Zero-Docker embedded pure-Go WAL database.")
                                .on_select(cx.listener(|this, _, _, cx| {
                                    this.db_choice = 0;
                                    cx.notify();
                                })),
                        )
                        .child(
                            RadioOption::new("rad-libsql", s.db_choice == 1, "libSQL / Turso")
                                .description("Edge-replicated SQLite over libsql://.")
                                .on_select(cx.listener(|this, _, _, cx| {
                                    this.db_choice = 1;
                                    cx.notify();
                                })),
                        )
                        .child(
                            RadioOption::new("rad-pg", s.db_choice == 2, "PostgreSQL + pgvector")
                                .description("Multi-node server with native vector HNSW search.")
                                .on_select(cx.listener(|this, _, _, cx| {
                                    this.db_choice = 2;
                                    cx.notify();
                                })),
                        ),
                ),
        )
}

pub fn render_data_drive(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let upload_val = s.upload_progress.sample(window, cx);
    let shimmer = if s.upload_progress.is_animating(cx) {
        Some(loop_phase(1.1, s.origin, cx))
    } else {
        None
    };

    let mut active_bar = ProgressBar::new(upload_val)
        .tone(Tone::Accent)
        .label(
            "tower-revit-export.usdz",
            format!("{}% uploaded", (upload_val * 100.).round() as i32),
        );
    if let Some(phase) = shimmer {
        active_bar = active_bar.shimmer(phase);
    }

    div()
        .flex()
        .flex_col()
        .gap(theme.sp(24.))
        .child(section_heading(
            "Data and Drive items",
            "Semantic status cells, structured key:value tag chips, collaborator stacks, keycaps, and progress meters.",
            cx,
        ))
        .child(
            div()
                .flex()
                .gap(px(28.))
                .flex_wrap()
                .items_start()
                .child(
                    div()
                        .flex_1()
                        .min_w(px(320.))
                        .flex()
                        .flex_col()
                        .gap(px(14.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Semantic status and Drive tag chips"),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .gap(px(8.))
                                .child(Badge::new("SHA-256 verified").tone(Tone::Success).icon(IconName::CheckCircle))
                                .child(Badge::new("Indexing").tone(Tone::Accent).dot(true))
                                .child(Badge::new("Expiring link").tone(Tone::Warning).dot(true))
                                .child(Badge::new("Restricted").tone(Tone::Danger).icon(IconName::Lock))
                                .child(Badge::new("Solid").tone(Tone::Accent).variant(BadgeVariant::Solid))
                                .child(Badge::new("Outline").tone(Tone::Info).variant(BadgeVariant::Outline)),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .gap(px(8.))
                                .children(s.demo_tags.iter().cloned().enumerate().map(|(i, tag)| {
                                    TagChip::parse(("dtag", i), &tag)
                                        .tone(match i % 4 {
                                            0 => Tone::Accent,
                                            1 => Tone::Success,
                                            2 => Tone::Info,
                                            _ => Tone::Neutral,
                                        })
                                        .on_remove(cx.listener(move |this, _, _, cx| {
                                            if i < this.demo_tags.len() {
                                                let removed = this.demo_tags.remove(i);
                                                this.push_toast(
                                                    "Tag removed",
                                                    format!("Removed '{removed}'"),
                                                    Tone::Neutral,
                                                    cx,
                                                );
                                            }
                                            cx.notify();
                                        }))
                                }))
                                .when(s.demo_tags.len() < 4, |d| {
                                    d.child(
                                        Button::new("restore-tags", "Restore tags")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .leading_icon(IconName::RefreshCw)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.reset_demo_tags();
                                                cx.notify();
                                            })),
                                    )
                                }),
                        ),
                )
                .child(
                    div()
                        .flex_1()
                        .min_w(px(320.))
                        .flex()
                        .flex_col()
                        .gap(px(14.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Avatars and keyboard shortcuts"),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(12.))
                                .flex_wrap()
                                .child(Avatar::new("Harrison B").size(AvatarSize::Lg).online(true))
                                .child(Avatar::new("Maya Chen").size(AvatarSize::Md).online(true))
                                .child(Avatar::new("Liam Ross").size(AvatarSize::Sm))
                                .child(v_divider(cx))
                                .child(
                                    AvatarStack::new([
                                        "Harrison B",
                                        "Maya Chen",
                                        "Liam Ross",
                                        "Elena Vance",
                                        "Noah Patel",
                                        "Sora Kim",
                                    ])
                                    .max_visible(4),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(16.))
                                .flex_wrap()
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(6.))
                                        .text_size(theme.ty.sm)
                                        .text_color(theme.text_secondary)
                                        .child("Quick search")
                                        .child(Kbd::chord(["⌘", "K"])),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(6.))
                                        .text_size(theme.ty.sm)
                                        .text_color(theme.text_secondary)
                                        .child("New folder")
                                        .child(Kbd::chord(["⇧", "N"])),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(6.))
                                        .text_size(theme.ty.sm)
                                        .text_color(theme.text_secondary)
                                        .child("Dismiss")
                                        .child(Kbd::new("Esc")),
                                ),
                        ),
                ),
        )
        .child(divider(cx))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(14.))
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
                                .child("Transfer and indexing progress"),
                        )
                        .child(
                            div()
                                .flex()
                                .gap(px(6.))
                                .child(
                                    Button::new("prog-bump", "Advance +15%")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Sm)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.bump_upload(cx);
                                        })),
                                )
                                .child(
                                    Button::new("prog-reset", "Reset")
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Sm)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.upload_progress.set_target(0.18, cx);
                                            cx.notify();
                                        })),
                                ),
                        ),
                )
                .child(active_bar)
                .child(
                    ProgressBar::new(0.84)
                        .tone(Tone::Success)
                        .label("SQLite FTS5 index", "84% · 12,480 chunks"),
                )
                .child(
                    ProgressBar::new(0.92)
                        .tone(Tone::Warning)
                        .label("Local disk quota", "460 GB / 500 GB"),
                ),
        )
}

pub fn render_overlays(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let wave = if s.skeleton_animating {
        pulse_wave(1.4, s.origin, cx)
    } else {
        0.35
    };
    let menu_p = s.menu_anim.sample(window, cx);

    div()
        .flex()
        .flex_col()
        .gap(theme.sp(24.))
        .child(section_heading(
            "Overlays and feedback",
            "Animated modal dialogs, right-edge inspector sheets, contextual menus, notification toasts, banners, and loading states.",
            cx,
        ))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(12.))
                .child(
                    div()
                        .text_size(theme.ty.heading)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Interactive overlays"),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(10.))
                        .child(
                            Button::new("ov-modal", "Open share modal")
                                .variant(ButtonVariant::Primary)
                                .leading_icon(IconName::Share)
                                .on_click(cx.listener(|this, _, _, cx| this.open_modal(cx))),
                        )
                        .child(
                            Button::new("ov-drawer", "Open inspector drawer")
                                .variant(ButtonVariant::Secondary)
                                .leading_icon(IconName::Eye)
                                .on_click(cx.listener(|this, _, _, cx| this.open_drawer(cx))),
                        )
                        .child(
                            Button::new("ov-menu", "Toggle context menu")
                                .variant(ButtonVariant::Soft)
                                .leading_icon(IconName::MoreHorizontal)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.menu_open = !this.menu_open;
                                    this.menu_anim.set_target(if this.menu_open { 1. } else { 0. }, cx);
                                    cx.notify();
                                })),
                        )
                        .child(v_divider(cx))
                        .child(
                            Button::new("ov-t-ok", "Success toast")
                                .variant(ButtonVariant::Outline)
                                .size(ButtonSize::Sm)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.push_toast(
                                        "Share link copied",
                                        "Anyone with the link can preview and download for 7 days.",
                                        Tone::Success,
                                        cx,
                                    );
                                })),
                        )
                        .child(
                            Button::new("ov-t-warn", "Warning toast")
                                .variant(ButtonVariant::Outline)
                                .size(ButtonSize::Sm)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.push_toast(
                                        "Rosetta WASM optional",
                                        "Set ROSETTA_COMPONENT to enable in-browser USD and Revit previews.",
                                        Tone::Warning,
                                        cx,
                                    );
                                })),
                        )
                        .child(
                            Button::new("ov-t-err", "Danger toast")
                                .variant(ButtonVariant::Outline)
                                .size(ButtonSize::Sm)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.push_toast(
                                        "Checksum mismatch",
                                        "Retrying chunk #4 from client buffer.",
                                        Tone::Danger,
                                        cx,
                                    );
                                })),
                        ),
                )
                .when(s.menu_open || menu_p > 0.02, |d| {
                    d.child(
                        div().pt(px(6.)).child(
                            DropdownMenu::new(vec![
                                MenuEntry::section("File actions"),
                                MenuEntry::item(
                                    "m-preview",
                                    "Quick preview",
                                    Some(IconName::Eye),
                                    Some(vec!["Space"]),
                                    cx.listener(|this, _, _, cx| {
                                        this.menu_open = false;
                                        this.menu_anim.set_target(0., cx);
                                        this.open_drawer(cx);
                                    }),
                                ),
                                MenuEntry::item(
                                    "m-copy",
                                    "Copy public link",
                                    Some(IconName::Link),
                                    Some(vec!["⌘", "L"]),
                                    cx.listener(|this, _, _, cx| {
                                        this.menu_open = false;
                                        this.menu_anim.set_target(0., cx);
                                        this.push_toast("Link copied", "https://drive.local/s/9a8f2c", Tone::Success, cx);
                                    }),
                                ),
                                MenuEntry::checkable(
                                    "m-pin",
                                    "Pin to sidebar",
                                    s.menu_pinned,
                                    cx.listener(|this, _, _, cx| {
                                        this.menu_pinned = !this.menu_pinned;
                                        cx.notify();
                                    }),
                                ),
                                MenuEntry::separator(),
                                MenuEntry::danger(
                                    "m-trash",
                                    "Move to trash",
                                    Some(IconName::Trash),
                                    Some(vec!["⌘", "⌫"]),
                                    cx.listener(|this, _, _, cx| {
                                        this.menu_open = false;
                                        this.menu_anim.set_target(0., cx);
                                        this.push_toast("Moved to trash", "Item can be restored for 30 days.", Tone::Danger, cx);
                                    }),
                                ),
                            ])
                            .enter_progress(menu_p),
                        ),
                    )
                }),
        )
        .child(divider(cx))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(10.))
                .child(
                    Banner::new("Zero-Docker SQLite and local disk active")
                        .body("Running embedded SQLite WAL with HMAC-signed local blob endpoints.")
                        .tone(Tone::Success)
                        .action(
                            Button::new("bn-cfg", "Inspect")
                                .variant(ButtonVariant::Soft)
                                .size(ButtonSize::Xs),
                        ),
                )
                .child(
                    Banner::new("Storage nearing 90% capacity")
                        .body("Switch DRIVE_STORAGE=s3 to offload blobs to Cloudflare R2 or MinIO.")
                        .tone(Tone::Warning),
                ),
        )
        .child(divider(cx))
        .child(
            div()
                .flex()
                .gap(px(28.))
                .flex_wrap()
                .items_start()
                .child(
                    div()
                        .flex_1()
                        .min_w(px(300.))
                        .flex()
                        .flex_col()
                        .gap(px(12.))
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
                                        .child("Skeleton placeholders"),
                                )
                                .child(
                                    Button::new(
                                        "toggle-skel",
                                        if s.skeleton_animating { "Pause shimmer" } else { "Preview shimmer" },
                                    )
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.skeleton_animating = !this.skeleton_animating;
                                        cx.notify();
                                    })),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(12.))
                                .child(Skeleton::circle(px(38.), wave))
                                .child(
                                    div()
                                        .flex_1()
                                        .flex()
                                        .flex_col()
                                        .gap(px(7.))
                                        .child(Skeleton::new(relative(0.65), px(12.), wave))
                                        .child(Skeleton::new(relative(0.42), px(10.), wave)),
                                ),
                        )
                        .child(Skeleton::new(relative(1.0), px(56.), wave).radius(theme.radii.md)),
                )
                .child(
                    div().flex_1().min_w(px(300.)).child(
                        EmptyState::new(
                            IconName::Cloud,
                            "Drop files to upload",
                            "Supports resumable multipart uploads, SHA-256 verification, and modular previews.",
                        )
                        .action(
                            Button::new("empty-cta", "Select files")
                                .variant(ButtonVariant::Primary)
                                .size(ButtonSize::Sm)
                                .leading_icon(IconName::Upload)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.push_toast("Ready to upload", "Connects directly to /api/v1/uploads.", Tone::Info, cx);
                                })),
                        ),
                    ),
                ),
        )
}
