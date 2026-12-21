use std::rc::Rc;
use std::sync::Arc;

use gpui::{prelude::*, *};

use crate::components::avatar::{AvatarSize, AvatarStack};
use crate::components::badge::{TagChip, Tone};
use crate::icon::{IconName, icon};
use crate::theme::{CardStyle, Theme, ThemeExt, hex, transparent, with_alpha};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum FileKind {
    Folder,
    Document,
    Image,
    Video,
    Model3D,
    ProjectDb,
    Other,
}

impl FileKind {
    pub fn icon(self) -> IconName {
        match self {
            Self::Folder => IconName::Folder,
            Self::Document => IconName::FileText,
            Self::Image => IconName::Image,
            Self::Video => IconName::Video,
            Self::Model3D => IconName::Cube,
            Self::ProjectDb => IconName::Database,
            Self::Other => IconName::File,
        }
    }

    pub fn tint(self, theme: &Theme) -> Hsla {
        match self {
            Self::Folder => theme.accent,
            Self::Document => hex(if theme.is_dark { 0x60A5FA } else { 0x2563EB }),
            Self::Image => hex(if theme.is_dark { 0x34D399 } else { 0x059669 }),
            Self::Video => hex(if theme.is_dark { 0xF472B6 } else { 0xDB2777 }),
            Self::Model3D => hex(if theme.is_dark { 0xA78BFA } else { 0x7C3AED }),
            Self::ProjectDb => hex(if theme.is_dark { 0xFBBF24 } else { 0xD97706 }),
            Self::Other => theme.text_secondary,
        }
    }
}

#[derive(Clone)]
pub struct DriveItemMeta {
    pub id: SharedString,
    pub name: SharedString,
    pub kind: FileKind,
    pub size: SharedString,
    pub updated: SharedString,
    pub tags: Vec<SharedString>,
    pub collaborators: Vec<SharedString>,
    pub starred: bool,
    pub locked: bool,
}

#[inline]
fn fast_id_hash(s: &str) -> u64 {
    let mut h: u64 = 0xcbf29ce484222325;
    for b in s.as_bytes() {
        h ^= *b as u64;
        h = h.wrapping_mul(0x100000001b3);
    }
    h
}

type ItemHandler = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>;
type ContextHandler = Rc<dyn Fn(&MouseDownEvent, &mut Window, &mut App)>;

/// Drive-native list row composing icons, tags, collaborator stack, selection ring & quick actions.
#[derive(IntoElement)]
pub struct FileRow {
    item: DriveItemMeta,
    selected: bool,
    flush: bool,
    compact: bool,
    thumbnail: Option<Arc<gpui::RenderImage>>,
    on_select: Option<ItemHandler>,
    on_star: Option<ItemHandler>,
    on_inspect: Option<ItemHandler>,
    on_context_menu: Option<ContextHandler>,
}

impl FileRow {
    pub fn new(item: DriveItemMeta) -> Self {
        Self {
            item,
            selected: false,
            flush: false,
            compact: false,
            thumbnail: None,
            on_select: None,
            on_star: None,
            on_inspect: None,
            on_context_menu: None,
        }
    }

    pub fn selected(mut self, sel: bool) -> Self {
        self.selected = sel;
        self
    }

    /// Flush architectural table row (zero outer radius, crisp 2px left accent rail on selection).
    pub fn flush(mut self, flush: bool) -> Self {
        self.flush = flush;
        self
    }

    pub fn compact(mut self, compact: bool) -> Self {
        self.compact = compact;
        self
    }

    pub fn thumbnail(mut self, thumb: Option<Arc<gpui::RenderImage>>) -> Self {
        self.thumbnail = thumb;
        self
    }

    pub fn on_select(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_select = Some(Rc::new(handler));
        self
    }

    pub fn on_star(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_star = Some(Rc::new(handler));
        self
    }

    pub fn on_inspect(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_inspect = Some(Rc::new(handler));
        self
    }

