use gpui::{prelude::*, *};
use pock_ui::*;

use crate::Showcase;

#[derive(Clone)]
pub struct FolderNode {
    pub id: SharedString,
    pub parent: Option<SharedString>,
    pub meta: DriveItemMeta,
}

fn node(
    id: &'static str,
    parent: Option<&'static str>,
    name: &'static str,
    kind: FileKind,
    size: &'static str,
    updated: &'static str,
    tags: &[&'static str],
    collaborators: &[&'static str],
    starred: bool,
    locked: bool,
) -> FolderNode {
    FolderNode {
        id: id.into(),
        parent: parent.map(Into::into),
        meta: DriveItemMeta {
            id: id.into(),
            name: name.into(),
            kind,
            size: size.into(),
            updated: updated.into(),
            tags: tags.iter().map(|&t| t.into()).collect(),
            collaborators: collaborators.iter().map(|&c| c.into()).collect(),
            starred,
            locked,
        },
    }
}

pub fn sample_tree() -> Vec<FolderNode> {
    vec![
        // Level 0 (Root)
        node(
            "f-projects",
            None,
            "Projects",
            FileKind::Folder,
            "4 items",
            "2m ago",
            &["workspace:active"],
            &["Harrison B", "Maya Chen", "Liam Ross"],
            true,
            false,
        ),
        node(
            "f-assets",
            None,
            "3D Library",
            FileKind::Folder,
            "3 items",
            "18m ago",
            &["rosetta:indexed"],
            &["Harrison B", "Elena Vance"],
            false,
            false,
        ),
        node(
            "f-releases",
            None,
            "Client Releases",
            FileKind::Folder,
            "2 items",
            "1d ago",
            &["sealed", "v2026"],
            &["Harrison B"],
            false,
            true,
        ),
        node(
            "f-readme",
            None,
            "Workspace_Index.oprj",
            FileKind::ProjectDb,
            "18.4 MB",
            "1h ago",
            &["drive.project", "sqlite:wal"],
            &["Harrison B", "Maya Chen"],
            true,
            false,
        ),
        // Level 1: Projects/*
        node(
            "f-tower",
            Some("f-projects"),
            "Tower Alpha",
            FileKind::Folder,
            "4 items",
            "2m ago",
            &["project:tower-alpha", "phase:schematic"],
            &["Harrison B", "Maya Chen"],
            true,
            false,
        ),
        node(
            "f-harbor",
            Some("f-projects"),
            "Harbor Pavilion",
            FileKind::Folder,
            "2 items",
            "4h ago",
            &["project:harbor", "concept"],
            &["Maya Chen", "Liam Ross"],
            false,
            false,
        ),
        node(
            "f-spec",
            Some("f-projects"),
            "Structural_Spec_2026.pdf",
            FileKind::Document,
            "8.4 MB",
            "2d ago",
            &["status:final", "signed"],
            &["Harrison B"],
            false,
            true,
        ),
        node(
            "f-walkthrough",
            Some("f-projects"),
            "Walkthrough_60fps.mp4",
            FileKind::Video,
            "612.0 MB",
            "Yesterday",
            &["encode:hevc"],
            &["Liam Ross", "Elena Vance"],
            true,
            false,
        ),
        // Level 2: Projects/Tower Alpha/*
        node(
            "f-schematics",
            Some("f-tower"),
            "Schematics",
            FileKind::Folder,
            "3 items",
            "12m ago",
            &["cad:rev4"],
            &["Harrison B", "Maya Chen"],
            false,
            false,
        ),
        node(
            "f-renders",
            Some("f-tower"),
            "Renders",
            FileKind::Folder,
            "2 items",
            "9m ago",
            &["render:v4", "4k"],
            &["Maya Chen", "Liam Ross"],
            true,
            false,
        ),
        node(
            "f-usdz",
            Some("f-tower"),
            "Tower_Alpha_Site.usdz",
            FileKind::Model3D,
            "184.2 MB",
            "14m ago",
            &["rosetta:ready", "lod:high"],
            &["Harrison B", "Elena Vance"],
            true,
            false,
        ),
        node(
            "f-oprj",
            Some("f-tower"),
            "pock-project.oprj",
            FileKind::ProjectDb,
            "42.6 MB",
            "1h ago",
            &["drive.project", "wal"],
            &["Harrison B", "Maya Chen"],
            false,
            true,
        ),
        // Level 3: Projects/Tower Alpha/Schematics/*
        node(
            "f-lvl04",
            Some("f-schematics"),
            "Level_04_Core.dwg",
            FileKind::Model3D,
            "36.8 MB",
            "12m ago",
            &["cad:dwg", "approved"],
            &["Harrison B"],
            true,
            false,
        ),
        node(
            "f-elev",
            Some("f-schematics"),
            "Elevation_West.pdf",
            FileKind::Document,
            "11.2 MB",
            "45m ago",
            &["sheet:A-201"],
            &["Maya Chen"],
            false,
            false,
        ),
        node(
            "f-grid",
            Some("f-schematics"),
            "Structural_Grid.ifc",
            FileKind::Model3D,
            "94.5 MB",
            "3h ago",
            &["bim:ifc4"],
            &["Harrison B", "Elena Vance"],
            false,
            false,
        ),
        // Level 3: Projects/Tower Alpha/Renders/*
        node(
            "f-lighting",
            Some("f-renders"),
            "Lighting_v4",
            FileKind::Folder,
            "2 items",
            "9m ago",
            &["exr:acescg", "final"],
            &["Maya Chen"],
            true,
            false,
        ),
        node(
            "f-turntable",
            Some("f-renders"),
            "Turntable_60fps.mp4",
            FileKind::Video,
            "318.0 MB",
            "2h ago",
            &["hevc:10bit"],
            &["Liam Ross"],
            false,
            false,
        ),
        // Level 4: Projects/Tower Alpha/Renders/Lighting_v4/*
        node(
            "f-facade",
            Some("f-lighting"),
            "Facade_Sunset_4K.exr",
            FileKind::Image,
            "86.4 MB",
            "9m ago",
            &["acescg", "approved"],
            &["Maya Chen"],
            true,
            false,
        ),
        node(
            "f-atrium",
            Some("f-lighting"),
            "Atrium_Dusk_4K.png",
            FileKind::Image,
            "18.9 MB",
            "22m ago",
            &["render:v4"],
            &["Maya Chen", "Harrison B"],
            false,
            false,
        ),
        // Level 2: Projects/Harbor Pavilion/*
        node(
            "f-harbor-deck",
            Some("f-harbor"),
            "Concept_Deck.pdf",
            FileKind::Document,
            "19.4 MB",
            "4h ago",
            &["client:review"],
            &["Maya Chen"],
            false,
            false,
        ),
        node(
            "f-harbor-usdz",
            Some("f-harbor"),
            "Pavilion_Massing.usdz",
            FileKind::Model3D,
            "112.0 MB",
            "5h ago",
            &["rosetta:ready"],
            &["Elena Vance"],
            false,
            false,
        ),
        // Level 1: 3D Library/*
        node(
            "f-materials",
            Some("f-assets"),
            "Materials",
            FileKind::Folder,
            "2 items",
            "18m ago",
            &["pbr:4k"],
            &["Elena Vance"],
            false,
            false,
        ),
        node(
            "f-fixtures",
            Some("f-assets"),
            "Fixtures",
            FileKind::Folder,
            "1 item",
            "2d ago",
            &["bim:family"],
            &["Harrison B"],
            false,
            false,
        ),
        node(
            "f-chair",
            Some("f-assets"),
            "Lounge_Chair_LOD0.glb",
            FileKind::Model3D,
            "24.1 MB",
            "4h ago",
            &["gltf", "pbr"],
            &["Elena Vance"],
            false,
            false,
        ),
        // Level 2: 3D Library/Materials/*
        node(
            "f-anodized",
            Some("f-materials"),
            "Brushed_Anodized.sbsar",
            FileKind::Other,
            "64.0 MB",
            "18m ago",
            &["metal", "4k"],
            &["Elena Vance"],
            false,
            false,
        ),
        node(
            "f-carbon",
            Some("f-materials"),
            "Warm_Carbon_Weave.usdz",
            FileKind::Model3D,
            "28.5 MB",
            "1d ago",
            &["pbr:verified"],
            &["Elena Vance", "Harrison B"],
            true,
            false,
        ),
        // Level 2: 3D Library/Fixtures/*
        node(
            "f-mullion",
            Some("f-fixtures"),
            "CurtainWall_Mullion.rvt",
            FileKind::Model3D,
            "41.2 MB",
            "2d ago",
            &["revit:2026"],
            &["Harrison B"],
            false,
            false,
        ),
        // Level 1: Client Releases/*
        node(
            "f-rel-q4",
            Some("f-releases"),
            "2026_Q4",
            FileKind::Folder,
            "2 items",
            "1d ago",
            &["sealed", "signed"],
            &["Harrison B"],
            false,
            true,
        ),
        // Level 2: Client Releases/2026_Q4/*
        node(
            "f-handover",
            Some("f-rel-q4"),
            "Q4_Handover_Sealed.pdf",
            FileKind::Document,
            "31.5 MB",
            "1d ago",
            &["signed", "sealed"],
            &["Harrison B"],
            false,
            true,
        ),
        node(
            "f-bim-pkg",
            Some("f-rel-q4"),
            "Signed_BIM_Package.zip",
            FileKind::Other,
            "488.0 MB",
            "1d ago",
            &["sha256:verified", "sealed"],
            &["Harrison B"],
            false,
            true,
        ),
    ]
}

fn ancestor_ids(tree: &[FolderNode], start: &Option<SharedString>) -> Vec<SharedString> {
    let mut chain = Vec::new();
    let mut cursor = start.clone();
    while let Some(id) = cursor {
        if let Some(n) = tree.iter().find(|x| x.id == id) {
            chain.push(n.id.clone());
            cursor = n.parent.clone();
        } else {
            break;
        }
    }
    chain.reverse();
    chain
}

fn path_for_node(tree: &[FolderNode], id: &SharedString) -> String {
    let ids = ancestor_ids(tree, &Some(id.clone()));
    let mut parts = vec!["pock/drive".to_string()];
    for aid in ids {
        if let Some(n) = tree.iter().find(|x| x.id == aid) {
            parts.push(n.meta.name.to_string());
        }
    }
    parts.join("/")
}

pub fn render(s: &mut Showcase, window: &mut Window, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    let mode_pos = s.folder_mode_anim.sample(window, cx);

    // Build clickable breadcrumb trail from either folder_cwd (List/Grid) or active selection's ancestor folders (Columns)
    let trail_target = if s.folder_mode == 2 {
        // In Columns mode, reflect the deepest open folder or selected item's parent folder
        s.selected_tree_id
            .as_ref()
            .and_then(|id| s.tree.iter().find(|n| &n.id == id))
            .map(|n| {
                if n.meta.kind == FileKind::Folder {
                    Some(n.id.clone())
                } else {
                    n.parent.clone()
                }
            })
            .unwrap_or_else(|| s.folder_cwd.clone())
    } else {
        s.folder_cwd.clone()
    };

    let mut crumb_chain: Vec<(Option<SharedString>, SharedString)> =
        vec![(None, SharedString::from("pock/drive"))];
    for id in ancestor_ids(&s.tree, &trail_target) {
        if let Some(n) = s.tree.iter().find(|x| x.id == id) {
            crumb_chain.push((Some(n.id.clone()), n.meta.name.clone()));
        }
    }

    let current_indices: Vec<usize> = s
        .tree
        .iter()
        .enumerate()
        .filter(|(_, n)| n.parent == s.folder_cwd)
        .map(|(i, _)| i)
        .collect();

    let header = div()
        .flex()
        .items_end()
        .justify_between()
        .gap(px(16.))
        .child(
            div()
                .flex_1()
                .min_w_0()
                .flex()
                .flex_col()
                .gap(px(5.))
                .child(
                    div()
                        .text_size(theme.ty.display)
                        .font_weight(FontWeight::BOLD)
                        .text_color(theme.text_primary)
                        .child("Folders and files"),
                )
                .child(
                    div()
                        .text_size(theme.ty.body)
                        .text_color(theme.text_secondary)
                        .child("Browse nested folders across List, Grid, and horizontal Miller Columns, or right-click any item."),
                ),
        )
        .child(
            SegmentedControl::new(
                "folder-view-mode",
                vec![
                    SegmentItem::new("List").icon(IconName::List),
                    SegmentItem::new("Grid").icon(IconName::Grid),
                    SegmentItem::new("Columns").icon(IconName::Layers),
                ],
                s.folder_mode,
                mode_pos,
            )
            .item_width(98.)
            .on_select(cx.listener(|this, &idx, _, cx| {
                if this.folder_mode != idx {
                    this.folder_mode = idx;
                    this.folder_mode_anim.set_target(idx as f32, cx);
                    this.folder_transition
                        .trigger(TransitionKind::CrossLayout, cx);
                    cx.notify();
                }
            })),
        );

    let can_go_up = trail_target.is_some();
    let new_folder_parent = trail_target.clone();
    let path_bar = div()
        .flex()
        .items_center()
        .justify_between()
        .gap(px(12.))
        .px(px(14.))
        .py(px(10.))
        .rounded(theme.radii.md)
        .rounded_smoothing_ios()
        .bg(theme.bg_surface)
        .border_1()
        .border_color(theme.border_subtle)
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(8.))
                .min_w_0()
                .when(can_go_up, |d| {
                    let up_parent = trail_target
                        .as_ref()
                        .and_then(|id| s.tree.iter().find(|n| &n.id == id))
                        .and_then(|n| n.parent.clone());
                    d.child(
                        Button::new("folder-up", "Up")
                            .variant(ButtonVariant::Ghost)
                            .size(ButtonSize::Xs)
                            .on_click(cx.listener(move |this, _, _, cx| {
                                this.selected_tree_id = up_parent.clone();
                                this.navigate_folder(up_parent.clone(), TransitionKind::Back, cx);
                            })),
                    )
                    .child(div().w(px(1.)).h(px(16.)).bg(theme.border_subtle))
                })
                .child(
                    div().flex().items_center().gap(px(4.)).children(
                        crumb_chain.into_iter().enumerate().map(|(ci, (target, label))| {
                            let is_last = target == trail_target;
                            let t_click = target.clone();
                            div()
                                .flex()
                                .items_center()
                                .gap(px(4.))
                                .when(ci > 0, |d| {
                                    d.child(icon(IconName::ChevronRight, 12., theme.text_muted))
                                })
                                .child(
                                    div()
                                        .id(("fcrumb", ci))
                                        .flex()
                                        .items_center()
                                        .gap(px(5.))
                                        .px(px(7.))
                                        .py(px(3.))
                                        .rounded(theme.radii.sm)
                                        .cursor_pointer()
                                        .text_size(theme.ty.sm)
                                        .font_weight(if is_last {
                                            FontWeight::SEMIBOLD
                                        } else {
                                            FontWeight::MEDIUM
                                        })
                                        .text_color(if is_last {
                                            theme.text_primary
                                        } else {
                                            theme.text_secondary
                                        })
                                        .hover(|st| {
                                            st.bg(theme.bg_surface_hover)
                                                .text_color(theme.text_primary)
                                        })
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.selected_tree_id = t_click.clone();
                                            this.navigate_folder(
                                                t_click.clone(),
                                                TransitionKind::Back,
                                                cx,
                                            );
                                        }))
                                        .when(ci == 0, |d| {
                                            d.child(icon(IconName::HardDrive, 13., theme.accent))
                                        })
                                        .child(label),
                                )
                        }),
                    ),
                ),
        )
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(8.))
                .flex_none()
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.5))
                        .text_color(theme.text_muted)
                        .child("right-click any item"),
                )
                .child(
                    Button::new("new-folder-btn", "New folder")
                        .variant(ButtonVariant::Soft)
                        .size(ButtonSize::Xs)
                        .leading_icon(IconName::FolderPlus)
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.create_folder_in(new_folder_parent.clone(), cx);
                        })),
                ),
        );

    let body = match s.folder_mode {
        0 => render_list_view(s, &current_indices, cx),
        1 => render_grid_view(s, &current_indices, cx),
        _ => render_columns_view(s, cx),
    };

    let transitioned_body = s.folder_transition.apply(body, window, cx);

    let drop_dest: SharedString = trail_target
        .as_ref()
        .map(|id| SharedString::from(path_for_node(&s.tree, id)))
        .unwrap_or_else(|| SharedString::from("pock/drive"));

    let compact_dropzone = Dropzone::new("folders-compact-dropzone", drop_dest)
        .size(DropzoneSize::Compact)
        .title("Drop assets into current directory")
        .drag_active(s.dropzone_drag_active)
        .on_upload_primary("Upload file", cx.listener(|this, _, _, cx| {
            this.dropzone_drag_active = false;
            this.enqueue_demo_upload(1, cx);
        }))
        .on_download_sample("Download", cx.listener(|this, _, _, cx| {
            this.enqueue_demo_download(None, cx);
        }))
        .on_toggle_drag_preview(cx.listener(|this, _, _, cx| {
            this.dropzone_drag_active = !this.dropzone_drag_active;
            cx.notify();
        }));

    div()
        .flex()
        .flex_col()
        .gap(px(18.))
        .child(header)
        .child(path_bar)
        .child(compact_dropzone)
        .child(transitioned_body)
}

