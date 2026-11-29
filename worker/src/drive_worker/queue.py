"""The Postgres job queue (table ``jobs``), claimed with FOR UPDATE SKIP LOCKED."""

from __future__ import annotations

import random
from dataclasses import dataclass
from datetime import datetime
from uuid import uuid4
from typing import Any, Sequence

import psycopg
from psycopg.rows import dict_row
from psycopg.types.json import Jsonb

from .transforms import fail_run

JOB_CHANNEL = "drive_jobs"
INLINE_CHANNEL = "drive_transform"
INLINE_KIND = "transform.inline"
TRANSFORM_KIND = "transform.job"
DEDICATED_PREFIX = "transform.dedicated."
TRANSFORM_LEASE = 1800
INLINE_LEASE = 120
TRANSFORM_ATTEMPTS = 3
WORKER_KINDS = ("extract", "pages", "embed", "media", "transcribe", "checksum")
# Claimed before the rest of the ordinary queue, whatever is waiting there: a
# desktop client keeps its local copy of a large upload until the drive says
# its SHA-256 is verified (jobs/checksum.py). One indexed probe per claim.
PRIORITY_KINDS = ("checksum",)

# Deferred processing (api core/deferred.go):
# a job with payload priority "deferred" is claimed only when no other job of
# the pool is ready, never more than ``deferred_limit`` (K) at once drive-wide,
# and only once uploads into its folder (payload "folder") have gone quiet
# (deferred_folders.quiet_until) or the folder's oldest waiting upload is
# DEFERRED_CEILING old. Past the ceiling it is claimed ahead of normal work,
# still within K, so a backlog can't starve. "promoted" (a person opened the
# file) is ordinary work. Transforms ("eager") are a separate pool.
DEFERRED = "deferred"
PROMOTED = "promoted"
DEFERRED_CEILING = 6 * 3600
DEFAULT_DEFERRED_LIMIT = 1
# Serialises deferred claims, so K holds across threads and workers.
DEFERRED_LOCK = int.from_bytes(b"deferq", "big")
# Ready folders looked at per claim (oldest waiting first).
DEFERRED_FOLDERS_PER_CLAIM = 8


@dataclass
class Job:
    id: int
    kind: str
    payload: dict[str, Any]
    attempts: int
    max_attempts: int
    locked_by: str
    created_at: datetime | None = None


def is_transform(kind: str) -> bool:
    return kind in (INLINE_KIND, TRANSFORM_KIND) or kind.startswith(DEDICATED_PREFIX)


class RetryLater(Exception):
    """Requeue after ``delay`` seconds. With ``consume_attempt=False`` the
    attempt is given back, so an expected outage (embedder down) never pushes
    a job to ``failed``."""

    def __init__(self, message: str, delay: float, consume_attempt: bool = True):
        super().__init__(message)
        self.delay = delay
        self.consume_attempt = consume_attempt


class PermanentError(Exception):
    """Fail the job now; retrying cannot help (bad payload, missing row)."""


# The ordinary pool's claim: oldest first, never a deferred job, read in order
# off the partial index jobs_ordinary_ready (0112: queued and not deferred,
# by id), so neither a long queue nor a deferred backlog costs a sort or a
# walk per claim.
_CLAIM_ORDINARY = """
UPDATE jobs SET status = 'running', attempts = attempts + 1,
                locked_by = %(worker)s, locked_at = now()
 WHERE id = (SELECT id FROM jobs
              WHERE status = 'queued' AND (payload->>'priority') IS DISTINCT FROM 'deferred'
                AND kind = ANY(%(kinds)s) AND run_after <= now()
              ORDER BY id
              FOR UPDATE SKIP LOCKED
              LIMIT 1)
RETURNING id, kind, payload, attempts, max_attempts, locked_by, created_at
"""

