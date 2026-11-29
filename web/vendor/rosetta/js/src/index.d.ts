// Types for @olsyn/rosetta. Request types mirror the JSON Schemas in
// ../../schemas (rosetta.open.v1, rosetta.requests.v1, rosetta.derive.v1);
// requests are strict, so unknown fields are refused with `request.invalid`.
// Results are typed loosely: their schemas grow additively within v1, so
// consumers must ignore unknown fields. The raw component bindings that jco
// generates are in ../dist/component/interfaces/olsyn-rosetta-engine.d.ts.

export type Format = "rvt" | "rfa" | "usda" | "usdc" | "usdz" | "glb" | "gltf";
export type Tier = "quick" | "full";

/** Caller-selected memory policy; does not inspect navigator or apply itself.
 * Missing deviceMemory uses a conservative 2 GiB device tier. Invalid values throw.
 */
export function suggestedLimits(options?: { deviceMemory?: number; budgetModel?: "legacy" | "workingSet" }): Required<Pick<Limits, "maxMemoryBytes" | "maxSourceBytes" | "maxTriangles">> & Pick<Limits, "maxWorkingSetBytes" | "maxEmittedBytes">;

/** rosetta.open.v1 `limits`. Work budgets are deterministic; timeBudgetMs is a wall-clock backstop. */
export interface Limits {
  maxSourceBytes?: number;
  maxTriangles?: number;
  /** Revit project renders: elements UnRevit may collect (default 400). */
  maxRenderElements?: number;
  /** Revit project renders: triangles UnRevit may collect (default 1,000,000). */
  maxRenderTriangles?: number;
  /** Revit project conversions: host elements plus distinct symbols extracted (default 400). */
  maxConvertElements?: number;
  /** Revit project conversions: triangles stored, each symbol once (default 1,000,000; capped by maxTriangles). */
  maxConvertTriangles?: number;
  /** Revit project GLB/stream: count every placed triangle; omitted preserves the stored-only limit. */
  maxConvertPlacedTriangles?: number;
  maxNodes?: number;
  /** 0 disables. Default 60000. */
  timeBudgetMs?: number;
  /** USD wasm32 working-set admission; explicit increases can use the 4 GiB address space with reserves. */
  maxMemoryBytes?: number;
  /** Opt-in workingSet model only; defaults to maxMemoryBytes. */
  maxWorkingSetBytes?: number;
  /** Opt-in workingSet stream output; defaults to maxOutputBytes. */
  maxEmittedBytes?: number;
  maxOutputBytes?: number;
  maxMetadataBytes?: number;
  maxListItems?: number;
}

/** rosetta.open.v1. */
export interface OpenOptions {
  /** Default legacy. workingSet enables seekable USD/glTF readers and read/working/emitted budgets. */
  budgetModel?: "legacy" | "workingSet";
  /** Strongest USDA opinions; relative assets anchor at the source layer. */
  sessionLayer?: Uint8Array | number[];

  /** Explicit USD PointInstancer snapshot in time codes (frame is an alias). */
  time?: number;
  frame?: number;
  /** USD timeline or explicit snapshot interpolation; default linear. */
  interpolation?: "linear" | "held";
  name?: string | null;
  format?: Format | null;
  limits?: Limits;
  /** Opt-in USD first view: seekable backing counts resident source memory;
   * deferred geometry is reported by the stream's moreAvailable summary. */
  progressive?: boolean;
  /** USD texture references; encoded bytes are requested separately. */
  deferTextures?: boolean;
  /** File-based opens only (deriveFile/openFile): resolve USD dependencies inside inputRoot. Bytes opens accept `files` instead. */
  resolveDependencies?: boolean;
  /** Bytes opens only: where the source sits in the host's files namespace
   * (`project/review/stage.usd`). `files` keys and `resolve(path)` requests are
   * then namespace paths, so `../` references from the source resolve like
   * file mode's inputRoot; nothing above the namespace is requested or read. */
  sourcePath?: string;
  /** USD population mask. Omitted = all; [] = no prims. Material dependencies expand transitively. */
  populationMask?: string[];
  /** Optional URL redirects. Keys are a host or scheme://host (takes precedence).
   * Values are a replacement host, URL prefix, or local prefix starting / or ./.
   * Decoded URL keys in `files` take precedence; resolve(url) receives that URL before host redirects.
   * openScene's default HTTP fetch resolver follows aliases; local prefixes require a file source or openFile. */
  urlHosts?: Record<string, string>;
  /** Alias for urlHosts. Supply only one spelling. */
  hostAliases?: Record<string, string>;
  /** URLs explicitly declined by a host resolver. Populated by openScene when resolve(url) returns null. */
  declinedUrls?: string[];
  /** The host has supplied every layer it can: a progressive open composes past layers still missing (reported in coverage.missing). openScene sets it itself. */
  missingLayersFinal?: boolean;
  /** Progressive only: leave PointInstancers out of the first view instead of refusing. openScene sets it when the complete projection exceeds its budget. */
  omitPointInstancers?: boolean;
  /** USD session-layer overrides by composed prim path and set name. Unknown prims, sets or choices refuse at open. Empty maps preserve existing cache keys. */
  variantSelections?: Record<string, Record<string, string>>;
  /** Authored or resolved sublayer identifiers. Root/session cannot be muted. */
  mutedLayers?: string[];
  /** Composed prim paths: unload payload arcs here and below, retaining other opinions. */
  unloadedPayloads?: string[];
  /** USD Catmull-Clark refinement for conversion, rendering and scene streams. Default 0 keeps the cage and cache keys. */
  subdivision?: { level?: 0 | 1 | 2 };
}

/** Files a USD source references, keyed by decoded relative paths or absolute URLs. Authored percent escapes decode once; remaining percent text is literal. */
export type SourceFiles = Record<string, Uint8Array | ArrayBuffer> | Map<string, Uint8Array | ArrayBuffer>;

/** Node filesystem input capability. The component sees this directory as /in. */
export interface FileInputOptions {
  /** Default: source directory. Use a common root for deep relative sublayers and /in/@urls mirrors. */
  inputRoot?: string;
}

export interface MetadataRequest {
  tier?: Tier;
}

export interface ImageRequest {
  /** 16..=2048; thumbnail 512, preview 2048 by default. */
  size?: number;
  format?: "webp" | "png";
  /** `auto` order is per document (Revit families render first, projects stored first). */
  source?: "auto" | "stored" | "rendered";
  upscale?: boolean;
  allowPartial?: boolean;
  /** Tessellation of a rendered Revit model (default fine). */
  detail?: Detail;
}

/**
 * Surface tessellation of Revit geometry: `fine` (UnRevit's default chord,
 * families 0.001 ft / 0.3 mm) or `viewer` (0.01 ft / 3 mm, about a tenth of
 * the triangles on curved families). Other formats ignore it.
 */
export type Detail = "fine" | "viewer";

