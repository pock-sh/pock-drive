use gpui::{App, BoxShadow, Global, Hsla, Pixels, Point, Rgba, hsla_to_rgba, point, px, rgb, rgb_to_hsla, rgba};
use serde::{Deserialize, Serialize};

/// Curated white-label surface & contrast presets.
/// Default: `PockCarbon` — warm architectural carbon paired with Pock's signal emerald accent.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum ThemePreset {
    EvlogNoir,
    PockCarbon,
    ObsidianVoid,
    AnimeStudio,
    MidnightNord,
    EspressoWarm,
    TokyoDusk,
    GalleryLight,
    PaperWarm,
    MineralStone,
}

impl ThemePreset {
    pub const ALL: &'static [ThemePreset] = &[
        ThemePreset::EvlogNoir,
        ThemePreset::PockCarbon,
        ThemePreset::ObsidianVoid,
        ThemePreset::AnimeStudio,
        ThemePreset::MidnightNord,
        ThemePreset::EspressoWarm,
        ThemePreset::TokyoDusk,
        ThemePreset::GalleryLight,
        ThemePreset::PaperWarm,
        ThemePreset::MineralStone,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::EvlogNoir => "Evlog Noir",
            Self::PockCarbon => "Pock Carbon",
            Self::ObsidianVoid => "Obsidian",
            Self::AnimeStudio => "Anime Studio",
            Self::MidnightNord => "Midnight Nord",
            Self::EspressoWarm => "Espresso",
            Self::TokyoDusk => "Tokyo Dusk",
            Self::GalleryLight => "Gallery",
            Self::PaperWarm => "Warm Paper",
            Self::MineralStone => "Mineral",
        }
    }

    pub fn tagline(self) -> &'static str {
        match self {
            Self::EvlogNoir => "Deep Zinc-950 obsidian + electric cobalt hairlines",
            Self::PockCarbon => "Warm architectural carbon + emerald signal",
            Self::ObsidianVoid => "Pure OLED black + crisp high contrast",
            Self::AnimeStudio => "Charcoal studio surfaces + vibrant coral",
            Self::MidnightNord => "Deep Nordic slate blue + frost cyan",
            Self::EspressoWarm => "Rich dark roast walnut + warm amber",
            Self::TokyoDusk => "Indigo twilight slate + electric violet",
            Self::GalleryLight => "Crisp porcelain white + marine blue",
            Self::PaperWarm => "Editorial cream paper + forest pine",
            Self::MineralStone => "Cool mineral stone + deep pine",
        }
    }

    pub fn is_dark(self) -> bool {
        matches!(
            self,
            Self::EvlogNoir
                | Self::PockCarbon
                | Self::ObsidianVoid
                | Self::AnimeStudio
                | Self::MidnightNord
                | Self::EspressoWarm
                | Self::TokyoDusk
        )
    }

    pub fn default_accent(self) -> AccentPreset {
        match self {
            Self::EvlogNoir => AccentPreset::CobaltSignal,
            Self::PockCarbon => AccentPreset::Emerald,
            Self::ObsidianVoid => AccentPreset::Emerald,
            Self::AnimeStudio => AccentPreset::Coral,
            Self::MidnightNord => AccentPreset::Cyan,
            Self::EspressoWarm => AccentPreset::Amber,
            Self::TokyoDusk => AccentPreset::Violet,
            Self::GalleryLight => AccentPreset::Marine,
            Self::PaperWarm => AccentPreset::Pine,
            Self::MineralStone => AccentPreset::Pine,
        }
    }

    /// (canvas, sidebar, surface, text_primary, default_accent) preview colors for preset cards.
    pub fn preview_swatches(self) -> (Hsla, Hsla, Hsla, Hsla, Hsla) {
        let acc = self.default_accent().swatch();
        match self {
            Self::EvlogNoir => (hex(0x09090B), hex(0x060608), hex(0x0E0E12), hex(0xFAFAFA), acc),
            Self::PockCarbon => (hex(0x1B1A19), hex(0x151413), hex(0x22211F), hex(0xF6F4F2), acc),
            Self::ObsidianVoid => (hex(0x0B0C0E), hex(0x070809), hex(0x131518), hex(0xF4F7F6), acc),
            Self::AnimeStudio => (hex(0x252423), hex(0x1F1E1D), hex(0x2E2C2A), hex(0xF6F4F2), acc),
            Self::MidnightNord => (hex(0x0F1520), hex(0x0B1019), hex(0x172030), hex(0xEEF4FC), acc),
            Self::EspressoWarm => (hex(0x181311), hex(0x120E0C), hex(0x231B18), hex(0xF6EFEA), acc),
            Self::TokyoDusk => (hex(0x14121F), hex(0x0F0D18), hex(0x1E1B2E), hex(0xF1EEFC), acc),
            Self::GalleryLight => (hex(0xFAFAF9), hex(0xF3F2F0), hex(0xFFFFFF), hex(0x141312), acc),
            Self::PaperWarm => (hex(0xF6F1E8), hex(0xEDE6DA), hex(0xFDFBF7), hex(0x1E1915), acc),
            Self::MineralStone => (hex(0xF1F3F2), hex(0xE8ECEA), hex(0xFFFFFF), hex(0x121715), acc),
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum AccentPreset {
    CobaltSignal,
    Emerald,
    Coral,
    Amber,
    Marine,
    Cyan,
    Violet,
    Rose,
    Lime,
    Pine,
    Titanium,
}

impl AccentPreset {
    pub const ALL: &'static [AccentPreset] = &[
        AccentPreset::CobaltSignal,
        AccentPreset::Emerald,
        AccentPreset::Coral,
        AccentPreset::Amber,
        AccentPreset::Marine,
        AccentPreset::Cyan,
        AccentPreset::Violet,
        AccentPreset::Rose,
        AccentPreset::Lime,
        AccentPreset::Pine,
        AccentPreset::Titanium,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::CobaltSignal => "Cobalt",
            Self::Emerald => "Emerald",
            Self::Coral => "Coral",
            Self::Amber => "Amber",
            Self::Marine => "Marine",
            Self::Cyan => "Cyan",
            Self::Violet => "Violet",
            Self::Rose => "Rose",
            Self::Lime => "Lime",
            Self::Pine => "Pine",
            Self::Titanium => "Titanium",
        }
    }

    /// (primary_light, hover_light, primary_dark, hover_dark, deep_dark_wash)
    pub fn palette(self) -> (u32, u32, u32, u32, u32) {
        match self {
            Self::CobaltSignal => (0x2853FF, 0x1D44E0, 0x2853FF, 0x4269FF, 0x0E1633),
            Self::Emerald => (0x059669, 0x047857, 0x10B981, 0x34D399, 0x0C221A),
            Self::Coral => (0xE03A3A, 0xC22D2D, 0xFF5252, 0xFF7070, 0x3C2222),
            Self::Amber => (0xC97A10, 0xA8630A, 0xFFA828, 0xFFBC52, 0x382917),
            Self::Marine => (0x1B57E8, 0x1544BC, 0x5AA2FF, 0x82B8FF, 0x18273E),
            Self::Cyan => (0x0891B2, 0x0E7490, 0x22D3EE, 0x67E8F9, 0x122B33),
            Self::Violet => (0x7C3AED, 0x6D28D9, 0xA78BFA, 0xC4B5FD, 0x271E3E),
            Self::Rose => (0xE11D48, 0xBE123C, 0xFB7185, 0xFDA4AF, 0x391A24),
            Self::Lime => (0x65A30D, 0x4D7C0F, 0xA3E635, 0xBEF264, 0x233015),
            Self::Pine => (0x0D6E52, 0x095740, 0x34D399, 0x6EE7B7, 0x142A23),
            Self::Titanium => (0x1C1B1A, 0x2E2C29, 0xF6F4F2, 0xFFFFFF, 0x2F2D2B),
        }
    }

    pub fn swatch(self) -> Hsla {
        let (_, _, dark, _, _) = self.palette();
        hex(dark)
    }

    pub fn hex_str(self) -> &'static str {
        match self {
            Self::CobaltSignal => "#2853FF",
            Self::Emerald => "#10B981",
            Self::Coral => "#FF5252",
            Self::Amber => "#FFA828",
            Self::Marine => "#5AA2FF",
            Self::Cyan => "#22D3EE",
            Self::Violet => "#A78BFA",
            Self::Rose => "#FB7185",
            Self::Lime => "#A3E635",
            Self::Pine => "#34D399",
            Self::Titanium => "#F6F4F2",
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum SurfaceStyle {
    Architectural,
    Glass,
    Minimal,
    HighContrast,
}

impl Default for SurfaceStyle {
    fn default() -> Self {
        Self::Architectural
    }
}

impl SurfaceStyle {
    pub const ALL: &'static [SurfaceStyle] = &[
        SurfaceStyle::Architectural,
        SurfaceStyle::Glass,
        SurfaceStyle::Minimal,
        SurfaceStyle::HighContrast,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Architectural => "Architectural",
            Self::Glass => "Frosted Glass",
            Self::Minimal => "Minimal",
            Self::HighContrast => "High Contrast",
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum FontPairing {
    ModernSans,
    Editorial,
    TechnicalMono,
    #[serde(alias = "Geometric")]
    SystemNative,
}

impl Default for FontPairing {
    fn default() -> Self {
        Self::ModernSans
    }
}

impl FontPairing {
    pub const ALL: &'static [FontPairing] = &[
        FontPairing::ModernSans,
        FontPairing::Editorial,
        FontPairing::SystemNative,
        FontPairing::TechnicalMono,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::ModernSans => "Modern Sans",
            Self::Editorial => "Editorial Serif",
            Self::SystemNative => "Space Grotesk",
            Self::TechnicalMono => "Technical Mono",
        }
    }

    /// (display_font, body_font, mono_font) — all 4 font files are bundled into PockAssets!
    pub fn families(self) -> (&'static str, &'static str, &'static str) {
        match self {
            Self::ModernSans => ("Inter", "Inter", "JetBrains Mono"),
            Self::Editorial => ("Playfair Display", "Inter", "JetBrains Mono"),
            Self::SystemNative => ("Space Grotesk", "Space Grotesk", "JetBrains Mono"),
            Self::TechnicalMono => ("JetBrains Mono", "JetBrains Mono", "JetBrains Mono"),
        }
    }

    pub fn type_scale(self) -> ThemeType {
        match self {
            Self::ModernSans => ThemeType { display: px(24.), heading: px(16.), body: px(14.), sm: px(13.) },
            Self::Editorial => ThemeType { display: px(28.), heading: px(18.), body: px(14.), sm: px(13.) },
            Self::SystemNative => ThemeType { display: px(25.), heading: px(16.5), body: px(14.), sm: px(12.5) },
            Self::TechnicalMono => ThemeType { display: px(21.), heading: px(15.), body: px(13.), sm: px(12.) },
        }
    }
}

/// Structural window chrome & navigation layout.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum ShellLayout {
    Classic,
    RightSidebar,
    TopDock,
    FloatingDock,
    ArcFrame,
    MinimalRail,
}

