pub mod charts;
pub mod folders;
pub mod graph;
pub mod overview;
pub mod primitives;
pub mod theme_studio;

use pock_ui::IconName;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Section {
    Overview,
    Folders,
    Graph,
    ThemeStudio,
    Buttons,
    Controls,
    DataDrive,
    Overlays,
}

impl Section {
    pub const ALL: &'static [Section] = &[
        Section::Overview,
        Section::Folders,
        Section::Graph,
        Section::ThemeStudio,
        Section::Buttons,
        Section::Controls,
        Section::DataDrive,
        Section::Overlays,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Overview => "Drive workspace",
            Self::Folders => "Folders and files",
            Self::Graph => "Charts and uploads",
            Self::ThemeStudio => "Theme studio",
            Self::Buttons => "Buttons and actions",
            Self::Controls => "Inputs and controls",
            Self::DataDrive => "Data and items",
            Self::Overlays => "Overlays and feedback",
        }
    }

    pub fn icon(self) -> IconName {
        match self {
            Self::Overview => IconName::HardDrive,
            Self::Folders => IconName::Folder,
            Self::Graph => IconName::Activity,
            Self::ThemeStudio => IconName::Palette,
            Self::Buttons => IconName::Sparkles,
            Self::Controls => IconName::Sliders,
            Self::DataDrive => IconName::Layers,
            Self::Overlays => IconName::Bell,
        }
    }
}