    pub fn on_context_menu(
        mut self,
        handler: impl Fn(&MouseDownEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_context_menu = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for FileRow {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let tint = self.item.kind.tint(&theme);
        let id_key = fast_id_hash(self.item.id.as_ref());

        let mut row = div()
            .id(("file-row", id_key))
            .relative()
            .flex()
            .items_center()
            .justify_between()
            .gap(px(if self.compact { 10. } else { 12. }))
            .w_full()
            .h(px(if self.compact { 64. } else { 58. }))
            .px(px(if self.compact { 12. } else { 14. }))
            .when(!self.flush, |d| {
                d.rounded(theme.radii.md)
                    .border_1()
                    .border_color(if self.selected {
                        theme.accent_border
                    } else {
                        theme.border_subtle
                    })
            })
            .cursor_pointer()
            .bg(if self.selected {
                theme.accent_surface
            } else {
                theme.bg_surface
            })
            .hover(|s| {
                s.bg(if self.selected {
                    theme.accent_surface
                } else {
                    theme.bg_surface_hover
                })
            })
            .when(self.selected && self.flush, |d| {
                d.child(
                    div()
                        .absolute()
                        .top_0()
                        .bottom_0()
                        .left_0()
                        .w(px(2.5))
                        .bg(theme.accent),
                )
            });

        if let Some(h) = self.on_select {
            row = row.on_click(move |ev, w, cx| h(ev, w, cx));
        }
        if let Some(h) = self.on_context_menu {
            row = row.on_mouse_down(MouseButton::Right, move |ev, w, cx| {
                cx.stop_propagation();
                h(ev, w, cx);
            });
        }

        row.child(
            div()
                .flex()
                .items_center()
                .gap(px(11.))
                .flex_1()
                .min_w_0()
                .child(if let Some(thumb) = self.thumbnail {
                    div()
                        .flex()
                        .items_center()
                        .justify_center()
                        .flex_none()
                        .size(px(36.))
                        .rounded(theme.radii.sm)
                        .overflow_hidden()
                        .bg(theme.bg_inset)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .child(img(thumb).size_full().object_fit(ObjectFit::Cover))
                } else {
                    div()
                        .flex()
                        .items_center()
                        .justify_center()
                        .flex_none()
                        .size(px(34.))
                        .rounded(theme.radii.sm)
                        .bg(with_alpha(tint, if theme.is_dark { 0.16 } else { 0.11 }))
                        .border_1()
                        .border_color(with_alpha(tint, 0.25))
                        .child(icon(self.item.kind.icon(), 17., tint))
                })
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
                                .items_center()
                                .gap(px(6.))
                                .child(
                                    div()
                                        .text_size(theme.ty.body)
                                        .font_weight(FontWeight::MEDIUM)
                                        .text_color(theme.text_primary)
                                        .truncate()
                                        .child(self.item.name.clone()),
                                )
                                .when(self.item.locked, |d| {
                                    d.child(icon(IconName::Lock, 12., theme.text_muted))
                                }),
                        )
                        .when(self.compact, |d| {
                            let meta_line = if self.item.updated.is_empty() {
                                self.item.size.clone()
                            } else {
                                SharedString::from(format!("{} · {}", self.item.size, self.item.updated))
                            };
                            d.child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(theme.text_muted)
                                    .truncate()
                                    .child(meta_line),
                            )
                        })
                        .when(!self.item.tags.is_empty(), |d| {
                            d.child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(5.))
                                    .flex_wrap()
                                    .children(self.item.tags.iter().take(if self.compact { 2 } else { 6 }).enumerate().map(|(i, t)| {
                                        TagChip::parse(SharedString::from(format!("ftag-{id_key}-{i}")), t.as_ref())
                                            .tone(if i == 0 { Tone::Accent } else { Tone::Neutral })
                                    })),
                            )
                        }),
                ),
        )
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(if self.compact { 4. } else { 14. }))
                .flex_none()
                .when(!self.compact && !self.item.collaborators.is_empty(), |d| {
                    d.child(
                        AvatarStack::new(self.item.collaborators.clone())
                            .size(AvatarSize::Xs)
                            .max_visible(3),
                    )
                })
                .when(!self.compact, |d| {
                    d.child(
                        div()
                            .w(px(82.)).whitespace_nowrap()
                            .text_right()
                            .font_family(theme.font_mono)
                            .text_size(px(12.5))
                            .text_color(theme.text_secondary)
                            .child(self.item.size.clone()),
                    )
                    .child(
                        div()
                            .w(px(84.)).whitespace_nowrap()
                            .text_right()
                            .font_family(theme.font_mono)
                            .text_size(px(12.5))
                            .text_color(theme.text_muted)
                            .child(self.item.updated.clone()),
                    )
                })
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(if self.compact { 2. } else { 2. }))
                        .when_some(self.on_star, |d, h| {
                            let fg = if self.item.starred { theme.warning } else { theme.text_muted };
                            let btn_sz = if self.compact { 34. } else { 26. };
                            d.child(
                                div()
                                    .id(("rstar", id_key))
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .size(px(btn_sz))
                                    .rounded(theme.radii.sm)
                                    .cursor_pointer()
                                    .hover(|s| s.bg(theme.bg_surface_hover))
                                    .on_click(move |ev, w, cx| {
                                        cx.stop_propagation();
                                        h(ev, w, cx);
                                    })
                                    .child(icon(IconName::Star, if self.compact { 15. } else { 13. }, fg)),
                            )
                        })
                        .when_some(self.on_inspect, |d, h| {
                            let btn_sz = if self.compact { 34. } else { 26. };
                            d.child(
                                div()
                                    .id(("rinspect", id_key))
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .size(px(btn_sz))
                                    .rounded(theme.radii.sm)
                                    .cursor_pointer()
                                    .hover(|s| s.bg(theme.bg_surface_hover))
                                    .on_click(move |ev, w, cx| {
                                        cx.stop_propagation();
                                        h(ev, w, cx);
                                    })
                                    .child(icon(IconName::Eye, if self.compact { 15. } else { 13. }, theme.text_muted)),
                            )
                        }),
                ),
        )
    }
}