export interface TextRequest {
  budgetTokens?: number;
  tier?: Tier;
  includePaths?: boolean;
}

export interface ConvertRequest {
  /** Native USD shared geometry; default expand preserves legacy output. USD targets only. */
  usdInstancing?: "expand" | "preserve";
  target: "glb" | "usdz" | "usda" | "3dtiles";
  /** Accept incomplete source coverage (Revit projects); the report then says partial and why. */
  allowPartial?: boolean;
  /** Viewer post-processing (target glb only). */
  glb?: GlbOptions;
  /** Opt-in KHR_texture_basisu; requires a ktx2-enabled build. Normal maps: prefer uastc. */
  textures?: { format: "ktx2"; mode?: "etc1s" | "uastc"; quality?: number; mipmaps?: boolean; keepFallback?: boolean };
  /** Offline ROSETTA_meshlets cluster DAG (GLB only; incompatible with quantize). */
  meshlets?: { maxLevels?: 1 | 2 | 3 | 4 | 5 | 6 };
  /** Revit tessellation; GLB extras: fine keeps full source metadata (default), viewer keeps compact materials and picking/camera/instance data, omitting archival property dumps. */
  detail?: Detail;
  /** Cameras in a GLB (target glb; USD targets keep every camera). */
  cameras?: CameraOptions;
  /**
   * Olsyn drive tags carried into the file and read back (glb, usd, usda, usdz).
   * The list replaces any tags in the source; `{"olsyn:tags": []}` removes them.
   * Omitted or `{}` (no tag instruction): the source's own tags pass through,
   * except that `glb.stripExtras` removes them with the other extras.
   */
  metadata?: OlsynMetadata;
}

/**
 * Olsyn drive metadata. Entries are `name` or `name:value` (split on the first
 * colon; name 1..120 characters, value 1..200), at most 100, duplicates allowed,
 * order kept. Any violation (unknown keys included) refuses the whole job with
 * `metadata.invalid`; nothing is trimmed, case-folded or de-duplicated.
 * USD: default prim `customData["olsyn:tags"]`; GLB: `scenes[scene].extras["olsyn:tags"]`;
 * RFA: family Text parameter "Olsyn Tags" (each entry `\` -> `\\` then `;` -> `\;`, joined with "; ").
 */
/**
 * Drive tags: each `name` or `name:value` (split on the first `:`). Names are
 * lowercase ASCII, 1-120 chars, 1-8 `.`-separated segments of 1-40 chars
 * matching `^[a-z0-9][a-z0-9_-]*$`; values are non-empty, at most 200 code
 * points, no surrounding whitespace, no control characters. At most 100
 * entries; duplicates and order kept. Anything else fails `metadata.invalid`.
 */
export interface OlsynMetadata {
  "olsyn:tags"?: string[];
}

/** What a file report says about carried metadata, read back from the written bytes. */
export interface OlsynMetadataReport {
  "olsyn:tags"?: { count: number; location: string | null; value?: string | null; readback: "matched" | "absent" | "pending"; from?: "request" | "source" };
}

/** Cameras in a converted GLB. */
export interface CameraOptions {
  /**
   * Also export cameras whose `olsyn:placement` is `unplaced`. By default they
   * are left out with a `convert.cameras_unplaced` warning; metadata and
   * prims always list every camera.
   */
  includeUnplaced?: boolean;
}

/** Lighter GLBs for browser viewers; deterministic rewrites of the exported GLB. */
export interface GlbOptions {
  /** Lossless EXT_meshopt_compression; requires MeshoptDecoder. Combinable with quantize. */
  meshopt?: boolean;
  /** KHR_mesh_quantization: int16 positions (per-mesh dequantizing node), int8 normals. */
  quantize?: boolean;
  /** Bake meshes instancing does not pay for into one mesh per material (16-bit index chunks); prune empty nodes. */
  mergeMeshes?: boolean;
  /** Drop extras a viewer does not need (nodes keep source_path). */
  stripExtras?: boolean;
}

/** `geometry` of a GLB file report: counts read back from the written GLB. */
export interface GlbGeometry {
  nodes: number;
  meshes: number;
  primitives: number;
  meshInstances: number;
  instancedMeshes: number;
  materials: number;
  vertices: number;
  /** Stored triangles (each mesh once). */
  triangles: number;
  /** Drawn triangles (each mesh times its uses): the viewer budget. */
  placedTriangles: number;
  images: number;
  imageBytes: number;
  binBytes: number;
  extensionsUsed: string[];
  extensionsRequired: string[];
}

export type Task =
  | { op: "metadata"; request?: MetadataRequest }
  | { op: "thumbnail"; request?: ImageRequest }
  | { op: "preview"; request?: ImageRequest }
  | { op: "embeddingText"; request?: TextRequest }
  | { op: "convert"; request: ConvertRequest }
  | { op: "prims"; request?: PrimsRequest }
  | { op: "cameraFrame"; request: CameraFrameRequest }
  | { op: "inspect"; request?: InspectRequest };

/** `inspect` request (rosetta.inspect.v1). */
export interface InspectRequest {
  /** Section ids to return; omitted: every section of the format (Revit `typeParameters` only when named). */
  sections?: string[];
  /** One section's next page; only that section is returned. */
  page?: { sectionId: string; size?: number; after?: string };
  /** Items in each section's first page (1..1000, default 100). */
  pageSize?: number;
}

/** One-shot `inspect` request: open options plus the inspect request. `limits` is shorthand for `open.limits`. */
export interface InspectCall extends InspectRequest {
  open?: OpenOptions;
  limits?: OpenOptions["limits"];
}

export interface InspectSection {
  id: string;
  title: string;
  /** tree: items {path, name, depth, ...} depth-first; table: rows (`columns` first); kv: {key, value}; list: objects with name. */
  view: "tree" | "table" | "kv" | "list";
  columns?: string[];
  items: any[];
  /** Items in the whole section; null when `absent`. */
  total: number | null;
  nextPage?: { after: string };
  /** Why the section applies but is empty (not decoded on this build, refused, ...). */
  absent?: { reason: string; detail?: string };
  /** The engine read fewer items than the source holds. */
  incomplete?: string;
}

/** rosetta.inspect.v1: what a source holds, without a 3D open. */
export interface Inspection {
  schema: "rosetta.inspect.v1";
  interface: "rosetta.v1";
  format: Format;
  kind: "usd-stage" | "usd-layer" | "usd-materials" | "gltf" | "revit-project" | "revit-family" | "revit";
  summary: {
    title: string | null;
    counts: Record<string, number>;
    /** Geometry a 3D open is expected to draw (decided without one). */
    has3d: boolean;
    why3dUnavailable?: { code: string; message: string };
  };
  sections: InspectSection[];
  diagnostics: Diagnostic[];
  partial: boolean;
  source: { name: string | null; sizeBytes: number; sha256: string };
  cacheKey: string;
}

