use std::rc::Rc;

use gpui::{prelude::*, *};
use gpui_ce_elements::editable_text::{EditableTextState, text_input};

use crate::{
    components::kbd::Kbd,
    icon::{IconName, icon},
    theme::{ThemeExt, with_alpha},
};

#[derive(Clone, Debug)]
pub struct CommandItem {
    pub id: SharedString,
    pub group: SharedString,
    pub title: SharedString,
    pub subtitle: SharedString,
    pub icon: IconName,
    pub shortcut: Option<Vec<&'static str>>,
    pub meta_chip: Option<SharedString>,
    pub snippet: Option<SharedString>,
    pub badge: Option<SharedString>,
}

/// Spotlight / Linear / Raycast-grade ⌘K universal search, tag-filter & command center.
#[derive(IntoElement)]
pub struct CommandPalette {
    input_state: WeakEntity<EditableTextState>,
    items: Vec<CommandItem>,
    selected: Option<usize>,
    has_query: bool,
    progress: f32,
    origin_rect: Option<(f32, f32, f32, f32)>,
    active_tags: Vec<String>,
    searching: bool,
    semantic: bool,
    search_pulse: f32,
    reveal_progress: f32,
    on_close: Option<Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>>,
    on_select: Option<Rc<dyn Fn(&usize, &mut Window, &mut App)>>,
    on_remove_tag: Option<Rc<dyn Fn(&str, &mut Window, &mut App)>>,
    on_backspace_empty: Option<Rc<dyn Fn(&(), &mut Window, &mut App)>>,
}

impl CommandPalette {
    pub fn new(
        input_state: WeakEntity<EditableTextState>,
        items: Vec<CommandItem>,
        selected: Option<usize>,
        progress: f32,
    ) -> Self {
        Self {
            input_state,
            items,
            selected,
            has_query: false,
            progress: progress.clamp(0., 1.),
            origin_rect: None,
            active_tags: Vec::new(),
            searching: false,
            semantic: false,
            search_pulse: 0.0,
            reveal_progress: 1.0,
            on_close: None,
            on_select: None,
            on_remove_tag: None,
            on_backspace_empty: None,
        }
    }

    /// Set the screen-space `(x, y, width, height)` of the navbar search pill
    /// so the Command Palette morphs smoothly out of it (and back into it on close).
    pub fn origin_rect(mut self, x: f32, y: f32, w: f32, h: f32) -> Self {
        self.origin_rect = Some((x, y, w, h));
        self
    }

    pub fn active_tags(mut self, tags: Vec<String>) -> Self {
        self.active_tags = tags;
        self
    }

    pub fn searching(mut self, busy: bool) -> Self {
        self.searching = busy;
        self
    }

    pub fn semantic(mut self, sem: bool) -> Self {
        self.semantic = sem;
        self
    }

    pub fn has_query(mut self, has_q: bool) -> Self {
        self.has_query = has_q;
        self
    }

    pub fn search_pulse(mut self, pulse: f32) -> Self {
        self.search_pulse = pulse.clamp(0., 1.);
        self
    }

    pub fn reveal_progress(mut self, rp: f32) -> Self {
        self.reveal_progress = rp.clamp(0., 1.);
        self
    }

    pub fn on_close(mut self, h: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static) -> Self {
        self.on_close = Some(Rc::new(h));
        self
    }

    pub fn on_select(mut self, h: impl Fn(&usize, &mut Window, &mut App) + 'static) -> Self {
        self.on_select = Some(Rc::new(h));
        self
    }

    pub fn on_remove_tag(mut self, h: impl Fn(&str, &mut Window, &mut App) + 'static) -> Self {
        self.on_remove_tag = Some(Rc::new(h));
        self
    }

    pub fn on_backspace_empty(mut self, h: impl Fn(&(), &mut Window, &mut App) + 'static) -> Self {
        self.on_backspace_empty = Some(Rc::new(h));
        self
    }
}

