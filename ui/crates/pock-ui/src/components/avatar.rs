use gpui::{prelude::*, *};

use crate::theme::{ThemeExt, hex};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum AvatarSize {
    Xs,
    Sm,
    #[default]
    Md,
    Lg,
}

impl AvatarSize {
    pub fn px_size(self) -> f32 {
        match self {
            Self::Xs => 26.,
            Self::Sm => 28.,
            Self::Md => 34.,
            Self::Lg => 44.,
        }
    }

    fn font_px(self) -> f32 {
        match self {
            Self::Xs => 10.5,
            Self::Sm => 11.,
            Self::Md => 12.5,
            Self::Lg => 15.5,
        }
    }
}

const AVATAR_PALETTE: &[u32] = &[
    0x3B82F6, 0x8B5CF6, 0x10B981, 0xF59E0B, 0xEC4899, 0x06B6D4, 0x6366F1, 0xEF4444,
];

fn initials_of(name: &str) -> String {
    let mut parts = name.split_whitespace();
    let first = parts.next().and_then(|w| w.chars().next()).unwrap_or('?');
    let second = parts.next().and_then(|w| w.chars().next());
    match second {
        Some(b) => format!("{}{}", first.to_uppercase(), b.to_uppercase()),
        None => first.to_uppercase().to_string(),
    }
}

fn color_for(name: &str) -> Hsla {
    let h: usize = name
        .bytes()
        .fold(17usize, |acc, b| acc.wrapping_mul(31).wrapping_add(b as usize));
    hex(AVATAR_PALETTE[h % AVATAR_PALETTE.len()])
}

/// Deterministic initials avatar with optional online status dot and ring border.
#[derive(IntoElement)]
pub struct Avatar {
    name: SharedString,
    size: AvatarSize,
    online: bool,
    ring_bg: Option<Hsla>,
}

impl Avatar {
    pub fn new(name: impl Into<SharedString>) -> Self {
        Self {
            name: name.into(),
            size: AvatarSize::Md,
            online: false,
            ring_bg: None,
        }
    }

    pub fn size(mut self, size: AvatarSize) -> Self {
        self.size = size;
        self
    }

    pub fn online(mut self, online: bool) -> Self {
        self.online = online;
        self
    }

    pub fn ring_bg(mut self, bg: Hsla) -> Self {
        self.ring_bg = Some(bg);
        self
    }
}

impl RenderOnce for Avatar {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        let sz = self.size.px_size();
        let bg = color_for(self.name.as_ref());
        let ring = self.ring_bg.unwrap_or(theme.bg_surface);
        let dot_sz = (sz * 0.28).clamp(7., 11.);

        div()
            .relative()
            .flex()
            .items_center()
            .justify_center()
            .flex_none()
            .size(px(sz))
            .rounded_full()
            .bg(bg)
            .border_2()
            .border_color(ring)
            .text_size(px(self.size.font_px()))
            .font_weight(FontWeight::SEMIBOLD)
            .text_color(gpui::white())
            .child(initials_of(self.name.as_ref()))
            .when(self.online, |d| {
                d.child(
                    div()
                        .absolute()
                        .bottom(px(-1.))
                        .right(px(-1.))
                        .size(px(dot_sz))
                        .rounded_full()
                        .bg(theme.success)
                        .border_2()
                        .border_color(ring),
                )
            })
    }
}

/// Overlapping collaborator stack with `+N` overflow badge.
#[derive(IntoElement)]
pub struct AvatarStack {
    names: Vec<SharedString>,
    max_visible: usize,
    size: AvatarSize,
}

impl AvatarStack {
    pub fn new(names: impl IntoIterator<Item = impl Into<SharedString>>) -> Self {
        Self {
            names: names.into_iter().map(Into::into).collect(),
            max_visible: 4,
            size: AvatarSize::Sm,
        }
    }

    pub fn max_visible(mut self, n: usize) -> Self {
        self.max_visible = n.max(1);
        self
    }

    pub fn size(mut self, size: AvatarSize) -> Self {
        self.size = size;
        self
    }
}

impl RenderOnce for AvatarStack {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        let sz = self.size.px_size();
        let overlap = px(-sz * 0.26);
        let overflow = self.names.len().saturating_sub(self.max_visible);
        let visible = self.names.into_iter().take(self.max_visible);

        div()
            .inline_flex()
            .items_center()
            .children(visible.enumerate().map(|(i, name)| {
                div()
                    .when(i > 0, |d| d.ml(overlap))
                    .child(Avatar::new(name).size(self.size).ring_bg(theme.bg_surface))
            }))
            .when(overflow > 0, |d| {
                d.child(
                    div()
                        .ml(overlap)
                        .flex()
                        .items_center()
                        .justify_center()
                        .size(px(sz))
                        .rounded_full()
                        .bg(theme.bg_surface_active)
                        .border_2()
                        .border_color(theme.bg_surface)
                        .text_size(theme.ty.sm)
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_secondary)
                        .child(format!("+{overflow}")),
                )
            })
    }
}