/** `prims` request: composed USD prims with their properties (USD only). */
export interface PrimsRequest {
  /** Subtree root, included. Default "/". */
  root?: string;
  where?: {
    /** Any of these property-name prefixes, e.g. ["olsyn:", "cesium:"]; only those properties are returned. */
    attributePrefix?: string | string[];
    /** Any of these prim types ("" = typeless). */
    typeName?: string | string[];
    /** `semantics:labels:<taxonomy>` contains `label` (any label without it). */
    semanticLabel?: { taxonomy: string; label?: string };
  };
  /** Return authored time samples on attributes, in time order. Default false. */
  samples?: boolean;
  /** Default ["typeName", "kind", "appliedSchemas", "attributes"]. */
  include?: ("typeName" | "kind" | "assetInfo" | "customData" | "appliedSchemas" | "attributes" | "relationships" | "worldTransform")[];
  /** size 1..10000 (default 1000); after: the previous page's nextPage.after. */
  page?: { size?: number; after?: string };
  /** Accept a stage with missing layers (output says partial). */
  allowPartial?: boolean;
}

/**
 * A typed value: `type` is the USD type name; int64/uint64 values are decimal
 * strings, matrices 16 numbers in authored order, assets the authored path
 * (`resolved`: the root-relative path when relative).
 */
export interface PrimValue {
  type: string;
  value?: unknown;
  resolved?: string | (string | null)[];
  timeSampled?: true;
  samples?: { time: number; value?: unknown; error?: string }[];
  error?: string;
}

export interface PrimRecord {
  path: string;
  typeName?: string;
  kind?: string;
  appliedSchemas?: string[];
  assetInfo?: Record<string, PrimValue>;
  customData?: Record<string, PrimValue>;
  attributes?: Record<string, PrimValue>;
  relationships?: Record<string, string[]>;
  /** Stage-space, 4 rows acting on column vectors (translation in the last column). */
  worldTransform?: number[][];
}

/** rosetta.prims.v1: one page. */
export interface PrimsOutput {
  schema: "rosetta.prims.v1";
  root: string;
  rootFound: boolean;
  total: number;
  count: number;
  remaining: number;
  prims: PrimRecord[];
  nextPage: { after: string } | null;
  pageEnd: "end" | "size" | "bytes";
  metersPerUnit: number;
  upAxis: "Y" | "Z";
  partial?: true;
  coverage?: Record<string, unknown>;
  sourceSha256: string;
  cacheKey: string;
  diagnostics: Diagnostic[];
}

/** Exactly one time or frame (synonyms for USD time codes, not seconds). */
export type CameraFrameRequest = {
  path: string;
  /** Default linear. Tokens (including projection) always use held interpolation. */
  interpolation?: "linear" | "held";
} & ({ time: number; frame?: never } | { frame: number; time?: never });

export interface CameraLens {
  projection: "perspective" | "orthographic";
  focalLength: number;
  horizontalAperture: number;
  verticalAperture: number;
  horizontalApertureOffset: number;
  verticalApertureOffset: number;
  clippingRange: [number, number];
  focusDistance?: number;
  fStop?: number;
}

export interface CameraFrameOutput {
  schema: "rosetta.camera-frame.v1";
  path: string;
  time: number;
  /** Stage units/axes, four rows acting on column vectors (translation in last column). */
  worldTransform: number[][];
  lens: CameraLens;
  timeCodesPerSecond: number;
  startTimeCode?: number;
  endTimeCode?: number;
  sourceSha256: string;
  cacheKey: string;
  diagnostics: Diagnostic[];
}

/** rosetta.derive.v1 request. */
export interface DeriveRequest {
  open?: OpenOptions;
  tasks: Task[];
}

/** rosetta.error.v1. */
export interface ErrorRecord {
  schema: "rosetta.error.v1";
  /** `source.unrecognized`, `source.too_large`, `source.corrupt`, `source.unsupported`, `source.incomplete`, `operation.unsupported`, `backend.unavailable`, `limit.exceeded`, `cancelled`, `request.invalid`, `internal.panic`, ... */
  code: string;
  message: string;
  backendCode?: string;
  /** For `limit.exceeded`, `detail.limit` names the budget. */
  detail?: Record<string, unknown>;
}

export interface Diagnostic {
  code: string;
  severity: "info" | "warning" | "error";
  message: string;
  path?: string;
}

/** rosetta.metadata.v1 (common core; format sections `revit`/`usd`/`gltf` are open records). */
export interface Metadata {
  schema: "rosetta.metadata.v1";
  format: Format;
  family: string;
  tier: Tier;
  kind: "project" | "family" | "model" | null;
  title: string | null;
  name: string | null;
  /** Instanced scenes add prototypes, instances, uniqueTriangles (stored) and drawnTriangles (visible placements). */
  counts: Record<string, number>;
  /** Full tier: textures embedded or referenced (null with a reason in `absent`). */
  textures?: Textures | null;
  absent: Record<string, { reason: string; detail?: string }>;
  diagnostics: Diagnostic[];
  /** workingSet omits unread content digests and records the reason in absent. */
  source: { name?: string | null; sizeBytes: number; sha256?: string };
  cacheKey?: string;
  /** USD format metadata (quick and full tiers). */
  usd?: { controls?: UsdSceneControls; materialSources?: MaterialSourceReport; variantSets?: UsdVariantSet[]; [key: string]: unknown } | null;
  [key: string]: unknown;
}

export type MaterialSource = "mtlx" | "preview" | "omnipbr" | "omniglass" | "omnisurface" | "vmaterial" | "empty" | "fallback";
export interface MaterialProjection {
  mode: "triplanar";
  space: "world" | "object";
  scale: number[];
  translate: number[];
  /** Radians. */
  rotate: number;
}
/**
 * Plain UsdShade MDL shader record (data only; nothing evaluated), for external
 * MDL compilers such as `usdShaderToCompileRequest(record, { stageLocation })`.
 * Asset paths are as composed: relative paths are anchored to the root stage.
 * Matrices are flat column-major arrays.
 */
export interface MdlShaderRecord {
  shaderPath: string;
  sourceAsset: string;
  sourceAssetResolved?: string;
  subIdentifier: string;
  inputs: Record<string, { type: string; value?: unknown; colorSpace?: string; resolvedPath?: string; connected?: true }>;
}
export interface MaterialSourceReport {
  materials: Array<{ id: string; source: MaterialSource; bound: boolean; approximate: boolean;
    mdl?: { module: string; subIdentifier: string }; mdlRecord?: MdlShaderRecord; unmappedInputs?: string[];
    diagnostics?: Array<{ code: string; message: string }>; projection?: MaterialProjection }>;
  summary: { countsBySource: Partial<Record<MaterialSource, number>>;
    boundCountsBySource: Partial<Record<MaterialSource, number>>; boundMaterials: number;
    emptyMaterials: number; surfacedMaterials: number; resolvedSurfacedPercent: number | null;
    resolvedBoundMaterials: number; resolvedBoundPercent: number | null; complete: boolean };
}

