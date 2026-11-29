use gpui::{prelude::*, *};
use pock_ui::*;

use crate::Showcase;

pub fn build_graph(layout: usize, theme: &Theme) -> (Vec<GraphNode>, Vec<GraphEdge>) {
    // 3 curated layout geometries: 0 = Pipeline, 1 = Layered, 2 = Radial
    let coords: [(f32, f32); 7] = match layout {
        0 => [
            (0.13, 0.50), // 0: Source Revit
            (0.38, 0.25), // 1: Site USDZ
            (0.38, 0.75), // 2: Project DB
            (0.63, 0.18), // 3: Facade Render
            (0.63, 0.50), // 4: Walkthrough Video
            (0.63, 0.82), // 5: Structural Spec
            (0.87, 0.50), // 6: Public Share Link
        ],
        1 => [
            (0.50, 0.14),
            (0.28, 0.42),
            (0.72, 0.42),
            (0.16, 0.74),
            (0.42, 0.74),
            (0.68, 0.74),
            (0.88, 0.82),
        ],
        _ => [
            (0.50, 0.50),
            (0.22, 0.24),
            (0.78, 0.24),
            (0.16, 0.64),
            (0.38, 0.84),
            (0.76, 0.76),
            (0.86, 0.48),
        ],
    };

    let nodes = vec![
        GraphNode {
            id: 0,
            label: "Tower_Alpha.rvt".into(),
            meta: "source · 412 MB".into(),
            icon: IconName::Cube,
            x: coords[0].0,
            y: coords[0].1,
            accent_tint: Some(theme.accent),
        },
        GraphNode {
            id: 1,
            label: "Site_LOD.usdz".into(),
            meta: "rosetta.convert".into(),
            icon: IconName::Layers,
            x: coords[1].0,
            y: coords[1].1,
            accent_tint: Some(hex(0xA78BFA)),
        },
        GraphNode {
            id: 2,
            label: "pock-project.oprj".into(),
            meta: "sqlite · drive.project".into(),
            icon: IconName::Database,
            x: coords[2].0,
            y: coords[2].1,
            accent_tint: Some(hex(0xFFA828)),
        },
        GraphNode {
            id: 3,
            label: "Facade_Sunset.png".into(),
            meta: "magick.resize · 4K".into(),
            icon: IconName::Image,
            x: coords[3].0,
            y: coords[3].1,
            accent_tint: Some(hex(0x14DC94)),
        },
        GraphNode {
            id: 4,
            label: "Walkthrough.mp4".into(),
            meta: "ffmpeg · HEVC".into(),
            icon: IconName::Video,
            x: coords[4].0,
            y: coords[4].1,
            accent_tint: Some(hex(0xFF4B4B)),
        },
        GraphNode {
            id: 5,
            label: "Structural_Spec.pdf".into(),
            meta: "signed · 8.4 MB".into(),
            icon: IconName::FileText,
            x: coords[5].0,
            y: coords[5].1,
            accent_tint: Some(hex(0x5AA2FF)),
        },
        GraphNode {
            id: 6,
            label: "Client Share Link".into(),
            meta: "/s/8a9d2f4e · 7d".into(),
            icon: IconName::Link,
            x: coords[6].0,
            y: coords[6].1,
            accent_tint: Some(hex(0xFFA828)),
        },
    ];

    let edges = vec![
        GraphEdge {
            from: 0,
            to: 1,
            kind: EdgeKind::Transform,
            label: "rosetta.convert".into(),
        },
        GraphEdge {
            from: 0,
            to: 2,
            kind: EdgeKind::Transform,
            label: "oprj.extract".into(),
        },
        GraphEdge {
            from: 1,
            to: 3,
            kind: EdgeKind::Transform,
            label: "render.v4".into(),
        },
        GraphEdge {
            from: 1,
            to: 4,
            kind: EdgeKind::Transform,
            label: "turntable.encode".into(),
        },
        GraphEdge {
            from: 2,
            to: 5,
            kind: EdgeKind::Reference,
            label: "schedule.cite".into(),
        },
        GraphEdge {
            from: 1,
            to: 5,
            kind: EdgeKind::Reference,
            label: "geometry.ref".into(),
        },
        GraphEdge {
            from: 3,
            to: 6,
            kind: EdgeKind::Share,
            label: "public.link".into(),
        },
        GraphEdge {
            from: 5,
            to: 6,
            kind: EdgeKind::Share,
            label: "public.link".into(),
        },
    ];

    (nodes, edges)
}

