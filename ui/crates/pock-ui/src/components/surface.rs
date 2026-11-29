use gpui::{prelude::*, *};

use crate::theme::ThemeExt;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Elevation {
    Flat,
    #[default]
    Raised,
    Floating,
    Inset,
    Interactive,
}

/// Multi-tier elevated surface container with crisp hairline borders & rim lighting.
#[derive(IntoElement)]
pub struct Card {
    elevation: Elevation,
    padding: Option<Pixels>,
    radius: Option<Pixels>,
    header: Option<AnyElement>,
    footer: Option<AnyElement>,
    children: Vec<AnyElement>,
}

impl Card {
    pub fn new() -> Self {
        Self {
            elevation: Elevation::Raised,
            padding: None,
            radius: None,
            header: None,
            footer: None,
            children: Vec::new(),
        }
    }

    pub fn elevation(mut self, elevation: Elevation) -> Self {
        self.elevation = elevation;
        self
    }

    pub fn padding(mut self, p: Pixels) -> Self {
        self.padding = Some(p);
        self
    }

    pub fn radius(mut self, r: Pixels) -> Self {
        self.radius = Some(r);
        self
    }

    pub fn header(mut self, el: impl IntoElement) -> Self {
        self.header = Some(el.into_any_element());
        self
    }

    pub fn footer(mut self, el: impl IntoElement) -> Self {
        self.footer = Some(el.into_any_element());
        self
    }

    pub fn child(mut self, el: impl IntoElement) -> Self {
        self.children.push(el.into_any_element());
        self
    }

    pub fn children(mut self, els: impl IntoIterator<Item = AnyElement>) -> Self {
        self.children.extend(els);
        self
    }
}

impl Default for Card {
    fn default() -> Self {
        Self::new()
    }
}

impl RenderOnce for Card {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme();
        let pad = self.padding.unwrap_or_else(|| theme.sp(18.));
        let radius = self.radius.unwrap_or(theme.radii.lg);

        let (bg, border, shadows) = match self.elevation {
            Elevation::Flat => (theme.bg_surface, theme.border_subtle, vec![]),
            Elevation::Raised => (theme.bg_surface, theme.border_default, theme.shadow_sm()),
            Elevation::Floating => (
                theme.bg_surface_elevated,
                theme.border_default,
                theme.shadow_md(),
            ),
            Elevation::Inset => (theme.bg_inset, theme.border_subtle, vec![]),
            Elevation::Interactive => (theme.bg_surface, theme.border_default, theme.shadow_sm()),
        };

        let mut root = div()
            .flex()
            .flex_col()
            .rounded(radius)
            .rounded_smoothing_ios()
            .bg(bg)
            .border_1()
            .border_color(border)
            .when(!shadows.is_empty(), |d| d.shadow(shadows))
            .when(self.elevation == Elevation::Interactive, |d| {
                d.cursor_pointer()
                    .hover(|s| s.bg(theme.bg_surface_elevated).border_color(theme.border_strong))
            });

        if let Some(header) = self.header {
            root = root.child(
                div()
                    .px(pad)
                    .py(theme.sp(12.))
                    .rounded_t(radius)
                    .border_b_1()
                    .border_color(theme.border_subtle)
                    .child(header),
            );
        }

        root = root.child(
            div()
                .flex()
                .flex_col()
                .p(pad)
                .gap(theme.sp(12.))
                .children(self.children),
        );

        if let Some(footer) = self.footer {
            root = root.child(
                div()
                    .px(pad)
                    .py(theme.sp(10.))
                    .border_t_1()
                    .border_color(theme.border_subtle)
                    .bg(theme.bg_inset)
                    .rounded_b(radius)
                    .child(footer),
            );
        }

        root
    }
}

pub fn divider(cx: &App) -> Div {
    div().w_full().h(px(1.)).bg(cx.theme().border_subtle)
}

pub fn v_divider(cx: &App) -> Div {
    div().w(px(1.)).h(px(18.)).bg(cx.theme().border_subtle)
}

pub fn section_heading(title: impl Into<SharedString>, subtitle: impl Into<SharedString>, cx: &App) -> Div {
    let theme = cx.theme();
    div()
        .flex()
        .flex_col()
        .gap(px(4.))
        .child(
            div()
                .text_size(theme.ty.display)
                .font_weight(FontWeight::SEMIBOLD)
                .text_color(theme.text_primary)
                .child(title.into()),
        )
        .child(
            div()
                .text_size(theme.ty.body)
                .text_color(theme.text_secondary)
                .child(subtitle.into()),
        )
}
