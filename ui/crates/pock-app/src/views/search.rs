use gpui::{prelude::*, *};
use pock_ui::*;

use crate::{file_kind_for, format_bytes, PockApp};

fn is_hl_stop_word(w: &str) -> bool {
    matches!(
        w,
        "a" | "an" | "and" | "are" | "as" | "at" | "be" | "been" | "but" | "by"
            | "do" | "does" | "for" | "from" | "had" | "has" | "have" | "he"
            | "her" | "hers" | "him" | "his" | "if" | "in" | "into" | "is" | "it"
            | "its" | "me" | "my" | "no" | "nor" | "not" | "of" | "on" | "or"
            | "our" | "ours" | "she" | "so" | "than" | "that" | "the" | "their"
            | "them" | "then" | "there" | "these" | "they" | "this" | "those"
            | "to" | "too" | "us" | "was" | "we" | "were" | "with" | "you" | "your"
    )
}

fn is_word_byte(b: u8) -> bool {
    b.is_ascii_alphanumeric()
}

fn push_word_boundary_spans(
    text: &str,
    lower: &str,
    needle: &str,
    require_end: bool,
    spans: &mut Vec<(std::ops::Range<usize>, bool)>,
) -> bool {
    if needle.is_empty() || lower.len() < needle.len() {
        return false;
    }
    let bytes = lower.as_bytes();
    let mut matched = false;
    let mut start = 0;
    while let Some(pos) = lower[start..].find(needle) {
        let abs = start + pos;
        let end = abs + needle.len();
        let start_ok = abs == 0 || !is_word_byte(bytes[abs - 1]);
        let end_ok = !require_end || end == bytes.len() || !is_word_byte(bytes[end]);
        if start_ok && end_ok && text.is_char_boundary(abs) && text.is_char_boundary(end) {
            spans.push((abs..end, false));
            matched = true;
            start = end;
        } else {
            start = abs + 1;
            while start < lower.len() && !lower.is_char_boundary(start) {
                start += 1;
            }
        }
    }
    matched
}

