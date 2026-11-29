"""``transcribe`` job (queued by the media job when the file has sound and
DRIVE_TRANSCRIBE_URL is set): Whisper transcripts as text chunks.

The sound goes up in ``transcribe_window`` pieces (16 kHz mono FLAC, read
from storage by ffmpeg), only the first ``transcribe_max_seconds``, one
request at a time with ``transcribe_timeout`` each, so one long upload can't
hold the GPU. Segments become ~``chunk_chars`` passages with
``{"start", "end", "transcript": true}`` (seconds), then ``embed`` runs as
for any text: keyword and semantic search, and quotable passages.

An unreachable transcriber defers the job without using up an attempt; a
rerun replaces the version's transcript chunks.
Payload: {"version_id": "<uuid>"}."""

from __future__ import annotations

import logging
import subprocess
import time
from datetime import timedelta

import psycopg
from psycopg.types.json import Jsonb

from .. import events, media, queue
from ..extract import sanitize
from ..metrics import CHUNKS_WRITTEN
from ..transcriber import Transcriber, TranscriberRejected, TranscriberUnavailable, passages
from . import Context, load_version, skip_reason, version_id_from

log = logging.getLogger(__name__)


def run(conn: psycopg.Connection, job: queue.Job, ctx: Context) -> str:
    s = ctx.settings
    vid = version_id_from(job.payload)
    row = load_version(conn, vid)
    reason = skip_reason(row) or (None if s.transcribe_url else "no transcriber configured")
    if reason or not media.available():
        log.info("skipping transcribe", extra={"job_id": job.id, "kind": job.kind, "reason": reason or "no ffmpeg"})
        return "skipped"

    budget = s.transcribe_max_seconds / max(1.0, s.transcribe_window) * (s.transcribe_timeout + 120) + 300
    deadline = time.monotonic() + min(budget, 4 * 3600.0)
    src = ctx.storage.presign_get(row["object_key"], ttl=timedelta(seconds=min(budget, 4 * 3600.0) + 600))
    try:
        info = media.probe(src, timeout=120.0)
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        log.info("media unreadable", extra={"job_id": job.id, "kind": job.kind, "error_type": type(exc).__name__})
        return "done"
    if not info.audio:
        return "done"

    client = Transcriber(s.transcribe_url, s.transcribe_key, s.transcribe_model, s.transcribe_timeout)
    segs = []
    languages: dict[str, int] = {}
    rejected = 0
    try:
        for start, length in media.windows(info.duration, s.transcribe_window, s.transcribe_max_seconds):
            if time.monotonic() > deadline:
                log.warning("transcribe hit its time limit", extra={"job_id": job.id, "kind": job.kind})
                break
            if ctx.stopping.is_set():
                raise queue.RetryLater("worker shutting down", 0, consume_attempt=False)
            try:
                flac = media.audio_window(src, start, length, "flac", timeout=300.0)
            except (ValueError, OSError, subprocess.SubprocessError) as exc:
                log.info("audio window failed", extra={"job_id": job.id, "kind": job.kind, "error_type": type(exc).__name__})
                break
            if len(flac) < 2048:
                break  # past the end
            try:
                lang, found = client.transcribe(flac, offset=start)
            except TranscriberRejected as exc:
                rejected += 1
                log.warning("transcriber refused a window", extra={"job_id": job.id, "kind": job.kind, "error": str(exc)[:200]})
                continue
            segs.extend(found)
            if lang and found:
                languages[lang] = languages.get(lang, 0) + len(found)
            queue.renew(conn, job)
    except TranscriberUnavailable as exc:
        raise queue.RetryLater(str(exc), s.transcribe_unavailable_retry, consume_attempt=False) from exc
    finally:
        client.close()

    lang = max(languages, key=languages.get) if languages else ""
    out = passages(segs, s.chunk_chars)
    with conn.transaction():
        conn.execute("SELECT 1 FROM versions WHERE id = %s FOR UPDATE", (vid,))
        conn.execute("DELETE FROM chunks WHERE version_id = %s AND modality = 'text' AND locator ? 'transcript'", (vid,))
        nxt = conn.execute("SELECT coalesce(max(ordinal), -1) + 1 FROM chunks WHERE version_id = %s", (vid,)).fetchone()[0]
        rows = []
        for i, p in enumerate(out):
            loc = {"start": p.start, "end": p.end, "transcript": True}
            if lang:
                loc["lang"] = lang
            rows.append((row["node_id"], vid, nxt + i, "text", Jsonb(loc), sanitize(p.text)))
        if rows:
            with conn.cursor() as cur:
                cur.executemany(
                    "INSERT INTO chunks (node_id, version_id, ordinal, modality, locator, content) VALUES (%s, %s, %s, %s, %s, %s)",
                    rows,
                )
            queue.enqueue(conn, "embed", queue.follow_on(job, {"version_id": str(vid)}))
        events.emit(conn, "file.indexed", row["node_id"],
                    {"version_id": str(vid), "chunks": len(rows), "stage": "transcribed"})
    CHUNKS_WRITTEN.labels("text").inc(len(out))
    log.info("transcribed", extra={"job_id": job.id, "kind": job.kind, "passages": len(out), "segments": len(segs),
                                   "language": lang or None, "rejected_windows": rejected,
                                   "duration_s": round(info.duration, 1)})
    return "done"
