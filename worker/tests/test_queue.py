"""Job claiming, SKIP LOCKED concurrency, retry/backoff/failed, lease reaping,
and the threaded runner woken by NOTIFY."""

from __future__ import annotations

import threading
import time

import psycopg

from conftest import add_job, job_row
from drive_worker import queue
from drive_worker.runner import Runner, process


def test_claim_takes_oldest_ready_job_of_worker_kinds(conn):
    add_job(conn, "webhook", {"x": 1})  # Go API's kind: never ours
    future = add_job(conn, "extract", {"version_id": "a"})
    conn.execute("UPDATE jobs SET run_after = now() + interval '1 hour' WHERE id = %s", (future,))
    first = add_job(conn, "extract", {"version_id": "b"})
    second = add_job(conn, "embed", {"version_id": "c"})

    job = queue.claim(conn, "w1")
    assert job.id == first and job.kind == "extract" and job.attempts == 1
    row = job_row(conn, first)
    assert row["status"] == "running" and row["locked_by"] == "w1" and row["locked_at"] is not None

    assert queue.claim(conn, "w1").id == second
    assert queue.claim(conn, "w1") is None  # webhook + future job remain
    assert job_row(conn, future)["status"] == "queued"


def test_skip_locked_skips_a_row_another_transaction_holds(conn, db_url):
    a = add_job(conn, "extract", {"n": 1})
    b = add_job(conn, "extract", {"n": 2})
    with psycopg.connect(db_url) as other:  # non-autocommit: holds the lock
        other.execute("SELECT id FROM jobs WHERE id = %s FOR UPDATE", (a,))
        job = queue.claim(conn, "w2")
        assert job.id == b
        other.rollback()
    assert queue.claim(conn, "w2").id == a


