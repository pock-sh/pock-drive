package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// ---- Generalized Extension v2 Types ----

type ExtensionStageDef struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Provider    string `json:"provider"` // metadata | embedding | thumbnail | viewer
	Backend     string `json:"backend"`  // ffmpeg | mlserver | gemma | ollama | shazam | builtin
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

type ExtensionVectorSpaceDef struct {
	Space       string `json:"space"` // text_semantic | visual_clip | face_identity
	Model       string `json:"model"`
	Dim         int    `json:"dim"`
	Modality    string `json:"modality"` // text | image_video | face
	Description string `json:"description"`
	Count       int64  `json:"count"`
}

type ExtensionV2Def struct {
	ID            string                    `json:"id"`
	Name          string                    `json:"name"`
	Description   string                    `json:"description"`
	Formats       []string                  `json:"formats"`
	Capabilities  []string                  `json:"capabilities"` // viewer | thumbnail | metadata | embedding
	Stages        []ExtensionStageDef       `json:"stages"`
	Spaces        []ExtensionVectorSpaceDef `json:"spaces"`
	EnrichedCount int64                     `json:"enriched_count"`
}

type MLBackendHealth struct {
	MLServerURL  string          `json:"ml_server_url"`
	MLServerOK   bool            `json:"ml_server_ok"`
	LoadedModels map[string]bool `json:"loaded_models"`
	GemmaOK      bool            `json:"gemma_ok"`
	GemmaModel   string          `json:"gemma_model"`
	OllamaURL    string          `json:"ollama_url"`
	OllamaOK     bool            `json:"ollama_ok"`
	VLMModel     string          `json:"vlm_model"`
	FFmpegOK     bool            `json:"ffmpeg_ok"`
	ShazamOK     bool            `json:"shazam_ok"`
}

type ExtensionsOverviewOut struct {
	Extensions  []ExtensionV2Def `json:"extensions"`
	Backends    MLBackendHealth  `json:"backends"`
	Runs        []EnrichmentRun  `json:"runs"`
	Entities    int64            `json:"entities_count"`
	MusicTracks int64            `json:"music_tracks_count"`
}

type TranscriptSegment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

type MusicTrackInfo struct {
	Title    string `json:"title,omitempty"`
	Artist   string `json:"artist,omitempty"`
	Album    string `json:"album,omitempty"`
	Genre    string `json:"genre,omitempty"`
	CoverURL string `json:"cover_url,omitempty"`
	Source   string `json:"source,omitempty"`
}

type NodeEntityRef struct {
	ClusterID int64   `json:"cluster_id"`
	Name      string  `json:"name"`
	Score     float64 `json:"score"`
	CropURL   string  `json:"crop_url,omitempty"`
	FaceCount int     `json:"face_count"`
}

type NodeVectorInfo struct {
	Space     string `json:"space"`
	Model     string `json:"model"`
	Dim       int    `json:"dim"`
	UpdatedAt int64  `json:"updated_at"`
}

type NodeEnrichmentOut struct {
	NodeID             string              `json:"node_id"`
	ExtensionID        string              `json:"extension_id"`
	Status             string              `json:"status"`
	DurationSecs       float64             `json:"duration_secs,omitempty"`
	Width              int                 `json:"width,omitempty"`
	Height             int                 `json:"height,omitempty"`
	HasAudio           bool                `json:"has_audio"`
	LoudnessLUFS       *float64            `json:"loudness_lufs,omitempty"`
	Transcript         string              `json:"transcript,omitempty"`
	TranscriptLang     string              `json:"transcript_lang,omitempty"`
	TranscriptSegments []TranscriptSegment `json:"transcript_segments"`
	OCRText            string              `json:"ocr_text,omitempty"`
	Description        string              `json:"description,omitempty"`
	VLMTags            []string            `json:"vlm_tags"`
	Emotion            string              `json:"emotion,omitempty"`
	TemplateName       string              `json:"template_name,omitempty"`
	Music              *MusicTrackInfo     `json:"music,omitempty"`
	Entities           []NodeEntityRef     `json:"entities"`
	Vectors            []NodeVectorInfo    `json:"vectors"`
	Stages             map[string]any      `json:"stages"`
	UpdatedAt          int64               `json:"updated_at"`
}

type MatchedMoment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

