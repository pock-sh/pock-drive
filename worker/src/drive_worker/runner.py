"""The job loop: N worker threads claiming from Postgres, woken by
LISTEN drive_jobs with a polling fallback, plus a housekeeping thread."""

from __future__ import annotations

import logging
import threading
import time
from datetime import datetime, timezone
from typing import Callable

import psycopg

from . import db as db_mod, queue
from .config import Settings
from .jobs import Context
from .jobs import checksum as checksum_job
from .jobs import embed as embed_job
from .jobs import extract as extract_job
from .jobs import media as media_job
from .jobs import pages as pages_job
from .jobs import transcribe as transcribe_job
from .transforms import executor, manifest, rosetta
from .metrics import INLINE_BUSY, BUSY, EMBED_BACKLOG, JOB_SECONDS, JOBS, QUEUE_DEPTH

log = logging.getLogger(__name__)

Handler = Callable[[psycopg.Connection, queue.Job, Context], str]
HANDLERS: dict[str, Handler] = {
    "checksum": checksum_job.run,
    "extract": extract_job.run,
    "pages": pages_job.run,
    "embed": embed_job.run,
    "media": media_job.run,
    "transcribe": transcribe_job.run,
}


def connect(settings: Settings):
    return db_mod.connect(settings)


def process(conn: psycopg.Connection, job: queue.Job, ctx: Context) -> str:
    """Run one claimed job and record its result. Returns the outcome."""
    s = ctx.settings
    started = time.perf_counter()
    transform = queue.is_transform(job.kind)
    handler = executor.run if transform else HANDLERS.get(job.kind)
    try:
        if handler is None:
            raise queue.PermanentError(f"no handler for kind {job.kind!r}")
        outcome = handler(conn, job, ctx)
        if not transform:  # transform checkpoints own the job and run together
            queue.mark_done(conn, job)
    except Exception as exc:
        if transform and not isinstance(exc, queue.PermanentError):
            # Its checkpoints are durable. Leave ownership to the lease reaper.
            raise
        try:
            if conn.closed:  # lost the connection mid-job: record it on a fresh one
                with connect(s) as fresh:
                    outcome = queue.mark_error(fresh, job, exc, s.backoff_base, s.backoff_cap)
            else:
                outcome = queue.mark_error(conn, job, exc, s.backoff_base, s.backoff_cap)
        except db_mod.DB_ERRORS:
            # Still unreachable: the lease reaper will requeue the job later.
            log.exception("could not record job error", extra={"job_id": job.id, "kind": job.kind})
            raise
        level = logging.ERROR if outcome == "failed" else logging.WARNING
        if outcome == "deferred":
            level = logging.INFO
        log.log(
            level,
            "job error",
            extra={
                "job_id": job.id,
                "kind": job.kind,
                "outcome": outcome,
                "attempt": job.attempts,
                "error_type": type(exc).__name__,
                "error": str(exc)[:500],
            },
            exc_info=outcome == "failed" and not isinstance(exc, (queue.RetryLater, queue.PermanentError)),
        )
    elapsed = time.perf_counter() - started
    JOBS.labels(job.kind, outcome).inc()
    JOB_SECONDS.labels(job.kind, outcome).observe(elapsed)
    log.info(
        "job finished",
        extra={"job_id": job.id, "kind": job.kind, "outcome": outcome, "duration_ms": round(elapsed * 1000, 1)},
    )
    return outcome


