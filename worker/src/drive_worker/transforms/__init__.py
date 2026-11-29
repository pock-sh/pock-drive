"""Inline transform providers and execution of API-planned runs."""

import logging
import os


class Stopped(Exception):
    """The worker is shutting down. Return this attempt to the queue."""


def check_stopping(stopping):
    if stopping is not None and stopping.is_set():
        raise Stopped


class PermanentFailure(ValueError):
    """The step failed in a way its inputs decide (for example a package with
    no material): the same key would fail again, so its back-off starts at
    PERMANENT_BACKOFF instead of a minute. A new source version, setting or
    provider digest is a new key; Retry clears the back-off."""


PERMANENT_BACKOFF = "30 days"


def fail_run(conn, job_id, run_id, step, error, *, remember=True, permanent=False):
    """Called with the job and run locked. The run must release its key even
    when a malformed step or a bookkeeping error prevents writing details."""
    conn.execute("UPDATE jobs SET status='failed',locked_by=NULL,locked_at=NULL,finished_at=now(),"
                 "last_error=%s WHERE id=%s", (error, job_id))
    conn.execute("UPDATE transform_runs SET state='failed',error=%s,finished_at=now() WHERE id=%s", (error, run_id))
    conn.execute("SELECT pg_notify('drive_transform_done',%s)", (run_id,))
    if step is not None:
        try:
            with conn.transaction():  # savepoint inside the terminal transaction
                conn.execute(
                    "INSERT INTO transform_step_runs (run_id,step_id,key,provider_id,digest,state,error,finished_at) "
                    "VALUES (%s,%s,%s,%s,%s,'failed',%s,now()) ON CONFLICT (run_id,step_id) DO UPDATE "
                    "SET state='failed',error=excluded.error,finished_at=now()",
                    (run_id, step["id"], step["key"], step["provider_id"], step["digest"], error))
            if remember:
                first, again = "interval '1 minute'", "least(interval '1 hour', 2*(f.retry_after-f.failed_at))"
                if permanent:
                    first = again = f"interval '{PERMANENT_BACKOFF}'"
                with conn.transaction():
                    conn.execute("INSERT INTO transform_failures AS f (key,step_id,error,retry_after) "
                                 f"VALUES (%s,%s,%s,now()+{first}) ON CONFLICT (key) DO UPDATE SET "
                                 f"step_id=excluded.step_id,error=excluded.error,failed_at=now(),retry_after=now()+{again}",
                                 (step["key"], step["id"], error))
        except Exception:
            logging.getLogger(__name__).exception("could not record failed transform step", extra={"run_id": run_id})


# Provider processes (magick, ffmpeg) run under an address-space cap. By
# default it is what fits the container: its memory limit less RESERVE_MB for
# the worker itself, shared by every transform slot that can run at once
# (inline + job pools), never more than the provider's own figure and never
# less than MIN_PROCESS_MB. DRIVE_WORKER_TRANSFORM_MEMORY_MB sets it instead.
RESERVE_MB = 1024
MIN_PROCESS_MB = 768
MEMORY_ENV = "DRIVE_TRANSFORM_MEMORY_MB"  # how the child learns its cap


def container_memory_mb(paths=("/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes")):
    """The container's memory limit in MiB (cgroup v2 or v1), or None."""
    for path in paths:
        try:
            with open(path, encoding="ascii") as fh:
                raw = fh.read().strip()
        except OSError:
            continue
        if raw == "max":
            return None
        try:
            value = int(raw)
        except ValueError:
            continue
        return None if value >= 1 << 60 else value >> 20  # v1 reports "unlimited" as a huge number
    return None


def process_memory_mb(settings, nominal, limit_mb=None):
    if settings.transform_memory_mb > 0:
        return min(nominal, settings.transform_memory_mb)
    limit_mb = container_memory_mb() if limit_mb is None else limit_mb
    slots = settings.inline_concurrency + settings.transform_concurrency
    if limit_mb is None or slots <= 0:
        return nominal
    return max(MIN_PROCESS_MB, min(nominal, (limit_mb - RESERVE_MB) // slots))


def child_memory_mb(nominal):
    """In a provider child: the cap its parent chose."""
    raw = os.environ.get(MEMORY_ENV, "").strip()
    return int(raw) if raw.isdigit() and int(raw) > 0 else nominal