type EntityClusterOut struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	AutoName  string `json:"auto_name,omitempty"`
	FaceCount int    `json:"face_count"`
	NodeCount int    `json:"node_count"`
	CropURL   string `json:"crop_url,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

type MusicTrackFacet struct {
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Count  int    `json:"count"`
}

type EnrichmentRun struct {
	ID          string   `json:"id"`
	ScopeLabel  string   `json:"scope_label"`
	ScopeMount  string   `json:"scope_mount,omitempty"`
	ScopeRel    string   `json:"scope_rel,omitempty"`
	ScopeTag    string   `json:"scope_tag,omitempty"`
	ExtensionID string   `json:"extension_id,omitempty"`
	Stages      []string `json:"stages"`
	Spaces      []string `json:"spaces"`
	Force       bool     `json:"force"`
	Status      string   `json:"status"` // running | done | failed
	Total       int      `json:"total"`
	Done        int      `json:"done"`
	Failed      int      `json:"failed"`
	Message     string   `json:"message,omitempty"`
	StartedAt   int64    `json:"started_at"`
	FinishedAt  int64    `json:"finished_at,omitempty"`
}

type StartEnrichmentRunIn struct {
	FolderID    string   `json:"folder_id,omitempty"`
	Tag         string   `json:"tag,omitempty"`
	ExtensionID string   `json:"extension_id,omitempty"`
	Stages      []string `json:"stages,omitempty"`
	Spaces      []string `json:"spaces,omitempty"`
	Force       bool     `json:"force,omitempty"`
	Limit       int      `json:"limit,omitempty"`
}

// ---- Environment Helpers ----

func mlServerBaseURL() string {
	if u := strings.TrimSpace(os.Getenv("DRIVE_ML_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "http://127.0.0.1:6768"
}

func ollamaBaseURL() string {
	if u := strings.TrimSpace(os.Getenv("DRIVE_OLLAMA_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "http://127.0.0.1:11434"
}

func vlmModelName() string {
	if m := strings.TrimSpace(os.Getenv("DRIVE_VLM_MODEL")); m != "" {
		return m
	}
	return "qwen3-vl:8b"
}

func shazamPythonBin() string {
	if p := strings.TrimSpace(os.Getenv("DRIVE_SHAZAM_PYTHON")); p != "" {
		return p
	}
	const fallback = "/Users/harrison/code/meme-indexer/backend/venv313/bin/python"
	if _, err := os.Stat(fallback); err == nil {
		return fallback
	}
	if p, err := exec.LookPath("python3"); err == nil {
		return p
	}
	return ""
}

func extensionDataDir() string {
	base := strings.TrimSpace(os.Getenv("DRIVE_DATA_DIR"))
	if base == "" {
		base = "/Users/harrison/code/pock-drive/.local/live-data"
	}
	d := filepath.Join(base, "extensions-v2")
	_ = os.MkdirAll(filepath.Join(d, "face_crops"), 0o755)
	return d
}

// ---- SQLite Schema ----

func (s *Service) ensureExtensionsV2Schema(ctx context.Context) error {
	if s.DB == nil || !s.DB.IsSQLite() {
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS extension_v2_config (
			extension_id TEXT PRIMARY KEY,
			config_json TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS node_enrichments (
			mount TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			extension_id TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'done',
			duration_secs REAL NOT NULL DEFAULT 0,
			width INTEGER NOT NULL DEFAULT 0,
			height INTEGER NOT NULL DEFAULT 0,
			has_audio INTEGER NOT NULL DEFAULT 0,
			loudness_lufs REAL,
			transcript TEXT NOT NULL DEFAULT '',
			transcript_lang TEXT NOT NULL DEFAULT '',
			transcript_segments_json TEXT NOT NULL DEFAULT '[]',
			ocr_text TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			vlm_tags_json TEXT NOT NULL DEFAULT '[]',
			emotion TEXT NOT NULL DEFAULT '',
			template_name TEXT NOT NULL DEFAULT '',
			music_json TEXT NOT NULL DEFAULT '',
			stages_json TEXT NOT NULL DEFAULT '{}',
			doc_sha256 TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL,
			PRIMARY KEY(mount, rel_path)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_node_enrichments_ext ON node_enrichments(extension_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_node_enrichments_emotion ON node_enrichments(emotion)`,
		`CREATE TABLE IF NOT EXISTS node_vectors (
			mount TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			space TEXT NOT NULL,
			model TEXT NOT NULL,
			revision TEXT NOT NULL DEFAULT '',
			dim INTEGER NOT NULL,
			doc_sha256 TEXT NOT NULL DEFAULT '',
			vec BLOB NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY(mount, rel_path, space)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_node_vectors_space ON node_vectors(space)`,
		`CREATE TABLE IF NOT EXISTS entity_clusters (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			mount TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			auto_name TEXT NOT NULL DEFAULT '',
			face_count INTEGER NOT NULL DEFAULT 0,
			node_count INTEGER NOT NULL DEFAULT 0,
			representative_crop TEXT NOT NULL DEFAULT '',
			centroid BLOB,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS node_entities (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			mount TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			cluster_id INTEGER NOT NULL,
			frame_idx INTEGER NOT NULL DEFAULT 0,
			bbox_json TEXT NOT NULL DEFAULT '[]',
			det_score REAL NOT NULL DEFAULT 0,
			crop_path TEXT NOT NULL DEFAULT '',
			rejected INTEGER NOT NULL DEFAULT 0,
			embedding BLOB
		)`,
		`CREATE INDEX IF NOT EXISTS idx_node_entities_path ON node_entities(mount, rel_path)`,
		`CREATE INDEX IF NOT EXISTS idx_node_entities_cluster ON node_entities(cluster_id)`,
		`CREATE TABLE IF NOT EXISTS enrichment_runs (
			id TEXT PRIMARY KEY,
			scope_label TEXT NOT NULL,
			scope_mount TEXT NOT NULL DEFAULT '',
			scope_rel TEXT NOT NULL DEFAULT '',
			scope_tag TEXT NOT NULL DEFAULT '',
			extension_id TEXT NOT NULL DEFAULT '',
			stages_json TEXT NOT NULL DEFAULT '[]',
			spaces_json TEXT NOT NULL DEFAULT '[]',
			force INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL,
			total INTEGER NOT NULL DEFAULT 0,
			done INTEGER NOT NULL DEFAULT 0,
			failed INTEGER NOT NULL DEFAULT 0,
			message TEXT NOT NULL DEFAULT '',
			started_at INTEGER NOT NULL,
			finished_at INTEGER NOT NULL DEFAULT 0
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.DB.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// ---- Multi-Space In-Memory Vector Cache ----

type nodeVecMemItem struct {
	mount        string
	rel          string
	name         string
	kind         string
	size         int64
	mtime        int64
	mime         string
	content      string
	displayTitle string
	snippet      string
	emotion      string
	templateName string
	musicArtist  string
	musicTitle   string
	vec          []float32
}

var nodeVecCacheMu sync.RWMutex
var nodeVecCaches = map[string][]nodeVecMemItem{}
var visualQueryCacheMu sync.RWMutex
var visualQueryCache = map[string][]float32{}
var visualEmbedUnhealthyUntil atomic.Int64

func invalidateAllVectorCaches() {
	invalidateHostEmbCache()
	nodeVecCacheMu.Lock()
	nodeVecCaches = map[string][]nodeVecMemItem{}
	nodeVecCacheMu.Unlock()
	clusterMapCacheMu.Lock()
	clusterMapCache = map[string]clusterMapCacheEntry{}
	clusterMapCacheMu.Unlock()
}

func (s *Service) getNodeVecCache(ctx context.Context, space string) []nodeVecMemItem {
	if space == "" {
		space = "text_semantic"
	}
	nodeVecCacheMu.RLock()
	if items, ok := nodeVecCaches[space]; ok {
		nodeVecCacheMu.RUnlock()
		return items
	}
	nodeVecCacheMu.RUnlock()

	if s.DB == nil || !s.DB.IsSQLite() {
		return nil
	}
	_ = s.ensureExtensionsV2Schema(ctx)

	seen := map[string]bool{}
	var items []nodeVecMemItem

	rows, err := s.DB.Query(ctx, `
		SELECT v.mount, v.rel_path,
		       COALESCE(idx.name, ''), COALESCE(idx.kind, 'file'),
		       COALESCE(idx.size, 0), COALESCE(idx.mtime_unix, 0),
		       COALESCE(idx.mime, ''), COALESCE(idx.content, ''),
		       COALESCE(e.description, ''), COALESCE(e.ocr_text, ''),
		       COALESCE(e.transcript, ''), COALESCE(e.emotion, ''),
		       COALESCE(e.template_name, ''), COALESCE(e.music_json, ''),
		       v.vec
		FROM node_vectors v
		LEFT JOIN host_mount_index idx ON idx.mount = v.mount AND idx.rel_path = v.rel_path
		LEFT JOIN node_enrichments e ON e.mount = v.mount AND e.rel_path = v.rel_path
		WHERE v.space = $1
	`, space)
	if err == nil {
		for rows.Next() {
			var it nodeVecMemItem
			var desc, ocr, tx, musicJSON string
			var raw []byte
			if rows.Scan(&it.mount, &it.rel, &it.name, &it.kind, &it.size, &it.mtime, &it.mime, &it.content,
				&desc, &ocr, &tx, &it.emotion, &it.templateName, &musicJSON, &raw) == nil {
				v := unpackFloat32s(raw)
				if len(v) < 64 {
					continue
				}
				if it.name == "" {
					it.name = path.Base(it.rel)
				}
				if it.mime == "" {
					it.mime = hostFTSMime(it.name)
				}
				if musicJSON != "" {
					var mi MusicTrackInfo
					if json.Unmarshal([]byte(musicJSON), &mi) == nil {
						it.musicTitle = mi.Title
						it.musicArtist = mi.Artist
					}
				}
				it.vec = v
				it.displayTitle = buildRichDisplayTitle(it.name, it.rel, it.kind, it.content, desc, it.templateName, ocr, it.musicTitle)
				it.snippet = buildRichSnippet(it.name, it.content, desc, tx, ocr, it.musicArtist, it.musicTitle)
				items = append(items, it)
				seen[it.mount+"\x00"+it.rel] = true
			}
		}
		rows.Close()
	}

	if space == "text_semantic" {
		legacy := s.getHostEmbCache(ctx)
		for _, le := range legacy {
			k := le.mount + "\x00" + le.rel
			if seen[k] {
				continue
			}
			items = append(items, nodeVecMemItem{
				mount:        le.mount,
				rel:          le.rel,
				name:         le.name,
				kind:         le.kind,
				size:         le.size,
				mtime:        le.mtime,
				mime:         le.mime,
				content:      le.content,
				displayTitle: le.displayTitle,
				snippet:      cleanDocSnippet(le.name, le.content, ""),
				vec:          le.vec,
			})
			seen[k] = true
		}
	}

	nodeVecCacheMu.Lock()
	nodeVecCaches[space] = items
	nodeVecCacheMu.Unlock()
	return items
}

var hexHashNameRe = regexp.MustCompile(`^[0-9a-fA-F_-]{10,40}$`)

func isOpaqueMediaFilename(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	stem := strings.TrimSuffix(name, ext)
	if len(stem) >= 10 && hexHashNameRe.MatchString(stem) {
		return true
	}
	digits := 0
	for _, r := range stem {
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	if len(stem) >= 8 && digits*2 >= len(stem) {
		return true
	}
	uppers, lowers := 0, 0
	for _, r := range stem {
		if r >= 'A' && r <= 'Z' {
			uppers++
		} else if r >= 'a' && r <= 'z' {
			lowers++
		}
	}
	return !strings.ContainsAny(stem, " .") && len(stem) >= 9 && len(stem) <= 16 && uppers >= 2 && lowers >= 2 && digits >= 1
}

func firstShortSentence(s string, maxLen int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if s == "" {
		return ""
	}
	for _, sep := range []string{". ", "! ", "? ", " — ", " - "} {
		if idx := strings.Index(s, sep); idx >= 12 && idx <= maxLen {
			return strings.TrimSpace(s[:idx])
		}
	}
	if len(s) > maxLen {
		cut := s[:maxLen]
		if sp := strings.LastIndexByte(cut, ' '); sp > maxLen/2 {
			cut = cut[:sp]
		}
		return strings.TrimSpace(cut) + "…"
	}
	return s
}

func buildRichDisplayTitle(name, rel, kind, content, desc, templateName, ocr, musicTitle string) string {
	if kind != "folder" && isOpaqueMediaFilename(name) {
		if strings.TrimSpace(templateName) != "" {
			return strings.TrimSpace(templateName)
		}
		if t := firstShortSentence(desc, 68); t != "" {
			return t
		}
		if t := firstShortSentence(ocr, 64); t != "" {
			return t
		}
		if strings.TrimSpace(musicTitle) != "" {
			return strings.TrimSpace(musicTitle)
		}
	}
	return extractDisplayTitle(name, rel, kind, content)
}

func buildRichSnippet(name, content, desc, tx, ocr, musicArtist, musicTitle string) string {
	var parts []string
	if strings.TrimSpace(desc) != "" {
		parts = append(parts, strings.TrimSpace(desc))
	}
	if strings.TrimSpace(tx) != "" {
		parts = append(parts, "“"+firstShortSentence(tx, 130)+"”")
	}
	if strings.TrimSpace(ocr) != "" && len(parts) < 2 {
		parts = append(parts, "Text: "+firstShortSentence(ocr, 90))
	}
	if musicTitle != "" {
		if musicArtist != "" {
			parts = append(parts, "♪ "+musicArtist+" — "+musicTitle)
		} else {
			parts = append(parts, "♪ "+musicTitle)
		}
	}
	if len(parts) > 0 {
		out := strings.Join(parts, " · ")
		if len(out) > 260 {
			out = out[:257] + "..."
		}
		return out
	}
	return cleanDocSnippet(name, content, "")
}

// ---- Extension Classification ----

func extensionIDForFile(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	switch ext {
	case "mp4", "mov", "webm", "mkv", "m4v", "avi", "ogv":
		return "pock.video"
	case "jpg", "jpeg", "png", "webp", "gif", "bmp", "avif", "heic", "tiff":
		return "pock.image"
	case "mp3", "wav", "ogg", "flac", "m4a", "aac", "opus":
		return "pock.audio"
	case "md", "markdown", "mdx":
		return "pock.markdown"
	case "pdf":
		return "pock.pdf"
	case "txt", "json", "yaml", "yml", "toml", "csv", "log", "go", "rs", "ts", "tsx", "js", "py", "sql", "html", "css":
		return "pock.code"
	default:
		return ""
	}
}

func defaultExtensionDefs() []ExtensionV2Def {
	return []ExtensionV2Def{
		{
			ID:           "pock.video",
			Name:         "Video Media",
			Description:  "Hardware playback, shot keyframes, Whisper transcripts, Apple Vision OCR, Shazam music ID, VLM summaries, InsightFace people, SigLIP2 visual + EmbeddingGemma 2 text embeddings.",
			Formats:      []string{".mp4", ".mov", ".webm", ".mkv", ".m4v", ".avi"},
			Capabilities: []string{"viewer", "thumbnail", "metadata", "embedding"},
			Stages: []ExtensionStageDef{
				{ID: "probe", Label: "Media Probe", Provider: "metadata", Backend: "ffmpeg", Description: "Duration, resolution, audio stream detection", Enabled: true},
				{ID: "transcribe", Label: "Speech Transcript", Provider: "metadata", Backend: "mlserver", Description: "mlx-whisper timestamped segments for moment search & seek", Enabled: true},
				{ID: "ocr", Label: "On-Screen OCR", Provider: "metadata", Backend: "mlserver", Description: "Apple Vision OCR across deduplicated keyframes", Enabled: true},
				{ID: "music", Label: "Music Track ID", Provider: "metadata", Backend: "shazam", Description: "Shazam audio fingerprinting for song & artist discovery", Enabled: true},
				{ID: "vlm_describe", Label: "VLM Summary & Tags", Provider: "metadata", Backend: "ollama", Description: "Multi-frame Qwen3-VL scene summary, tags, template & emotion", Enabled: true},
				{ID: "faces", Label: "People Detection", Provider: "metadata", Backend: "mlserver", Description: "InsightFace buffalo_l face crops & recurring people clusters", Enabled: true},
				{ID: "loudness", Label: "Audio Loudness", Provider: "metadata", Backend: "ffmpeg", Description: "EBU R128 integrated LUFS for leveled playback", Enabled: true},
				{ID: "embed_visual", Label: "Visual Vector (SigLIP2)", Provider: "embedding", Backend: "mlserver", Description: "768-d cross-modal keyframe vector for text→visual search", Enabled: true},
				{ID: "embed_text", Label: "Semantic Vector (Gemma 2)", Provider: "embedding", Backend: "gemma", Description: "768-d EmbeddingGemma 2 vector over composite media text", Enabled: true},
			},
			Spaces: []ExtensionVectorSpaceDef{
				{Space: "text_semantic", Model: "google/embeddinggemma-2", Dim: 768, Modality: "text", Description: "Composite transcript + OCR + VLM + music + tags"},
				{Space: "visual_clip", Model: "google/siglip2-base-patch16-256", Dim: 768, Modality: "image_video", Description: "Cross-modal text↔frame visual search"},
			},
		},
		{
			ID:           "pock.image",
			Name:         "Image Media",
			Description:  "High-DPI viewer, Apple Vision OCR, VLM description & tags, InsightFace people detection, SigLIP2 visual + EmbeddingGemma 2 embeddings.",
			Formats:      []string{".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif"},
			Capabilities: []string{"viewer", "thumbnail", "metadata", "embedding"},
			Stages: []ExtensionStageDef{
				{ID: "probe", Label: "Dimensions", Provider: "metadata", Backend: "ffmpeg", Description: "Image resolution & metadata", Enabled: true},
				{ID: "ocr", Label: "Image OCR", Provider: "metadata", Backend: "mlserver", Description: "Apple Vision text extraction", Enabled: true},
				{ID: "vlm_describe", Label: "VLM Caption & Tags", Provider: "metadata", Backend: "ollama", Description: "Qwen3-VL visual caption, subjects & mood", Enabled: true},
				{ID: "faces", Label: "People Detection", Provider: "metadata", Backend: "mlserver", Description: "InsightFace face crops & people clustering", Enabled: true},
				{ID: "embed_visual", Label: "Visual Vector (SigLIP2)", Provider: "embedding", Backend: "mlserver", Description: "768-d SigLIP2 visual vector", Enabled: true},
				{ID: "embed_text", Label: "Semantic Vector (Gemma 2)", Provider: "embedding", Backend: "gemma", Description: "768-d EmbeddingGemma 2 vector over OCR + caption", Enabled: true},
			},
			Spaces: []ExtensionVectorSpaceDef{
				{Space: "text_semantic", Model: "google/embeddinggemma-2", Dim: 768, Modality: "text", Description: "Caption + OCR + tags"},
				{Space: "visual_clip", Model: "google/siglip2-base-patch16-256", Dim: 768, Modality: "image_video", Description: "Cross-modal visual image search"},
			},
		},
		{
			ID:           "pock.audio",
			Name:         "Audio Media",
			Description:  "Web Audio player, Whisper timestamped transcription, Shazam song recognition, EBU R128 loudness, and EmbeddingGemma 2 semantic indexing.",
			Formats:      []string{".mp3", ".wav", ".ogg", ".flac", ".m4a", ".aac", ".opus"},
			Capabilities: []string{"viewer", "metadata", "embedding"},
			Stages: []ExtensionStageDef{
				{ID: "probe", Label: "Audio Probe", Provider: "metadata", Backend: "ffmpeg", Description: "Duration & stream probe", Enabled: true},
				{ID: "transcribe", Label: "Speech Transcript", Provider: "metadata", Backend: "mlserver", Description: "mlx-whisper timestamped transcript", Enabled: true},
				{ID: "music", Label: "Music Track ID", Provider: "metadata", Backend: "shazam", Description: "Shazam track identification", Enabled: true},
				{ID: "loudness", Label: "Audio Loudness", Provider: "metadata", Backend: "ffmpeg", Description: "EBU R128 integrated LUFS", Enabled: true},
				{ID: "embed_text", Label: "Semantic Vector (Gemma 2)", Provider: "embedding", Backend: "gemma", Description: "768-d EmbeddingGemma 2 vector over transcript & track", Enabled: true},
			},
			Spaces: []ExtensionVectorSpaceDef{
				{Space: "text_semantic", Model: "google/embeddinggemma-2", Dim: 768, Modality: "text", Description: "Transcript + music metadata"},
			},
		},
		{
			ID:           "pock.markdown",
			Name:         "Markdown Reader",
			Description:  "Native GPUI Markdown reader with YAML frontmatter cards, heading/title extraction, and EmbeddingGemma 2 semantic indexing.",
			Formats:      []string{".md", ".markdown", ".mdx"},
			Capabilities: []string{"viewer", "metadata", "embedding"},
			Stages: []ExtensionStageDef{
				{ID: "embed_text", Label: "Semantic Vector (Gemma 2)", Provider: "embedding", Backend: "gemma", Description: "768-d EmbeddingGemma 2 document embedding", Enabled: true},
			},
			Spaces: []ExtensionVectorSpaceDef{
				{Space: "text_semantic", Model: "google/embeddinggemma-2", Dim: 768, Modality: "text", Description: "Markdown prose & frontmatter"},
			},
		},
		{
			ID:           "pock.code",
			Name:         "Code & Text",
			Description:  "Monospace viewer, full-text indexing, and EmbeddingGemma 2 semantic indexing for plain text, JSON, YAML, and source files.",
			Formats:      []string{".txt", ".json", ".yaml", ".toml", ".csv", ".go", ".rs", ".ts", ".py"},
			Capabilities: []string{"viewer", "metadata", "embedding"},
			Stages: []ExtensionStageDef{
				{ID: "embed_text", Label: "Semantic Vector (Gemma 2)", Provider: "embedding", Backend: "gemma", Description: "768-d EmbeddingGemma 2 document embedding", Enabled: true},
			},
			Spaces: []ExtensionVectorSpaceDef{
				{Space: "text_semantic", Model: "google/embeddinggemma-2", Dim: 768, Modality: "text", Description: "Plain text & structured configs"},
			},
		},
	}
}

// ---- ML Sidecar Calls ----

var extHTTP = &http.Client{Timeout: 90 * time.Second}
var extQuickHTTP = &http.Client{Timeout: 3 * time.Second}

func (s *Service) checkMLBackends(ctx context.Context) MLBackendHealth {
	h := MLBackendHealth{
		MLServerURL:  mlServerBaseURL(),
		LoadedModels: map[string]bool{},
		GemmaModel:   "google/embeddinggemma-2",
		OllamaURL:    ollamaBaseURL(),
		VLMModel:     vlmModelName(),
	}
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		h.FFmpegOK = true
	}
	if shazamPythonBin() != "" {
		h.ShazamOK = true
	}
	if s.Embed != nil && s.Embed.Enabled() {
		h.GemmaOK = true
		if m := s.Embed.Model(); m != "" {
			h.GemmaModel = m
		}
	}
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.MLServerURL+"/health", nil); err == nil {
		if resp, err := extQuickHTTP.Do(req); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 200 {
				h.MLServerOK = true
				var parsed struct {
					Loaded map[string]bool `json:"loaded"`
				}
				if json.NewDecoder(resp.Body).Decode(&parsed) == nil && parsed.Loaded != nil {
					h.LoadedModels = parsed.Loaded
				}
			}
		}
	}
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.OllamaURL+"/api/tags", nil); err == nil {
		if resp, err := extQuickHTTP.Do(req); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 200 {
				h.OllamaOK = true
			}
		}
	}
	return h
}

func (s *Service) cachedVisualQueryEmbed(ctx context.Context, q string) []float32 {
	key := strings.ToLower(strings.TrimSpace(q))
	if key == "" {
		return nil
	}
	visualQueryCacheMu.RLock()
	if v, ok := visualQueryCache[key]; ok {
		visualQueryCacheMu.RUnlock()
		return v
	}
	visualQueryCacheMu.RUnlock()

	if time.Now().UnixNano() < visualEmbedUnhealthyUntil.Load() {
		return nil
	}

	body, _ := json.Marshal(map[string]string{"text": q})
	qctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(qctx, http.MethodPost, mlServerBaseURL()+"/embed/visual_query", bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := extQuickHTTP.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			visualEmbedUnhealthyUntil.Store(time.Now().Add(20 * time.Second).UnixNano())
		}
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		if resp.StatusCode >= 500 {
			visualEmbedUnhealthyUntil.Store(time.Now().Add(20 * time.Second).UnixNano())
		}
		return nil
	}
	visualEmbedUnhealthyUntil.Store(0)
	var out struct {
		Embedding []float32 `json:"embedding"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || len(out.Embedding) < 64 {
		return nil
	}
	visualQueryCacheMu.Lock()
	if len(visualQueryCache) > 256 {
		visualQueryCache = map[string][]float32{}
	}
	visualQueryCache[key] = out.Embedding
	visualQueryCacheMu.Unlock()
	return out.Embedding
}