# Transform pools: foreground before eager, then oldest. The literal
# kind LIKE 'transform.%' and the ORDER BY expression match the partial index
# jobs_transform_ready (0028), which holds queued transform jobs only. A pool
# of one kind (inline, job) reads it in order with no sort; a dedicated pool
# serving several providers sorts only its own queued transform jobs, never
# the ordinary queue.
_CLAIM_TRANSFORM = """
UPDATE jobs SET status = 'running', attempts = attempts + 1,
                max_attempts = %(attempt_limit)s, locked_by = %(claim_token)s, locked_at = now()
 WHERE id = (SELECT id FROM jobs
              WHERE status = 'queued' AND kind LIKE 'transform.%%' AND {kind}
                AND run_after <= now() AND attempts < %(attempt_limit)s
                AND (NOT %(foreground_only)s OR NOT coalesce(payload->>'priority' = 'eager', false))
              ORDER BY coalesce(payload->>'priority' = 'eager', false), id
              FOR UPDATE SKIP LOCKED
              LIMIT 1)
RETURNING id, kind, payload, attempts, max_attempts, locked_by, created_at
"""

# No worker pool mixes the two; kept for callers (tests, tools) that do.
_CLAIM_MIXED = """
UPDATE jobs SET status = 'running', attempts = attempts + 1,
                max_attempts = CASE WHEN kind = ANY(%(transforms)s) THEN %(attempt_limit)s ELSE max_attempts END,
                locked_by = CASE WHEN kind = ANY(%(transforms)s) THEN %(claim_token)s ELSE %(worker)s END,
                locked_at = now()
 WHERE id = (SELECT id FROM jobs
              WHERE status = 'queued' AND kind = ANY(%(kinds)s) AND run_after <= now()
                AND payload->>'priority' IS DISTINCT FROM 'deferred'
                AND (NOT %(foreground_only)s OR payload->>'priority' IS DISTINCT FROM 'eager')
                AND (kind <> ALL(%(transforms)s) OR attempts < %(attempt_limit)s)
              ORDER BY (kind = ANY(%(transforms)s) AND coalesce(payload->>'priority'='eager', false)), id
              FOR UPDATE SKIP LOCKED
              LIMIT 1)
RETURNING id, kind, payload, attempts, max_attempts, locked_by, created_at
"""


def claim_sql(kinds: Sequence[str]) -> str:
    """The claim statement for this set of kinds (exposed for plan tests)."""
    transforms = [k for k in kinds if is_transform(k)]
    if not transforms:
        return _CLAIM_ORDINARY
    if len(transforms) == len(kinds):
        return _CLAIM_TRANSFORM.format(kind="kind = %(kind)s" if len(kinds) == 1 else "kind = ANY(%(kinds)s)")
    return _CLAIM_MIXED


def claim_params(worker_id: str, kinds: Sequence[str], foreground_only: bool = False) -> dict[str, Any]:
    return {"worker": worker_id, "claim_token": f"{worker_id}/{uuid4()}", "kinds": list(kinds),
            "kind": kinds[0] if kinds else None,
            "foreground_only": foreground_only, "transforms": [k for k in kinds if is_transform(k)],
            "attempt_limit": TRANSFORM_ATTEMPTS}


# A priority kind's claim: its own rows of jobs_ready (kind, run_after), in
# that order, never the ordinary queue.
PRIORITY_CLAIM = """
UPDATE jobs SET status = 'running', attempts = attempts + 1,
                locked_by = %(worker)s, locked_at = now()
 WHERE id = (SELECT id FROM jobs
              WHERE status = 'queued' AND kind = %(kind)s AND run_after <= now()
              ORDER BY run_after
              FOR UPDATE SKIP LOCKED
              LIMIT 1)
RETURNING id, kind, payload, attempts, max_attempts, locked_by, created_at
"""


def claim(conn: psycopg.Connection, worker_id: str, kinds: Sequence[str] = WORKER_KINDS,
          *, foreground_only: bool = False, deferred_limit: int = DEFAULT_DEFERRED_LIMIT) -> Job | None:
    """The next job for a pool of these kinds. Order: priority kinds
    (checksum); deferred jobs past the ceiling (within K); ordinary jobs
    (normal and promoted, oldest first); then deferred jobs of quiet folders
    (within K)."""
    kinds = tuple(kinds)
    if len(kinds) > 1:
        for kind in PRIORITY_KINDS:
            if kind in kinds:
                job = _claim(conn, PRIORITY_CLAIM, claim_params(worker_id, (kind,)))
                if job is not None:
                    return job
        kinds = tuple(k for k in kinds if k not in PRIORITY_KINDS) or kinds
    low = tuple(k for k in kinds if not is_transform(k)) if deferred_limit > 0 else ()
    if low and _ceiling_reached(conn):
        job = claim_deferred(conn, worker_id, low, deferred_limit, aged_only=True)
        if job is not None:
            return job
    job = _claim(conn, claim_sql(kinds), claim_params(worker_id, kinds, foreground_only))
    if job is None and low:
        job = claim_deferred(conn, worker_id, low, deferred_limit)
    return job


