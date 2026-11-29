mod sections;

use gpui::{prelude::*, *};
use gpui_ce_elements::editable_text::{EditableTextState, StringStorage, TextChanged, actions as edit};
use pock_ui::*;
use sections::{
    Section,
    folders::{FolderNode, sample_tree},
};
use web_time::Instant;

// Global keyboard navigation actions live in `pock_ui::pock_nav`.

#[derive(Clone)]
pub enum ContextTarget {
    Overview(usize),
    Tree(SharedString),
}

#[derive(Clone)]
enum PaletteAction {
    OpenSection(Section),
    OpenFolder(Option<SharedString>),
    InspectTree(SharedString),
    ApplyPreset(ThemePreset, usize),
    ApplyAccent(AccentPreset),
    OpenShareModal,
    TriggerUpload,
    ToggleGraphFlow,
    SetFolderMode(usize),
}

pub struct ToastItem {
    pub id: u64,
    pub title: SharedString,
    pub body: SharedString,
    pub tone: Tone,
    pub enter: AnimatedFloat,
}

#[derive(Clone)]
pub struct UploadJob {
    pub id: u64,
    pub name: SharedString,
    pub destination: SharedString,
    pub kind: FileKind,
    pub direction: TransferDirection,
    pub size_mb: f32,
    pub progress: f32,
    pub speed_mbps: f32,
    pub needs_rosetta: bool,
    pub status: TransferStatus,
    pub speed_history: Vec<f32>,
}

pub struct Showcase {
    pub origin: Instant,
    pub section: Section,
    pub section_transition: ViewTransition,
    pub nav_indicator_anim: AnimatedFloat,
    pub scroll: ScrollHandle,
    pub focus: FocusHandle,
    pub focus_guard: FocusGuard,

    // Inputs
    pub search_input: Entity<EditableTextState>,
    pub brand_input: Entity<EditableTextState>,
    pub folder_input: Entity<EditableTextState>,
    pub palette_input: Entity<EditableTextState>,

    // Theme bar & Studio gliding controls
    pub preset_seg_anim: AnimatedFloat,
    pub radius_seg_anim: AnimatedFloat,
    pub density_seg_anim: AnimatedFloat,
    pub motion_seg_anim: AnimatedFloat,
    pub curve_cubic: AnimatedFloat,
    pub curve_quint: AnimatedFloat,
    pub curve_spring: AnimatedFloat,

    // Overview Drive state
    pub path_crumbs: Vec<String>,
    pub items: Vec<DriveItemMeta>,
    pub selected_item: Option<usize>,
    pub view_mode: usize,
    pub view_mode_anim: AnimatedFloat,
    pub drive_tab: usize,
    pub drive_tab_anim: AnimatedFloat,
    pub upload_progress: AnimatedFloat,

    // Folders & Files section state
    pub tree: Vec<FolderNode>,
    pub folder_cwd: Option<SharedString>,
    pub selected_tree_id: Option<SharedString>,
    pub folder_mode: usize,
    pub folder_mode_anim: AnimatedFloat,
    pub folder_transition: ViewTransition,
    pub miller_scroll: ScrollHandle,
    pub next_folder_num: usize,

    // Charts & Uploads section state
    pub charts_tab: usize,
    pub charts_tab_anim: AnimatedFloat,
    pub charts_transition: ViewTransition,
    pub chart_range: usize,
    pub chart_range_anim: AnimatedFloat,
    pub chart_point: usize,
    pub bar_selected: Option<usize>,
    pub donut_selected: Option<usize>,
    pub uploads: Vec<UploadJob>,
    pub next_upload_id: u64,
    pub last_upload_tick: Instant,
    pub last_spark_push: Instant,
    pub throughput_history: Vec<f32>,
    pub upload_history: Vec<f32>,
    pub download_history: Vec<f32>,
    pub dropzone_drag_active: bool,
    pub transfer_dock_anim: AnimatedFloat,
    pub dock_expanded: bool,
    pub dock_expand_anim: AnimatedFloat,
    pub dock_dismissed: bool,

    // Dependency Graph section state
    pub graph_selected: Option<usize>,
    pub graph_filter: usize,
    pub graph_filter_anim: AnimatedFloat,
    pub graph_layout: usize,
    pub graph_layout_anim: AnimatedFloat,
    pub graph_transition: ViewTransition,
    pub graph_flow: bool,

    // Controls state
    pub demo_loading: bool,
    pub skeleton_animating: bool,
    pub toolbar_mode: usize,
    pub switch_sync: AnimatedFloat,
    pub switch_rosetta: AnimatedFloat,
    pub switch_webhooks: AnimatedFloat,
    pub zoom_slider: AnimatedFloat,
    pub check_a: CheckState,
    pub check_b: CheckState,
    pub ctrl_seg: usize,
    pub ctrl_seg_anim: AnimatedFloat,
    pub ctrl_tab: usize,
    pub ctrl_tab_anim: AnimatedFloat,
    pub db_choice: usize,
    pub demo_tags: Vec<String>,

    // Overlays, Command Palette, Context Menu & Toasts
    pub palette_open: bool,
    pub palette_anim: AnimatedFloat,
    pub palette_selected: usize,
    pub context_menu: Option<(Point<Pixels>, ContextTarget)>,
    pub context_anim: AnimatedFloat,
    pub modal_open: bool,
    pub modal_anim: AnimatedFloat,
    pub drawer_open: bool,
    pub drawer_anim: AnimatedFloat,
    pub drawer_item: Option<DriveItemMeta>,
    pub menu_open: bool,
    pub menu_anim: AnimatedFloat,
    pub menu_pinned: bool,
    pub toasts: Vec<ToastItem>,
    pub next_toast_id: u64,
}