/// Drive-native grid card with rich media header tile, tags, and quick actions.
#[derive(IntoElement)]
pub struct FileCard {
    item: DriveItemMeta,
    subtitle: Option<SharedString>,
    selected: bool,
    fluid: bool,
    thumbnail: Option<Arc<gpui::RenderImage>>,
    on_select: Option<ItemHandler>,
    on_star: Option<ItemHandler>,
    on_inspect: Option<ItemHandler>,
    on_context_menu: Option<ContextHandler>,
}

impl FileCard {
    pub fn new(item: DriveItemMeta) -> Self {
        Self {
            item,
            subtitle: None,
            selected: false,
            fluid: false,
            thumbnail: None,
            on_select: None,
            on_star: None,
            on_inspect: None,
            on_context_menu: None,
        }
    }

    pub fn subtitle(mut self, sub: SharedString) -> Self {
        self.subtitle = Some(sub);
        self
    }

    pub fn selected(mut self, sel: bool) -> Self {
        self.selected = sel;
        self
    }

    pub fn thumbnail(mut self, thumb: Option<Arc<gpui::RenderImage>>) -> Self {
        self.thumbnail = thumb;
        self
    }

    pub fn fluid(mut self, fluid: bool) -> Self {
        self.fluid = fluid;
        self
    }


    pub fn on_select(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_select = Some(Rc::new(handler));
        self
    }

    pub fn on_star(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_star = Some(Rc::new(handler));
        self
    }

    pub fn on_inspect(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_inspect = Some(Rc::new(handler));
        self
    }

