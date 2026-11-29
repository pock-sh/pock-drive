use gpui::{prelude::*, *};
use pock_ui::*;

use crate::PockApp;

pub fn render(app: &PockApp, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let cfg = theme.config.clone();
    let is_admin = app.me.as_ref().map(|m| m.user.is_admin()).unwrap_or(false);
    let brand_name = app
        .config
        .as_ref()
        .map(|c| c.brand_name().to_string())
        .unwrap_or_else(|| "Pock Drive".into());
    let brand_tagline = app
        .config
        .as_ref()
        .and_then(|c| c.brand.as_ref())
        .map(|b| b.tagline.clone())
        .unwrap_or_default();

    let sec = app.appearance_section;
    let show_skins = sec == 0 || sec == 1;
    let show_colors = sec == 0 || sec == 2;
    let show_geom = sec == 0 || sec == 3;
    let show_logo_shaders = sec == 0 || sec == 4;
    let show_icons_menu = sec == 0 || sec == 5;
    let show_export = sec == 0 || sec == 6;

    let subnav = div()
        .flex()
        .flex_wrap()
        .items_center()
        .gap(px(6.))
        .children(
            [
                "All Controls",
                "Skins & Presets",
                "Colors & Surfaces",
                "Geometry & Controls",
                "Logo & Shaders",
                "Icons & Menu",
                "Export & Admin",
            ]
            .into_iter()
            .enumerate()
            .map(|(idx, lbl)| {
                let active = sec == idx;
                div()
                    .id(("app-sec-tab", idx))
                    .flex()
                    .items_center()
                    .gap(px(6.))
                    .px(px(11.))
                    .py(px(6.))
                    .rounded(theme.radii.sm)
                    .cursor_pointer()
                    .border_1()
                    .border_color(if active { theme.accent_border } else { theme.border_subtle })
                    .bg(if active { theme.accent_surface } else { theme.bg_surface })
                    .font_family(theme.font_mono)
                    .text_size(px(11.5))
                    .text_color(if active { theme.text_primary } else { theme.text_secondary })
                    .hover(|st| {
                        if active { st } else { st.bg(theme.bg_surface_hover).text_color(theme.text_primary) }
                    })
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.appearance_section = idx;
                        cx.notify();
                    }))
                    .when(active, |d| d.child(div().size(px(5.)).bg(theme.accent)))
                    .child(lbl)
            }),
        );

    div()
        .flex()
        .flex_col()
        .gap(px(16.))
        // 1. Live Interactive Mini Preview Studio Banner
        .child(render_live_preview(&theme, &brand_name, &brand_tagline, cx))
        .child(subnav)
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .justify_between()
                .gap(px(10.))
                .px(px(14.))
                .py(px(10.))
                .rounded(theme.radii.md)
                .bg(theme.bg_surface)
                .border_1()
                .border_color(theme.border_subtle)
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .child(icon(IconName::Palette, 15., theme.accent))
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(1.))
                                .child(
                                    div()
                                        .text_size(px(12.5))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(if app.use_server_theme {
                                            "Active Theme Source: Server Default"
                                        } else {
                                            "Active Theme Source: My Personal Style"
                                        }),
                                )
                                .child(
                                    div()
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child("Toggle anytime between the server/share default theme and your personal client override without losing your saved style."),
                                ),
                        ),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(6.))
                        .child(pill_btn(
                            "th-src-srv",
                            "Server Default",
                            app.use_server_theme,
                            cx.listener(|this, _, _, cx| {
                                if !this.use_server_theme {
                                    this.toggle_theme_source_action(cx);
                                }
                            }),
                        ))
                        .child(pill_btn(
                            "th-src-cli",
                            "My Custom Style",
                            !app.use_server_theme,
                            cx.listener(|this, _, _, cx| {
                                if this.use_server_theme {
                                    this.toggle_theme_source_action(cx);
                                }
                            }),
                        )),
                ),
        )
        // 1B. Signature Complete Skins
        .when(show_skins, |root_d| root_d.child(
            Card::new()
                .child(section_header(
                    "Signature Complete Skins",
                    "Transform the entire shell layout, GPU backdrop atmosphere, card silhouette, typography, and color system in one click.",
                    &theme,
                ))
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(10.))
                        .children(ThemeSkin::ALL.iter().copied().enumerate().map(|(i, skin)| {
                            div()
                                .id(("theme-skin", i))
                                .min_w(px(160.))
                                .flex_1()
                                .p(px(12.))
                                .rounded(theme.radii.md)
                                .cursor_pointer()
                                .bg(theme.bg_inset)
                                .border_1()
                                .border_color(theme.border_subtle)
                                .hover(|st| st.bg(theme.bg_surface_hover).border_color(theme.accent))
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.update_theme(|c| skin.apply(c), cx);
                                    this.push_toast("Skin applied", skin.label(), Tone::Accent, cx);
                                }))
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .mb(px(3.))
                                        .child(
                                            div()
                                                .font_family(theme.font_display)
                                                .text_size(px(14.))
                                                .font_weight(FontWeight::BOLD)
                                                .text_color(theme.text_primary)
                                                .child(skin.label()),
                                        )
                                        .child(icon(IconName::Sparkles, 13., theme.accent)),
                                )
                                .child(
                                    div()
                                        .text_size(px(11.5))
                                        .text_color(theme.text_muted)
                                        .child(skin.subtitle()),
                                )
                        })),
                ),
        ))
        // 1C. Logo & Navigation Architecture Studio
        .when(show_logo_shaders, |root_d| root_d.child(
            Card::new()
                .child(section_header(
                    "Logo, Sidebar & Navigation Layout",
                    "Swap the brand emblem (upload any image or pick a geometric mark), move or hide the sidebar, or switch to a Top Nav Bar or Floating Bottom Dock.",
                    &theme,
                ))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(14.))
                        // Logo Mark row
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .gap(px(14.))
                                .p(px(12.))
                                .rounded(theme.radii.md)
                                .bg(theme.bg_inset)
                                .border_1()
                                .border_color(theme.border_subtle)
                                .child(app.render_brand_logo(44., cx))
                                .child(
                                    div()
                                        .flex_1()
                                        .min_w(px(240.))
                                        .flex()
                                        .flex_col()
                                        .gap(px(8.))
                                        .child(
                                            div()
                                                .flex()
                                                .flex_wrap()
                                                .items_center()
                                                .gap(px(6.))
                                                .children(LogoMark::ALL.iter().copied().enumerate().map(|(i, mk)| {
                                                    pill_btn(
                                                        ("logo-mk", i),
                                                        mk.label(),
                                                        cfg.logo_mark == mk,
                                                        cx.listener(move |this, _, _, cx| {
                                                            this.update_theme(|c| c.logo_mark = mk, cx);
                                                        }),
                                                    )
                                                })),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_wrap()
                                                .items_center()
                                                .gap(px(6.))
                                                .child(
                                                    div()
                                                        .text_size(px(11.5))
                                                        .text_color(theme.text_muted)
                                                        .mr(px(4.))
                                                        .child("Shape:"),
                                                )
                                                .children(LogoShape::ALL.iter().copied().enumerate().map(|(i, sh)| {
                                                    pill_btn(
                                                        ("logo-sh", i),
                                                        sh.label(),
                                                        cfg.logo_shape == sh,
                                                        cx.listener(move |this, _, _, cx| {
                                                            this.update_theme(|c| c.logo_shape = sh, cx);
                                                        }),
                                                    )
                                                })),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_wrap()
                                                .items_center()
                                                .gap(px(8.))
                                                .child(
                                                    Button::new("upload-custom-logo", "Upload Logo")
                                                        .variant(ButtonVariant::Soft)
                                                        .size(ButtonSize::Xs)
                                                        .leading_icon(IconName::Upload)
                                                        .on_click(cx.listener(|this, _, _, _| {
                                                            this.open_custom_logo_picker();
                                                        })),
                                                )
                                                .child(
                                                    Button::new("replay-boot-seq", "Replay Boot Shader")
                                                        .variant(ButtonVariant::Secondary)
                                                        .size(ButtonSize::Xs)
                                                        .leading_icon(IconName::Play)
                                                        .on_click(cx.listener(|this, _, _, cx| {
                                                            this.replay_boot_sequence(cx);
                                                        })),
                                                )
                                                .child(
                                                    div().flex_1().min_w(px(180.)).child(
                                                        Input::new("custom-logo-url", app.custom_logo_url_input.downgrade())
                                                            .placeholder("or paste logo URL (https://... or data:image/...)")
                                                            .size(InputSize::Sm),
                                                    ),
                                                )
                                                .child(
                                                    Button::new("apply-custom-logo-url", "Apply")
                                                        .variant(ButtonVariant::Secondary)
                                                        .size(ButtonSize::Xs)
                                                        .on_click(cx.listener(|this, _, _, cx| {
                                                            this.apply_custom_logo_url(cx);
                                                        })),
                                                ),
                                        ),
                                ),
                        )
                        // Shell Layout + Sidebar Material row
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .gap(px(14.))
                                .child(
                                    div()
                                        .flex_1()
                                        .min_w(px(280.))
                                        .flex()
                                        .flex_col()
                                        .gap(px(6.))
                                        .child(
                                            div()
                                                .text_size(px(12.5))
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(theme.text_primary)
                                                .child("Navigation layout"),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_wrap()
                                                .gap(px(6.))
                                                .children(ShellLayout::ALL.iter().copied().enumerate().map(|(i, sl)| {
                                                    pill_btn(
                                                        ("nav-ly", i),
                                                        sl.label(),
                                                        cfg.shell_layout == sl,
                                                        cx.listener(move |this, _, _, cx| {
                                                            this.update_theme(|c| c.shell_layout = sl, cx);
                                                        }),
                                                    )
                                                })),
                                        ),
                                )
                                .child(
                                    div()
                                        .flex_1()
                                        .min_w(px(240.))
                                        .flex()
                                        .flex_col()
                                        .gap(px(6.))
                                        .child(
                                            div()
                                                .text_size(px(12.5))
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(theme.text_primary)
                                                .child("Sidebar style (when sidebar is active)"),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_wrap()
                                                .gap(px(6.))
                                                .children(SidebarMaterial::ALL.iter().copied().enumerate().map(|(i, sm)| {
                                                    pill_btn(
                                                        ("sb-mat", i),
                                                        sm.label(),
                                                        cfg.sidebar_material == sm,
                                                        cx.listener(move |this, _, _, cx| {
                                                            this.update_theme(|c| c.sidebar_material = sm, cx);
                                                        }),
                                                    )
                                                })),
                                        ),
                                ),
                        ),
                ),
        ))
        // 1D. Live WebGL2 GLSL Shaders & Canvas Backdrops
        .when(show_logo_shaders, |root_d| root_d.child(
            Card::new()
                .child(section_header(
                    "GPU Backdrops & Live WebGL2 GLSL Shaders",
                    "Run real-time procedural fragment shaders behind your drive — or write your own Shadertoy-compatible GLSL.",
                    &theme,
                ))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(12.))
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .gap(px(6.))
                                .children(CanvasBackdrop::ALL.iter().copied().enumerate().map(|(i, cb)| {
                                    pill_btn(
                                        ("bd-mode", i),
                                        cb.label(),
                                        cfg.backdrop == cb,
                                        cx.listener(move |this, _, _, cx| {
                                            this.update_theme(|c| c.backdrop = cb, cx);
                                        }),
                                    )
                                })),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(8.))
                                .p(px(12.))
                                .rounded(theme.radii.md)
                                .bg(theme.bg_inset)
                                .border_1()
                                .border_color(if cfg.backdrop == CanvasBackdrop::Shader { theme.accent_border } else { theme.border_subtle })
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .flex_wrap()
                                        .gap(px(8.))
                                        .child(
                                            div()
                                                .text_size(px(12.))
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(theme.text_primary)
                                                .child("GLSL Fragment Shaders (click any preset to run live)"),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .gap(px(5.))
                                                .child(
                                                    div()
                                                        .text_size(px(11.))
                                                        .text_color(theme.text_muted)
                                                        .child("Intensity:"),
                                                )
                                                .children(ShaderIntensity::ALL.iter().copied().enumerate().map(|(i, si)| {
                                                    pill_btn(
                                                        ("sh-int", i),
                                                        si.label(),
                                                        cfg.shader_intensity == si,
                                                        cx.listener(move |this, _, _, cx| {
                                                            this.update_theme(|c| {
                                                                c.backdrop = CanvasBackdrop::Shader;
                                                                c.shader_intensity = si;
                                                            }, cx);
                                                        }),
                                                    )
                                                })),
                                        ),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .flex_wrap()
                                        .gap(px(6.))
                                        .children(ShaderPreset::ALL.iter().copied().enumerate().map(|(i, sp)| {
                                            let active = cfg.backdrop == CanvasBackdrop::Shader && cfg.shader_preset == sp;
                                            pill_btn(
                                                ("sh-pre", i),
                                                sp.label(),
                                                active,
                                                cx.listener(move |this, _, _, cx| {
                                                    this.update_theme(|c| {
                                                        c.backdrop = CanvasBackdrop::Shader;
                                                        c.shader_preset = sp;
                                                    }, cx);
                                                }),
                                            )
                                        })),
                                )
                                .when(cfg.backdrop == CanvasBackdrop::Shader && cfg.shader_preset == ShaderPreset::CustomGlsl, |d| {
                                    d.child(
                                        div()
                                            .flex()
                                            .flex_col()
                                            .gap(px(8.))
                                            .pt(px(6.))
                                            .border_t_1()
                                            .border_color(theme.border_subtle)
                                            .child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(11.))
                                                    .text_color(theme.text_muted)
                                                    .child("Uniforms: iResolution (vec2) · iTime (float) · iAccent (vec3) · iBg (vec3) · iDark (float) — entry: void mainImage(out vec4 fragColor, in vec2 fragCoord)"),
                                            )
                                            .child(
                                                div()
                                                    .w_full()
                                                    .overflow_hidden()
                                                    .font_family(theme.font_mono)
                                                    .child(
                                                        Input::new("custom-glsl-input", app.custom_shader_input.downgrade())
                                                            .placeholder("void mainImage(out vec4 O, in vec2 F) { ... }")
                                                            .size(InputSize::Md),
                                                    ),
                                            )
                                            .when_some(app.shader_error.clone(), |col, err| {
                                                col.child(
                                                    div()
                                                        .p(px(8.))
                                                        .rounded(theme.radii.sm)
                                                        .bg(theme.danger_soft)
                                                        .border_1()
                                                        .border_color(theme.danger)
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(11.))
                                                        .text_color(theme.danger)
                                                        .child(err),
                                                )
                                            })
                                            .child(
                                                div()
                                                    .flex()
                                                    .items_center()
                                                    .gap(px(8.))
                                                    .child(
                                                        Button::new("compile-custom-glsl", "Compile & Run Shader")
                                                            .variant(ButtonVariant::Primary)
                                                            .size(ButtonSize::Xs)
                                                            .leading_icon(IconName::Sparkles)
                                                            .on_click(cx.listener(|this, _, _, cx| {
                                                                this.apply_custom_shader_glsl(cx);
                                                            })),
                                                    )
                                                    .child(
                                                        Button::new("reset-custom-glsl", "Reset Template")
                                                            .variant(ButtonVariant::Ghost)
                                                            .size(ButtonSize::Xs)
                                                            .on_click(cx.listener(|this, _, _, cx| {
                                                                this.reset_custom_shader_template(cx);
                                                            })),
                                                    ),
                                            ),
                                    )
                                }),
                        ),
                ),
        ))
        // 2. Visual Theme Presets
        .when(show_skins, |root_d| root_d.child(
            Card::new()
                .child(section_header(
                    "Theme Presets",
                    "Curated dark, atmospheric, and editorial light surfaces — click to preview live.",
                    &theme,
                ))
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(10.))
                        .children(ThemePreset::ALL.iter().copied().enumerate().map(|(i, p)| {
                            let active = cfg.preset == p && cfg.custom_canvas_hex.is_none();
                            let (c_can, c_side, c_surf, c_txt, c_acc) = p.preview_swatches();
                            div()
                                .id(("theme-preset-card", i))
                                .min_w(px(155.))
                                .flex_1()
                                .p(px(10.))
                                .rounded(theme.radii.md)
                                .cursor_pointer()
                                .bg(if active { theme.accent_surface } else { theme.bg_inset })
                                .border_1()
                                .border_color(if active { theme.accent } else { theme.border_subtle })
                                .hover(|st| st.border_color(theme.accent_border))
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.update_theme(
                                        |c| {
                                            c.preset = p;
                                            c.accent = p.default_accent();
                                            c.custom_accent_hex = None;
                                            c.custom_canvas_hex = None;
                                        },
                                        cx,
                                    );
                                }))
                                // Mini swatch mockup bar
                                .child(
                                    div()
                                        .flex()
                                        .h(px(42.))
                                        .mb(px(8.))
                                        .rounded(px(6.))
                                        .overflow_hidden()
                                        .border_1()
                                        .border_color(with_alpha(c_txt, 0.14))
                                        .child(
                                            // mini sidebar
                                            div()
                                                .w(px(34.))
                                                .h_full()
                                                .bg(c_side)
                                                .p(px(5.))
                                                .flex()
                                                .flex_col()
                                                .gap(px(4.))
                                                .child(div().w(px(16.)).h(px(4.)).rounded_full().bg(c_acc))
                                                .child(div().w(px(20.)).h(px(3.)).rounded_full().bg(with_alpha(c_txt, 0.25)))
                                                .child(div().w(px(14.)).h(px(3.)).rounded_full().bg(with_alpha(c_txt, 0.16))),
                                        )
                                        .child(
                                            // mini canvas + surface card
                                            div()
                                                .flex_1()
                                                .h_full()
                                                .bg(c_can)
                                                .p(px(6.))
                                                .flex()
                                                .flex_col()
                                                .justify_between()
                                                .child(
                                                    div()
                                                        .flex()
                                                        .items_center()
                                                        .justify_between()
                                                        .child(div().w(px(44.)).h(px(4.)).rounded_full().bg(with_alpha(c_txt, 0.72)))
                                                        .child(div().w(px(18.)).h(px(7.)).rounded_full().bg(c_acc)),
                                                )
                                                .child(
                                                    div()
                                                        .flex()
                                                        .gap(px(4.))
                                                        .child(div().flex_1().h(px(14.)).rounded(px(3.)).bg(c_surf))
                                                        .child(div().flex_1().h(px(14.)).rounded(px(3.)).bg(c_surf)),
                                                ),
                                        ),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .child(
                                            div()
                                                .text_size(px(12.5))
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(theme.text_primary)
                                                .child(p.label()),
                                        )
                                        .when(active, |d| {
                                            d.child(icon(IconName::CheckCircle, 13., theme.accent))
                                        }),
                                )
                                .child(
                                    div()
                                        .mt(px(2.))
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .truncate()
                                        .child(p.tagline()),
                                )
                        })),
                ),
        ))
        // 3. Accent Swatches + Arbitrary Custom Hex Colors (Accent, Canvas & Surface)
        .when(show_colors, |root_d| root_d.child(
            Card::new()
                .child(section_header(
                    "Accent & Custom Hex Colors",
                    "Pick a curated signal swatch or enter any #RRGGBB hex — foreground contrast adjusts automatically for WCAG AA.",
                    &theme,
                ))
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(8.))
                        .children(AccentPreset::ALL.iter().copied().enumerate().map(|(i, a)| {
                            let active = cfg.accent == a && cfg.custom_accent_hex.is_none();
                            div()
                                .id(("acc-swatch", i))
                                .flex()
                                .items_center()
                                .gap(px(7.))
                                .px(px(10.))
                                .py(px(6.))
                                .rounded(theme.radii.pill)
                                .cursor_pointer()
                                .bg(if active { theme.accent_surface } else { theme.bg_inset })
                                .border_1()
                                .border_color(if active { theme.accent } else { theme.border_subtle })
                                .hover(|st| st.border_color(theme.accent_border))
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.update_theme(
                                        |c| {
                                            c.accent = a;
                                            c.custom_accent_hex = None;
                                        },
                                        cx,
                                    );
                                }))
                                .child(
                                    div()
                                        .size(px(13.))
                                        .rounded_full()
                                        .bg(a.swatch())
                                        .border_1()
                                        .border_color(with_alpha(theme.text_primary, 0.25)),
                                )
                                .child(
                                    div()
                                        .text_size(px(12.))
                                        .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                        .text_color(if active { theme.text_primary } else { theme.text_secondary })
                                        .child(a.label()),
                                )
                        })),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(12.))
                        .pt(px(6.))
                        .border_t_1()
                        .border_color(theme.border_subtle)
                        .child(
                            div()
                                .flex_1()
                                .min_w(px(260.))
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .child(
                                    div().flex_1().child(
                                        Input::new("custom-acc-hex", app.theme_accent_hex_input.downgrade())
                                            .placeholder("Custom accent hex (e.g. #FF2E93)")
                                            .leading_icon(IconName::Palette)
                                            .size(InputSize::Sm),
                                    ),
                                )
                                .child(
                                    Button::new("apply-acc-hex", "Apply")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.apply_custom_accent_hex(cx);
                                        })),
                                )
                                .when(cfg.custom_accent_hex.is_some(), |d| {
                                    d.child(
                                        Button::new("clear-acc-hex", "Clear")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.update_theme(|c| c.custom_accent_hex = None, cx);
                                            })),
                                    )
                                }),
                        )
                        .child(
                            div()
                                .flex_1()
                                .min_w(px(260.))
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .child(
                                    div().flex_1().child(
                                        Input::new("custom-can-hex", app.theme_canvas_hex_input.downgrade())
                                            .placeholder("Custom canvas hex (e.g. #0C111B)")
                                            .leading_icon(IconName::Layers)
                                            .size(InputSize::Sm),
                                    ),
                                )
                                .child(
                                    Button::new("apply-can-hex", "Apply")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.apply_custom_canvas_hex(cx);
                                        })),
                                )
                                .when(cfg.custom_canvas_hex.is_some(), |d| {
                                    d.child(
                                        Button::new("clear-can-hex", "Clear")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.update_theme(|c| c.custom_canvas_hex = None, cx);
                                            })),
                                    )
                                }),
                        )
                        .child(
                            div()
                                .flex_1()
                                .min_w(px(260.))
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .child(
                                    div().flex_1().child(
                                        Input::new("custom-surf-hex", app.theme_surface_hex_input.downgrade())
                                            .placeholder("Custom surface hex (e.g. #0E0E12)")
                                            .leading_icon(IconName::Layers)
                                            .size(InputSize::Sm),
                                    ),
                                )
                                .child(
                                    Button::new("apply-surf-hex", "Apply")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(|this, _, _, cx| {
                                            this.apply_custom_surface_hex(cx);
                                        })),
                                )
                                .when(cfg.custom_surface_hex.is_some(), |d| {
                                    d.child(
                                        Button::new("clear-surf-hex", "Clear")
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(|this, _, _, cx| {
                                                this.update_theme(|c| c.custom_surface_hex = None, cx);
                                            })),
                                    )
                                }),
                        ),
                ),
        ))
        // 4. Surface Material, Borders, Buttons, Typography, Geometry & Density
        .when(show_geom, |root_d| root_d.child(
            div()
                .flex()
                .flex_wrap()
                .gap(px(14.))
                .child(control_card(
                    "Card silhouette",
                    "Change how every media tile looks — framed, full-bleed poster, museum Polaroid, neobrutalist, or borderless",
                    CardStyle::ALL.iter().copied().enumerate().map(|(i, cs)| {
                        pill_btn(
                            ("card-st", i),
                            cs.label(),
                            cfg.card_style == cs,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.card_style = cs, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Surface material",
                    "Border weight, glass translucency & contrast",
                    SurfaceStyle::ALL.iter().copied().enumerate().map(|(i, s)| {
                        pill_btn(
                            ("surf-st", i),
                            s.label(),
                            cfg.surface_style == s,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.surface_style = s, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Typography pairing",
                    "UI font family across navigation, titles & labels",
                    FontPairing::ALL.iter().copied().enumerate().map(|(i, f)| {
                        pill_btn(
                            ("font-pair", i),
                            f.label(),
                            cfg.font_pairing == f,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.font_pairing = f, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Border contrast",
                    "Tune architectural 1px hairlines from stealth to crisp wireframe.",
                    BorderContrast::ALL.iter().copied().enumerate().map(|(i, bc)| {
                        pill_btn(
                            ("bc-opt", i),
                            bc.label(),
                            cfg.border_contrast == bc,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.border_contrast = bc, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Primary button style",
                    "Solid flat (Evlog default), subtle depth gradient, or stark wireframe.",
                    ButtonStyle::ALL.iter().copied().enumerate().map(|(i, bs)| {
                        pill_btn(
                            ("bs-opt", i),
                            bs.label(),
                            cfg.button_style == bs,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.button_style = bs, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Corner geometry",
                    "Border radius across cards, buttons & modals",
                    RadiusScale::ALL.iter().copied().enumerate().map(|(i, r)| {
                        pill_btn(
                            ("rad-sc", i),
                            r.label(),
                            cfg.radius == r,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.radius = r, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Layout density",
                    "Spacing rhythm in sidebar & file lists",
                    Density::ALL.iter().copied().enumerate().map(|(i, d)| {
                        pill_btn(
                            ("dens-sc", i),
                            d.label(),
                            cfg.density == d,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.density = d, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Grid tile scale",
                    "Compact for huge vaults · Cinema for showcases",
                    CardSize::ALL.iter().copied().enumerate().map(|(i, sz)| {
                        pill_btn(
                            ("card-sz", i),
                            sz.label(),
                            cfg.card_size == sz,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.card_size = sz, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Sidebar width",
                    "Navigation rail footprint on desktop",
                    SidebarStyle::ALL.iter().copied().enumerate().map(|(i, sw)| {
                        pill_btn(
                            ("side-w", i),
                            sw.label(),
                            cfg.sidebar_style == sw,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.sidebar_style = sw, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(control_card(
                    "Motion profile",
                    "Spring animation speed & reduced-motion mode",
                    MotionProfile::ALL.iter().copied().enumerate().map(|(i, m)| {
                        pill_btn(
                            ("mot-pr", i),
                            m.label(),
                            cfg.motion == m,
                            cx.listener(move |this, _, _, cx| {
                                this.update_theme(|c| c.motion = m, cx);
                            }),
                        )
                    }),
                    &theme,
                ))
                .child(
                    div().flex_1().min_w(px(280.)).child(
                        Card::new().child(
                            Switch::new(
                                "toggle-file-meta",
                                if cfg.show_file_meta { 1.0 } else { 0.0 },
                            )
                            .label("Show file metadata on grid cards")
                            .description("Turn off for a pure edge-to-edge visual gallery wall")
                            .on_toggle(cx.listener(|this, _, _, cx| {
                                this.update_theme(|c| c.show_file_meta = !c.show_file_meta, cx);
                            })),
                        ),
                    ),
                ),
        ))
        // 4B. Icon Packs & Customizable Menu Content / Nesting
        .when(show_icons_menu, |root_d| root_d.child(
            Card::new()
                .child(section_header(
                    "Icon Pack & Menu Customization",
                    "Switch the global vector icon pack, toggle which navigation features appear across the Sidebar & Docks, or group them into collapsible nested folders.",
                    &theme,
                ))
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(8.))
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.))
                                .text_color(theme.text_muted)
                                .child("ICON PACK"),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .gap(px(8.))
                                .children(IconPack::ALL.iter().copied().enumerate().map(|(i, pack)| {
                                    let active = cfg.icon_pack == pack;
                                    let ic_col = if active { theme.accent } else { theme.text_primary };
                                    div()
                                        .id(("ipack-card", i))
                                        .w(px(142.))
                                        .p(px(10.))
                                        .rounded(theme.radii.md)
                                        .cursor_pointer()
                                        .bg(if active { theme.accent_surface } else { theme.bg_inset })
                                        .border_1()
                                        .border_color(if active { theme.accent_border } else { theme.border_subtle })
                                        .hover(|st| st.border_color(theme.accent))
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.update_theme(|c| c.icon_pack = pack, cx);
                                        }))
                                        .flex()
                                        .flex_col()
                                        .gap(px(6.))
                                        .child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .gap(px(8.))
                                                .child(icon_with_pack(IconName::Folder, pack, 16., ic_col))
                                                .child(icon_with_pack(IconName::Image, pack, 16., ic_col))
                                                .child(icon_with_pack(IconName::Upload, pack, 16., ic_col))
                                                .child(icon_with_pack(IconName::Sparkles, pack, 16., ic_col)),
                                        )
                                        .child(
                                            div()
                                                .text_size(px(12.))
                                                .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                                .text_color(if active { theme.accent } else { theme.text_primary })
                                                .child(pack.label()),
                                        )
                                        .child(
                                            div()
                                                .text_size(px(10.5))
                                                .text_color(theme.text_muted)
                                                .child(pack.desc()),
                                        )
                                })),
                        ),
                )
                .child(
                    div()
                        .pt(px(10.))
                        .border_t_1()
                        .border_color(theme.border_subtle)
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
                                        .flex_col()
                                        .gap(px(2.))
                                        .child(
                                            div()
                                                .font_family(theme.font_mono)
                                                .text_size(px(11.))
                                                .text_color(theme.text_muted)
                                                .child("MENU STRUCTURE & NESTING"),
                                        )
                                        .child(
                                            div()
                                                .text_size(px(11.5))
                                                .text_color(theme.text_secondary)
                                                .child("Group navigation into collapsible Library / Network / System trees (and grouped dock dividers)."),
                                        ),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(6.))
                                        .child(pill_btn(
                                            "nav-flat-btn",
                                            "Flat List",
                                            !cfg.nav_nested,
                                            cx.listener(|this, _, _, cx| {
                                                this.update_theme(|c| c.nav_nested = false, cx);
                                            }),
                                        ))
                                        .child(pill_btn(
                                            "nav-nest-btn",
                                            "Nested Groups",
                                            cfg.nav_nested,
                                            cx.listener(|this, _, _, cx| {
                                                this.update_theme(|c| c.nav_nested = true, cx);
                                            }),
                                        )),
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
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child("VISIBLE MENU ITEMS (HIDE FEATURES YOU DON'T USE)"),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .flex_wrap()
                                        .gap(px(6.))
                                        .children(crate::router::NavTab::PRIMARY.iter().copied().enumerate().map(|(i, tab)| {
                                            let slug = tab.slug();
                                            let is_locked = slug == "drive";
                                            let visible = !cfg.is_nav_tab_hidden(slug);
                                            div()
                                                .id(("menu-vis", i))
                                                .flex()
                                                .items_center()
                                                .gap(px(6.))
                                                .px(px(10.))
                                                .py(px(6.))
                                                .rounded(theme.radii.sm)
                                                .border_1()
                                                .border_color(if visible { theme.accent_border } else { theme.border_subtle })
                                                .bg(if visible { theme.accent_surface } else { theme.bg_inset })
                                                .text_size(px(12.))
                                                .font_weight(if visible { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                                                .text_color(if visible { theme.text_primary } else { theme.text_muted })
                                                .when(!is_locked, |d| {
                                                    d.cursor_pointer()
                                                        .hover(|st| st.border_color(theme.accent))
                                                        .on_click(cx.listener(move |this, _, _, cx| {
                                                            this.update_theme(|c| c.toggle_nav_tab(slug), cx);
                                                            this.sync_nav_indicator(cx);
                                                        }))
                                                })
                                                .child(icon(tab.icon(), 13.5, if visible { theme.accent } else { theme.text_muted }))
                                                .child(tab.label())
                                                .child(
                                                    div()
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(9.5))
                                                        .text_color(if visible { theme.accent } else { theme.text_muted })
                                                        .child(if is_locked { "CORE" } else if visible { "ON" } else { "HIDDEN" }),
                                                )
                                        })),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .gap(px(8.))
                                .pt(px(4.))
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.))
                                        .text_color(theme.text_muted)
                                        .child("SIDEBAR SECTIONS:"),
                                )
                                .child(pill_btn(
                                    "sb-sec-srv",
                                    if cfg.show_sidebar_servers { "Servers & Mounts: ON" } else { "Servers & Mounts: OFF" },
                                    cfg.show_sidebar_servers,
                                    cx.listener(|this, _, _, cx| {
                                        this.update_theme(|c| c.show_sidebar_servers = !c.show_sidebar_servers, cx);
                                    }),
                                ))
                                .child(pill_btn(
                                    "sb-sec-pins",
                                    if cfg.show_sidebar_pins { "Pinned Folders: ON" } else { "Pinned Folders: OFF" },
                                    cfg.show_sidebar_pins,
                                    cx.listener(|this, _, _, cx| {
                                        this.update_theme(|c| c.show_sidebar_pins = !c.show_sidebar_pins, cx);
                                    }),
                                )),
                        ),
                ),
        ))
        // 5. Portable Theme Packs (Export / Import JSON + Reset)
        .when(show_export, |root_d| root_d.child(
            Card::new()
                .child(section_header(
                    "Theme Packs (Export & Import)",
                    "Share your exact Pock Drive theme JSON with friends or paste a community theme pack.",
                    &theme,
                ))
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .items_center()
                        .gap(px(8.))
                        .child(
                            div().flex_1().min_w(px(260.)).child(
                                Input::new("theme-json-in", app.theme_import_input.downgrade())
                                    .placeholder("Paste theme JSON pack here to import…")
                                    .leading_icon(IconName::FileText)
                                    .size(InputSize::Sm),
                            ),
                        )
                        .child(
                            Button::new("theme-import-btn", "Import JSON")
                                .variant(ButtonVariant::Soft)
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.import_theme_json(cx);
                                })),
                        )
                        .child(
                            Button::new("theme-export-btn", "Copy Theme JSON")
                                .variant(ButtonVariant::Secondary)
                                .size(ButtonSize::Xs)
                                .leading_icon(IconName::Copy)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.copy_theme_json(cx);
                                })),
                        )
                        .child(
                            Button::new("theme-reset-btn", "Reset")
                                .variant(ButtonVariant::Ghost)
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.reset_personal_theme(cx);
                                })),
                        ),
                ),
        ))
        // 6. Workspace Branding & Instance Default Theme (Admin only)
        .when(is_admin && show_export, |d| {
            d.child(
                Card::new()
                    .child(section_header(
                        "Workspace Branding & Instance Default (Admin)",
                        "Personalize your self-hosted Drive's name, tagline, and default theme for all users and /public visitors — persisted in DB, zero restart required.",
                        &theme,
                    ))
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .gap(px(10.))
                            .child(
                                div().flex_1().min_w(px(200.)).child(
                                    Input::new("brand-name-in", app.brand_name_input.downgrade())
                                        .placeholder("Drive name (e.g. Studio Vault)")
                                        .leading_icon(IconName::Sparkles)
                                        .size(InputSize::Sm),
                                ),
                            )
                            .child(
                                div().flex_1().min_w(px(220.)).child(
                                    Input::new("brand-tagline-in", app.brand_tagline_input.downgrade())
                                        .placeholder("Tagline (e.g. Private creative archive)")
                                        .leading_icon(IconName::Info)
                                        .size(InputSize::Sm),
                                ),
                            )
                            .child(
                                div().flex_1().min_w(px(220.)).child(
                                    Input::new("brand-logo-in", app.brand_logo_input.downgrade())
                                        .placeholder("Custom logo URL (optional)")
                                        .leading_icon(IconName::Image)
                                        .size(InputSize::Sm),
                                ),
                            ),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .items_center()
                            .gap(px(8.))
                            .child(
                                Button::new("brand-save-btn", "Save branding")
                                    .variant(ButtonVariant::Primary)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Check)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.submit_workspace_branding(false, cx);
                                    })),
                            )
                            .child(
                                Button::new("brand-publish-theme", "Set my current theme as default for everyone")
                                    .variant(ButtonVariant::Soft)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::Palette)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.submit_workspace_branding(true, cx);
                                    })),
                            ),
                    ),
            )
        })
}