fn render_list_view(s: &Showcase, indices: &[usize], cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();
    if indices.is_empty() {
        let cwd = s.folder_cwd.clone();
        return div().child(
            EmptyState::new(
                IconName::Folder,
                "Folder is empty",
                "Create a subfolder or drop assets here to populate this directory.",
            )
            .action(
                Button::new("empty-new-folder", "New folder")
                    .variant(ButtonVariant::Primary)
                    .size(ButtonSize::Sm)
                    .leading_icon(IconName::FolderPlus)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.create_folder_in(cwd.clone(), cx);
                    })),
            ),
        );
    }

    let mut rows = Vec::with_capacity(indices.len() * 2);
    for (pos, &idx) in indices.iter().enumerate() {
        if pos > 0 {
            rows.push(divider(cx).into_any_element());
        }
        let node = &s.tree[idx];
        let id = node.id.clone();
        let is_folder = node.meta.kind == FileKind::Folder;
        let is_sel = s.selected_tree_id.as_ref() == Some(&id);
        let id_sel = id.clone();
        let id_star = id.clone();
        let id_insp = id.clone();
        let id_ctx = id.clone();

        rows.push(
            FileRow::new(node.meta.clone())
                .flush(true)
                .selected(is_sel)
                .on_select(cx.listener(move |this, _, _, cx| {
                    this.selected_tree_id = Some(id_sel.clone());
                    if is_folder {
                        this.navigate_folder(Some(id_sel.clone()), TransitionKind::Forward, cx);
                    } else {
                        cx.notify();
                    }
                }))
                .on_star(cx.listener(move |this, _, _, cx| {
                    this.toggle_tree_star(&id_star, cx);
                }))
                .on_inspect(cx.listener(move |this, _, _, cx| {
                    this.selected_tree_id = Some(id_insp.clone());
                    this.open_tree_drawer(&id_insp, cx);
                }))
                .on_context_menu(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                    this.open_context_menu(
                        ev.position,
                        crate::ContextTarget::Tree(id_ctx.clone()),
                        cx,
                    );
                }))
                .into_any_element(),
        );
    }

    div()
        .flex()
        .flex_col()
        .w_full()
        .rounded(theme.radii.md)
        .rounded_smoothing_ios()
        .border_1()
        .border_color(theme.border_subtle)
        .bg(theme.bg_surface)
        .overflow_hidden()
        .children(rows)
}

