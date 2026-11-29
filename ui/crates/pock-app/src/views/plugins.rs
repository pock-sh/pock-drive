use gpui::{prelude::*, *};
use pock_api::{short_time, PluginBinding, PluginDef, ScopedPluginAction};
use pock_ui::*;

use crate::PockApp;

pub fn plugin_icon(name: &str) -> IconName {
    match name {
        "download" => IconName::Download,
        "upload" => IconName::Upload,
        "globe" | "link" => IconName::Link,
        "play" => IconName::Play,
        "activity" | "zap" => IconName::Activity,
        "layers" => IconName::Layers,
        "folder" => IconName::Folder,
        _ => IconName::Sparkles,
    }
}

pub fn render(app: &mut PockApp, _window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let is_admin = app.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false);

    let Some(ov) = app.plugin_overview.clone() else {
        return div()
            .flex()
            .flex_col()
            .gap(px(12.))
            .child(
                div()
                    .p(px(20.))
                    .rounded(theme.radii.lg)
                    .bg(theme.bg_surface)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .flex()
                    .items_center()
                    .justify_between()
                    .child(
                        div()
                            .text_size(theme.ty.body)
                            .text_color(theme.text_secondary)
                            .child("Loading scoped plugins & bindings…"),
                    )
                    .child(
                        Button::new("plugins-retry", "Refresh")
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Sm)
                            .on_click(cx.listener(|this, _, _, cx| this.fetch_plugins(cx))),
                    ),
            );
    };

    let selected_plugin_id = if app.plugin_bind_plugin_id.is_empty() {
        ov.plugins
            .first()
            .map(|p| p.id.clone())
            .unwrap_or_else(|| "pock.media-downloader".into())
    } else {
        app.plugin_bind_plugin_id.clone()
    };

    // Quick lookup from binding_id -> first ScopedPluginAction for the "Run" button
    let mut first_action: std::collections::HashMap<String, ScopedPluginAction> =
        std::collections::HashMap::new();
    for qa in &ov.quick_actions {
        first_action
            .entry(qa.binding_id.clone())
            .or_insert_with(|| qa.clone());
    }

    let mut root = div().flex().flex_col().gap(px(18.));

    // Header actions
    root = root.child(
        div()
            .flex()
            .items_center()
            .justify_between()
            .gap(px(12.))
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
                            .child("Scoped Folder Plugins"),
                    )
                    .child(
                        div()
                            .text_size(theme.ty.sm)
                            .text_color(theme.text_secondary)
                            .child("Bind plugins to specific folder paths to register scoped toolbar buttons, Cmd+K quick actions, REST/Web routes, MCP tools, and Event Bus listeners."),
                    ),
            )
            .child(
                Button::new("plugins-refresh", "Refresh")
                    .variant(ButtonVariant::Soft)
                    .size(ButtonSize::Sm)
                    .leading_icon(IconName::RefreshCw)
                    .on_click(cx.listener(|this, _, _, cx| this.fetch_plugins(cx))),
            ),
    );

    // 1. Active Folder Bindings
    let mut bindings_section = div()
        .flex()
        .flex_col()
        .gap(px(10.))
        .p(px(18.))
        .rounded(theme.radii.lg)
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_subtle)
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .child(
                    div()
                        .text_size(theme.ty.body)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child(format!("Active Folder Bindings ({})", ov.bindings.len())),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child("Each binding adds scoped UI + Cmd+K + REST + Web + MCP"),
                ),
        );

    if ov.bindings.is_empty() {
        bindings_section = bindings_section.child(
            div()
                .py(px(12.))
                .text_size(theme.ty.sm)
                .text_color(theme.text_muted)
                .child("No folder bindings yet. Bind a plugin to a folder path below."),
        );
    } else {
        for (bi, b) in ov.bindings.iter().enumerate() {
            bindings_section = bindings_section.child(render_binding_card(
                bi,
                b,
                first_action.get(&b.id).cloned(),
                is_admin,
                &theme,
                cx,
            ));
        }
    }
    root = root.child(bindings_section);

    // 2. Bind Plugin to Folder form (admin only)
    if is_admin {
        let pid_submit = selected_plugin_id.clone();
        let rec_now = app.plugin_bind_recursive;
        let plugin_pills = div().flex().flex_wrap().gap(px(6.)).children(
            ov.plugins.iter().enumerate().map(|(pi, p)| {
                let is_sel = p.id == selected_plugin_id;
                let pid = p.id.clone();
                div()
                    .id(("bind-plugin-pick", pi))
                    .px(px(10.))
                    .py(px(5.))
                    .rounded(theme.radii.sm)
                    .cursor_pointer()
                    .border_1()
                    .border_color(if is_sel {
                        theme.accent
                    } else {
                        theme.border_subtle
                    })
                    .bg(if is_sel {
                        theme.accent_soft
                    } else {
                        theme.bg_canvas
                    })
                    .text_size(px(12.))
                    .text_color(if is_sel {
                        theme.accent
                    } else {
                        theme.text_secondary
                    })
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.plugin_bind_plugin_id = pid.clone();
                        cx.notify();
                    }))
                    .child(p.name.clone())
            }),
        );

        root = root.child(
            div()
                .flex()
                .flex_col()
                .gap(px(12.))
                .p(px(18.))
                .rounded(theme.radii.lg)
                .bg(theme.bg_surface)
                .border_1()
                .border_color(theme.border_subtle)
                .child(
                    div()
                        .text_size(theme.ty.body)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child("Bind Plugin to Another Folder"),
                )
                .child(
                    div()
                        .text_size(px(12.))
                        .text_color(theme.text_secondary)
                        .child("Reuse any plugin across multiple folders — e.g. bind Media Downloader to /public/memes now and /private/clips later. Each binding automatically registers its own Cmd+K command, REST route, Web form, and MCP tool."),
                )
                .child(plugin_pills)
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(10.))
                        .child(
                            div().flex_1().min_w(px(220.)).child(
                                Input::new("bind-scope-in", app.plugin_bind_scope_input.downgrade())
                                    .placeholder("Folder scope path (e.g. /public/memes or /private/clips)")
                                    .leading_icon(IconName::Folder)
                                    .size(InputSize::Md),
                            ),
                        )
                        .child(
                            div().flex_1().min_w(px(200.)).child(
                                Input::new("bind-label-in", app.plugin_bind_label_input.downgrade())
                                    .placeholder("Cmd+K label (optional, e.g. Download to clips)")
                                    .leading_icon(IconName::Command)
                                    .size(InputSize::Md),
                            ),
                        )
                        .child(
                            Button::new(
                                "bind-rec-toggle",
                                if rec_now { "Subfolders: ON" } else { "Exact folder" },
                            )
                            .variant(if rec_now {
                                ButtonVariant::Soft
                            } else {
                                ButtonVariant::Ghost
                            })
                            .size(ButtonSize::Sm)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.plugin_bind_recursive = !this.plugin_bind_recursive;
                                cx.notify();
                            })),
                        )
                        .child(
                            Button::new("bind-submit", "Bind to folder")
                                .variant(ButtonVariant::Primary)
                                .size(ButtonSize::Sm)
                                .leading_icon(IconName::Plus)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.submit_create_plugin_binding(pid_submit.clone(), cx);
                                })),
                        ),
                ),
        );
    }

    // 3. Installed Plugins Catalog
    let mut catalog = div()
        .flex()
        .flex_col()
        .gap(px(10.))
        .p(px(18.))
        .rounded(theme.radii.lg)
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_subtle)
        .child(
            div()
                .text_size(theme.ty.body)
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(theme.text_primary)
                .child(format!("Installed Plugins ({})", ov.plugins.len())),
        );
    for p in &ov.plugins {
        catalog = catalog.child(render_plugin_card(p, &theme));
    }
    root = root.child(catalog);

    // 4. Recent Runs + Event Bus Activity
    let mut runs_box = div()
        .flex()
        .flex_col()
        .gap(px(8.))
        .p(px(18.))
        .rounded(theme.radii.lg)
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_subtle)
        .child(
            div()
                .text_size(theme.ty.body)
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(theme.text_primary)
                .child(format!("Recent Plugin Runs ({})", ov.runs.len())),
        );

    if ov.runs.is_empty() {
        runs_box = runs_box.child(
            div()
                .text_size(theme.ty.sm)
                .text_color(theme.text_muted)
                .child("No plugin runs yet. Trigger one from a scoped folder, Cmd+K, REST API, or MCP."),
        );
    } else {
        for r in ov.runs.iter().take(12) {
            let tone = match r.status.as_str() {
                "done" => Tone::Success,
                "failed" => Tone::Danger,
                "running" => Tone::Accent,
                _ => Tone::Neutral,
            };
            let detail = if !r.error.is_empty() {
                r.error.clone()
            } else if !r.created_filename.is_empty() {
                format!("Saved {} · {}ms", r.created_filename, r.run_ms)
            } else {
                format!("{} · {}ms", r.scope_path, r.run_ms)
            };
            runs_box = runs_box.child(
                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .px(px(12.))
                    .py(px(8.))
                    .rounded(theme.radii.sm)
                    .bg(theme.bg_canvas)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .min_w_0()
                            .child(Badge::new(r.status.clone()).tone(tone).dot(true))
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(12.))
                                    .text_color(theme.text_primary)
                                    .child(format!("{}:{}", r.binding_id, r.action_id)),
                            )
                            .child(Badge::new(r.trigger.clone()).tone(Tone::Neutral))
                            .child(
                                div()
                                    .truncate()
                                    .text_size(px(12.))
                                    .text_color(if !r.error.is_empty() {
                                        theme.danger
                                    } else {
                                        theme.text_secondary
                                    })
                                    .child(detail),
                            ),
                    )
                    .child(
                        div()
                            .flex_none()
                            .font_family(theme.font_mono)
                            .text_size(px(11.))
                            .text_color(theme.text_muted)
                            .child(short_time(&r.created_at)),
                    ),
            );
        }
    }
    root = root.child(runs_box);

    if !ov.recent_events.is_empty() {
        let mut ev_box = div()
            .flex()
            .flex_col()
            .gap(px(6.))
            .p(px(18.))
            .rounded(theme.radii.lg)
            .bg(theme.bg_surface)
            .border_1()
            .border_color(theme.border_subtle)
            .child(
                div()
                    .text_size(theme.ty.body)
                    .font_weight(FontWeight::SEMIBOLD)
                    .text_color(theme.text_primary)
                    .child(format!("Event Bus Dispatches ({})", ov.recent_events.len())),
            );
        for ev in ov.recent_events.iter().take(8) {
            ev_box = ev_box.child(
                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .px(px(10.))
                    .py(px(6.))
                    .rounded(theme.radii.sm)
                    .bg(theme.bg_canvas)
                    .font_family(theme.font_mono)
                    .text_size(px(11.5))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .child(Badge::new(ev.event.clone()).tone(Tone::Accent))
                            .child(div().text_color(theme.text_primary).child(ev.binding_id.clone()))
                            .child(div().text_color(theme.text_muted).child(ev.scope_path.clone())),
                    )
                    .child(div().text_color(theme.text_muted).child(ev.status.clone())),
            );
        }
        root = root.child(ev_box);
    }

    root
}

