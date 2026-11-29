use gpui::{prelude::*, *};
use pock_api::NodeEnrichmentOut;
use pock_ui::*;

use crate::browser_bridge::seek_viewer_media;
use crate::{PockApp, Route};

pub fn fmt_timestamp(secs: f64) -> String {
    let total = secs.max(0.0).round() as u64;
    let m = total / 60;
    let s = total % 60;
    format!("{m}:{s:02}")
}

/// Renders the generalized Extension v2 Metadata & Embedding Inspector Panel inside the Viewer Lightbox.
/// Works for any video, image, audio, or enriched document across the entire Drive.
pub fn render_side_panel(
    app: &mut PockApp,
    node_id: &str,
    enr: Option<&NodeEnrichmentOut>,
    cx: &mut Context<PockApp>,
) -> Div {
    let theme = cx.theme().clone();
    let nid = node_id.to_string();

    let mut content = div()
        .id("viewer-ext-panel-scroll")
        .flex()
        .flex_col()
        .gap(px(14.))
        .p(px(16.))
        .size_full()
        .overflow_y_scroll();

    // Header row: Extension provider badge + Re-index action
    let ext_badge = enr
        .map(|e| e.extension_id.as_str())
        .filter(|s| !s.is_empty())
        .unwrap_or("extension");

    content = content.child(
        div()
            .flex()
            .items_center()
            .justify_between()
            .gap(px(8.))
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(6.))
                    .child(icon(IconName::Sparkles, 14., theme.accent))
                    .child(
                        div()
                            .font_family(theme.font_display)
                            .text_size(px(13.5))
                            .font_weight(FontWeight::SEMIBOLD)
                            .text_color(theme.text_primary)
                            .child("Extension Intel"),
                    )
                    .child(
                        div()
                            .px(px(6.))
                            .py(px(1.5))
                            .rounded(theme.radii.pill)
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .font_family(theme.font_mono)
                            .text_size(px(10.))
                            .text_color(theme.text_muted)
                            .child(ext_badge.to_string()),
                    ),
            )
            .child({
                let nid_c = nid.clone();
                let busy = app.viewer_enriching;
                Button::new("ve-enrich-btn", if busy { "Indexing…" } else { "Re-index" })
                    .variant(ButtonVariant::Soft)
                    .size(ButtonSize::Xs)
                    .leading_icon(IconName::RefreshCw)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.trigger_viewer_enrich(nid_c.clone(), true, cx);
                    }))
            }),
    );

    if app.viewer_enrichment_loading && enr.is_none() {
        return div()
            .w(px(340.))
            .flex_none()
            .h_full()
            .rounded(theme.radii.md)
            .bg(theme.bg_surface)
            .border_1()
            .border_color(theme.border_subtle)
            .child(
                content
                    .child(Skeleton::new(relative(1.0), px(58.), 0.45))
                    .child(Skeleton::new(relative(1.0), px(42.), 0.45))
                    .child(Skeleton::new(relative(1.0), px(120.), 0.45)),
            );
    }

    let Some(e) = enr else {
        return div()
            .w(px(340.))
            .flex_none()
            .h_full()
            .rounded(theme.radii.md)
            .bg(theme.bg_surface)
            .border_1()
            .border_color(theme.border_subtle)
            .child(content.child(
                div()
                    .p(px(12.))
                    .rounded(theme.radii.md)
                    .bg(theme.bg_inset)
                    .text_size(px(12.))
                    .text_color(theme.text_muted)
                    .child("Not enriched yet. Click Re-index to extract transcript, OCR, music, people, VLM summary, and embeddings."),
            ));
    };

    if e.status == "none" && e.description.is_empty() && e.transcript.is_empty() && e.vectors.is_empty() {
        content = content.child(
            div()
                .p(px(12.))
                .rounded(theme.radii.md)
                .bg(theme.bg_inset)
                .border_1()
                .border_color(theme.border_subtle)
                .text_size(px(12.))
                .line_height(px(18.))
                .text_color(theme.text_secondary)
                .child("No extension metadata yet for this file. Click Re-index above to run the active metadata & embedding providers."),
        );
    }

    // 1. Technical Media & Vector Space Badges
    let mut tech_pills: Vec<String> = Vec::new();
    if e.duration_secs > 0.1 {
        tech_pills.push(fmt_timestamp(e.duration_secs));
    }
    if e.width > 0 && e.height > 0 {
        tech_pills.push(format!("{}×{}", e.width, e.height));
    }
    if let Some(lufs) = e.loudness_lufs {
        tech_pills.push(format!("{lufs:.1} LUFS"));
    }
    for v in &e.vectors {
        let lbl = if v.space == "visual_clip" {
            format!("SigLIP2 · {}d", v.dim)
        } else {
            format!("Gemma 2 · {}d", v.dim)
        };
        tech_pills.push(lbl);
    }
    if !tech_pills.is_empty() {
        content = content.child(
            div()
                .flex()
                .flex_wrap()
                .gap(px(5.))
                .children(tech_pills.into_iter().map(|t| {
                    div()
                        .px(px(7.))
                        .py(px(2.))
                        .rounded(theme.radii.pill)
                        .bg(theme.bg_inset)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .font_family(theme.font_mono)
                        .text_size(px(10.))
                        .text_color(theme.text_secondary)
                        .child(t)
                })),
        );
    }

    // 2. AI Summary + Emotion / Template + Tags
    if !e.description.is_empty() || !e.vlm_tags.is_empty() || !e.emotion.is_empty() || !e.template_name.is_empty() {
        let mut sec = div()
            .flex()
            .flex_col()
            .gap(px(8.))
            .p(px(11.))
            .rounded(theme.radii.md)
            .bg(theme.bg_inset)
            .border_1()
            .border_color(theme.border_subtle);

        sec = sec.child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(6.))
                .child(
                    div()
                        .text_size(px(11.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_muted)
                        .child("SUMMARY & CONTEXT"),
                )
                .when(!e.emotion.is_empty(), |d| {
                    let emo = e.emotion.clone();
                    let q_emo = format!("emotion:{emo}");
                    d.child(
                        div()
                            .id("ve-emo")
                            .px(px(7.))
                            .py(px(1.5))
                            .rounded(theme.radii.pill)
                            .bg(theme.accent_soft)
                            .border_1()
                            .border_color(theme.accent_border)
                            .text_size(px(10.5))
                            .text_color(theme.accent)
                            .cursor_pointer()
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.close_viewer(cx);
                                this.navigate(Route::Search { query: q_emo.clone(), tag: None }, cx);
                            }))
                            .child(emo),
                    )
                }),
        );

        if !e.template_name.is_empty() {
            let tmpl = e.template_name.clone();
            let q_t = format!("template:\"{tmpl}\"");
            sec = sec.child(
                div()
                    .id("ve-tmpl")
                    .cursor_pointer()
                    .text_size(px(11.5))
                    .font_weight(FontWeight::MEDIUM)
                    .text_color(theme.accent)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.close_viewer(cx);
                        this.navigate(Route::Search { query: q_t.clone(), tag: None }, cx);
                    }))
                    .child(format!("Format: {tmpl}")),
            );
        }

        if !e.description.is_empty() {
            sec = sec.child(
                div()
                    .text_size(px(12.2))
                    .line_height(px(18.))
                    .text_color(theme.text_primary)
                    .child(e.description.clone()),
            );
        }

        if !e.vlm_tags.is_empty() {
            sec = sec.child(
                div()
                    .flex()
                    .flex_wrap()
                    .gap(px(4.))
                    .children(e.vlm_tags.iter().take(10).enumerate().map(|(ti, tg)| {
                        let tq = tg.clone();
                        div()
                            .id(("ve-vtag", ti))
                            .px(px(7.))
                            .py(px(2.))
                            .rounded(theme.radii.pill)
                            .bg(theme.bg_surface)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .text_size(px(10.5))
                            .text_color(theme.text_secondary)
                            .cursor_pointer()
                            .hover(|st| st.border_color(theme.accent_border).text_color(theme.text_primary))
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.close_viewer(cx);
                                this.navigate(Route::Search { query: tq.clone(), tag: None }, cx);
                            }))
                            .child(format!("#{tg}"))
                    })),
            );
        }
        content = content.child(sec);
    }

    // 3. Detected Music Track Card (clickable -> search all files with this track!)
    if let Some(music) = &e.music {
        if !music.title.is_empty() || !music.artist.is_empty() {
            let song_q = format!("song:\"{}\"", music.title);
            content = content.child(
                div()
                    .id("ve-music-card")
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(10.))
                    .p(px(10.))
                    .rounded(theme.radii.md)
                    .bg(theme.bg_inset)
                    .border_1()
                    .border_color(theme.border_subtle)
                    .cursor_pointer()
                    .hover(|st| st.border_color(theme.accent_border))
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.close_viewer(cx);
                        this.navigate(Route::Search { query: song_q.clone(), tag: None }, cx);
                    }))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(9.))
                            .min_w_0()
                            .child(icon(IconName::Activity, 15., theme.accent))
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .min_w_0()
                                    .child(
                                        div()
                                            .truncate()
                                            .text_size(px(12.))
                                            .font_weight(FontWeight::SEMIBOLD)
                                            .text_color(theme.text_primary)
                                            .child(music.title.clone()),
                                    )
                                    .when(!music.artist.is_empty(), |d| {
                                        d.child(
                                            div()
                                                .truncate()
                                                .text_size(px(11.))
                                                .text_color(theme.text_muted)
                                                .child(music.artist.clone()),
                                        )
                                    }),
                            ),
                    )
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(10.))
                            .text_color(theme.accent)
                            .child("Find track →"),
                    ),
            );
        }
    }

    // 4. Detected People / Entities (clickable -> filter all files featuring that person!)
    if !e.entities.is_empty() {
        content = content.child(
            div()
                .flex()
                .flex_col()
                .gap(px(6.))
                .child(
                    div()
                        .text_size(px(11.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_muted)
                        .child(format!("PEOPLE ({})", e.entities.len())),
                )
                .child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(6.))
                        .children(e.entities.iter().take(8).enumerate().map(|(pi, ent)| {
                            let pq = format!("person:{}", ent.cluster_id);
                            div()
                                .id(("ve-ent", pi))
                                .flex()
                                .items_center()
                                .gap(px(5.))
                                .px(px(8.))
                                .py(px(3.5))
                                .rounded(theme.radii.pill)
                                .bg(theme.bg_inset)
                                .border_1()
                                .border_color(theme.border_subtle)
                                .cursor_pointer()
                                .text_size(px(11.5))
                                .text_color(theme.text_primary)
                                .hover(|st| st.border_color(theme.accent_border))
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.close_viewer(cx);
                                    this.navigate(Route::Search { query: pq.clone(), tag: None }, cx);
                                }))
                                .child(icon(IconName::User, 11.5, theme.accent))
                                .child(ent.name.clone())
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.))
                                        .text_color(theme.text_muted)
                                        .child(format!("{}", ent.face_count)),
                                )
                        })),
                ),
        );
    }

    // 5. Clickable Timestamped Transcript (clicking seeks the live <video>/<audio> portal!)
    if !e.transcript_segments.is_empty() {
        content = content.child(
            div()
                .flex()
                .flex_col()
                .gap(px(5.))
                .child(
                    div()
                        .text_size(px(11.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_muted)
                        .child(format!("TRANSCRIPT ({} segments · click to seek)", e.transcript_segments.len())),
                )
                .children(e.transcript_segments.iter().take(24).enumerate().map(|(si, seg)| {
                    let t_sec = seg.start;
                    div()
                        .id(("ve-seg", si))
                        .flex()
                        .items_start()
                        .gap(px(8.))
                        .px(px(8.))
                        .py(px(5.))
                        .rounded(theme.radii.sm)
                        .bg(theme.bg_inset)
                        .cursor_pointer()
                        .hover(|st| st.bg(theme.bg_surface_hover))
                        .on_click(move |_, _, _| {
                            seek_viewer_media(t_sec);
                        })
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(10.5))
                                .text_color(theme.accent)
                                .flex_none()
                                .child(fmt_timestamp(t_sec)),
                        )
                        .child(
                            div()
                                .text_size(px(11.8))
                                .line_height(px(16.5))
                                .text_color(theme.text_primary)
                                .child(seg.text.clone()),
                        )
                })),
        );
    } else if !e.transcript.is_empty() {
        content = content.child(
            div()
                .flex()
                .flex_col()
                .gap(px(4.))
                .child(
                    div()
                        .text_size(px(11.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_muted)
                        .child("TRANSCRIPT"),
                )
                .child(
                    div()
                        .p(px(9.))
                        .rounded(theme.radii.sm)
                        .bg(theme.bg_inset)
                        .text_size(px(12.))
                        .line_height(px(17.5))
                        .text_color(theme.text_secondary)
                        .child(e.transcript.clone()),
                ),
        );
    }

    // 6. On-Screen OCR Text
    if !e.ocr_text.is_empty() {
        content = content.child(
            div()
                .flex()
                .flex_col()
                .gap(px(4.))
                .child(
                    div()
                        .text_size(px(11.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_muted)
                        .child("ON-SCREEN TEXT (OCR)"),
                )
                .child(
                    div()
                        .p(px(9.))
                        .rounded(theme.radii.sm)
                        .bg(theme.bg_inset)
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .line_height(px(16.))
                        .text_color(theme.text_secondary)
                        .child(e.ocr_text.clone()),
                ),
        );
    }

    // 7. Similar Files (Visual + Semantic Hybrid Neighbors!)
    if !app.viewer_similar.is_empty() {
        content = content.child(
            div()
                .flex()
                .flex_col()
                .gap(px(6.))
                .child(
                    div()
                        .text_size(px(11.))
                        .font_weight(FontWeight::SEMIBOLD)
                        .text_color(theme.text_muted)
                        .child("SIMILAR MEDIA (VISUAL + SEMANTIC)"),
                )
                .children(app.viewer_similar.iter().take(6).enumerate().map(|(si, hit)| {
                    let title = hit
                        .display_title
                        .as_deref()
                        .filter(|s| !s.is_empty())
                        .unwrap_or(&hit.node.name)
                        .to_string();
                    let n_open = hit.node.clone();
                    let badge = hit.r#match.clone();
                    div()
                        .id(("ve-sim", si))
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(8.))
                        .px(px(9.))
                        .py(px(6.))
                        .rounded(theme.radii.sm)
                        .bg(theme.bg_inset)
                        .border_1()
                        .border_color(theme.border_subtle)
                        .cursor_pointer()
                        .hover(|st| st.border_color(theme.accent_border))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.open_viewer(n_open.clone(), None, cx);
                        }))
                        .child(
                            div()
                                .flex_1()
                                .min_w_0()
                                .truncate()
                                .text_size(px(11.5))
                                .text_color(theme.text_primary)
                                .child(title),
                        )
                        .when(!badge.is_empty(), |d| {
                            d.child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(9.5))
                                    .text_color(theme.accent)
                                    .child(badge),
                            )
                        })
                })),
        );
    }

    div()
        .w(px(340.))
        .flex_none()
        .h_full()
        .rounded(theme.radii.md)
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_subtle)
        .overflow_hidden()
        .child(content)
}