/** A variant set available on the selected composed USD stage. */
export interface UsdVariantSet {
  primPath: string;
  name: string;
  choices: string[];
  authoredSelection: string | null;
  effectiveSelection: string | null;
}

/** `textures` of rosetta.metadata.v1: the viewer's texture budget before any conversion. */
export interface Textures {
  count: number;
  embedded: number;
  /** Sidecars and library paths. */
  external: number;
  /** Sum of the known per-texture sizes. */
  encodedBytes: number;
  encodedBytesComplete: boolean;
  maxWidth?: number;
  maxHeight?: number;
  /** Why the list may miss textures. */
  incomplete?: string;
  items: {
    name: string;
    storage: "embedded" | "external" | "library";
    mime?: string;
    encodedBytes?: number;
    width?: number;
    height?: number;
    absent?: { reason: string; detail?: string };
  }[];
}

/** rosetta.image-report.v1. */
export interface ImageReport {
  schema: "rosetta.image-report.v1";
  mime: string;
  width: number;
  height: number;
  source: "stored" | "rendered";
  original?: [number, number] | null;
  resampled: boolean;
  render?: Record<string, unknown> | null;
  sourceSha256: string;
  cacheKey: string;
  diagnostics: Diagnostic[];
}

/** rosetta.file-report.v1. */
export interface FileReport {
  schema: "rosetta.file-report.v1";
  mime: string;
  target: "glb" | "usdz" | "usda";
  bytes: number;
  sha256: string;
  /** Present (true) when source coverage is incomplete (allowPartial). */
  partial?: boolean;
  /** GLB only. */
  geometry?: GlbGeometry;
  /** What the `glb` options did. */
  glb?: Record<string, unknown>;
  /** Revit projects: included/refused/missing counts, reasons, budgets. */
  coverage?: { complete: boolean; incomplete: string[]; summary: { included: number; refused: number; missing: number }; [k: string]: unknown };
  /** Present when tags were carried: requested (`from: "request"`) or the source's own (`from: "source"`). */
  metadata?: OlsynMetadataReport;
  sourceSha256: string;
  cacheKey: string;
  diagnostics: Diagnostic[];
}

/** rosetta.text.v1. */
export interface TextOutput {
  schema: "rosetta.text.v1";
  text: string;
  chars: number;
  tokensEstimate: number;
  shortened: boolean;
  sourceSha256: string;
  cacheKey: string;
}

/** encodeKtx2 request: one image to a standalone KTX2 file (GLB ktx2 encoder). */
export interface Ktx2Request {
  /** Required: "srgb" for colour (base colour, emissive), "linear" for data (normal, ORM, ...). */
  colorSpace: "srgb" | "linear";
  /** Default "etc1s". */
  mode?: "etc1s" | "uastc";
  /** 1..100, default 90. */
  quality?: number;
  /** 0..10; omitted preserves effort 2. UASTC quality 100 disables RDO. */
  effort?: number;
  /** Full mip chain to 1x1, default true. */
  mipmaps?: boolean;
  /** Bound on image decode and encoder working storage, default 512 MiB. */
  maxBytes?: number;
}
/** rosetta.ktx2-report.v1. */
export interface Ktx2Report {
  schema: "rosetta.ktx2-report.v1";
  mime: "image/ktx2";
  bytes: number;
  sha256: string;
  sourceSha256: string;
  width: number;
  height: number;
  /** Differ from width/height when resampled (nearest) to Basis block dimensions. */
  encodedWidth: number;
  encodedHeight: number;
  levels: number;
  colorSpace: "srgb" | "linear";
  mode: "etc1s" | "uastc";
  quality: number;
  effort?: number;
  mipmaps: boolean;
  diagnostics: Diagnostic[];
}

export interface Output<R = Record<string, unknown>> {
  mime: string;
  bytes: Uint8Array;
  report: R;
}

export type DeriveOutput =
  | ({ op: string; ok: true } & Output)
  | { op: string; ok: false; error: ErrorRecord };

export class RosettaError extends Error {
  readonly code: string;
  readonly error: ErrorRecord;
  readonly report?: RfaBuildReport;
  readonly reportBytes?: Uint8Array;
}

export class RosettaTrap extends Error {}

/** Report for a persistent 3D Tiles directory. */
export interface TilesReport {
  schema: "rosetta.tiles-report.v1";
  target: "3dtiles";
  entrypoint: "tileset.json";
  mime: "application/json";
  bytes: number;
  sha256: string;
  sourceSha256: string;
  cacheKey: string;
  partial: boolean;
  coverage?: Record<string, unknown>;
  files: Array<{ path: string; bytes: number; sha256: string }>;
  diagnostics: Array<Record<string, unknown>>;
  tiles: { tiles: number; levels: number; sourceTriangles: number; leafTriangles: number; contentTriangles: number; geometricError: number; errorPolicy: string };
}
export interface DirectoryManifest {
  schema: "rosetta.derive.v1";
  outputs: Array<
    | { task: string; ok: true; file: string; directory?: string; mime: string; bytes: number; report: TilesReport | Record<string, unknown> }
    | { task: string; ok: false; error: Record<string, unknown> }
  >;
}