def test_concurrent_claims_never_double_claim(conn, db_url):
    ids = {add_job(conn, "extract", {"n": i}) for i in range(40)}
    claimed: list[int] = []
    lock = threading.Lock()

    def worker(n):
        with psycopg.connect(db_url, autocommit=True) as c:
            while (job := queue.claim(c, f"t{n}")) is not None:
                with lock:
                    claimed.append(job.id)

    threads = [threading.Thread(target=worker, args=(n,)) for n in range(8)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    assert sorted(claimed) == sorted(ids)
    assert len(set(claimed)) == len(claimed)


def test_error_requeues_with_backoff_then_fails(conn, ctx):
    jid = add_job(conn, "bogus-but-ours", {}, max_attempts=3)
    kinds = ("bogus-but-ours",)
    job = queue.claim(conn, "w", kinds)
    outcome = queue.mark_error(conn, job, RuntimeError("boom"), base=10, cap=3600)
    row = job_row(conn, jid)
    assert outcome == "retry" and row["status"] == "queued" and row["attempts"] == 1
    assert "RuntimeError: boom" in row["last_error"]
    delay = conn.execute("SELECT extract(epoch FROM run_after - now()) FROM jobs WHERE id = %s", (jid,)).fetchone()[0]
    assert 7 <= float(delay) <= 13  # base * 2^0 +/- 20%

    # Second attempt backs off twice as long.
    conn.execute("UPDATE jobs SET run_after = now() WHERE id = %s", (jid,))
    job = queue.claim(conn, "w", kinds)
    assert queue.mark_error(conn, job, RuntimeError("boom"), base=10, cap=3600) == "retry"
    delay = conn.execute("SELECT extract(epoch FROM run_after - now()) FROM jobs WHERE id = %s", (jid,)).fetchone()[0]
    assert 15 <= float(delay) <= 25

    conn.execute("UPDATE jobs SET run_after = now() WHERE id = %s", (jid,))
    job = queue.claim(conn, "w", kinds)
    assert job.attempts == 3
    assert queue.mark_error(conn, job, RuntimeError("boom"), base=10, cap=3600) == "failed"
    row = job_row(conn, jid)
    assert row["status"] == "failed" and row["finished_at"] is not None


def test_unknown_kind_fails_permanently_through_process(conn, ctx):
    jid = add_job(conn, "mystery", {})
    job = queue.claim(conn, "w", ("mystery",))
    assert process(conn, job, ctx) == "failed"
    assert job_row(conn, jid)["status"] == "failed"


def test_retry_later_without_attempt_keeps_attempts(conn):
    jid = add_job(conn, "embed", {}, max_attempts=1)
    job = queue.claim(conn, "w", ("embed",))
    out = queue.mark_error(conn, job, queue.RetryLater("embedder down", 30, consume_attempt=False), 10, 3600)
    row = job_row(conn, jid)
    assert out == "deferred" and row["status"] == "queued" and row["attempts"] == 0


def test_backoff_is_capped():
    assert queue.backoff_seconds(30, base=10, cap=100) <= 120


def test_reaper_requeues_orphaned_running_jobs(conn):
    jid = add_job(conn, "extract", {})
    queue.claim(conn, "dead-worker")
    conn.execute("UPDATE jobs SET locked_at = now() - interval '2 hours' WHERE id = %s", (jid,))
    assert queue.reap_stale(conn, lease_seconds=1800) == 1
    row = job_row(conn, jid)
    assert row["status"] == "queued" and row["locked_by"] is None


def test_runner_wakes_on_notify_and_processes(conn, ctx, make_file, settings):
    """poll_interval is 30 s in tests, so finishing in a few seconds proves
    LISTEN drive_jobs woke the idle workers."""
    runner = Runner(settings, ctx, ("extract", "embed"))
    runner.start()
    try:
        time.sleep(1.0)  # let workers go idle and the listener subscribe
        f = make_file("notes.txt", b"hello from the runner " * 20, "text/plain")
        with conn.transaction():
            jid = add_job(conn, "extract", {"version_id": str(f.version_id)})
            conn.execute("NOTIFY drive_jobs")
        deadline = time.time() + 10
        while time.time() < deadline:
            embed = conn.execute("SELECT status FROM jobs WHERE kind = 'embed'").fetchone()
            if job_row(conn, jid)["status"] == "done" and embed and embed[0] == "done":
                break
            time.sleep(0.1)
        assert job_row(conn, jid)["status"] == "done"
        # extract enqueued embed (+NOTIFY) and the runner picked that up too.
        assert conn.execute("SELECT status FROM jobs WHERE kind = 'embed'").fetchone()[0] == "done"
    finally:
        runner.shutdown(grace=10)
    assert not any(t.is_alive() for t in runner.threads)


def test_worker_claims_every_job_kind_it_can_run(settings):
    """media and transcribe defer themselves without an embedder or
    transcriber; only embed waits for DRIVE_EMBED_URL."""
    import dataclasses

    from drive_worker.main import build_context

    _, kinds = build_context(settings)
    assert set(kinds) == set(queue.WORKER_KINDS)
    _, kinds = build_context(dataclasses.replace(settings, embed_url=""))
    assert set(kinds) == set(queue.WORKER_KINDS) - {"embed"}


def _plan(conn, kinds, foreground_only=False):
    rows = conn.execute("EXPLAIN " + queue.claim_sql(kinds),
                        queue.claim_params("plan", kinds, foreground_only)).fetchall()
    return "\n".join(r[0] for r in rows)


def test_claim_plans_use_index_order_with_a_long_queue(conn):
    """200,000 queued ordinary jobs (and some transform ones): the ordinary
    pool's claim reads the primary key in order, as on main, and the
    transform pools read their partial index in order. A Sort node would mean
    every claim and every poll sorts the whole queue."""
    conn.execute("INSERT INTO jobs (kind, payload) SELECT CASE WHEN i % 2 = 0 THEN 'extract' ELSE 'embed' END, "
                 "jsonb_build_object('version_id', gen_random_uuid()) FROM generate_series(1, 200000) i")
    conn.execute("INSERT INTO jobs (kind, payload) SELECT (ARRAY['transform.inline','transform.job'])[1 + i % 2], "
                 "CASE WHEN i % 3 = 0 THEN '{\"priority\":\"eager\"}' ELSE '{}' END::jsonb "
                 "FROM generate_series(1, 2000) i")
    conn.execute("ANALYZE jobs")
    ordinary = _plan(conn, queue.WORKER_KINDS)
    assert "Sort" not in ordinary and "Index Scan" in ordinary, ordinary
    for kinds in ((queue.INLINE_KIND,), (queue.TRANSFORM_KIND,)):
        for foreground_only in (False, True):
            plan = _plan(conn, kinds, foreground_only)
            assert "Sort" not in plan and "jobs_transform_ready" in plan, plan
    # Several dedicated kinds sort only queued transform jobs of their kinds.
    dedicated = _plan(conn, (queue.DEDICATED_PREFIX + "a", queue.DEDICATED_PREFIX + "b"))
    assert "jobs_transform_ready" in dedicated, dedicated


def test_transform_claim_prefers_foreground_then_oldest(conn):
    eager = add_job(conn, queue.INLINE_KIND, {"priority": "eager"})
    first = add_job(conn, queue.INLINE_KIND, {})
    second = add_job(conn, queue.INLINE_KIND, {})
    assert queue.claim(conn, "t", (queue.INLINE_KIND,), foreground_only=True).id == first
    assert queue.claim(conn, "t", (queue.INLINE_KIND,), foreground_only=True).id == second
    assert queue.claim(conn, "t", (queue.INLINE_KIND,), foreground_only=True) is None
    job = queue.claim(conn, "t", (queue.INLINE_KIND,))
    assert job.id == eager and job.max_attempts == queue.TRANSFORM_ATTEMPTS and job.locked_by.startswith("t/")