fn render_grid_view(s: &Showcase, indices: &[usize], cx: &mut Context<Showcase>) -> Div {
    if indices.is_empty() {
        return div().child(EmptyState::new(
            IconName::Folder,
            "Folder is empty",
            "Create a subfolder or drop assets here to populate this directory.",
        ));
    }
    div()
        .flex()
        .flex_wrap()
        .gap(px(14.))
        .children(indices.iter().map(|&idx| {
            let node = &s.tree[idx];
            let id = node.id.clone();
            let is_folder = node.meta.kind == FileKind::Folder;
            let is_sel = s.selected_tree_id.as_ref() == Some(&id);
            let id_sel = id.clone();
            let id_star = id.clone();
            let id_insp = id.clone();
            let id_ctx = id.clone();

            FileCard::new(node.meta.clone())
                .selected(is_sel)
                .on_select(cx.listener(move |this, _, _, cx| {
                    this.selected_tree_id = Some(id_sel.clone());
                    if is_folder {
                        this.navigate_folder(Some(id_sel.clone()), TransitionKind::Forward, cx);
                    } else {
                        cx.notify();
                    }
                }))
                .on_star(cx.listener(move |this, _, _, cx| {
                    this.toggle_tree_star(&id_star, cx);
                }))
                .on_inspect(cx.listener(move |this, _, _, cx| {
                    this.selected_tree_id = Some(id_insp.clone());
                    this.open_tree_drawer(&id_insp, cx);
                }))
                .on_context_menu(cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                    this.open_context_menu(
                        ev.position,
                        crate::ContextTarget::Tree(id_ctx.clone()),
                        cx,
                    );
                }))
        }))
}

