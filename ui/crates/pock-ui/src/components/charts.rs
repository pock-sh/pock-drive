use std::rc::Rc;

use gpui::{prelude::*, *};

use crate::{
    components::{
        badge::{Badge, Tone},
        button::{Button, ButtonSize, ButtonVariant},
        file_item::FileKind,
        tooltip::{CHART_HOVER_DELAY, Tooltip, TooltipMetric},
    },
    icon::{icon, IconName},
    theme::{with_alpha, ThemeExt},
};

type IndexHandler = Rc<dyn Fn(&usize, &mut Window, &mut App) + 'static>;
type ActionHandler = Rc<dyn Fn(&ClickEvent, &mut Window, &mut App) + 'static>;

/// Compact GPU-rendered spline sparkline with translucent area wash and glowing end-dot.
#[derive(IntoElement)]
pub struct Sparkline {
    values: Vec<f32>,
    color: Option<Hsla>,
    width: Pixels,
    height: Pixels,
    show_dot: bool,
}

impl Sparkline {
    pub fn new(values: impl Into<Vec<f32>>) -> Self {
        Self {
            values: values.into(),
            color: None,
            width: px(108.),
            height: px(32.),
            show_dot: true,
        }
    }

    pub fn color(mut self, color: Hsla) -> Self {
        self.color = Some(color);
        self
    }

    pub fn width(mut self, w: Pixels) -> Self {
        self.width = w;
        self
    }

    pub fn height(mut self, h: Pixels) -> Self {
        self.height = h;
        self
    }

    pub fn show_dot(mut self, show: bool) -> Self {
        self.show_dot = show;
        self
    }
}

impl RenderOnce for Sparkline {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let color = self.color.unwrap_or(theme.accent);
        let fill_color = with_alpha(color, if theme.is_dark { 0.16 } else { 0.12 });
        let halo_color = with_alpha(color, 0.28);
        let values = self.values;
        let show_dot = self.show_dot;

        div().w(self.width).h(self.height).flex_none().child(
            canvas(
                |bounds, _, _| bounds,
                move |bounds, _, window, _| {
                    if values.len() < 2 {
                        return;
                    }
                    let bx = f32::from(bounds.origin.x);
                    let by = f32::from(bounds.origin.y);
                    let bw = (f32::from(bounds.size.width) - 6.).max(1.);
                    let bh = (f32::from(bounds.size.height) - 8.).max(1.);

                    let min_v = values.iter().copied().fold(f32::INFINITY, f32::min);
                    let max_v = values.iter().copied().fold(f32::NEG_INFINITY, f32::max);
                    let span = (max_v - min_v).max(0.001);

                    let pts: Vec<(f32, f32)> = values
                        .iter()
                        .enumerate()
                        .map(|(i, &v)| {
                            let tx = i as f32 / (values.len() - 1) as f32;
                            let ty = (v - min_v) / span;
                            (bx + 2. + tx * bw, by + 4. + (1. - ty) * bh)
                        })
                        .collect();

                    // Filled area under curve
                    let mut fill = PathBuilder::fill();
                    fill.move_to(point(px(pts[0].0), px(by + 4. + bh)));
                    fill.line_to(point(px(pts[0].0), px(pts[0].1)));
                    for w in pts.windows(2) {
                        let mx = (w[0].0 + w[1].0) * 0.5;
                        fill.cubic_bezier_to(
                            point(px(w[1].0), px(w[1].1)),
                            point(px(mx), px(w[0].1)),
                            point(px(mx), px(w[1].1)),
                        );
                    }
                    let last = *pts.last().unwrap();
                    fill.line_to(point(px(last.0), px(by + 4. + bh)));
                    fill.close();
                    if let Ok(path) = fill.build() {
                        window.paint_path(path, fill_color);
                    }

                    // Smooth cubic stroke
                    let mut stroke = PathBuilder::stroke(px(1.8));
                    stroke.move_to(point(px(pts[0].0), px(pts[0].1)));
                    for w in pts.windows(2) {
                        let mx = (w[0].0 + w[1].0) * 0.5;
                        stroke.cubic_bezier_to(
                            point(px(w[1].0), px(w[1].1)),
                            point(px(mx), px(w[0].1)),
                            point(px(mx), px(w[1].1)),
                        );
                    }
                    if let Ok(path) = stroke.build() {
                        window.paint_path(path, color);
                    }

                    if show_dot {
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(last.0 - 5.), px(last.1 - 5.)),
                                size(px(10.), px(10.)),
                            ))
                            .corner_radii(px(5.))
                            .background(halo_color),
                        );
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(last.0 - 2.5), px(last.1 - 2.5)),
                                size(px(5.), px(5.)),
                            ))
                            .corner_radii(px(2.5))
                            .background(color),
                        );
                    }
                },
            )
            .size_full(),
        )
    }
}

/// A named numeric data series for `AreaChart`.
#[derive(Clone, Debug)]
pub struct ChartSeries {
    pub name: SharedString,
    pub color: Hsla,
    pub values: Vec<f32>,
}

/// Interactive GPU smooth cubic-spline Area / Line Chart with crosshair scrubbing.
#[derive(IntoElement)]
pub struct AreaChart {
    id: SharedString,
    labels: Vec<SharedString>,
    series: Vec<ChartSeries>,
    unit: SharedString,
    selected: Option<usize>,
    height: Pixels,
    on_select: Option<IndexHandler>,
}

impl AreaChart {
    pub fn new(
        id: impl Into<SharedString>,
        labels: Vec<SharedString>,
        series: Vec<ChartSeries>,
    ) -> Self {
        Self {
            id: id.into(),
            labels,
            series,
            unit: "".into(),
            selected: None,
            height: px(228.),
            on_select: None,
        }
    }

    pub fn unit(mut self, unit: impl Into<SharedString>) -> Self {
        self.unit = unit.into();
        self
    }

    pub fn selected(mut self, idx: Option<usize>) -> Self {
        self.selected = idx;
        self
    }

