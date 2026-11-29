"""``extract`` job: stream the object, checksum it (sha256 + crc32, which zip
downloads need), write chunks + derivatives (thumbnail, preview, PDF pages,
metadata; see ``drive_worker.preview``), then queue ``embed`` (and ``media``
for video/audio, which adds frames, sound and transcripts).
Payload: {"version_id": "<uuid>"}.

A successful extract closes out the version's earlier failed extract jobs
(status 'done', last_error kept with a "superseded" prefix): the API tells a
failed file from one with nothing to read by looking for failed extract jobs,
so an old failure would otherwise outlive a later success."""

from __future__ import annotations

import logging

import psycopg
from psycopg.types.json import Jsonb

from .. import events, geo, preview, queue
from ..extract import Extraction, classify, extract, with_picture, with_summary
from ..metrics import CHUNKS_WRITTEN, THUMBNAILS
from . import Context, gather, load_version, previews, skip_reason, version_id_from

log = logging.getLogger(__name__)


def thumbnail_key(version_id) -> str:
    return f"derived/{version_id}/thumbnail.webp"


# Files light indexing still reads in full: documents (their words are what
# search is for) and video/audio (a render's master.mp4 keeps its frames,
# sound and transcript).
READ_IN_FULL = {"text", "pdf", "docx", "xlsx", "pptx", "office", "iwork", "iwork?", "dxf", "ifc", "media"}


def is_light(indexing: str | None, name: str, mime: str) -> bool:
    """Whether a file under a folder policy of ``indexing`` gets light indexing."""
    return indexing == "light" and classify(name, mime) not in READ_IN_FULL


def confirm_claim(conn: psycopg.Connection, vid, sha256: str) -> None:
    """Settle a SHA-256 a client sent at complete that was too large to check
    then (checksum_state 'claimed', api core/checksum.go): 'verified' when the
    bytes match, else 'mismatch', with an event either way. A mismatch is
    never routine: someone should look."""
    with conn.transaction():
        row = conn.execute(
            "UPDATE versions SET checksum_state = CASE WHEN claimed_sha256 = %s THEN 'verified' ELSE 'mismatch' END "
            "WHERE id = %s AND checksum_state = 'claimed' RETURNING checksum_state, node_id",
            (sha256, vid),
        ).fetchone()
        if row is not None:
            state, node_id = row
            events.emit(conn, f"file.checksum_{state}", node_id, {"version_id": str(vid)}, routine=state == "verified")