func mlPostJSON(ctx context.Context, url string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := extHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// ---- Extensions Overview & Config ----

func (s *Service) loadStageOverrides(ctx context.Context) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	if s.DB == nil || !s.DB.IsSQLite() {
		return out
	}
	rows, err := s.DB.Query(ctx, `SELECT extension_id, config_json FROM extension_v2_config`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if rows.Scan(&id, &raw) == nil {
			var cfg map[string]bool
			if json.Unmarshal([]byte(raw), &cfg) == nil {
				out[id] = cfg
			}
		}
	}
	return out
}

func (s *Service) ExtensionsOverview(ctx context.Context, a Actor) (*ExtensionsOverviewOut, error) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return &ExtensionsOverviewOut{Extensions: defaultExtensionDefs()}, nil
	}
	_ = s.ensureExtensionsV2Schema(ctx)
	overrides := s.loadStageOverrides(ctx)
	defs := defaultExtensionDefs()
	// Every count is over the host mounts the caller can read: what workers
	// found in files someone can't open is not theirs to count.
	readable := s.readableHostMounts(ctx, a)
	countBy := func(q string, into map[string]int64, extra string) {
		rows, err := s.DB.Query(ctx, q)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var mount, key string
			var cnt int64
			if rows.Scan(&mount, &key, &cnt) == nil && readable[mount] {
				if extra != "" {
					key = extra
				}
				into[key] += cnt
			}
		}
	}

	extCounts := map[string]int64{}
	countBy(`SELECT mount, extension_id, COUNT(*) FROM node_enrichments GROUP BY mount, extension_id`, extCounts, "")
	countBy(`SELECT mount, '', COUNT(*) FROM host_mount_embeddings WHERE rel_path LIKE '%.md' GROUP BY mount`, extCounts, "pock.markdown")

	spaceCounts := map[string]int64{}
	countBy(`SELECT mount, space, COUNT(*) FROM node_vectors GROUP BY mount, space`, spaceCounts, "")
	countBy(`SELECT mount, '', COUNT(*) FROM host_mount_embeddings GROUP BY mount`, spaceCounts, "text_semantic")

	for i := range defs {
		defs[i].EnrichedCount = extCounts[defs[i].ID]
		if ov, ok := overrides[defs[i].ID]; ok {
			for j := range defs[i].Stages {
				if en, exists := ov[defs[i].Stages[j].ID]; exists {
					defs[i].Stages[j].Enabled = en
				}
			}
		}
		for j := range defs[i].Spaces {
			defs[i].Spaces[j].Count = spaceCounts[defs[i].Spaces[j].Space]
		}
	}

	var entCount int64
	for _, v := range s.visibleEntities(ctx, readable) {
		if v.storedNodes > 0 {
			entCount++
		}
	}
	music := map[string]int64{}
	countBy(`SELECT mount, '', COUNT(*) FROM node_enrichments WHERE music_json != '' AND music_json != '{}' GROUP BY mount`, music, "music")
	musicCount := music["music"]

	runs := s.ListEnrichmentRuns(ctx, a, 12)
	return &ExtensionsOverviewOut{
		Extensions:  defs,
		Backends:    s.checkMLBackends(ctx),
		Runs:        runs,
		Entities:    entCount,
		MusicTracks: musicCount,
	}, nil
}