impl RenderOnce for CommandPalette {
    fn render(self, window: &mut Window, cx: &mut App) -> impl IntoElement {
        let this = self;
        let theme = cx.theme().clone();
        let p = this.progress;
        let rem = 1. - p;
        let vw = f32::from(window.viewport_size().width);
        let pal_w = (vw - 32.).clamp(280., 680.);
        let top_pad = if vw < 600. { 24. } else { 78. };

        let mut rows: Vec<AnyElement> = Vec::new();
        let mut last_group: Option<SharedString> = None;

        for (idx, item) in this.items.iter().enumerate() {
            if last_group.as_ref() != Some(&item.group) {
                last_group = Some(item.group.clone());
                rows.push(
                    div()
                        .px(px(16.))
                        .pt(px(if idx == 0 { 6. } else { 10. }))
                        .pb(px(4.))
                        .text_size(px(10.5))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_muted)
                        .child(item.group.clone())
                        .into_any_element(),
                );
            }

            let is_sel = this.selected == Some(idx);
            let on_sel = this.on_select.clone();
            let badge_opt = item.badge.clone();
            let meta_chip_opt = item.meta_chip.clone();
            let snippet_opt = item.snippet.clone();
            let is_tag_filter = badge_opt.as_deref() == Some("Tag filter");

            let stagger_start = (idx as f32 * 0.065).min(0.55);
            let row_t = ((this.reveal_progress - stagger_start) / (1.0 - stagger_start).max(0.25)).clamp(0., 1.);
            let row_ease = 1.0 - (1.0 - row_t) * (1.0 - row_t);
            let row_dy = (1.0 - row_ease) * 6.0;
            rows.push(
                div()
                    .id(("cmd-item", idx))
                    .relative()
                    .top(px(row_dy))
                    .opacity(0.15 + 0.85 * row_ease)
                    .flex()
                    .flex_col()
                    .gap(px(5.))
                    .mx(px(8.))
                    .my(px(1.))
                    .px(px(12.))
                    .py(px(if snippet_opt.is_some() { 10. } else { 8. }))
                    .rounded(theme.radii.md)
                    .cursor_pointer()
                    .bg(if is_sel {
                        theme.accent_surface
                    } else {
                        crate::theme::transparent()
                    })
                    .border_1()
                    .border_color(if is_sel {
                        theme.accent_border
                    } else {
                        crate::theme::transparent()
                    })
                    .hover(|st| st.bg(theme.bg_surface_hover))
                    .when_some(on_sel, |d, h| {
                        d.on_click(move |_, w, cx| h(&idx, w, cx))
                    })
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_between()
                            .gap(px(10.))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(9.))
                                    .min_w_0()
                                    .flex_1()
                                    .child(icon(
                                        item.icon,
                                        15.,
                                        if is_sel || is_tag_filter {
                                            theme.accent
                                        } else {
                                            theme.text_secondary
                                        },
                                    ))
                                    .child(
                                        div()
                                            .text_size(px(14.))
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .truncate()
                                            .child(item.title.clone()),
                                    )
                                    .when_some(meta_chip_opt, |d, chip| {
                                        d.child(
                                            div()
                                                .flex_none()
                                                .px(px(6.))
                                                .py(px(1.5))
                                                .rounded(px(4.))
                                                .bg(theme.bg_inset)
                                                .border_1()
                                                .border_color(theme.border_subtle)
                                                .font_family(theme.font_mono)
                                                .text_size(px(10.5))
                                                .text_color(theme.text_secondary)
                                                .child(chip),
                                        )
                                    })
                                    .when(!item.subtitle.is_empty(), |d| {
                                        d.child(
                                            div()
                                                .text_size(px(11.5))
                                                .text_color(theme.text_muted)
                                                .truncate()
                                                .child(item.subtitle.clone()),
                                        )
                                    }),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(6.))
                                    .flex_none()
                                    .when_some(badge_opt, |d, b| {
                                        let accent_badge = b == "semantic" || b == "Tag filter";
                                        d.child(
                                            div()
                                                .px(px(7.))
                                                .py(px(2.))
                                                .rounded(theme.radii.pill)
                                                .bg(if accent_badge { theme.accent_soft } else { theme.bg_inset })
                                                .border_1()
                                                .border_color(if accent_badge { theme.accent_border } else { theme.border_subtle })
                                                .font_family(theme.font_mono)
                                                .text_size(px(10.))
                                                .text_color(if accent_badge { theme.accent } else { theme.text_muted })
                                                .child(b),
                                        )
                                    })
                                    .when_some(item.shortcut.as_ref(), |d, keys| d.child(Kbd::chord(keys.iter().copied()))),
                            ),
                    )
                    .when_some(snippet_opt, |d, snip| {
                        d.child(
                            div()
                                .pl(px(24.))
                                .pr(px(8.))
                                .text_size(px(12.5))
                                .line_height(px(18.))
                                .text_color(theme.text_secondary)
                                .max_h(px(37.))
                                .overflow_hidden()
                                .child(snip),
                        )
                    })
                    .into_any_element(),
            );
        }

        if rows.is_empty() {
            let empty_msg = if this.searching {
                "Searching across titles, lyrics & EmbeddingGemma 2 vectors..."
            } else {
                "No matching files, tags, or commands"
            };
            rows.push(
                div()
                    .py(px(36.))
                    .px(px(16.))
                    .flex()
                    .justify_center()
                    .text_size(px(13.))
                    .text_color(theme.text_muted)
                    .child(empty_msg)
                    .into_any_element(),
            );
        }

        let glass_bg = with_alpha(theme.bg_surface, if theme.is_dark { 0.94 } else { 0.97 });
        let placeholder = if this.active_tags.is_empty() {
            "Search files, lyrics, #tags, or run a command..."
        } else {
            "Search inside filtered tags..."
        };

        let on_bs_empty = this.on_backspace_empty.clone();
        let input_weak_for_bs = this.input_state.clone();
        let has_active_tags = !this.active_tags.is_empty();

        let ease_p = 1.0 - rem * rem * rem;
        let dst_x = ((vw - pal_w) * 0.5).max(16.0);
        let dst_y: f32 = top_pad;
        let (ox, oy, ow, oh) = this
            .origin_rect
            .unwrap_or((dst_x + pal_w * 0.15, (dst_y - 24.0).max(8.0), (pal_w * 0.7).max(240.0), 34.0));
        let cur_x = ox + (dst_x - ox) * ease_p;
        let cur_y = oy + (dst_y - oy) * ease_p;
        let cur_w = ow + (pal_w - ow) * ease_p;
        let cur_hdr_h = oh + (54.0 - oh) * ease_p;
        let cur_hdr_px = 10.0 + (16.0 - 10.0) * ease_p;
        let cur_hdr_py = 2.0 + (8.0 - 2.0) * ease_p;
        let sm_r = f32::from(theme.radii.sm);
        let xl_r = f32::from(theme.radii.xl);
        let cur_r = sm_r + (xl_r - sm_r) * ease_p;
        let drawer_alpha = ((p - 0.12) / 0.88).clamp(0.0, 1.0);
        let drawer_max_h = (450.0 * ease_p).max(0.0);

        div()
            .id("cmd-backdrop-hit")
            .absolute()
            .inset_0()
            .bg(with_alpha(crate::theme::hex(0x000000), 0.54 * p))
            .when_some(this.on_close, |d, h| d.on_click(move |ev, w, cx| h(ev, w, cx)))
            .child(
                div()
                    .id("cmd-dialog")
                    .occlude()
                    .absolute()
                    .left(px(cur_x))
                    .top(px(cur_y))
                    .w(px(cur_w))
                    .opacity((0.82 + 0.18 * p).min(1.0))
                    .flex()
                    .flex_col()
                    .rounded(px(cur_r))
                    .rounded_smoothing_ios()
                    .bg(glass_bg)
                    .backdrop_blur(px(24.))
                    .border_1()
                    .border_color(if p < 0.9 { theme.accent_border } else { theme.border_strong })
                    .shadow(theme.shadow_lg())
                    .overflow_hidden()
                    .on_click(|_, _, cx| cx.stop_propagation())
                    .when(has_active_tags, |d| {
                        d.capture_key_down(move |ev: &KeyDownEvent, w, cx| {
                            if ev.keystroke.key == "backspace" {
                                let is_empty = input_weak_for_bs
                                    .upgrade()
                                    .map(|e| e.read(cx).as_str().is_empty())
                                    .unwrap_or(false);
                                if is_empty {
                                    if let Some(ref h) = on_bs_empty {
                                        h(&(), w, cx);
                                        cx.stop_propagation();
                                    }
                                }
                            }
                        })
                    })
                    // Search input row (live & typeable from frame 0 while morphing!)
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .min_h(px(cur_hdr_h))
                            .px(px(cur_hdr_px))
                            .py(px(cur_hdr_py))
                            .border_b_1()
                            .border_color(theme.border_subtle)
                            .child(icon(IconName::Search, 17., theme.accent))
                            .children(this.active_tags.iter().enumerate().map(|(ti, tag)| {
                                let t_clone = tag.clone();
                                let on_rm = this.on_remove_tag.clone();
                                div()
                                    .id(("cmd-tag-pill", ti))
                                    .flex()
                                    .items_center()
                                    .gap(px(5.))
                                    .px(px(9.))
                                    .py(px(3.5))
                                    .rounded(theme.radii.pill)
                                    .bg(theme.accent_soft)
                                    .border_1()
                                    .border_color(theme.accent_border)
                                    .cursor_pointer()
                                    .flex_none()
                                    .hover(|st| st.bg(theme.accent_surface))
                                    .when_some(on_rm, |d, h| {
                                        d.on_click(move |_, w, cx| h(&t_clone, w, cx))
                                    })
                                    .child(icon(IconName::Tag, 11., theme.accent))
                                    .child(
                                        div()
                                            .text_size(px(12.))
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.accent)
                                            .child(format!("#{tag}")),
                                    )
                                    .child(
                                        div()
                                            .text_size(px(11.))
                                            .text_color(with_alpha(theme.accent, 0.75))
                                            .child("×"),
                                    )
                            }))
                            .child(
                                div().flex_1().min_w(px(120.)).child(
                                    text_input("cmd-palette-input")
                                        .state(this.input_state)
                                        .placeholder(placeholder)
                                        .placeholder_color(theme.text_muted)
                                        .text_color(theme.text_primary)
                                        .text_size(px(15.))
                                        .selection_color(theme.accent_soft)
                                        .caret_color(theme.accent),
                                ),
                            )
                            .when(this.searching, |d| {
                                d.child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(theme.accent)
                                        .child("searching…"),
                                )
                            })
                            .child(Kbd::new("Esc")),
                    )
                    // Animated 60fps shimmer scanline bar while searching / embedding
                    .child(
                        div()
                            .relative()
                            .w_full()
                            .h(px(if this.searching { 2.5 } else { 0. }))
                            .overflow_hidden()
                            .bg(with_alpha(theme.accent, 0.10))
                            .when(this.searching, |d| {
                                let bar_w = pal_w * 0.34;
                                let travel = pal_w + bar_w;
                                let left_x = -bar_w + travel * this.search_pulse;
                                d.child(
                                    div()
                                        .absolute()
                                        .top_0()
                                        .bottom_0()
                                        .left(px(left_x))
                                        .w(px(bar_w))
                                        .rounded_full()
                                        .bg(linear_gradient(
                                            90.,
                                            linear_color_stop(with_alpha(theme.accent, 0.0), 0.0),
                                            linear_color_stop(theme.accent, 0.5),
                                        )),
                                )
                            }),
                    )
                    // Scrollable results list unfurling smoothly beneath the morphing pill
                    .when(p > 0.06, |d| {
                        d.child(
                            div()
                                .id("cmd-results-scroll")
                                .flex()
                                .flex_col()
                                .max_h(px(drawer_max_h))
                                .opacity(drawer_alpha)
                                .py(px(6. * ease_p))
                                .overflow_y_scroll()
                                .children(rows),
                        )
                    })
                    // Footer keyboard legend + semantic status
                    .when(p > 0.25, |d| {
                        d.child(
                            div()
                                .opacity(drawer_alpha)
                                .flex()
                                .items_center()
                                .justify_between()
                                .px(px(16.))
                                .py(px(10.))
                            .border_t_1()
                            .border_color(theme.border_subtle)
                            .bg(with_alpha(theme.bg_inset, 0.72))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(14.))
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(5.))
                                            .text_size(px(12.))
                                            .text_color(theme.text_muted)
                                            .child(Kbd::chord(["↑", "↓"]))
                                            .child("Navigate"),
                                    )
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(5.))
                                            .text_size(px(12.))
                                            .text_color(theme.text_muted)
                                            .child(Kbd::new("Enter"))
                                            .child(if this.selected.is_some() { "Open / Filter" } else if this.has_query { "View all results" } else { "Select" }),
                                    )
                                    .when(has_active_tags, |d| {
                                        d.child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .gap(px(5.))
                                                .text_size(px(12.))
                                                .text_color(theme.text_muted)
                                                .child(Kbd::new("⌫"))
                                                .child("Pop tag"),
                                        )
                                    }),
                            )
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(if this.semantic { theme.accent } else { theme.text_muted })
                                    .child(if this.semantic {
                                        "EmbeddingGemma 2 · semantic"
                                    } else {
                                        "pock universal search"
                                    }),
                            ),
                    )
                    }),
            )
    }
}
