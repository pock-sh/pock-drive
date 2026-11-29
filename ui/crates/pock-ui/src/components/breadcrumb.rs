use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::icon::{IconName, icon};
use crate::theme::ThemeExt;

type CrumbClick = Rc<dyn Fn(&usize, &mut Window, &mut App)>;

/// Interactive Drive folder breadcrumb path (`Pock Drive › Projects › 2026`).
#[derive(IntoElement)]
pub struct Breadcrumb {
    segments: Vec<SharedString>,
    root_icon: Option<IconName>,
    on_select: Option<CrumbClick>,
}

impl Breadcrumb {
    pub fn new(segments: impl IntoIterator<Item = impl Into<SharedString>>) -> Self {
        Self {
            segments: segments.into_iter().map(Into::into).collect(),
            root_icon: Some(IconName::HardDrive),
            on_select: None,
        }
    }

    pub fn root_icon(mut self, ic: Option<IconName>) -> Self {
        self.root_icon = ic;
        self
    }

    pub fn on_select(
        mut self,
        handler: impl Fn(&usize, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_select = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for Breadcrumb {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let last = self.segments.len().saturating_sub(1);

        let mut row = div().flex().items_center().gap(px(2.)).flex_wrap();
        for (i, seg) in self.segments.into_iter().enumerate() {
            let is_last = i == last;
            let handler = self.on_select.clone();
            if i > 0 {
                row = row.child(icon(IconName::ChevronRight, 13., theme.text_muted));
            }
            let item = div()
                .id(("crumb", i))
                .flex()
                .items_center()
                .gap(px(6.))
                .h(px(28.))
                .px(px(8.))
                .rounded(theme.radii.sm)
                .text_size(theme.ty.body)
                .font_weight(if is_last {
                    FontWeight::SEMIBOLD
                } else {
                    FontWeight::MEDIUM
                })
                .text_color(if is_last {
                    theme.text_primary
                } else {
                    theme.text_secondary
                })
                .when(!is_last, |d| {
                    d.cursor_pointer()
                        .hover(|s| s.bg(theme.bg_surface_hover).text_color(theme.text_primary))
                        .when_some(handler, |d, h| d.on_click(move |_, w, cx| h(&i, w, cx)))
                })
                .when(i == 0, |d| {
                    d.when_some(self.root_icon, |d, ic| {
                        d.child(icon(
                            ic,
                            14.,
                            if is_last {
                                theme.accent
                            } else {
                                theme.text_muted
                            },
                        ))
                    })
                })
                .child(seg);
            row = row.child(item);
        }
        row
    }
}