fn render_live_preview(
    theme: &Theme,
    brand_name: &str,
    brand_tagline: &str,
    cx: &mut Context<PockApp>,
) -> Div {
    let cfg = &theme.config;
    let active_accent_hex = cfg
        .custom_accent_hex
        .clone()
        .unwrap_or_else(|| cfg.accent.hex_str().to_string());

    div()
        .flex()
        .flex_wrap()
        .items_center()
        .justify_between()
        .gap(px(16.))
        .p(px(16.))
        .rounded(theme.radii.lg)
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_default)
        .shadow(theme.shadow_sm())
        .child(
            // Mini Pock Drive window mockup reflecting live tokens
            div()
                .flex()
                .flex_1()
                .min_w(px(300.))
                .h(px(116.))
                .rounded(theme.radii.md)
                .overflow_hidden()
                .bg(theme.bg_canvas)
                .border_1()
                .border_color(theme.border_default)
                .child(
                    div()
                        .w(px(96.))
                        .h_full()
                        .bg(theme.bg_sidebar)
                        .border_r_1()
                        .border_color(theme.border_subtle)
                        .p(px(10.))
                        .flex()
                        .flex_col()
                        .justify_between()
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(6.))
                                .child(brand_logo(18.))
                                .child(
                                    div()
                                        .truncate()
                                        .text_size(px(11.))
                                        .font_weight(FontWeight::BOLD)
                                        .text_color(theme.text_primary)
                                        .child(brand_name.to_string()),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(4.))
                                .child(
                                    div()
                                        .h(px(18.))
                                        .px(px(6.))
                                        .rounded(theme.radii.sm)
                                        .bg(theme.accent_surface)
                                        .flex()
                                        .items_center()
                                        .text_size(px(10.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.accent)
                                        .child("Files"),
                                )
                                .child(
                                    div()
                                        .h(px(16.))
                                        .px(px(6.))
                                        .flex()
                                        .items_center()
                                        .text_size(px(10.))
                                        .text_color(theme.text_muted)
                                        .child("Pinned"),
                                ),
                        ),
                )
                .child(
                    div()
                        .flex_1()
                        .h_full()
                        .p(px(10.))
                        .flex()
                        .flex_col()
                        .justify_between()
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .justify_between()
                                .child(
                                    div()
                                        .flex()
                                        .flex_col()
                                        .child(
                                            div()
                                                .text_size(px(12.))
                                                .font_weight(FontWeight::BOLD)
                                                .text_color(theme.text_primary)
                                                .child("Live Theme Studio"),
                                        )
                                        .when(!brand_tagline.is_empty(), |d| {
                                            d.child(
                                                div()
                                                    .text_size(px(10.))
                                                    .text_color(theme.text_muted)
                                                    .child(brand_tagline.to_string()),
                                            )
                                        }),
                                )
                                .child(
                                    div()
                                        .px(px(8.))
                                        .py(px(3.))
                                        .rounded(theme.radii.sm)
                                        .bg(theme.accent)
                                        .text_size(px(10.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.accent_fg)
                                        .child("Action"),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .gap(px(8.))
                                .children((0..3).map(|ci| {
                                    div()
                                        .flex_1()
                                        .h(px(46.))
                                        .rounded(theme.radii.sm)
                                        .bg(theme.bg_surface)
                                        .border_1()
                                        .border_color(if ci == 0 {
                                            theme.accent_border
                                        } else {
                                            theme.border_subtle
                                        })
                                        .p(px(6.))
                                        .flex()
                                        .flex_col()
                                        .justify_between()
                                        .child(
                                            div()
                                                .w(px(28.))
                                                .h(px(4.))
                                                .rounded_full()
                                                .bg(if ci == 0 { theme.accent } else { theme.border_strong }),
                                        )
                                        .child(
                                            div()
                                                .text_size(px(9.5))
                                                .font_family(theme.font_mono)
                                                .text_color(theme.text_muted)
                                                .child(match ci {
                                                    0 => cfg.preset.label(),
                                                    1 => cfg.surface_style.label(),
                                                    _ => cfg.font_pairing.label(),
                                                }),
                                        )
                                })),
                        ),
                ),
        )
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(6.))
                .min_w(px(210.))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(6.))
                        .child(Badge::new(cfg.preset.label()).tone(Tone::Accent).dot(true))
                        .child(Badge::new(active_accent_hex).tone(Tone::Neutral)),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child(format!(
                            "{} · {} · {}",
                            cfg.radius.label(),
                            cfg.density.label(),
                            cfg.card_size.label()
                        )),
                )
                .child(
                    div()
                        .flex()
                        .gap(px(6.))
                        .pt(px(2.))
                        .child(
                            Button::new(
                                "quick-toggle-mode",
                                if theme.is_dark { "Switch to Light" } else { "Switch to Dark" },
                            )
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Xs)
                            .leading_icon(if theme.is_dark { IconName::Sun } else { IconName::Moon })
                            .on_click(cx.listener(|this, _, _, cx| {
                                let dark_now = cx.theme().is_dark;
                                this.update_theme(
                                    |c| {
                                        c.custom_canvas_hex = None;
                                        c.custom_surface_hex = None;
                                        if dark_now {
                                            c.preset = ThemePreset::GalleryLight;
                                            c.accent = AccentPreset::CobaltSignal;
                                        } else {
                                            c.preset = ThemePreset::EvlogNoir;
                                            c.accent = AccentPreset::CobaltSignal;
                                        }
                                    },
                                    cx,
                                );
                            })),
                        )
                        .child(
                            Button::new("preview-replay-boot", "Boot Shader")
                                .variant(ButtonVariant::Secondary)
                                .size(ButtonSize::Xs)
                                .leading_icon(IconName::Play)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.replay_boot_sequence(cx);
                                })),
                        )
                        .child(
                            Button::new("preview-reset-evlog", "Reset Evlog")
                                .variant(ButtonVariant::Ghost)
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.reset_personal_theme(cx);
                                })),
                        ),
                ),
        )
}

fn section_header(title: &'static str, subtitle: &'static str, theme: &Theme) -> Div {
    div()
        .flex()
        .flex_col()
        .gap(px(3.))
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(7.))
                .child(div().size(px(6.)).bg(theme.accent))
                .child(
                    div()
                        .text_size(theme.ty.body)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child(title),
                ),
        )
        .child(
            div()
                .text_size(px(12.))
                .text_color(theme.text_muted)
                .child(subtitle),
        )
}

fn control_card(
    title: &'static str,
    subtitle: &'static str,
    buttons: impl IntoIterator<Item = Button>,
    theme: &Theme,
) -> Div {
    div().flex_1().min_w(px(280.)).child(
        Card::new()
            .child(section_header(title, subtitle, theme))
            .child(div().flex().flex_wrap().gap(px(6.)).children(buttons)),
    )
}

fn pill_btn(
    id: impl Into<ElementId>,
    label: &'static str,
    active: bool,
    on_click: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
) -> Button {
    Button::new(id, label)
        .variant(if active {
            ButtonVariant::Primary
        } else {
            ButtonVariant::Secondary
        })
        .size(ButtonSize::Xs)
        .on_click(on_click)
}