/// Build GPUI `StyledText` highlighting exact phrases first, then meaningful non-stopword terms
/// strictly at word boundaries (never lighting up "her" inside "there" or "and" inside "England"),
/// with Cmd+F find-in-page spans layered on top in amber.
pub fn highlight_terms(text: &str, query: &str, find_q: &str, theme: &Theme) -> (StyledText, bool) {
    let fq = find_q.trim().to_lowercase();
    if (query.trim().is_empty() && fq.is_empty()) || text.is_empty() {
        return (StyledText::new(text.to_string()), false);
    }

    let lower = text.to_lowercase();
    if lower.len() != text.len() {
        return (StyledText::new(text.to_string()), false);
    }

    // Parse explicit quoted phrases and strip search operators (tag:, ext:, type:, -exclude)
    let mut phrases: Vec<String> = Vec::new();
    let mut clean_parts: Vec<String> = Vec::new();
    let mut all_words: Vec<String> = Vec::new();
    let mut cur = String::new();
    let mut in_quote = false;
    let mut raw_tokens: Vec<String> = Vec::new();
    for ch in query.chars() {
        if ch == '"' {
            if in_quote {
                let t = cur.trim().to_string();
                if !t.is_empty() {
                    raw_tokens.push(format!("\"{t}\""));
                }
                cur.clear();
                in_quote = false;
            } else {
                if !cur.trim().is_empty() {
                    raw_tokens.push(cur.trim().to_string());
                }
                cur.clear();
                in_quote = true;
            }
        } else if !in_quote && ch.is_whitespace() {
            if !cur.is_empty() {
                raw_tokens.push(cur.clone());
                cur.clear();
            }
        } else {
            cur.push(ch);
        }
    }
    if !cur.trim().is_empty() {
        if in_quote {
            raw_tokens.push(format!("\"{}\"", cur.trim()));
        } else {
            raw_tokens.push(cur.trim().to_string());
        }
    }

    for tok in raw_tokens {
        if tok.starts_with('"') && tok.ends_with('"') && tok.len() >= 2 {
            let inner = tok[1..tok.len() - 1]
                .split_whitespace()
                .collect::<Vec<_>>()
                .join(" ")
                .to_lowercase();
            if !inner.is_empty() {
                phrases.push(inner.clone());
                clean_parts.push(inner.clone());
                for w in inner.split_whitespace() {
                    let cw = w.trim_matches(|c: char| !c.is_alphanumeric()).to_string();
                    if cw.len() >= 2 {
                        all_words.push(cw);
                    }
                }
            }
            continue;
        }
        let low = tok.to_lowercase();
        if low.starts_with("tag:") || low.starts_with("ext:") || low.starts_with("type:") || low.starts_with('-') {
            continue;
        }
        let cw = low.trim_matches(|c: char| !c.is_alphanumeric()).to_string();
        if !cw.is_empty() {
            clean_parts.push(cw.clone());
            if cw.len() >= 2 {
                all_words.push(cw);
            }
        }
    }

    let full_phrase = if clean_parts.len() >= 2 {
        Some(clean_parts.join(" "))
    } else {
        None
    };

    let content_words: Vec<String> = all_words
        .iter()
        .filter(|w| !is_hl_stop_word(w))
        .cloned()
        .collect();
    let active_words: Vec<String> = if content_words.is_empty() {
        all_words
    } else {
        content_words
    };

    let mut q_matched = false;
    let mut spans: Vec<(std::ops::Range<usize>, bool)> = Vec::new();

    // Priority 1: Exact explicit quoted phrases & full natural multi-word phrase
    for ph in &phrases {
        if push_word_boundary_spans(text, &lower, ph, true, &mut spans) {
            q_matched = true;
        }
    }
    if let Some(ref fp) = full_phrase {
        if push_word_boundary_spans(text, &lower, fp, true, &mut spans) {
            q_matched = true;
        }
    }

    // Priority 2: Meaningful (non-stopword) words strictly at word boundaries
    for w in &active_words {
        let require_end = w.len() <= 3;
        if push_word_boundary_spans(text, &lower, w, require_end, &mut spans) {
            q_matched = true;
        }
    }

    // Priority 3: Cmd+F Find-in-page spans (amber, always win over search highlights)
    if !fq.is_empty() {
        let mut start = 0;
        while let Some(pos) = lower[start..].find(fq.as_str()) {
            let abs = start + pos;
            let end = abs + fq.len();
            if text.is_char_boundary(abs) && text.is_char_boundary(end) {
                spans.push((abs..end, true));
            }
            start = end;
        }
    }
    if spans.is_empty() {
        return (StyledText::new(text.to_string()), false);
    }

    // Sort by start (longest phrase / find-in-page first on ties), then flatten non-overlapping
    spans.sort_by(|(a, af), (b, bf)| {
        a.start
            .cmp(&b.start)
            .then_with(|| if *af != *bf { if *af { std::cmp::Ordering::Less } else { std::cmp::Ordering::Greater } } else { b.end.cmp(&a.end) })
    });
    let mut flat: Vec<(std::ops::Range<usize>, bool)> = Vec::with_capacity(spans.len());
    for (r, is_find) in spans {
        if let Some((last_r, last_f)) = flat.last_mut() {
            if r.start < last_r.end {
                if is_find && !*last_f {
                    if r.end > last_r.end {
                        last_r.end = r.end;
                    }
                    *last_f = true;
                } else if r.end > last_r.end {
                    let tail = last_r.end..r.end;
                    if text.is_char_boundary(tail.start) && text.is_char_boundary(tail.end) {
                        flat.push((tail, is_find));
                    }
                }
                continue;
            }
        }
        flat.push((r, is_find));
    }

    let q_style = HighlightStyle {
        color: Some(theme.accent),
        font_weight: Some(FontWeight::BOLD),
        background_color: Some(with_alpha(theme.accent, if theme.is_dark { 0.22 } else { 0.14 })),
        ..Default::default()
    };
    let find_style = HighlightStyle {
        color: Some(hex(0x111111)),
        font_weight: Some(FontWeight::BOLD),
        background_color: Some(theme.warning),
        ..Default::default()
    };
    let highlights: Vec<(std::ops::Range<usize>, HighlightStyle)> = flat
        .into_iter()
        .map(|(r, is_find)| (r, if is_find { find_style } else { q_style }))
        .collect();
    (StyledText::new(text.to_string()).with_highlights(highlights), q_matched)
}