impl Default for ShellLayout {
    fn default() -> Self {
        Self::Classic
    }
}

impl ShellLayout {
    pub const ALL: &'static [ShellLayout] = &[
        ShellLayout::Classic,
        ShellLayout::RightSidebar,
        ShellLayout::TopDock,
        ShellLayout::FloatingDock,
        ShellLayout::ArcFrame,
        ShellLayout::MinimalRail,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Classic => "Left Sidebar",
            Self::RightSidebar => "Right Sidebar",
            Self::TopDock => "Top Nav Bar",
            Self::FloatingDock => "Floating Dock",
            Self::ArcFrame => "Arc Frame",
            Self::MinimalRail => "Icon Rail",
        }
    }

    pub fn has_sidebar(self) -> bool {
        matches!(self, Self::Classic | Self::RightSidebar | Self::ArcFrame)
    }
}

/// Visual treatment for the sidebar surface (when using a sidebar layout).
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum SidebarMaterial {
    Docked,
    Floating,
    Tinted,
    Translucent,
}

impl Default for SidebarMaterial {
    fn default() -> Self {
        Self::Docked
    }
}

impl SidebarMaterial {
    pub const ALL: &'static [SidebarMaterial] = &[
        SidebarMaterial::Docked,
        SidebarMaterial::Floating,
        SidebarMaterial::Tinted,
        SidebarMaterial::Translucent,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Docked => "Docked",
            Self::Floating => "Floating Card",
            Self::Tinted => "Accent Tint",
            Self::Translucent => "Frosted Glass",
        }
    }
}

/// Workspace brand emblem style (built-in geometric marks or custom uploaded/URL image).
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum LogoMark {
    PockTesseract,
    Monogram,
    Prism,
    Orbit,
    Terminal,
    Aperture,
    Custom,
}

impl Default for LogoMark {
    fn default() -> Self {
        Self::PockTesseract
    }
}

impl LogoMark {
    pub const ALL: &'static [LogoMark] = &[
        LogoMark::PockTesseract,
        LogoMark::Monogram,
        LogoMark::Prism,
        LogoMark::Orbit,
        LogoMark::Terminal,
        LogoMark::Aperture,
        LogoMark::Custom,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::PockTesseract => "Pocket Monolith",
            Self::Monogram => "Monogram",
            Self::Prism => "Prism",
            Self::Orbit => "Orbit",
            Self::Terminal => "Terminal",
            Self::Aperture => "Aperture",
            Self::Custom => "Custom Image",
        }
    }
}

/// Container silhouette for the brand mark.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum LogoShape {
    Rounded,
    Circle,
    Square,
    Bare,
}

impl Default for LogoShape {
    fn default() -> Self {
        Self::Rounded
    }
}

impl LogoShape {
    pub const ALL: &'static [LogoShape] = &[
        LogoShape::Rounded,
        LogoShape::Circle,
        LogoShape::Square,
        LogoShape::Bare,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Rounded => "Rounded",
            Self::Circle => "Circle",
            Self::Square => "Sharp",
            Self::Bare => "Frameless",
        }
    }
}

/// GPU-rendered canvas atmosphere behind the workspace.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum CanvasBackdrop {
    Solid,
    AmbientGlow,
    ArchitecturalGrid,
    DotMatrix,
    EditorialPaper,
    Shader,
}

impl Default for CanvasBackdrop {
    fn default() -> Self {
        Self::Solid
    }
}

impl CanvasBackdrop {
    pub const ALL: &'static [CanvasBackdrop] = &[
        CanvasBackdrop::Solid,
        CanvasBackdrop::AmbientGlow,
        CanvasBackdrop::ArchitecturalGrid,
        CanvasBackdrop::DotMatrix,
        CanvasBackdrop::EditorialPaper,
        CanvasBackdrop::Shader,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Solid => "Solid Matte",
            Self::AmbientGlow => "Aurora Glow",
            Self::ArchitecturalGrid => "Blueprint Grid",
            Self::DotMatrix => "Dot Matrix",
            Self::EditorialPaper => "Warm Daylight",
            Self::Shader => "Live GLSL Shader",
        }
    }
}

/// Real-time WebGL2 GLSL fragment shaders rendered behind the UI.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum ShaderPreset {
    PocketMonolith,
    LiquidAurora,
    PlasmaMesh,
    VoronoiCaustics,
    TopoContours,
    SynthwaveGrid,
    StarfieldWarp,
    CustomGlsl,
}

impl Default for ShaderPreset {
    fn default() -> Self {
        Self::LiquidAurora
    }
}