def _row_job(row: dict[str, Any]) -> Job:
    payload = row["payload"] if isinstance(row["payload"], dict) else {}
    return Job(row["id"], row["kind"], payload, row["attempts"], row["max_attempts"], row["locked_by"], row["created_at"])


def _claim(conn: psycopg.Connection, sql: str, params: dict[str, Any]) -> Job | None:
    with conn.transaction(), conn.cursor(row_factory=dict_row) as cur:
        cur.execute(sql, params)
        row = cur.fetchone()
    return None if row is None else _row_job(row)


# One folder's oldest claimable deferred job, off jobs_low_priority (0111:
# status, priority, folder, id): no sort, nothing outside the folder read.
DEFERRED_CLAIM = """
UPDATE jobs SET status = 'running', attempts = attempts + 1,
                locked_by = %(worker)s, locked_at = now()
 WHERE id = (SELECT id FROM jobs
              WHERE status = 'queued' AND payload->>'priority' = 'deferred' AND payload->>'folder' = %(folder)s
                AND kind = ANY(%(kinds)s) AND run_after <= now()
              ORDER BY id
              FOR UPDATE SKIP LOCKED
              LIMIT 1)
RETURNING id, kind, payload, attempts, max_attempts, locked_by, created_at
"""
DEFERRED_RUNNING = "SELECT count(*) AS n FROM jobs WHERE status = 'running' AND payload->>'priority' = 'deferred'"
# Folders whose deferred work may run: quiet, or past the ceiling (aged_only:
# past the ceiling only). A small table: one row per folder that ever had
# deferred uploads; the partial index on waiting_since holds only waiting ones.
_READY_FOLDERS = """
SELECT folder_id::text AS folder FROM deferred_folders
 WHERE waiting_since IS NOT NULL
   AND (waiting_since <= now() - make_interval(secs => %(ceiling)s) OR (NOT %(aged_only)s AND quiet_until <= now()))
 ORDER BY waiting_since
 LIMIT %(folders)s
"""


def _ceiling_reached(conn: psycopg.Connection) -> bool:
    """One indexed probe: has any folder's deferred work waited past the ceiling?"""
    return conn.execute("SELECT EXISTS (SELECT 1 FROM deferred_folders WHERE waiting_since <= now() - "
                        "make_interval(secs => %s))", (DEFERRED_CEILING,)).fetchone()[0]


def claim_deferred(conn: psycopg.Connection, worker_id: str, kinds: Sequence[str], limit: int,
                   *, aged_only: bool = False) -> Job | None:
    """A deferred job of a ready folder, unless ``limit`` already run. Under
    an advisory lock, so the cap holds across threads and workers."""
    with conn.transaction(), conn.cursor(row_factory=dict_row) as cur:
        cur.execute("SELECT pg_advisory_xact_lock(%s)", (DEFERRED_LOCK,))
        cur.execute(DEFERRED_RUNNING)
        if cur.fetchone()["n"] >= limit:
            return None
        cur.execute(_READY_FOLDERS, {"ceiling": DEFERRED_CEILING, "aged_only": aged_only,
                                     "folders": DEFERRED_FOLDERS_PER_CLAIM})
        for (folder,) in [tuple(r.values()) for r in cur.fetchall()]:
            cur.execute(DEFERRED_CLAIM, {"worker": worker_id, "folder": folder, "kinds": list(kinds)})
            row = cur.fetchone()
            if row is not None:
                return _row_job(row)
            _settle_folder(cur, folder)
    return None


def _settle_folder(cur, folder: str) -> None:
    """A ready folder with nothing to claim stops waiting once it has no
    deferred job queued or running. Its row is locked first, so the check
    (a statement of its own, so a snapshot after the lock) sees a job an
    upload committed meanwhile: that upload's bump waited for this lock, or
    this check sees its job."""
    cur.execute("SELECT 1 FROM deferred_folders WHERE folder_id = %s::uuid FOR UPDATE", (folder,))
    cur.execute("UPDATE deferred_folders SET waiting_since = NULL WHERE folder_id = %s::uuid AND NOT EXISTS ("
                "SELECT 1 FROM jobs WHERE status IN ('queued', 'running') AND payload->>'priority' = 'deferred' "
                "AND payload->>'folder' = %s)", (folder, folder))