export interface OrganizeRfaOptions {
  /** Default "none": Generic colours with the all-texel linear mean of diffuse images. */
  textures?: "none" | "bundle";
  /** Encoded PNG/JPEG/WebP bytes by scene image index; required for diffuse maps in none mode. Input-only. */
  imageBytes?: Record<string, number[]>;
  instanceWithinSourceNoise?: number | null;
  split?: { mergeDegenerateSlivers: boolean };
  naming?: Record<string, unknown>;
  placement?: { front?: "positiveX" | "negativeX" | "positiveZ" | "negativeZ" | null; mounting?: "auto" | "floor" | "wall" };
  outline?: Record<string, unknown>;
}
export interface OrganizedRfaPlan extends Record<string, unknown> {
  schema: "rosetta.rfa-organized.v1";
  sourceTriangles: number;
  placedTriangles: number;
}
export interface RfaPlanViolation { code: string; path: string; reason: string; fixHint: string }
export interface RfaDetailLevels { coarse: boolean; medium: boolean; fine: boolean }
export interface RfaVisibility { planRcp: boolean; planRcpCut: boolean; frontBack: boolean; leftRight: boolean; onlyWhenCut: boolean; detailLevels: RfaDetailLevels }
export interface RfaIdentity { manufacturer?: string | null; model?: string | null; description?: string | null; url?: string | null; typeComments?: string | null; keynote?: string | null; cost?: number | null }
export interface RfaTriangleSelection { mesh: number; primitive: number; placement: number | null; ranges: Array<[number, number]> }
export type RfaProfileCurve = {kind: "line"; start: [number, number]; end: [number, number]} | {kind: "arc"; center: [number, number]; xAxis: [number, number]; yAxis: [number, number]; radius: number; parameters: [number, number]};
export interface RfaExtrusion {
  sketchPlane: {originFeet: [number, number, number]; normal: [number, number, number]; xAxis: [number, number, number]};
  loops: Array<{curves: RfaProfileCurve[]}>;
  startFeet: number; endFeet: number; isVoid: boolean; visible: boolean;
  /** Editable source-bound v1 plans currently require null. */
  endParameter: null;
}
export interface EditableRfaPlan extends Record<string, unknown> {
  schema: "rosetta.rfa-plan.v1";
  sourceFingerprint: string;
  familyName: string;
  category: "GenericModels" | "Furniture" | "Casework";
  typeName: string;
  identity: RfaIdentity | null;
  familyTransform: number[];
  originMode: string;
  materials: Array<{id: string; name: string; rgba: [number, number, number, number]}>;
  subcategories: Array<{id: string; name: string; lineColor: [number, number, number]}>;
  parts: Array<{id: string; name: string; kind: "freeForm" | "freeFormSheet" | "directShape" | "extrusion"; extrusion?: RfaExtrusion | null; material: string | null; subcategory: string | null; comments: string | null; visibility: RfaVisibility | null; triangles: RfaTriangleSelection[]}>;
  symbolicLines: Array<{name?: string; view?: 'plan' | 'frontBack' | 'leftRight'; endpointsFeet: [[number, number], [number, number]]; subcategory: string | null; detailLevels: RfaDetailLevels}>;
  dropped: Array<{reason: string; triangles: RfaTriangleSelection[]}>;
  ledger: Array<{code: string; path: string; reason: string; detail: unknown}>;
}
export interface RfaBuildReport extends Record<string, unknown> {
  schema: "rosetta.rfa-build-report.v1";
  validationErrors?: RfaPlanViolation[];
  status: "refused" | "written";
  stage: string;
  inputs: Array<{name: string; format: string; bytes: number; sha256: string}>;
  plan: Record<string, unknown> | null;
  organizedPlan: OrganizedRfaPlan | null;
  organizeLedger: Array<{code: string; path: string; reason: string; detail: unknown}>;
  writerLedger: {allocations: Array<{path: string; name?: string; elementId: number}>; entries: Array<{code: string; path: string; reason: string}>};
  readback: {status: "notRun"; reason: string} | {status: "checked"; report: unknown; lint: unknown; fidelity: unknown};
  error: {code: string; path: string; reason: string} | null;
  message: string | null;
  /** Delivered file name, `<Family name>.rfa` (Revit loads the family under its file name); set when written. */
  fileName?: string;
  /** Revit version the delivered file opens in; set when written. */
  revitVersion?: RevitVersion;
  /** Saving build recorded in a Revit 2024 file, e.g. "20221216_1515(x64)"; absent for 2027. */
  revitBuild?: string;
  /** Present when tags are carried (options.metadata lists olsyn:tags, or the source's own pass through: `from`); readback "matched" once the delivered file reads back exactly. */
  metadata?: OlsynMetadataReport;
}
/** Revit version an RFA opens in: "2027" (Revit 2027.2) or "2024" (every Revit 2024 update). rfaBuild defaults to "2027". */
export type RevitVersion = "2024" | "2027";
export class Rosetta {
  rfaPlan(source: Uint8Array | ArrayBuffer | {entry: string; files: SourceFiles}, options?: {revitLimits?: "refuse" | "apply"; extrusions?: "auto" | "off"; name?: string; familyName?: string; category?: "Furniture" | "Casework" | "GenericModels"; typeName?: string; identity?: RfaIdentity; organize?: OrganizeRfaOptions}): Promise<EditableRfaPlan>;
  /** Native GLB build; refusal throws RosettaError with report and canonical reportBytes. */
  rfaBuild(source: Uint8Array | ArrayBuffer | {entry: string; files: SourceFiles}, options?: { revitLimits?: "refuse" | "apply"; revitVersion?: RevitVersion; extrusions?: "auto" | "off"; plan?: EditableRfaPlan; name?: string; familyName?: string; seed?: Uint8Array | ArrayBuffer; revit2024Schemas?: Uint8Array | ArrayBuffer; category?: "Furniture" | "Casework" | "GenericModels"; typeName?: string; identity?: { manufacturer?: string; model?: string; description?: string; url?: string; typeComments?: string; keynote?: string; cost?: number }; organize?: OrganizeRfaOptions; metadata?: OlsynMetadata }): Promise<{ bytes: Uint8Array; report: RfaBuildReport; reportBytes: Uint8Array }>;
  /** One typed split -> instancing -> naming -> materials -> placement -> outline -> lint pipeline. */
  organizeRfa(target: RfaSessionTarget, options?: OrganizeRfaOptions): Promise<OrganizedRfaPlan>;
  /** Open an rfabuild reproduction session over an rfa-scene.v1 package (its own instance). */
  openRfaSession(target: RfaSessionTarget, options?: RfaSessionOptions): Promise<RfaSession>;
  /** Node filesystem output. target 3dtiles writes NN-convert.3dtiles/tileset.json. */
  deriveToDir(source: Uint8Array | ArrayBuffer | Blob, request: DeriveRequest, outDir: string, files?: SourceFiles): Promise<DirectoryManifest>;
  /** Node file input/output without copying the whole source through JS. */
  deriveFile(sourcePath: string, request: DeriveRequest, outDir: string, host?: FileInputOptions): Promise<DirectoryManifest>;

  /** Compile once. `wasmUrl`: URL of dist/component/rosetta.core.wasm (default: this package's). */
  static load(wasmUrl?: string | URL, options?: { WASIShim?: unknown }): Promise<Rosetta>;
  about(): Promise<Record<string, unknown>>;
  detect(name: string | null | undefined, head: Uint8Array | ArrayBuffer): Promise<Record<string, unknown>>;
  capabilities(format?: Format): Promise<Record<string, unknown>>;
  /** One image to KTX2. With effort omitted, byte-identical to GLB KTX2 output. Stateless. */
  encodeKtx2(image: Uint8Array | ArrayBuffer, request: Ktx2Request): Promise<Output<Ktx2Report>>;
  derive(bytes: Uint8Array | ArrayBuffer, request: DeriveRequest, files?: SourceFiles): Promise<DeriveOutput[]>;
  /** rosetta.assets.v1: the assets a USD scene places, copies grouped by content hash. */
  assets(bytes: Uint8Array | ArrayBuffer, request?: AssetsRequest & { open?: OpenOptions }, files?: SourceFiles): Promise<AssetsListing>;
  /** Each unique asset at its local origin, proven by read-back, with its manifest. */
  extractAssets(bytes: Uint8Array | ArrayBuffer, request?: AssetsExtractRequest & { open?: OpenOptions }, files?: SourceFiles): Promise<{ manifest: AssetsListing; files: Map<string, Uint8Array> }>;
  open(bytes: Uint8Array | ArrayBuffer, options?: OpenOptions, files?: SourceFiles): Promise<RosettaDocument>;
  /** rosetta.inspect.v1 without a 3D open. Node also accepts `{path, inputRoot?}`. */
  inspect(source: Uint8Array | ArrayBuffer | Blob | { path: string; inputRoot?: string }, request?: InspectCall, files?: SourceFiles): Promise<Inspection>;
  /** Node: `inspect` of a file through the /in preopen. */
  inspectFile(sourcePath: string, request?: InspectCall, host?: FileInputOptions): Promise<Inspection>;
  /** Node retained file input; resolveDependencies enables reads within inputRoot. */
  openFile(sourcePath: string, options?: OpenOptions, host?: FileInputOptions): Promise<RosettaDocument>;
  openScene(source: SceneSource, options?: SceneOptions): Promise<Scene>;
}

