"""``media`` job (queued by extract for video and audio files): what the file
shows and sounds like, embedded natively.

- Video: keyframes by scene change (``media.keyframes``), each embedded as a
  picture, then grouped into shots (consecutive frames that look alike, up to
  ``video_segment_seconds``; ``media.shots``). A shot's frames go to the
  embedder as one input (one vector) and become a ``video`` chunk with
  ``{"start", "end", "frames", "frame"}``. ``frame`` names the
  ``frame-<start>`` derivative (the shot's middle frame, WebP) so a result
  can show the moment. Why shots: on two test clips (14 queries) one vector
  per shot matched per-frame chunks (13/14 top-1) and beat fixed 15-60 s
  windows (11-13/14), which blur two scenes into one vector; it also stays
  steady when frames are sampled densely (per-frame fell to 10/14), with
  fewer chunks.
- Sound (audio files and soundtracks): ``audio`` chunks of up to
  ``audio_window`` seconds (silent windows skipped), embedded natively.
- Then queues ``transcribe`` when a transcriber is configured.

These chunks are embedded here, not by the embed job (the frames and sound
aren't stored anywhere), so an embedder outage defers the whole job. A rerun
replaces the version's video/audio chunks and frame derivatives.
Payload: {"version_id": "<uuid>"}."""

from __future__ import annotations

import logging
import subprocess
import tempfile
import time
from datetime import timedelta
from typing import Any

import psycopg
from psycopg.types.json import Jsonb

from .. import events, media, queue
from ..embedder import EmbedderRejected, EmbedderUnavailable, Item
from ..metrics import CHUNKS_WRITTEN, EMBED_SKIPPED, EMBEDDINGS_WRITTEN
from ..preview import WEBP, derivative_key
from . import Context, load_version, skip_reason, version_id_from
from .embed import vector_literal

log = logging.getLogger(__name__)

FRAME_THUMB_PX = 320
FRAME_BATCH = 4


def _frame_webp(path: str) -> bytes:
    import io

    from PIL import Image

    with Image.open(path) as im:
        im = im.convert("RGB")
        im.thumbnail((FRAME_THUMB_PX, FRAME_THUMB_PX), Image.Resampling.LANCZOS)
        out = io.BytesIO()
        im.save(out, "WEBP", quality=78, method=4)
        return out.getvalue()


def _jpeg(path: str) -> bytes:
    """ffmpeg already wrote a small JPEG, which is what the embedder reads."""
    with open(path, "rb") as fh:
        return fh.read()


def _embed_one(emb, item: Item, fallback: Item | None = None) -> list[float] | None:
    """One input; a refused input (too many tokens, undecodable) retries as
    ``fallback`` once, else None. Outages propagate."""
    try:
        return emb.embed([item])[0]
    except EmbedderRejected:
        if fallback is None:
            return None
        try:
            return emb.embed([fallback])[0]
        except EmbedderRejected:
            return None


