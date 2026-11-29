"""Worker settings, read once from DRIVE_* environment variables."""

from __future__ import annotations

import os
import socket
from dataclasses import dataclass, field


def _int(name: str, default: int) -> int:
    raw = os.environ.get(name, "").strip()
    return int(raw) if raw else default


def _float(name: str, default: float) -> float:
    raw = os.environ.get(name, "").strip()
    return float(raw) if raw else default


def _bool(name: str, default: bool) -> bool:
    raw = os.environ.get(name, "").strip().lower()
    if not raw:
        return default
    return raw in ("1", "true", "yes", "on")


@dataclass(frozen=True)
class Settings:
    database_url: str = ""
    db_driver: str = "sqlite"
    s3_endpoint: str = ""
    storage: str = "disk"
    data_dir: str = "./data"
    s3_region: str = "us-east-1"
    s3_bucket: str = ""
    s3_access_key: str = ""
    s3_secret_key: str = ""
    s3_path_style: bool = True
    embed_url: str = ""
    embed_key: str = ""
    embed_model: str = "embeddinggemma-2-Q8_0"
    embed_batch: int = 16
    embed_timeout: float = 120.0
    embed_dims: int = 768
    # Seconds to wait before retrying an embed job when the embedder is down.
    # Those retries do not use up attempts: an unreachable embedder is normal.
    embed_unavailable_retry: float = 60.0
    # Thread pools. 0 turns one off: the ordinary pool (extract, embed, ...),
    # the inline transform pool and the transform job pool. The transform
    # pools are off unless set (production runs them in their own Deployment,
    # deploy/prod/worker-transforms.yaml; scripts/env.sh turns them on for
    # local dev). A worker with both off neither registers providers nor
    # listens for them: it is the worker main had.
    concurrency: int = 2
    # K: how many deferred jobs (uploads marked processing "deferred") run at
    # once, drive-wide, across workers. Default 1; at most concurrency - 1 when
    # concurrency > 1, so one slot is always free for normal work; 0 pauses
    # deferred work (files opened by a person still run, as normal work).
    deferred_concurrency: int = 1
    inline_concurrency: int = 0
    transform_concurrency: int = 0
    # Address-space cap per provider process (magick, ffmpeg); 0 derives it
    # from the container's memory limit (transforms.process_memory_mb).
    transform_memory_mb: int = 0
    providers: tuple[str, ...] = ()
    dedicated_providers: tuple[str, ...] = ()
    poll_interval: float = 5.0
    # A running job whose lock is older than this is assumed orphaned.
    lease_seconds: int = 1800
    backoff_base: float = 10.0
    backoff_cap: float = 3600.0
    metrics_port: int | None = None
    queue_sample_interval: float = 15.0
    worker_id: str = field(default_factory=lambda: f"{socket.gethostname()}:{os.getpid()}")
    # Extraction limits.
    max_text_chars: int = 2_000_000
    max_chunks: int = 2000
    max_fetch_bytes: int = 512 * 1024 * 1024
    chunk_chars: int = 1200
    chunk_overlap: int = 150
    thumbnail_px: int = 512
    # Previews (drive_worker.preview): each conversion runs in a child process
    # with these wall-clock and address-space limits.
    preview_px: int = 2048
    preview_pages: int = 24
    preview_timeout: float = 120.0
    preview_memory_mb: int = 2048
    # Point clouds, IFC and DWG/DXF are kept for previewing up to this size even
    # past max_fetch_bytes (they are not parsed for text).
    preview_max_bytes: int = 4 * 1024 * 1024 * 1024
    # Revit, USD and glTF go through rosetta (preview/model.py): the component
    # (.wasm, precompiled per worker; or a .cwasm), its memory cap, its time (full
    # metadata of a big Revit project takes most of a minute) and the largest GLB
    # copy kept for the 3D viewer.
    rosetta_wasm: str = "/opt/rosetta/rosetta_component.wasm"
    model_memory_mb: int = 2048
    model_timeout: float = 240.0
    model_max_bytes: int = 200 * 1024 * 1024
    # Video and audio (jobs/media.py): keyframes picked by scene change, at most
    # one per video_frame_gap seconds and at least one per video_frame_max_gap
    # (both stretched so video_max_frames cover the whole video); consecutive
    # frames that look alike (image-embedding cosine >= video_shot_similarity)
    # form a shot of up to video_segment_seconds / video_segment_frames,
    # embedded as one "video" chunk. Audio is embedded natively per
    # audio_window seconds (<= 5 min: the embedder's 8K context), up to
    # audio_max_seconds. media_timeout bounds the whole job.
    video_frame_gap: float = 5.0
    video_frame_max_gap: float = 15.0
    video_scene: float = 0.3
    video_max_frames: int = 300
    video_segment_seconds: float = 60.0
    video_segment_frames: int = 8
    video_shot_similarity: float = 0.85
    audio_window: float = 120.0
    audio_max_seconds: float = 3 * 3600.0
    media_timeout: float = 1800.0
    # Whisper transcripts (jobs/transcribe.py) from an OpenAI-compatible
    # /v1/audio/transcriptions server; unset URL = no transcripts. Audio goes up
    # in transcribe_window pieces, each request bounded by transcribe_timeout,
    # only the first transcribe_max_seconds.
    transcribe_url: str = ""
    transcribe_key: str = ""
    transcribe_model: str = "deepdml/faster-whisper-large-v3-turbo-ct2"
    transcribe_window: float = 600.0
    transcribe_timeout: float = 300.0
    transcribe_max_seconds: float = 3 * 3600.0
    transcribe_unavailable_retry: float = 300.0
    # OCR (tesseract) for scanned PDF pages and text in pictures.
    ocr: bool = True
    ocr_lang: str = "eng"
    ocr_max_pages: int = 100
    ocr_timeout: float = 60.0
    # LibreOffice for .doc/.xls/.ppt/.rtf/OpenDocument (only in the image).
    office_timeout: float = 120.0
    office_max_bytes: int = 100 * 1024 * 1024
    tmp_dir: str | None = None
    log_level: str = "INFO"

    def deferred_limit(self) -> int:
        """K in force: deferred_concurrency, kept below concurrency when this
        worker has more than one slot (see deferred_concurrency)."""
        k = max(0, self.deferred_concurrency)
        return min(k, self.concurrency - 1) if self.concurrency > 1 else k

    @classmethod
    def from_env(cls) -> "Settings":
        def req(name: str) -> str:
            value = os.environ.get(name, "").strip()
            if not value:
                raise SystemExit(f"{name} is required")
            return value

        port = os.environ.get("DRIVE_WORKER_METRICS_PORT", "").strip()
        data_dir = os.environ.get("DRIVE_DATA_DIR", "./data").strip() or "./data"
        raw_db_url = os.environ.get("DRIVE_DATABASE_URL", "").strip()
        db_driver = os.environ.get("DRIVE_DB", "").strip().lower()
        if not db_driver:
            db_driver = "postgres" if raw_db_url.startswith(("postgres://", "postgresql://")) else "sqlite"
        if db_driver == "postgres":
            database_url = req("DRIVE_DATABASE_URL")
        else:
            database_url = raw_db_url or f"file:{os.path.join(data_dir, 'pock-drive.db')}"
        s3_bucket = os.environ.get("DRIVE_S3_BUCKET", "").strip()
        storage = os.environ.get("DRIVE_STORAGE", "").strip().lower() or ("s3" if s3_bucket else "disk")
        if storage == "s3":
            s3_endpoint = req("DRIVE_S3_ENDPOINT")
            s3_bucket_val = req("DRIVE_S3_BUCKET")
            s3_access_key = req("DRIVE_S3_ACCESS_KEY")
            s3_secret_key = req("DRIVE_S3_SECRET_KEY")
        else:
            s3_endpoint = os.environ.get("DRIVE_S3_ENDPOINT", "").strip()
            s3_bucket_val = s3_bucket
            s3_access_key = os.environ.get("DRIVE_S3_ACCESS_KEY", "").strip()
            s3_secret_key = os.environ.get("DRIVE_S3_SECRET_KEY", "").strip()
        return cls(
            storage=storage,
            data_dir=data_dir,
            db_driver=db_driver,
            database_url=database_url,
            s3_endpoint=s3_endpoint,
            s3_region=os.environ.get("DRIVE_S3_REGION", "us-east-1"),
            s3_bucket=s3_bucket_val,
            s3_access_key=s3_access_key,
            s3_secret_key=s3_secret_key,
            s3_path_style=_bool("DRIVE_S3_PATH_STYLE", True),
            embed_url=os.environ.get("DRIVE_EMBED_URL", "").strip().rstrip("/"),
            embed_key=os.environ.get("DRIVE_EMBED_KEY", "").strip(),
            embed_model=os.environ.get("DRIVE_EMBED_MODEL", "").strip() or "embeddinggemma-2-Q8_0",
            embed_batch=_int("DRIVE_EMBED_BATCH", 16),
            embed_timeout=_float("DRIVE_EMBED_TIMEOUT", 120.0),
            embed_unavailable_retry=_float("DRIVE_EMBED_RETRY_SECONDS", 60.0),
            concurrency=max(0, _int("DRIVE_WORKER_CONCURRENCY", 2)),
            deferred_concurrency=max(0, _int("DRIVE_WORKER_DEFERRED_CONCURRENCY", 1)),
            inline_concurrency=max(0, _int("DRIVE_WORKER_INLINE_CONCURRENCY", 0)),
            transform_concurrency=max(0, _int("DRIVE_WORKER_TRANSFORM_CONCURRENCY", 0)),
            transform_memory_mb=max(0, _int("DRIVE_WORKER_TRANSFORM_MEMORY_MB", 0)),
            providers=tuple(p.strip() for p in os.getenv("DRIVE_WORKER_PROVIDERS", "").split(",") if p.strip()),
            dedicated_providers=tuple(p.strip() for p in os.getenv("DRIVE_WORKER_DEDICATED_PROVIDERS", "").split(",")
                                      if p.strip()),
            poll_interval=_float("DRIVE_WORKER_POLL_SECONDS", 5.0),
            lease_seconds=_int("DRIVE_WORKER_LEASE_SECONDS", 1800),
            metrics_port=int(port) if port else None,
            worker_id=os.environ.get("DRIVE_WORKER_ID", "").strip()
            or f"{socket.gethostname()}:{os.getpid()}",
            max_text_chars=_int("DRIVE_WORKER_MAX_TEXT_CHARS", 2_000_000),
            max_chunks=_int("DRIVE_WORKER_MAX_CHUNKS", 2000),
            max_fetch_bytes=_int("DRIVE_WORKER_MAX_FETCH_BYTES", 512 * 1024 * 1024),
            preview_px=_int("DRIVE_WORKER_PREVIEW_PX", 2048),
            preview_pages=_int("DRIVE_WORKER_PREVIEW_PAGES", 24),
            preview_timeout=_float("DRIVE_WORKER_PREVIEW_TIMEOUT", 120.0),
            preview_memory_mb=_int("DRIVE_WORKER_PREVIEW_MEMORY_MB", 2048),
            preview_max_bytes=_int("DRIVE_WORKER_PREVIEW_MAX_BYTES", 4 * 1024 * 1024 * 1024),
            rosetta_wasm=os.environ.get("DRIVE_WORKER_ROSETTA_WASM", "").strip() or "/opt/rosetta/rosetta_component.wasm",
            model_memory_mb=_int("DRIVE_WORKER_MODEL_MEMORY_MB", 2048),
            model_timeout=_float("DRIVE_WORKER_MODEL_TIMEOUT", 240.0),
            model_max_bytes=_int("DRIVE_WORKER_MODEL_MAX_BYTES", 200 * 1024 * 1024),
            video_frame_gap=_float("DRIVE_WORKER_VIDEO_FRAME_GAP", 5.0),
            video_frame_max_gap=_float("DRIVE_WORKER_VIDEO_FRAME_MAX_GAP", 15.0),
            video_scene=_float("DRIVE_WORKER_VIDEO_SCENE", 0.3),
            video_max_frames=_int("DRIVE_WORKER_VIDEO_MAX_FRAMES", 300),
            video_segment_seconds=_float("DRIVE_WORKER_VIDEO_SEGMENT_SECONDS", 60.0),
            video_segment_frames=_int("DRIVE_WORKER_VIDEO_SEGMENT_FRAMES", 8),
            video_shot_similarity=_float("DRIVE_WORKER_VIDEO_SHOT_SIMILARITY", 0.85),
            audio_window=min(300.0, _float("DRIVE_WORKER_AUDIO_WINDOW", 120.0)),
            audio_max_seconds=_float("DRIVE_WORKER_AUDIO_MAX_SECONDS", 3 * 3600.0),
            media_timeout=_float("DRIVE_WORKER_MEDIA_TIMEOUT", 1800.0),
            transcribe_url=os.environ.get("DRIVE_TRANSCRIBE_URL", "").strip().rstrip("/"),
            transcribe_key=os.environ.get("DRIVE_TRANSCRIBE_KEY", "").strip(),
            transcribe_model=os.environ.get("DRIVE_TRANSCRIBE_MODEL", "").strip() or "deepdml/faster-whisper-large-v3-turbo-ct2",
            transcribe_window=_float("DRIVE_TRANSCRIBE_WINDOW", 600.0),
            transcribe_timeout=_float("DRIVE_TRANSCRIBE_TIMEOUT", 300.0),
            transcribe_max_seconds=_float("DRIVE_TRANSCRIBE_MAX_SECONDS", 3 * 3600.0),
            transcribe_unavailable_retry=_float("DRIVE_TRANSCRIBE_RETRY_SECONDS", 300.0),
            ocr=_bool("DRIVE_WORKER_OCR", True),
            ocr_lang=os.environ.get("DRIVE_WORKER_OCR_LANG", "").strip() or "eng",
            ocr_max_pages=_int("DRIVE_WORKER_OCR_MAX_PAGES", 100),
            ocr_timeout=_float("DRIVE_WORKER_OCR_TIMEOUT", 60.0),
            office_timeout=_float("DRIVE_WORKER_OFFICE_TIMEOUT", 120.0),
            office_max_bytes=_int("DRIVE_WORKER_OFFICE_MAX_BYTES", 100 * 1024 * 1024),
            tmp_dir=os.environ.get("DRIVE_WORKER_TMPDIR") or None,
            log_level=os.environ.get("DRIVE_WORKER_LOG_LEVEL", "INFO").upper(),
        )