impl Showcase {
    pub fn new(window: &mut Window, cx: &mut Context<Self>) -> Self {
        let focus = cx.focus_handle();
        window.focus(&focus, cx);

        let search_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let brand_input = cx.new(|cx| {
            let mut st = EditableTextState::new(StringStorage::default(), cx);
            st.emplace("pock", cx);
            st
        });
        let folder_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));
        let palette_input = cx.new(|cx| EditableTextState::new(StringStorage::default(), cx));

        cx.subscribe(&search_input, |_, _, _: &TextChanged, cx| cx.notify())
            .detach();
        cx.subscribe(&folder_input, |_, _, _: &TextChanged, cx| cx.notify())
            .detach();
        cx.subscribe(&palette_input, |this, _, _: &TextChanged, cx| {
            this.palette_selected = 0;
            cx.notify();
        })
        .detach();
        cx.subscribe(&brand_input, |_, entity, _: &TextChanged, cx| {
            let raw = entity.read(cx).as_str().trim().to_string();
            let mut next = cx.theme().config.clone();
            next.brand_name = if raw.is_empty() { "pock".into() } else { raw };
            cx.set_theme_config(next);
            cx.notify();
        })
        .detach();

        let sf = search_input.focus_handle(cx);
        let bf = brand_input.focus_handle(cx);
        let ff = folder_input.focus_handle(cx);
        let pf = palette_input.focus_handle(cx);
        for fh in [sf, bf, ff, pf] {
            cx.on_focus(&fh, window, |_, _, cx| cx.notify()).detach();
            cx.on_blur(&fh, window, |_, _, cx| cx.notify()).detach();
        }

        let origin = cx.background_executor().now();
        let mut s = Self {
            origin,
            section: Section::Overview,
            section_transition: ViewTransition::settled(),
            nav_indicator_anim: AnimatedFloat::with_config(0., 0.20, Ease::OutQuint),
            scroll: ScrollHandle::new(),
            focus,
            focus_guard: FocusGuard::default(),
            search_input,
            brand_input,
            folder_input,
            palette_input,
            preset_seg_anim: AnimatedFloat::with_config(0., 0.20, Ease::OutQuint),
            radius_seg_anim: AnimatedFloat::with_config(1., 0.20, Ease::OutQuint),
            density_seg_anim: AnimatedFloat::with_config(1., 0.20, Ease::OutQuint),
            motion_seg_anim: AnimatedFloat::with_config(0., 0.20, Ease::OutQuint),
            curve_cubic: AnimatedFloat::with_config(1., 0.55, Ease::OutCubic),
            curve_quint: AnimatedFloat::with_config(1., 0.55, Ease::OutQuint),
            curve_spring: AnimatedFloat::with_config(1., 0.65, Ease::Spring),
            path_crumbs: vec!["Projects".into(), "Tower Alpha".into()],
            items: sample_drive_items(),
            selected_item: Some(1),
            view_mode: 0,
            view_mode_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            drive_tab: 0,
            drive_tab_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            upload_progress: AnimatedFloat::with_config(0.62, 0.26, Ease::OutCubic),
            tree: sample_tree(),
            folder_cwd: None,
            selected_tree_id: Some("f-projects".into()),
            folder_mode: 0,
            folder_mode_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            folder_transition: ViewTransition::settled(),
            miller_scroll: ScrollHandle::new(),
            next_folder_num: 1,
            charts_tab: 0,
            charts_tab_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            charts_transition: ViewTransition::settled(),
            chart_range: 0,
            chart_range_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            chart_point: 3,
            bar_selected: Some(3),
            donut_selected: None,
            uploads: sample_uploads(),
            next_upload_id: 100,
            last_upload_tick: origin,
            last_spark_push: origin,
            throughput_history: vec![
                58., 64., 72., 69., 84., 92., 88., 104., 96., 112., 108., 95., 102., 98., 116.,
                109.,
            ],
            upload_history: vec![
                48., 54., 62., 58., 74., 82., 78., 92., 86., 98., 94., 82., 88., 84., 96., 89.,
                76., 84., 91., 87.,
            ],
            download_history: vec![
                64., 72., 68., 84., 96., 92., 108., 114., 104., 98., 112., 118., 106., 114., 122.,
                110., 102., 108., 116., 112.,
            ],
            dropzone_drag_active: false,
            transfer_dock_anim: AnimatedFloat::with_config(1., 0.30, Ease::OutQuint),
            dock_expanded: false,
            dock_expand_anim: AnimatedFloat::with_config(0., 0.22, Ease::OutQuint),
            dock_dismissed: false,
            graph_selected: Some(1),
            graph_filter: 0,
            graph_filter_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            graph_layout: 0,
            graph_layout_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            graph_transition: ViewTransition::settled(),
            graph_flow: true,
            demo_loading: false,
            skeleton_animating: false,
            toolbar_mode: 0,
            switch_sync: AnimatedFloat::with_config(1., 0.19, Ease::Spring),
            switch_rosetta: AnimatedFloat::with_config(1., 0.19, Ease::Spring),
            switch_webhooks: AnimatedFloat::with_config(0., 0.19, Ease::Spring),
            zoom_slider: AnimatedFloat::with_config(0.5, 0.18, Ease::OutCubic),
            check_a: CheckState::Checked,
            check_b: CheckState::Indeterminate,
            ctrl_seg: 0,
            ctrl_seg_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            ctrl_tab: 0,
            ctrl_tab_anim: AnimatedFloat::with_config(0., 0.20, Ease::Spring),
            db_choice: 0,
            demo_tags: vec![],
            palette_open: false,
            palette_anim: AnimatedFloat::with_config(0., 0.18, Ease::OutQuint),
            palette_selected: 0,
            context_menu: None,
            context_anim: AnimatedFloat::with_config(0., 0.15, Ease::OutCubic),
            modal_open: false,
            modal_anim: AnimatedFloat::with_config(0., 0.19, Ease::OutQuint),
            drawer_open: false,
            drawer_anim: AnimatedFloat::with_config(0., 0.21, Ease::OutQuint),
            drawer_item: None,
            menu_open: false,
            menu_anim: AnimatedFloat::with_config(0., 0.16, Ease::OutCubic),
            menu_pinned: true,
            toasts: vec![],
            next_toast_id: 1,
        };
        s.reset_demo_tags();
        s
    }

    pub fn reset_demo_tags(&mut self) {
        self.demo_tags = vec![
            "project:tower-alpha".into(),
            "status:approved".into(),
            "format:usdz".into(),
            "archived".into(),
        ];
    }

    pub fn replay_curves(&mut self, cx: &mut Context<Self>) {
        let next = if self.curve_cubic.target() > 0.5 { 0. } else { 1. };
        self.curve_cubic.set_target(next, cx);
        self.curve_quint.set_target(next, cx);
        self.curve_spring.set_target(next, cx);
        cx.notify();
    }

    pub fn apply_preset(&mut self, preset: ThemePreset, idx: usize, cx: &mut Context<Self>) {
        let mut next = cx.theme().config.clone();
        next.preset = preset;
        next.accent = preset.default_accent();
        cx.set_theme_config(next);
        self.preset_seg_anim.set_target(idx as f32, cx);
        cx.notify();
    }

    pub fn sync_transfer_dock(&mut self, cx: &mut Context<Self>) {
        let on_inline_uploads = self.section == Section::Graph && self.charts_tab == 1;
        let show_corner = !on_inline_uploads && !self.uploads.is_empty() && !self.dock_dismissed;
        self.transfer_dock_anim
            .set_target(if show_corner { 1. } else { 0. }, cx);
        if on_inline_uploads && self.dock_expanded {
            self.dock_expanded = false;
            self.dock_expand_anim.set_target(0., cx);
        }
    }

    pub fn set_charts_tab(&mut self, idx: usize, cx: &mut Context<Self>) {
        if self.charts_tab == idx {
            return;
        }
        self.charts_tab = idx;
        self.charts_tab_anim.set_target(idx as f32, cx);
        self.charts_transition
            .trigger(TransitionKind::CrossLayout, cx);
        self.sync_transfer_dock(cx);
        cx.notify();
    }

    pub fn set_section(&mut self, next: Section, cx: &mut Context<Self>) {
        if self.section == next {
            return;
        }
        let idx = Section::ALL.iter().position(|&s| s == next).unwrap_or(0);
        self.section = next;
        self.section_transition.trigger(TransitionKind::Section, cx);
        self.nav_indicator_anim.set_target(idx as f32, cx);
        self.scroll.set_offset(point(px(0.), px(0.)));
        self.context_menu = None;
        self.sync_transfer_dock(cx);
        cx.notify();
    }

    pub fn navigate_folder(
        &mut self,
        target: Option<SharedString>,
        kind: TransitionKind,
        cx: &mut Context<Self>,
    ) {
        if self.folder_cwd == target {
            return;
        }
        self.folder_cwd = target;
        self.folder_transition.trigger(kind, cx);
        self.context_menu = None;
        cx.notify();
    }

    pub fn folder_up(&mut self, cx: &mut Context<Self>) {
        let parent = self
            .folder_cwd
            .as_ref()
            .and_then(|id| self.tree.iter().find(|n| &n.id == id))
            .and_then(|n| n.parent.clone());
        self.navigate_folder(parent, TransitionKind::Back, cx);
    }

    pub fn create_demo_folder(&mut self, cx: &mut Context<Self>) {
        let cwd = self.folder_cwd.clone();
        self.create_folder_in(cwd, cx);
    }

    pub fn create_folder_in(
        &mut self,
        parent: Option<SharedString>,
        cx: &mut Context<Self>,
    ) {
        let n = self.next_folder_num;
        self.next_folder_num += 1;
        let id = SharedString::from(format!("f-new-{n}"));
        let name = SharedString::from(format!("Study Batch {n:02}"));
        self.tree.insert(
            0,
            FolderNode {
                id: id.clone(),
                parent,
                meta: DriveItemMeta {
                    id: id.clone(),
                    name: name.clone(),
                    kind: FileKind::Folder,
                    size: "0 items".into(),
                    updated: "Just now".into(),
                    tags: vec!["new".into()],
                    collaborators: vec!["Harrison B".into()],
                    starred: false,
                    locked: false,
                },
            },
        );
        self.selected_tree_id = Some(id);
        self.push_toast("Folder created", format!("Added \"{name}\""), Tone::Success, cx);
    }

    pub fn enqueue_demo_upload(&mut self, count: usize, cx: &mut Context<Self>) {
        let catalog: [(&str, &str, FileKind, f32, bool); 5] = [
            (
                "Tower_Alpha_Level08.rvt",
                "pock/drive/Projects/Tower Alpha/Schematics",
                FileKind::Model3D,
                348.0,
                true,
            ),
            (
                "West_Courtyard_Dusk.exr",
                "pock/drive/Projects/Tower Alpha/Renders/Lighting_v4",
                FileKind::Image,
                112.4,
                false,
            ),
            (
                "Flythrough_Master_60fps.mp4",
                "pock/drive/Projects/Tower Alpha/Renders",
                FileKind::Video,
                524.0,
                true,
            ),
            (
                "Structural_Loads_Rev6.pdf",
                "pock/drive/Projects/Tower Alpha/Schematics",
                FileKind::Document,
                24.8,
                false,
            ),
            (
                "Anodized_Carbon_PBR.usdz",
                "pock/drive/3D Library/Materials",
                FileKind::Model3D,
                96.2,
                true,
            ),
        ];
        for _ in 0..count {
            let id = self.next_upload_id;
            self.next_upload_id += 1;
            let (name, dest, kind, size_mb, rosetta) = catalog[(id as usize) % catalog.len()];
            self.uploads.insert(
                0,
                UploadJob {
                    id,
                    name: name.into(),
                    destination: dest.into(),
                    kind,
                    direction: TransferDirection::Upload,
                    size_mb,
                    progress: 0.04,
                    speed_mbps: 62.0 + ((id % 5) as f32) * 9.5,
                    needs_rosetta: rosetta,
                    status: TransferStatus::Uploading,
                    speed_history: vec![42., 58., 64., 72., 68., 76.],
                },
            );
        }
        self.dock_dismissed = false;
        self.last_upload_tick = cx.background_executor().now();
        self.sync_transfer_dock(cx);
        cx.notify();
    }

    pub fn enqueue_demo_download(
        &mut self,
        custom_name: Option<(SharedString, FileKind)>,
        cx: &mut Context<Self>,
    ) {
        let id = self.next_upload_id;
        self.next_upload_id += 1;
        let (name, kind, size_mb) = if let Some((n, k)) = custom_name {
            (n, k, 184.0)
        } else {
            let catalog: [(&str, FileKind, f32); 3] = [
                ("Signed_BIM_Package.zip", FileKind::Other, 488.0),
                ("Tower_Alpha_Site.usdz", FileKind::Model3D, 184.2),
                ("Walkthrough_60fps.mp4", FileKind::Video, 318.0),
            ];
            let (n, k, sz) = catalog[(id as usize) % catalog.len()];
            (n.into(), k, sz)
        };
        self.uploads.insert(
            0,
            UploadJob {
                id,
                name,
                destination: "Local Downloads / pock-drive".into(),
                kind,
                direction: TransferDirection::Download,
                size_mb,
                progress: 0.05,
                speed_mbps: 112.0,
                needs_rosetta: false,
                status: TransferStatus::Uploading,
                speed_history: vec![68., 84., 96., 108., 102., 114.],
            },
        );
        self.dock_dismissed = false;
        self.last_upload_tick = cx.background_executor().now();
        self.sync_transfer_dock(cx);
        cx.notify();
    }

    pub fn tick_uploads(&mut self, cx: &mut Context<Self>) {
        let now = cx.background_executor().now();
        let dt = now
            .saturating_duration_since(self.last_upload_tick)
            .as_secs_f32()
            .min(0.12);
        self.last_upload_tick = now;
        if dt <= 0.0001 {
            return;
        }

        let t = self.origin.elapsed().as_secs_f32();
        let mut total_speed = 0.0_f32;
        let mut up_speed = 0.0_f32;
        let mut dn_speed = 0.0_f32;
        let push_sample = now
            .saturating_duration_since(self.last_spark_push)
            .as_secs_f32()
            >= 0.22;
        for (idx, job) in self.uploads.iter_mut().enumerate() {
            match job.status {
                TransferStatus::Uploading => {
                    let base = if job.direction == TransferDirection::Download {
                        104.0
                    } else {
                        80.0
                    };
                    let wave = ((t * 2.2 + idx as f32 * 1.7).sin() * 16.0)
                        + ((t * 0.9 + idx as f32 * 0.8).cos() * 9.0);
                    job.speed_mbps = (base + wave).clamp(26.0, 158.0);
                    total_speed += job.speed_mbps;
                    if job.direction == TransferDirection::Download {
                        dn_speed += job.speed_mbps;
                    } else {
                        up_speed += job.speed_mbps;
                    }
                    if push_sample {
                        job.speed_history.push(job.speed_mbps);
                        if job.speed_history.len() > 16 {
                            job.speed_history.remove(0);
                        }
                    }
                    let delta = (job.speed_mbps * dt * 0.45) / job.size_mb.max(1.0);
                    job.progress = (job.progress + delta).min(1.0);
                    if job.progress >= 1.0 {
                        if job.direction == TransferDirection::Download {
                            job.status = TransferStatus::Completed;
                            job.progress = 1.0;
                        } else {
                            job.status = TransferStatus::Hashing;
                            job.progress = 0.25;
                        }
                    }
                }
                TransferStatus::Hashing => {
                    job.progress = (job.progress + dt * 0.55).min(1.0);
                    if job.progress >= 1.0 {
                        if job.needs_rosetta {
                            job.status = TransferStatus::Converting;
                            job.progress = 0.12;
                        } else {
                            job.status = TransferStatus::Completed;
                            job.progress = 1.0;
                        }
                    }
                }
                TransferStatus::Converting => {
                    job.progress = (job.progress + dt * 0.34).min(1.0);
                    if job.progress >= 1.0 {
                        job.status = TransferStatus::Completed;
                        job.progress = 1.0;
                    }
                }
                _ => {}
            }
        }

        if push_sample {
            self.last_spark_push = now;
            self.throughput_history.push(total_speed.max(2.0));
            if self.throughput_history.len() > 30 {
                self.throughput_history.remove(0);
            }
            self.upload_history.push(up_speed);
            if self.upload_history.len() > 30 {
                self.upload_history.remove(0);
            }
            self.download_history.push(dn_speed);
            if self.download_history.len() > 30 {
                self.download_history.remove(0);
            }
        }
    }

    pub fn toggle_tree_star(&mut self, id: &SharedString, cx: &mut Context<Self>) {
        if let Some(node) = self.tree.iter_mut().find(|n| &n.id == id) {
            node.meta.starred = !node.meta.starred;
        }
        cx.notify();
    }

    pub fn open_tree_drawer(&mut self, id: &SharedString, cx: &mut Context<Self>) {
        if let Some(node) = self.tree.iter().find(|n| &n.id == id) {
            self.drawer_item = Some(node.meta.clone());
            self.open_drawer(cx);
        }
    }

    pub fn open_context_menu(
        &mut self,
        pos: Point<Pixels>,
        target: ContextTarget,
        cx: &mut Context<Self>,
    ) {
        match &target {
            ContextTarget::Overview(i) => self.selected_item = Some(*i),
            ContextTarget::Tree(id) => self.selected_tree_id = Some(id.clone()),
        }
        self.context_menu = Some((pos, target));
        self.context_anim.snap(0.);
        self.context_anim.set_target(1., cx);
        cx.notify();
    }

    pub fn close_context_menu(&mut self, cx: &mut Context<Self>) {
        self.context_menu = None;
        self.context_anim.snap(0.);
        cx.notify();
    }

    pub fn open_palette(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.palette_open = true;
        self.palette_selected = 0;
        self.palette_input.update(cx, |st, cx| st.emplace("", cx));
        self.palette_anim.snap(0.);
        self.palette_anim.set_target(1., cx);
        let fh = self.palette_input.focus_handle(cx);
        self.focus_guard.request_now(fh, window, cx);
        cx.notify();
    }

    pub fn close_palette(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.palette_open = false;
        self.palette_anim.set_target(0., cx);
        self.focus_guard.request_now(self.focus.clone(), window, cx);
        cx.notify();
    }

    fn step_palette(&mut self, reverse: bool, window: &mut Window, cx: &mut Context<Self>) {
        let count = self.filtered_palette_entries(cx).len();
        if count > 0 {
            self.palette_selected = cycle_index(self.palette_selected, count, reverse);
        }
        let pfh = self.palette_input.focus_handle(cx);
        if !pfh.is_focused(window) {
            self.focus_guard.request_now(pfh, window, cx);
        }
        cx.notify();
    }

    fn filtered_palette_entries(&self, cx: &App) -> Vec<(CommandItem, PaletteAction)> {
        let q = self.palette_input.read(cx).as_str().trim().to_lowercase();
        let mut all: Vec<(CommandItem, PaletteAction)> = Vec::new();

        // Quick Actions
        all.push((
            CommandItem {
                id: "act-upload".into(),
                group: "Actions".into(),
                title: "Upload files to current folder".into(),
                subtitle: "disk · sha256".into(),
                icon: IconName::Upload,
                meta_chip: None,
                snippet: None,
                badge: None,
                shortcut: Some(vec!["⌘", "U"]),
            },
            PaletteAction::TriggerUpload,
        ));
        all.push((
            CommandItem {
                id: "act-share".into(),
                group: "Actions".into(),
                title: "Create public share link".into(),
                subtitle: "/api/v1/nodes/links".into(),
                icon: IconName::Share,
                meta_chip: None,
                snippet: None,
                badge: None,
                shortcut: Some(vec!["⌘", "L"]),
            },
            PaletteAction::OpenShareModal,
        ));
        all.push((
            CommandItem {
                id: "act-cols".into(),
                group: "Actions".into(),
                title: "Open Miller Columns browser".into(),
                subtitle: "folders · nested columns".into(),
                icon: IconName::Layers,
                meta_chip: None,
                snippet: None,
                badge: None,
                shortcut: None,
            },
            PaletteAction::SetFolderMode(2),
        ));
        all.push((
            CommandItem {
                id: "act-flow".into(),
                group: "Actions".into(),
                title: "Toggle dependency graph flow animation".into(),
                subtitle: "gpu bezier pulses".into(),
                icon: IconName::Sparkles,
                meta_chip: None,
                snippet: None,
                badge: None,
                shortcut: None,
            },
            PaletteAction::ToggleGraphFlow,
        ));

        // Navigation
        for &sec in Section::ALL {
            all.push((
                CommandItem {
                    id: SharedString::from(format!("sec-{}", sec.label())),
                    group: "Sections".into(),
                    title: sec.label().into(),
                    subtitle: "navigate".into(),
                    icon: sec.icon(),
                    meta_chip: None,
                snippet: None,
                badge: None,
                shortcut: None,
                },
                PaletteAction::OpenSection(sec),
            ));
        }

        // Files & Folders from live tree
        for node in &self.tree {
            let is_folder = node.meta.kind == FileKind::Folder;
            let action = if is_folder {
                PaletteAction::OpenFolder(Some(node.id.clone()))
            } else {
                PaletteAction::InspectTree(node.id.clone())
            };
            all.push((
                CommandItem {
                    id: node.id.clone(),
                    group: "Files and folders".into(),
                    title: node.meta.name.clone(),
                    subtitle: node.meta.size.clone(),
                    icon: node.meta.kind.icon(),
                    meta_chip: None,
                snippet: None,
                badge: None,
                shortcut: None,
                },
                action,
            ));
        }

        // Theme presets & accents
        for (pi, &preset) in ThemePreset::ALL.iter().enumerate() {
            all.push((
                CommandItem {
                    id: SharedString::from(format!("tp-{pi}")),
                    group: "Themes".into(),
                    title: format!("Switch theme to {}", preset.label()).into(),
                    subtitle: preset.tagline().into(),
                    icon: IconName::Palette,
                    meta_chip: None,
                snippet: None,
                badge: None,
                shortcut: None,
                },
                PaletteAction::ApplyPreset(preset, pi),
            ));
        }
        for &acc in AccentPreset::ALL {
            all.push((
                CommandItem {
                    id: SharedString::from(format!("ta-{}", acc.label())),
                    group: "Themes".into(),
                    title: format!("Accent: {}", acc.label()).into(),
                    subtitle: "chromatic token".into(),
                    icon: IconName::Sparkles,
                    meta_chip: None,
                snippet: None,
                badge: None,
                shortcut: None,
                },
                PaletteAction::ApplyAccent(acc),
            ));
        }

        if q.is_empty() {
            all.truncate(9);
            return all;
        }
        all.into_iter()
            .filter(|(item, _)| {
                item.title.to_lowercase().contains(&q)
                    || item.subtitle.to_lowercase().contains(&q)
                    || item.group.to_lowercase().contains(&q)
            })
            .take(9)
            .collect()
    }

    fn execute_palette_action(
        &mut self,
        action: PaletteAction,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.close_palette(window, cx);
        match action {
            PaletteAction::OpenSection(sec) => self.set_section(sec, cx),
            PaletteAction::OpenFolder(id) => {
                self.set_section(Section::Folders, cx);
                self.navigate_folder(id, TransitionKind::Forward, cx);
            }
            PaletteAction::InspectTree(id) => {
                self.set_section(Section::Folders, cx);
                self.selected_tree_id = Some(id.clone());
                self.open_tree_drawer(&id, cx);
            }
            PaletteAction::ApplyPreset(preset, idx) => self.apply_preset(preset, idx, cx),
            PaletteAction::ApplyAccent(acc) => {
                let mut next = cx.theme().config.clone();
                next.accent = acc;
                cx.set_theme_config(next);
                cx.notify();
            }
            PaletteAction::OpenShareModal => self.open_modal(cx),
            PaletteAction::TriggerUpload => {
                self.enqueue_demo_upload(1, cx);
                self.push_toast(
                    "Upload started",
                    "Streaming live in the corner transfer status dock.",
                    Tone::Success,
                    cx,
                );
            }
            PaletteAction::ToggleGraphFlow => {
                self.set_section(Section::Graph, cx);
                self.graph_flow = !self.graph_flow;
                cx.notify();
            }
            PaletteAction::SetFolderMode(mode) => {
                self.set_section(Section::Folders, cx);
                self.folder_mode = mode;
                self.folder_mode_anim.set_target(mode as f32, cx);
                self.folder_transition.trigger(TransitionKind::CrossLayout, cx);
                cx.notify();
            }
        }
    }

    pub fn bump_upload(&mut self, cx: &mut Context<Self>) {
        let cur = self.upload_progress.target();
        let next = if cur >= 0.99 { 0.18 } else { (cur + 0.15).min(1.0) };
        self.upload_progress.set_target(next, cx);
        cx.notify();
    }

    pub fn open_modal(&mut self, cx: &mut Context<Self>) {
        self.modal_open = true;
        self.modal_anim.set_target(1., cx);
        cx.notify();
    }

    pub fn close_modal(&mut self, cx: &mut Context<Self>) {
        self.modal_open = false;
        self.modal_anim.set_target(0., cx);
        cx.notify();
    }

    pub fn open_drawer(&mut self, cx: &mut Context<Self>) {
        self.drawer_open = true;
        self.drawer_anim.set_target(1., cx);
        cx.notify();
    }

    pub fn close_drawer(&mut self, cx: &mut Context<Self>) {
        self.drawer_open = false;
        self.drawer_anim.set_target(0., cx);
        cx.notify();
    }

    pub fn push_toast(
        &mut self,
        title: impl Into<SharedString>,
        body: impl Into<SharedString>,
        tone: Tone,
        cx: &mut Context<Self>,
    ) {
        let id = self.next_toast_id;
        self.next_toast_id += 1;
        let mut enter = AnimatedFloat::with_config(0., 0.21, Ease::OutCubic);
        enter.set_target(1., cx);
        self.toasts.push(ToastItem {
            id,
            title: title.into(),
            body: body.into(),
            tone,
            enter,
        });
        if self.toasts.len() > 4 {
            self.toasts.remove(0);
        }
        cx.notify();
    }

    pub fn dismiss_toast(&mut self, id: u64, cx: &mut Context<Self>) {
        self.toasts.retain(|t| t.id != id);
        cx.notify();
    }

    fn render_top_bar(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let cfg = theme.config.clone();
        let preset_idx = ThemePreset::ALL
            .iter()
            .position(|&p| p == cfg.preset)
            .unwrap_or(0);
        let preset_pos = self.preset_seg_anim.sample(window, cx);

        div()
            .flex()
            .items_center()
            .justify_between()
            .gap(px(12.))
            .h(px(56.))
            .px(px(22.))
            .flex_none()
            .bg(theme.bg_sidebar)
            .border_b_1()
            .border_color(theme.border_subtle)
            .child(
                SegmentedControl::new(
                    "top-preset-seg",
                    ThemePreset::ALL
                        .iter()
                        .map(|p| SegmentItem::new(p.label()))
                        .collect(),
                    preset_idx,
                    preset_pos,
                )
                .item_width(102.)
                .on_select(cx.listener(|this, &idx, _, cx| {
                    this.apply_preset(ThemePreset::ALL[idx], idx, cx);
                })),
            )
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(10.))
                    // ⌘K Toolbox trigger pill
                    .child(
                        div()
                            .id("open-cmd-k")
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .h(px(32.))
                            .px(px(11.))
                            .rounded(theme.radii.md)
                            .rounded_smoothing_ios()
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_default)
                            .cursor_pointer()
                            .hover(|s| s.border_color(theme.accent).bg(theme.bg_surface_hover))
                            .on_click(cx.listener(|this, _, w, cx| this.open_palette(w, cx)))
                            .child(icon(IconName::Search, 14., theme.text_muted))
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .text_color(theme.text_secondary)
                                    .child("Toolbox"),
                            )
                            .child(Kbd::chord(["⌘", "K"])),
                    )
                    // Accent swatch strip
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(5.))
                            .px(px(9.))
                            .py(px(6.))
                            .rounded(theme.radii.pill)
                            .bg(theme.bg_inset)
                            .border_1()
                            .border_color(theme.border_subtle)
                            .children(AccentPreset::ALL.iter().copied().enumerate().map(|(ai, acc)| {
                                let active = cfg.accent == acc;
                                div()
                                    .id(("sw-top", ai))
                                    .size(px(if active { 14. } else { 11.5 }))
                                    .rounded_full()
                                    .cursor_pointer()
                                    .bg(acc.swatch())
                                    .border_2()
                                    .border_color(if active {
                                        theme.text_primary
                                    } else {
                                        pock_ui::transparent()
                                    })
                                    .on_click(cx.listener(move |_, _, _, cx| {
                                        let mut next = cx.theme().config.clone();
                                        next.accent = acc;
                                        cx.set_theme_config(next);
                                        cx.notify();
                                    }))
                            })),
                    )
                    .child(
                        Button::new("top-share", "Share")
                            .variant(ButtonVariant::Soft)
                            .size(ButtonSize::Sm)
                            .leading_icon(IconName::Share)
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.open_modal(cx);
                            })),
                    ),
            )
    }

    fn render_sidebar(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let brand = theme.config.brand_name.clone();
        let scope = theme.config.brand_scope.clone();
        let nav_pos = self.nav_indicator_anim.sample(window, cx);
        let row_h = 36.0_f32;
        let row_gap = 2.0_f32;
        let bar_y = nav_pos * (row_h + row_gap) + 6.;

        div()
            .flex()
            .flex_col()
            .justify_between()
            .w(px(238.))
            .h_full()
            .flex_none()
            .bg(theme.bg_sidebar)
            .border_r_1()
            .border_color(theme.border_subtle)
            .p(px(16.))
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(22.))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(10.))
                            .px(px(4.))
                            .py(px(2.))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .justify_center()
                                    .size(px(30.))
                                    .rounded(theme.radii.sm)
                                    .rounded_smoothing_ios()
                                    .bg(theme.accent_surface)
                                    .border_1()
                                    .border_color(theme.accent_border)
                                    .child(icon(IconName::HardDrive, 16., theme.accent)),
                            )
                            .child(
                                div()
                                    .flex()
                                    .items_baseline()
                                    .gap(px(6.))
                                    .child(
                                        div()
                                            .text_size(px(17.))
                                            .font_weight(FontWeight::BOLD)
                                            .text_color(theme.text_primary)
                                            .child(brand),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(13.))
                                            .text_color(theme.border_strong)
                                            .child("/"),
                                    )
                                    .child(
                                        div()
                                            .font_family(theme.font_mono)
                                            .text_size(px(13.))
                                            .font_weight(FontWeight::MEDIUM)
                                            .text_color(theme.text_muted)
                                            .child(scope),
                                    ),
                            ),
                    )
                    .child(
                        div()
                            .relative()
                            .flex()
                            .flex_col()
                            .gap(px(row_gap))
                            .border_l_1()
                            .border_color(theme.border_subtle)
                            .pl(px(10.))
                            .child(
                                div()
                                    .absolute()
                                    .left(px(-1.5))
                                    .top(px(bar_y))
                                    .w(px(2.5))
                                    .h(px(24.))
                                    .rounded_full()
                                    .bg(theme.accent),
                            )
                            .children(Section::ALL.iter().copied().enumerate().map(|(si, sec)| {
                                let active = self.section == sec;
                                div()
                                    .id(("nav", si))
                                    .flex()
                                    .items_center()
                                    .gap(px(10.))
                                    .h(px(row_h))
                                    .px(px(10.))
                                    .rounded(theme.radii.sm)
                                    .cursor_pointer()
                                    .bg(if active {
                                        theme.accent_surface
                                    } else {
                                        pock_ui::transparent()
                                    })
                                    .text_size(theme.ty.body)
                                    .font_weight(if active {
                                        FontWeight::SEMIBOLD
                                    } else {
                                        FontWeight::MEDIUM
                                    })
                                    .text_color(if active {
                                        theme.accent
                                    } else {
                                        theme.text_secondary
                                    })
                                    .when(!active, |d| {
                                        d.hover(|s| {
                                            s.bg(theme.bg_surface_hover)
                                                .text_color(theme.text_primary)
                                        })
                                    })
                                    .on_click(cx.listener(move |this, _, _, cx| {
                                        this.set_section(sec, cx);
                                    }))
                                    .child(icon(
                                        sec.icon(),
                                        15.5,
                                        if active {
                                            theme.accent
                                        } else {
                                            theme.text_muted
                                        },
                                    ))
                                    .child(sec.label())
                            })),
                    ),
            )
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(4.))
                    .pt(px(14.))
                    .border_t_1()
                    .border_color(theme.border_subtle)
                    .child(
                        div()
                            .font_family(theme.font_mono)
                            .text_size(px(12.5))
                            .font_weight(FontWeight::MEDIUM)
                            .text_color(theme.text_primary)
                            .child("pock-ui · gpui-ce"),
                    )
                    .child(
                        div()
                            .text_size(theme.ty.sm)
                            .text_color(theme.text_muted)
                            .child("WebGPU shaders + native desktop."),
                    ),
            )
    }

    fn build_context_menu_entries(
        &self,
        target: ContextTarget,
        cx: &mut Context<Self>,
    ) -> Vec<MenuEntry> {
        let (name, is_folder, starred, locked) = match &target {
            ContextTarget::Overview(idx) => self
                .items
                .get(*idx)
                .map(|m| (m.name.clone(), m.kind == FileKind::Folder, m.starred, m.locked))
                .unwrap_or_else(|| ("Item".into(), false, false, false)),
            ContextTarget::Tree(id) => self
                .tree
                .iter()
                .find(|n| &n.id == id)
                .map(|n| (n.meta.name.clone(), n.meta.kind == FileKind::Folder, n.meta.starred, n.meta.locked))
                .unwrap_or_else(|| ("Item".into(), false, false, false)),
        };

        let t_open = target.clone();
        let t_star = target.clone();
        let t_seal = target.clone();
        let t_link = name.clone();
        let t_trash = target.clone();

        vec![
            MenuEntry::section(name.clone()),
            MenuEntry::item(
                "ctx-open",
                if is_folder { "Open folder" } else { "Quick inspect" },
                Some(if is_folder { IconName::Folder } else { IconName::Eye }),
                Some(vec!["Enter"]),
                cx.listener(move |this, _, _, cx| {
                    this.close_context_menu(cx);
                    match &t_open {
                        ContextTarget::Overview(i) => {
                            this.selected_item = Some(*i);
                            this.drawer_item = this.items.get(*i).cloned();
                            this.open_drawer(cx);
                        }
                        ContextTarget::Tree(id) => {
                            if is_folder {
                                this.navigate_folder(Some(id.clone()), TransitionKind::Forward, cx);
                            } else {
                                this.open_tree_drawer(id, cx);
                            }
                        }
                    }
                }),
            ),
            MenuEntry::item(
                "ctx-download",
                if is_folder { "Download as archive" } else { "Download file" },
                Some(IconName::Download),
                None,
                cx.listener({
                    let dl_name = name.clone();
                    let dl_kind = if is_folder { FileKind::Other } else { FileKind::Document };
                    move |this, _, _, cx| {
                        this.close_context_menu(cx);
                        let fname = if is_folder {
                            SharedString::from(format!("{dl_name}.zip"))
                        } else {
                            dl_name.clone()
                        };
                        this.enqueue_demo_download(Some((fname, dl_kind)), cx);
                    }
                }),
            ),
            MenuEntry::item(
                "ctx-link",
                "Copy public link",
                Some(IconName::Link),
                Some(vec!["⌘", "L"]),
                cx.listener(move |this, _, _, cx| {
                    this.close_context_menu(cx);
                    this.push_toast(
                        "Link copied",
                        format!("Signed link ready for \"{t_link}\""),
                        Tone::Success,
                        cx,
                    );
                }),
            ),
            MenuEntry::checkable(
                "ctx-star",
                if starred { "Starred" } else { "Add star" },
                starred,
                cx.listener(move |this, _, _, cx| {
                    this.close_context_menu(cx);
                    match &t_star {
                        ContextTarget::Overview(i) => {
                            if let Some(m) = this.items.get_mut(*i) {
                                m.starred = !m.starred;
                            }
                        }
                        ContextTarget::Tree(id) => this.toggle_tree_star(id, cx),
                    }
                    cx.notify();
                }),
            ),
            MenuEntry::checkable(
                "ctx-seal",
                if locked { "Sealed (read-only)" } else { "Seal item" },
                locked,
                cx.listener(move |this, _, _, cx| {
                    this.close_context_menu(cx);
                    match &t_seal {
                        ContextTarget::Overview(i) => {
                            if let Some(m) = this.items.get_mut(*i) {
                                m.locked = !m.locked;
                            }
                        }
                        ContextTarget::Tree(id) => {
                            if let Some(n) = this.tree.iter_mut().find(|n| &n.id == id) {
                                n.meta.locked = !n.meta.locked;
                            }
                        }
                    }
                    cx.notify();
                }),
            ),
            MenuEntry::separator(),
            MenuEntry::danger(
                "ctx-trash",
                "Move to trash",
                Some(IconName::Trash),
                Some(vec!["⌘", "Del"]),
                cx.listener(move |this, _, _, cx| {
                    this.close_context_menu(cx);
                    match &t_trash {
                        ContextTarget::Overview(i) => {
                            if *i < this.items.len() {
                                let gone = this.items.remove(*i);
                                this.selected_item = None;
                                this.push_toast(
                                    "Moved to trash",
                                    format!("\"{}\" recoverable for 30 days.", gone.name),
                                    Tone::Danger,
                                    cx,
                                );
                            }
                        }
                        ContextTarget::Tree(id) => {
                            if let Some(pos) = this.tree.iter().position(|n| &n.id == id) {
                                let gone = this.tree.remove(pos);
                                this.push_toast(
                                    "Moved to trash",
                                    format!("\"{}\" recoverable for 30 days.", gone.meta.name),
                                    Tone::Danger,
                                    cx,
                                );
                            }
                        }
                    }
                    cx.notify();
                }),
            ),
        ]
    }

    fn render_overlays_layer(&mut self, window: &mut Window, cx: &mut Context<Self>) -> Div {
        let theme = cx.theme().clone();
        let modal_p = self.modal_anim.sample(window, cx);
        let drawer_p = self.drawer_anim.sample(window, cx);
        let palette_p = self.palette_anim.sample(window, cx);
        let ctx_p = self.context_anim.sample(window, cx);
        let dock_p = self.transfer_dock_anim.sample(window, cx);
        let dock_exp_p = self.dock_expand_anim.sample(window, cx);

        let selected = self
            .drawer_item
            .clone()
            .or_else(|| self.selected_item.and_then(|i| self.items.get(i)).cloned())
            .or_else(|| self.items.first().cloned())
            .unwrap_or_else(|| sample_drive_items()[0].clone());

        let mut layer = div().absolute().inset_0();

        if self.drawer_open || drawer_p > 0.01 {
            let tint = selected.kind.tint(&theme);
            layer = layer.child(
                InspectorDrawer::new(selected.name.clone(), drawer_p)
                    .subtitle(format!("{} · Updated {}", selected.size, selected.updated))
                    .on_close(cx.listener(|this, _, _, cx| this.close_drawer(cx)))
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_center()
                            .h(px(150.))
                            .w_full()
                            .rounded(theme.radii.lg)
                            .rounded_smoothing_ios()
                            .bg(linear_gradient(
                                145.,
                                linear_color_stop(with_alpha(tint, if theme.is_dark { 0.18 } else { 0.12 }), 0.),
                                linear_color_stop(with_alpha(tint, 0.03), 1.),
                            )
                            .color_space(ColorSpace::Oklab))
                            .border_1()
                            .border_color(with_alpha(tint, 0.28))
                            .child(icon(selected.kind.icon(), 42., tint)),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(8.))
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_secondary)
                                    .child("Tags"),
                            )
                            .child(
                                div()
                                    .flex()
                                    .flex_wrap()
                                    .gap(px(6.))
                                    .children(selected.tags.iter().enumerate().map(|(i, t)| {
                                        TagChip::parse(("insp-tag", i), t.as_ref()).tone(if i == 0 {
                                            Tone::Accent
                                        } else {
                                            Tone::Neutral
                                        })
                                    })),
                            ),
                    )
                    .child(divider(cx))
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(8.))
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .font_weight(FontWeight::SEMIBOLD)
                                    .text_color(theme.text_secondary)
                                    .child("Collaborators"),
                            )
                            .child(
                                AvatarStack::new(selected.collaborators.clone())
                                    .size(AvatarSize::Md)
                                    .max_visible(5),
                            ),
                    )
                    .child(divider(cx))
                    .child(
                        div()
                            .flex()
                            .gap(px(8.))
                            .child(
                                Button::new("insp-dl", "Download")
                                    .variant(ButtonVariant::Primary)
                                    .leading_icon(IconName::Download)
                                    .full_width(true)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.close_drawer(cx);
                                        this.push_toast(
                                            "Download started",
                                            "Streaming signed Range response from disk.",
                                            Tone::Success,
                                            cx,
                                        );
                                    })),
                            )
                            .child(
                                Button::new("insp-share", "Share")
                                    .variant(ButtonVariant::Secondary)
                                    .leading_icon(IconName::Share)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.close_drawer(cx);
                                        this.open_modal(cx);
                                    })),
                            ),
                    ),
            );
        }

        if self.modal_open || modal_p > 0.01 {
            layer = layer.child(
                Modal::new("Share \"Tower_Alpha_Site.usdz\"", modal_p)
                    .subtitle("Create a signed public link or invite collaborators directly.")
                    .on_close(cx.listener(|this, _, _, cx| this.close_modal(cx)))
                    .child(
                        Banner::new("Public download link active")
                            .body("https://pock.local/s/8a9d2f4e · Expires in 7 days")
                            .tone(Tone::Accent),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_between()
                            .child(
                                div()
                                    .text_size(theme.ty.sm)
                                    .font_weight(FontWeight::MEDIUM)
                                    .text_color(theme.text_secondary)
                                    .child("Current access"),
                            )
                            .child(
                                AvatarStack::new(["Harrison B", "Maya Chen", "Liam Ross"])
                                    .size(AvatarSize::Sm),
                            ),
                    )
                    .footer(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .child(
                                Button::new("m-cancel", "Close")
                                    .variant(ButtonVariant::Ghost)
                                    .on_click(cx.listener(|this, _, _, cx| this.close_modal(cx))),
                            )
                            .child(
                                Button::new("m-copy-link", "Copy link")
                                    .variant(ButtonVariant::Primary)
                                    .leading_icon(IconName::Copy)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.close_modal(cx);
                                        this.push_toast(
                                            "Link copied",
                                            "Signed share URL copied to clipboard.",
                                            Tone::Success,
                                            cx,
                                        );
                                    })),
                            ),
                    ),
            );
        }

        // Cursor-anchored frosted right-click context menu
        if let Some((pos, target)) = self.context_menu.clone() {
            let entries = self.build_context_menu_entries(target, cx);
            layer = layer.child(
                ContextMenuOverlay::new(pos, entries, ctx_p)
                    .on_close(cx.listener(|this, _, _, cx| this.close_context_menu(cx))),
            );
        }

        // Frosted-glass ⌘K Command Palette
        if self.palette_open || palette_p > 0.01 {
            let matches = self.filtered_palette_entries(cx);
            let sel = self
                .palette_selected
                .min(matches.len().saturating_sub(1));
            let items: Vec<CommandItem> = matches.iter().map(|(c, _)| c.clone()).collect();
            let actions: Vec<PaletteAction> = matches.into_iter().map(|(_, a)| a).collect();
            layer = layer.child(
                CommandPalette::new(self.palette_input.downgrade(), items, Some(sel), palette_p)
                    .on_close(cx.listener(|this, _, w, cx| this.close_palette(w, cx)))
                    .on_select(cx.listener(move |this, &idx, w, cx| {
                        if let Some(act) = actions.get(idx).cloned() {
                            this.execute_palette_action(act, w, cx);
                        }
                    })),
            );
        }

        // Persistent Upload / Download Status Dock (morphs smoothly from inline page -> bottom-right corner)
        let show_dock = dock_p > 0.01 && !self.uploads.is_empty();
        if show_dock {
            let elapsed = self.origin.elapsed().as_secs_f32();
            let pulse = (elapsed * 0.72) % 1.0;
            let total_speed: f32 = self
                .uploads
                .iter()
                .filter(|u| u.status == TransferStatus::Uploading)
                .map(|u| u.speed_mbps)
                .sum();
            let total_mb: f32 = self.uploads.iter().map(|u| u.size_mb).sum::<f32>().max(0.01);
            let done_mb: f32 = self.uploads.iter().map(|u| u.size_mb * u.progress).sum();
            let overall = (done_mb / total_mb).clamp(0., 1.);
            let dock_items: Vec<DockTransferItem> = self
                .uploads
                .iter()
                .map(|u| {
                    let telem = match u.status {
                        TransferStatus::Uploading => format!("{:.0}% · {:.0} MB/s", u.progress * 100., u.speed_mbps),
                        TransferStatus::Hashing => "SHA-256".into(),
                        TransferStatus::Converting => "Rosetta".into(),
                        TransferStatus::Paused => format!("{:.0}% · paused", u.progress * 100.),
                        TransferStatus::Completed => "Done".into(),
                        TransferStatus::Failed => "Failed".into(),
                    };
                    DockTransferItem {
                        id: u.id,
                        name: u.name.clone(),
                        destination: u.destination.clone(),
                        kind: u.kind,
                        direction: u.direction,
                        status: u.status,
                        progress: u.progress,
                        telemetry: telem.into(),
                    }
                })
                .collect();

            layer = layer.child(
                TransferDock::new(dock_items, self.throughput_history.clone(), total_speed, overall)
                    .morph(dock_p)
                    .expanded(self.dock_expanded, dock_exp_p)
                    .pulse_phase(pulse)
                    .on_toggle_expand(cx.listener(|this, _, _, cx| {
                        this.dock_expanded = !this.dock_expanded;
                        this.dock_expand_anim
                            .set_target(if this.dock_expanded { 1. } else { 0. }, cx);
                        cx.notify();
                    }))
                    .on_open_page(cx.listener(|this, _, _, cx| {
                        this.charts_tab = 1;
                        this.charts_tab_anim.set_target(1., cx);
                        this.set_section(Section::Graph, cx);
                        this.sync_transfer_dock(cx);
                        cx.notify();
                    }))
                    .on_dismiss(cx.listener(|this, _, _, cx| {
                        this.dock_dismissed = true;
                        this.dock_expanded = false;
                        this.dock_expand_anim.set_target(0., cx);
                        this.sync_transfer_dock(cx);
                        cx.notify();
                    }))
                    .on_toggle_pause(cx.listener(|this, &uid, _, cx| {
                        if let Some(j) = this.uploads.iter_mut().find(|x| x.id == uid) {
                            j.status = match j.status {
                                TransferStatus::Uploading => TransferStatus::Paused,
                                TransferStatus::Paused => TransferStatus::Uploading,
                                other => other,
                            };
                            cx.notify();
                        }
                    }))
                    .on_retry(cx.listener(|this, &uid, _, cx| {
                        if let Some(j) = this.uploads.iter_mut().find(|x| x.id == uid) {
                            j.status = TransferStatus::Uploading;
                            j.progress = 0.08;
                            cx.notify();
                        }
                    }))
                    .on_cancel(cx.listener(|this, &uid, _, cx| {
                        this.uploads.retain(|x| x.id != uid);
                        this.sync_transfer_dock(cx);
                        cx.notify();
                    })),
            );
        }

        if !self.toasts.is_empty() {
            let mut toast_views = Vec::with_capacity(self.toasts.len());
            for t in &mut self.toasts {
                let p = t.enter.sample(window, cx);
                let tid = t.id;
                toast_views.push(
                    ToastCard::new(("toast", tid), t.title.clone())
                        .body(t.body.clone())
                        .tone(t.tone)
                        .enter_progress(p)
                        .on_dismiss(cx.listener(move |this, _, _, cx| {
                            this.dismiss_toast(tid, cx);
                        })),
                );
            }
            let toast_bottom = if show_dock {
                92.0 + dock_exp_p * 268.0
            } else {
                18.0
            };
            layer = layer.child(
                div()
                    .absolute()
                    .bottom(px(toast_bottom))
                    .right(px(18.))
                    .flex()
                    .flex_col()
                    .gap(px(8.))
                    .children(toast_views),
            );
        }

        layer
    }
}