def run(conn: psycopg.Connection, job: queue.Job, ctx: Context) -> str:
    s = ctx.settings
    vid = version_id_from(job.payload)
    row = load_version(conn, vid)
    reason = skip_reason(row)
    if reason:
        log.info("skipping media", extra={"job_id": job.id, "kind": job.kind, "reason": reason})
        return "skipped"
    if not media.available():
        log.info("skipping media", extra={"job_id": job.id, "kind": job.kind, "reason": "no ffmpeg"})
        return "skipped"
    if ctx.make_embedder is None:
        raise queue.RetryLater("no embedder configured", s.embed_unavailable_retry, consume_attempt=False)

    deadline = time.monotonic() + s.media_timeout
    left = lambda: deadline - time.monotonic()  # noqa: E731
    src = ctx.storage.presign_get(row["object_key"], ttl=timedelta(seconds=s.media_timeout + 600))
    try:
        info = media.probe(src, timeout=min(120.0, left()))
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        log.info("media unreadable", extra={"job_id": job.id, "kind": job.kind, "error_type": type(exc).__name__})
        log.debug("media probe failure", extra={"job_id": job.id, "error": str(exc)})
        return "done"

    name = row["name"]
    pieces: list[tuple[str, dict[str, Any], list[float]]] = []  # modality, locator, vector
    frames_out: list[tuple[str, bytes]] = []  # derivative kind, webp
    used: set[str] = set()
    skipped = 0
    emb = ctx.make_embedder()
    try:
        with tempfile.TemporaryDirectory(prefix="drive-media-", dir=s.tmp_dir) as tmp:
            if info.video:
                gap, max_gap = media.frame_spacing(
                    min(info.duration, s.audio_max_seconds), s.video_frame_gap, s.video_frame_max_gap, s.video_max_frames)
                try:
                    frames = media.keyframes(
                        src, tmp, gap=gap, max_gap=max_gap, scene=s.video_scene,
                        limit=s.video_max_frames, max_seconds=s.audio_max_seconds, timeout=left(),
                        alive=lambda: queue.renew(conn, job),
                    )
                except (ValueError, OSError, subprocess.SubprocessError) as exc:
                    log.info("keyframes failed", extra={"job_id": job.id, "kind": job.kind, "error_type": type(exc).__name__})
                    frames = []
                queue.renew(conn, job)
                # Each frame alone first: what tells one shot from the next.
                frame_vecs: list[list[float] | None] = []
                for i in range(0, len(frames), FRAME_BATCH):
                    if ctx.stopping.is_set():
                        raise queue.RetryLater("worker shutting down", 0, consume_attempt=False)
                    batch = [Item("image", image=_jpeg(f.path)) for f in frames[i : i + FRAME_BATCH]]
                    try:
                        frame_vecs += emb.embed(batch)
                    except EmbedderRejected:
                        frame_vecs += [_embed_one(emb, it) for it in batch]
                    queue.renew(conn, job)
                kept = [(f, v) for f, v in zip(frames, frame_vecs) if v is not None]
                by_path = {f.path: v for f, v in kept}
                for seg in media.shots([f for f, _ in kept], [v for _, v in kept], info.duration,
                                       s.video_segment_seconds, s.video_segment_frames, s.video_shot_similarity):
                    if ctx.stopping.is_set():
                        raise queue.RetryLater("worker shutting down", 0, consume_attempt=False)
                    if len(seg.frames) == 1:
                        vec = by_path[seg.frames[0].path]
                    else:
                        vec = _embed_one(emb, Item("frames", frames=[_jpeg(f.path) for f in seg.frames]))
                        if vec is None:  # refused as a sequence: the middle frame's own vector
                            vec = by_path[seg.middle.path]
                    if vec is None:
                        skipped += 1
                        EMBED_SKIPPED.labels("video").inc()
                        continue
                    loc: dict[str, Any] = {"start": round(seg.start, 2), "end": round(seg.end, 2), "frames": len(seg.frames)}
                    kind = f"frame-{int(seg.start)}"
                    if kind not in used:
                        used.add(kind)
                        frames_out.append((kind, _frame_webp(seg.middle.path)))
                        loc["frame"] = int(seg.start)
                    pieces.append(("video", loc, vec))
                    queue.renew(conn, job)
            if info.audio:
                for start, length in media.windows(info.duration, s.audio_window, s.audio_max_seconds):
                    if left() <= 0:
                        log.warning("media job hit its time limit", extra={"job_id": job.id, "kind": job.kind})
                        break
                    if ctx.stopping.is_set():
                        raise queue.RetryLater("worker shutting down", 0, consume_attempt=False)
                    try:
                        wav = media.audio_window(src, start, length, "wav", timeout=min(left(), 300.0))
                    except (ValueError, OSError, subprocess.SubprocessError) as exc:
                        log.info("audio window failed", extra={"job_id": job.id, "kind": job.kind, "error_type": type(exc).__name__})
                        break
                    seconds, peak = media.wav_loudness(wav)
                    if seconds < 0.5:
                        break  # past the end (the duration was a guess)
                    if peak < -50:
                        continue  # silence says nothing
                    vec = _embed_one(emb, Item("audio", audio=wav))
                    if vec is None:
                        skipped += 1
                        EMBED_SKIPPED.labels("audio").inc()
                        continue
                    pieces.append(("audio", {"start": round(start, 2), "end": round(start + seconds, 2)}, vec))
                    queue.renew(conn, job)
    except EmbedderUnavailable as exc:
        raise queue.RetryLater(str(exc), s.embed_unavailable_retry, consume_attempt=False) from exc
    finally:
        emb.close()

    stored = []
    for kind, data in frames_out:
        key = derivative_key(vid, kind, ".webp")
        ctx.storage.put_bytes(key, data, WEBP)
        stored.append((kind, key, WEBP, len(data)))

    transcribe = bool(info.audio and s.transcribe_url)
    with conn.transaction():
        conn.execute("SELECT 1 FROM versions WHERE id = %s FOR UPDATE", (vid,))
        conn.execute("DELETE FROM chunks WHERE version_id = %s AND modality IN ('video', 'audio')", (vid,))
        conn.execute("DELETE FROM derivatives WHERE version_id = %s AND kind LIKE 'frame-%%'", (vid,))
        nxt = conn.execute("SELECT coalesce(max(ordinal), -1) + 1 FROM chunks WHERE version_id = %s", (vid,)).fetchone()[0]
        if pieces:
            with conn.cursor() as cur:
                cur.executemany(
                    "INSERT INTO chunks (node_id, version_id, ordinal, modality, locator, content, embedding, model_version) "
                    "VALUES (%s, %s, %s, %s, %s, %s, %s::vector, %s)",
                    [(row["node_id"], vid, nxt + i, mod, Jsonb(loc), name, vector_literal(vec), s.embed_model)
                     for i, (mod, loc, vec) in enumerate(pieces)],
                )
                cur.executemany(
                    "INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES (%s, %s, %s, %s, %s) "
                    "ON CONFLICT (version_id, kind) DO UPDATE SET object_key = EXCLUDED.object_key, "
                    "mime = EXCLUDED.mime, size = EXCLUDED.size, created_at = now()",
                    [(vid, *r) for r in stored],
                )
        if transcribe:
            queue.enqueue(conn, "transcribe", queue.follow_on(job, {"version_id": str(vid)}))
        events.emit(conn, "file.indexed", row["node_id"],
                    {"version_id": str(vid), "chunks": len(pieces), "stage": "media"})
    for mod, _, _ in pieces:
        CHUNKS_WRITTEN.labels(mod).inc()
        EMBEDDINGS_WRITTEN.labels(mod).inc()
    log.info("media indexed", extra={
        "job_id": job.id, "kind": job.kind, "video_chunks": sum(1 for p in pieces if p[0] == "video"),
        "audio_chunks": sum(1 for p in pieces if p[0] == "audio"), "skipped": skipped,
        "duration_s": round(info.duration, 1), "transcribe": transcribe,
    })
    return "done"