export class RosettaDocument {
  edit(): RosettaEditor;

  /** Opened with files: addFiles() can extend them. */
  canAddFiles: boolean;
  /** Adds files to a document opened with files and composes it again; only
   * these files cross into the component. Closes the document on failure. */
  addFiles(files: Map<string, Uint8Array | ArrayBuffer> | Record<string, Uint8Array | ArrayBuffer>): void;
  describe(): { format: Format; family: string; sourceSha256?: string; name: string | null };
  metadata(request?: MetadataRequest | Tier): Metadata;
  thumbnail(request?: ImageRequest): Output<ImageReport>;
  preview(request?: ImageRequest): Output<ImageReport>;
  embeddingText(request?: TextRequest): TextOutput;
  convert(request: ConvertRequest | ConvertRequest["target"]): Output<FileReport>;
  /** rosetta.prims.v1: one page of composed USD prims (USD only). */
  prims(request?: PrimsRequest): PrimsOutput;
  cameraFrame(request: CameraFrameRequest): CameraFrameOutput;
  /** rosetta.inspect.v1 of this document. */
  inspect(request?: InspectRequest): Inspection;
  /** Every page of `prims(request)`, concatenated. */
  allPrims(request?: PrimsRequest): PrimRecord[];
  sceneStream(request?: SceneRequest): RosettaSceneStream;
  memoryUsage(): { wasmMemoryBytes: number };
  close(): void;
  [Symbol.dispose](): void;
}

/** Bounded deterministic pull stream. Geometry uses source units/axes;
 * transforms and instance matrices are column-major. */
export interface SceneRequest {
  /** Revit tessellation, as convert: fine by default; projects use 0.01 ft for both. */
  detail?: Detail;
  /** JSON UTF-8 plus binary payload, 4096..1048576; default 262144. */
  maxChunkBytes?: number;
  quantize?: boolean;
  includeAttributes?: boolean;
  allowPartial?: boolean;
}
export type SceneSource = Uint8Array | ArrayBuffer | Blob | string | URL;
export interface SceneProfile {
  /** Engine production plus canonical ABI lift, excluding JS JSON/view unpack. */
  componentMs: number;
  unpackMs: number;
  pullRoundTripMs?: number;
  workerProduceMs?: number;
  receiveUnpackMs?: number;
  pulls?: number;
}
/** urlResolver's options (see byte-sources). Exactly one of baseUrl and
 * urlTemplate. Input identifiers are already percent-decoded once by composition;
 * remaining percent text is literal. urlTemplate: `{path}` is encodeURIComponent of `root` joined
 * with the namespace path, e.g. drive's
 * "/api/v1/nucleus/content?path={path}&for=view" with credentials
 * "same-origin". `hosts` maps omniverse://host/... dependencies by path. */
export interface SourceResolverSpec {
  baseUrl?: string;
  urlTemplate?: string;
  root?: string;
  /** Template: hosts mapped by path. baseUrl: {host: base URL of its absolute paths}. */
  hosts?: string[] | Record<string, string>;
  origin?: string;
  headers?: Record<string, string>;
  credentials?: boolean | "same-origin" | "include";
  range?: boolean;
  blockBytes?: number;
  cacheBytes?: number;
  retry?: { retries?: number };
  /** Spool fetched blocks to OPFS (default in the scene worker); false keeps them in a JS block cache. */
  spool?: boolean;
}
export interface SceneOptions extends SceneRequest, OpenOptions {
  /** Host timing counters only; never included in deterministic wire records. */
  profile?: boolean;
  /** Concurrent resolver callbacks, integer 1..16; default 1. Results retain request order. */
  resolveConcurrency?: number;
  open?: OpenOptions;
  request?: SceneRequest;
  files?: SourceFiles;
  /** Receives the decoded absolute URL or composed relative file path.
   * Authored percent escapes have been decoded once; do not decode again.
   * Missing coverage retains the authored spelling separately. */
  resolve?: (path: string) => Promise<Uint8Array | null>;
  /** Mounts dependencies on first read in the scene worker, in one open with
   * no resolve passes: `{baseUrl, headers?, credentials?, range?, blockBytes?,
   * cacheBytes?}` maps a namespace path to baseUrl + path (HTTP Range, or one
   * whole GET with `range: false`; 404 is "missing"; headers go only to
   * baseUrl's origin). Same-thread callers may pass a synchronous function
   * returning bytes, a Blob, {url} or null. Files it cannot reach still go to
   * `resolve`. */
  sourceResolver?: SourceResolverSpec | ((path: string) => unknown);
  signal?: AbortSignal;
  onProgress?: (progress: SceneProgress) => void;
  wasmUrl?: string | URL;
  workerUrl?: string | URL;
  /** Browser default true. Node runs in process. False is for controlled embedding. */
  worker?: boolean;
  rosetta?: Rosetta;
}
export interface SceneProgress extends SceneMemoryUsage {
  profile?: SceneProfile;
  phase: "opening" | "dependency" | "ready" | "streaming" | "complete" | "cancelled";
  chunks: number;
  bytes: number;
  wasmMemoryBytes: number;
  path?: string;
  kind?: SceneChunk["kind"];
  sequence?: number;
}
/** Live counters from the opt-in ranged reader; fields differ by format.
 * Structural/working counters describe tracked capacities or reservations,
 * not total process RSS. wasmMemoryBytes measures complete linear memory. */