func (s *Service) UpdateExtensionStageConfig(ctx context.Context, extID string, stages map[string]bool) error {
	if s.DB == nil || !s.DB.IsSQLite() {
		return errors.New("sqlite required")
	}
	_ = s.ensureExtensionsV2Schema(ctx)
	cur := s.loadStageOverrides(ctx)[extID]
	if cur == nil {
		cur = map[string]bool{}
	}
	for k, v := range stages {
		cur[k] = v
	}
	b, _ := json.Marshal(cur)
	_, err := s.DB.Exec(ctx, `
		INSERT INTO extension_v2_config (extension_id, config_json, updated_at)
		VALUES ($1, $2, $3)
		ON CONFLICT(extension_id) DO UPDATE SET config_json = excluded.config_json, updated_at = excluded.updated_at
	`, extID, string(b), time.Now().Unix())
	return err
}

// ListEnrichmentRuns is the latest runs the caller may see: a run over one
// host mount to those who can read that mount, a run over every mount (or
// by tag across them) to admins only.
func (s *Service) ListEnrichmentRuns(ctx context.Context, a Actor, limit int) []EnrichmentRun {
	if s.DB == nil || !s.DB.IsSQLite() {
		return []EnrichmentRun{}
	}
	if limit <= 0 {
		limit = 20
	}
	readable := s.readableHostMounts(ctx, a)
	wholeDrive := a.User.IsAdmin() && scopeRoot(a) == nil
	rows, err := s.DB.Query(ctx, `
		SELECT id, scope_label, scope_mount, scope_rel, scope_tag, extension_id,
		       stages_json, spaces_json, force, status, total, done, failed, message, started_at, finished_at
		FROM enrichment_runs
		ORDER BY started_at DESC
		LIMIT $1
	`, limit*10)
	if err != nil {
		return []EnrichmentRun{}
	}
	defer rows.Close()
	out := []EnrichmentRun{}
	for rows.Next() {
		var r EnrichmentRun
		var stJSON, spJSON string
		var forceInt int
		if rows.Scan(&r.ID, &r.ScopeLabel, &r.ScopeMount, &r.ScopeRel, &r.ScopeTag, &r.ExtensionID,
			&stJSON, &spJSON, &forceInt, &r.Status, &r.Total, &r.Done, &r.Failed, &r.Message, &r.StartedAt, &r.FinishedAt) == nil {
			if r.ScopeMount == "" && !wholeDrive || r.ScopeMount != "" && !readable[r.ScopeMount] {
				continue
			}
			if len(out) >= limit {
				break
			}
			r.Force = forceInt != 0
			_ = json.Unmarshal([]byte(stJSON), &r.Stages)
			_ = json.Unmarshal([]byte(spJSON), &r.Spaces)
			if r.Stages == nil {
				r.Stages = []string{}
			}
			if r.Spaces == nil {
				r.Spaces = []string{}
			}
			out = append(out, r)
		}
	}
	return out
}

// ---- Single-File Enrichment Metadata Read ----

func (s *Service) GetNodeEnrichment(ctx context.Context, a Actor, id uuid.UUID) (*NodeEnrichmentOut, error) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return nil, ErrNotFound
	}
	_ = s.ensureExtensionsV2Schema(ctx)
	m, rel, ok := s.resolveHostNode(ctx, id)
	if !ok {
		return nil, ErrNotFound
	}
	if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
		return nil, err
	}

	out := &NodeEnrichmentOut{
		NodeID:             id.String(),
		ExtensionID:        extensionIDForFile(path.Base(rel)),
		Status:             "none",
		TranscriptSegments: []TranscriptSegment{},
		VLMTags:            []string{},
		Entities:           []NodeEntityRef{},
		Vectors:            []NodeVectorInfo{},
		Stages:             map[string]any{},
	}

	var hasAudioInt int
	var lufs *float64
	var segsJSON, tagsJSON, musicJSON, stagesJSON string
	err := s.DB.QueryRow(ctx, `
		SELECT extension_id, status, duration_secs, width, height, has_audio, loudness_lufs,
		       transcript, transcript_lang, transcript_segments_json, ocr_text, description,
		       vlm_tags_json, emotion, template_name, music_json, stages_json, updated_at
		FROM node_enrichments
		WHERE mount = $1 AND rel_path = $2
	`, m.Name, rel).Scan(
		&out.ExtensionID, &out.Status, &out.DurationSecs, &out.Width, &out.Height, &hasAudioInt, &lufs,
		&out.Transcript, &out.TranscriptLang, &segsJSON, &out.OCRText, &out.Description,
		&tagsJSON, &out.Emotion, &out.TemplateName, &musicJSON, &stagesJSON, &out.UpdatedAt,
	)
	if err == nil {
		out.HasAudio = hasAudioInt != 0
		out.LoudnessLUFS = lufs
		_ = json.Unmarshal([]byte(segsJSON), &out.TranscriptSegments)
		_ = json.Unmarshal([]byte(tagsJSON), &out.VLMTags)
		_ = json.Unmarshal([]byte(stagesJSON), &out.Stages)
		if musicJSON != "" && musicJSON != "{}" && musicJSON != "null" {
			var mi MusicTrackInfo
			if json.Unmarshal([]byte(musicJSON), &mi) == nil && (mi.Title != "" || mi.Artist != "") {
				out.Music = &mi
			}
		}
	}

	if rows, err := s.DB.Query(ctx, `
		SELECT c.id, COALESCE(NULLIF(c.name, ''), NULLIF(c.auto_name, ''), 'Person #' || c.id),
		       MAX(ne.det_score), c.face_count
		FROM node_entities ne
		JOIN entity_clusters c ON c.id = ne.cluster_id
		WHERE ne.mount = $1 AND ne.rel_path = $2 AND ne.rejected = 0
		GROUP BY c.id
		ORDER BY c.face_count DESC
		LIMIT 16
	`, m.Name, rel); err == nil {
		for rows.Next() {
			var er NodeEntityRef
			if rows.Scan(&er.ClusterID, &er.Name, &er.Score, &er.FaceCount) == nil {
				er.CropURL = fmt.Sprintf("/api/v1/entities/%d/crop", er.ClusterID)
				out.Entities = append(out.Entities, er)
			}
		}
		rows.Close()
	}

	if rows, err := s.DB.Query(ctx, `
		SELECT space, model, dim, updated_at FROM node_vectors WHERE mount = $1 AND rel_path = $2
	`, m.Name, rel); err == nil {
		for rows.Next() {
			var vi NodeVectorInfo
			if rows.Scan(&vi.Space, &vi.Model, &vi.Dim, &vi.UpdatedAt) == nil {
				out.Vectors = append(out.Vectors, vi)
			}
		}
		rows.Close()
	}
	if len(out.Vectors) == 0 {
		var model string
		var mt int64
		if s.DB.QueryRow(ctx, `SELECT model, mtime_unix FROM host_mount_embeddings WHERE mount = $1 AND rel_path = $2`, m.Name, rel).Scan(&model, &mt) == nil {
			out.Vectors = append(out.Vectors, NodeVectorInfo{Space: "text_semantic", Model: model, Dim: 768, UpdatedAt: mt})
		}
	}

	return out, nil
}

// ---- Generalized Live Enrichment Pipeline (Video / Image / Audio / Docs) ----

func probeMediaFile(ctx context.Context, absPath string) (duration float64, width, height int, hasAudio bool) {
	out, err := exec.CommandContext(ctx, "ffprobe",
		"-v", "quiet", "-print_format", "json", "-show_format", "-show_streams", absPath).Output()
	if err != nil {
		return
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
	}
	if json.Unmarshal(out, &parsed) != nil {
		return
	}
	duration, _ = strconv.ParseFloat(parsed.Format.Duration, 64)
	for _, st := range parsed.Streams {
		if st.CodecType == "video" && width == 0 {
			width, height = st.Width, st.Height
		}
		if st.CodecType == "audio" {
			hasAudio = true
		}
	}
	return
}

func extractVideoFrames(ctx context.Context, absPath string, duration float64, outDir string) []string {
	var timestamps []float64
	if duration <= 1.5 {
		timestamps = []float64{0.2}
	} else if duration <= 10 {
		timestamps = []float64{duration * 0.15, duration * 0.5, duration * 0.85}
	} else {
		n := 5
		if duration > 45 {
			n = 7
		}
		for i := 0; i < n; i++ {
			frac := (float64(i) + 0.5) / float64(n)
			timestamps = append(timestamps, duration*frac)
		}
	}
	var paths []string
	for i, ts := range timestamps {
		out := filepath.Join(outDir, fmt.Sprintf("frame_%02d.jpg", i))
		cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-ss", fmt.Sprintf("%.2f", ts),
			"-i", absPath, "-frames:v", "1", "-q:v", "3", "-vf", "scale='min(960,iw)':-2", out)
		if cmd.Run() == nil {
			if st, err := os.Stat(out); err == nil && st.Size() > 0 {
				paths = append(paths, out)
			}
		}
	}
	return paths
}

