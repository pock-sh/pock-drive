"""``pages`` job: PDF page thumbnails past the first ``preview_pages`` that
extract draws, queued by the API when someone asks for one. Draws at most
``preview_pages`` pages per job.
Payload: {"version_id": "<uuid>", "first": n, "last": m} (1-based, inclusive)."""

from __future__ import annotations

import logging

import psycopg

from .. import queue
from ..queue import PermanentError
from . import Context, load_version, previews, skip_reason, version_id_from

log = logging.getLogger(__name__)


def page_range(payload, per_job: int) -> tuple[int, int]:
    try:
        first, last = int(payload["first"]), int(payload["last"])
    except (KeyError, ValueError, TypeError) as exc:
        raise PermanentError("payload needs integer first and last pages") from exc
    if first < 1 or last < first:
        raise PermanentError("bad page range")
    return first, min(last, first + max(1, per_job) - 1)


def run(conn: psycopg.Connection, job: queue.Job, ctx: Context) -> str:
    s = ctx.settings
    vid = version_id_from(job.payload)
    first, last = page_range(job.payload, s.preview_pages)
    row = load_version(conn, vid)
    reason = skip_reason(row)
    if reason:
        log.info("skipping pages", extra={"job_id": job.id, "kind": job.kind, "reason": reason})
        return "skipped"

    name, mime = row["name"], row["version_mime"] or row["node_mime"]
    fetched = ctx.storage.fetch(
        row["object_key"], keep_up_to=s.max_fetch_bytes, kind="pages", alive=lambda: queue.renew(conn, job)
    )
    try:
        if fetched.file is None:
            log.info("skipping pages", extra={"job_id": job.id, "kind": job.kind, "reason": "too large"})
            return "skipped"
        previewed = previews.generate(fetched.path, name, mime, s, pages=(first, last), fmt="pdf")
    finally:
        fetched.close()

    stored = previews.store(ctx.storage, vid, previewed)
    with conn.transaction():
        conn.execute("SELECT 1 FROM versions WHERE id = %s FOR UPDATE", (vid,))
        previews.record(conn, vid, stored)
    log.info(
        "pages drawn",
        extra={"job_id": job.id, "kind": job.kind, "first": first, "last": last, "derivatives": len(stored),
               "preview_note": (previewed.note if previewed else "") or None},
    )
    return "done"