export interface SceneReadUsage {
  sourceBytesRead?: number;
  bytesRead?: number;
  sourceResidentBytes?: number;
  peakSourceResidentBytes?: number;
  decodedStructuralBytes?: number;
  structuralAccountingIncomplete?: boolean;
  currentWorkingSetBytes?: number;
  peakWorkingSetBytes?: number;
}
export interface SceneMemoryUsage {
  /** Only present for budgetModel: workingSet. Includes resolver reopen reads. */
  readUsage?: SceneReadUsage;
  wasmMemoryBytes: number;
  profile?: SceneProfile;
  residentSourceBytes?: number;
  retainedHostSourceBytes?: number;
  /** Source buffers retained by the owning browser page, in addition to its worker. */
  retainedPageSourceBytes?: number;
  componentSourceBytes?: number;
  logicalSourceBytes?: number;
  incomingSourceBytes?: number;
  /** Resolver callback buffers are whole-file allocations, separate from retained backing. */
  peakIncomingSourceBytes?: number;
  peakReadBufferBytes?: number;
  sourceReadBytes?: number;
}
export interface SceneBuffer {
  offset: number;
  /** Scalar count, not vertex count. */
  count: number;
  type: "f32" | "f64" | "u32" | "u16" | "i16" | "u8" | "i8";
  itemSize: number;
}
export type SceneArray = Float32Array | Float64Array | Uint32Array | Uint16Array | Int16Array | Uint8Array | Int8Array;
export interface SceneNode {
  id: string;
  path: string;
  name: string;
  parent: string | null;
  localTransform: number[];
  worldTransform: number[];
  kind: string | null;
  nodeType: "mesh" | "camera" | "group";
  resetTransform: boolean;
  /** Effective visibility: authored visibility down the ancestors and a render-visible purpose. */
  visible: boolean;
  /** Effective purpose (inherited; unauthored reads as "default"). Proxy and guide are not drawn. */
  purpose?: "default" | "render" | "proxy" | "guide";
  /** This node's own authored visibility opinion (false: `invisible` authored here). */
  authoredVisible?: boolean;
  sourceMeshId: string | null;
  semanticLabels: Record<string, string[]>;
  attributes?: Record<string, unknown> | null;
}
export interface SceneTextureHandle {
  /** Opaque id; deferred USD ids identify references, not content hashes. */
  id: string;
  uri?: string;
  /** Present only when the source manifest declares a content digest. Verified on demand. */
  contentSha256?: string;
  authoredPath?: string;
  resolvedPath?: string;
  role?: string;
  mediaType?: string;
  /** A declaration error is reported by texture(id), without failing geometry. */
  diagnostic?: { code: string; path: string; message: string };
  mime?: string;
  texCoord?: number;
  colorSpace?: string;
  channel?: string;
  wrapS?: number;
  wrapT?: number;
  minFilter?: number;
  magFilter?: number;
  [key: string]: unknown;
}
export interface SceneMaterial {
  /** Revit source properties, identical to GLB extras.usd_toolbox_metadata. */
  sourceMetadata?: Record<string, unknown>;
  "material.source"?: MaterialSource;
  "material.approximate"?: boolean;
  projection?: MaterialProjection;
  /** Present on MDL materials, next to the PBR approximation below. */
  mdlRecord?: MdlShaderRecord;
  id: string;
  name: string;
  baseColorFactor: number[];
  metallicFactor: number;
  roughnessFactor: number;
  emissiveFactor: number[];
  ior: number;
  transmissionFactor: number;
  clearcoatFactor: number;
  clearcoatRoughnessFactor: number;
  opacityFactor: number;
  occlusionStrength: number;
  normalScale: number;
  alphaMode: string;
  alphaCutoff: number;
  doubleSided: boolean;
  textures: Record<string, SceneTextureHandle>;
  [key: string]: unknown;
}
/** Bounded local transform track segment; times are source time codes and
 * matrices are column-major. Concatenate in sampleOffset order per node. */
export interface SceneTransformAnimation extends SceneChunk {
  kind: "animation";
  nodeId: string;
  sampleOffset: number;
  totalSamples: number;
  timeCodesPerSecond: number;
  timeCodeOrigin: number;
  startTimeCode: number | null;
  endTimeCode: number | null;
  interpolation: "linear" | "held";
  arrays: { times: Float64Array; matrices: Float64Array };
  /** Per-instance placement track; authoredId preserves int64 identity exactly. */
  pointInstance?: { instancerId: string; index: number; authoredId: string };
}
/** Effective inherited visibility. Held samples; render with separate wrappers
 * so hiding geometry cannot overwrite authored scale or reset inheritance. */
export interface SceneVisibilityAnimation extends Omit<SceneTransformAnimation, "kind" | "arrays" | "interpolation"> {
  kind: "visibility-animation";
  interpolation: "held";
  arrays: { times: Float64Array; visible: Uint32Array };
}
/** Preserve `json` and `data` for exact cross-host hashing; `arrays` are views
 * over data suitable for transfer and direct BufferGeometry construction. */