impl Render for Showcase {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        self.focus_guard.sync(&self.focus, window, cx);
        let theme = cx.theme().clone();

        let has_active_uploads = self.uploads.iter().any(|u| {
            matches!(
                u.status,
                TransferStatus::Uploading | TransferStatus::Hashing | TransferStatus::Converting
            )
        });
        if has_active_uploads {
            self.tick_uploads(cx);
        }

        if motion_scale(cx) > 0.001
            && (has_active_uploads
                || (self.section == Section::Buttons && self.demo_loading)
                || (self.section == Section::Overlays && self.skeleton_animating)
                || (self.section == Section::Graph && self.charts_tab == 2 && self.graph_flow))
        {
            window.request_animation_frame();
        }

        let content = match self.section {
            Section::Overview => sections::overview::render(self, window, cx),
            Section::Folders => sections::folders::render(self, window, cx),
            Section::Graph => sections::charts::render(self, window, cx),
            Section::ThemeStudio => sections::theme_studio::render(self, window, cx),
            Section::Buttons => sections::primitives::render_buttons(self, window, cx),
            Section::Controls => sections::primitives::render_controls(self, window, cx),
            Section::DataDrive => sections::primitives::render_data_drive(self, window, cx),
            Section::Overlays => sections::primitives::render_overlays(self, window, cx),
        };