pub fn render(app: &mut PockApp, window: &mut Window, cx: &mut Context<PockApp>) -> Div {
    let theme = cx.theme().clone();
    let vw = f32::from(window.viewport_size().width);
    let is_phone = vw < 600.;
    let active_query = app.search_input.read(cx).as_str().trim().to_string();
    let find_q = if app.find_open {
        app.find_input.read(cx).as_str().trim().to_string()
    } else {
        String::new()
    };
    let find_matches = if !find_q.is_empty() {
        app.search_page_find_matches(&find_q)
    } else {
        Vec::new()
    };
    let active_find_row = if !find_matches.is_empty() {
        Some(find_matches[app.find_match_cursor % find_matches.len()])
    } else {
        None
    };

    let bar = div()
        .flex()
        .items_center()
        .gap(px(if is_phone { 8. } else { 10. }))
        .child(
            div()
                .flex_1()
                .min_w_0()
                .on_key_down(cx.listener(|this, ev: &KeyDownEvent, _, cx| {
                    if ev.keystroke.key == "enter" {
                        this.run_search(cx);
                    }
                }))
                .child(
                    Input::new("search-page-input", app.search_input.downgrade())
                        .placeholder(if is_phone {
                            "Search files, lyrics, docs…"
                        } else {
                            "Search filenames, lyrics, documents, or tags (Enter to search)..."
                        })
                        .leading_icon(IconName::Search)
                        .size(InputSize::Lg),
                ),
        )
        .when(is_phone && !active_query.is_empty(), |d| {
            d.child(
                Button::icon_only("search-clear-mob", IconName::X)
                    .variant(ButtonVariant::Ghost)
                    .size(ButtonSize::Md)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.search_input.update(cx, |s, cx| s.emplace("", cx));
                        this.run_search(cx);
                    })),
            )
        })
        .child(if is_phone {
            Button::icon_only("search-go", IconName::Search)
                .variant(ButtonVariant::Primary)
                .size(ButtonSize::Lg)
                .loading(app.search_busy, 0.)
                .on_click(cx.listener(|this, _, _, cx| {
                    this.run_search(cx);
                }))
        } else {
            Button::new("search-go", if app.search_busy { "Searching..." } else { "Search" })
                .variant(ButtonVariant::Primary)
                .size(ButtonSize::Lg)
                .leading_icon(IconName::Search)
                .loading(app.search_busy, 0.)
                .on_click(cx.listener(|this, _, _, cx| {
                    this.run_search(cx);
                }))
        });

    let mode_tabs: [(u8, &str); 3] = if is_phone {
        [(0, "Hybrid"), (1, "Exact"), (2, "AI")]
    } else {
        [(0, "Hybrid (Exact + AI)"), (1, "Exact Only"), (2, "Semantic AI")]
    };

    let segmented_modes = div()
        .flex()
        .items_center()
        .gap(px(3.))
        .p(px(3.))
        .when(is_phone, |d| d.w_full())
        .rounded(theme.radii.md)
        .rounded_smoothing_ios()
        .bg(theme.bg_inset)
        .border_1()
        .border_color(theme.border_subtle)
        .children(mode_tabs.into_iter().map(|(m, lbl)| {
            let active = app.search_mode == m;
            div()
                .id(("sr-mode", m as usize))
                .when(is_phone, |d| d.flex_1())
                .flex()
                .items_center()
                .justify_center()
                .px(px(if is_phone { 8. } else { 12. }))
                .py(px(if is_phone { 7. } else { 5. }))
                .rounded(theme.radii.sm)
                .cursor_pointer()
                .whitespace_nowrap()
                .bg(if active { theme.accent } else { gpui::transparent_black() })
                .text_size(px(if is_phone { 12.5 } else { 12. }))
                .font_weight(if active { FontWeight::SEMIBOLD } else { FontWeight::MEDIUM })
                .text_color(if active { theme.accent_fg } else { theme.text_secondary })
                .hover(|s| {
                    if active {
                        s
                    } else {
                        s.bg(theme.bg_surface_hover).text_color(theme.text_primary)
                    }
                })
                .on_click(cx.listener(move |this, _, _, cx| {
                    if this.search_mode != m {
                        this.search_mode = m;
                        this.run_search(cx);
                    }
                }))
                .child(lbl)
        }));

    let mode_strip = div()
        .flex()
        .flex_wrap()
        .items_center()
        .justify_between()
        .gap(px(8.))
        .child(segmented_modes)
        .when_some(app.search_tag.clone(), |d, tag| {
            d.child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(6.))
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(11.))
                            .text_color(theme.text_muted)
                            .child("TAG:"),
                    )
                    .child(
                        TagChip::parse("active-tag-filter", &tag)
                            .tone(Tone::Accent)
                            .on_remove(cx.listener(|this, _, _, cx| {
                                this.search_tag = None;
                                this.run_search(cx);
                            })),
                    ),
            )
        });

    let saved_strip = div().when(!app.saved_searches.is_empty(), |d| {
        d.flex().items_center().flex_wrap().gap(px(6.)).children(
            app.saved_searches.iter().enumerate().map(|(i, ss)| {
                let q = ss.query.clone();
                Button::new(("saved-q", i), ss.name.clone())
                    .variant(ButtonVariant::Soft)
                    .size(ButtonSize::Xs)
                    .leading_icon(IconName::Star)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.search_input.update(cx, |s, cx| s.emplace(&q, cx));
                        this.run_search(cx);
                    }))
            }),
        )
    });

    let results_view: Div = if app.search_busy && app.search_hits.is_empty() {
        div().flex().flex_col().gap(px(12.)).child(
            ProcessingBanner::new("Searching your Drive…")
                .detail(if is_phone {
                    "Matching filenames, full-text & EmbeddingGemma 2."
                } else {
                    "Running scoped exact FTS5 + EmbeddingGemma 2 semantic ranking."
                }),
        )
    } else if app.search_hits.is_empty() {
        div().child(
            EmptyState::new(
                IconName::Search,
                if active_query.is_empty() && app.search_tag.is_none() {
                    "Search your Drive"
                } else {
                    "No matching files found"
                },
                if active_query.is_empty() && app.search_tag.is_none() {
                    "Try a phrase, lyric, or operators like \"exact phrase\", -exclude, ext:mp3, or type:audio."
                } else if app.search_mode == 1 {
                    "No exact filename or text matches found. Switch to Hybrid or AI to broaden results."
                } else {
                    "Try a different keyword or remove an active tag filter."
                },
            ),
        )
    } else {
        let mut rows: Vec<AnyElement> = Vec::with_capacity(app.search_hits.len() * 2);
        for (i, hit) in app.search_hits.iter().enumerate() {
            if i > 0 {
                rows.push(divider(cx).into_any_element());
            }
            let kind = file_kind_for(&hit.node);
            let tint = kind.tint(&theme);
            let primary_title = hit
                .display_title
                .as_deref()
                .filter(|t| !t.trim().is_empty())
                .unwrap_or(&hit.node.name)
                .to_string();
            let meta_chip = if !hit.node.is_folder() && primary_title != hit.node.name {
                Some(hit.node.name.clone())
            } else if hit.node.is_folder() {
                Some("folder".to_string())
            } else {
                None
            };
            let loc = hit
                .location
                .as_ref()
                .map(|l| l.name.clone())
                .unwrap_or_default();
            let clean_loc = if let Some(stripped) = loc.strip_suffix(&format!("/{primary_title}")) {
                stripped.replace('/', " / ")
            } else {
                loc.replace('/', " / ")
            };
            let snippet = hit
                .snippets
                .first()
                .map(|s| s.text.trim().to_string())
                .filter(|s| !s.is_empty());

            let match_raw = hit.r#match.as_str();
            let is_exact = match_raw.starts_with("exact") || match_raw == "name" || match_raw == "content";
            let is_partial = match_raw.starts_with("partial") || match_raw.starts_with("fuzzy");
            let is_ai_only = match_raw.starts_with("semantic") || match_raw.starts_with("visual") || match_raw.starts_with("hybrid");
            let sibling_count = hit.sibling_count;
            let parent_id_sib = hit.node.parent_id.clone();
            let match_badge = if !match_raw.is_empty() {
                Some(match_raw.to_string())
            } else {
                None
            };

            let (title_styled, title_has_lit) = highlight_terms(&primary_title, &active_query, &find_q, &theme);
            let snippet_hl = snippet.as_ref().map(|sn| highlight_terms(sn, &active_query, &find_q, &theme));
            let is_find_active_row = active_find_row == Some(i);
            let is_find_match_row = !find_q.is_empty() && find_matches.contains(&i);
            let snippet_has_lit = snippet_hl.as_ref().map(|(_, f)| *f).unwrap_or(false);
            let show_ai_reason = is_ai_only && !title_has_lit && !snippet_has_lit && !active_query.is_empty();

            let n_open = hit.node.clone();
            let n_insp = hit.node.clone();
            let n_ctx = hit.node.clone();
            let parent_id = hit.node.parent_id.clone();

            let badge_colors = |is_ex: bool, is_part: bool, is_ai: bool| {
                if is_ex {
                    (theme.success_soft, with_alpha(theme.success, 0.35), theme.success)
                } else if is_part {
                    (with_alpha(theme.warning, if theme.is_dark { 0.16 } else { 0.12 }), with_alpha(theme.warning, 0.38), theme.warning)
                } else if is_ai {
                    (theme.accent_soft, theme.accent_border, theme.accent)
                } else {
                    (theme.bg_inset, theme.border_subtle, theme.text_muted)
                }
            };

            if is_phone {
                let subtitle_parts = match (clean_loc.is_empty(), hit.node.is_folder()) {
                    (false, false) => format!("{} · {}", clean_loc, format_bytes(hit.node.size)),
                    (false, true) => clean_loc.clone(),
                    (true, false) => format_bytes(hit.node.size),
                    (true, true) => "Folder".to_string(),
                };
                rows.push(
                    div()
                        .id(("sr-page-row", i))
                        .flex()
                        .flex_col()
                        .gap(px(6.))
                        .px(px(13.))
                        .py(px(12.))
                        .cursor_pointer()
                        .when(is_find_active_row, |d| {
                            d.bg(with_alpha(theme.warning, if theme.is_dark { 0.14 } else { 0.18 }))
                                .border_l_2()
                                .border_color(theme.warning)
                        })
                        .when(!is_find_active_row && is_find_match_row, |d| {
                            d.bg(with_alpha(theme.warning, if theme.is_dark { 0.06 } else { 0.09 }))
                        })
                        .hover(|st| st.bg(theme.bg_surface_hover))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            if n_open.is_folder() {
                                this.open_folder(n_open.id.clone(), TransitionKind::Forward, cx);
                            } else {
                                this.open_file_default(n_open.clone(), cx);
                            }
                        }))
                        // Header row: icon badge + title/location + info button
                        .child(
                            div()
                                .flex()
                                .items_start()
                                .justify_between()
                                .gap(px(10.))
                                .child(
                                    div()
                                        .flex()
                                        .items_start()
                                        .gap(px(10.))
                                        .flex_1()
                                        .min_w_0()
                                        .child(
                                            div()
                                                .flex()
                                                .items_center()
                                                .justify_center()
                                                .flex_none()
                                                .size(px(32.))
                                                .mt(px(1.))
                                                .rounded(theme.radii.sm)
                                                .bg(with_alpha(tint, if theme.is_dark { 0.16 } else { 0.11 }))
                                                .border_1()
                                                .border_color(with_alpha(tint, 0.25))
                                                .child(icon(kind.icon(), 16., tint)),
                                        )
                                        .child(
                                            div()
                                                .flex()
                                                .flex_col()
                                                .gap(px(2.))
                                                .flex_1()
                                                .min_w_0()
                                                .child(
                                                    div()
                                                        .font_family(theme.font_display)
                                                        .text_size(px(14.5))
                                                        .font_weight(FontWeight::SEMIBOLD)
                                                        .text_color(theme.text_primary)
                                                        .child(title_styled),
                                                )
                                                .child(
                                                    div()
                                                        .font_family(theme.font_mono)
                                                        .text_size(px(11.))
                                                        .text_color(theme.text_muted)
                                                        .truncate()
                                                        .child(subtitle_parts),
                                                ),
                                        ),
                                )
                                .child(
                                    Button::icon_only(("sr-insp", i), IconName::Info)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Sm)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            cx.stop_propagation();
                                            this.open_inspector(n_insp.clone(), cx);
                                        })),
                                ),
                        )
                        // Optional snippet
                        .when_some(snippet_hl, |d, (sn_styled, _)| {
                            d.child(
                                div()
                                    .pl(px(42.))
                                    .text_size(px(12.5))
                                    .text_color(theme.text_secondary)
                                    .child(sn_styled),
                            )
                        })
                        .when(show_ai_reason, |d| {
                            d.child(
                                div()
                                    .pl(px(42.))
                                    .font_family(theme.font_mono)
                                    .text_size(px(10.5))
                                    .text_color(theme.text_muted)
                                    .child(format!("↳ Conceptual match for \"{}\"", active_query)),
                            )
                        })
                        // Compact chips footer row
                        .child(
                            div()
                                .pl(px(42.))
                                .flex()
                                .flex_wrap()
                                .items_center()
                                .gap(px(6.))
                                .when_some(match_badge, |d, b| {
                                    let (bg_c, brd_c, fg_c) = badge_colors(is_exact, is_partial, is_ai_only);
                                    d.child(
                                        div()
                                            .px(px(7.))
                                            .py(px(2.))
                                            .rounded(theme.radii.pill)
                                            .bg(bg_c)
                                            .border_1()
                                            .border_color(brd_c)
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.))
                                            .text_color(fg_c)
                                            .child(b),
                                    )
                                })
                                .when_some(meta_chip, |d, chip| {
                                    d.child(
                                        div()
                                            .px(px(6.))
                                            .py(px(1.5))
                                            .rounded(px(4.))
                                            .bg(theme.bg_inset)
                                            .border_1()
                                            .border_color(theme.border_subtle)
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.))
                                            .text_color(theme.text_secondary)
                                            .child(chip),
                                    )
                                })
                                .when(sibling_count > 0, |d| {
                                    let pid_s = parent_id_sib.clone();
                                    d.child(
                                        div()
                                            .id(("sr-sib", i))
                                            .px(px(7.))
                                            .py(px(2.))
                                            .rounded(theme.radii.pill)
                                            .bg(theme.bg_inset)
                                            .border_1()
                                            .border_color(theme.border_subtle)
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.))
                                            .text_color(theme.text_secondary)
                                            .cursor_pointer()
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                cx.stop_propagation();
                                                if let Some(pid) = pid_s.clone() {
                                                    this.open_folder(pid, TransitionKind::Forward, cx);
                                                }
                                            }))
                                            .child(format!("+{sibling_count} in folder")),
                                    )
                                })
                                .when_some(parent_id, |d, pid| {
                                    d.child(
                                        div()
                                            .id(("sr-open-dir", i))
                                            .flex()
                                            .items_center()
                                            .gap(px(4.))
                                            .px(px(7.))
                                            .py(px(2.))
                                            .rounded(theme.radii.pill)
                                            .bg(theme.bg_inset)
                                            .border_1()
                                            .border_color(theme.border_subtle)
                                            .text_size(px(10.5))
                                            .text_color(theme.text_secondary)
                                            .cursor_pointer()
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                cx.stop_propagation();
                                                this.open_folder(pid.clone(), TransitionKind::Forward, cx);
                                            }))
                                            .child(icon(IconName::Folder, 10.5, theme.text_muted))
                                            .child("Folder"),
                                    )
                                }),
                        )
                        .into_any_element(),
                );
            } else {
                rows.push(
                    div()
                        .id(("sr-page-row", i))
                        .flex()
                        .items_start()
                        .justify_between()
                        .gap(px(14.))
                        .px(px(16.))
                        .py(px(13.))
                        .cursor_pointer()
                        .when(is_find_active_row, |d| {
                            d.bg(with_alpha(theme.warning, if theme.is_dark { 0.14 } else { 0.18 }))
                                .border_l_2()
                                .border_color(theme.warning)
                        })
                        .when(!is_find_active_row && is_find_match_row, |d| {
                            d.bg(with_alpha(theme.warning, if theme.is_dark { 0.06 } else { 0.09 }))
                        })
                        .hover(|st| st.bg(theme.bg_surface_hover))
                        .on_click(cx.listener(move |this, _, _, cx| {
                            if n_open.is_folder() {
                                this.open_folder(n_open.id.clone(), TransitionKind::Forward, cx);
                            } else {
                                this.open_file_default(n_open.clone(), cx);
                            }
                        }))
                        .on_mouse_down(
                            MouseButton::Right,
                            cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                                this.open_context_menu(ev.position, n_ctx.clone(), cx);
                            }),
                        )
                        .child(
                            div()
                                .flex_1()
                                .min_w_0()
                                .flex()
                                .flex_col()
                                .gap(px(5.))
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .flex_wrap()
                                        .gap(px(8.))
                                        .child(icon(kind.icon(), 16., if is_exact { theme.success } else { theme.accent }))
                                        .child(
                                            div()
                                                .font_family(theme.font_display)
                                                .text_size(px(15.5))
                                                .font_weight(FontWeight::SEMIBOLD)
                                                .text_color(theme.text_primary)
                                                .child(title_styled),
                                        )
                                        .when_some(meta_chip, |d, chip| {
                                            d.child(
                                                div()
                                                    .px(px(6.))
                                                    .py(px(1.5))
                                                    .rounded(px(4.))
                                                    .bg(theme.bg_inset)
                                                    .border_1()
                                                    .border_color(theme.border_subtle)
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(10.5))
                                                    .text_color(theme.text_secondary)
                                                    .child(chip),
                                            )
                                        })
                                        .when(!clean_loc.is_empty(), |d| {
                                            d.child(
                                                div()
                                                    .text_size(px(12.))
                                                    .text_color(theme.text_muted)
                                                    .child(clean_loc),
                                            )
                                        })
                                        .when(!hit.node.is_folder(), |d| {
                                            d.child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(11.))
                                                    .text_color(theme.text_muted)
                                                    .child(format_bytes(hit.node.size)),
                                            )
                                        })
                                        .when(sibling_count > 0, |d| {
                                            let pid_s = parent_id_sib.clone();
                                            d.child(
                                                div()
                                                    .id(("sr-sib", i))
                                                    .px(px(6.))
                                                    .py(px(1.5))
                                                    .rounded(theme.radii.pill)
                                                    .bg(theme.bg_inset)
                                                    .border_1()
                                                    .border_color(theme.border_subtle)
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(10.5))
                                                    .text_color(theme.text_secondary)
                                                    .cursor_pointer()
                                                    .hover(|s| s.border_color(theme.accent).text_color(theme.accent))
                                                    .on_click(cx.listener(move |this, _, _, cx| {
                                                        cx.stop_propagation();
                                                        if let Some(pid) = pid_s.clone() {
                                                            this.open_folder(pid, TransitionKind::Forward, cx);
                                                        }
                                                    }))
                                                    .child(format!("+{sibling_count} in folder")),
                                            )
                                        }),
                                )
                                .when_some(snippet_hl, |d, (sn_styled, _)| {
                                    d.child(
                                        div()
                                            .text_size(px(13.))
                                            .text_color(theme.text_secondary)
                                            .child(sn_styled),
                                    )
                                })
                                .when(show_ai_reason, |d| {
                                    d.child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.5))
                                            .text_color(theme.text_muted)
                                            .child(format!(
                                                "↳ Related by concept/meaning to \"{}\" (no literal word match in text)",
                                                active_query
                                            )),
                                    )
                                }),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(6.))
                                .flex_none()
                                .when_some(match_badge, |d, b| {
                                    let (bg_c, brd_c, fg_c) = badge_colors(is_exact, is_partial, is_ai_only);
                                    d.child(
                                        div()
                                            .px(px(8.))
                                            .py(px(2.5))
                                            .rounded(theme.radii.pill)
                                            .bg(bg_c)
                                            .border_1()
                                            .border_color(brd_c)
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.5))
                                            .text_color(fg_c)
                                            .child(b),
                                    )
                                })
                                .when_some(parent_id, |d, pid| {
                                    d.child(
                                        Button::icon_only(("sr-open-dir", i), IconName::Folder)
                                            .variant(ButtonVariant::Ghost)
                                            .size(ButtonSize::Xs)
                                            .on_click(cx.listener(move |this, _, _, cx| {
                                                this.open_folder(pid.clone(), TransitionKind::Forward, cx);
                                            })),
                                    )
                                })
                                .child(
                                    Button::icon_only(("sr-insp", i), IconName::Info)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.open_inspector(n_insp.clone(), cx);
                                        })),
                                ),
                        )
                        .into_any_element(),
                );
            }
        }

        let exact_cnt = app
            .search_hits
            .iter()
            .filter(|h| h.r#match.starts_with("exact") || h.r#match == "name" || h.r#match == "content")
            .count();
        let ai_cnt = app.search_hits.len().saturating_sub(exact_cnt);

        div()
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
                            .text_size(px(12.5))
                            .text_color(theme.text_muted)
                            .child(format!(
                                "{} result{} ({} exact · {} AI){}",
                                app.search_hits.len(),
                                if app.search_hits.len() == 1 { "" } else { "s" },
                                exact_cnt,
                                ai_cnt,
                                if app.search_busy { " · refining…" } else { "" }
                            )),
                    )
                    .when(app.search_semantic, |d| {
                        d.child(
                            Badge::new(if is_phone { "Gemma 2" } else { "EmbeddingGemma 2 · active" })
                                .tone(Tone::Accent)
                                .dot(true),
                        )
                    }),
            )
            .child(
                div()
                    .flex()
                    .flex_col()
                    .w_full()
                    .rounded(theme.radii.lg)
                    .rounded_smoothing_ios()
                    .border_1()
                    .border_color(theme.border_subtle)
                    .bg(theme.bg_surface)
                    .overflow_hidden()
                    .children(rows),
            )
    };

    div()
        .flex()
        .flex_col()
        .gap(px(if is_phone { 10. } else { 14. }))
        .when(!is_phone, |d| {
            d.child(section_heading(
                "Search Results",
                "Exact filename & full-text matches ranked first, enriched by EmbeddingGemma 2 semantic search.",
                cx,
            ))
        })
        .child(bar)
        .child(mode_strip)
        .child(saved_strip)
        .child(results_view)
}