var ebur128Re = regexp.MustCompile(`I:\s*(-?\d+(?:\.\d+)?)\s*LUFS`)

func measureAudioLoudness(ctx context.Context, absPath string) *float64 {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-i", absPath, "-af", "ebur128=framelog=quiet", "-f", "null", "-")
	stderr, err := cmd.CombinedOutput()
	if err != nil && len(stderr) == 0 {
		return nil
	}
	matches := ebur128Re.FindAllStringSubmatch(string(stderr), -1)
	if len(matches) == 0 {
		return nil
	}
	v, err := strconv.ParseFloat(matches[len(matches)-1][1], 64)
	if err != nil || v <= -69.0 {
		return nil
	}
	return &v
}

func recognizeMusicShazam(ctx context.Context, absPath string) *MusicTrackInfo {
	py := shazamPythonBin()
	if py == "" {
		return nil
	}
	mctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	const script = `import asyncio, contextlib, json, sys
with contextlib.redirect_stdout(sys.stderr):
    from shazamio import Shazam
    res = asyncio.run(Shazam().recognize(sys.argv[1]))
print(json.dumps(res or {}))`
	out, err := exec.CommandContext(mctx, py, "-c", script, absPath).Output()
	if err != nil || len(out) == 0 {
		return nil
	}
	var res struct {
		Track *struct {
			Title    string `json:"title"`
			Subtitle string `json:"subtitle"`
			Images   struct {
				CoverArt string `json:"coverart"`
			} `json:"images"`
			Genres struct {
				Primary string `json:"primary"`
			} `json:"genres"`
		} `json:"track"`
	}
	if json.Unmarshal(out, &res) != nil || res.Track == nil || res.Track.Title == "" {
		return nil
	}
	return &MusicTrackInfo{
		Title:    res.Track.Title,
		Artist:   res.Track.Subtitle,
		Genre:    res.Track.Genres.Primary,
		CoverURL: res.Track.Images.CoverArt,
		Source:   "shazam",
	}
}