impl ShaderPreset {
    pub const ALL: &'static [ShaderPreset] = &[
        ShaderPreset::PocketMonolith,
        ShaderPreset::LiquidAurora,
        ShaderPreset::PlasmaMesh,
        ShaderPreset::VoronoiCaustics,
        ShaderPreset::TopoContours,
        ShaderPreset::SynthwaveGrid,
        ShaderPreset::StarfieldWarp,
        ShaderPreset::CustomGlsl,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::PocketMonolith => "Pocket Monolith",
            Self::LiquidAurora => "Liquid Aurora",
            Self::PlasmaMesh => "Plasma Mesh",
            Self::VoronoiCaustics => "Voronoi Caustics",
            Self::TopoContours => "Topo Contours",
            Self::SynthwaveGrid => "Synthwave Grid",
            Self::StarfieldWarp => "Starfield Warp",
            Self::CustomGlsl => "Custom GLSL",
        }
    }

    pub fn default_custom_template() -> &'static str {
        "void mainImage(out vec4 O, in vec2 F) { vec2 p = (F - 0.5 * iResolution.xy) / iResolution.y; float t = iTime * 0.5; float w = sin(p.x * 4.5 + t) * cos(p.y * 3.8 - t * 0.8); float ring = exp(-4.0 * abs(length(p) - 0.34 - 0.07 * w)); O = vec4(mix(iBg, iAccent, clamp(0.18 + 0.62 * ring + 0.14 * w, 0.0, 1.0)), 1.0); }"
    }

    pub fn glsl_source(self) -> &'static str {
        match self {
            Self::PocketMonolith => r#"
float sdRoundBox(vec2 p, vec2 b, float r) {
    vec2 q = abs(p) - b + r;
    return min(max(q.x, q.y), 0.0) + length(max(q, 0.0)) - r;
}
void mainImage(out vec4 fragColor, in vec2 fragCoord) {
    vec2 p = (fragCoord - 0.5 * iResolution.xy) / iResolution.y;
    float t = iTime;
    // Boot progression cycles gracefully every 6s or breathes smoothly after lock
    float boot = clamp(t * 0.72, 0.0, 1.0);
    float ease = 1.0 - pow(1.0 - boot, 4.0);
    float pulse = 0.5 + 0.5 * sin(t * 1.65);

    // Subtle radial vault atmosphere
    float r = length(p);
    vec3 col = iBg;
    col += iAccent * exp(-3.4 * r) * (0.16 + 0.08 * pulse) * ease;

    // Expanding cryptographic calibration rings
    float ring1 = exp(-140.0 * abs(r - (0.31 + 0.015 * sin(t * 1.1))));
    float ring2 = exp(-90.0 * abs(r - fract(t * 0.16) * 0.75)) * (1.0 - fract(t * 0.16));
    col += iAccent * (ring1 * 0.22 + ring2 * 0.18) * ease;

    // Monolith outer squircle frame
    vec2 sp = p / mix(0.86, 1.0, ease);
    float frameD = sdRoundBox(sp, vec2(0.22, 0.22), 0.055);
    float frameFill = smoothstep(0.004, -0.004, frameD);
    float frameEdge = exp(-95.0 * abs(frameD));

    // Chamfered pocket slab SDF (with 45 deg top-right architectural cut)
    float slabBox = sdRoundBox(sp, vec2(0.135, 0.145), 0.028);
    float chamfer = (sp.x + sp.y - 0.195) * 0.7071;
    float slabD = max(slabBox, chamfer);
    float slabFill = smoothstep(0.003, -0.003, slabD);

    // Signature pocket notch & core slit
    float slitW = mix(0.01, 0.095, clamp((t - 0.35) * 1.4, 0.0, 1.0));
    float slitD = sdRoundBox(sp - vec2(0.0, 0.008), vec2(slitW, 0.013), 0.008);
    float coreD = sdRoundBox(sp - vec2(0.0, -0.062), vec2(0.055 * ease, 0.010), 0.006);

    // 45-degree specular shader beam sweeping periodically
    float sweepPos = mod(t * 0.65, 2.4) - 1.2;
    float sweep = exp(-28.0 * abs((sp.x - sp.y) - sweepPos));

    vec3 obsidian = mix(iBg * 0.65, vec3(0.07, 0.085, 0.08), 0.7);
    col = mix(col, obsidian, frameFill * 0.92);
    col += iAccent * frameEdge * (0.28 + 0.35 * sweep);

    // Luminous pocket monolith body in customizable iAccent
    vec3 slabCol = iAccent * (0.85 + 0.25 * (sp.y + 0.2) + 0.45 * sweep);
    col = mix(col, slabCol, slabFill * ease);
    // Cut out recessed pocket notch and light up its core
    float slitMask = smoothstep(0.003, -0.003, slitD);
    float coreMask = smoothstep(0.003, -0.003, coreD);
    col = mix(col, obsidian * 0.5, max(slitMask, coreMask) * slabFill);
    float slitGlow = exp(-48.0 * max(slitD, 0.0)) * (0.55 + 0.45 * pulse);
    col += mix(iAccent, vec3(1.0), 0.45) * slitGlow * 0.65 * ease;

    fragColor = vec4(clamp(col, 0.0, 1.0), 1.0);
}"#,
            Self::LiquidAurora => r#"
float hash(vec2 p){ return fract(sin(dot(p, vec2(127.1, 311.7))) * 43758.5453); }
float noise(vec2 p){
    vec2 i = floor(p), f = fract(p);
    f = f * f * (3.0 - 2.0 * f);
    return mix(mix(hash(i), hash(i + vec2(1.0, 0.0)), f.x),
               mix(hash(i + vec2(0.0, 1.0)), hash(i + vec2(1.0, 1.0)), f.x), f.y);
}
float fbm(vec2 p){
    float v = 0.0, a = 0.5;
    mat2 rot = mat2(0.8, 0.6, -0.6, 0.8);
    for(int i = 0; i < 4; i++){ v += a * noise(p); p = rot * p * 2.02; a *= 0.5; }
    return v;
}
void mainImage(out vec4 fragColor, in vec2 fragCoord) {
    vec2 uv = fragCoord / iResolution.xy;
    vec2 p = (fragCoord - 0.5 * iResolution.xy) / iResolution.y;
    float t = iTime * 0.18;
    vec2 q = vec2(fbm(p * 1.6 + vec2(t, -t * 0.6)), fbm(p * 1.6 + vec2(-t * 0.7, t * 0.9)));
    float f = fbm(p * 2.2 + 1.8 * q + vec2(0.0, t * 0.4));
    vec3 sec = vec3(iAccent.b * 0.85 + 0.15, iAccent.r * 0.55 + 0.2, iAccent.g * 0.9 + 0.1);
    float ribbon = smoothstep(0.32, 0.82, f);
    float glow = smoothstep(0.55, 0.95, f) * (1.0 - 0.55 * length(p));
    vec3 col = mix(iBg, mix(iAccent, sec, uv.x * 0.7 + 0.15), ribbon * (iDark > 0.5 ? 0.58 : 0.36));
    col += iAccent * glow * (iDark > 0.5 ? 0.38 : 0.14);
    fragColor = vec4(clamp(col, 0.0, 1.0), 1.0);
}"#,
            Self::PlasmaMesh => r#"
void mainImage(out vec4 fragColor, in vec2 fragCoord) {
    vec2 uv = fragCoord / iResolution.xy;
    float t = iTime * 0.35;
    vec2 c1 = vec2(0.28 + 0.22 * sin(t * 0.9), 0.32 + 0.20 * cos(t * 0.7));
    vec2 c2 = vec2(0.75 + 0.18 * cos(t * 0.6), 0.68 + 0.22 * sin(t * 0.8));
    vec2 c3 = vec2(0.52 + 0.28 * sin(t * 0.5 + 2.0), 0.25 + 0.22 * cos(t * 1.1));
    float d1 = exp(-3.4 * length(uv - c1));
    float d2 = exp(-3.2 * length(uv - c2));
    float d3 = exp(-3.8 * length(uv - c3));
    vec3 col2 = vec3(iAccent.g * 0.9 + 0.1, iAccent.b * 0.9 + 0.1, iAccent.r * 0.9 + 0.1);
    vec3 col3 = vec3(iAccent.b, iAccent.r * 0.7 + 0.25, iAccent.g * 0.85 + 0.15);
    float k = iDark > 0.5 ? 0.66 : 0.40;
    vec3 col = iBg;
    col = mix(col, iAccent, clamp(d1 * k, 0.0, 0.85));
    col = mix(col, col2, clamp(d2 * k * 0.85, 0.0, 0.8));
    col = mix(col, col3, clamp(d3 * k * 0.7, 0.0, 0.7));
    fragColor = vec4(clamp(col, 0.0, 1.0), 1.0);
}"#,
            Self::VoronoiCaustics => r#"
vec2 hash2(vec2 p){
    p = vec2(dot(p, vec2(127.1, 311.7)), dot(p, vec2(269.5, 183.3)));
    return fract(sin(p) * 43758.5453);
}
void mainImage(out vec4 fragColor, in vec2 fragCoord) {
    vec2 p = (fragCoord / iResolution.y) * 5.2;
    vec2 n = floor(p), f = fract(p);
    float md1 = 8.0, md2 = 8.0;
    float t = iTime * 0.55;
    for(int j = -1; j <= 1; j++) {
        for(int i = -1; i <= 1; i++) {
            vec2 g = vec2(float(i), float(j));
            vec2 o = hash2(n + g);
            o = 0.5 + 0.44 * sin(t + 6.2831 * o);
            vec2 r = g + o - f;
            float d = dot(r, r);
            if(d < md1) { md2 = md1; md1 = d; }
            else if(d < md2) { md2 = d; }
        }
    }
    float edge = smoothstep(0.16, 0.0, sqrt(md2) - sqrt(md1));
    float cell = 1.0 - smoothstep(0.0, 0.75, sqrt(md1));
    float k = iDark > 0.5 ? 1.0 : 0.65;
    vec3 col = mix(iBg, iAccent, (edge * 0.58 + cell * 0.12) * k);
    col += iAccent * pow(edge, 3.0) * 0.35 * k;
    fragColor = vec4(clamp(col, 0.0, 1.0), 1.0);
}"#,
            Self::TopoContours => r#"
float hash(vec2 p){ return fract(sin(dot(p, vec2(127.1, 311.7))) * 43758.5453); }
float noise(vec2 p){
    vec2 i = floor(p), f = fract(p);
    f = f * f * (3.0 - 2.0 * f);
    return mix(mix(hash(i), hash(i + vec2(1.0, 0.0)), f.x),
               mix(hash(i + vec2(0.0, 1.0)), hash(i + vec2(1.0, 1.0)), f.x), f.y);
}
float fbm(vec2 p){
    float v = 0.0, a = 0.5;
    for(int i = 0; i < 4; i++){ v += a * noise(p); p *= 2.05; a *= 0.5; }
    return v;
}
void mainImage(out vec4 fragColor, in vec2 fragCoord) {
    vec2 p = (fragCoord - 0.5 * iResolution.xy) / iResolution.y;
    float t = iTime * 0.08;
    float h = fbm(p * 2.4 + vec2(t, -t * 0.5));
    float bands = h * 18.0;
    float line = 1.0 - smoothstep(0.02, 0.095, abs(fract(bands) - 0.5));
    float major = 1.0 - smoothstep(0.015, 0.065, abs(fract(bands * 0.25) - 0.5));
    vec3 lineCol = mix(iBg, iAccent, iDark > 0.5 ? 0.55 : 0.45);
    vec3 col = mix(iBg, lineCol, line * 0.55);
    col = mix(col, iAccent, major * (iDark > 0.5 ? 0.65 : 0.42));
    fragColor = vec4(clamp(col, 0.0, 1.0), 1.0);
}"#,
            Self::SynthwaveGrid => r#"
void mainImage(out vec4 fragColor, in vec2 fragCoord) {
    vec2 uv = fragCoord / iResolution.xy;
    vec2 p = (fragCoord - 0.5 * iResolution.xy) / iResolution.y;
    float horizon = 0.56;
    vec3 col = iBg;
    if (uv.y < horizon) {
        float h = clamp((horizon - uv.y) / horizon, 0.0, 1.0);
        col = mix(mix(iBg, iAccent, 0.42), iBg * 0.65, pow(h, 0.65));
        vec2 sp = vec2(p.x, (uv.y - (horizon - 0.16)) * (iResolution.y / iResolution.x) * 1.8);
        float sun = smoothstep(0.18, 0.165, length(sp));
        float stripes = smoothstep(0.0, 0.12, sin(uv.y * 95.0 - iTime * 1.2) + 0.55);
        col = mix(col, mix(iAccent, vec3(1.0, 0.72, 0.28), 0.45), sun * stripes * 0.88);
    } else {
        float depth = max(uv.y - horizon + 0.035, 0.01);
        vec2 g = vec2((uv.x - 0.5) / depth * 1.4, 0.75 / depth + iTime * 0.7);
        vec2 grid = abs(fract(g - 0.5) - 0.5) / max(fwidth(g), vec2(0.002));
        float line = 1.0 - min(min(grid.x, grid.y), 1.0);
        float fog = exp(-0.18 / depth);
        col = mix(iBg * 0.82, iAccent, clamp(line * fog * 0.85, 0.0, 1.0));
        col += iAccent * exp(-14.0 * (uv.y - horizon)) * 0.42;
    }
    col *= 0.94 + 0.06 * sin(fragCoord.y * 2.2);
    fragColor = vec4(clamp(col, 0.0, 1.0), 1.0);
}"#,
            Self::StarfieldWarp => r#"
float hash(vec2 p){ return fract(sin(dot(p, vec2(127.1, 311.7))) * 43758.5453123); }
void mainImage(out vec4 fragColor, in vec2 fragCoord) {
    vec2 p = (fragCoord - 0.5 * iResolution.xy) / iResolution.y;
    vec3 col = iBg;
    float t = iTime * 0.22;
    float neb = exp(-2.2 * length(p - vec2(0.18 * sin(t), 0.12 * cos(t * 0.8))));
    col = mix(col, iAccent, neb * (iDark > 0.5 ? 0.30 : 0.15));
    for(int l = 0; l < 3; l++) {
        float fl = float(l) + 1.0;
        vec2 sp = p * (5.0 + fl * 4.0) + vec2(t * fl * 0.65, -t * fl * 0.25);
        vec2 id = floor(sp), gv = fract(sp) - 0.5;
        float r = hash(id + fl * 17.3);
        vec2 off = vec2(r - 0.5, fract(r * 34.1) - 0.5) * 0.65;
        float d = length(gv - off);
        float star = smoothstep(0.065, 0.005, d) * (0.45 + 0.55 * sin(iTime * 2.4 + r * 62.8));
        vec3 sCol = mix(vec3(1.0), iAccent, fract(r * 13.7) * 0.65);
        col += sCol * star * (0.85 / fl);
    }
    fragColor = vec4(clamp(col, 0.0, 1.0), 1.0);
}"#,
            Self::CustomGlsl => Self::default_custom_template(),
        }
    }
}

