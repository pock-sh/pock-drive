use gpui::{prelude::*, *};

use crate::theme::ThemeExt;

/// Crisp keyboard shortcut keycap (`⌘`, `K`, `⇧P`).
#[derive(IntoElement)]
pub struct Kbd {
    keys: Vec<SharedString>,
}

impl Kbd {
    pub fn new(key: impl Into<SharedString>) -> Self {
        Self {
            keys: vec![key.into()],
        }
    }

    pub fn chord(keys: impl IntoIterator<Item = &'static str>) -> Self {
        Self {
            keys: keys.into_iter().map(SharedString::from).collect(),
        }
    }
}

impl RenderOnce for Kbd {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        div()
            .inline_flex()
            .items_center()
            .gap(px(3.))
            .children(self.keys.into_iter().map(|k| {
                div()
                    .inline_flex()
                    .items_center()
                    .justify_center()
                    .min_w(px(20.))
                    .h(px(20.))
                    .px(px(5.))
                    .rounded(px(5.))
                    .bg(theme.bg_surface_elevated)
                    .border_1()
                    .border_color(theme.border_default)
                    .border_b_2()
                    .font_family(theme.font_mono).text_size(px(11.5))
                    .font_weight(FontWeight::MEDIUM)
                    .text_color(theme.text_secondary)
                    .child(k)
            }))
    }
}