    pub fn on_context_menu(
        mut self,
        handler: impl Fn(&MouseDownEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_context_menu = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for FileCard {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let tint = self.item.kind.tint(&theme);
        let id_key = fast_id_hash(self.item.id.as_ref());
        let style = theme.config.card_style;
        let card_h = theme.config.card_size.card_height();
        let is_video = self.item.kind == FileKind::Video;
        let has_thumb = self.thumbnail.is_some();
        let subtitle: SharedString = self
            .subtitle
            .unwrap_or_else(|| SharedString::from(format!("{} · {}", self.item.size, self.item.updated)));
        let has_actions = self.on_star.is_some() || self.on_inspect.is_some();

        // Action overlay pill (Star + Inspect) shared across all card silhouettes
        let make_actions = |on_star: Option<Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>>, on_inspect: Option<Rc<dyn Fn(&ClickEvent, &mut Window, &mut App)>>| {
            let star_fg = if self.item.starred {
                theme.warning
            } else if has_thumb {
                with_alpha(hex(0xFFFFFF), 0.85)
            } else {
                theme.text_muted
            };
            let eye_fg = if has_thumb {
                with_alpha(hex(0xFFFFFF), 0.85)
            } else {
                theme.text_muted
            };
            let hover_bg = if has_thumb {
                with_alpha(hex(0xFFFFFF), 0.18)
            } else {
                theme.bg_surface_hover
            };
            div()
                .absolute()
                .top(px(7.))
                .right(px(7.))
                .flex()
                .items_center()
                .gap(px(2.))
                .when(has_thumb, |bar| {
                    bar.px(px(3.))
                        .py(px(2.))
                        .rounded(theme.radii.md)
                        .bg(with_alpha(hex(0x000000), 0.56))
                })
                .when_some(on_star, |bar, h| {
                    bar.child(
                        div()
                            .id(("cs", id_key))
                            .flex()
                            .items_center()
                            .justify_center()
                            .size(px(22.))
                            .rounded(px(5.))
                            .cursor_pointer()
                            .hover(move |s| s.bg(hover_bg))
                            .on_click(move |ev, w, cx| {
                                cx.stop_propagation();
                                h(ev, w, cx);
                            })
                            .child(icon(IconName::Star, 12., star_fg)),
                    )
                })
                .when_some(on_inspect, |bar, h| {
                    bar.child(
                        div()
                            .id(("ci", id_key))
                            .flex()
                            .items_center()
                            .justify_center()
                            .size(px(22.))
                            .rounded(px(5.))
                            .cursor_pointer()
                            .hover(move |s| s.bg(hover_bg))
                            .on_click(move |ev, w, cx| {
                                cx.stop_propagation();
                                h(ev, w, cx);
                            })
                            .child(icon(IconName::Eye, 12., eye_fg)),
                    )
                })
        };

        let media_bg = if has_thumb {
            Background::from(theme.bg_inset)
        } else if self.item.locked {
            pattern_slash(with_alpha(tint, if theme.is_dark { 0.14 } else { 0.10 }), 2.0, 10.0)
        } else {
            Background::from(with_alpha(tint, if theme.is_dark { 0.12 } else { 0.08 }))
        };

        let media_inner = if let Some(thumb) = self.thumbnail {
            let img_el = img(thumb).size_full().object_fit(ObjectFit::Cover);
            match style {
                CardStyle::FloatingOverlay => img_el.rounded(theme.radii.lg).into_any_element(),
                CardStyle::Framed => img_el.rounded_t(theme.radii.lg).into_any_element(),
                CardStyle::Borderless => img_el.rounded(theme.radii.md).into_any_element(),
                CardStyle::Polaroid => img_el.rounded(px(2.)).into_any_element(),
                CardStyle::Neobrutalist => img_el.rounded_t(theme.radii.sm).into_any_element(),
            }
        } else {
            div()
                .flex()
                .items_center()
                .justify_center()
                .size(px(46.))
                .rounded(theme.radii.lg)
                .bg(with_alpha(tint, if theme.is_dark { 0.20 } else { 0.14 }))
                .child(icon(self.item.kind.icon(), 22., tint))
                .into_any_element()
        };

        let mut card = div()
            .id(("fc", id_key))
            .flex()
            .flex_col()
            .when(self.fluid, |d| d.w_full().min_w_0())
            .when(!self.fluid, |d| d.w(px(236.)))
            .h(px(card_h))
            .cursor_pointer();

        if let Some(h) = self.on_select {
            card = card.on_click(move |ev, w, cx| h(ev, w, cx));
        }
        if let Some(h) = self.on_context_menu {
            card = card.on_mouse_down(MouseButton::Right, move |ev, w, cx| {
                cx.stop_propagation();
                h(ev, w, cx);
            });
        }

        match style {
            // 1. CINEMA POSTER: Full-bleed edge-to-edge artwork with frosted gradient scrim & overlaid title (zero footer box!)
            CardStyle::FloatingOverlay => {
                let scrim = linear_gradient(
                    180.,
                    linear_color_stop(with_alpha(hex(0x000000), 0.0), 0.0),
                    linear_color_stop(with_alpha(hex(0x040608), 0.88), 1.0),
                )
                .color_space(ColorSpace::Oklab);

                card.relative()
                    .rounded(theme.radii.lg)
                    .overflow_hidden()
                    .bg(media_bg)
                    .border_1()
                    .border_color(if self.selected {
                        theme.accent
                    } else {
                        with_alpha(theme.border_strong, 0.45)
                    })
                    .shadow(theme.shadow_md())
                    .hover(|s| s.border_color(theme.accent))
                    .child(
                        div()
                            .relative()
                            .size_full()
                            .flex()
                            .items_center()
                            .justify_center()
                            .child(media_inner)
                            .when(has_thumb && is_video, |d| {
                                d.child(
                                    div()
                                        .absolute()
                                        .top(px(8.))
                                        .left(px(8.))
                                        .px(px(7.))
                                        .py(px(2.))
                                        .rounded_full()
                                        .bg(with_alpha(hex(0x000000), 0.68))
                                        .font_family(theme.font_mono)
                                        .text_size(px(9.5))
                                        .text_color(hex(0xFFFFFF))
                                        .child("▶ VIDEO"),
                                )
                            })
                            .when(has_actions, |d| d.child(make_actions(self.on_star, self.on_inspect)))
                            .child(
                                div()
                                    .absolute()
                                    .bottom(px(1.))
                                    .left(px(1.))
                                    .right(px(1.))
                                    .pt(px(34.))
                                    .pb(px(11.))
                                    .px(px(12.))
                                    .rounded_b(theme.radii.lg)
                                    .bg(scrim)
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .child(
                                        div()
                                            .font_family(theme.font_display)
                                            .text_size(theme.ty.body)
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(hex(0xFFFFFF))
                                            .truncate()
                                            .child(self.item.name),
                                    )
                                    .when(theme.config.show_file_meta, |d| {
                                        d.child(
                                            div()
                                                .font_family(theme.font_mono)
                                                .text_size(px(10.5))
                                                .text_color(with_alpha(hex(0xFFFFFF), 0.72))
                                                .truncate()
                                                .child(subtitle),
                                        )
                                    }),
                            ),
                    )
            }

            // 2. MUSEUM PRINT / POLAROID: Generous archival mat border, subtle print lift shadow & editorial display caption
            CardStyle::Polaroid => {
                let mat_bg = if theme.is_dark { hex(0x23211E) } else { hex(0xFFFFFF) };
                card.p(px(9.))
                    .pb(px(11.))
                    .gap(px(8.))
                    .rounded(theme.radii.sm)
                    .bg(mat_bg)
                    .border_1()
                    .border_color(if self.selected {
                        theme.accent
                    } else {
                        theme.border_subtle
                    })
                    .shadow(theme.shadow_md())
                    .hover(|s| s.border_color(theme.border_strong))
                    .child(
                        div()
                            .relative()
                            .flex_1()
                            .min_h_0()
                            .w_full()
                            .flex()
                            .items_center()
                            .justify_center()
                            .overflow_hidden()
                            .rounded(px(2.))
                            .bg(media_bg)
                            .border_1()
                            .border_color(with_alpha(theme.border_default, 0.55))
                            .child(media_inner)
                            .when(has_thumb && is_video, |d| {
                                d.child(
                                    div()
                                        .absolute()
                                        .bottom(px(6.))
                                        .left(px(6.))
                                        .px(px(6.))
                                        .py(px(2.))
                                        .bg(with_alpha(hex(0x000000), 0.72))
                                        .font_family(theme.font_mono)
                                        .text_size(px(9.5))
                                        .text_color(hex(0xFFFFFF))
                                        .child("▶ VIDEO"),
                                )
                            })
                            .when(has_actions, |d| d.child(make_actions(self.on_star, self.on_inspect))),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .items_center()
                            .gap(px(2.))
                            .px(px(4.))
                            .child(
                                div()
                                    .font_family(theme.font_display)
                                    .text_size(px(14.5))
                                    .font_weight(FontWeight::MEDIUM)
                                    .text_color(theme.text_primary)
                                    .truncate()
                                    .child(self.item.name),
                            )
                            .when(theme.config.show_file_meta, |d| {
                                d.child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(theme.text_muted)
                                        .truncate()
                                        .child(subtitle),
                                )
                            }),
                    )
            }

            // 3. NEOBRUTALIST: Bold 2px border + crisp 4x4px hard zero-blur offset shadow + tactile divider
            CardStyle::Neobrutalist => {
                let ink = if theme.is_dark { hex(0xF2F2F0) } else { hex(0x111111) };
                let hard_shadow = vec![BoxShadow {
                    color: (if self.selected { theme.accent } else { ink }).into(),
                    offset: point(px(4.), px(4.)),
                    blur_radius: px(0.),
                    spread_radius: px(0.),
                    inset: false,
                }];
                card.rounded(theme.radii.sm)
                    .bg(theme.bg_surface)
                    .border_2()
                    .border_color(if self.selected { theme.accent } else { ink })
                    .shadow(hard_shadow)
                    .overflow_hidden()
                    .hover(|s| s.border_color(theme.accent))
                    .child(
                        div()
                            .relative()
                            .flex_1()
                            .min_h_0()
                            .w_full()
                            .flex()
                            .items_center()
                            .justify_center()
                            .overflow_hidden()
                            .bg(media_bg)
                            .border_b_2()
                            .border_color(ink)
                            .child(media_inner)
                            .when(has_thumb && is_video, |d| {
                                d.child(
                                    div()
                                        .absolute()
                                        .bottom(px(6.))
                                        .left(px(6.))
                                        .px(px(6.))
                                        .py(px(2.))
                                        .bg(theme.accent)
                                        .border_1()
                                        .border_color(ink)
                                        .font_family(theme.font_mono)
                                        .font_weight(FontWeight::BOLD)
                                        .text_size(px(9.5))
                                        .text_color(theme.accent_fg)
                                        .child("▶ VID"),
                                )
                            })
                            .when(has_actions, |d| d.child(make_actions(self.on_star, self.on_inspect))),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .px(px(10.))
                            .py(px(8.))
                            .gap(px(3.))
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(12.5))
                                    .font_weight(FontWeight::BOLD)
                                    .text_color(theme.text_primary)
                                    .truncate()
                                    .child(self.item.name),
                            )
                            .when(theme.config.show_file_meta, |d| {
                                d.child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(theme.text_muted)
                                        .truncate()
                                        .child(subtitle),
                                )
                            }),
                    )
            }