    pub fn height(mut self, h: Pixels) -> Self {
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

impl RenderOnce for AreaChart {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let n = self.labels.len().max(2);
        let max_raw = self
            .series
            .iter()
            .flat_map(|s| s.values.iter().copied())
            .fold(1.0_f32, f32::max);
        let y_max = ((max_raw / 10.).ceil() * 10.).max(10.);
        let selected = self.selected.map(|i| i.min(n.saturating_sub(1)));

        let paint_series = self.series.clone();
        let grid_col = with_alpha(theme.border_subtle, if theme.is_dark { 0.9 } else { 0.85 });
        let crosshair_col = with_alpha(theme.text_muted, 0.45);
        let dot_ring_bg = theme.bg_surface;
        let is_dark = theme.is_dark;

        let plot_canvas = canvas(
            |bounds, _, _| bounds,
            move |bounds, _, window, _| {
                let bx = f32::from(bounds.origin.x);
                let by = f32::from(bounds.origin.y);
                let bw = f32::from(bounds.size.width).max(1.);
                let bh = f32::from(bounds.size.height).max(1.);

                let pad_top = 12.0_f32;
                let pad_bot = 8.0_f32;
                let pad_x = 12.0_f32;
                let plot_w = (bw - pad_x * 2.).max(1.);
                let plot_h = (bh - pad_top - pad_bot).max(1.);

                for g in 0..=3 {
                    let gy = by + pad_top + (g as f32 / 3.) * plot_h;
                    window.paint_quad(
                        PaintQuad::new(Bounds::new(
                            point(px(bx), px(gy)),
                            size(px(bw), px(1.)),
                        ))
                        .background(grid_col),
                    );
                }

                if let Some(sel) = selected {
                    let tx = if n > 1 {
                        sel as f32 / (n - 1) as f32
                    } else {
                        0.5
                    };
                    let cx_x = bx + pad_x + tx * plot_w;
                    let mut dash = PathBuilder::stroke(px(1.2));
                    dash = dash.dash_array(&[px(4.), px(4.)]);
                    dash.move_to(point(px(cx_x), px(by + pad_top)));
                    dash.line_to(point(px(cx_x), px(by + pad_top + plot_h)));
                    if let Ok(path) = dash.build() {
                        window.paint_path(path, crosshair_col);
                    }
                }

                for s in paint_series.iter().rev() {
                    if s.values.len() < 2 {
                        continue;
                    }
                    let count = s.values.len();
                    let pts: Vec<(f32, f32)> = s
                        .values
                        .iter()
                        .enumerate()
                        .map(|(i, &v)| {
                            let tx = i as f32 / (count - 1) as f32;
                            let ty = (v / y_max).clamp(0., 1.);
                            (bx + pad_x + tx * plot_w, by + pad_top + (1. - ty) * plot_h)
                        })
                        .collect();

                    let mut area = PathBuilder::fill();
                    area.move_to(point(px(pts[0].0), px(by + pad_top + plot_h)));
                    area.line_to(point(px(pts[0].0), px(pts[0].1)));
                    for w in pts.windows(2) {
                        let mx = (w[0].0 + w[1].0) * 0.5;
                        area.cubic_bezier_to(
                            point(px(w[1].0), px(w[1].1)),
                            point(px(mx), px(w[0].1)),
                            point(px(mx), px(w[1].1)),
                        );
                    }
                    let last = *pts.last().unwrap();
                    area.line_to(point(px(last.0), px(by + pad_top + plot_h)));
                    area.close();
                    if let Ok(path) = area.build() {
                        window.paint_path(
                            path,
                            with_alpha(s.color, if is_dark { 0.14 } else { 0.11 }),
                        );
                    }

                    let mut stroke = PathBuilder::stroke(px(2.2));
                    stroke.move_to(point(px(pts[0].0), px(pts[0].1)));
                    for w in pts.windows(2) {
                        let mx = (w[0].0 + w[1].0) * 0.5;
                        stroke.cubic_bezier_to(
                            point(px(w[1].0), px(w[1].1)),
                            point(px(mx), px(w[0].1)),
                            point(px(mx), px(w[1].1)),
                        );
                    }
                    if let Ok(path) = stroke.build() {
                        window.paint_path(path, s.color);
                    }

                    if let Some(sel) = selected {
                        if let Some(&(px_x, px_y)) = pts.get(sel) {
                            window.paint_quad(
                                PaintQuad::new(Bounds::new(
                                    point(px(px_x - 8.), px(px_y - 8.)),
                                    size(px(16.), px(16.)),
                                ))
                                .corner_radii(px(8.))
                                .background(with_alpha(s.color, 0.24)),
                            );
                            window.paint_quad(
                                PaintQuad::new(Bounds::new(
                                    point(px(px_x - 4.5), px(px_y - 4.5)),
                                    size(px(9.), px(9.)),
                                ))
                                .corner_radii(px(4.5))
                                .background(dot_ring_bg)
                                .border_widths(px(2.))
                                .border_color(s.color),
                            );
                        }
                    }
                }
            },
        )
        .size_full();

        let y_ticks = [y_max, y_max * 0.667, y_max * 0.333, 0.0];
        let unit = self.unit.clone();
        let on_sel = self.on_select.clone();

        let hit_strip = div().absolute().inset_0().flex().children(
            (0..self.labels.len()).map(|idx| {
                let h = on_sel.clone();
                let lbl = self.labels[idx].clone();
                let u = unit.clone();
                let metrics: Vec<TooltipMetric> = self
                    .series
                    .iter()
                    .map(|s| {
                        let v = s.values.get(idx).copied().unwrap_or(0.);
                        let formatted = if u.is_empty() {
                            format!("{v:.1}")
                        } else {
                            format!("{v:.1} {u}")
                        };
                        TooltipMetric::new(s.name.clone(), formatted, Some(s.color))
                    })
                    .collect();
                let mut col = div()
                    .id((self.id.clone(), idx))
                    .flex_1()
                    .h_full()
                    .cursor_pointer()
                    .hover(|st| {
                        st.bg(with_alpha(
                            theme.accent,
                            if theme.is_dark { 0.04 } else { 0.03 },
                        ))
                    })
                    .tooltip_show_delay(CHART_HOVER_DELAY)
                    .tooltip(Tooltip::chart(
                        lbl,
                        metrics,
                        Some("Click to pin crosshair".into()),
                    ));
                if let Some(cb) = h {
                    col = col.on_click(move |_, w, cx| cb(&idx, w, cx));
                }
                col
            }),
        );

        let label_step = if self.labels.len() > 12 { 2 } else { 1 };
        let x_labels = div()
            .flex()
            .items_center()
            .justify_between()
            .pl(px(46.))
            .pr(px(8.))
            .pt(px(6.))
            .children(self.labels.iter().enumerate().map(|(i, lbl)| {
                let is_sel = selected == Some(i);
                let show = is_sel || i % label_step == 0 || i + 1 == self.labels.len();
                div()
                    .font_family(theme.font_mono)
                    .text_size(px(11.))
                    .text_color(if is_sel {
                        theme.accent
                    } else {
                        theme.text_muted
                    })
                    .font_weight(if is_sel {
                        FontWeight::SEMIBOLD
                    } else {
                        FontWeight::NORMAL
                    })
                    .child(if show { lbl.clone() } else { "".into() })
            }));

        div()
            .flex()
            .flex_col()
            .w_full()
            .child(
                div()
                    .flex()
                    .w_full()
                    .h(self.height)
                    .child(
                        div()
                            .w(px(44.))
                            .h_full()
                            .flex()
                            .flex_col()
                            .justify_between()
                            .py(px(6.))
                            .pr(px(8.))
                            .items_end()
                            .children(y_ticks.into_iter().map(|v| {
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(10.5))
                                    .text_color(theme.text_muted)
                                    .child(if unit.is_empty() {
                                        format!("{v:.0}")
                                    } else {
                                        format!("{v:.0}{unit}")
                                    })
                            })),
                    )
                    .child(
                        div()
                            .relative()
                            .flex_1()
                            .h_full()
                            .child(plot_canvas)
                            .child(hit_strip),
                    ),
            )
            .child(x_labels)
    }
}