func describeWithOllamaVLM(ctx context.Context, framePaths []string, transcript, ocr, music string) (desc string, tags []string, templateName, emotion string, err error) {
	if len(framePaths) == 0 {
		return "", nil, "", "", errors.New("no frames")
	}
	if len(framePaths) > 4 {
		framePaths = framePaths[:4]
	}
	imgs := make([]string, 0, len(framePaths))
	for _, fp := range framePaths {
		b, rerr := os.ReadFile(fp)
		if rerr == nil && len(b) > 0 {
			imgs = append(imgs, base64.StdEncoding.EncodeToString(b))
		}
	}
	if len(imgs) == 0 {
		return "", nil, "", "", errors.New("unreadable frames")
	}
	var ctxParts []string
	if transcript != "" {
		ctxParts = append(ctxParts, "Transcript: "+firstShortSentence(transcript, 300))
	}
	if ocr != "" {
		ctxParts = append(ctxParts, "On-screen text: "+firstShortSentence(ocr, 240))
	}
	if music != "" {
		ctxParts = append(ctxParts, "Music: "+music)
	}
	prompt := fmt.Sprintf(`You are indexing a media file for a personal drive search engine. You are given %d chronological frame(s).
Return ONLY a JSON object with keys:
- "description": 2-3 concise sentences describing what happens visually and contextually.
- "subjects": array of 3-8 short lowercase tags (people, animals, objects, topics, setting).
- "template": recognizable format/template name if any, else "".
- "emotion": 1-2 words for tone/mood (e.g. "funny", "calm", "energetic", "absurd", "informative").
%s`, len(imgs), strings.Join(ctxParts, "\n"))

	payload := map[string]any{
		"model":  vlmModelName(),
		"stream": false,
		"format": "json",
		"messages": []map[string]any{
			{"role": "user", "content": prompt, "images": imgs},
		},
	}
	var resp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	vctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	if err := mlPostJSON(vctx, ollamaBaseURL()+"/api/chat", payload, &resp); err != nil {
		return "", nil, "", "", err
	}
	var parsed struct {
		Description string   `json:"description"`
		Subjects    []string `json:"subjects"`
		Template    string   `json:"template"`
		Emotion     string   `json:"emotion"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Message.Content)), &parsed); err != nil {
		return "", nil, "", "", err
	}
	return strings.TrimSpace(parsed.Description), parsed.Subjects, strings.TrimSpace(parsed.Template), strings.TrimSpace(parsed.Emotion), nil
}

func averageNormalizeVectors(vecs [][]float32) []float32 {
	if len(vecs) == 0 {
		return nil
	}
	dim := len(vecs[0])
	if dim == 0 {
		return nil
	}
	sum := make([]float64, dim)
	cnt := 0
	for _, v := range vecs {
		if len(v) != dim {
			continue
		}
		for i, x := range v {
			sum[i] += float64(x)
		}
		cnt++
	}
	if cnt == 0 {
		return nil
	}
	var norm float64
	for i := range sum {
		sum[i] /= float64(cnt)
		norm += sum[i] * sum[i]
	}
	norm = math.Sqrt(norm)
	if norm <= 1e-12 {
		return nil
	}
	out := make([]float32, dim)
	for i, x := range sum {
		out[i] = float32(x / norm)
	}
	return out
}

func buildCompositeEnrichmentDoc(name, rel, desc, transcript, ocr, emotion, templateName string, tags []string, music *MusicTrackInfo, people []string) string {
	var parts []string
	if desc != "" {
		parts = append(parts, desc)
	}
	if transcript != "" {
		parts = append(parts, transcript)
	}
	if ocr != "" {
		parts = append(parts, ocr)
	}
	if len(tags) > 0 {
		parts = append(parts, "Tags: "+strings.Join(tags, ", "))
	}
	if templateName != "" {
		parts = append(parts, "Template: "+templateName)
	}
	if emotion != "" {
		parts = append(parts, "Tone: "+emotion)
	}
	if music != nil && (music.Title != "" || music.Artist != "") {
		parts = append(parts, "Music: "+strings.TrimSpace(music.Artist+" - "+music.Title))
	}
	if len(people) > 0 {
		parts = append(parts, "People: "+strings.Join(people, ", "))
	}
	if len(parts) == 0 {
		parts = append(parts, strings.ReplaceAll(rel, "/", " "))
	}
	return strings.Join(parts, "\n")
}

func (s *Service) EnrichSingleNode(ctx context.Context, a Actor, id uuid.UUID, wantedStages []string, force bool) (*NodeEnrichmentOut, error) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return nil, errors.New("sqlite required")
	}
	_ = s.ensureExtensionsV2Schema(ctx)
	m, rel, ok := s.resolveHostNode(ctx, id)
	if !ok {
		return nil, ErrNotFound
	}
	if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
		return nil, err
	}
	if err := s.enrichHostFile(ctx, m, rel, wantedStages, force); err != nil {
		return nil, err
	}
	return s.GetNodeEnrichment(ctx, a, id)
}

func (s *Service) enrichHostFile(ctx context.Context, m *hostMount, rel string, wantedStages []string, force bool) error {
	absPath, err := m.absPath(rel)
	if err != nil {
		return err
	}
	st, err := os.Stat(absPath)
	if err != nil || st.IsDir() {
		return errors.New("not a regular file")
	}
	extID := extensionIDForFile(st.Name())
	if extID == "" {
		return errors.New("no extension provider for file type")
	}

	stageEnabled := map[string]bool{}
	overrides := s.loadStageOverrides(ctx)[extID]
	for _, d := range defaultExtensionDefs() {
		if d.ID == extID {
			for _, stDef := range d.Stages {
				en := stDef.Enabled
				if v, ok := overrides[stDef.ID]; ok {
					en = v
				}
				stageEnabled[stDef.ID] = en
			}
		}
	}
	if len(wantedStages) > 0 {
		for k := range stageEnabled {
			stageEnabled[k] = false
		}
		for _, ws := range wantedStages {
			stageEnabled[ws] = true
		}
	}

	var dur float64
	var w, h, hasAudioInt int
	var lufs *float64
	var tx, txLang, segsJSON, ocr, desc, tagsJSON, emotion, tmpl, musicJSON, stagesJSON string
	segsJSON, tagsJSON, stagesJSON = "[]", "[]", "{}"
	_ = s.DB.QueryRow(ctx, `
		SELECT duration_secs, width, height, has_audio, loudness_lufs,
		       transcript, transcript_lang, transcript_segments_json, ocr_text, description,
		       vlm_tags_json, emotion, template_name, music_json, stages_json
		FROM node_enrichments WHERE mount = $1 AND rel_path = $2
	`, m.Name, rel).Scan(&dur, &w, &h, &hasAudioInt, &lufs, &tx, &txLang, &segsJSON, &ocr, &desc, &tagsJSON, &emotion, &tmpl, &musicJSON, &stagesJSON)

	hasAudio := hasAudioInt != 0
	var segs []TranscriptSegment
	var vlmTags []string
	var music *MusicTrackInfo
	stagesLog := map[string]any{}
	_ = json.Unmarshal([]byte(segsJSON), &segs)
	_ = json.Unmarshal([]byte(tagsJSON), &vlmTags)
	_ = json.Unmarshal([]byte(stagesJSON), &stagesLog)
	if musicJSON != "" && musicJSON != "{}" {
		var mi MusicTrackInfo
		if json.Unmarshal([]byte(musicJSON), &mi) == nil && (mi.Title != "" || mi.Artist != "") {
			music = &mi
		}
	}

	tmpDir, err := os.MkdirTemp("", "pock-extv2-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	if stageEnabled["probe"] && (force || (dur == 0 && w == 0)) {
		dur, w, h, hasAudio = probeMediaFile(ctx, absPath)
		stagesLog["probe"] = map[string]any{"ok": true, "duration": dur, "w": w, "h": h, "audio": hasAudio}
	}

	var framePaths []string
	needFrames := stageEnabled["ocr"] || stageEnabled["vlm_describe"] || stageEnabled["faces"] || stageEnabled["embed_visual"]
	if needFrames {
		if extID == "pock.image" {
			framePaths = []string{absPath}
		} else if extID == "pock.video" {
			framePaths = extractVideoFrames(ctx, absPath, dur, tmpDir)
		}
	}

	if stageEnabled["transcribe"] && (extID == "pock.audio" || hasAudio) && (force || tx == "") {
		var tr struct {
			Text     string              `json:"text"`
			Language string              `json:"language"`
			Segments []TranscriptSegment `json:"segments"`
		}
		if err := mlPostJSON(ctx, mlServerBaseURL()+"/transcribe", map[string]string{"path": absPath}, &tr); err == nil {
			tx = strings.TrimSpace(tr.Text)
			txLang = tr.Language
			segs = tr.Segments
			stagesLog["transcribe"] = map[string]any{"ok": true, "segments": len(segs)}
		} else {
			stagesLog["transcribe"] = map[string]any{"ok": false, "err": err.Error()}
		}
	}

	if stageEnabled["ocr"] && len(framePaths) > 0 && (force || ocr == "") {
		var ocrRes struct {
			Results []struct {
				Lines []string `json:"lines"`
				Text  string   `json:"text"`
			} `json:"results"`
		}
		if err := mlPostJSON(ctx, mlServerBaseURL()+"/ocr", map[string]any{"paths": framePaths}, &ocrRes); err == nil {
			seenLines := map[string]bool{}
			var uniq []string
			for _, r := range ocrRes.Results {
				for _, ln := range r.Lines {
					ln = strings.TrimSpace(ln)
					key := strings.ToLower(ln)
					if len(ln) >= 2 && !seenLines[key] {
						seenLines[key] = true
						uniq = append(uniq, ln)
					}
				}
			}
			ocr = strings.Join(uniq, "\n")
			stagesLog["ocr"] = map[string]any{"ok": true, "lines": len(uniq)}
		} else {
			stagesLog["ocr"] = map[string]any{"ok": false, "err": err.Error()}
		}
	}

	if stageEnabled["music"] && (extID == "pock.audio" || hasAudio) && (force || music == nil) {
		if mi := recognizeMusicShazam(ctx, absPath); mi != nil {
			music = mi
			stagesLog["music"] = map[string]any{"ok": true, "title": mi.Title, "artist": mi.Artist}
		} else {
			stagesLog["music"] = map[string]any{"ok": true, "matched": false}
		}
	}

	if stageEnabled["vlm_describe"] && len(framePaths) > 0 && (force || desc == "") {
		musicStr := ""
		if music != nil {
			musicStr = strings.TrimSpace(music.Artist + " - " + music.Title)
		}
		if d, tg, tm, em, err := describeWithOllamaVLM(ctx, framePaths, tx, ocr, musicStr); err == nil && d != "" {
			desc = d
			if len(tg) > 0 {
				vlmTags = tg
			}
			if tm != "" {
				tmpl = tm
			}
			if em != "" {
				emotion = em
			}
			stagesLog["vlm_describe"] = map[string]any{"ok": true, "model": vlmModelName()}
		} else if err != nil {
			stagesLog["vlm_describe"] = map[string]any{"ok": false, "err": err.Error()}
		}
	}

	if stageEnabled["loudness"] && (extID == "pock.audio" || hasAudio) && (force || lufs == nil) {
		if v := measureAudioLoudness(ctx, absPath); v != nil {
			lufs = v
			stagesLog["loudness"] = map[string]any{"ok": true, "lufs": *v}
		}
	}

	if stageEnabled["faces"] && len(framePaths) > 0 {
		cropDir := filepath.Join(extensionDataDir(), "face_crops")
		var faceRes struct {
			Results []struct {
				Faces []struct {
					BBox      []int     `json:"bbox"`
					Score     float64   `json:"score"`
					Embedding []float32 `json:"embedding"`
					CropPath  string    `json:"crop_path"`
				} `json:"faces"`
			} `json:"results"`
		}
		if err := mlPostJSON(ctx, mlServerBaseURL()+"/faces", map[string]any{
			"paths":    framePaths,
			"crop_dir": cropDir,
		}, &faceRes); err == nil {
			added := 0
			for fidx, fr := range faceRes.Results {
				for _, fc := range fr.Faces {
					if len(fc.Embedding) < 128 {
						continue
					}
					cid := s.assignOrCreateEntityCluster(ctx, m.Name, fc.Embedding, fc.CropPath)
					bb, _ := json.Marshal(fc.BBox)
					_, _ = s.DB.Exec(ctx, `
						INSERT INTO node_entities (mount, rel_path, cluster_id, frame_idx, bbox_json, det_score, crop_path, rejected, embedding)
						VALUES ($1, $2, $3, $4, $5, $6, $7, 0, $8)
					`, m.Name, rel, cid, fidx, string(bb), fc.Score, fc.CropPath, packFloat32s(fc.Embedding))
					added++
				}
			}
			stagesLog["faces"] = map[string]any{"ok": true, "detected": added}
		} else {
			stagesLog["faces"] = map[string]any{"ok": false, "err": err.Error()}
		}
	}

	if stageEnabled["embed_visual"] && len(framePaths) > 0 {
		var imgRes struct {
			Embeddings [][]float32 `json:"embeddings"`
		}
		if err := mlPostJSON(ctx, mlServerBaseURL()+"/embed/image", map[string]any{"paths": framePaths}, &imgRes); err == nil {
			if pooled := averageNormalizeVectors(imgRes.Embeddings); len(pooled) > 0 {
				now := time.Now().Unix()
				_, _ = s.DB.Exec(ctx, `
					INSERT INTO node_vectors (mount, rel_path, space, model, revision, dim, doc_sha256, vec, updated_at)
					VALUES ($1, $2, 'visual_clip', 'google/siglip2-base-patch16-256', 'v2', $3, '', $4, $5)
					ON CONFLICT(mount, rel_path, space) DO UPDATE SET
						model = excluded.model, dim = excluded.dim, vec = excluded.vec, updated_at = excluded.updated_at
				`, m.Name, rel, len(pooled), packFloat32s(pooled), now)
				stagesLog["embed_visual"] = map[string]any{"ok": true, "dim": len(pooled)}
			}
		} else {
			stagesLog["embed_visual"] = map[string]any{"ok": false, "err": err.Error()}
		}
	}

	var docText string
	if extID == "pock.markdown" || extID == "pock.code" {
		docText = readHostTextContent(absPath, st.Size())
	} else {
		var people []string
		if rows, err := s.DB.Query(ctx, `
			SELECT DISTINCT COALESCE(NULLIF(c.name, ''), c.auto_name)
			FROM node_entities ne JOIN entity_clusters c ON c.id = ne.cluster_id
			WHERE ne.mount = $1 AND ne.rel_path = $2 AND ne.rejected = 0
		`, m.Name, rel); err == nil {
			for rows.Next() {
				var pn string
				if rows.Scan(&pn) == nil && pn != "" {
					people = append(people, pn)
				}
			}
			rows.Close()
		}
		docText = buildCompositeEnrichmentDoc(st.Name(), rel, desc, tx, ocr, emotion, tmpl, vlmTags, music, people)
	}
	sum := sha256.Sum256([]byte(docText))
	docSHA := hex.EncodeToString(sum[:])

	if stageEnabled["embed_text"] && s.Embed != nil && s.Embed.Enabled() && strings.TrimSpace(docText) != "" {
		if vecs, err := s.Embed.EmbedDocuments(ctx, []string{docText}); err == nil && len(vecs) == 1 && len(vecs[0]) > 0 {
			now := time.Now().Unix()
			_, _ = s.DB.Exec(ctx, `
				INSERT INTO node_vectors (mount, rel_path, space, model, revision, dim, doc_sha256, vec, updated_at)
				VALUES ($1, $2, 'text_semantic', $3, 'v2', $4, $5, $6, $7)
				ON CONFLICT(mount, rel_path, space) DO UPDATE SET
					model = excluded.model, dim = excluded.dim, doc_sha256 = excluded.doc_sha256,
					vec = excluded.vec, updated_at = excluded.updated_at
			`, m.Name, rel, s.Embed.Model(), len(vecs[0]), docSHA, packFloat32s(vecs[0]), now)
			stagesLog["embed_text"] = map[string]any{"ok": true, "dim": len(vecs[0])}
		} else if err != nil {
			stagesLog["embed_text"] = map[string]any{"ok": false, "err": err.Error()}
		}
	}

	segsB, _ := json.Marshal(segs)
	tagsB, _ := json.Marshal(vlmTags)
	stagesB, _ := json.Marshal(stagesLog)
	musicB := ""
	if music != nil {
		if mb, err := json.Marshal(music); err == nil {
			musicB = string(mb)
		}
	}
	hasAudInt := 0
	if hasAudio {
		hasAudInt = 1
	}
	now := time.Now().Unix()
	_, err = s.DB.Exec(ctx, `
		INSERT INTO node_enrichments (
			mount, rel_path, extension_id, status, duration_secs, width, height, has_audio, loudness_lufs,
			transcript, transcript_lang, transcript_segments_json, ocr_text, description,
			vlm_tags_json, emotion, template_name, music_json, stages_json, doc_sha256, updated_at
		) VALUES ($1,$2,$3,'done',$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
		ON CONFLICT(mount, rel_path) DO UPDATE SET
			extension_id=excluded.extension_id, status='done', duration_secs=excluded.duration_secs,
			width=excluded.width, height=excluded.height, has_audio=excluded.has_audio, loudness_lufs=excluded.loudness_lufs,
			transcript=excluded.transcript, transcript_lang=excluded.transcript_lang,
			transcript_segments_json=excluded.transcript_segments_json, ocr_text=excluded.ocr_text,
			description=excluded.description, vlm_tags_json=excluded.vlm_tags_json,
			emotion=excluded.emotion, template_name=excluded.template_name,
			music_json=excluded.music_json, stages_json=excluded.stages_json,
			doc_sha256=excluded.doc_sha256, updated_at=excluded.updated_at
	`, m.Name, rel, extID, dur, w, h, hasAudInt, lufs, tx, txLang, string(segsB), ocr, desc,
		string(tagsB), emotion, tmpl, musicB, string(stagesB), docSHA, now)
	if err != nil {
		return err
	}

	_, _ = s.DB.Exec(ctx, `
		INSERT INTO host_mount_index (mount, rel_path, name, kind, size, mtime_unix, mime, content)
		VALUES ($1, $2, $3, 'file', $4, $5, $6, $7)
		ON CONFLICT(mount, rel_path) DO UPDATE SET
			size=excluded.size, mtime_unix=excluded.mtime_unix, mime=excluded.mime, content=excluded.content
	`, m.Name, rel, st.Name(), st.Size(), st.ModTime().Unix(), hostFTSMime(st.Name()), docText)
	var rowid int64
	if s.DB.QueryRow(ctx, `SELECT rowid FROM host_mount_index WHERE mount = $1 AND rel_path = $2`, m.Name, rel).Scan(&rowid) == nil {
		_, _ = s.DB.Exec(ctx, `INSERT INTO host_mount_fts(host_mount_fts, rowid, name, rel_path, content) VALUES('delete', $1, $2, $3, '')`, rowid, st.Name(), rel)
		_, _ = s.DB.Exec(ctx, `INSERT INTO host_mount_fts(rowid, name, rel_path, content) VALUES($1, $2, $3, $4)`, rowid, st.Name(), rel, docText)
	}

	invalidateAllVectorCaches()
	return nil
}

func (s *Service) assignOrCreateEntityCluster(ctx context.Context, mount string, emb []float32, cropPath string) int64 {
	rows, err := s.DB.Query(ctx, `SELECT id, centroid, face_count FROM entity_clusters WHERE centroid IS NOT NULL`)
	var bestID int64
	bestSim := 0.56
	if err == nil {
		for rows.Next() {
			var cid int64
			var raw []byte
			var fc int
			if rows.Scan(&cid, &raw, &fc) == nil {
				cvec := unpackFloat32s(raw)
				if len(cvec) == len(emb) {
					sim := dotFloat32(emb, cvec)
					if sim > bestSim {
						bestSim = sim
						bestID = cid
					}
				}
			}
		}
		rows.Close()
	}
	now := time.Now().Unix()
	if bestID > 0 {
		_, _ = s.DB.Exec(ctx, `UPDATE entity_clusters SET face_count = face_count + 1, node_count = node_count + 1, updated_at = $1 WHERE id = $2`, now, bestID)
		return bestID
	}
	var newID int64
	_ = s.DB.QueryRow(ctx, `
		INSERT INTO entity_clusters (mount, name, auto_name, face_count, node_count, representative_crop, centroid, updated_at)
		VALUES ($1, '', '', 1, 1, $2, $3, $4)
		RETURNING id
	`, mount, cropPath, packFloat32s(emb), now).Scan(&newID)
	return newID
}

// ---- Resumable Background Enrichment & Re-Embed v2 Runs ----

func (s *Service) StartEnrichmentRun(ctx context.Context, a Actor, in StartEnrichmentRunIn) (*EnrichmentRun, error) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return nil, errors.New("sqlite required")
	}
	_ = s.ensureExtensionsV2Schema(ctx)

	scopeLabel := "Entire Drive"
	scopeMount, scopeRel := "", ""
	if in.FolderID != "" {
		if fid, err := uuid.Parse(in.FolderID); err == nil {
			if m, rel, ok := s.resolveHostNode(ctx, fid); ok {
				if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
					return nil, err
				}
				scopeMount, scopeRel = m.Name, rel
				if rel == "" {
					scopeLabel = m.Name
				} else {
					scopeLabel = path.Base(rel)
				}
			}
		}
	}
	if in.Tag != "" {
		if scopeLabel == "Entire Drive" {
			scopeLabel = "#" + in.Tag
		} else {
			scopeLabel += " · #" + in.Tag
		}
	}

	type target struct {
		mount string
		rel   string
		extID string
	}
	var targets []target
	q := `SELECT mount, rel_path, name FROM host_mount_index WHERE kind = 'file'`
	var args []any
	if scopeMount != "" {
		q += ` AND mount = $1`
		args = append(args, scopeMount)
		if scopeRel != "" {
			q += ` AND (rel_path = $2 OR rel_path LIKE $3)`
			args = append(args, scopeRel, scopeRel+"/%")
		}
	}
	q += ` ORDER BY mtime_unix DESC`
	if in.Limit > 0 {
		args = append(args, in.Limit)
		q += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := s.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	allTags := s.loadAllHostTags(ctx)
	for rows.Next() {
		var mn, rl, nm string
		if rows.Scan(&mn, &rl, &nm) == nil {
			eid := extensionIDForFile(nm)
			if eid == "" {
				continue
			}
			if in.ExtensionID != "" && eid != in.ExtensionID {
				continue
			}
			if in.Tag != "" {
				m := s.hostMounts.mounts[strings.ToLower(mn)]
				if m == nil {
					continue
				}
				eff := hostEffectiveTagsFromMap(m, rl, allTags[mn])
				if !hostTagsMatchFilters(eff, []TagFilter{{Name: in.Tag}}) {
					continue
				}
			}
			targets = append(targets, target{mount: mn, rel: rl, extID: eid})
		}
	}
	rows.Close()

	runID := uuid.New().String()
	now := time.Now().Unix()
	stages := in.Stages
	if stages == nil {
		stages = []string{}
	}
	spaces := in.Spaces
	if spaces == nil {
		spaces = []string{}
	}
	if len(stages) == 0 && len(spaces) > 0 {
		for _, sp := range spaces {
			if sp == "text_semantic" {
				stages = append(stages, "embed_text")
			} else if sp == "visual_clip" {
				stages = append(stages, "embed_visual")
			}
		}
	}

	stJSON, _ := json.Marshal(stages)
	spJSON, _ := json.Marshal(spaces)
	forceInt := 0
	if in.Force {
		forceInt = 1
	}
	run := &EnrichmentRun{
		ID:          runID,
		ScopeLabel:  scopeLabel,
		ScopeMount:  scopeMount,
		ScopeRel:    scopeRel,
		ScopeTag:    in.Tag,
		ExtensionID: in.ExtensionID,
		Stages:      stages,
		Spaces:      spaces,
		Force:       in.Force,
		Status:      "running",
		Total:       len(targets),
		StartedAt:   now,
	}
	_, _ = s.DB.Exec(ctx, `
		INSERT INTO enrichment_runs (id, scope_label, scope_mount, scope_rel, scope_tag, extension_id,
		                             stages_json, spaces_json, force, status, total, done, failed, message, started_at, finished_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'running',$10,0,0,'Starting...',$11,0)
	`, runID, scopeLabel, scopeMount, scopeRel, in.Tag, in.ExtensionID, string(stJSON), string(spJSON), forceInt, len(targets), now)

	go func() {
		bg := context.Background()
		done, failed := 0, 0
		for _, t := range targets {
			m := s.hostMounts.mounts[strings.ToLower(t.mount)]
			if m == nil {
				failed++
				continue
			}
			if !in.Force && len(stages) == 0 {
				var st string
				if s.DB.QueryRow(bg, `SELECT status FROM node_enrichments WHERE mount = $1 AND rel_path = $2`, t.mount, t.rel).Scan(&st) == nil && st == "done" {
					done++
					continue
				}
			}
			if err := s.enrichHostFile(bg, m, t.rel, stages, in.Force); err != nil {
				failed++
			} else {
				done++
			}
			if (done+failed)%3 == 0 || done+failed == len(targets) {
				_, _ = s.DB.Exec(bg, `UPDATE enrichment_runs SET done = $1, failed = $2, message = $3 WHERE id = $4`,
					done, failed, fmt.Sprintf("Processed %d / %d", done+failed, len(targets)), runID)
			}
		}
		_, _ = s.DB.Exec(bg, `UPDATE enrichment_runs SET status = 'done', done = $1, failed = $2, message = $3, finished_at = $4 WHERE id = $5`,
			done, failed, fmt.Sprintf("Completed %d files (%d failed)", done, failed), time.Now().Unix(), runID)
	}()

	return run, nil
}

// ---- Similar Files (Multi-Space Visual + Semantic) ----

func (s *Service) SimilarNodes(ctx context.Context, a Actor, id uuid.UUID, space string, limit int) ([]SearchHit, error) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return []SearchHit{}, nil
	}
	if limit <= 0 || limit > 40 {
		limit = 12
	}
	if space == "" {
		space = "hybrid"
	}
	m, rel, ok := s.resolveHostNode(ctx, id)
	if !ok {
		return []SearchHit{}, nil
	}
	if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
		return nil, err
	}

	visAll := s.getNodeVecCache(ctx, "visual_clip")
	txtAll := s.getNodeVecCache(ctx, "text_semantic")

	var qVis, qTxt []float32
	for i := range visAll {
		if visAll[i].mount == m.Name && visAll[i].rel == rel {
			qVis = visAll[i].vec
			break
		}
	}
	for i := range txtAll {
		if txtAll[i].mount == m.Name && txtAll[i].rel == rel {
			qTxt = txtAll[i].vec
			break
		}
	}
	if len(qVis) == 0 && len(qTxt) == 0 {
		return []SearchHit{}, nil
	}

	type acc struct {
		item  *nodeVecMemItem
		score float64
		match string
	}
	scores := map[string]*acc{}
	allowed := map[string]*hostMount{}
	if s.hostMounts != nil {
		for _, hm := range s.hostMounts.order {
			if _, err := s.hostAnchorAccess(ctx, a, hm); err == nil {
				allowed[hm.Name] = hm
			}
		}
	}

	addSpace := func(pool []nodeVecMemItem, qv []float32, weight float64, label string) {
		if len(qv) == 0 {
			return
		}
		for i := range pool {
			it := &pool[i]
			if it.mount == m.Name && it.rel == rel {
				continue
			}
			if _, ok := allowed[it.mount]; !ok {
				continue
			}
			if len(it.vec) != len(qv) {
				continue
			}
			sim := dotFloat32(qv, it.vec)
			if sim < 0.25 {
				continue
			}
			k := it.mount + "\x00" + it.rel
			if ex, ok := scores[k]; ok {
				ex.score += sim * weight
				ex.match = "hybrid"
			} else {
				scores[k] = &acc{item: it, score: sim * weight, match: label}
			}
		}
	}

	switch space {
	case "visual", "visual_clip":
		addSpace(visAll, qVis, 1.0, "visual")
	case "text", "text_semantic":
		addSpace(txtAll, qTxt, 1.0, "semantic")
	default:
		if len(qVis) > 0 && len(qTxt) > 0 {
			addSpace(visAll, qVis, 0.55, "visual")
			addSpace(txtAll, qTxt, 0.45, "semantic")
		} else if len(qVis) > 0 {
			addSpace(visAll, qVis, 1.0, "visual")
		} else {
			addSpace(txtAll, qTxt, 1.0, "semantic")
		}
	}

	ranked := make([]*acc, 0, len(scores))
	for _, v := range scores {
		ranked = append(ranked, v)
	}
	sort.Slice(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}

	allTags := s.loadAllHostTags(ctx)
	hits := make([]SearchHit, 0, len(ranked))
	for _, r := range ranked {
		hm := allowed[r.item.mount]
		if hm == nil {
			continue
		}
		s.registerHostEntries(ctx, hm.Name, []string{r.item.rel})
		nid := hostEntryID(hm.Name, r.item.rel)
		parentRel := path.Dir(r.item.rel)
		var parentID uuid.UUID
		if parentRel == "." || parentRel == "" {
			parentID = hm.AnchorID
		} else {
			s.registerHostEntries(ctx, hm.Name, []string{parentRel})
			parentID = hostEntryID(hm.Name, parentRel)
		}
		kind := "file"
		if r.item.kind == "folder" {
			kind = "folder"
		}
		node := &Node{
			ID:        nid,
			ParentID:  &parentID,
			Kind:      kind,
			Name:      r.item.name,
			Size:      r.item.size,
			Mime:      r.item.mime,
			UpdatedAt: time.Unix(r.item.mtime, 0),
			Tags:      hostEffectiveTagsFromMap(hm, r.item.rel, allTags[hm.Name]),
		}
		locName := hm.Name
		if parentRel != "." && parentRel != "" {
			locName = hm.Name + "/" + parentRel
		}
		snips := []Snippet{}
		if r.item.snippet != "" {
			snips = append(snips, Snippet{Text: r.item.snippet})
		}
		hits = append(hits, SearchHit{
			Node:         node,
			Score:        r.score,
			Relevance:    r.score,
			Match:        r.match,
			DisplayTitle: r.item.displayTitle,
			Snippets:     snips,
			Location:     &PathSegment{ID: &parentID, Name: locName},
		})
	}
	return hits, nil
}

// ---- Entities (People / Faces) & Music Track Discovery ----

// readableHostMounts is the host mounts whose folder the caller can read,
// by name. What extension workers derived from a host-mount file (faces,
// tracks, vectors, run scopes) is shown only through these.
func (s *Service) readableHostMounts(ctx context.Context, a Actor) map[string]bool {
	out := map[string]bool{}
	if s.hostMounts == nil || a.User == nil {
		return out
	}
	s.hostMounts.mu.RLock()
	mounts := append([]*hostMount(nil), s.hostMounts.order...)
	s.hostMounts.mu.RUnlock()
	for _, m := range mounts {
		if _, err := s.hostAnchorAccess(ctx, a, m); err == nil {
			out[m.Name] = true
		}
	}
	return out
}

// entityVisibility is one person cluster as the caller sees it: its faces
// and files in readable mounts, and whether any of it is elsewhere.
type entityVisibility struct {
	faces, nodes int64
	hidden       bool
	storedNodes  int64
}

// visibleEntities is the clusters with at least one face in a file the
// caller can read (readable from readableHostMounts).
func (s *Service) visibleEntities(ctx context.Context, readable map[string]bool) map[int64]*entityVisibility {
	out := map[int64]*entityVisibility{}
	hidden := map[int64]bool{}
	rows, err := s.DB.Query(ctx, `SELECT cluster_id, mount, COUNT(*), COUNT(DISTINCT rel_path) FROM node_entities WHERE rejected = 0 GROUP BY cluster_id, mount`)
	if err != nil {
		return out
	}
	for rows.Next() {
		var cid, faces, nodes int64
		var mount string
		if rows.Scan(&cid, &mount, &faces, &nodes) != nil {
			continue
		}
		if !readable[mount] {
			hidden[cid] = true
			continue
		}
		v := out[cid]
		if v == nil {
			v = &entityVisibility{}
			out[cid] = v
		}
		v.faces += faces
		v.nodes += nodes
	}
	rows.Close()
	if len(out) == 0 {
		return out
	}
	if rows, err := s.DB.Query(ctx, `SELECT id, node_count FROM entity_clusters`); err == nil {
		for rows.Next() {
			var cid, n int64
			if rows.Scan(&cid, &n) == nil {
				if v := out[cid]; v != nil {
					v.storedNodes = n
				}
			}
		}
		rows.Close()
	}
	for cid, v := range out {
		v.hidden = hidden[cid]
	}
	return out
}

// ListEntities is the people found in files the caller can read. A person
// also seen in files they can't read is listed with the counts of what they
// can read only.
func (s *Service) ListEntities(ctx context.Context, a Actor, q string, limit int) ([]EntityClusterOut, error) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return []EntityClusterOut{}, nil
	}
	_ = s.ensureExtensionsV2Schema(ctx)
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	q = strings.TrimSpace(strings.ToLower(q))
	visible := s.visibleEntities(ctx, s.readableHostMounts(ctx, a))
	if len(visible) == 0 {
		return []EntityClusterOut{}, nil
	}
	rows, err := s.DB.Query(ctx, `
		SELECT id, name, auto_name, face_count, node_count, updated_at
		FROM entity_clusters
		WHERE node_count > 0
	`)
	if err != nil {
		return []EntityClusterOut{}, nil
	}
	defer rows.Close()
	out := []EntityClusterOut{}
	named := map[int64]bool{}
	for rows.Next() {
		var e EntityClusterOut
		if rows.Scan(&e.ID, &e.Name, &e.AutoName, &e.FaceCount, &e.NodeCount, &e.UpdatedAt) != nil {
			continue
		}
		named[e.ID] = e.Name != ""
		v := visible[e.ID]
		if v == nil {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) && !strings.Contains(strings.ToLower(e.AutoName), q) {
			continue
		}
		if v.hidden {
			e.FaceCount, e.NodeCount = int(v.faces), int(v.nodes)
		}
		if e.Name == "" {
			if e.AutoName != "" {
				e.Name = e.AutoName
			} else {
				e.Name = fmt.Sprintf("Person #%d", e.ID)
			}
		}
		e.CropURL = fmt.Sprintf("/api/v1/entities/%d/crop", e.ID)
		out = append(out, e)
	}
	// Named people first, then by files and faces (as the list always was).
	sort.SliceStable(out, func(i, j int) bool {
		if ni, nj := named[out[i].ID], named[out[j].ID]; ni != nj {
			return ni
		}
		if out[i].NodeCount != out[j].NodeCount {
			return out[i].NodeCount > out[j].NodeCount
		}
		return out[i].FaceCount > out[j].FaceCount
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Service) RenameEntity(ctx context.Context, id int64, name string) error {
	if s.DB == nil || !s.DB.IsSQLite() {
		return errors.New("sqlite required")
	}
	_, err := s.DB.Exec(ctx, `UPDATE entity_clusters SET name = $1, updated_at = $2 WHERE id = $3`, strings.TrimSpace(name), time.Now().Unix(), id)
	return err
}

// EntityCropPath is a face crop of the person from a file the caller can
// read: the cluster's representative face when it is one of those, else
// the first such face. A person seen only in files the caller can't read
// is not found.
func (s *Service) EntityCropPath(ctx context.Context, a Actor, id int64) (string, error) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return "", ErrNotFound
	}
	readable := s.readableHostMounts(ctx, a)
	var rep string
	if err := s.DB.QueryRow(ctx, `SELECT representative_crop FROM entity_clusters WHERE id = $1`, id).Scan(&rep); err != nil {
		return "", ErrNotFound
	}
	rows, err := s.DB.Query(ctx, `SELECT mount, crop_path FROM node_entities WHERE cluster_id = $1 AND rejected = 0 AND crop_path != '' ORDER BY id`, id)
	if err != nil {
		return "", ErrNotFound
	}
	var crops []string
	for rows.Next() {
		var mount, p string
		if rows.Scan(&mount, &p) == nil && readable[mount] {
			crops = append(crops, p)
		}
	}
	rows.Close()
	if rep != "" && slices.Contains(crops, rep) {
		crops = append([]string{rep}, crops...)
	}
	for _, p := range crops {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", ErrNotFound
}

// ListMusicTracks is the tracks recognised in files the caller can read.
func (s *Service) ListMusicTracks(ctx context.Context, a Actor, limit int) ([]MusicTrackFacet, error) {
	if s.DB == nil || !s.DB.IsSQLite() {
		return []MusicTrackFacet{}, nil
	}
	_ = s.ensureExtensionsV2Schema(ctx)
	if limit <= 0 || limit > 100 {
		limit = 40
	}
	readable := s.readableHostMounts(ctx, a)
	if len(readable) == 0 {
		return []MusicTrackFacet{}, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT mount, music_json FROM node_enrichments WHERE music_json != '' AND music_json != '{}'`)
	if err != nil {
		return []MusicTrackFacet{}, nil
	}
	defer rows.Close()
	counts := map[string]*MusicTrackFacet{}
	for rows.Next() {
		var mount, raw string
		if rows.Scan(&mount, &raw) == nil && readable[mount] {
			var mi MusicTrackInfo
			if json.Unmarshal([]byte(raw), &mi) == nil && mi.Title != "" {
				k := strings.ToLower(mi.Artist + "\x00" + mi.Title)
				if ex, ok := counts[k]; ok {
					ex.Count++
				} else {
					counts[k] = &MusicTrackFacet{Title: mi.Title, Artist: mi.Artist, Count: 1}
				}
			}
		}
	}
	out := make([]MusicTrackFacet, 0, len(counts))
	for _, f := range counts {
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Title < out[j].Title
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// findMatchingMoment scans transcript_segments for the strongest lexical moment matching query words.
func (s *Service) findMatchingMoment(ctx context.Context, mount, rel string, queryWords []string) *MatchedMoment {
	if len(queryWords) == 0 || s.DB == nil || !s.DB.IsSQLite() {
		return nil
	}
	var segsJSON string
	if err := s.DB.QueryRow(ctx, `SELECT transcript_segments_json FROM node_enrichments WHERE mount = $1 AND rel_path = $2 AND transcript_segments_json != '[]'`, mount, rel).Scan(&segsJSON); err != nil || segsJSON == "" {
		return nil
	}
	var segs []TranscriptSegment
	if json.Unmarshal([]byte(segsJSON), &segs) != nil || len(segs) == 0 {
		return nil
	}
	var best *MatchedMoment
	bestHits := 0
	for _, seg := range segs {
		lt := strings.ToLower(seg.Text)
		hits := 0
		for _, w := range queryWords {
			if len(w) >= 3 && strings.Contains(lt, w) {
				hits++
			}
		}
		if hits > bestHits {
			bestHits = hits
			best = &MatchedMoment{Start: seg.Start, End: seg.End, Text: strings.TrimSpace(seg.Text)}
		}
	}
	return best
}
