use gpui::{prelude::*, *};
use pock_ui::*;

use crate::Showcase;

pub fn render(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let cfg = theme.config.clone();
    let brand_focused = s.brand_input.focus_handle(cx).is_focused(window);
    let brand_text = s.brand_input.read(cx).as_str().to_string();
    let rad_pos = s.radius_seg_anim.sample(window, cx);
    let den_pos = s.density_seg_anim.sample(window, cx);
    let mot_pos = s.motion_seg_anim.sample(window, cx);
    let c_cubic = s.curve_cubic.sample(window, cx);
    let c_quint = s.curve_quint.sample(window, cx);
    let c_spring = s.curve_spring.sample(window, cx);
    let json_preview = serde_json::to_string_pretty(&cfg).unwrap_or_default();

    let rad_idx = RadiusScale::ALL.iter().position(|&r| r == cfg.radius).unwrap_or(1);
    let den_idx = Density::ALL.iter().position(|&d| d == cfg.density).unwrap_or(1);
    let mot_idx = MotionProfile::ALL.iter().position(|&m| m == cfg.motion).unwrap_or(0);

    let tint_ramp = [
        ("signal", theme.accent),
        ("hover", theme.accent_hover),
        ("border", theme.accent_border),
        ("wash", theme.accent_surface),
        ("surface", theme.bg_surface),
        ("canvas", theme.bg_canvas),
    ];

    div()
        .flex()
        .flex_col()
        .gap(theme.sp(24.))
        .child(section_heading(
            "White-label theme studio",
            "Tune palette, accent ramp, corner geometry, spacing density, and easing curves across every Drive component.",
            cx,
        ))
        // Surface presets row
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
                        .child("Surface presets"),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(12.))
                        .children(ThemePreset::ALL.iter().copied().enumerate().map(|(pi, preset)| {
                            let preview = Theme::from_config(ThemeConfig {
                                preset,
                                accent: preset.default_accent(),
                                ..cfg.clone()
                            });
                            let active = cfg.preset == preset;
                            div()
                                .id(("preset-card", pi))
                                .w(px(198.))
                                .p(px(12.))
                                .rounded(theme.radii.md)
                                .cursor_pointer()
                                .bg(if active {
                                    theme.accent_surface
                                } else {
                                    theme.bg_surface
                                })
                                .border_1()
                                .border_color(if active {
                                    theme.accent
                                } else {
                                    theme.border_default
                                })
                                .hover(|st| st.border_color(theme.accent))
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.apply_preset(preset, pi, cx);
                                }))
                                .flex()
                                .flex_col()
                                .gap(px(10.))
                                .child(
                                    div()
                                        .flex()
                                        .h(px(48.))
                                        .w_full()
                                        .rounded(px(5.))
                                        .overflow_hidden()
                                        .border_1()
                                        .border_color(preview.border_default)
                                        .bg(preview.bg_canvas)
                                        .child(
                                            div()
                                                .w(px(46.))
                                                .h_full()
                                                .bg(preview.bg_sidebar)
                                                .border_r_1()
                                                .border_color(preview.border_subtle)
                                                .p(px(6.))
                                                .flex()
                                                .flex_col()
                                                .gap(px(4.))
                                                .child(
                                                    div()
                                                        .h(px(5.))
                                                        .w(px(26.))
                                                        .rounded_full()
                                                        .bg(preview.accent),
                                                )
                                                .child(
                                                    div()
                                                        .h(px(4.))
                                                        .w(px(20.))
                                                        .rounded_full()
                                                        .bg(preview.text_muted),
                                                ),
                                        )
                                        .child(
                                            div()
                                                .flex_1()
                                                .p(px(7.))
                                                .flex()
                                                .flex_col()
                                                .justify_between()
                                                .child(
                                                    div()
                                                        .h(px(5.))
                                                        .w(px(60.))
                                                        .rounded_full()
                                                        .bg(preview.text_primary),
                                                )
                                                .child(
                                                    div()
                                                        .h(px(14.))
                                                        .w_full()
                                                        .rounded(px(3.))
                                                        .bg(preview.accent_surface)
                                                        .border_l_2()
                                                        .border_color(preview.accent),
                                                ),
                                        ),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .flex_col()
                                        .gap(px(2.))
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
                                                        .child(preset.label()),
                                                )
                                                .when(active, |d| {
                                                    d.child(icon(IconName::Check, 14., theme.accent))
                                                }),
                                        )
                                        .child(
                                            div()
                                                .text_size(theme.ty.sm)
                                                .text_color(theme.text_secondary)
                                                .child(preset.tagline()),
                                        ),
                                )
                        })),
                ),
        )
        // Anime.js-inspired tonal chromatic ramp preview
        .child(
            div()
                .flex()
                .w_full()
                .h(px(32.))
                .rounded(theme.radii.md)
                .border_1()
                .border_color(theme.border_subtle)
                .overflow_hidden()
                .children(tint_ramp.into_iter().map(|(label, color)| {
                    div()
                        .flex_1()
                        .h_full()
                        .bg(color)
                        .px(px(10.))
                        .flex()
                        .items_center()
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .text_color(if label == "signal" || label == "hover" {
                                    theme.accent_fg
                                } else {
                                    theme.text_secondary
                                })
                                .child(label),
                        )
                })),
        )
        .child(divider(cx))
        // Asymmetric split: controls on left, Motion curve playground + JSON export on right
        .child(
            div()
                .flex()
                .gap(px(28.))
                .flex_wrap()
                .items_start()
                .child(
                    div()
                        .flex_1()
                        .min_w(px(360.))
                        .flex()
                        .flex_col()
                        .gap(px(18.))
                        .child(
                            Input::new("brand-name-input", s.brand_input.downgrade())
                                .label("Brand name")
                                .helper("Updates sidebar lockup (brand / drive), breadcrumbs, and headers live.")
                                .leading_icon(IconName::Sparkles)
                                .placeholder("pock")
                                .focused(brand_focused)
                                .has_value(!brand_text.is_empty()),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(theme.text_secondary)
                                        .child("Accent color"),
                                )
                                .child(div().flex().flex_wrap().gap(px(8.)).children(
                                    AccentPreset::ALL.iter().copied().enumerate().map(|(ai, acc)| {
                                        let selected = cfg.accent == acc;
                                        div()
                                            .id(("studio-acc", ai))
                                            .flex()
                                            .items_center()
                                            .gap(px(7.))
                                            .h(px(32.))
                                            .px(px(11.))
                                            .rounded(theme.radii.pill)
                                            .cursor_pointer()
                                            .bg(if selected {
                                                theme.accent_surface
                                            } else {
                                                theme.bg_surface
                                            })
                                            .border_1()
                                            .border_color(if selected {
                                                theme.accent
                                            } else {
                                                theme.border_default
                                            })
                                            .on_click(cx.listener(move |_, _, _, cx| {
                                                let mut next = cx.theme().config.clone();
                                                next.accent = acc;
                                                cx.set_theme_config(next);
                                                cx.notify();
                                            }))
                                            .child(
                                                div()
                                                    .size(px(11.))
                                                    .rounded_full()
                                                    .bg(acc.swatch()),
                                            )
                                            .child(
                                                div()
                                                    .text_size(theme.ty.sm)
                                                    .font_weight(FontWeight::MEDIUM)
                                                    .text_color(theme.text_primary)
                                                    .child(acc.label()),
                                            )
                                    }),
                                )),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(theme.text_secondary)
                                        .child("Corner radius"),
                                )
                                .child(
                                    SegmentedControl::new(
                                        "studio-rad-seg",
                                        RadiusScale::ALL
                                            .iter()
                                            .map(|r| SegmentItem::new(r.label()))
                                            .collect(),
                                        rad_idx,
                                        rad_pos,
                                    )
                                    .item_width(92.)
                                    .on_select(cx.listener(|this, &idx, _, cx| {
                                        let mut next = cx.theme().config.clone();
                                        next.radius = RadiusScale::ALL[idx];
                                        cx.set_theme_config(next);
                                        this.radius_seg_anim.set_target(idx as f32, cx);
                                        cx.notify();
                                    })),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(theme.text_secondary)
                                        .child("Spacing density"),
                                )
                                .child(
                                    SegmentedControl::new(
                                        "studio-den-seg",
                                        Density::ALL
                                            .iter()
                                            .map(|d| SegmentItem::new(d.label()))
                                            .collect(),
                                        den_idx,
                                        den_pos,
                                    )
                                    .item_width(114.)
                                    .on_select(cx.listener(|this, &idx, _, cx| {
                                        let mut next = cx.theme().config.clone();
                                        next.density = Density::ALL[idx];
                                        cx.set_theme_config(next);
                                        this.density_seg_anim.set_target(idx as f32, cx);
                                        cx.notify();
                                    })),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(theme.text_secondary)
                                        .child("Motion feel"),
                                )
                                .child(
                                    SegmentedControl::new(
                                        "studio-mot-seg",
                                        MotionProfile::ALL
                                            .iter()
                                            .map(|m| SegmentItem::new(m.label()))
                                            .collect(),
                                        mot_idx,
                                        mot_pos,
                                    )
                                    .item_width(104.)
                                    .on_select(cx.listener(|this, &idx, _, cx| {
                                        let mut next = cx.theme().config.clone();
                                        next.motion = MotionProfile::ALL[idx];
                                        cx.set_theme_config(next);
                                        this.motion_seg_anim.set_target(idx as f32, cx);
                                        this.replay_curves(cx);
                                    })),
                                ),
                        ),
                )
                .child(
                    div()
                        .w(px(360.))
                        .flex()
                        .flex_col()
                        .gap(px(16.))
                        // Anime.js-inspired Motion Curve Playground
                        .child(
                            Card::new()
                                .elevation(Elevation::Flat)
                                .header(
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .child(
                                            div()
                                                .text_size(theme.ty.body)
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(theme.text_primary)
                                                .child("Motion curves"),
                                        )
                                        .child(
                                            Button::new("replay-curves", "Replay")
                                                .variant(ButtonVariant::Soft)
                                                .size(ButtonSize::Xs)
                                                .leading_icon(IconName::RefreshCw)
                                                .on_click(cx.listener(|this, _, _, cx| {
                                                    this.replay_curves(cx);
                                                })),
                                        ),
                                )
                                .child(curve_track("outCubic", c_cubic, &theme))
                                .child(curve_track("outQuint", c_quint, &theme))
                                .child(curve_track("spring", c_spring, &theme)),
                        )
                        // Serializable JSON export
                        .child(
                            Card::new()
                                .elevation(Elevation::Flat)
                                .header(
                                    div()
                                        .text_size(theme.ty.body)
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child("ThemeConfig JSON"),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(12.))
                                        .text_color(theme.text_secondary)
                                        .child(json_preview),
                                ),
                        ),
                ),
        )
}

fn curve_track(label: &'static str, pos: f32, theme: &Theme) -> Div {
    let clamped = pos.clamp(0., 1.);
    div()
        .flex()
        .flex_col()
        .gap(px(5.))
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .font_family(theme.font_mono)
                .text_size(px(12.))
                .child(div().text_color(theme.text_secondary).child(label))
                .child(
                    div()
                        .text_color(theme.text_muted)
                        .child(format!("{:.2}", pos)),
                ),
        )
        .child(
            div()
                .relative()
                .w_full()
                .h(px(20.))
                .rounded(theme.radii.sm)
                .bg(theme.bg_inset)
                .border_1()
                .border_color(theme.border_subtle)
                .flex()
                .items_center()
                .px(px(4.))
                .child(
                    div()
                        .relative()
                        .w_full()
                        .h(px(12.))
                        .child(
                            div()
                                .absolute()
                                .top_0()
                                .left(relative(clamped * 0.90))
                                .w(px(26.))
                                .h(px(12.))
                                .rounded(px(3.))
                                .bg(theme.accent),
                        ),
                ),
        )
}
