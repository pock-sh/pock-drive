use gpui::{App, Div, Styled, Window, px};
use web_time::Instant;

use crate::theme::ThemeExt;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Ease {
    Linear,
    OutCubic,
    OutQuint,
    InOutCubic,
    OutBack,
    Spring,
}

impl Ease {
    pub fn sample(self, t: f32) -> f32 {
        let t = t.clamp(0., 1.);
        match self {
            Self::Linear => t,
            Self::OutCubic => 1. - (1. - t).powi(3),
            Self::OutQuint => 1. - (1. - t).powi(5),
            Self::InOutCubic => {
                if t < 0.5 {
                    4. * t * t * t
                } else {
                    1. - (-2. * t + 2.).powi(3) / 2.
                }
            }
            Self::OutBack => {
                let c1 = 1.70158;
                let c3 = c1 + 1.;
                1. + c3 * (t - 1.).powi(3) + c1 * (t - 1.).powi(2)
            }
            Self::Spring => {
                if t >= 1. {
                    1.
                } else {
                    let decay = (-7.2 * t).exp();
                    let osc = (10.5 * t).cos();
                    1. - decay * osc
                }
            }
        }
    }
}

/// Smoothly animates a scalar value from `from` -> `to` using GPUI's frame clock.
#[derive(Clone, Copy, Debug)]
pub struct AnimatedFloat {
    pub from: f32,
    pub to: f32,
    pub duration_secs: f32,
    pub ease: Ease,
    started: Option<Instant>,
}

impl AnimatedFloat {
    pub fn settled(value: f32) -> Self {
        Self {
            from: value,
            to: value,
            duration_secs: 0.22,
            ease: Ease::OutCubic,
            started: None,
        }
    }

    pub fn with_config(value: f32, duration_secs: f32, ease: Ease) -> Self {
        Self {
            from: value,
            to: value,
            duration_secs,
            ease,
            started: None,
        }
    }

    pub fn target(&self) -> f32 {
        self.to
    }

    pub fn set_target(&mut self, next: f32, cx: &App) {
        if (self.to - next).abs() < 0.0001 {
            return;
        }
        let current = self.value(cx);
        let scale = motion_scale(cx);
        if scale <= 0.001 {
            self.from = next;
            self.to = next;
            self.started = None;
            return;
        }
        self.from = current;
        self.to = next;
        self.started = Some(cx.background_executor().now());
    }

    pub fn snap(&mut self, value: f32) {
        self.from = value;
        self.to = value;
        self.started = None;
    }

    pub fn is_animating(&self, cx: &App) -> bool {
        let Some(started) = self.started else {
            return false;
        };
        let dur = (self.duration_secs * motion_scale(cx)).max(0.001);
        cx.background_executor()
            .now()
            .duration_since(started)
            .as_secs_f32()
            < dur
    }

    pub fn value(&self, cx: &App) -> f32 {
        let Some(started) = self.started else {
            return self.to;
        };
        let dur = (self.duration_secs * motion_scale(cx)).max(0.001);
        let elapsed = cx
            .background_executor()
            .now()
            .duration_since(started)
            .as_secs_f32();
        let raw = (elapsed / dur).clamp(0., 1.);
        if raw >= 1. {
            return self.to;
        }
        self.from + (self.to - self.from) * self.ease.sample(raw)
    }

    /// Sample and automatically request the next animation frame if still in motion.
    /// Must only be called during `Render::render`.
    pub fn sample(&mut self, window: &mut Window, cx: &App) -> f32 {
        let v = self.value(cx);
        if self.is_animating(cx) {
            window.request_animation_frame();
        } else {
            self.from = self.to;
            self.started = None;
        }
        v
    }
}

/// Directional view transition types for folder drill-down, back navigation,
/// layout mode switches (List/Grid/Columns), and section changes.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum TransitionKind {
    Forward,
    Back,
    CrossLayout,
    Section,
    ModalPop,
}

/// Reusable GPU-composited view transition state machine.
#[derive(Clone, Copy, Debug)]
pub struct ViewTransition {
    kind: TransitionKind,
    progress: AnimatedFloat,
}

impl ViewTransition {
    pub fn settled() -> Self {
        Self {
            kind: TransitionKind::Section,
            progress: AnimatedFloat::with_config(1., 0.22, Ease::OutQuint),
        }
    }

    /// Trigger a directional transition (safe to call from event listeners — call `cx.notify()`).
    pub fn trigger(&mut self, kind: TransitionKind, cx: &App) {
        self.kind = kind;
        let (dur, ease) = match kind {
            TransitionKind::Forward | TransitionKind::Back => (0.24, Ease::OutQuint),
            TransitionKind::CrossLayout => (0.20, Ease::OutCubic),
            TransitionKind::Section => (0.20, Ease::OutQuint),
            TransitionKind::ModalPop => (0.22, Ease::OutQuint),
        };
        self.progress = AnimatedFloat::with_config(0., dur, ease);
        self.progress.set_target(1., cx);
    }

    /// Apply this transition's spatial offset + opacity curve to a GPUI `Div` during `render`.
    pub fn apply(&mut self, el: Div, window: &mut Window, cx: &App) -> Div {
        let p = self.progress.sample(window, cx);
        if p >= 0.999 {
            return el;
        }
        let rem = 1. - p;
        let (dx, dy, min_op) = match self.kind {
            TransitionKind::Forward => (26., 0., 0.15),
            TransitionKind::Back => (-24., 0., 0.15),
            TransitionKind::CrossLayout => (0., 10., 0.25),
            TransitionKind::Section => (0., 12., 0.20),
            TransitionKind::ModalPop => (0., 16., 0.0),
        };
        let op = min_op + (1. - min_op) * p;
        el.relative()
            .left(px(dx * rem))
            .top(px(dy * rem))
            .opacity(op)
    }
}

pub fn loop_phase(period_secs: f32, origin: Instant, cx: &App) -> f32 {
    if motion_scale(cx) <= 0.001 {
        return 0.5;
    }
    let elapsed = cx
        .background_executor()
        .now()
        .duration_since(origin)
        .as_secs_f32();
    (elapsed / period_secs.max(0.1)).fract()
}

pub fn pulse_wave(period_secs: f32, origin: Instant, cx: &App) -> f32 {
    let phase = loop_phase(period_secs, origin, cx);
    0.5 - 0.5 * (phase * std::f32::consts::TAU).cos()
}

pub fn motion_scale(cx: &App) -> f32 {
    if cx.reduce_motion() || system_reduces_motion() {
        return 0.;
    }
    cx.theme().motion_scale
}

#[cfg(target_os = "macos")]
pub fn system_reduces_motion() -> bool {
    objc2_app_kit::NSWorkspace::sharedWorkspace().accessibilityDisplayShouldReduceMotion()
}

#[cfg(target_family = "wasm")]
pub fn system_reduces_motion() -> bool {
    web_sys::window()
        .and_then(|window| {
            window
                .match_media("(prefers-reduced-motion: reduce)")
                .ok()
                .flatten()
        })
        .is_some_and(|query| query.matches())
}

#[cfg(not(any(target_os = "macos", target_family = "wasm")))]
pub fn system_reduces_motion() -> bool {
    false
}