            // 4. BORDERLESS WALL: Zero card box, zero card border — pure floating thumbnails over the canvas
            CardStyle::Borderless => {
                card.gap(px(7.))
                    .bg(transparent())
                    .child(
                        div()
                            .relative()
                            .flex_1()
                            .min_h_0()
                            .w_full()
                            .flex()
                            .items_center()
                            .justify_center()
                            .rounded(theme.radii.md)
                            .overflow_hidden()
                            .bg(media_bg)
                            .border_1()
                            .border_color(if self.selected {
                                theme.accent
                            } else {
                                with_alpha(theme.border_strong, 0.25)
                            })
                            .shadow(theme.shadow_sm())
                            .hover(|s| s.border_color(theme.accent_border))
                            .child(media_inner)
                            .when(has_thumb && is_video, |d| {
                                d.child(
                                    div()
                                        .absolute()
                                        .bottom(px(7.))
                                        .left(px(7.))
                                        .px(px(6.))
                                        .py(px(2.))
                                        .rounded(theme.radii.sm)
                                        .bg(with_alpha(hex(0x000000), 0.72))
                                        .font_family(theme.font_mono)
                                        .text_size(px(9.5))
                                        .text_color(hex(0xFFFFFF))
                                        .child("▶ VIDEO"),
                                )
                            })
                            .when(has_actions, |d| d.child(make_actions(self.on_star, self.on_inspect))),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .px(px(2.))
                            .gap(px(1.))
                            .child(
                                div()
                                    .font_family(theme.font_display)
                                    .text_size(px(13.))
                                    .font_weight(FontWeight::MEDIUM)
                                    .text_color(if self.selected { theme.accent } else { theme.text_primary })
                                    .truncate()
                                    .child(self.item.name),
                            )
                            .when(theme.config.show_file_meta, |d| {
                                d.child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(theme.text_muted)
                                        .truncate()
                                        .child(subtitle),
                                )
                            }),
                    )
            }

            // 5. FRAMED (Default): Classic architectural bordered surface card
            CardStyle::Framed => {
                card.rounded(theme.radii.lg)
                    .bg(if self.selected {
                        theme.bg_surface_elevated
                    } else {
                        theme.bg_surface
                    })
                    .border_1()
                    .border_color(if self.selected {
                        theme.accent
                    } else {
                        theme.border_default
                    })
                    .when(self.selected, |d| d.shadow(theme.shadow_md()))
                    .overflow_hidden()
                    .hover(|s| {
                        s.bg(theme.bg_surface_elevated)
                            .border_color(if self.selected {
                                theme.accent
                            } else {
                                theme.border_strong
                            })
                    })
                    .child(
                        div()
                            .relative()
                            .flex_1()
                            .min_h_0()
                            .w_full()
                            .flex()
                            .items_center()
                            .justify_center()
                            .overflow_hidden()
                            .rounded_t(theme.radii.lg)
                            .bg(media_bg)
                            .border_b_1()
                            .border_color(theme.border_subtle)
                            .child(media_inner)
                            .when(has_thumb && is_video, |d| {
                                d.child(
                                    div()
                                        .absolute()
                                        .bottom(px(8.))
                                        .left(px(8.))
                                        .px(px(6.))
                                        .py(px(2.))
                                        .rounded(theme.radii.sm)
                                        .bg(with_alpha(hex(0x000000), 0.72))
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.))
                                        .text_color(hex(0xFFFFFF))
                                        .child("▶ VIDEO"),
                                )
                            })
                            .when(has_actions, |d| d.child(make_actions(self.on_star, self.on_inspect))),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .p(px(12.))
                            .gap(px(5.))
                            .child(
                                div()
                                    .font_family(theme.font_display)
                                    .text_size(theme.ty.body)
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_primary)
                                    .truncate()
                                    .child(self.item.name),
                            )
                            .when(theme.config.show_file_meta, |d| {
                                d.child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .text_size(theme.ty.sm)
                                        .text_color(theme.text_muted)
                                        .child(subtitle)
                                        .when(!self.item.collaborators.is_empty(), |d| {
                                            d.child(
                                                AvatarStack::new(self.item.collaborators)
                                                    .size(AvatarSize::Xs)
                                                    .max_visible(2),
                                            )
                                        }),
                                )
                            }),
                    )
            }
        }
    }
}