/// Opacity strength for live GLSL shaders.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum ShaderIntensity {
    Subtle,
    Balanced,
    Vivid,
}

impl Default for ShaderIntensity {
    fn default() -> Self {
        Self::Balanced
    }
}

impl ShaderIntensity {
    pub const ALL: &'static [ShaderIntensity] = &[
        ShaderIntensity::Subtle,
        ShaderIntensity::Balanced,
        ShaderIntensity::Vivid,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Subtle => "Subtle",
            Self::Balanced => "Balanced",
            Self::Vivid => "Vivid",
        }
    }

    pub fn opacity(self) -> f32 {
        match self {
            Self::Subtle => 0.45,
            Self::Balanced => 0.78,
            Self::Vivid => 1.0,
        }
    }
}

/// Card silhouette & chrome geometry in the media grid.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum CardStyle {
    Framed,
    FloatingOverlay,
    Polaroid,
    Neobrutalist,
    Borderless,
}

impl Default for CardStyle {
    fn default() -> Self {
        Self::Framed
    }
}

impl CardStyle {
    pub const ALL: &'static [CardStyle] = &[
        CardStyle::Framed,
        CardStyle::FloatingOverlay,
        CardStyle::Polaroid,
        CardStyle::Neobrutalist,
        CardStyle::Borderless,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Framed => "Framed Card",
            Self::FloatingOverlay => "Cinema Poster",
            Self::Polaroid => "Museum Print",
            Self::Neobrutalist => "Neobrutalist",
            Self::Borderless => "Borderless Wall",
        }
    }
}

/// One-click curated complete Skins that transform layout, backdrop, card silhouette, typography & palette together.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ThemeSkin {
    EvlogNoir,
    VercelMono,
    PockCarbon,
    ArcAurora,
    AtelierMonograph,
    NothingBrutal,
    CinemaObsidian,
    CadBlueprint,
    LiquidPrism,
    RetroTerminal,
}