def run(conn: psycopg.Connection, job: queue.Job, ctx: Context) -> str:
    s = ctx.settings
    vid = version_id_from(job.payload)
    row = load_version(conn, vid)
    reason = skip_reason(row)
    if reason:
        log.info("skipping extract", extra={"job_id": job.id, "kind": job.kind, "reason": reason})
        return "skipped"

    name, mime = row["name"], row["version_mime"] or row["node_mime"]
    keep = 0 if classify(name, mime) == "media" else s.max_fetch_bytes
    fmt = preview.detect(name, mime)
    if fmt in preview.LARGE:
        keep = max(keep, s.preview_max_bytes)
    fetched = ctx.storage.fetch(
        row["object_key"], keep_up_to=keep, kind="extract", alive=lambda: queue.renew(conn, job)
    )
    if fetched.size != row["size"]:
        fetched.close()
        raise queue.PermanentError(f"object is {fetched.size} bytes, version says {row['size']}")
    # Checksums first, in their own statement: they must land even when
    # extraction of a malformed file fails below.
    conn.execute(
        "UPDATE versions SET sha256 = coalesce(sha256, %s), crc32 = coalesce(crc32, %s) WHERE id = %s",
        (fetched.sha256, fetched.crc32, vid),
    )
    if row["sha256"] is not None and row["sha256"] != fetched.sha256:
        log.warning("stored sha256 differs from object contents", extra={"job_id": job.id, "kind": job.kind})
    confirm_claim(conn, vid, fetched.sha256)
    light = is_light(row.get("indexing"), name, mime)
    previewed: preview.Preview | None = None
    try:
        path = fetched.path if fetched.file is not None else None
        # Light indexing (a folder policy, for render frames): pictures and
        # other binaries get their thumbnail and preview, nothing read or
        # embedded; search finds them by name. Thousands of 4K frames would
        # otherwise each get OCR and an embedding.
        result = Extraction(classify(name, mime), []) if light else extract(path, name, mime, s, size=fetched.size)
        if fmt == "video":
            # ffmpeg reads only what it needs (the index and one frame)
            # straight from storage, so any size of video gets a poster.
            previewed = previews.generate(ctx.storage.presign_get(row["object_key"]), name, mime, s, fmt="video")
        elif path is not None and fmt == "model" and gather.wants(name):
            # A USD scene: what it references from its folder, beside it.
            with gather.staged(conn, ctx.storage, row, path, s, alive=lambda: queue.renew(conn, job)) as st:
                previewed = previews.generate(st.path, name, mime, s, resolve=True)
                if previewed is not None and st.files:
                    previewed.metadata = {**(previewed.metadata or {}), "gathered_files": st.files}
        elif path is not None:
            previewed = previews.generate(path, name, mime, s)
        elif fmt not in (None, "image"):
            previewed = preview.Preview(fmt, metadata={"format": fmt}, note="too large to preview")
    finally:
        fetched.close()
    if previewed is not None and previewed.text and not light:
        result = with_summary(result, previewed.text, s)
    if previewed is not None and not light:
        result = with_picture(result, previewed.format, previewed.thumbnail, name)

    stored = previews.store(ctx.storage, vid, previewed)
    if previewed is not None and previewed.thumbnail:
        THUMBNAILS.labels(previewed.format).inc()

    with conn.transaction():
        # Serialize concurrent extracts of one version.
        conn.execute("SELECT 1 FROM versions WHERE id = %s FOR UPDATE", (vid,))
        conn.execute("DELETE FROM chunks WHERE version_id = %s", (vid,))
        if result.pieces:
            with conn.cursor() as cur:
                cur.executemany(
                    "INSERT INTO chunks (node_id, version_id, ordinal, modality, locator, content) "
                    "VALUES (%s, %s, %s, %s, %s, %s)",
                    [
                        (row["node_id"], vid, i, p.modality, Jsonb(p.locator), p.content)
                        for i, p in enumerate(result.pieces)
                    ],
                )
        previews.record(conn, vid, stored)
        meta = (previewed.metadata if previewed is not None else None) or {}
        geo.record(conn, row["node_id"], vid, meta.get("location"))
        if result.pieces:
            queue.enqueue(conn, "embed", queue.follow_on(job, {"version_id": str(vid)}))
        if result.kind == "media":
            queue.enqueue(conn, "media", queue.follow_on(job, {"version_id": str(vid)}))
        conn.execute(
            "UPDATE jobs SET status = 'done', last_error = 'superseded by job ' || %s || ': ' || coalesce(last_error, '') "
            "WHERE kind = 'extract' AND status = 'failed' AND payload->>'version_id' = %s AND id <> %s",
            (job.id, str(vid), job.id),
        )
        events.emit(
            conn,
            "file.indexed",
            row["node_id"],
            {"version_id": str(vid), "chunks": len(result.pieces), "stage": "extracted", **({"light": True} if light else {})},
        )

    for p in result.pieces:
        CHUNKS_WRITTEN.labels(p.modality).inc()
    log.info(
        "extracted",
        extra={
            "job_id": job.id,
            "kind": job.kind,
            "format": result.kind,
            "light": light,
            "chunks": len(result.pieces),
            "bytes": fetched.size,
            "truncated": result.truncated,
            "thumbnail": bool(previewed and previewed.thumbnail),
            "derivatives": len(stored),
            "note": result.note or None,
            "preview_note": (previewed.note if previewed else "") or None,
        },
    )
    log.debug("extracted file", extra={"job_id": job.id, "name": name})
    return "done"