pub fn render_canvas_panel(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let filter_pos = s.graph_filter_anim.sample(window, cx);
    let layout_pos = s.graph_layout_anim.sample(window, cx);
    let (nodes, edges) = build_graph(s.graph_layout, &theme);

    let filter = match s.graph_filter {
        1 => Some(EdgeKind::Transform),
        2 => Some(EdgeKind::Reference),
        3 => Some(EdgeKind::Share),
        _ => None,
    };

    let flow_phase = if s.graph_flow {
        Some(loop_phase(2.4, s.origin, cx))
    } else {
        None
    };

    let selected_info = s.graph_selected.and_then(|sel| {
        let node = nodes.iter().find(|n| n.id == sel)?;
        let incoming: Vec<String> = edges
            .iter()
            .filter(|e| e.to == sel)
            .filter_map(|e| nodes.iter().find(|n| n.id == e.from).map(|n| format!("{} ({})", n.label, e.label)))
            .collect();
        let outgoing: Vec<String> = edges
            .iter()
            .filter(|e| e.from == sel)
            .filter_map(|e| nodes.iter().find(|n| n.id == e.to).map(|n| format!("{} ({})", n.label, e.label)))
            .collect();
        Some((node.label.clone(), node.meta.clone(), incoming, outgoing))
    });

    let graph_stage = s.graph_transition.apply(
        div().child(
            GraphCanvas::new(nodes, edges)
                .selected(s.graph_selected)
                .filter(filter)
                .flow_phase(flow_phase)
                .height(450.)
                .on_select(cx.listener(|this, &nid, _, cx| {
                    this.graph_selected = if this.graph_selected == Some(nid) {
                        None
                    } else {
                        Some(nid)
                    };
                    cx.notify();
                })),
        ),
        window,
        cx,
    );

    div()
        .flex()
        .flex_col()
        .gap(theme.sp(20.))
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(16.))
                .flex_wrap()
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(3.))
                        .child(
                            div()
                                .text_size(theme.ty.heading)
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .child("Asset lineage graph"),
                        )
                        .child(
                            div()
                                .text_size(theme.ty.sm)
                                .text_color(theme.text_secondary)
                                .child("GPU Bezier lineage for transforms, references, and public share links. Click any node to isolate paths."),
                        ),
                )
                .child(
                    Button::new(
                        "graph-flow-btn",
                        if s.graph_flow { "Pause flow" } else { "Animate flow" },
                    )
                    .variant(if s.graph_flow {
                        ButtonVariant::Primary
                    } else {
                        ButtonVariant::Soft
                    })
                    .size(ButtonSize::Sm)
                    .leading_icon(IconName::Sparkles)
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.graph_flow = !this.graph_flow;
                        cx.notify();
                    })),
                ),
        )
        // Filter + Layout toolbar
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(12.))
                .flex_wrap()
                .child(
                    SegmentedControl::new(
                        "graph-filter-seg",
                        vec![
                            SegmentItem::new("All edges"),
                            SegmentItem::new("Transforms"),
                            SegmentItem::new("References"),
                            SegmentItem::new("Shares"),
                        ],
                        s.graph_filter,
                        filter_pos,
                    )
                    .item_width(102.)
                    .on_select(cx.listener(|this, &idx, _, cx| {
                        this.graph_filter = idx;
                        this.graph_filter_anim.set_target(idx as f32, cx);
                        cx.notify();
                    })),
                )
                .child(
                    SegmentedControl::new(
                        "graph-layout-seg",
                        vec![
                            SegmentItem::new("Pipeline"),
                            SegmentItem::new("Layered"),
                            SegmentItem::new("Radial"),
                        ],
                        s.graph_layout,
                        layout_pos,
                    )
                    .item_width(92.)
                    .on_select(cx.listener(|this, &idx, _, cx| {
                        if this.graph_layout != idx {
                            this.graph_layout = idx;
                            this.graph_layout_anim.set_target(idx as f32, cx);
                            this.graph_transition.trigger(TransitionKind::CrossLayout, cx);
                            cx.notify();
                        }
                    })),
                ),
        )
        // Main GPU Bezier Canvas
        .child(graph_stage)
        // Selected node lineage inspector bar
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .gap(px(16.))
                .flex_wrap()
                .px(px(16.))
                .py(px(14.))
                .rounded(theme.radii.md)
                .bg(theme.bg_surface)
                .border_1()
                .border_color(theme.border_subtle)
                .child(if let Some((label, meta, inc, out)) = selected_info {
                    div()
                        .flex()
                        .flex_col()
                        .gap(px(4.))
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(10.))
                                .child(
                                    div()
                                        .text_size(theme.ty.body)
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .child(label),
                                )
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(12.))
                                        .text_color(theme.accent)
                                        .child(meta),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .flex_col()
                                .gap(px(2.))
                                .font_family(theme.font_mono)
                                .text_size(px(12.))
                                .text_color(theme.text_secondary)
                                .child(format!(
                                    "in   {}",
                                    if inc.is_empty() { "root source".into() } else { inc.join("  ·  ") }
                                ))
                                .child(format!(
                                    "out  {}",
                                    if out.is_empty() { "leaf artifact".into() } else { out.join("  ·  ") }
                                )),
                        )
                } else {
                    div()
                        .text_size(theme.ty.sm)
                        .text_color(theme.text_secondary)
                        .child("Click any node in the graph to isolate its upstream sources and downstream transforms.")
                })
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(14.))
                        .child(legend_dot("Transform", theme.accent, &theme))
                        .child(legend_dot("Reference", hex(0x5AA2FF), &theme))
                        .child(legend_dot("Share", hex(0xFFA828), &theme)),
                ),
        )
}

fn legend_dot(label: &'static str, color: Hsla, theme: &Theme) -> Div {
    div()
        .flex()
        .items_center()
        .gap(px(6.))
        .text_size(theme.ty.sm)
        .text_color(theme.text_secondary)
        .child(div().size(px(8.)).rounded_full().bg(color))
        .child(label)
}