        let animated_content = self.section_transition.apply(
            div().max_w(px(1100.)).mx_auto().pb(px(64.)).child(content),
            window,
            cx,
        );

        let top_bar = self.render_top_bar(window, cx);
        let sidebar = self.render_sidebar(window, cx);
        let overlays = self.render_overlays_layer(window, cx);
        let has_overlay = self.modal_open
            || self.drawer_open
            || self.palette_open
            || self.context_menu.is_some()
            || self.modal_anim.value(cx) > 0.01
            || self.drawer_anim.value(cx) > 0.01
            || self.palette_anim.value(cx) > 0.01
            || (self.transfer_dock_anim.value(cx) > 0.01 && !self.uploads.is_empty())
            || !self.toasts.is_empty();

        div()
            .id("showcase-root")
            .key_context(if self.palette_open {
                "Showcase Palette"
            } else {
                "Showcase"
            })
            .track_focus(&self.focus)
            .capture_key_down(cx.listener(|this, ev: &KeyDownEvent, w, cx| {
                let k = ev.keystroke.key.as_str();
                if (ev.keystroke.modifiers.platform || ev.keystroke.modifiers.control)
                    && k.eq_ignore_ascii_case("k")
                {
                    cx.stop_propagation();
                    if this.palette_open {
                        this.close_palette(w, cx);
                    } else {
                        this.open_palette(w, cx);
                    }
                }
            }))
            .capture_action(cx.listener(|this, _: &edit::NavUp, w, cx| {
                if this.palette_open {
                    cx.stop_propagation();
                    this.step_palette(true, w, cx);
                }
            }))
            .capture_action(cx.listener(|this, _: &edit::NavDown, w, cx| {
                if this.palette_open {
                    cx.stop_propagation();
                    this.step_palette(false, w, cx);
                }
            }))
            .capture_action(cx.listener(|this, _: &edit::Escape, w, cx| {
                cx.stop_propagation();
                if this.palette_open {
                    this.close_palette(w, cx);
                } else {
                    this.focus_guard.request_now(this.focus.clone(), w, cx);
                }
            }))
            .on_action(cx.listener(|this, _: &pock_nav::OpenCommandPalette, w, cx| {
                if this.palette_open {
                    this.close_palette(w, cx);
                } else {
                    this.open_palette(w, cx);
                }
            }))
            .on_action(cx.listener(|this, _: &pock_nav::FocusNext, w, cx| {
                if this.palette_open {
                    this.step_palette(false, w, cx);
                }
            }))
            .on_action(cx.listener(|this, _: &pock_nav::FocusPrev, w, cx| {
                if this.palette_open {
                    this.step_palette(true, w, cx);
                }
            }))
            .on_action(cx.listener(|this, _: &pock_nav::NavUp, w, cx| {
                if this.palette_open {
                    this.step_palette(true, w, cx);
                }
            }))
            .on_action(cx.listener(|this, _: &pock_nav::NavDown, w, cx| {
                if this.palette_open {
                    this.step_palette(false, w, cx);
                }
            }))
            .on_action(cx.listener(|this, _: &pock_nav::Confirm, w, cx| {
                if this.palette_open {
                    let matches = this.filtered_palette_entries(cx);
                    if let Some((_, act)) = matches.get(this.palette_selected).cloned() {
                        this.execute_palette_action(act, w, cx);
                    }
                }
            }))
            .on_action(cx.listener(|this, _: &pock_nav::Cancel, w, cx| {
                if this.palette_open {
                    this.close_palette(w, cx);
                } else if this.context_menu.is_some() {
                    this.close_context_menu(cx);
                } else if this.modal_open {
                    this.close_modal(cx);
                } else if this.drawer_open {
                    this.close_drawer(cx);
                } else if this.menu_open {
                    this.menu_open = false;
                    this.menu_anim.set_target(0., cx);
                    cx.notify();
                } else if !this.focus.is_focused(w) {
                    this.focus_guard.request_now(this.focus.clone(), w, cx);
                }
            }))
            .relative()
            .flex()
            .size_full()
            .bg(theme.bg_canvas)
            .text_color(theme.text_primary)
            .font_family(theme.font_family)
            .child(sidebar)
            .child(
                div()
                    .flex_1()
                    .min_w_0()
                    .h_full()
                    .flex()
                    .flex_col()
                    .child(top_bar)
                    .child(
                        div()
                            .id("main-scroll")
                            .flex_1()
                            .overflow_y_scroll()
                            .track_scroll(&self.scroll)
                            .p(theme.sp(28.))
                            .child(animated_content),
                    ),
            )
            .when(has_overlay, |d| d.child(overlays))
    }
}

