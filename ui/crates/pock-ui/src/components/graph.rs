use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::icon::{IconName, icon};
use crate::theme::{ThemeExt, hex, with_alpha};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum EdgeKind {
    Transform,
    Reference,
    Share,
}

impl EdgeKind {
    pub fn label(self) -> &'static str {
        match self {
            Self::Transform => "Transform",
            Self::Reference => "Reference",
            Self::Share => "Share",
        }
    }

    pub fn color(self, accent: Hsla) -> Hsla {
        match self {
            Self::Transform => accent,
            Self::Reference => hex(0x5AA2FF),
            Self::Share => hex(0xFFA828),
        }
    }
}

#[derive(Clone)]
pub struct GraphNode {
    pub id: usize,
    pub label: SharedString,
    pub meta: SharedString,
    pub icon: IconName,
    /// Normalized position in `0.0..=1.0` within the canvas viewport.
    pub x: f32,
    pub y: f32,
    pub accent_tint: Option<Hsla>,
}

#[derive(Clone)]
pub struct GraphEdge {
    pub from: usize,
    pub to: usize,
    pub kind: EdgeKind,
    pub label: SharedString,
}

type NodeSelectFn = Rc<dyn Fn(&usize, &mut Window, &mut App)>;

/// GPU-accelerated interactive node/edge graph using GPUI `canvas` + `PathBuilder`
/// cubic Beziers, blueprint dot-matrix field, lineage highlighting, and live flow pulses.
#[derive(IntoElement)]
pub struct GraphCanvas {
    nodes: Vec<GraphNode>,
    edges: Vec<GraphEdge>,
    selected: Option<usize>,
    filter: Option<EdgeKind>,
    flow_phase: Option<f32>,
    height: f32,
    on_select: Option<NodeSelectFn>,
}

impl GraphCanvas {
    pub fn new(nodes: Vec<GraphNode>, edges: Vec<GraphEdge>) -> Self {
        Self {
            nodes,
            edges,
            selected: None,
            filter: None,
            flow_phase: None,
            height: 440.,
            on_select: None,
        }
    }

    pub fn selected(mut self, sel: Option<usize>) -> Self {
        self.selected = sel;
        self
    }

    pub fn filter(mut self, filter: Option<EdgeKind>) -> Self {
        self.filter = filter;
        self
    }

    pub fn flow_phase(mut self, phase: Option<f32>) -> Self {
        self.flow_phase = phase;
        self
    }

    pub fn height(mut self, h: f32) -> Self {
        self.height = h;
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

fn cubic_point(p0: (f32, f32), c1: (f32, f32), c2: (f32, f32), p1: (f32, f32), t: f32) -> (f32, f32) {
    let u = 1. - t;
    let tt = t * t;
    let uu = u * u;
    let uuu = uu * u;
    let ttt = tt * t;
    let x = uuu * p0.0 + 3. * uu * t * c1.0 + 3. * u * tt * c2.0 + ttt * p1.0;
    let y = uuu * p0.1 + 3. * uu * t * c1.1 + 3. * u * tt * c2.1 + ttt * p1.1;
    (x, y)
}

impl RenderOnce for GraphCanvas {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let nodes = self.nodes;
        let edges = self.edges;
        let selected = self.selected;
        let filter = self.filter;
        let flow_phase = self.flow_phase;

        let visible_edges: Vec<GraphEdge> = edges
            .into_iter()
            .filter(|e| filter.map_or(true, |f| e.kind == f))
            .collect();

        // Compute connected set for lineage illumination
        let connected = |nid: usize| -> bool {
            let Some(sel) = selected else { return true };
            if sel == nid {
                return true;
            }
            visible_edges
                .iter()
                .any(|e| (e.from == sel && e.to == nid) || (e.to == sel && e.from == nid))
        };

        let paint_nodes = nodes.clone();
        let paint_edges = visible_edges.clone();
        let dot_color = with_alpha(theme.text_muted, if theme.is_dark { 0.24 } else { 0.28 });
        let accent = theme.accent;

        let bg_canvas = canvas(
            |bounds, _, _| bounds,
            move |bounds, _, window, _| {
                let bx = f32::from(bounds.origin.x);
                let by = f32::from(bounds.origin.y);
                let bw = f32::from(bounds.size.width).max(1.);
                let bh = f32::from(bounds.size.height).max(1.);

                // 1. GPU procedural dot-matrix grid (Anime.js / blueprint instrument aesthetic)
                let spacing = 22.0_f32;
                let cols = (bw / spacing) as i32;
                let rows = (bh / spacing) as i32;
                for r in 1..rows {
                    for c in 1..cols {
                        let px_x = bx + c as f32 * spacing;
                        let px_y = by + r as f32 * spacing;
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(px_x), px(px_y)),
                                size(px(1.5), px(1.5)),
                            ))
                            .background(dot_color),
                        );
                    }
                }

                // Helper to resolve node center in window coordinates
                let pos_of = |id: usize| -> Option<(f32, f32)> {
                    paint_nodes
                        .iter()
                        .find(|n| n.id == id)
                        .map(|n| (bx + n.x * bw, by + n.y * bh))
                };