/// One stacked/single bar column in `BarChart`.
#[derive(Clone, Debug)]
pub struct BarColumn {
    pub label: SharedString,
    /// Segments rendered bottom-to-top: `(value, color)`.
    pub segments: Vec<(f32, Hsla)>,
}

impl BarColumn {
    pub fn total(&self) -> f32 {
        self.segments.iter().map(|(v, _)| *v).sum()
    }
}

/// Interactive GPU Stacked / Single Vertical Bar Chart with dashed quota threshold.
#[derive(IntoElement)]
pub struct BarChart {
    id: SharedString,
    columns: Vec<BarColumn>,
    threshold: Option<(f32, SharedString)>,
    selected: Option<usize>,
    height: Pixels,
    on_select: Option<IndexHandler>,
}

impl BarChart {
    pub fn new(id: impl Into<SharedString>, columns: Vec<BarColumn>) -> Self {
        Self {
            id: id.into(),
            columns,
            threshold: None,
            selected: None,
            height: px(204.),
            on_select: None,
        }
    }

    pub fn threshold(mut self, value: f32, label: impl Into<SharedString>) -> Self {
        self.threshold = Some((value, label.into()));
        self
    }

    pub fn selected(mut self, idx: Option<usize>) -> Self {
        self.selected = idx;
        self
    }

    pub fn height(mut self, h: Pixels) -> Self {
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

impl RenderOnce for BarChart {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let max_col = self
            .columns
            .iter()
            .map(BarColumn::total)
            .fold(1.0_f32, f32::max);
        let max_with_thresh = self
            .threshold
            .as_ref()
            .map(|(v, _)| max_col.max(*v))
            .unwrap_or(max_col);
        let y_max = ((max_with_thresh / 10.).ceil() * 10.).max(10.);
        let chart_h = f32::from(self.height);
        let selected = self.selected;

        let thresh_val = self.threshold.as_ref().map(|(v, _)| *v);
        let thresh_lbl = self.threshold.as_ref().map(|(_, l)| l.clone());
        let grid_col = with_alpha(theme.border_subtle, 0.85);
        let thresh_col = with_alpha(theme.warning, 0.72);

        let bg = canvas(
            |bounds, _, _| bounds,
            move |bounds, _, window, _| {
                let bx = f32::from(bounds.origin.x);
                let by = f32::from(bounds.origin.y);
                let bw = f32::from(bounds.size.width).max(1.);
                let bh = f32::from(bounds.size.height).max(1.);

                for g in 0..=3 {
                    let gy = by + (g as f32 / 3.) * (bh - 2.);
                    window.paint_quad(
                        PaintQuad::new(Bounds::new(
                            point(px(bx), px(gy)),
                            size(px(bw), px(1.)),
                        ))
                        .background(grid_col),
                    );
                }

                if let Some(tv) = thresh_val {
                    let ty = by + (1. - (tv / y_max).clamp(0., 1.)) * bh;
                    let mut pb = PathBuilder::stroke(px(1.2));
                    pb = pb.dash_array(&[px(5.), px(4.)]);
                    pb.move_to(point(px(bx), px(ty)));
                    pb.line_to(point(px(bx + bw), px(ty)));
                    if let Ok(path) = pb.build() {
                        window.paint_path(path, thresh_col);
                    }
                }
            },
        )
        .size_full();

        let on_sel = self.on_select.clone();

        div()
            .flex()
            .flex_col()
            .w_full()
            .child(
                div()
                    .relative()
                    .w_full()
                    .h(self.height)
                    .child(div().absolute().inset_0().child(bg))
                    .when_some(thresh_val.zip(thresh_lbl), |d, (tv, tl)| {
                        let top_px = ((1. - (tv / y_max).clamp(0., 1.)) * chart_h - 17.).max(0.);
                        d.child(
                            div()
                                .absolute()
                                .right(px(4.))
                                .top(px(top_px))
                                .font_family(theme.font_mono)
                                .text_size(px(10.5))
                                .text_color(theme.warning)
                                .child(tl),
                        )
                    })
                    .child(
                        div()
                            .relative()
                            .size_full()
                            .flex()
                            .items_end()
                            .gap(px(8.))
                            .px(px(6.))
                            .children(self.columns.iter().enumerate().map(|(i, col)| {
                                let is_sel = selected == Some(i);
                                let dim = selected.is_some() && !is_sel;
                                let cb = on_sel.clone();
                                let mut stack = div()
                                    .id((self.id.clone(), i))
                                    .flex_1()
                                    .h_full()
                                    .flex()
                                    .flex_col()
                                    .justify_end()
                                    .items_center()
                                    .cursor_pointer()
                                    .rounded(theme.radii.sm)
                                    .when(is_sel, |d| {
                                        d.bg(with_alpha(
                                            theme.accent,
                                            if theme.is_dark { 0.08 } else { 0.06 },
                                        ))
                                    });
                                let tot = col.total();
                                let mut b_metrics: Vec<TooltipMetric> = col
                                    .segments
                                    .iter()
                                    .enumerate()
                                    .map(|(si, &(v, c))| {
                                        let seg_name = match (col.segments.len(), si) {
                                            (3, 0) => "3D / CAD",
                                            (3, 1) => "Video",
                                            (3, 2) => "Renders",
                                            _ => "Series",
                                        };
                                        TooltipMetric::new(seg_name, format!("{v:.1} GB"), Some(c))
                                    })
                                    .collect();
                                b_metrics.push(TooltipMetric::new(
                                    "Total",
                                    format!("{tot:.1} GB"),
                                    None,
                                ));
                                let b_footer = thresh_val.map(|tv| {
                                    let diff = tot - tv;
                                    if diff > 0.05 {
                                        SharedString::from(format!("+{diff:.1} GB above {tv:.0}G quota"))
                                    } else {
                                        SharedString::from(format!("{:.1} GB below {tv:.0}G quota", -diff))
                                    }
                                });
                                stack = stack
                                    .tooltip_show_delay(CHART_HOVER_DELAY)
                                    .tooltip(Tooltip::chart(col.label.clone(), b_metrics, b_footer));
                                if let Some(h) = cb {
                                    stack = stack.on_click(move |_, w, cx| h(&i, w, cx));
                                }

                                let seg_count = col.segments.len();
                                let bars = div()
                                    .w(px(26.))
                                    .max_w(relative(0.84))
                                    .flex()
                                    .flex_col()
                                    .gap(px(1.5))
                                    .children(col.segments.iter().enumerate().rev().map(
                                        |(si, &(val, col_c))| {
                                            let h_px = ((val / y_max) * (chart_h - 10.)).max(2.);
                                            let is_top = si + 1 == seg_count;
                                            let c = if dim {
                                                with_alpha(col_c, 0.42)
                                            } else {
                                                col_c
                                            };
                                            div()
                                                .w_full()
                                                .h(px(h_px))
                                                .when(is_top, |d| {
                                                    d.rounded_t(px(4.)).rounded_smoothing_ios()
                                                })
                                                .when(!is_top, |d| d.rounded(px(1.5)))
                                                .bg(linear_gradient(
                                                    180.,
                                                    linear_color_stop(c, 0.0),
                                                    linear_color_stop(
                                                        with_alpha(c, c.alpha * 0.78),
                                                        1.0,
                                                    ),
                                                )
                                                .color_space(ColorSpace::Oklab))
                                        },
                                    ));

                                stack.child(bars)
                            })),
                    ),
            )
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(8.))
                    .px(px(6.))
                    .pt(px(8.))
                    .children(self.columns.iter().enumerate().map(|(i, col)| {
                        let is_sel = selected == Some(i);
                        div()
                            .flex_1()
                            .flex()
                            .justify_center()
                            .font_family(theme.font_mono)
                            .text_size(px(11.))
                            .font_weight(if is_sel {
                                FontWeight::SEMIBOLD
                            } else {
                                FontWeight::NORMAL
                            })
                            .text_color(if is_sel {
                                theme.accent
                            } else {
                                theme.text_muted
                            })
                            .child(col.label.clone())
                    })),
            )
    }
}