fn sample_drive_items() -> Vec<DriveItemMeta> {
    vec![
        DriveItemMeta {
            id: "1".into(),
            name: "Architecture drawings".into(),
            kind: FileKind::Folder,
            size: "18 items".into(),
            updated: "2m ago".into(),
            tags: vec!["project:tower-alpha".into(), "phase:schematic".into()],
            collaborators: vec!["Harrison B".into(), "Maya Chen".into(), "Liam Ross".into()],
            starred: true,
            locked: false,
        },
        DriveItemMeta {
            id: "2".into(),
            name: "Tower_Alpha_Site.usdz".into(),
            kind: FileKind::Model3D,
            size: "184.2 MB".into(),
            updated: "14m ago".into(),
            tags: vec!["rosetta:ready".into(), "lod:high".into()],
            collaborators: vec!["Harrison B".into(), "Elena Vance".into()],
            starred: true,
            locked: false,
        },
        DriveItemMeta {
            id: "3".into(),
            name: "pock-project.oprj".into(),
            kind: FileKind::ProjectDb,
            size: "42.6 MB".into(),
            updated: "1h ago".into(),
            tags: vec!["drive.project".into(), "sqlite:wal".into()],
            collaborators: vec!["Harrison B".into(), "Maya Chen".into(), "Noah Patel".into(), "Sora Kim".into()],
            starred: false,
            locked: true,
        },
        DriveItemMeta {
            id: "4".into(),
            name: "Facade_Study_Sunset.png".into(),
            kind: FileKind::Image,
            size: "14.8 MB".into(),
            updated: "3h ago".into(),
            tags: vec!["render:v4".into(), "approved".into()],
            collaborators: vec!["Maya Chen".into()],
            starred: false,
            locked: false,
        },
        DriveItemMeta {
            id: "5".into(),
            name: "Walkthrough_60fps.mp4".into(),
            kind: FileKind::Video,
            size: "612.0 MB".into(),
            updated: "Yesterday".into(),
            tags: vec!["encode:hevc".into()],
            collaborators: vec!["Liam Ross".into(), "Elena Vance".into()],
            starred: true,
            locked: false,
        },
        DriveItemMeta {
            id: "6".into(),
            name: "Structural_Spec_2026.pdf".into(),
            kind: FileKind::Document,
            size: "8.4 MB".into(),
            updated: "2d ago".into(),
            tags: vec!["status:final".into(), "signed".into()],
            collaborators: vec!["Harrison B".into()],
            starred: false,
            locked: true,
        },
    ]
}

