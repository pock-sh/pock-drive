# Extension v2 Pipeline, 3-Way Hybrid Search & Media Galaxy Map

![Pock Drive Universal Hybrid Search](assets/marketing/press-03-universal-search.png)

Pock Drive generalizes multimodal media intelligence into modular **Extension v2 bundles** that run entirely on your own hardware (Apple Silicon, NVIDIA CUDA, or CPU).

---

## 1. 4-Capability Extension v2 Bundles

Each built-in extension registers up to four capabilities for its file types:

| Extension | Formats | Viewer | Thumbnail | Metadata Provider | Embedding Provider |
| --- | --- | --- | --- | --- | --- |
| `pock.video` | MP4, WebM, MOV, MKV | Native player + seekable transcript | FFmpeg frame strip | FFmpeg probe + LUFS, Whisper ASR, OCR, Qwen3-VL scene description, Shazam music ID, Face/People clustering | **EmbeddingGemma 2** (text/composite) + **SigLIP2** (visual frame average) |
| `pock.image` | PNG, JPG, WebP, GIF, AVIF | Edge-to-edge lightbox | Fast WebP thumb | OCR, Qwen3-VL description + emotion/template tags, Face/People detection | **EmbeddingGemma 2** + **SigLIP2** visual vector |
| `pock.audio` | MP3, WAV, FLAC, M4A, OGG | Waveform player | Cover art | FFmpeg duration + LUFS, Whisper transcript, Shazam music ID | **EmbeddingGemma 2** |
| `pock.markdown` | `.md`, `.mdx` | Rich Markdown + sibling switcher | Rendered card | YAML frontmatter + heading extraction | **EmbeddingGemma 2** |
| `pock.code` | `.rs`, `.go`, `.ts`, `.py`, etc. | Syntax viewer | Code preview | Language & symbol summary | **EmbeddingGemma 2** |

---

## 2. Progressive 3-Way Hybrid Search & Unified Multi-Server `⌘K`

Press `⌘K` (or `Ctrl+K`) anywhere to launch the GPU-rendered Universal Search palette:

- **Two-Phase Progressive Reveal**:
  - **Phase 1 (~30ms)**: Instant SQLite FTS5 prefix & path search + tag filter autocomplete (`#shanties` → press `Enter` to pin filter chip, `Backspace` pops chips cleanly).
  - **Phase 2 (~200ms)**: Reciprocal Rank Fusion merging **FTS5** + **EmbeddingGemma 2** semantic vectors + **SigLIP2** visual vectors (so natural queries like `"a song about a captain"` or `"cat jumping on keyboard"` hit immediately).
- **Unified Multi-Server Fan-Out**: When you have multiple peered Drives saved in the sidebar switcher, `⌘K` fans out queries across all connected servers in parallel, tags remote hits with `[Server Name]`, and switches servers automatically when you open a remote result.
- **Sibling & Parent Context**: Opening a result like `lyrics.md` inside a shanty folder gives you an instant `lyrics.md | metadata.md` sibling switcher, an **Open folder** button, and pressing `Esc` lands cleanly in the file's parent folder.

---

## 3. Scoped `e-means` + 2D UMAP Media Galaxy Map

![Pock Drive Semantic & Visual Galaxy](assets/marketing/hero-semantic-galaxy.jpg)

Switch any folder or `#tag` filter to **Map** view to explore your files as an interactive 2D semantic constellation:
- Uses Meta FAIR's **`e-means`** clustering algorithm + **2D UMAP** projection computed on the fly for the active scope (entire Drive at root, or scoped to `#shanties`, `/public/memes`, or any subfolder).
- Toggle seamlessly between **Semantic · Gemma 2** (meaning, lyrics, transcripts) and **Visual · SigLIP2** (composition, color, visual similarity).

---

## 4. Auto-Indexing Worker Pipeline

![Pock Drive Extensions & Auto-Index Queue](assets/marketing/press-04-extensions-ai.png)

In **Settings → Extensions**, operators get real-time visibility into every local ML backend (`ML Sidecar`, `EmbeddingGemma 2`, `Qwen3-VL`, `Shazam Audio ID`, `FFmpeg`) plus the **Auto-Indexing Worker Pipeline**:
- `GET /api/v1/extensions/queue` — Reports total host files, Gemma 2 vector count, SigLIP2 visual vector count, enriched metadata count, and pending queue depth.
- `POST /api/v1/extensions/auto-index` — Pause or resume the background `RunExtensionAutoIndexer` daemon (`enabled`, `interval_secs`, `max_per_tick`), which automatically enriches newly added files in small, non-blocking batches.