/// One slice in `DonutChart`.
#[derive(Clone, Debug)]
pub struct DonutSlice {
    pub label: SharedString,
    pub value: f32,
    pub display: SharedString,
    pub color: Hsla,
}

/// Interactive GPU Ring / Donut Chart painted via `PathBuilder` arcs.
#[derive(IntoElement)]
pub struct DonutChart {
    id: SharedString,
    slices: Vec<DonutSlice>,
    center_value: SharedString,
    center_label: SharedString,
    selected: Option<usize>,
    size_px: f32,
    thickness: f32,
    on_select: Option<IndexHandler>,
}

impl DonutChart {
    pub fn new(
        id: impl Into<SharedString>,
        slices: Vec<DonutSlice>,
        center_value: impl Into<SharedString>,
        center_label: impl Into<SharedString>,
    ) -> Self {
        Self {
            id: id.into(),
            slices,
            center_value: center_value.into(),
            center_label: center_label.into(),
            selected: None,
            size_px: 158.,
            thickness: 14.,
            on_select: None,
        }
    }

    pub fn selected(mut self, idx: Option<usize>) -> Self {
        self.selected = idx;
        self
    }

    pub fn size_px(mut self, s: f32) -> Self {
        self.size_px = s;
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

impl RenderOnce for DonutChart {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let total: f32 = self.slices.iter().map(|s| s.value).sum::<f32>().max(0.001);
        let selected = self.selected;
        let paint_slices = self.slices.clone();
        let thickness = self.thickness;
        let track_col = with_alpha(theme.border_default, 0.55);

        let ring = canvas(
            |bounds, _, _| bounds,
            move |bounds, _, window, _| {
                let cx_pt = f32::from(bounds.origin.x) + f32::from(bounds.size.width) * 0.5;
                let cy_pt = f32::from(bounds.origin.y) + f32::from(bounds.size.height) * 0.5;
                let radius =
                    (f32::from(bounds.size.width).min(f32::from(bounds.size.height)) * 0.5
                        - thickness * 0.5
                        - 6.)
                    .max(12.);

                let mut track = PathBuilder::stroke(px(thickness));
                let steps = 72;
                for i in 0..=steps {
                    let a = (i as f32 / steps as f32) * std::f32::consts::TAU;
                    let pt = point(px(cx_pt + a.cos() * radius), px(cy_pt + a.sin() * radius));
                    if i == 0 {
                        track.move_to(pt);
                    } else {
                        track.line_to(pt);
                    }
                }
                if let Ok(path) = track.build() {
                    window.paint_path(path, track_col);
                }

                let mut angle = -std::f32::consts::FRAC_PI_2;
                let gap = 0.06_f32;
                for (si, slice) in paint_slices.iter().enumerate() {
                    let sweep = (slice.value / total) * std::f32::consts::TAU;
                    let draw_sweep = (sweep - gap).max(0.04);
                    let start_a = angle + gap * 0.5;
                    let end_a = start_a + draw_sweep;
                    let is_sel = selected == Some(si);
                    let dim = selected.is_some() && !is_sel;

                    let stroke_w = if is_sel { thickness + 3. } else { thickness };
                    let col = if dim {
                        with_alpha(slice.color, 0.30)
                    } else {
                        slice.color
                    };

                    let segs = ((draw_sweep / 0.08).ceil() as usize).max(4);
                    let mut pb = PathBuilder::stroke(px(stroke_w));
                    for k in 0..=segs {
                        let a = start_a + (k as f32 / segs as f32) * (end_a - start_a);
                        let pt = point(px(cx_pt + a.cos() * radius), px(cy_pt + a.sin() * radius));
                        if k == 0 {
                            pb.move_to(pt);
                        } else {
                            pb.line_to(pt);
                        }
                    }
                    if let Ok(path) = pb.build() {
                        window.paint_path(path, col);
                    }

                    angle += sweep;
                }
            },
        )
        .size_full();

        let (c_val, c_lbl) = if let Some(si) = selected.and_then(|i| self.slices.get(i)) {
            (si.display.clone(), si.label.clone())
        } else {
            (self.center_value.clone(), self.center_label.clone())
        };

        let on_sel = self.on_select.clone();

        div()
            .flex()
            .items_center()
            .gap(px(20.))
            .child(
                div()
                    .relative()
                    .flex_none()
                    .size(px(self.size_px))
                    .child(ring)
                    .child(
                        div()
                            .absolute()
                            .inset_0()
                            .flex()
                            .flex_col()
                            .items_center()
                            .justify_center()
                            .child(
                                div()
                                    .text_size(px(19.))
                                    .font_weight(FontWeight::BOLD)
                                    .text_color(theme.text_primary)
                                    .child(c_val),
                            )
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(theme.text_muted)
                                    .child(c_lbl),
                            ),
                    ),
            )
            .child(
                div()
                    .flex_1()
                    .min_w_0()
                    .flex()
                    .flex_col()
                    .gap(px(6.))
                    .children(self.slices.iter().enumerate().map(|(i, s)| {
                        let is_sel = selected == Some(i);
                        let pct = (s.value / total) * 100.;
                        let cb = on_sel.clone();
                        let mut row = div()
                            .id((self.id.clone(), i))
                            .flex()
                            .items_center()
                            .justify_between()
                            .gap(px(8.))
                            .px(px(8.))
                            .py(px(5.))
                            .rounded(theme.radii.sm)
                            .cursor_pointer()
                            .bg(if is_sel {
                                theme.bg_surface_elevated
                            } else {
                                crate::theme::transparent()
                            })
                            .hover(|st| st.bg(theme.bg_surface_hover));
                        row = row
                            .tooltip_show_delay(CHART_HOVER_DELAY)
                            .tooltip(Tooltip::chart(
                                s.label.clone(),
                                vec![
                                    TooltipMetric::new("Allocated", s.display.clone(), Some(s.color)),
                                    TooltipMetric::new("Share", format!("{pct:.1}%"), None),
                                ],
                                Some("Click to isolate slice".into()),
                            ));
                        if let Some(h) = cb {
                            row = row.on_click(move |_, w, cx| h(&i, w, cx));
                        }
                        row.child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .min_w_0()
                                .child(div().flex_none().size(px(8.)).rounded_full().bg(s.color))
                                .child(
                                    div()
                                        .text_size(theme.ty.sm)
                                        .text_color(if is_sel {
                                            theme.text_primary
                                        } else {
                                            theme.text_secondary
                                        })
                                        .font_weight(if is_sel {
                                            FontWeight::SEMIBOLD
                                        } else {
                                            FontWeight::MEDIUM
                                        })
                                        .truncate()
                                        .child(s.label.clone()),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .flex_none()
                                .font_family(theme.font_mono)
                                .text_size(px(11.5))
                                .child(div().text_color(theme.text_primary).child(s.display.clone()))
                                .child(
                                    div()
                                        .w(px(34.))
                                        .text_color(theme.text_muted)
                                        .child(format!("{pct:.0}%")),
                                ),
                        )
                    })),
            )
    }
}