impl ThemeSkin {
    pub const ALL: &'static [ThemeSkin] = &[
        ThemeSkin::EvlogNoir,
        ThemeSkin::VercelMono,
        ThemeSkin::PockCarbon,
        ThemeSkin::ArcAurora,
        ThemeSkin::AtelierMonograph,
        ThemeSkin::NothingBrutal,
        ThemeSkin::CinemaObsidian,
        ThemeSkin::CadBlueprint,
        ThemeSkin::LiquidPrism,
        ThemeSkin::RetroTerminal,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::EvlogNoir => "Evlog Noir",
            Self::VercelMono => "Vercel Mono",
            Self::PockCarbon => "Pock Emerald",
            Self::ArcAurora => "Arc Aurora",
            Self::AtelierMonograph => "Atelier Monograph",
            Self::NothingBrutal => "Nothing Brutal",
            Self::CinemaObsidian => "Cinema Wall",
            Self::CadBlueprint => "CAD Blueprint",
            Self::LiquidPrism => "Liquid Prism",
            Self::RetroTerminal => "Synthwave Deck",
        }
    }

    pub fn subtitle(self) -> &'static str {
        match self {
            Self::EvlogNoir => "Zinc-950 obsidian · electric cobalt #2853FF · crisp hairlines",
            Self::VercelMono => "Pure monochrome Zinc-950 · white accent · 0px sharp",
            Self::PockCarbon => "Zinc-950 obsidian · emerald monolith · docked",
            Self::ArcAurora => "Floating Arc frame · aurora glow · cinema posters",
            Self::AtelierMonograph => "Top nav bar · warm paper · Polaroid frames · serif",
            Self::NothingBrutal => "56px icon rail · dot matrix · 2px offset shadows",
            Self::CinemaObsidian => "Top nav bar · OLED black · large edge-to-edge posters",
            Self::CadBlueprint => "Slim sidebar · blueprint grid · borderless tiles",
            Self::LiquidPrism => "Floating bottom dock · live Aurora GLSL shader · Orbit mark",
            Self::RetroTerminal => "Right floating sidebar · Synthwave GLSL shader · Terminal mark",
        }
    }

    pub fn apply(self, cfg: &mut ThemeConfig) {
        let brand = cfg.brand_name.clone();
        let scope = cfg.brand_scope.clone();
        let custom_logo = cfg.custom_logo_url.clone();
        let custom_glsl = cfg.custom_shader_glsl.clone();
        let saved_icon_pack = cfg.icon_pack;
        let saved_hidden_nav = cfg.hidden_nav_tabs.clone();
        let saved_nav_nested = cfg.nav_nested;
        let saved_collapsed_nav = cfg.collapsed_nav_groups.clone();
        let saved_show_servers = cfg.show_sidebar_servers;
        let saved_show_pins = cfg.show_sidebar_pins;
        *cfg = match self {
            Self::EvlogNoir => ThemeConfig::default(),
            Self::VercelMono => ThemeConfig {
                preset: ThemePreset::EvlogNoir,
                accent: AccentPreset::Titanium,
                radius: RadiusScale::Crisp,
                border_contrast: BorderContrast::Crisp,
                button_style: ButtonStyle::Flat,
                ..ThemeConfig::default()
            },
            Self::PockCarbon => ThemeConfig {
                preset: ThemePreset::EvlogNoir,
                accent: AccentPreset::Emerald,
                radius: RadiusScale::Sharp,
                border_contrast: BorderContrast::Hairline,
                button_style: ButtonStyle::Flat,
                ..ThemeConfig::default()
            },
            Self::ArcAurora => ThemeConfig {
                preset: ThemePreset::TokyoDusk,
                accent: AccentPreset::Violet,
                custom_accent_hex: Some("#A855F7".into()),
                surface_style: SurfaceStyle::Glass,
                font_pairing: FontPairing::SystemNative,
                shell_layout: ShellLayout::ArcFrame,
                sidebar_material: SidebarMaterial::Translucent,
                logo_mark: LogoMark::Prism,
                backdrop: CanvasBackdrop::AmbientGlow,
                card_style: CardStyle::FloatingOverlay,
                radius: RadiusScale::Rounded,
                density: Density::Comfortable,
                card_size: CardSize::Standard,
                sidebar_style: SidebarStyle::Standard,
                motion: MotionProfile::Fluid,
                ..ThemeConfig::default()
            },
            Self::AtelierMonograph => ThemeConfig {
                preset: ThemePreset::PaperWarm,
                accent: AccentPreset::Pine,
                surface_style: SurfaceStyle::Minimal,
                font_pairing: FontPairing::Editorial,
                shell_layout: ShellLayout::TopDock,
                logo_mark: LogoMark::Monogram,
                logo_shape: LogoShape::Circle,
                backdrop: CanvasBackdrop::EditorialPaper,
                card_style: CardStyle::Polaroid,
                radius: RadiusScale::Sharp,
                density: Density::Spacious,
                card_size: CardSize::Large,
                motion: MotionProfile::Fluid,
                ..ThemeConfig::default()
            },
            Self::NothingBrutal => ThemeConfig {
                preset: ThemePreset::PaperWarm,
                accent: AccentPreset::Coral,
                custom_accent_hex: Some("#FF4D00".into()),
                custom_canvas_hex: Some("#F2ECE1".into()),
                surface_style: SurfaceStyle::HighContrast,
                font_pairing: FontPairing::TechnicalMono,
                shell_layout: ShellLayout::MinimalRail,
                logo_mark: LogoMark::Terminal,
                logo_shape: LogoShape::Square,
                backdrop: CanvasBackdrop::DotMatrix,
                card_style: CardStyle::Neobrutalist,
                radius: RadiusScale::Sharp,
                density: Density::Compact,
                card_size: CardSize::Standard,
                sidebar_style: SidebarStyle::Compact,
                motion: MotionProfile::Snappy,
                ..ThemeConfig::default()
            },
            Self::CinemaObsidian => ThemeConfig {
                preset: ThemePreset::ObsidianVoid,
                accent: AccentPreset::Cyan,
                surface_style: SurfaceStyle::Glass,
                font_pairing: FontPairing::SystemNative,
                shell_layout: ShellLayout::TopDock,
                logo_mark: LogoMark::Aperture,
                backdrop: CanvasBackdrop::AmbientGlow,
                card_style: CardStyle::FloatingOverlay,
                radius: RadiusScale::Balanced,
                density: Density::Comfortable,
                card_size: CardSize::Large,
                motion: MotionProfile::Fluid,
                show_file_meta: false,
                ..ThemeConfig::default()
            },
            Self::CadBlueprint => ThemeConfig {
                preset: ThemePreset::MidnightNord,
                accent: AccentPreset::Amber,
                surface_style: SurfaceStyle::Architectural,
                font_pairing: FontPairing::TechnicalMono,
                shell_layout: ShellLayout::Classic,
                sidebar_material: SidebarMaterial::Docked,
                logo_mark: LogoMark::Prism,
                logo_shape: LogoShape::Square,
                backdrop: CanvasBackdrop::ArchitecturalGrid,
                card_style: CardStyle::Borderless,
                radius: RadiusScale::Sharp,
                density: Density::Compact,
                card_size: CardSize::Compact,
                sidebar_style: SidebarStyle::Compact,
                motion: MotionProfile::Snappy,
                ..ThemeConfig::default()
            },
            Self::LiquidPrism => ThemeConfig {
                preset: ThemePreset::MidnightNord,
                accent: AccentPreset::Cyan,
                custom_accent_hex: Some("#38BDF8".into()),
                surface_style: SurfaceStyle::Glass,
                font_pairing: FontPairing::SystemNative,
                shell_layout: ShellLayout::FloatingDock,
                logo_mark: LogoMark::Orbit,
                logo_shape: LogoShape::Circle,
                backdrop: CanvasBackdrop::Shader,
                shader_preset: ShaderPreset::LiquidAurora,
                shader_intensity: ShaderIntensity::Vivid,
                card_style: CardStyle::FloatingOverlay,
                radius: RadiusScale::Rounded,
                density: Density::Comfortable,
                card_size: CardSize::Standard,
                motion: MotionProfile::Fluid,
                ..ThemeConfig::default()
            },
            Self::RetroTerminal => ThemeConfig {
                preset: ThemePreset::TokyoDusk,
                accent: AccentPreset::Rose,
                custom_accent_hex: Some("#FF2E93".into()),
                surface_style: SurfaceStyle::Glass,
                font_pairing: FontPairing::TechnicalMono,
                shell_layout: ShellLayout::RightSidebar,
                sidebar_material: SidebarMaterial::Floating,
                logo_mark: LogoMark::Terminal,
                logo_shape: LogoShape::Square,
                backdrop: CanvasBackdrop::Shader,
                shader_preset: ShaderPreset::SynthwaveGrid,
                shader_intensity: ShaderIntensity::Balanced,
                card_style: CardStyle::Framed,
                radius: RadiusScale::Sharp,
                density: Density::Compact,
                card_size: CardSize::Standard,
                sidebar_style: SidebarStyle::Compact,
                motion: MotionProfile::Snappy,
                ..ThemeConfig::default()
            },
        };
        cfg.brand_name = brand;
        cfg.brand_scope = scope;
        cfg.custom_logo_url = custom_logo;
        cfg.custom_shader_glsl = custom_glsl;
        cfg.icon_pack = saved_icon_pack;
        cfg.hidden_nav_tabs = saved_hidden_nav;
        cfg.nav_nested = saved_nav_nested;
        cfg.collapsed_nav_groups = saved_collapsed_nav;
        cfg.show_sidebar_servers = saved_show_servers;
        cfg.show_sidebar_pins = saved_show_pins;
    }
}

/// Global vector icon pack styling applied live across every icon in Pock Drive.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub enum IconPack {
    Lucide,
    Minimal,
    Bold,
    Duotone,
    Sharp,
    Solid,
}

impl Default for IconPack {
    fn default() -> Self {
        Self::Lucide
    }
}

impl IconPack {
    pub const ALL: &'static [IconPack] = &[
        IconPack::Lucide,
        IconPack::Minimal,
        IconPack::Bold,
        IconPack::Duotone,
        IconPack::Sharp,
        IconPack::Solid,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Lucide => "Lucide",
            Self::Minimal => "Hairline",
            Self::Bold => "Bold",
            Self::Duotone => "Duotone",
            Self::Sharp => "Brutalist",
            Self::Solid => "Solid",
        }
    }

    pub fn desc(self) -> &'static str {
        match self {
            Self::Lucide => "Balanced 1.65px strokes",
            Self::Minimal => "Ultra-thin 1.15px lines",
            Self::Bold => "Heavy 2.35px contrast",
            Self::Duotone => "Tinted two-tone fill",
            Self::Sharp => "Square miter edges",
            Self::Solid => "High-contrast filled",
        }
    }

    pub fn slug(self) -> &'static str {
        match self {
            Self::Lucide => "lucide",
            Self::Minimal => "minimal",
            Self::Bold => "bold",
            Self::Duotone => "duotone",
            Self::Sharp => "sharp",
            Self::Solid => "solid",
        }
    }

    pub fn from_u8(v: u8) -> Self {
        match v {
            1 => Self::Minimal,
            2 => Self::Bold,
            3 => Self::Duotone,
            4 => Self::Sharp,
            5 => Self::Solid,
            _ => Self::Lucide,
        }
    }

    pub fn to_u8(self) -> u8 {
        match self {
            Self::Lucide => 0,
            Self::Minimal => 1,
            Self::Bold => 2,
            Self::Duotone => 3,
            Self::Sharp => 4,
            Self::Solid => 5,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum CardSize {
    Compact,
    Standard,
    Large,
}

impl Default for CardSize {
    fn default() -> Self {
        Self::Standard
    }
}

impl CardSize {
    pub const ALL: &'static [CardSize] = &[CardSize::Compact, CardSize::Standard, CardSize::Large];

    pub fn label(self) -> &'static str {
        match self {
            Self::Compact => "Compact",
            Self::Standard => "Standard",
            Self::Large => "Cinema",
        }
    }

    pub fn grid_target_width(self, is_phone: bool) -> f32 {
        if is_phone {
            return match self {
                Self::Compact => 140.,
                Self::Standard => 165.,
                Self::Large => 200.,
            };
        }
        match self {
            Self::Compact => 192.,
            Self::Standard => 248.,
            Self::Large => 320.,
        }
    }

    pub fn card_height(self) -> f32 {
        match self {
            Self::Compact => 188.,
            Self::Standard => 222.,
            Self::Large => 264.,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum SidebarStyle {
    Compact,
    Standard,
    Wide,
}

impl Default for SidebarStyle {
    fn default() -> Self {
        Self::Standard
    }
}

impl SidebarStyle {
    pub const ALL: &'static [SidebarStyle] = &[
        SidebarStyle::Compact,
        SidebarStyle::Standard,
        SidebarStyle::Wide,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Compact => "Slim",
            Self::Standard => "Standard",
            Self::Wide => "Wide",
        }
    }

    pub fn width_px(self) -> f32 {
        match self {
            Self::Compact => 204.,
            Self::Standard => 236.,
            Self::Wide => 272.,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum RadiusScale {
    Crisp,
    Sharp,
    Subtle,
    Balanced,
    Rounded,
}

impl RadiusScale {
    pub const ALL: &'static [RadiusScale] = &[
        RadiusScale::Crisp,
        RadiusScale::Sharp,
        RadiusScale::Subtle,
        RadiusScale::Balanced,
        RadiusScale::Rounded,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Crisp => "0px Crisp",
            Self::Sharp => "Sharp",
            Self::Subtle => "Subtle",
            Self::Balanced => "Balanced",
            Self::Rounded => "Rounded",
        }
    }

    /// (sm, md, lg, xl) in px
    pub fn values(self) -> (f32, f32, f32, f32) {
        match self {
            Self::Crisp => (0., 0., 2., 4.),
            Self::Sharp => (2., 4., 6., 8.),
            Self::Subtle => (4., 6., 9., 12.),
            Self::Balanced => (7., 10., 14., 18.),
            Self::Rounded => (10., 14., 20., 26.),
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum Density {
    Compact,
    Comfortable,
    Spacious,
}

impl Density {
    pub const ALL: &'static [Density] = &[
        Density::Compact,
        Density::Comfortable,
        Density::Spacious,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Compact => "Compact",
            Self::Comfortable => "Comfortable",
            Self::Spacious => "Spacious",
        }
    }

    pub fn scale(self) -> f32 {
        match self {
            Self::Compact => 0.86,
            Self::Comfortable => 1.0,
            Self::Spacious => 1.16,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum MotionProfile {
    Snappy,
    Fluid,
    Reduced,
}

impl MotionProfile {
    pub const ALL: &'static [MotionProfile] = &[
        MotionProfile::Snappy,
        MotionProfile::Fluid,
        MotionProfile::Reduced,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Snappy => "Snappy",
            Self::Fluid => "Fluid",
            Self::Reduced => "Reduced",
        }
    }

    pub fn duration_scale(self) -> f32 {
        match self {
            Self::Snappy => 0.78,
            Self::Fluid => 1.12,
            Self::Reduced => 0.0,
        }
    }
}

fn default_true() -> bool {
    true
}


/// Fine-grained architectural border sharpness control.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub enum BorderContrast {
    Stealth,
    #[default]
    Hairline,
    Crisp,
    Wireframe,
}

impl BorderContrast {
    pub const ALL: &'static [BorderContrast] = &[
        BorderContrast::Stealth,
        BorderContrast::Hairline,
        BorderContrast::Crisp,
        BorderContrast::Wireframe,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Stealth => "Stealth",
            Self::Hairline => "Hairline",
            Self::Crisp => "Crisp",
            Self::Wireframe => "Wireframe",
        }
    }
}

/// Primary CTA button rendering treatment.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub enum ButtonStyle {
    #[default]
    Flat,
    Gradient,
    Outline,
}

impl ButtonStyle {
    pub const ALL: &'static [ButtonStyle] = &[
        ButtonStyle::Flat,
        ButtonStyle::Gradient,
        ButtonStyle::Outline,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Self::Flat => "Solid Flat",
            Self::Gradient => "Depth Gradient",
            Self::Outline => "Wireframe",
        }
    }
}

