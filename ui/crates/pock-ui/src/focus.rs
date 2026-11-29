use gpui::{App, FocusHandle, KeyBinding, Window};
use gpui_ce_elements::editable_text::actions as edit;

pub mod pock_nav {
    gpui::actions!(
        pock_nav,
        [
            /// Toggle the ⌘K / Ctrl+K command center.
            OpenCommandPalette,
            /// Cycle focus or selection forward (Tab).
            FocusNext,
            /// Cycle focus or selection backward (Shift+Tab).
            FocusPrev,
            /// Move selection upward (ArrowUp).
            NavUp,
            /// Move selection downward (ArrowDown).
            NavDown,
            /// Navigate left / parent folder / previous tab (ArrowLeft).
            NavLeft,
            /// Navigate right / enter folder / next tab (ArrowRight).
            NavRight,
            /// Confirm active form, command, menu item, or selected row (Enter).
            Confirm,
            /// Dismiss active overlay, blur active input to root, or clear selection (Escape).
            Cancel,
            /// Go up to parent directory when not editing text (Backspace).
            NavigateBack,
        ]
    );
}

/// Register default `EditableText` bindings (in `EditableText` context) together
/// with global `pock_nav` keyboard navigation bindings (in root `None` context).
///
/// Because GPUI resolves keybindings by context depth first:
/// - Inside a text input, `Left`, `Right`, `Backspace` (and multiline `Enter`/`Tab`)
///   are handled by `EditableText` and stop propagation.
/// - Single-line `Tab` and `Enter` propagate from `EditableText` into `FocusNext` / `Confirm`.
/// - Outside any text input, all `pock_nav` actions fire directly and uniformly.
pub fn bind_default_nav_keys(cx: &mut App) {
    // Register global pock_nav shortcuts FIRST, guarding editing keys (left/right/backspace)
    // with `!EditableText` so they never hijack text editing in ⌘K, search, modals, or settings.
    cx.bind_keys([
        KeyBinding::new("cmd-k", pock_nav::OpenCommandPalette, None),
        KeyBinding::new("ctrl-k", pock_nav::OpenCommandPalette, None),
        KeyBinding::new("tab", pock_nav::FocusNext, None),
        KeyBinding::new("shift-tab", pock_nav::FocusPrev, None),
        KeyBinding::new("up", pock_nav::NavUp, None),
        KeyBinding::new("down", pock_nav::NavDown, None),
        KeyBinding::new("left", pock_nav::NavLeft, Some("!EditableText")),
        KeyBinding::new("right", pock_nav::NavRight, Some("!EditableText")),
        KeyBinding::new("enter", pock_nav::Confirm, None),
        KeyBinding::new("escape", pock_nav::Cancel, None),
        KeyBinding::new("backspace", pock_nav::NavigateBack, Some("!EditableText")),
    ]);
    // Register EditableText bindings AFTER pock_nav so GPUI's reverse-order lookup gives
    // EditableText highest priority for Backspace, Left/Right, Delete, Copy/Paste, Select All.
    cx.bind_keys(edit::default_bindings().as_keybindings(Some(edit::DEFAULT_INPUT_CONTEXT)));
}

/// Tracks deferred focus requests across frame boundaries so newly mounted
/// overlays, modals, and forms never lose focus to root focus-reclamation on
/// the frame before their element enters GPUI's rendered dispatch tree.
#[derive(Clone, Debug, Default)]
pub struct FocusGuard {
    pending: Option<FocusHandle>,
}

impl FocusGuard {
    /// Queue a focus handle to be focused on the next render frame (usable from
    /// async tasks or callbacks that do not hold `&mut Window`).
    pub fn request(&mut self, handle: FocusHandle) {
        self.pending = Some(handle);
    }

    /// Focus `handle` immediately AND protect it across the upcoming render frame
    /// while the newly mounted subtree enters GPUI's dispatch tree.
    pub fn request_now(&mut self, handle: FocusHandle, window: &mut Window, cx: &mut App) {
        window.focus(&handle, cx);
        self.pending = Some(handle);
    }

    /// Call once per frame inside `Render::render` for the active root container.
    /// Applies any pending focus target, or reclaims focus to `root` whenever an
    /// unmounted view leaves focus in limbo.
    pub fn sync(&mut self, root: &FocusHandle, window: &mut Window, cx: &mut App) {
        if let Some(target) = self.pending.take() {
            window.focus(&target, cx);
            return;
        }
        if !root.contains_focused(window, cx) {
            window.focus(root, cx);
        }
    }
}

/// Ordered keyboard focus ring for forms, modals, drawers, and overlays.
/// Supports forward (`Tab`) and reverse (`Shift+Tab`) wrap-around cycling while
/// keeping focus trapped within the active scope.
#[derive(Clone, Debug, Default)]
pub struct FocusRing {
    handles: Vec<FocusHandle>,
}

impl FocusRing {
    pub fn new(handles: impl Into<Vec<FocusHandle>>) -> Self {
        Self {
            handles: handles.into(),
        }
    }

    pub fn is_empty(&self) -> bool {
        self.handles.is_empty()
    }

    /// Returns the index of whichever handle currently has focus, if any.
    pub fn focused_index(&self, window: &Window) -> Option<usize> {
        self.handles.iter().position(|h| h.is_focused(window))
    }

    /// Focus the first handle in the ring.
    pub fn focus_first(&self, window: &mut Window, cx: &mut App) -> bool {
        if let Some(first) = self.handles.first() {
            window.focus(first, cx);
            true
        } else {
            false
        }
    }

    /// Cycle focus forward (`reverse = false`) or backward (`reverse = true`).
    /// If nothing in the ring is currently focused, focuses the first handle
    /// (or the last handle when `reverse = true`).
    pub fn cycle(&self, reverse: bool, window: &mut Window, cx: &mut App) -> bool {
        let len = self.handles.len();
        if len == 0 {
            return false;
        }
        let next = match self.focused_index(window) {
            Some(idx) => cycle_index(idx, len, reverse),
            None => {
                if reverse {
                    len - 1
                } else {
                    0
                }
            }
        };
        window.focus(&self.handles[next], cx);
        true
    }
}

/// Wrap-around index stepping for command palettes, menus, and list navigators.
pub fn cycle_index(current: usize, len: usize, reverse: bool) -> usize {
    if len == 0 {
        return 0;
    }
    if reverse {
        if current == 0 {
            len - 1
        } else {
            current - 1
        }
    } else {
        (current + 1) % len
    }
}