/// Transfer direction for uploads and downloads.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum TransferDirection {
    Upload,
    Download,
}

impl TransferDirection {
    pub fn icon(self) -> IconName {
        match self {
            Self::Upload => IconName::Upload,
            Self::Download => IconName::Download,
        }
    }
}

/// Lifecycle stage of a Drive upload or download job.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum TransferStatus {
    Uploading,
    Hashing,
    Converting,
    Paused,
    Completed,
    Failed,
}

impl TransferStatus {
    pub fn label(self) -> &'static str {
        match self {
            Self::Uploading => "Uploading",
            Self::Hashing => "SHA-256",
            Self::Converting => "Rosetta",
            Self::Paused => "Paused",
            Self::Completed => "Complete",
            Self::Failed => "Failed",
        }
    }

    pub fn tone(self) -> Tone {
        match self {
            Self::Uploading => Tone::Accent,
            Self::Hashing => Tone::Warning,
            Self::Converting => Tone::Info,
            Self::Paused => Tone::Neutral,
            Self::Completed => Tone::Success,
            Self::Failed => Tone::Danger,
        }
    }
}

/// Architectural upload / transfer progress row with Oklab gradient bar and inline controls.
#[derive(IntoElement)]
pub struct TransferRow {
    id: SharedString,
    name: SharedString,
    destination: SharedString,
    kind: FileKind,
    direction: TransferDirection,
    status: TransferStatus,
    progress: f32,
    telemetry: SharedString,
    pulse_phase: f32,
    chunks_total: u32,
    needs_rosetta: bool,
    mini_history: Vec<f32>,
    on_toggle_pause: Option<ActionHandler>,
    on_retry: Option<ActionHandler>,
    on_cancel: Option<ActionHandler>,
}

impl TransferRow {
    pub fn new(
        id: impl Into<SharedString>,
        name: impl Into<SharedString>,
        destination: impl Into<SharedString>,
        kind: FileKind,
        status: TransferStatus,
        progress: f32,
        telemetry: impl Into<SharedString>,
    ) -> Self {
        Self {
            id: id.into(),
            name: name.into(),
            destination: destination.into(),
            kind,
            direction: TransferDirection::Upload,
            status,
            progress: progress.clamp(0., 1.),
            telemetry: telemetry.into(),
            pulse_phase: 0.,
            chunks_total: 16,
            needs_rosetta: true,
            mini_history: Vec::new(),
            on_toggle_pause: None,
            on_retry: None,
            on_cancel: None,
        }
    }

    pub fn direction(mut self, dir: TransferDirection) -> Self {
        self.direction = dir;
        self
    }

    pub fn pulse_phase(mut self, phase: f32) -> Self {
        self.pulse_phase = phase;
        self
    }

    pub fn chunks_total(mut self, n: u32) -> Self {
        self.chunks_total = n.max(4);
        self
    }

    pub fn needs_rosetta(mut self, v: bool) -> Self {
        self.needs_rosetta = v;
        self
    }

    pub fn mini_history(mut self, hist: Vec<f32>) -> Self {
        self.mini_history = hist;
        self
    }

    pub fn on_toggle_pause(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_toggle_pause = Some(Rc::new(handler));
        self
    }

    pub fn on_retry(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_retry = Some(Rc::new(handler));
        self
    }

    pub fn on_cancel(
        mut self,
        handler: impl Fn(&ClickEvent, &mut Window, &mut App) + 'static,
    ) -> Self {
        self.on_cancel = Some(Rc::new(handler));
        self
    }
}

impl RenderOnce for TransferRow {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let tint = self.kind.tint(&theme);
        let active = matches!(
            self.status,
            TransferStatus::Uploading | TransferStatus::Hashing | TransferStatus::Converting
        );

        let bar_start = match self.status {
            TransferStatus::Uploading => match self.direction {
                TransferDirection::Upload => theme.accent,
                TransferDirection::Download => crate::theme::hex(0x5AA2FF),
            },
            TransferStatus::Hashing => theme.warning,
            TransferStatus::Converting => crate::theme::hex(0xA78BFA),
            TransferStatus::Paused => theme.text_muted,
            TransferStatus::Completed => theme.success,
            TransferStatus::Failed => theme.danger,
        };
        let bar_end = with_alpha(bar_start, 0.72);
        let pct_text = format!("{:.0}%", self.progress * 100.);