/// Serializable white-label & personal theme configuration.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct ThemeConfig {
    pub brand_name: String,
    pub brand_scope: String,
    pub preset: ThemePreset,
    pub accent: AccentPreset,
    pub custom_accent_hex: Option<String>,
    pub custom_canvas_hex: Option<String>,
    pub custom_surface_hex: Option<String>,
    pub border_contrast: BorderContrast,
    pub button_style: ButtonStyle,
    pub surface_style: SurfaceStyle,
    pub font_pairing: FontPairing,
    pub shell_layout: ShellLayout,
    pub sidebar_material: SidebarMaterial,
    pub logo_mark: LogoMark,
    pub logo_shape: LogoShape,
    pub custom_logo_url: Option<String>,
    pub backdrop: CanvasBackdrop,
    pub shader_preset: ShaderPreset,
    pub shader_intensity: ShaderIntensity,
    pub custom_shader_glsl: Option<String>,
    pub card_style: CardStyle,
    pub radius: RadiusScale,
    pub density: Density,
    pub card_size: CardSize,
    pub sidebar_style: SidebarStyle,
    pub motion: MotionProfile,
    #[serde(default = "default_true")]
    pub show_file_meta: bool,
    #[serde(default)]
    pub icon_pack: IconPack,
    #[serde(default)]
    pub hidden_nav_tabs: Vec<String>,
    #[serde(default)]
    pub nav_nested: bool,
    #[serde(default)]
    pub collapsed_nav_groups: Vec<String>,
    #[serde(default = "default_true")]
    pub show_sidebar_servers: bool,
    #[serde(default = "default_true")]
    pub show_sidebar_pins: bool,
}

impl Default for ThemeConfig {
    fn default() -> Self {
        Self {
            brand_name: "pock".into(),
            brand_scope: "drive".into(),
            preset: ThemePreset::EvlogNoir,
            accent: AccentPreset::CobaltSignal,
            custom_accent_hex: None,
            custom_canvas_hex: None,
            custom_surface_hex: None,
            border_contrast: BorderContrast::Hairline,
            button_style: ButtonStyle::Flat,
            surface_style: SurfaceStyle::Architectural,
            font_pairing: FontPairing::ModernSans,
            shell_layout: ShellLayout::Classic,
            sidebar_material: SidebarMaterial::Docked,
            logo_mark: LogoMark::PockTesseract,
            logo_shape: LogoShape::Rounded,
            custom_logo_url: None,
            backdrop: CanvasBackdrop::Solid,
            shader_preset: ShaderPreset::LiquidAurora,
            shader_intensity: ShaderIntensity::Balanced,
            custom_shader_glsl: None,
            card_style: CardStyle::Framed,
            radius: RadiusScale::Subtle,
            density: Density::Comfortable,
            card_size: CardSize::Standard,
            sidebar_style: SidebarStyle::Standard,
            motion: MotionProfile::Snappy,
            show_file_meta: true,
            icon_pack: IconPack::Lucide,
            hidden_nav_tabs: Vec::new(),
            nav_nested: false,
            collapsed_nav_groups: Vec::new(),
            show_sidebar_servers: true,
            show_sidebar_pins: true,
        }
    }
}

impl ThemeConfig {
    pub fn is_nav_tab_hidden(&self, slug: &str) -> bool {
        slug != "drive" && self.hidden_nav_tabs.iter().any(|s| s == slug)
    }

    pub fn toggle_nav_tab(&mut self, slug: &str) {
        if slug == "drive" {
            return;
        }
        if let Some(pos) = self.hidden_nav_tabs.iter().position(|s| s == slug) {
            self.hidden_nav_tabs.remove(pos);
        } else {
            self.hidden_nav_tabs.push(slug.to_string());
        }
    }

    pub fn is_nav_group_collapsed(&self, group: &str) -> bool {
        self.collapsed_nav_groups.iter().any(|g| g == group)
    }

    pub fn toggle_nav_group(&mut self, group: &str) {
        if let Some(pos) = self.collapsed_nav_groups.iter().position(|g| g == group) {
            self.collapsed_nav_groups.remove(pos);
        } else {
            self.collapsed_nav_groups.push(group.to_string());
        }
    }

    pub fn to_pretty_json(&self) -> String {
        serde_json::to_string_pretty(self).unwrap_or_default()
    }

    pub fn from_json(raw: &str) -> Result<Self, String> {
        serde_json::from_str::<Self>(raw.trim()).map_err(|e| format!("Invalid theme JSON: {e}"))
    }
}

/// Parse a 6-digit hex color string like `"#14DC94"` or `"14dc94"` into `0xRRGGBB`.
pub fn parse_hex_rgb(raw: &str) -> Option<u32> {
    let clean = raw.trim().trim_start_matches('#');
    if clean.len() == 6 {
        u32::from_str_radix(clean, 16).ok()
    } else if clean.len() == 3 {
        let mut expanded = String::with_capacity(6);
        for ch in clean.chars() {
            expanded.push(ch);
            expanded.push(ch);
        }
        u32::from_str_radix(&expanded, 16).ok()
    } else {
        None
    }
}

pub fn format_hex_rgb(v: u32) -> String {
    format!("#{:06X}", v & 0x00FF_FFFF)
}

fn relative_luminance(rgb_u32: u32) -> f32 {
    let r = ((rgb_u32 >> 16) & 0xFF) as f32 / 255.0;
    let g = ((rgb_u32 >> 8) & 0xFF) as f32 / 255.0;
    let b = (rgb_u32 & 0xFF) as f32 / 255.0;
    let lin = |c: f32| if c <= 0.03928 { c / 12.92 } else { ((c + 0.055) / 1.055).powf(2.4) };
    0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b)
}

fn shift_rgb(rgb_u32: u32, delta: f32) -> Hsla {
    let base = hex(rgb_u32);
    let target = if delta >= 0.0 { hex(0xFFFFFF) } else { hex(0x000000) };
    lerp_color(base, target, delta.abs().clamp(0.0, 1.0))
}

/// Strict 3-size body typography scale (+ architectural display scale).
#[derive(Clone, Copy, Debug)]
pub struct ThemeType {
    pub display: Pixels,
    pub heading: Pixels,
    pub body: Pixels,
    pub sm: Pixels,
}

#[derive(Clone, Debug)]
pub struct ThemeRadii {
    pub sm: Pixels,
    pub md: Pixels,
    pub lg: Pixels,
    pub xl: Pixels,
    pub pill: Pixels,
}

#[derive(Clone, Debug)]
pub struct Theme {
    pub config: ThemeConfig,
    pub is_dark: bool,

    // Surfaces
    pub bg_canvas: Hsla,
    pub bg_sidebar: Hsla,
    pub bg_surface: Hsla,
    pub bg_surface_elevated: Hsla,
    pub bg_surface_hover: Hsla,
    pub bg_surface_active: Hsla,
    pub bg_inset: Hsla,
    pub bg_backdrop: Hsla,