def follow_on(job: Job, payload: dict[str, Any]) -> dict[str, Any]:
    """The payload of a job a job queues after itself (extract's embed and
    media, media's transcribe): a deferred job's stay deferred, in its folder.
    A promoted job's are normal (someone is waiting on the result)."""
    if job.payload.get("priority") == DEFERRED and job.payload.get("folder"):
        return {**payload, "priority": DEFERRED, "folder": job.payload["folder"]}
    return payload


def mark_done(conn: psycopg.Connection, job: Job) -> None:
    with conn.transaction():
        conn.execute(
            "UPDATE jobs SET status = 'done', finished_at = now(), locked_by = NULL, "
            "locked_at = NULL, last_error = NULL WHERE id = %s AND kind = %s AND status = 'running' "
            "AND attempts = %s AND locked_by = %s",
            (job.id, job.kind, job.attempts, job.locked_by),
        )


def renew(conn: psycopg.Connection, job: Job) -> None:
    """Extend a running job's lease (long reads call this so the reaper
    doesn't hand the job to a second worker)."""
    conn.execute("UPDATE jobs SET locked_at = now() WHERE id = %s AND status = 'running'", (job.id,))


def backoff_seconds(attempts: int, base: float, cap: float) -> float:
    """base * 2^(attempts-1), capped, with +/-20% jitter."""
    raw = min(cap, base * (2 ** max(0, attempts - 1)))
    return raw * random.uniform(0.8, 1.2)


def mark_error(
    conn: psycopg.Connection,
    job: Job,
    error: BaseException,
    base: float,
    cap: float,
) -> str:
    """Record an error. Returns the outcome: 'retry', 'deferred' or 'failed'."""
    message = f"{type(error).__name__}: {error}"[:2000]
    if isinstance(error, RetryLater) and not error.consume_attempt:
        with conn.transaction():
            conn.execute(
                "UPDATE jobs SET status = 'queued', attempts = GREATEST(attempts - 1, 0), "
                "run_after = now() + make_interval(secs => %s), last_error = %s, "
                "locked_by = NULL, locked_at = NULL WHERE id = %s",
                (error.delay, message, job.id),
            )
        return "deferred"
    if isinstance(error, PermanentError) or job.attempts >= job.max_attempts:
        with conn.transaction():
            conn.execute(
                "UPDATE jobs SET status = 'failed', finished_at = now(), last_error = %s, "
                "locked_by = NULL, locked_at = NULL WHERE id = %s AND status = 'running' AND attempts = %s",
                (message, job.id, job.attempts),
            )
        return "failed"
    delay = error.delay if isinstance(error, RetryLater) else backoff_seconds(job.attempts, base, cap)
    with conn.transaction():
        conn.execute(
            "UPDATE jobs SET status = 'queued', run_after = now() + make_interval(secs => %s), "
            "last_error = %s, locked_by = NULL, locked_at = NULL WHERE id = %s",
            (delay, message, job.id),
        )
    return "retry"


def enqueue(conn: psycopg.Connection, kind: str, payload: dict[str, Any], dedupe_queued: bool = True) -> int | None:
    """Insert a job and NOTIFY drive_jobs (delivered at commit). Must run inside
    the caller's transaction. With ``dedupe_queued`` an identical job that is
    still queued (not running) is reused instead."""
    if dedupe_queued:
        row = conn.execute(
            "SELECT id FROM jobs WHERE status = 'queued' AND kind = %s AND payload = %s LIMIT 1",
            (kind, Jsonb(payload)),
        ).fetchone()
        if row:
            return None
    row = conn.execute(
        "INSERT INTO jobs (kind, payload) VALUES (%s, %s) RETURNING id", (kind, Jsonb(payload))
    ).fetchone()
    if payload.get("priority") == DEFERRED and payload.get("folder"):
        # A follow-on deferred job: its folder waits for it (no new quiet
        # period: it is not an upload).
        conn.execute("INSERT INTO deferred_folders (folder_id, quiet_until, waiting_since) VALUES (%s::uuid, now(), now()) "
                     "ON CONFLICT (folder_id) DO UPDATE SET waiting_since = "
                     "coalesce(deferred_folders.waiting_since, EXCLUDED.waiting_since)", (payload["folder"],))
    channel, notice = (INLINE_CHANNEL, payload["run_id"]) if is_transform(kind) else (JOB_CHANNEL, kind)
    conn.execute("SELECT pg_notify(%s, %s)", (channel, notice))
    return row[0]