class Runner:
    def __init__(self, settings: Settings, ctx: Context, kinds: tuple[str, ...] = queue.WORKER_KINDS):
        self.settings = settings
        self.ctx = ctx
        # A pool sized 0 is off (and claims nothing): see config.Settings.
        self.kinds = (() if settings.providers or settings.concurrency <= 0
                      else tuple(k for k in kinds if not queue.is_transform(k)))
        if settings.transform_concurrency <= 0:
            self.transform_kinds = ()
        elif settings.providers:
            self.transform_kinds = tuple(queue.DEDICATED_PREFIX + p for p in tuple(manifest.providers(settings))
                                         if p in settings.dedicated_providers)
        else:
            self.transform_kinds = (queue.TRANSFORM_KIND,)
        self.inline_kinds = () if settings.providers or settings.inline_concurrency <= 0 else (queue.INLINE_KIND,)
        self.started_at = datetime.now(timezone.utc)
        self.stop = ctx.stopping
        self.wake = {channel: threading.Condition() for channel in (queue.JOB_CHANNEL, queue.INLINE_CHANNEL)}
        self.generation = dict.fromkeys(self.wake, 0)
        self.registered = threading.Event()
        self.threads: list[threading.Thread] = []

    # -- lifecycle ---------------------------------------------------------------

    def start(self) -> None:
        pools = (
            (queue.JOB_CHANNEL, self.settings.concurrency, self.kinds),
            (queue.INLINE_CHANNEL, self.settings.inline_concurrency, self.inline_kinds),
            (queue.INLINE_CHANNEL, self.settings.transform_concurrency, self.transform_kinds),
        )
        # The transform channel's listener also registers this worker's
        # providers; a worker with no transform pool does neither.
        channels = {queue.INLINE_CHANNEL} if self.inline_kinds or self.transform_kinds else set()
        for channel, count, kinds in pools:
            if kinds:
                channels.add(channel)
                for i in range(count):
                    foreground_only = kinds == self.transform_kinds and i == 0
                    self.threads.append(threading.Thread(target=self._work, args=(channel, kinds, foreground_only),
                                                         name=f"{kinds[0]}-{i}", daemon=True))
        for channel in channels:
            self.threads.append(threading.Thread(target=self._listen, args=(channel,),
                                                 name=f"{channel}-listener", daemon=True))
        self.threads.append(threading.Thread(target=self._housekeep, name="housekeeping", daemon=True))
        for thread in self.threads:
            thread.start()
        log.info(
            "worker started",
            extra={"concurrency": self.settings.concurrency, "inline_concurrency": self.settings.inline_concurrency,
                   "transform_concurrency": self.settings.transform_concurrency,
                   "kinds": list(self.kinds + self.inline_kinds + self.transform_kinds),
                   "worker": self.settings.worker_id},
        )

    def shutdown(self, grace: float = 60.0) -> None:
        """Stop claiming, let in-flight jobs finish (up to ``grace`` seconds)."""
        self.stop.set()
        self.registered.set()
        for channel in self.wake:
            self.nudge(channel)
        deadline = time.monotonic() + grace
        for t in self.threads:
            t.join(max(0.0, deadline - time.monotonic()))
        alive = [t.name for t in self.threads if t.is_alive()]
        if alive:
            log.warning("shutdown grace expired; abandoning jobs to the lease reaper", extra={"threads": alive})
        try:
            with connect(self.settings) as conn:
                conn.execute("DELETE FROM transform_workers WHERE id=%s AND started_at=%s",
                             (self.settings.worker_id, self.started_at))
        except db_mod.DB_ERRORS:
            log.warning("could not remove transform worker registration")
        log.info("worker stopped")

    def nudge(self, channel=queue.JOB_CHANNEL) -> None:
        with self.wake[channel]:
            self.generation[channel] += 1
            self.wake[channel].notify_all()

    # -- threads -----------------------------------------------------------------

    def _work(self, channel, kinds, foreground_only) -> None:
        wake = self.wake[channel]
        transform = channel == queue.INLINE_CHANNEL
        busy = INLINE_BUSY if kinds == (queue.INLINE_KIND,) else BUSY
        if transform:
            self.registered.wait()
        conn: psycopg.Connection | None = None
        retry = 1.0
        while not self.stop.is_set():
            try:
                if conn is None or conn.closed:
                    conn = connect(self.settings)
                    retry = 1.0
                with wake:
                    generation = self.generation[channel]
                job = queue.claim(conn, self.settings.worker_id, kinds, foreground_only=foreground_only,
                                  deferred_limit=self.settings.deferred_limit())
                if job is None:
                    with wake:
                        wake.wait_for(lambda: self.stop.is_set() or self.generation[channel] != generation,
                                      self.settings.poll_interval)
                    continue
                busy.inc()
                try:
                    process(conn, job, self.ctx)
                finally:
                    busy.dec()
            except db_mod.OPERATIONAL_ERRORS as exc:
                log.warning("database unavailable", extra={"error": str(exc)[:300]})
                if conn is not None:
                    conn.close()
                conn = None
                self.stop.wait(retry)
                retry = min(retry * 2, 30.0)
            except Exception:
                log.exception("worker loop error")
                self.stop.wait(1.0)
        if transform:
            rosetta.close()
        if conn is not None:
            conn.close()

    def _listen(self, channel) -> None:
        retry = 1.0
        while not self.stop.is_set():
            try:
                with connect(self.settings) as conn:
                    conn.execute(f"LISTEN {channel}")
                    if channel == queue.INLINE_CHANNEL:
                        manifest.register(conn, self.settings, started_at=self.started_at,
                                          kinds=self.inline_kinds + self.transform_kinds)
                        self.registered.set()
                        next_refresh = time.monotonic() + manifest.REFRESH_SECONDS
                    retry = 1.0
                    self.nudge(channel)  # catch work queued during reconnect
                    while not self.stop.is_set():
                        for notice in conn.notifies(timeout=1.0, stop_after=1):
                            self.nudge(notice.channel)
                        if channel == queue.INLINE_CHANNEL and time.monotonic() >= next_refresh:
                            manifest.register(conn, self.settings, heartbeat=True, started_at=self.started_at,
                                              kinds=self.inline_kinds + self.transform_kinds)
                            next_refresh = time.monotonic() + manifest.REFRESH_SECONDS
            except db_mod.OPERATIONAL_ERRORS as exc:
                log.warning("listener disconnected", extra={"error": str(exc)[:300]})
                self.stop.wait(retry)
                retry = min(retry * 2, 30.0)
            except Exception:
                log.exception("listener error")
                self.stop.wait(retry)

    def _housekeep(self) -> None:
        last_reap = 0.0
        last_backlog = 0.0
        while not self.stop.is_set():
            try:
                with connect(self.settings) as conn:
                    while not self.stop.is_set():
                        # The worker with the ordinary pool reports every
                        # kind but the transform ones; transform kinds are
                        # reported by the pools that run them. Summed over
                        # pods, each queue counts once.
                        mine = self.inline_kinds + self.transform_kinds
                        depth = queue.queue_depth(conn, None if self.kinds else mine)
                        for kind in set(depth) | set(self.kinds + mine):
                            if kind in mine or (self.kinds and not queue.is_transform(kind)):
                                QUEUE_DEPTH.labels(kind).set(depth.get(kind, 0))
                        now = time.monotonic()
                        if self.kinds and now - last_backlog >= 60:
                            n = conn.execute("SELECT count(*) FROM chunks WHERE embedding IS NULL").fetchone()[0]
                            EMBED_BACKLOG.set(n)
                            last_backlog = now
                        if now - last_reap >= 60:
                            reaped = queue.reap_stale(conn, self.settings.lease_seconds, self.kinds) if self.kinds else 0
                            if reaped:
                                log.warning("requeued stale jobs", extra={"count": reaped})
                                self.nudge()
                            if (self.inline_kinds or self.transform_kinds) and \
                                    queue.reap_transforms(conn, self.inline_kinds + self.transform_kinds):
                                self.nudge(queue.INLINE_CHANNEL)
                            last_reap = now
                        self.stop.wait(self.settings.queue_sample_interval)
            except db_mod.DB_ERRORS as exc:
                log.warning("housekeeping database error", extra={"error": str(exc)[:300]})
                self.stop.wait(10.0)
            except Exception:
                log.exception("housekeeping error")
                self.stop.wait(10.0)