export interface SceneChunk {
  /** Revit extraction coverage, identical to the conversion report on projects. */
  coverage?: Record<string, unknown>;
  partial?: boolean;
  /** Intentional USD exclusions, on the summary of a masked stream. */
  populationMask?: { paths: string[]; maskedRoots: string[]; descendantsCounted: false };
  schema: "rosetta.scene-chunk.v1";
  sequence: number;
  kind: "nodes" | "materials" | "mesh" | "instances" | "animation" | "visibility-animation" | "summary";
  json: string;
  data: Uint8Array;
  arrays: Record<string, SceneArray>;
  buffers?: Record<string, SceneBuffer>;
  nodes?: SceneNode[];
  materials?: SceneMaterial[];
  scene?: { boundsComplete?: boolean; animated?: boolean; metersPerUnit: number; upAxis: "Y" | "Z"; bounds: { min: number[]; max: number[] } | null };
  meshId?: string;
  part?: number;
  materialId?: string | null;
  nodeIds?: string[];
  decode?: { positions?: { offset: number[]; scale: number[] } };
  complete?: boolean;
  /** More geometry remains beyond this bounded first view. */
  moreAvailable?: boolean;
  diagnostics?: Diagnostic[];
  counts?: SceneSummaryCounts;
  /** Summary only: sidecar textures the host withheld to fit a budget
   * (`material.texture_withheld` diagnostics); `complete` is then false. */
  withheldTextures?: WithheldTexture[];
  /** Summary only: layers the stream could not draw (not supplied or unreadable), as the document reports them. */
  missingLayers?: Array<{ authored: string; resolved: string; reason: string; [key: string]: unknown }>;
  [key: string]: unknown;
}
/** Bounded summaries add only proven totals. Complete streams add no keys. */
export interface SceneSummaryCounts {
  nodes: number;
  materials: number;
  prototypes: number;
  instances: number;
  meshParts: number;
  triangles: number;
  textures: number;
  /** Exact unlimited emitted-triangle count, with the same mask, visibility,
   * purpose and prototype grouping as triangles. Absent if unproven. */
  trianglesAvailable?: number;
  /** Exact unlimited transfer-part count (including subset/attribute splits).
   * Absent when future chunk boundaries are unknown. */
  meshPartsAvailable?: number;
  /** false means at least one total is unknown; see scene.available_unknown.
   * Any total that IS present remains exact. */
  availableExact?: false;
  [key: string]: number | boolean | undefined;
}
export interface SceneSummary extends SceneChunk {
  kind: "summary";
  complete: boolean;
  counts: SceneSummaryCounts;
}
/** A sidecar texture openScene withheld because supplying it exceeded a byte or memory budget. */
export interface WithheldTexture { path: string; bytes: number; reason: string; requested?: number; limit?: number }
export class RosettaSceneStream implements Iterable<SceneChunk> {
  nextChunk(): SceneChunk | null;
  texture(id: string, offset?: number | bigint, length?: number): Output<SceneTextureReport>;
  cancel(): void;
  dispose(): void;
  [Symbol.iterator](): Iterator<SceneChunk>;
  [Symbol.dispose](): void;
}
export interface SceneTextureReport { id: string; totalBytes: number; offset: number; complete: boolean }
export interface ScenePathDiff { added: string[]; removed: string[]; retained: string[] }
export interface UsdControlIdentifier { authored: string; resolved: string }
export interface UsdSceneControls {
  variantSets: { prim: string; set: string; choices: string[]; selection: string | null; authoredSelection: string | null }[];
  layers: { identifier: UsdControlIdentifier; /** reference | payload: the root layer of an external layer stack; introducedBy names the layer that authored the arc. */ kind: "root" | "sublayer" | "reference" | "payload" | "session"; introducedBy: string | null; muted: boolean; loaded: boolean; missing: boolean }[];
  payloads: { prim: string; assetPath: UsdControlIdentifier; loaded: boolean; reason?: "unloaded" | "missing" }[];
  /** Entry and choice count cap; progressive discovery describes the admitted namespace. */
  limit: number;
  truncated: boolean;
  moreAvailable: boolean;
}
export class Scene {
  /** Bounded USD composition metadata; does not project geometry. Null for other formats. */
  controls(): Promise<UsdSceneControls | null>;
  stream(): AsyncIterableIterator<SceneChunk>;
  /** Textures degrade, never refuse: sidecar textures withheld so the stage fits its budgets (Node/local scenes; worker scenes report them on the summary chunk). */
  readonly withheldTextures?: WithheldTexture[];
  texture(handle: string | SceneTextureHandle): Promise<Output<SceneTextureReport>>;
  convert(request: ConvertRequest | ConvertRequest["target"]): Promise<Output<FileReport>>;
  memoryUsage(): SceneMemoryUsage | Promise<SceneMemoryUsage>;
  /** Full reopen. Call diff after consuming both node streams; no deltas are emitted. */
  reopen(options?: SceneOptions): Promise<{ scene: Scene; diff: () => ScenePathDiff }>;
  cancel(): void;
  dispose(): void;
  [Symbol.dispose](): void;
}
export function openScene(source: SceneSource, options?: SceneOptions): Promise<Scene>;


/** Integer values use decimal strings. Numeric vectors/matrices are flat arrays. */
export interface UsdEditValue { typeName: string; value: unknown }
export interface UsdAssetArc { asset: string; primPath?: string; offset?: number; scale?: number }
export type UsdEditOp =
  | { op: "setAttribute" | "setMetadata" | "setXformOp"; path: string; name: string; value: UsdEditValue }
  | { op: "setCustomData"; path: string; values: Record<string, UsdEditValue> }
  | { op: "selectVariant"; path: string; set: string; selection: string }
  | { op: "bindMaterial"; path: string; material: string; strength?: "strongerThanDescendants" | "weakerThanDescendants" }
  | { op: "setTransform"; path: string; matrix: number[]; opName?: string }
  | { op: "setVisibility"; path: string; value: "inherited" | "invisible" }
  | { op: "setPurpose"; path: string; value: "default" | "render" | "proxy" | "guide" }
  | { op: "insertSublayer"; index: number; layer: UsdAssetArc }
  | { op: "removeSublayer"; index: number }
  | { op: "reorderSublayers"; order: number[] }
  | { op: "definePrim"; path: string; typeName: string; references?: UsdAssetArc[]; payloads?: UsdAssetArc[] };
export interface UsdEditResult {
  schema: "usd-toolbox.edit-result.v1";
  applied: boolean;
  diagnostics: { code: string; path: string; message: string; opIndex: number }[];
}
export class RosettaEditor {
  apply(ops: UsdEditOp[] | string): UsdEditResult;
  layer(): Uint8Array;
  close(): void;
}


/** rfa-scene.v1 package bytes for an rfabuild session. */
export interface RfaSessionTarget { sceneJson: Uint8Array | string; buffers: Uint8Array; }
export interface RfaSessionOptions { name?: string; requirements?: unknown; session?: unknown; }
export interface RfaSessionAuthor { kind: "agent" | "human"; id: string; }
export interface RfaApply { baseRevision: number; patch: unknown[]; author: RfaSessionAuthor; note?: string; at?: string; }
/** The rfabuild reproduction session (rosetta.rfabuild.session.v1); JSON in and out; errors are RosettaError (rosetta.error.v1). */
export declare class RfaSession {
  inspect(args?: { part?: string }): any;
  ops(): { revision: number; ops: any };
  apply(args: RfaApply): { revision: number };
  undo(args?: { author?: RfaSessionAuthor; at?: string }): { revision: number };
  redo(args?: { author?: RfaSessionAuthor; at?: string }): { revision: number };
  history(): { revision: number; history: any[] };
  diff(args?: { from?: number; to?: number }): { from: number; to: number; patch: unknown[] };
  preview(args?: { revision?: number; type?: string; target?: boolean }): any;
  fit(args?: { revision?: number; type?: string; samples?: number; heatmap?: boolean }): any;
  render(args?: unknown): any;
  plan(args?: unknown): any;
  build(args?: unknown): any;
  export(): any;
  close(): void;
}

/** rosetta.derive.v1 `assets` request. */
export interface AssetsRequest {
  /** Explicit asset roots (absolute prim paths). Default: model-hierarchy components. */
  assetPaths?: string[];
  allowPartial?: boolean;
}
/** rosetta.derive.v1 `assetsExtract` request. */
export interface AssetsExtractRequest extends AssetsRequest {
  format?: "usdz" | "usda" | "glb";
}
/** rosetta.assets.v1 (listing) or rosetta.assets-manifest.v1 (extraction). */
export interface AssetsListing {
  schema: "rosetta.assets.v1" | "rosetta.assets-manifest.v1";
  selection: "modelHierarchy" | "assetPaths";
  metersPerUnit: number;
  upAxis: "Y" | "Z";
  counts: { placements: number; unique: number; refused: number; nestedComponents: number };
  assets: Array<Record<string, unknown> & { id: string; name: string; contentHash: string; placementCount: number; placements: Array<Record<string, unknown> & { path: string; matrix: number[][] }> }>;
  refused: Array<{ path: string; code: string; message: string }>;
  [key: string]: unknown;
}
/** Entries of a stored ZIP (the `assetsExtract` derive output). */
export function readStoredZip(bytes: Uint8Array | ArrayBuffer): Map<string, Uint8Array>;