        div()
            .id(self.id.clone())
            .flex()
            .flex_col()
            .gap(px(9.))
            .px(px(16.))
            .py(px(13.))
            .bg(theme.bg_surface)
            .child(
                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(12.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(11.))
                            .flex_1()
                            .min_w_0()
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .flex_none()
                                    .size(px(34.))
                                    .rounded(theme.radii.sm)
                                    .rounded_smoothing_ios()
                                    .bg(with_alpha(tint, if theme.is_dark { 0.16 } else { 0.12 }))
                                    .border_1()
                                    .border_color(with_alpha(tint, 0.28))
                                    .child(icon(self.kind.icon(), 16., tint)),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_col()
                                    .gap(px(2.))
                                    .min_w_0()
                                    .child(
                                        div()
                                            .flex()
                                            .items_center()
                                            .gap(px(8.))
                                            .child(
                                                div()
                                                    .text_size(theme.ty.body)
                                                    .font_weight(FontWeight::SEMIBOLD)
                                                    .text_color(theme.text_primary)
                                                    .truncate()
                                                    .child(self.name),
                                            )
                                            .child(
                                                Badge::new(
                                                    if self.status == TransferStatus::Uploading
                                                        && self.direction == TransferDirection::Download
                                                    {
                                                        "Downloading"
                                                    } else {
                                                        self.status.label()
                                                    },
                                                )
                                                .tone(
                                                    if self.status == TransferStatus::Uploading
                                                        && self.direction == TransferDirection::Download
                                                    {
                                                        Tone::Info
                                                    } else {
                                                        self.status.tone()
                                                    },
                                                )
                                                .dot(active),
                                            ),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(11.5))
                                            .text_color(theme.text_muted)
                                            .truncate()
                                            .child(self.destination),
                                    ),
                            ),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(10.))
                            .flex_none()
                            .when(active && self.mini_history.len() >= 2, |d| {
                                d.child(
                                    Sparkline::new(self.mini_history.clone())
                                        .color(bar_start)
                                        .width(px(56.))
                                        .height(px(20.))
                                        .show_dot(false),
                                )
                            })
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(12.))
                                    .text_color(theme.text_secondary)
                                    .child(self.telemetry),
                            )
                            .child(
                                div()
                                    .w(px(36.))
                                    .font_family(theme.font_mono)
                                    .text_size(px(12.))
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(if self.status == TransferStatus::Failed {
                                        theme.danger
                                    } else {
                                        theme.text_primary
                                    })
                                    .child(pct_text),
                            )
                            .when(
                                matches!(
                                    self.status,
                                    TransferStatus::Uploading | TransferStatus::Paused
                                ),
                                |d| {
                                    let pause_cb = self.on_toggle_pause.clone();
                                    let ic = if self.status == TransferStatus::Paused {
                                        IconName::Play
                                    } else {
                                        IconName::Pause
                                    };
                                    let mut btn = Button::icon_only((self.id.clone(), 101usize), ic)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .tooltip(if self.status == TransferStatus::Paused {
                                            "Resume transfer"
                                        } else {
                                            "Pause transfer"
                                        });
                                    if let Some(h) = pause_cb {
                                        btn = btn.on_click(move |ev, w, cx| h(ev, w, cx));
                                    }
                                    d.child(btn)
                                },
                            )
                            .when(self.status == TransferStatus::Failed, |d| {
                                let retry_cb = self.on_retry.clone();
                                let mut btn = Button::new((self.id.clone(), 102usize), "Retry")
                                    .variant(ButtonVariant::Secondary)
                                    .size(ButtonSize::Xs)
                                    .leading_icon(IconName::RefreshCw);
                                if let Some(h) = retry_cb {
                                    btn = btn.on_click(move |ev, w, cx| h(ev, w, cx));
                                }
                                d.child(btn)
                            })
                            .when_some(self.on_cancel, |d, h| {
                                d.child(
                                    Button::icon_only((self.id.clone(), 103usize), IconName::X)
                                        .variant(ButtonVariant::Ghost)
                                        .size(ButtonSize::Xs)
                                        .tooltip("Remove from transfer queue")
                                        .on_click(move |ev, w, cx| h(ev, w, cx)),
                                )
                            }),
                    ),
            )
            .child(
                // Chunked 7px GPU progress bar with subtle chunk dividers and leading-edge glow
                div()
                    .relative()
                    .w_full()
                    .h(px(7.))
                    .rounded(px(4.))
                    .bg(theme.bg_inset)
                    .overflow_hidden()
                    .child(
                        div()
                            .relative()
                            .h_full()
                            .w(relative(self.progress))
                            .rounded(px(4.))
                            .bg(linear_gradient(
                                90.,
                                linear_color_stop(bar_end, 0.0),
                                linear_color_stop(bar_start, 1.0),
                            )
                            .color_space(ColorSpace::Oklab))
                            .when(active && self.progress > 0.03, |d| {
                                let pos = (self.pulse_phase % 1.0) * 1.3 - 0.15;
                                d.child(
                                    div()
                                        .absolute()
                                        .top_0()
                                        .bottom_0()
                                        .left(relative(pos))
                                        .w(px(64.))
                                        .bg(linear_gradient(
                                            90.,
                                            linear_color_stop(crate::theme::transparent(), 0.0),
                                            linear_color_stop(
                                                with_alpha(crate::theme::hex(0xFFFFFF), 0.38),
                                                0.5,
                                            ),
                                        )),
                                )
                                .child(
                                    div()
                                        .absolute()
                                        .top_0()
                                        .bottom_0()
                                        .right_0()
                                        .w(px(3.))
                                        .bg(with_alpha(crate::theme::hex(0xFFFFFF), 0.72)),
                                )
                            }),
                    )
                    // Subtle chunk division hairlines
                    .child(
                        div()
                            .absolute()
                            .inset_0()
                            .flex()
                            .children((0..self.chunks_total.min(16)).map(|ci| {
                                div()
                                    .flex_1()
                                    .h_full()
                                    .when(ci > 0, |d| {
                                        d.border_l_1()
                                            .border_color(with_alpha(theme.bg_surface, 0.55))
                                    })
                            })),
                    ),
            )
            // Compact pipeline stage strip (shows exactly which stage is active/done)
            .child({
                let stage_idx: usize = match self.status {
                    TransferStatus::Uploading | TransferStatus::Paused | TransferStatus::Failed => 0,
                    TransferStatus::Hashing => 1,
                    TransferStatus::Converting => 2,
                    TransferStatus::Completed => 3,
                };
                let chunks_done = ((self.progress * self.chunks_total as f32).round() as u32)
                    .min(self.chunks_total);
                let stages: Vec<(&'static str, usize)> =
                    if self.direction == TransferDirection::Download {
                        vec![("Stream chunks", 0), ("Verify digest", 1), ("Saved local", 3)]
                    } else if self.needs_rosetta {
                        vec![
                            ("Stream chunks", 0),
                            ("SHA-256", 1),
                            ("Rosetta worker", 2),
                            ("Indexed", 3),
                        ]
                    } else {
                        vec![("Stream chunks", 0), ("SHA-256", 1), ("Indexed", 3)]
                    };

                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .gap(px(12.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(12.))
                            .children(stages.into_iter().map(|(label, idx)| {
                                let done = stage_idx > idx
                                    || (self.status == TransferStatus::Completed && idx == 3);
                                let current = stage_idx == idx
                                    && self.status != TransferStatus::Completed;
                                let dot_col = if self.status == TransferStatus::Failed && current {
                                    theme.danger
                                } else if done {
                                    theme.success
                                } else if current {
                                    bar_start
                                } else {
                                    theme.border_strong
                                };
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(5.))
                                    .child(div().size(px(5.5)).rounded_full().bg(dot_col))
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(10.5))
                                            .text_color(if current {
                                                theme.text_primary
                                            } else if done {
                                                theme.text_secondary
                                            } else {
                                                theme.text_muted
                                            })
                                            .child(label),
                                    )
                            })),
                    )
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(10.5))
                            .text_color(theme.text_muted)
                            .child(format!(
                                "{chunks_done}/{} chunks · {}",
                                self.chunks_total,
                                if self.direction == TransferDirection::Download {
                                    "HTTPS range"
                                } else {
                                    "4 MB multipart"
                                }
                            )),
                    )
            })
    }
}