fn sample_uploads() -> Vec<UploadJob> {
    vec![
        UploadJob {
            id: 1,
            name: "Tower_Alpha_Site_v5.rvt".into(),
            destination: "pock/drive/Projects/Tower Alpha/Schematics".into(),
            kind: FileKind::Model3D,
            direction: TransferDirection::Upload,
            size_mb: 412.0,
            progress: 0.24,
            speed_mbps: 88.4,
            needs_rosetta: true,
            status: TransferStatus::Uploading,
            speed_history: vec![64., 72., 78., 84., 76., 89., 82., 88.],
        },
        UploadJob {
            id: 2,
            name: "Signed_BIM_Package.zip".into(),
            destination: "Local Downloads / pock-drive".into(),
            kind: FileKind::Other,
            direction: TransferDirection::Download,
            size_mb: 488.0,
            progress: 0.42,
            speed_mbps: 112.0,
            needs_rosetta: false,
            status: TransferStatus::Uploading,
            speed_history: vec![92., 98., 110., 104., 118., 112., 106., 114.],
        },
        UploadJob {
            id: 3,
            name: "Harbor_Walkthrough_4K.mp4".into(),
            destination: "pock/drive/Projects/Harbor Pavilion".into(),
            kind: FileKind::Video,
            direction: TransferDirection::Upload,
            size_mb: 612.0,
            progress: 0.58,
            speed_mbps: 0.0,
            needs_rosetta: true,
            status: TransferStatus::Paused,
            speed_history: vec![68., 74., 62., 0.],
        },
        UploadJob {
            id: 4,
            name: "CurtainWall_Detail.ifc".into(),
            destination: "pock/drive/3D Library/Fixtures".into(),
            kind: FileKind::Model3D,
            direction: TransferDirection::Upload,
            size_mb: 94.5,
            progress: 0.41,
            speed_mbps: 0.0,
            needs_rosetta: true,
            status: TransferStatus::Failed,
            speed_history: vec![54., 48., 18., 0.],
        },
        UploadJob {
            id: 5,
            name: "Structural_Spec_2026.pdf".into(),
            destination: "pock/drive/Projects".into(),
            kind: FileKind::Document,
            direction: TransferDirection::Upload,
            size_mb: 8.4,
            progress: 1.0,
            speed_mbps: 0.0,
            needs_rosetta: false,
            status: TransferStatus::Completed,
            speed_history: vec![84., 92., 96.],
        },
    ]
}

