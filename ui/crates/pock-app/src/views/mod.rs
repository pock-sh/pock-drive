pub mod activity;
pub mod admin;
pub mod appearance;
pub mod browser;
pub mod browser_plan;
pub mod cluster_map;
pub mod collections;
pub mod public_share;
pub mod search;
pub mod settings;
pub mod sign_in;
pub mod tags;
pub mod tokens;
pub mod transfers;
pub mod plugins;
pub mod workers;

use pock_api::{format_bytes, short_time, DriveNode};
use pock_ui::{DriveItemMeta, FileKind};

pub fn file_kind_for(node: &DriveNode) -> FileKind {
    if node.is_folder() {
        return FileKind::Folder;
    }
    let name = node.name.to_lowercase();
    let mime = node.mime.to_lowercase();
    if name.ends_with(".oprj") || name.ends_with(".sqlite") || name.ends_with(".db") {
        FileKind::ProjectDb
    } else if name.ends_with(".usdz")
        || name.ends_with(".glb")
        || name.ends_with(".gltf")
        || name.ends_with(".rvt")
        || name.ends_with(".ifc")
        || name.ends_with(".dwg")
        || name.ends_with(".obj")
        || name.ends_with(".fbx")
        || name.ends_with(".stl")
        || mime.starts_with("model/")
    {
        FileKind::Model3D
    } else if mime.starts_with("image/")
        || name.ends_with(".png")
        || name.ends_with(".jpg")
        || name.ends_with(".jpeg")
        || name.ends_with(".webp")
        || name.ends_with(".exr")
        || name.ends_with(".svg")
    {
        FileKind::Image
    } else if mime.starts_with("video/")
        || name.ends_with(".mp4")
        || name.ends_with(".mov")
        || name.ends_with(".webm")
        || name.ends_with(".mkv")
    {
        FileKind::Video
    } else if mime.contains("pdf")
        || mime.starts_with("text/")
        || name.ends_with(".pdf")
        || name.ends_with(".md")
        || name.ends_with(".txt")
        || name.ends_with(".csv")
        || name.ends_with(".json")
    {
        FileKind::Document
    } else {
        FileKind::Other
    }
}

pub fn node_to_meta(node: &DriveNode) -> DriveItemMeta {
    let size = if node.is_folder() {
        if let Some(c) = node.child_count {
            format!("{c} items")
        } else {
            "Folder".into()
        }
    } else {
        format_bytes(node.size)
    };
    let mut collaborators = Vec::new();
    if let Some(u) = &node.updated_by {
        if !u.name.is_empty() {
            collaborators.push(u.name.clone());
        }
    } else if let Some(u) = &node.created_by {
        if !u.name.is_empty() {
            collaborators.push(u.name.clone());
        }
    }
    DriveItemMeta {
        id: node.id.clone().into(),
        name: node.name.clone().into(),
        kind: file_kind_for(node),
        size: size.into(),
        updated: short_time(&node.updated_at).into(),
        tags: node.tags.iter().cloned().map(Into::into).collect(),
        collaborators: collaborators.into_iter().map(Into::into).collect(),
        starred: node.pinned,
        locked: node.sealed || node.restricted,
    }
}

pub mod viewer_enrichment;

pub mod accept_invite;
pub mod federation;
pub mod mounts;

pub mod photos;
pub mod storage;