    // Hairline borders
    pub border_subtle: Hsla,
    pub border_default: Hsla,
    pub border_strong: Hsla,
    pub border_rim: Hsla,

    // Text (WCAG AA compliant contrast)
    pub text_primary: Hsla,
    pub text_secondary: Hsla,
    pub text_muted: Hsla,

    // Brand Accent + sculptural deep tonal wash
    pub accent: Hsla,
    pub accent_hover: Hsla,
    pub accent_soft: Hsla,
    pub accent_surface: Hsla,
    pub accent_border: Hsla,
    pub accent_fg: Hsla,

    // Semantic Tones
    pub success: Hsla,
    pub success_soft: Hsla,
    pub warning: Hsla,
    pub warning_soft: Hsla,
    pub danger: Hsla,
    pub danger_soft: Hsla,
    pub info: Hsla,
    pub info_soft: Hsla,

    // Metrics & font pairing
    pub ty: ThemeType,
    pub radii: ThemeRadii,
    pub density_scale: f32,
    pub motion_scale: f32,
    pub font_display: &'static str,
    pub font_family: &'static str,
    pub font_mono: &'static str,
}

impl Theme {
    pub fn from_config(config: ThemeConfig) -> Self {
        crate::icon::set_active_icon_pack(config.icon_pack);
        let custom_canvas = config.custom_canvas_hex.as_deref().and_then(parse_hex_rgb);
        let is_dark = match custom_canvas {
            Some(c) => relative_luminance(c) < 0.36,
            None => config.preset.is_dark(),
        };

        let (
            mut bg_canvas,
            mut bg_sidebar,
            mut bg_surface,
            mut bg_surface_elevated,
            mut bg_surface_hover,
            mut bg_surface_active,
            mut bg_inset,
            mut border_subtle,
            mut border_default,
            mut border_strong,
            mut border_rim,
            mut text_primary,
            mut text_secondary,
            mut text_muted,
        ) = if let Some(c) = custom_canvas {
            if is_dark {
                (
                    hex(c),
                    shift_rgb(c, -0.22),
                    shift_rgb(c, 0.05),
                    shift_rgb(c, 0.10),
                    shift_rgb(c, 0.13),
                    shift_rgb(c, 0.18),
                    shift_rgb(c, -0.32),
                    shift_rgb(c, 0.11),
                    shift_rgb(c, 0.18),
                    shift_rgb(c, 0.28),
                    rgba_hex(0xFFFFFF12),
                    hex(0xF5F6F7),
                    hex(0xBFC4C8),
                    hex(0x838A90),
                )
            } else {
                (
                    hex(c),
                    shift_rgb(c, -0.04),
                    shift_rgb(c, 0.35),
                    hex(0xFFFFFF),
                    shift_rgb(c, -0.06),
                    shift_rgb(c, -0.10),
                    shift_rgb(c, -0.07),
                    shift_rgb(c, -0.10),
                    shift_rgb(c, -0.16),
                    shift_rgb(c, -0.26),
                    rgba_hex(0x00000008),
                    hex(0x141516),
                    hex(0x4C5056),
                    hex(0x767B82),
                )
            }
        } else {
            match config.preset {
                ThemePreset::EvlogNoir => (
                    hex(0x09090B), // Zinc-950 deep obsidian canvas
                    hex(0x060608), // Pitch docked rail
                    hex(0x0E0E12), // Clean architectural panel
                    hex(0x14141A), // Elevated popover / active card
                    hex(0x191921), // Subtle cool hover
                    hex(0x21212B), // Active press
                    hex(0x07070A), // Recessed terminal input
                    hex(0x1C1C23), // Precision 1px hairline
                    hex(0x272730), // Default architectural border
                    hex(0x3E3E4B), // Crisp focus/hover border
                    rgba_hex(0xFFFFFF0E),
                    hex(0xFAFAFA), // Crisp off-white primary text
                    hex(0xA1A1AA), // Cool zinc-400 secondary text
                    hex(0x686875), // Calm muted metadata
                ),
                ThemePreset::PockCarbon => (
                    hex(0x1B1A19),
                    hex(0x151413),
                    hex(0x22211F),
                    hex(0x2A2927),
                    hex(0x2E2C2A),
                    hex(0x363431),
                    hex(0x131211),
                    hex(0x2B2927),
                    hex(0x393633),
                    hex(0x524E4A),
                    rgba_hex(0xFFFFFF10),
                    hex(0xF6F4F2),
                    hex(0xC2BFBA),
                    hex(0x88847F),
                ),
                ThemePreset::ObsidianVoid => (
                    hex(0x0B0C0E),
                    hex(0x070809),
                    hex(0x131518),
                    hex(0x1A1D21),
                    hex(0x1F2328),
                    hex(0x272C33),
                    hex(0x050607),
                    hex(0x1E2228),
                    hex(0x2B313A),
                    hex(0x414954),
                    rgba_hex(0xFFFFFF12),
                    hex(0xF4F7F6),
                    hex(0xB6C0BE),
                    hex(0x788482),
                ),
                ThemePreset::AnimeStudio => (
                    hex(0x252423),
                    hex(0x1F1E1D),
                    hex(0x2E2C2A),
                    hex(0x363431),
                    hex(0x3B3835),
                    hex(0x45413E),
                    hex(0x191817),
                    hex(0x393633),
                    hex(0x4A4642),
                    hex(0x635E59),
                    rgba_hex(0xFFFFFF12),
                    hex(0xF6F4F2),
                    hex(0xC6C2BD),
                    hex(0x8F8A84),
                ),
                ThemePreset::MidnightNord => (
                    hex(0x0F1520),
                    hex(0x0B1019),
                    hex(0x172030),
                    hex(0x1F2B3F),
                    hex(0x233147),
                    hex(0x2C3D57),
                    hex(0x080C14),
                    hex(0x212E42),
                    hex(0x2E405C),
                    hex(0x445B7F),
                    rgba_hex(0xB4D4FF14),
                    hex(0xEEF4FC),
                    hex(0xB2C3DA),
                    hex(0x778CA8),
                ),
                ThemePreset::EspressoWarm => (
                    hex(0x181311),
                    hex(0x120E0C),
                    hex(0x231B18),
                    hex(0x2D231F),
                    hex(0x332823),
                    hex(0x3E312B),
                    hex(0x0E0B09),
                    hex(0x302520),
                    hex(0x42342D),
                    hex(0x5E4A40),
                    rgba_hex(0xFFE8D612),
                    hex(0xF6EFEA),
                    hex(0xC8B8AD),
                    hex(0x8F7E73),
                ),
                ThemePreset::TokyoDusk => (
                    hex(0x14121F),
                    hex(0x0F0D18),
                    hex(0x1E1B2E),
                    hex(0x27233B),
                    hex(0x2C2843),
                    hex(0x363152),
                    hex(0x0B0A12),
                    hex(0x2A2640),
                    hex(0x3B3559),
                    hex(0x534B7D),
                    rgba_hex(0xD8CCFF14),
                    hex(0xF1EEFC),
                    hex(0xBDB7D9),
                    hex(0x847DA6),
                ),
                ThemePreset::GalleryLight => (
                    hex(0xFAFAF9),
                    hex(0xF3F2F0),
                    hex(0xFFFFFF),
                    hex(0xFFFFFF),
                    hex(0xF0EFEC),
                    hex(0xE6E4E0),
                    hex(0xF1F0ED),
                    hex(0xE6E4E0),
                    hex(0xD4D1CB),
                    hex(0xB8B4AC),
                    rgba_hex(0x00000008),
                    hex(0x141312),
                    hex(0x4E4C49),
                    hex(0x7D7A74),
                ),
                ThemePreset::PaperWarm => (
                    hex(0xF6F1E8),
                    hex(0xEDE6DA),
                    hex(0xFDFBF7),
                    hex(0xFFFFFF),
                    hex(0xEAE2D5),
                    hex(0xDFD5C5),
                    hex(0xEAE3D7),
                    hex(0xDFD6C7),
                    hex(0xCCC1AE),
                    hex(0xB0A28C),
                    rgba_hex(0x3B28140A),
                    hex(0x1E1915),
                    hex(0x574D43),
                    hex(0x86796C),
                ),
                ThemePreset::MineralStone => (
                    hex(0xF1F3F2),
                    hex(0xE8ECEA),
                    hex(0xFFFFFF),
                    hex(0xFFFFFF),
                    hex(0xE6EBEA),
                    hex(0xDAE1DF),
                    hex(0xE9EEEC),
                    hex(0xD9E0DE),
                    hex(0xC3CDCA),
                    hex(0xA4B1AD),
                    rgba_hex(0x00000008),
                    hex(0x121715),
                    hex(0x44504B),
                    hex(0x717E79),
                ),
            }
        };

        // Accent resolution: custom hex overrides preset swatch with auto-WCAG contrast!
        let custom_acc = config.custom_accent_hex.as_deref().and_then(parse_hex_rgb);
        let (accent, accent_hover, accent_fg, accent_surface) = if let Some(acc_rgb) = custom_acc {
            let acc = hex(acc_rgb);
            let hover = shift_rgb(acc_rgb, if is_dark { 0.16 } else { -0.14 });
            let fg = if relative_luminance(acc_rgb) > 0.42 {
                hex(0x090D0B)
            } else {
                hex(0xFFFFFF)
            };
            let surf = if is_dark {
                lerp_color(bg_canvas, acc, 0.18)
            } else {
                with_alpha(acc, 0.10)
            };
            (acc, hover, fg, surf)
        } else {
            let (acc_l, acc_hl, acc_d, acc_hd, dark_wash) = config.accent.palette();
            let chosen_rgb = if is_dark { acc_d } else { acc_l };
            let acc = hex(chosen_rgb);
            let hover = hex(if is_dark { acc_hd } else { acc_hl });
            let fg = if relative_luminance(chosen_rgb) > 0.42 {
                hex(0x090D0B)
            } else {
                hex(0xFFFFFF)
            };
            let surf = if is_dark {
                hex(dark_wash)
            } else {
                with_alpha(acc, 0.09)
            };
            (acc, hover, fg, surf)
        };

        let accent_soft = with_alpha(accent, if is_dark { 0.15 } else { 0.10 });
        let accent_border = with_alpha(accent, if is_dark { 0.44 } else { 0.32 });

        // Optional independent custom surface color override
        if let Some(surf_rgb) = config.custom_surface_hex.as_deref().and_then(parse_hex_rgb) {
            bg_surface = hex(surf_rgb);
            bg_surface_elevated = shift_rgb(surf_rgb, if is_dark { 0.06 } else { -0.02 });
            bg_surface_hover = shift_rgb(surf_rgb, if is_dark { 0.10 } else { -0.05 });
            bg_surface_active = shift_rgb(surf_rgb, if is_dark { 0.15 } else { -0.09 });
        }

        // Apply BorderContrast fine-tuning
        match config.border_contrast {
            BorderContrast::Stealth => {
                border_subtle = with_alpha(border_subtle, 0.35);
                border_default = with_alpha(border_default, 0.55);
            }
            BorderContrast::Hairline => {}
            BorderContrast::Crisp => {
                border_subtle = border_default;
                border_default = border_strong;
            }
            BorderContrast::Wireframe => {
                border_subtle = border_strong;
                border_default = with_alpha(text_secondary, 0.45);
                border_strong = with_alpha(text_primary, 0.65);
            }
        }

        // Apply SurfaceStyle material modifiers
        match config.surface_style {
            SurfaceStyle::Architectural => {}
            SurfaceStyle::Glass => {
                bg_surface = with_alpha(bg_surface, if is_dark { 0.74 } else { 0.78 });
                bg_surface_elevated = with_alpha(bg_surface_elevated, if is_dark { 0.82 } else { 0.86 });
                bg_sidebar = with_alpha(bg_sidebar, if is_dark { 0.86 } else { 0.88 });
                border_rim = if is_dark { rgba_hex(0xFFFFFF24) } else { rgba_hex(0xFFFFFFB0) };
                border_subtle = with_alpha(border_default, if is_dark { 0.72 } else { 0.65 });
            }
            SurfaceStyle::Minimal => {
                bg_sidebar = bg_canvas;
                border_subtle = with_alpha(border_subtle, 0.45);
                border_default = with_alpha(border_default, 0.65);
            }
            SurfaceStyle::HighContrast => {
                border_subtle = border_default;
                border_default = border_strong;
                border_strong = if is_dark { hex(0xA1A8A6) } else { hex(0x454A48) };
                text_primary = if is_dark { hex(0xFFFFFF) } else { hex(0x000000) };
                text_secondary = if is_dark { hex(0xE2E6E5) } else { hex(0x262928) };
                text_muted = if is_dark { hex(0xAEB6B4) } else { hex(0x525856) };
            }
        }

        let (r_sm, r_md, r_lg, r_xl) = config.radius.values();
        let (success, warning, danger, info) = if is_dark {
            (hex(0x22C55E), hex(0xF59E0B), hex(0xF87171), hex(0x38BDF8))
        } else {
            (hex(0x15803D), hex(0xB45309), hex(0xDC2626), hex(0x0284C7))
        };
        let soft_a = if is_dark { 0.16 } else { 0.10 };
        let (font_display, font_family, font_mono) = config.font_pairing.families();

        Self {
            is_dark,
            bg_canvas,
            bg_sidebar,
            bg_surface,
            bg_surface_elevated,
            bg_surface_hover,
            bg_surface_active,
            bg_inset,
            bg_backdrop: rgba_hex(if is_dark { 0x050505B8 } else { 0x0F172A5E }),
            border_subtle,
            border_default,
            border_strong,
            border_rim,
            text_primary,
            text_secondary,
            text_muted,
            accent,
            accent_hover,
            accent_soft,
            accent_surface,
            accent_border,
            accent_fg,
            success,
            success_soft: with_alpha(success, soft_a),
            warning,
            warning_soft: with_alpha(warning, soft_a),
            danger,
            danger_soft: with_alpha(danger, soft_a),
            info,
            info_soft: with_alpha(info, soft_a),
            ty: config.font_pairing.type_scale(),
            radii: ThemeRadii {
                sm: px(r_sm),
                md: px(r_md),
                lg: px(r_lg),
                xl: px(r_xl),
                pill: px(999.),
            },
            density_scale: config.density.scale(),
            motion_scale: config.motion.duration_scale(),
            font_display,
            font_family,
            font_mono,
            config,
        }
    }

