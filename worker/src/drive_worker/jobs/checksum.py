"""``checksum`` job: settle a SHA-256 a client sent with an upload too large
to check at complete (checksum_state 'claimed', api core/checksum.go) by
reading every byte: 'verified' or 'mismatch', with its event, in one
transaction (extract.confirm_claim). Payload: {"version_id": "<uuid>"}.

The API queues it at complete next to the extract job, and the ordinary pool
claims it before anything else waiting there (queue.PRIORITY_KINDS), so the
delay is the time to read the object, not the indexing backlog: a desktop
client keeps its local copy until this has run.

Unlike extract it runs for a file in the trash (the bytes are still there).
A version that is gone, not published, or already settled is skipped (a
retried job settles nothing twice). An archived original that can't be read
now stays 'claimed'; extract settles it once it is readable again."""

from __future__ import annotations

import logging

import psycopg

from .. import queue
from . import Context, tier_blocked_sql, version_id_from
from .extract import confirm_claim

log = logging.getLogger(__name__)


def run(conn: psycopg.Connection, job: queue.Job, ctx: Context) -> str:
    vid = version_id_from(job.payload)
    row = conn.execute(
        f"SELECT v.object_key, v.size, v.status, v.checksum_state, {tier_blocked_sql('ot')} "
        "FROM versions v LEFT JOIN object_tiers ot ON ot.object_key = v.object_key WHERE v.id = %s",
        (vid,),
    ).fetchone()
    if row is None:
        return "skipped"
    key, size, status, state, archived = row
    if state != "claimed" or status != "ready" or archived:
        log.info("skipping checksum", extra={"job_id": job.id, "kind": job.kind, "state": state, "status": status})
        return "skipped"
    fetched = ctx.storage.fetch(key, keep_up_to=0, kind="checksum", alive=lambda: queue.renew(conn, job))
    fetched.close()
    if fetched.size != size:
        # Not the bytes the version says it has: whatever the client claimed,
        # it isn't these.
        log.warning("object size differs from the version", extra={"job_id": job.id, "kind": job.kind})
        confirm_claim(conn, vid, "")
        return "done"
    conn.execute(
        "UPDATE versions SET sha256 = coalesce(sha256, %s), crc32 = coalesce(crc32, %s) WHERE id = %s",
        (fetched.sha256, fetched.crc32, vid),
    )
    confirm_claim(conn, vid, fetched.sha256)
    return "done"