/// Live oscilloscope-grade GPU Transfer Telemetry Chart:
/// plots simultaneous Upload (emerald) and Download (cobalt) real-time MB/s curves,
/// translucent per-bucket activity micro-bars, dashed average-speed guide,
/// blueprint dot matrix, and glowing live leading-edge markers.
#[derive(IntoElement)]
pub struct TransferTelemetryChart {
    upload_series: Vec<f32>,
    download_series: Vec<f32>,
    height: Pixels,
}

impl TransferTelemetryChart {
    pub fn new(upload_series: Vec<f32>, download_series: Vec<f32>) -> Self {
        Self {
            upload_series,
            download_series,
            height: px(164.),
        }
    }

    pub fn height(mut self, h: Pixels) -> Self {
        self.height = h;
        self
    }
}

impl RenderOnce for TransferTelemetryChart {
    fn render(self, _window: &mut Window, cx: &mut App) -> impl IntoElement {
        let theme = cx.theme().clone();
        let up_col = theme.accent;
        let dn_col = crate::theme::hex(0x5AA2FF);
        let up = self.upload_series;
        let dn = self.download_series;

        let max_v = up
            .iter()
            .chain(dn.iter())
            .copied()
            .fold(40.0_f32, f32::max);
        let y_max = ((max_v / 20.).ceil() * 20.).max(60.);

        let sum_total: f32 = up
            .iter()
            .zip(dn.iter())
            .map(|(a, b)| a + b)
            .sum();
        let avg_combined = if !up.is_empty() {
            (sum_total / up.len() as f32).min(y_max)
        } else {
            0.
        };
        let avg_single = (avg_combined * 0.5).clamp(0., y_max);

        let is_dark = theme.is_dark;
        let grid_col = with_alpha(theme.border_subtle, if is_dark { 0.9 } else { 0.85 });
        let dot_col = with_alpha(theme.text_muted, if is_dark { 0.16 } else { 0.18 });
        let avg_col = with_alpha(theme.warning, 0.65);
        let bg_ring = theme.bg_surface;
        let white_core = crate::theme::hex(0xFFFFFF);

        let up_paint = up.clone();
        let dn_paint = dn.clone();

        let plot = canvas(
            |bounds, _, _| bounds,
            move |bounds, _, window, _| {
                let bx = f32::from(bounds.origin.x);
                let by = f32::from(bounds.origin.y);
                let bw = f32::from(bounds.size.width).max(1.);
                let bh = f32::from(bounds.size.height).max(1.);

                let pad_top = 12.0_f32;
                let pad_bot = 8.0_f32;
                let pad_l = 6.0_f32;
                let pad_r = 12.0_f32;
                let pw = (bw - pad_l - pad_r).max(1.);
                let ph = (bh - pad_top - pad_bot).max(1.);

                // 1. Subtle blueprint dot matrix
                let step = 22.0_f32;
                let cols = (bw / step) as i32;
                let rows = (bh / step) as i32;
                for r in 1..rows {
                    for c in 1..cols {
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(bx + c as f32 * step), px(by + r as f32 * step)),
                                size(px(1.3), px(1.3)),
                            ))
                            .background(dot_col),
                        );
                    }
                }

                // 2. Calibrated horizontal gridlines
                for g in 0..=3 {
                    let gy = by + pad_top + (g as f32 / 3.) * ph;
                    window.paint_quad(
                        PaintQuad::new(Bounds::new(
                            point(px(bx), px(gy)),
                            size(px(bw), px(1.)),
                        ))
                        .background(grid_col),
                    );
                }

                // 3. Per-bucket translucent activity micro-bars (Steam-style throughput texture)
                let count = up_paint.len().max(dn_paint.len());
                if count >= 2 {
                    let bar_w = ((pw / count as f32) * 0.42).clamp(3., 10.);
                    for i in 0..count {
                        let u_v = up_paint.get(i).copied().unwrap_or(0.);
                        let d_v = dn_paint.get(i).copied().unwrap_or(0.);
                        let tx = i as f32 / (count - 1) as f32;
                        let cx_x = bx + pad_l + tx * pw;

                        let uh = ((u_v / y_max).clamp(0., 1.)) * ph;
                        if uh > 1.5 {
                            window.paint_quad(
                                PaintQuad::new(Bounds::new(
                                    point(px(cx_x - bar_w * 0.5), px(by + pad_top + ph - uh)),
                                    size(px(bar_w), px(uh)),
                                ))
                                .corner_radii(px(2.))
                                .background(with_alpha(up_col, if is_dark { 0.13 } else { 0.10 })),
                            );
                        }
                        let dh = ((d_v / y_max).clamp(0., 1.)) * ph;
                        if dh > 1.5 {
                            window.paint_quad(
                                PaintQuad::new(Bounds::new(
                                    point(px(cx_x - bar_w * 0.5), px(by + pad_top + ph - dh)),
                                    size(px(bar_w), px(dh)),
                                ))
                                .corner_radii(px(2.))
                                .background(with_alpha(dn_col, if is_dark { 0.11 } else { 0.08 })),
                            );
                        }
                    }
                }

                // 4. Dashed average throughput baseline
                if avg_single > 2. {
                    let ay = by + pad_top + (1. - (avg_single / y_max).clamp(0., 1.)) * ph;
                    let mut dash = PathBuilder::stroke(px(1.1));
                    dash = dash.dash_array(&[px(5.), px(4.)]);
                    dash.move_to(point(px(bx), px(ay)));
                    dash.line_to(point(px(bx + bw), px(ay)));
                    if let Ok(path) = dash.build() {
                        window.paint_path(path, avg_col);
                    }
                }

                // Helper to paint cubic spline + area wash + glowing live head dot
                let paint_stream = |vals: &[f32], col: Hsla, window: &mut Window| {
                    if vals.len() < 2 {
                        return;
                    }
                    let n = vals.len();
                    let pts: Vec<(f32, f32)> = vals
                        .iter()
                        .enumerate()
                        .map(|(i, &v)| {
                            let tx = i as f32 / (n - 1) as f32;
                            let ty = (v / y_max).clamp(0., 1.);
                            (bx + pad_l + tx * pw, by + pad_top + (1. - ty) * ph)
                        })
                        .collect();

                    let mut fill = PathBuilder::fill();
                    fill.move_to(point(px(pts[0].0), px(by + pad_top + ph)));
                    fill.line_to(point(px(pts[0].0), px(pts[0].1)));
                    for w in pts.windows(2) {
                        let mx = (w[0].0 + w[1].0) * 0.5;
                        fill.cubic_bezier_to(
                            point(px(w[1].0), px(w[1].1)),
                            point(px(mx), px(w[0].1)),
                            point(px(mx), px(w[1].1)),
                        );
                    }
                    let last = *pts.last().unwrap();
                    fill.line_to(point(px(last.0), px(by + pad_top + ph)));
                    fill.close();
                    if let Ok(path) = fill.build() {
                        window.paint_path(
                            path,
                            with_alpha(col, if is_dark { 0.14 } else { 0.10 }),
                        );
                    }

                    let mut stroke = PathBuilder::stroke(px(2.2));
                    stroke.move_to(point(px(pts[0].0), px(pts[0].1)));
                    for w in pts.windows(2) {
                        let mx = (w[0].0 + w[1].0) * 0.5;
                        stroke.cubic_bezier_to(
                            point(px(w[1].0), px(w[1].1)),
                            point(px(mx), px(w[0].1)),
                            point(px(mx), px(w[1].1)),
                        );
                    }
                    if let Ok(path) = stroke.build() {
                        window.paint_path(path, col);
                    }

                    // Glowing live leading-edge marker
                    let live_v = *vals.last().unwrap_or(&0.);
                    if live_v > 1. {
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(last.0 - 9.), px(last.1 - 9.)),
                                size(px(18.), px(18.)),
                            ))
                            .corner_radii(px(9.))
                            .background(with_alpha(col, 0.22)),
                        );
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(last.0 - 4.5), px(last.1 - 4.5)),
                                size(px(9.), px(9.)),
                            ))
                            .corner_radii(px(4.5))
                            .background(bg_ring)
                            .border_widths(px(2.2))
                            .border_color(col),
                        );
                        window.paint_quad(
                            PaintQuad::new(Bounds::new(
                                point(px(last.0 - 1.5), px(last.1 - 1.5)),
                                size(px(3.), px(3.)),
                            ))
                            .corner_radii(px(1.5))
                            .background(white_core),
                        );
                    }
                };

                paint_stream(&dn_paint, dn_col, window);
                paint_stream(&up_paint, up_col, window);
            },
        )
        .size_full();

        let y_ticks = [y_max, y_max * 0.667, y_max * 0.333, 0.0];

        div()
            .flex()
            .flex_col()
            .w_full()
            .child(
                div()
                    .flex()
                    .w_full()
                    .h(self.height)
                    .child(
                        div()
                            .relative()
                            .flex_1()
                            .h_full()
                            .rounded(theme.radii.md)
                            .bg(with_alpha(theme.bg_inset, 0.72))
                            .border_1()
                            .border_color(theme.border_subtle)
                            .overflow_hidden()
                            .child(plot)
                            .child({
                                let n = up.len().max(dn.len()).max(2);
                                div().absolute().inset_0().flex().children((0..n).map(|i| {
                                    let u_v = up.get(i).copied().unwrap_or(0.);
                                    let d_v = dn.get(i).copied().unwrap_or(0.);
                                    let secs_ago = ((n - 1 - i) as f32 * (15.0 / (n - 1) as f32)).round() as i32;
                                    let t_hdr = if secs_ago == 0 {
                                        SharedString::from("Live sample")
                                    } else {
                                        SharedString::from(format!("-{secs_ago}s ago"))
                                    };
                                    div()
                                        .id(("ttc-bin", i))
                                        .flex_1()
                                        .h_full()
                                        .hover(|st| {
                                            st.bg(with_alpha(
                                                theme.accent,
                                                if theme.is_dark { 0.06 } else { 0.04 },
                                            ))
                                        })
                                        .tooltip_show_delay(CHART_HOVER_DELAY)
                                        .tooltip(Tooltip::chart(
                                            t_hdr,
                                            vec![
                                                TooltipMetric::new("Upload", format!("{u_v:.1} MB/s"), Some(up_col)),
                                                TooltipMetric::new("Download", format!("{d_v:.1} MB/s"), Some(dn_col)),
                                                TooltipMetric::new("Combined", format!("{:.1} MB/s", u_v + d_v), None),
                                            ],
                                            Some(format!("Window avg {avg_single:.0} MB/s").into()),
                                        ))
                                }))
                            })
                            .when(avg_single > 2., |d| {
                                let top_px = ((1. - (avg_single / y_max).clamp(0., 1.))
                                    * (f32::from(self.height) - 20.)
                                    - 4.)
                                .max(4.);
                                d.child(
                                    div()
                                        .absolute()
                                        .left(px(10.))
                                        .top(px(top_px))
                                        .px(px(6.))
                                        .py(px(1.))
                                        .rounded(px(4.))
                                        .bg(with_alpha(theme.bg_surface, 0.88))
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.))
                                        .text_color(theme.warning)
                                        .child(format!("avg {avg_single:.0} MB/s")),
                                )
                            }),
                    )
                    .child(
                        div()
                            .w(px(54.))
                            .h_full()
                            .flex()
                            .flex_col()
                            .justify_between()
                            .py(px(6.))
                            .pl(px(8.))
                            .items_start()
                            .children(y_ticks.into_iter().map(|v| {
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(10.5))
                                    .text_color(theme.text_muted)
                                    .child(format!("{v:.0}"))
                            })),
                    ),
            )
            .child(
                div()
                    .flex()
                    .items_center()
                    .justify_between()
                    .pr(px(56.))
                    .pt(px(5.))
                    .font_family(theme.font_mono)
                    .text_size(px(10.5))
                    .text_color(theme.text_muted)
                    .child("-15s")
                    .child("-10s")
                    .child("-5s")
                    .child(div().text_color(theme.accent).child("live · MB/s")),
            )
    }
}