fn render_columns_view(s: &Showcase, cx: &mut Context<Showcase>) -> Div {
    let theme = cx.theme().clone();

    // Determine active selection (fallback to first root folder)
    let focus_id: Option<SharedString> = s
        .selected_tree_id
        .clone()
        .filter(|id| s.tree.iter().any(|n| &n.id == id))
        .or_else(|| s.folder_cwd.clone())
        .or_else(|| s.tree.iter().find(|n| n.parent.is_none()).map(|n| n.id.clone()));

    // Ancestor chain from root -> focus_id (inclusive)
    let path_ids = ancestor_ids(&s.tree, &focus_id);

    // Every folder along the path opens a directory column for its children:
    // Column 0 = None (Root), Column 1 = Some(path[0]), Column 2 = Some(path[1]), ...
    let mut column_parents: Vec<(Option<SharedString>, SharedString)> =
        vec![(None, SharedString::from("pock/drive"))];
    for id in &path_ids {
        if let Some(n) = s.tree.iter().find(|x| &x.id == id) {
            if n.meta.kind == FileKind::Folder {
                column_parents.push((Some(n.id.clone()), n.meta.name.clone()));
            }
        }
    }

    let depth = path_ids.len();
    let col_count = column_parents.len();
    let preview_node = focus_id
        .as_ref()
        .and_then(|id| s.tree.iter().find(|n| &n.id == id));

    let columns_ui = column_parents
        .into_iter()
        .enumerate()
        .map(|(col_idx, (parent_id, col_title))| {
            let items: Vec<&FolderNode> = s
                .tree
                .iter()
                .filter(|n| n.parent == parent_id)
                .collect();
            let item_count = items.len();
            let active_in_col = path_ids.get(col_idx).cloned();
            let parent_for_add = parent_id.clone();

            div()
                .flex_none()
                .w(px(228.))
                .h(px(452.))
                .flex()
                .flex_col()
                .border_r_1()
                .border_color(theme.border_subtle)
                .bg(if col_idx % 2 == 1 {
                    with_alpha(theme.bg_canvas, 0.35)
                } else {
                    theme.bg_surface
                })
                // Column header with folder name, level tag, count, and inline + subfolder button
                .child(
                    div()
                        .flex()
                        .items_center()
                        .justify_between()
                        .gap(px(6.))
                        .h(px(36.))
                        .px(px(11.))
                        .border_b_1()
                        .border_color(theme.border_subtle)
                        .bg(theme.bg_inset)
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(6.))
                                .min_w_0()
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(theme.accent)
                                        .child(format!("L{col_idx}")),
                                )
                                .child(
                                    div()
                                        .text_size(px(12.))
                                        .font_weight(FontWeight::SEMIBOLD)
                                        .text_color(theme.text_primary)
                                        .truncate()
                                        .child(col_title),
                                ),
                        )
                        .child(
                            div()
                                .flex()
                                .items_center()
                                .gap(px(4.))
                                .flex_none()
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(10.5))
                                        .text_color(theme.text_muted)
                                        .child(format!("{item_count}")),
                                )
                                .child(
                                    div()
                                        .id(("col-add", col_idx))
                                        .flex()
                                        .items_center()
                                        .justify_center()
                                        .size(px(20.))
                                        .rounded(px(4.))
                                        .cursor_pointer()
                                        .hover(|st| st.bg(theme.bg_surface_hover))
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.create_folder_in(parent_for_add.clone(), cx);
                                        }))
                                        .child(icon(IconName::Plus, 12., theme.text_muted)),
                                ),
                        ),
                )
                // Scrollable column rows
                .child(
                    div()
                        .id(("miller-col-scroll", col_idx))
                        .flex_1()
                        .overflow_y_scroll()
                        .p(px(6.))
                        .flex()
                        .flex_col()
                        .gap(px(2.))
                        .when(items.is_empty(), |d| {
                            let add_p = parent_id.clone();
                            d.items_center()
                                .justify_center()
                                .gap(px(8.))
                                .child(
                                    div()
                                        .font_family(theme.font_mono)
                                        .text_size(px(11.5))
                                        .text_color(theme.text_muted)
                                        .child("Empty folder"),
                                )
                                .child(
                                    Button::new(("col-empty-add", col_idx), "New subfolder")
                                        .variant(ButtonVariant::Soft)
                                        .size(ButtonSize::Xs)
                                        .leading_icon(IconName::FolderPlus)
                                        .on_click(cx.listener(move |this, _, _, cx| {
                                            this.create_folder_in(add_p.clone(), cx);
                                        })),
                                )
                        })
                        .children(items.into_iter().map(|n| {
                            let id = n.id.clone();
                            let is_folder = n.meta.kind == FileKind::Folder;
                            let is_focused = focus_id.as_ref() == Some(&id);
                            let is_ancestor = !is_focused && active_in_col.as_ref() == Some(&id);
                            let tint = n.meta.kind.tint(&theme);
                            let id_click = id.clone();
                            let id_ctx = id.clone();
                            let parent_for_cwd = n.parent.clone();

                            // Child count badge for nested folders
                            let child_count = if is_folder {
                                s.tree
                                    .iter()
                                    .filter(|x| x.parent.as_ref() == Some(&id))
                                    .count()
                            } else {
                                0
                            };

                            div()
                                .id(SharedString::from(format!("mcol-{col_idx}-{id}")))
                                .relative()
                                .flex()
                                .items_center()
                                .justify_between()
                                .gap(px(7.))
                                .h(px(34.))
                                .px(px(9.))
                                .rounded(theme.radii.sm)
                                .cursor_pointer()
                                .bg(if is_focused {
                                    theme.accent_surface
                                } else if is_ancestor {
                                    theme.bg_surface_elevated
                                } else {
                                    transparent()
                                })
                                .hover(|st| {
                                    st.bg(if is_focused {
                                        theme.accent_surface
                                    } else {
                                        theme.bg_surface_hover
                                    })
                                })
                                // Crisp 2.5px left accent bar ONLY on the actively focused node
                                .when(is_focused, |d| {
                                    d.child(
                                        div()
                                            .absolute()
                                            .top(px(5.))
                                            .bottom(px(5.))
                                            .left(px(0.))
                                            .w(px(2.5))
                                            .rounded_full()
                                            .bg(theme.accent),
                                    )
                                })
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.selected_tree_id = Some(id_click.clone());
                                    if is_folder {
                                        this.folder_cwd = Some(id_click.clone());
                                    } else {
                                        this.folder_cwd = parent_for_cwd.clone();
                                    }
                                    // Scroll Miller strip right so the newly revealed column / inspector is visible
                                    this.miller_scroll.set_offset(point(px(-2000.), px(0.)));
                                    cx.notify();
                                }))
                                .on_mouse_down(
                                    MouseButton::Right,
                                    cx.listener(move |this, ev: &MouseDownEvent, _, cx| {
                                        cx.stop_propagation();
                                        this.open_context_menu(
                                            ev.position,
                                            crate::ContextTarget::Tree(id_ctx.clone()),
                                            cx,
                                        );
                                    }),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(8.))
                                        .flex_1()
                                        .min_w_0()
                                        .child(icon(
                                            n.meta.kind.icon(),
                                            14.5,
                                            if is_focused { theme.accent } else { tint },
                                        ))
                                        .child(
                                            div()
                                                .text_size(theme.ty.sm)
                                                .font_weight(if is_focused || is_ancestor {
                                                    FontWeight::SEMIBOLD
                                                } else {
                                                    FontWeight::MEDIUM
                                                })
                                                .text_color(if is_focused || is_ancestor {
                                                    theme.text_primary
                                                } else {
                                                    theme.text_secondary
                                                })
                                                .truncate()
                                                .child(n.meta.name.clone()),
                                        ),
                                )
                                .child(
                                    div()
                                        .flex()
                                        .items_center()
                                        .gap(px(4.))
                                        .flex_none()
                                        .when(n.meta.locked, |d| {
                                            d.child(icon(IconName::Lock, 11., theme.text_muted))
                                        })
                                        .when(is_folder, |d| {
                                            d.child(
                                                div()
                                                    .font_family(theme.font_mono)
                                                    .text_size(px(10.5))
                                                    .text_color(theme.text_muted)
                                                    .child(format!("{child_count}")),
                                            )
                                            .child(icon(
                                                IconName::ChevronRight,
                                                12.,
                                                if is_focused {
                                                    theme.accent
                                                } else if is_ancestor {
                                                    theme.text_primary
                                                } else {
                                                    theme.text_muted
                                                },
                                            ))
                                        }),
                                )
                        })),
                )
        });

    // Rightmost dedicated Inspector Preview Column
    let preview_pane = div()
        .flex_1()
        .min_w(px(278.))
        .h(px(452.))
        .flex()
        .flex_col()
        .bg(theme.bg_surface)
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .h(px(36.))
                .px(px(14.))
                .border_b_1()
                .border_color(theme.border_subtle)
                .bg(theme.bg_inset)
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.))
                        .text_color(theme.text_muted)
                        .child("Inspector"),
                )
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(10.5))
                        .text_color(theme.accent)
                        .child(format!("depth {depth}")),
                ),
        )
        .child(
            div()
                .flex_1()
                .p(px(16.))
                .flex()
                .flex_col()
                .gap(px(14.))
                .when_some(preview_node, |d, node| {
                    let tint = node.meta.kind.tint(&theme);
                    let id_open = node.id.clone();
                    let id_star = node.id.clone();
                    let is_folder = node.meta.kind == FileKind::Folder;
                    let full_path = path_for_node(&s.tree, &node.id);
                    let direct_children = s
                        .tree
                        .iter()
                        .filter(|x| x.parent.as_ref() == Some(&node.id))
                        .count();

                    let hero_bg: Background = if node.meta.locked {
                        pattern_slash(
                            with_alpha(tint, if theme.is_dark { 0.14 } else { 0.10 }),
                            2.0,
                            10.0,
                        )
                    } else {
                        linear_gradient(
                            140.,
                            linear_color_stop(
                                with_alpha(tint, if theme.is_dark { 0.22 } else { 0.14 }),
                                0.0,
                            ),
                            linear_color_stop(with_alpha(tint, 0.03), 1.0),
                        )
                        .color_space(ColorSpace::Oklab)
                    };

                    d.child(
                        div()
                            .h(px(104.))
                            .w_full()
                            .flex()
                            .items_center()
                            .justify_center()
                            .rounded(theme.radii.md)
                            .rounded_smoothing_ios()
                            .bg(hero_bg)
                            .border_1()
                            .border_color(with_alpha(tint, 0.28))
                            .child(icon(node.meta.kind.icon(), 32., tint)),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(4.))
                            .child(
                                div()
                                    .flex()
                                    .items_center()
                                    .gap(px(6.))
                                    .child(
                                        div()
                                            .text_size(theme.ty.heading)
                                            .font_weight(FontWeight::BOLD)
                                            .text_color(theme.text_primary)
                                            .truncate()
                                            .child(node.meta.name.clone()),
                                    )
                                    .when(node.meta.locked, |d| {
                                        d.child(icon(IconName::Lock, 13., theme.text_muted))
                                    }),
                            )
                            .child(
                                div()
                                    .font_family(theme.font_mono)
                                    .text_size(px(11.))
                                    .text_color(theme.text_muted)
                                    .truncate()
                                    .child(full_path),
                            ),
                    )
                    // Metadata hairline strip
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(6.))
                            .py(px(10.))
                            .border_t_1()
                            .border_b_1()
                            .border_color(theme.border_subtle)
                            .child(meta_kv(
                                "Kind",
                                if is_folder { "Directory" } else { "Drive object" },
                                &theme,
                            ))
                            .child(meta_kv(
                                if is_folder { "Contains" } else { "Size" },
                                if is_folder {
                                    format!("{direct_children} items")
                                } else {
                                    node.meta.size.to_string()
                                },
                                &theme,
                            ))
                            .child(meta_kv("Updated", node.meta.updated.to_string(), &theme)),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_wrap()
                            .gap(px(6.))
                            .children(node.meta.tags.iter().enumerate().map(|(ti, t)| {
                                TagChip::parse(("col-tag", ti), t)
                                    .tone(if ti == 0 { Tone::Accent } else { Tone::Neutral })
                            })),
                    )
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .justify_between()
                            .child(
                                AvatarStack::new(node.meta.collaborators.clone())
                                    .size(AvatarSize::Xs),
                            )
                            .child(
                                Button::new(
                                    "col-star-btn",
                                    if node.meta.starred { "Starred" } else { "Star" },
                                )
                                .variant(ButtonVariant::Ghost)
                                .size(ButtonSize::Xs)
                                .leading_icon(IconName::Star)
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.toggle_tree_star(&id_star, cx);
                                })),
                            ),
                    )
                    .child(
                        Button::new(
                            "col-inspect-btn",
                            if is_folder {
                                "Open folder in List"
                            } else {
                                "Open inspector drawer"
                            },
                        )
                        .variant(ButtonVariant::Soft)
                        .size(ButtonSize::Sm)
                        .leading_icon(if is_folder {
                            IconName::Folder
                        } else {
                            IconName::Eye
                        })
                        .on_click(cx.listener(move |this, _, _, cx| {
                            if is_folder {
                                this.folder_mode = 0;
                                this.folder_mode_anim.set_target(0., cx);
                                this.navigate_folder(
                                    Some(id_open.clone()),
                                    TransitionKind::Forward,
                                    cx,
                                );
                            } else {
                                this.open_tree_drawer(&id_open, cx);
                            }
                        })),
                    )
                }),
        );

    // Outer Miller Container + Depth Status Footer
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
        .child(
            div()
                .id("miller-hscroll")
                .w_full()
                .overflow_x_scroll()
                .track_scroll(&s.miller_scroll)
                .child(
                    div()
                        .flex()
                        .flex_row()
                        .min_w_full()
                        .w(px((col_count as f32) * 228. + 278.))
                        .children(columns_ui)
                        .child(preview_pane),
                ),
        )
        .child(
            div()
                .flex()
                .items_center()
                .justify_between()
                .px(px(14.))
                .py(px(8.))
                .border_t_1()
                .border_color(theme.border_subtle)
                .bg(theme.bg_inset)
                .child(
                    div()
                        .font_family(theme.font_mono)
                        .text_size(px(11.5))
                        .text_color(theme.text_muted)
                        .child(format!(
                            "{col_count} nested columns · depth {depth} · click any folder to expand right"
                        )),
                )
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .when(depth > 1, |d| {
                            d.child(
                                Button::new("miller-collapse", "Collapse to root")
                                    .variant(ButtonVariant::Ghost)
                                    .size(ButtonSize::Xs)
                                    .on_click(cx.listener(|this, _, _, cx| {
                                        this.selected_tree_id = Some("f-projects".into());
                                        this.folder_cwd = None;
                                        this.miller_scroll.set_offset(point(px(0.), px(0.)));
                                        cx.notify();
                                    })),
                            )
                        })
                        .child(
                            Button::new("miller-demo-deep", "Jump to deep render")
                                .variant(ButtonVariant::Soft)
                                .size(ButtonSize::Xs)
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.selected_tree_id = Some("f-facade".into());
                                    this.folder_cwd = Some("f-lighting".into());
                                    this.miller_scroll.set_offset(point(px(-2000.), px(0.)));
                                    cx.notify();
                                })),
                        ),
                ),
        )
}

fn meta_kv(k: &'static str, v: impl Into<SharedString>, theme: &Theme) -> Div {
    div()
        .flex()
        .items_center()
        .justify_between()
        .gap(px(8.))
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.5))
                .text_color(theme.text_muted)
                .child(k),
        )
        .child(
            div()
                .font_family(theme.font_mono)
                .text_size(px(11.5))
                .text_color(theme.text_primary)
                .child(v.into()),
        )
}
