use gpui::{prelude::*, *};
use pock_api::{format_bytes, DriveNode};
use pock_ui::*;

use crate::PockApp;

fn month_label(iso: &str) -> String {
    let date = iso.split('T').next().unwrap_or("");
    let parts: Vec<&str> = date.split('-').collect();
    if parts.len() >= 2 {
        let m = match parts[1] {
            "01" => "January",
            "02" => "February",
            "03" => "March",
            "04" => "April",
            "05" => "May",
            "06" => "June",
            "07" => "July",
            "08" => "August",
            "09" => "September",
            "10" => "October",
            "11" => "November",
            "12" => "December",
            _ => parts[1],
        };
        format!("{m} {}", parts[0])
    } else {
        "Recent Media".into()
    }
}

pub fn render(app: &mut PockApp, window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let vw = f32::from(window.viewport_size().width);
    let is_phone = vw < 640.;
    let cols: usize = if vw < 480. {
        3
    } else if vw < 760. {
        4
    } else if vw < 1180. {
        5
    } else {
        6
    };
    let tile_h = if is_phone { 116. } else { 156. };
    let gap = if is_phone { 6. } else { 10. };

    let filter = app.photos_filter.clone();
    let mut visible_nodes: Vec<DriveNode> = app
        .photos_items
        .iter()
        .filter(|n| match filter.as_str() {
            "image" => n.mime.starts_with("image/"),
            "video" => n.mime.starts_with("video/"),
            _ => true,
        })
        .cloned()
        .collect();

    // Ensure thumbnails load for visible media
    if !visible_nodes.is_empty() {
        let lim = visible_nodes.len().min(60);
        app.ensure_visible_drive_thumbnails(&visible_nodes[..lim], cx);
    }

    // Group chronologically by month
    let mut groups: Vec<(String, Vec<DriveNode>)> = Vec::new();
    for node in visible_nodes.drain(..) {
        let ts = node.updated_at.as_str();
        let key = month_label(ts);
        if let Some(last) = groups.last_mut() {
            if last.0 == key {
                last.1.push(node);
                continue;
            }
        }
        groups.push((key, vec![node]));
    }

    let filter_bar = div()
        .flex()
        .flex_wrap()
        .items_center()
        .gap(px(6.))
        .children(
            [("all", "All Media"), ("image", "Photos"), ("video", "Videos")]
                .into_iter()
                .enumerate()
                .map(|(i, (val, lbl))| {
                    let active = app.photos_filter == val;
                    let v = val.to_string();
                    Button::new(("photos-flt", i), lbl)
                        .variant(if active { ButtonVariant::Primary } else { ButtonVariant::Soft })
                        .size(ButtonSize::Xs)
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.photos_filter = v.clone();
                            cx.notify();
                        }))
                }),
        );

    let header = div()
        .flex()
        .flex_wrap()
        .items_center()
        .justify_between()
        .gap(px(12.))
        .child(
            div()
                .flex()
                .flex_col()
                .gap(px(3.))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .child(div().size(px(8.)).bg(theme.accent))
                        .child(
                            div()
                                .text_size(theme.ty.display)
                                .font_weight(FontWeight::BOLD)
                                .text_color(theme.text_primary)
                                .child("Photos & Media"),
                        )
                        .child(
                            Badge::new(format!("{} items", app.photos_items.len()))
                                .tone(Tone::Neutral),
                        ),
                )
                .child(
                    div()
                        .text_size(theme.ty.sm)
                        .text_color(theme.text_secondary)
                        .child("Chronological media gallery across your Drive. Tap any photo or video to open full-screen."),
                ),
        )
        .child(
            div()
                .flex()
                .flex_wrap()
                .items_center()
                .gap(px(8.))
                .child(filter_bar)
                .child(
                    Button::new("photos-refresh", if is_phone { "" } else { "Refresh" })
                        .variant(ButtonVariant::Ghost)
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::RefreshCw)
                        .loading(app.photos_loading, 0.)
                        .on_click(cx.listener(|this, _, _, cx| {
                            this.fetch_photos(cx);
                        })),
                ),
        );

    let mut body = div().flex().flex_col().gap(px(20.));
    if app.photos_loading && app.photos_items.is_empty() {
        body = body.child(ProcessingBanner::new("Scanning photos & videos across Drive…"));
    } else if groups.is_empty() {
        body = body.child(
            EmptyState::new(
                IconName::Image,
                "No photos or videos yet",
                "Upload images or videos from your phone or Mac to populate your media timeline.",
            ),
        );
    } else {
        for (gi, (label, nodes)) in groups.into_iter().enumerate() {
            let count = nodes.len();
            let mut rows_el = div().flex().flex_col().gap(px(gap));
            for (ri, chunk) in nodes.chunks(cols).enumerate() {
                let mut row = div().flex().items_center().gap(px(gap)).w_full();
                for (ci, node) in chunk.iter().enumerate() {
                    let is_video = node.mime.starts_with("video/");
                    let thumb = app.thumbnail_image(&node.id);
                    let n_open = node.clone();
                    let name = node.name.clone();
                    let sz = format_bytes(node.size);
                    row = row.child(
                        div()
                            .id(("ph-tile", gi * 10000 + ri * 100 + ci))
                            .relative()
                            .flex_1()
                            .min_w_0()
                            .h(px(tile_h))
                            .rounded(theme.radii.sm)
                            .overflow_hidden()
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .cursor_pointer()
                            .hover(|s| s.border_color(theme.accent))
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.open_viewer(n_open.clone(), None, cx);
                            }))
                            .child(if let Some(im) = thumb {
                                img(im).size_full().object_fit(ObjectFit::Cover).into_any_element()
                            } else {
                                div()
                                    .size_full()
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .child(icon(
                                        if is_video { IconName::Video } else { IconName::Image },
                                        24.,
                                        theme.text_muted,
                                    ))
                                    .into_any_element()
                            })
                            .when(is_video, |d| {
                                d.child(
                                    div()
                                        .absolute()
                                        .top(px(6.))
                                        .right(px(6.))
                                        .px(px(6.))
                                        .py(px(2.))
                                        .rounded(theme.radii.sm)
                                        .bg(with_alpha(hex(0x000000), 0.72))
                                        .flex()
                                        .items_center()
                                        .gap(px(3.))
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.))
                                        .text_color(hex(0xFFFFFF))
                                        .child(icon(IconName::Play, 9., hex(0xFFFFFF)))
                                        .child("VID"),
                                )
                            })
                            .when(!is_phone, |d| {
                                d.child(
                                    div()
                                        .absolute()
                                        .left_0()
                                        .right_0()
                                        .bottom_0()
                                        .px(px(7.))
                                        .py(px(4.))
                                        .bg(with_alpha(hex(0x09090B), 0.74))
                                        .flex()
                                        .items_center()
                                        .justify_between()
                                        .gap(px(4.))
                                        .child(
                                            div()
                                                .truncate()
                                                .text_size(px(11.))
                                                .text_color(hex(0xFAFAFA))
                                                .child(name),
                                        )
                                        .child(
                                            div()
                                                .flex_none()
                                                .font_family(theme.font_mono)
                                                .text_size(px(10.))
                                                .text_color(hex(0xA1A1AA))
                                                .child(sz),
                                        ),
                                )
                            }),
                    );
                }
                for _ in chunk.len()..cols {
                    row = row.child(div().flex_1().min_w_0());
                }
                rows_el = rows_el.child(row);
            }

            body = body.child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(8.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_between()
                            .pb(px(4.))
                            .border_b_1()
                            .border_color(theme.border_subtle)
                            .child(
                                div()
                                    .font_family(theme.font_display)
                                    .text_size(px(14.5))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_primary)
                                    .child(label),
                            )
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(theme.text_muted)
                                    .child(format!("{count} items")),
                            ),
                    )
                    .child(rows_el),
            );
        }
    }

    div()
        .flex()
        .flex_col()
        .gap(px(16.))
        .child(header)
        .child(ProcessingBar::new(app.photos_loading))
        .child(body)
}