fn render_binding_card(
    idx: usize,
    b: &PluginBinding,
    action: Option<ScopedPluginAction>,
    is_admin: bool,
    theme: &Theme,
    cx: &mut Context<PockApp>,
) -> Div {
    let bid_toggle = b.id.clone();
    let bid_del = b.id.clone();
    let enabled = b.enabled;
    let target_id = b.target_node_id.clone();
    let mcp_label = if b.mcp_tool_names.is_empty() {
        "—".into()
    } else {
        b.mcp_tool_names.join(", ")
    };

    div()
        .flex()
        .flex_col()
        .gap(px(8.))
        .p(px(14.))
        .rounded(theme.radii.md)
        .bg(theme.bg_canvas)
        .border_1()
        .border_color(if b.enabled {
            theme.border_subtle
        } else {
            theme.border_subtle
        })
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
                        .child(icon(plugin_icon(&b.plugin_icon), 15., theme.accent))
                        .child(
                            div()
                                .text_size(theme.ty.body)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child(if b.label.is_empty() {
                                    format!("{} · {}", b.plugin_name, b.folder_name)
                                } else {
                                    b.label.clone()
                                }),
                        )
                        .child(
                            Badge::new(b.scope_path.clone())
                                .tone(if b.scope_valid {
                                    Tone::Accent
                                } else {
                                    Tone::Danger
                                }),
                        )
                        .when(b.recursive, |d| {
                            d.child(Badge::new("recursive").tone(Tone::Neutral))
                        })
                        .child(
                            Badge::new(if b.enabled { "active" } else { "paused" })
                                .tone(if b.enabled { Tone::Success } else { Tone::Neutral })
                                .dot(true),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(6.))
                        .when(!target_id.is_empty(), |d| {
                            let tid = target_id.clone();
                            d.child(
                                Button::new(("bind-open", idx), "Open folder")
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.open_folder(tid.clone(), TransitionKind::Forward, cx);
                                    })),
                            )
                        })
                        .when_some(action, |d, act| {
                            d.child(
                                Button::new(("bind-run", idx), act.label.clone())
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(plugin_icon(&act.icon))
                                    .on_click(cx.listener(move |this, _, w, cx| {
                                        this.open_plugin_action_modal(act.clone(), "ui".into(), w, cx);
                                    })),
                            )
                        })
                        .when(is_admin, |d| {
                            d.child(
                                Button::new(("bind-tog", idx), if enabled { "Pause" } else { "Enable" })
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.toggle_plugin_binding(bid_toggle.clone(), !enabled, cx);
                                    })),
                            )
                            .child(
                                Button::icon_only(("bind-del", idx), IconName::Trash)
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .tooltip("Remove binding")
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.delete_plugin_binding(bid_del.clone(), cx);
                                    })),
                            )
                        }),
                ),
        )
        .child(
            div()
                .flex()
                .flex_wrap()
                .gap(px(14.))
                .font_family(theme.font_mono)
                .text_size(px(11.))
                .text_color(theme.text_muted)
                .child(format!("REST: POST {}/download", b.rest_base))
                .child(format!("Web: {}", b.web_base))
                .child(format!("MCP: {}", mcp_label)),
        )
}

fn render_plugin_card(p: &PluginDef, theme: &Theme) -> Div {
    div()
        .flex()
        .flex_col()
        .gap(px(6.))
        .p(px(12.))
        .rounded(theme.radii.md)
        .bg(theme.bg_canvas)
        .border_1()
        .border_color(theme.border_subtle)
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .child(icon(plugin_icon(&p.icon), 14., theme.accent))
                        .child(
                            div()
                                .text_size(theme.ty.body)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child(p.name.clone()),
                        )
                        .child(Badge::new(format!("v{}", p.version)).tone(Tone::Neutral))
                        .child(Badge::new(p.runtime.clone()).tone(Tone::Accent)),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child(p.id.clone()),
                ),
        )
        .child(
            div()
                .text_size(px(12.))
                .text_color(theme.text_secondary)
                .child(p.description.clone()),
        )
        .child(
            div()
                .flex()
                .flex_wrap()
                .gap(px(6.))
                .children(
                    p.required_caps
                        .iter()
                        .map(|c| Badge::new(c.clone()).tone(Tone::Neutral)),
                )
                .children(
                    p.event_subscriptions
                        .iter()
                        .map(|e| Badge::new(format!("on:{}", e.event)).tone(Tone::Accent)),
                ),
        )
}