                // 2. Anti-aliased cubic Bezier edges + animated signal pulse beads
                for (ei, edge) in paint_edges.iter().enumerate() {
                    let (Some(p0), Some(p1)) = (pos_of(edge.from), pos_of(edge.to)) else {
                        continue;
                    };
                    let dx = (p1.0 - p0.0).abs() * 0.45 + 32.;
                    let c1 = (p0.0 + dx, p0.1);
                    let c2 = (p1.0 - dx, p1.1);

                    let active = selected
                        .map_or(true, |sel| edge.from == sel || edge.to == sel);
                    let base_col = edge.kind.color(accent);
                    let stroke_col = if active {
                        with_alpha(base_col, 0.85)
                    } else {
                        with_alpha(base_col, 0.18)
                    };

                    let mut pb = PathBuilder::stroke(px(if active { 2.0 } else { 1.25 }));
                    if edge.kind == EdgeKind::Share {
                        pb = pb.dash_array(&[px(5.), px(4.)]);
                    }
                    pb.move_to(point(px(p0.0), px(p0.1)));
                    pb.cubic_bezier_to(
                        point(px(p1.0), px(p1.1)),
                        point(px(c1.0), px(c1.1)),
                        point(px(c2.0), px(c2.1)),
                    );
                    if let Ok(path) = pb.build() {
                        window.paint_path(path, stroke_col);
                    }

                    // Endpoint port dots
                    for pt in [p0, p1] {
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(pt.0 - 3.), px(pt.1 - 3.)),
                                size(px(6.), px(6.)),
                            ))
                            .corner_radii(px(3.))
                            .background(stroke_col),
                        );
                    }

                    // Animated packet pulse traveling smoothly along active Bezier curves
                    if active {
                        if let Some(phase) = flow_phase {
                            let t = (phase + (ei as f32) * 0.19).fract();
                            let (qx, qy) = cubic_point(p0, c1, c2, p1, t);
                            window.paint_quad(
                                PaintQuad::new(Bounds::new(
                                    point(px(qx - 6.), px(qy - 6.)),
                                    size(px(12.), px(12.)),
                                ))
                                .corner_radii(px(6.))
                                .background(with_alpha(base_col, 0.28)),
                            );
                            window.paint_quad(
                                PaintQuad::new(Bounds::new(
                                    point(px(qx - 3.2), px(qy - 3.2)),
                                    size(px(6.4), px(6.4)),
                                ))
                                .corner_radii(px(3.2))
                                .background(base_col),
                            );
                        }
                    }
                }
            },
        )
        .size_full();

        div()
            .relative()
            .w_full()
            .h(px(self.height))
            .rounded(theme.radii.lg)
            .rounded_smoothing_ios()
            .bg(theme.bg_inset)
            .border_1()
            .border_color(theme.border_default)
            .overflow_hidden()
            .child(bg_canvas)
            // Interactive GPU-rendered node tiles positioned at normalized (x, y)
            .children(nodes.into_iter().map(|node| {
                let is_sel = selected == Some(node.id);
                let is_conn = connected(node.id);
                let tint = node.accent_tint.unwrap_or(theme.accent);
                let on_sel = self.on_select.clone();
                let nid = node.id;

                let mut tile = div()
                    .id(("gnode", nid))
                    .absolute()
                    .left(relative(node.x))
                    .top(relative(node.y))
                    .ml(px(-100.))
                    .mt(px(-28.))
                    .w(px(200.))
                    .h(px(56.))
                    .px(px(11.))
                    .flex()
                    .items_center()
                    .gap(px(10.))
                    .rounded(theme.radii.md)
                    .rounded_smoothing_ios()
                    .cursor_pointer()
                    .bg(if is_sel {
                        linear_gradient(
                            135.,
                            linear_color_stop(with_alpha(theme.accent, if theme.is_dark { 0.24 } else { 0.16 }), 0.0),
                            linear_color_stop(theme.accent_surface, 1.0),
                        )
                        .color_space(ColorSpace::Oklab)
                    } else {
                        with_alpha(theme.bg_surface_elevated, 0.94).into()
                    })
                    .border_1()
                    .border_color(if is_sel {
                        theme.accent
                    } else if is_conn {
                        theme.border_strong
                    } else {
                        theme.border_subtle
                    })
                    .shadow(if is_sel {
                        theme.shadow_md()
                    } else {
                        theme.shadow_sm()
                    })
                    .when(!is_conn, |d| d.opacity(0.40))
                    .hover(|s| s.border_color(theme.accent));

                let in_cnt = visible_edges.iter().filter(|e| e.to == nid).count();
                let out_cnt = visible_edges.iter().filter(|e| e.from == nid).count();
                tile = tile
                    .tooltip_show_delay(crate::components::tooltip::CHART_HOVER_DELAY)
                    .tooltip(crate::components::tooltip::Tooltip::chart(
                        node.label.clone(),
                        vec![
                            crate::components::tooltip::TooltipMetric::new("Stage", node.meta.clone(), Some(tint)),
                            crate::components::tooltip::TooltipMetric::new("Upstream", format!("{in_cnt} inputs"), None),
                            crate::components::tooltip::TooltipMetric::new("Downstream", format!("{out_cnt} outputs"), None),
                        ],
                        Some("Click to isolate lineage".into()),
                    ));
                if let Some(h) = on_sel {
                    tile = tile.on_click(move |_, w, cx| h(&nid, w, cx));
                }

                tile.child(
                    div()
                        .flex()
                        .items_center()
                        .justify_center()
                        .flex_none()
                        .size(px(30.))
                        .rounded(theme.radii.sm)
                        .bg(with_alpha(tint, if theme.is_dark { 0.18 } else { 0.12 }))
                        .border_1()
                        .border_color(with_alpha(tint, 0.30))
                        .child(icon(node.icon, 15., tint)),
                )
                .child(
                    div()
                        .flex()
                        .flex_col()
                        .min_w_0()
                        .child(
                            div()
                                .text_size(px(12.5))
                                .font_weight(FontWeight::SEMIBOLD)
                                .text_color(theme.text_primary)
                                .truncate()
                                .child(node.label),
                        )
                        .child(
                            div()
                                .font_family(theme.font_mono)
                                .text_size(px(11.))
                                .text_color(theme.text_muted)
                                .truncate()
                                .child(node.meta),
                        ),
                )
            }))
    }
}