    pub fn sp(&self, base_px: f32) -> Pixels {
        px((base_px * self.density_scale).round())
    }

    pub fn shadow_sm(&self) -> Vec<BoxShadow> {
        let color = if self.is_dark {
            rgba_hex(0x00000058)
        } else {
            rgba_hex(0x0F172A10)
        };
        vec![
            BoxShadow {
                color: color.into(),
                offset: point(px(0.), px(1.)),
                blur_radius: px(2.5),
                spread_radius: px(0.),
                inset: false,
            },
            BoxShadow {
                color: self.border_rim.into(),
                offset: point(px(0.), px(1.)),
                blur_radius: px(0.),
                spread_radius: px(0.),
                inset: true,
            },
        ]
    }

    pub fn shadow_md(&self) -> Vec<BoxShadow> {
        let (c1, c2) = if self.is_dark {
            (rgba_hex(0x0000007C), rgba_hex(0x00000040))
        } else {
            (rgba_hex(0x0F172A16), rgba_hex(0x0F172A0A))
        };
        vec![
            BoxShadow {
                color: c1.into(),
                offset: point(px(0.), px(8.)),
                blur_radius: px(22.),
                spread_radius: px(-4.),
                inset: false,
            },
            BoxShadow {
                color: c2.into(),
                offset: point(px(0.), px(2.)),
                blur_radius: px(5.),
                spread_radius: px(0.),
                inset: false,
            },
        ]
    }

    pub fn shadow_lg(&self) -> Vec<BoxShadow> {
        let c = if self.is_dark {
            rgba_hex(0x000000B0)
        } else {
            rgba_hex(0x0F172A24)
        };
        vec![BoxShadow {
            color: c.into(),
            offset: point(px(0.), px(18.)),
            blur_radius: px(46.),
            spread_radius: px(-8.),
            inset: false,
        }]
    }

    pub fn focus_ring(&self) -> Vec<BoxShadow> {
        vec![BoxShadow {
            color: with_alpha(self.accent, if self.is_dark { 0.36 } else { 0.26 }).into(),
            offset: Point::default(),
            blur_radius: px(0.),
            spread_radius: px(2.5),
            inset: false,
        }]
    }
}

pub struct ActiveTheme(pub Theme);

impl Global for ActiveTheme {}

pub trait ThemeExt {
    fn theme(&self) -> &Theme;
    fn set_theme_config(&mut self, config: ThemeConfig);
}

impl ThemeExt for App {
    fn theme(&self) -> &Theme {
        &self.global::<ActiveTheme>().0
    }

    fn set_theme_config(&mut self, config: ThemeConfig) {
        self.set_global(ActiveTheme(Theme::from_config(config)));
    }
}

pub fn hex(v: u32) -> Hsla {
    rgb_to_hsla(rgb(v))
}

pub fn rgba_hex(v: u32) -> Hsla {
    rgb_to_hsla(rgba(v))
}

pub fn transparent() -> Hsla {
    rgb_to_hsla(rgba(0))
}

pub fn with_alpha(mut color: Hsla, a: f32) -> Hsla {
    color.alpha = a.clamp(0., 1.);
    color
}

pub fn lerp_color(a: Hsla, b: Hsla, t: f32) -> Hsla {
    let t = t.clamp(0., 1.);
    let ra: Rgba = hsla_to_rgba(a);
    let rb: Rgba = hsla_to_rgba(b);
    let out = Rgba::new(
        ra.color.red + (rb.color.red - ra.color.red) * t,
        ra.color.green + (rb.color.green - ra.color.green) * t,
        ra.color.blue + (rb.color.blue - ra.color.blue) * t,
        ra.alpha + (rb.alpha - ra.alpha) * t,
    );
    rgb_to_hsla(out)
}

/// Convert a GPUI `Hsla` color into `[r, g, b]` floats in `0.0..=1.0` (for WebGL2 shader uniforms).
pub fn hsla_to_rgb_f32(c: Hsla) -> [f32; 3] {
    let rgb = hsla_to_rgba(c);
    [rgb.red, rgb.green, rgb.blue]
}
