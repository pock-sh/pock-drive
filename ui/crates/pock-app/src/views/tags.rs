use gpui::{prelude::*, *};
use pock_ui::*;

use crate::{router::Route, PockApp};

pub fn render(app: &PockApp, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let Some(facets) = &app.tag_facets else {
        return div()
            .flex()
            .flex_col()
            .gap(px(16.))
            .child(section_heading("Tags", "Browse properties and labels applied across Drive items.", cx))
            .child(EmptyState::new(
                IconName::Tag,
                "No tags indexed yet",
                "Open any file's Inspector drawer to apply tags like project:tower-alpha or approved.",
            ));
    };

    let empty = facets.properties.is_empty() && facets.labels.is_empty();

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(section_heading(
            "Tags",
            "Click any property or label to filter matching items in Search.",
            cx,
        ))
        .when(empty, |d| {
            d.child(EmptyState::new(
                IconName::Tag,
                "No tags applied yet",
                "Open any item in Files and add key:value or label tags from the Inspector drawer.",
            ))
        })
        .when(!facets.labels.is_empty(), |d| {
            d.child(
                Card::new()
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(11.5))
                            .text_color(theme.text_muted)
                            .child("Labels"),
                    )
                    .child(div().flex().flex_wrap().gap(px(8.)).children(
                        facets.labels.iter().enumerate().map(|(i, lbl)| {
                            let tag = lbl.name.clone();
                            div()
                                .id(("tag-lbl", i))
                                .cursor_pointer()
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.search_tag = Some(tag.clone());
                                    this.navigate(
                                        Route::Search {
                                            query: String::new(),
                                            tag: Some(tag.clone()),
                                        },
                                        cx,
                                    );
                                    this.run_search(cx);
                                }))
                                .child(
                                    Badge::new(format!("{} ({})", lbl.name, lbl.count))
                                        .tone(Tone::Accent),
                                )
                        }),
                    )),
            )
        })
        .children(facets.properties.iter().enumerate().map(|(pi, prop)| {
            Card::new()
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(12.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_primary)
                        .child(prop.key.clone()),
                )
                .child(div().flex().flex_wrap().gap(px(8.)).children(
                    prop.values.iter().enumerate().map(|(vi, vc)| {
                        let full = format!("{}:{}", prop.key, vc.value);
                        let raw = full.clone();
                        div()
                            .id(("tag-prop", pi * 100 + vi))
                            .cursor_pointer()
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.search_tag = Some(full.clone());
                                this.navigate(
                                    Route::Search {
                                        query: String::new(),
                                        tag: Some(full.clone()),
                                    },
                                    cx,
                                );
                                this.run_search(cx);
                            }))
                            .child(TagChip::parse(("tp", pi * 100 + vi), &raw))
                    }),
                ))
        }))
}