fn launch(cx: &mut App) {
    init_pock_ui(cx, ThemeConfig::default());
    bind_default_nav_keys(cx);

    let bounds = Bounds::centered(None, size(px(1280.), px(820.)), cx);
    let options = WindowOptions {
        window_bounds: Some(WindowBounds::Windowed(bounds)),
        titlebar: Some(TitlebarOptions {
            title: Some("pock / drive".into()),
            ..Default::default()
        }),
        ..Default::default()
    };
    cx.open_window(options, |window, cx| cx.new(|cx| Showcase::new(window, cx)))
        .unwrap();
    cx.activate(true);
}

#[cfg(not(target_family = "wasm"))]
pub fn start() {
    gpui_platform::application()
        .with_assets(PockAssets)
        .with_quit_mode(QuitMode::LastWindowClosed)
        .run(|cx| {
            cx.spawn(async |cx| {
                cx.update(launch);
            })
            .detach();
        })
}

#[cfg(target_family = "wasm")]
#[wasm_bindgen::prelude::wasm_bindgen(start)]
pub fn start() {
    gpui_platform::web_init();
    let app = gpui_platform::single_threaded_web()
        .with_assets(PockAssets)
        .run_embedded(launch);
    WEB_APP.with(|slot| *slot.borrow_mut() = Some(app));
}

#[cfg(target_family = "wasm")]
thread_local! {
    static WEB_APP: std::cell::RefCell<Option<ApplicationHandle>> = const { std::cell::RefCell::new(None) };
}