def reap_stale(conn: psycopg.Connection, lease_seconds: int, kinds: Sequence[str] = WORKER_KINDS) -> int:
    """Requeue jobs left 'running' by a worker that died (lock older than the lease)."""
    with conn.transaction():
        cur = conn.execute(
            "UPDATE jobs SET status = CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'queued' END, "
            "finished_at = CASE WHEN attempts >= max_attempts THEN now() END, "
            "run_after = now(), last_error = 'lease expired (worker lost)', locked_by = NULL, locked_at = NULL "
            "WHERE status = 'running' AND kind = ANY(%s) AND locked_at < now() - make_interval(secs => %s)",
            (list(kinds), lease_seconds),
        )
        return cur.rowcount


def queue_depth(conn: psycopg.Connection, kinds: Sequence[str] | None = None) -> dict[str, int]:
    """Queued jobs per kind: all kinds, or only these (an index lookup)."""
    if kinds is None:
        rows = conn.execute("SELECT kind, count(*) FROM jobs WHERE status = 'queued' GROUP BY kind").fetchall()
    else:
        rows = conn.execute("SELECT kind, count(*) FROM jobs WHERE status = 'queued' AND kind = ANY(%s) GROUP BY kind",
                            (list(kinds),)).fetchall()
    return {kind: n for kind, n in rows}


def reap_inline(conn: psycopg.Connection) -> int:
    return reap_transforms(conn, (INLINE_KIND,))


def reap_transforms(conn: psycopg.Connection, kinds: Sequence[str]) -> int:
    """Reclaim expired attempts and retire exhausted transform jobs atomically."""
    with conn.transaction():
        jobs = conn.execute(
            "SELECT id,payload->>'run_id',attempts FROM jobs WHERE kind=ANY(%s) AND "
            "((status='running' AND locked_at < now()-make_interval(secs => "
            "CASE WHEN kind=%s THEN %s ELSE %s END)) OR "
            "(status='queued' AND attempts >= %s)) ORDER BY id FOR UPDATE SKIP LOCKED",
            (list(kinds), INLINE_KIND, INLINE_LEASE, TRANSFORM_LEASE, TRANSFORM_ATTEMPTS)).fetchall()
        for job_id, run_id, attempts in jobs:
            run = conn.execute("SELECT state,plan FROM transform_runs WHERE id::text=%s FOR UPDATE",
                               (run_id,)).fetchone()
            active = run and run[0] in ("running", "queued")
            if active and attempts < TRANSFORM_ATTEMPTS:
                conn.execute("UPDATE jobs SET status='queued',locked_by=NULL,locked_at=NULL,run_after=now(),"
                             "last_error='worker lost' WHERE id=%s", (job_id,))
                conn.execute("UPDATE transform_runs SET state='queued' WHERE id=%s", (run_id,))
                conn.execute("SELECT pg_notify(%s,%s)", (INLINE_CHANNEL, run_id))
                continue
            if active:
                step = _lost_step(conn, run_id, run[1])
                fail_run(conn, job_id, run_id, step, "worker lost")
            else:
                conn.execute("UPDATE jobs SET status=%s,locked_by=NULL,locked_at=NULL,finished_at=now(),"
                             "last_error=%s WHERE id=%s",
                             ("done" if run else "failed", None if run else "worker lost", job_id))
                if run:
                    conn.execute("SELECT pg_notify('drive_transform_done',%s)", (run_id,))
        return len(jobs)


def _lost_step(conn, run_id, plan):
    states = dict(conn.execute("SELECT step_id,state FROM transform_step_runs WHERE run_id=%s", (run_id,)))
    steps = plan.get("steps") if isinstance(plan, dict) else None
    if not isinstance(steps, list):
        return None
    first_unfinished = None
    for step in steps:
        if not isinstance(step, dict):
            continue
        state = states.get(str(step.get("id")))
        if state == "running":
            return step
        if first_unfinished is None and state != "done":
            first_unfinished = step
    return first_unfinished
