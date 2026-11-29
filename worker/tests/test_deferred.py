"""Deferred processing (api core/deferred.go): low-priority jobs claimed only
when nothing else waits, at most K at once, once their folder's uploads have
gone quiet (or the 6 h ceiling passed), and moved up by a person opening the
file ("promoted")."""

from __future__ import annotations

import uuid

import pytest

from conftest import add_job, job_row
from drive_worker import queue

FOLDER = str(uuid.uuid4())
OTHER = str(uuid.uuid4())


def folder(conn, fid=FOLDER, quiet_s: float = -60, waiting_s: float = -60) -> None:
    """A deferred_folders row: quiet until now+quiet_s, waiting since now+waiting_s."""
    conn.execute(
        "INSERT INTO deferred_folders (folder_id, quiet_until, waiting_since) "
        "VALUES (%s, now() + make_interval(secs => %s), now() + make_interval(secs => %s)) "
        "ON CONFLICT (folder_id) DO UPDATE SET quiet_until = EXCLUDED.quiet_until, waiting_since = EXCLUDED.waiting_since",
        (fid, quiet_s, waiting_s))


def deferred(conn, kind="extract", fid=FOLDER) -> int:
    return add_job(conn, kind, {"version_id": str(uuid.uuid4()), "priority": "deferred", "folder": fid})


@pytest.fixture(autouse=True)
def _clean(conn):
    conn.execute("TRUNCATE deferred_folders")
    yield
    conn.execute("TRUNCATE deferred_folders")


def claim_ids(conn, kinds=queue.WORKER_KINDS, limit=1) -> list[int]:
    out = []
    while (job := queue.claim(conn, "w", kinds, deferred_limit=limit)) is not None:
        out.append(job.id)
        queue.mark_done(conn, job)
    return out


@pytest.mark.parametrize("case", [
    # (jobs to add, in id order) -> claim order of the ordinary pool
    (["deferred", "normal"], ["normal", "deferred"]),
    (["deferred", "checksum", "normal"], ["checksum", "normal", "deferred"]),
    (["deferred", "promoted", "normal"], ["promoted", "normal", "deferred"]),
    (["normal", "deferred", "eager", "normal2"], ["normal", "normal2", "deferred"]),
    (["deferred", "deferred2"], ["deferred", "deferred2"]),
], ids=["normal-first", "checksum-first", "promoted-is-normal", "transforms-elsewhere", "deferred-fifo"])
def test_claim_order(conn, case):
    add, want = case
    folder(conn)
    ids = {}
    for name in add:
        if name.startswith("deferred"):
            ids[name] = deferred(conn)
        elif name == "checksum":
            ids[name] = add_job(conn, "checksum", {"version_id": str(uuid.uuid4())})
        elif name == "promoted":
            ids[name] = add_job(conn, "extract", {"version_id": str(uuid.uuid4()), "priority": "promoted", "folder": FOLDER})
        elif name == "eager":
            ids[name] = add_job(conn, queue.INLINE_KIND, {"priority": "eager", "run_id": str(uuid.uuid4())})
        else:
            ids[name] = add_job(conn, "extract", {"version_id": str(uuid.uuid4())})
    assert claim_ids(conn) == [ids[n] for n in want]
    if "eager" in ids:  # still the transform pool's, untouched
        assert job_row(conn, ids["eager"])["status"] == "queued"
        assert queue.claim(conn, "t", (queue.INLINE_KIND,)).id == ids["eager"]


def test_cap_k_running_deferred_jobs(conn):
    folder(conn)
    a, b, c = deferred(conn), deferred(conn), deferred(conn)
    first = queue.claim(conn, "w", deferred_limit=2)
    second = queue.claim(conn, "w", deferred_limit=2)
    assert {first.id, second.id} == {a, b}
    assert queue.claim(conn, "w", deferred_limit=2) is None  # two running: the cap
    queue.mark_done(conn, first)
    assert queue.claim(conn, "w", deferred_limit=2).id == c
    # A limit of 0 pauses deferred work entirely.
    folder(conn, OTHER)
    deferred(conn, fid=OTHER)
    assert queue.claim(conn, "w", deferred_limit=0) is None


def test_quiet_period_then_batch(conn):
    folder(conn, quiet_s=600, waiting_s=-60)  # uploads still landing
    a, b = deferred(conn), deferred(conn)
    assert queue.claim(conn, "w") is None
    folder(conn, quiet_s=-1, waiting_s=-60)  # gone quiet: the batch runs, oldest first
    assert claim_ids(conn) == [a, b]


def test_ceiling_beats_quiet_and_waiting_normal_work_within_k(conn):
    # Uploads never stop, but the oldest has waited past the 6 h ceiling: it
    # is claimed even while normal work waits, one at a time (K=1).
    folder(conn, quiet_s=600, waiting_s=-queue.DEFERRED_CEILING - 1)
    d1, d2 = deferred(conn), deferred(conn)
    n1, n2 = add_job(conn, "extract", {"version_id": "n1"}), add_job(conn, "extract", {"version_id": "n2"})
    first = queue.claim(conn, "w")
    assert first.id == d1
    # The cap holds: the next claims are the normal ones.
    assert queue.claim(conn, "w").id == n1
    assert queue.claim(conn, "w").id == n2
    queue.mark_done(conn, first)
    assert queue.claim(conn, "w").id == d2


def test_drained_folder_stops_waiting_and_follow_ons_keep_their_class(conn):
    folder(conn)
    d = deferred(conn)
    job = queue.claim(conn, "w")
    assert job.id == d
    # The extract's embed: still deferred, same folder, and its folder still
    # counts as waiting (the extract was running).
    payload = queue.follow_on(job, {"version_id": job.payload["version_id"]})
    assert payload == {"version_id": job.payload["version_id"], "priority": "deferred", "folder": FOLDER}
    embed = queue.enqueue(conn, "embed", payload)
    queue.mark_done(conn, job)
    assert queue.claim(conn, "w").id == embed
    queue.mark_done(conn, job_from(conn, embed))
    assert queue.claim(conn, "w") is None
    assert conn.execute("SELECT waiting_since FROM deferred_folders WHERE folder_id = %s",
                        (FOLDER,)).fetchone()[0] is None
    # A promoted job's follow-ons are normal.
    promoted = queue.Job(1, "extract", {"version_id": "v", "priority": "promoted", "folder": FOLDER}, 1, 5, "w")
    assert queue.follow_on(promoted, {"version_id": "v"}) == {"version_id": "v"}
    # A follow-on into a folder with no row makes one, ready at once.
    conn.execute("TRUNCATE deferred_folders")
    stray = queue.enqueue(conn, "embed", {"version_id": "x", "priority": "deferred", "folder": OTHER})
    assert queue.claim(conn, "w").id == stray


def job_from(conn, job_id):
    r = job_row(conn, job_id)
    return queue.Job(r["id"], r["kind"], r["payload"], r["attempts"], r["max_attempts"], r["locked_by"])


def test_retry_keeps_a_deferred_job_deferred(conn):
    folder(conn)
    d = deferred(conn)
    job = queue.claim(conn, "w")
    assert queue.mark_error(conn, job, RuntimeError("boom"), 0.0, 0.0) == "retry"
    assert job_row(conn, d)["payload"]["priority"] == "deferred"
    normal = add_job(conn, "extract", {"version_id": "n"})
    assert queue.claim(conn, "w").id == normal


def _plan(conn, sql, params):
    return "\n".join(r[0] for r in conn.execute("EXPLAIN " + sql, params).fetchall())


def test_claim_plans_stay_indexed_with_a_deferred_backlog(conn):
    """50,000 deferred jobs in a few folders and 20,000 normal ones: the
    ordinary claim reads jobs_ordinary_ready in order (no Sort, no walk over
    the deferred rows), the deferred claim reads jobs_low_priority."""
    folders = [str(uuid.uuid4()) for _ in range(5)]
    conn.execute("INSERT INTO jobs (kind, payload) SELECT 'extract', jsonb_build_object('version_id', gen_random_uuid(), "
                 "'priority', 'deferred', 'folder', (%s::text[])[1 + i %% 5]) FROM generate_series(1, 50000) i", (folders,))
    conn.execute("INSERT INTO jobs (kind, payload) SELECT 'extract', jsonb_build_object('version_id', gen_random_uuid()) "
                 "FROM generate_series(1, 20000)")
    conn.execute("ANALYZE jobs")
    ordinary = _plan(conn, queue.claim_sql(queue.WORKER_KINDS), queue.claim_params("p", queue.WORKER_KINDS))
    assert "Sort" not in ordinary and "jobs_ordinary_ready" in ordinary, ordinary
    low = _plan(conn, queue.DEFERRED_CLAIM, {"worker": "p", "folder": folders[0], "kinds": list(queue.WORKER_KINDS)})
    assert "Sort" not in low and "jobs_low_priority" in low, low
    running = _plan(conn, queue.DEFERRED_RUNNING, {})
    assert "jobs_low_priority" in running, running


def test_simulation_normal_wait_unaffected_and_backlog_drains(conn):
    """5,000 deferred frames in one quiet folder, two worker slots (K=1), a
    normal upload every third tick for 300 ticks; each job takes 2 ticks.
    Normal jobs never wait longer than one slot's job (they always have the
    slot K leaves free); with no normal work the backlog drains, one at a
    time."""
    folder(conn)
    conn.execute("INSERT INTO jobs (kind, payload) SELECT 'extract', jsonb_build_object('version_id', gen_random_uuid(), "
                 "'priority', 'deferred', 'folder', %s::text) FROM generate_series(1, 5000)", (FOLDER,))
    slots: list[tuple[queue.Job, int] | None] = [None, None]
    enqueued: dict[int, int] = {}
    waits: list[int] = []
    deferred_done = 0
    tick = 0
    while deferred_done < 5000:
        if tick < 300 and tick % 3 == 0:
            enqueued[add_job(conn, "extract", {"version_id": f"n{tick}"})] = tick
        for i, s in enumerate(slots):
            if s is not None and s[1] <= tick:
                queue.mark_done(conn, s[0])
                if s[0].payload.get("priority") == "deferred":
                    deferred_done += 1
                slots[i] = None
        for i, s in enumerate(slots):
            if s is None and (job := queue.claim(conn, f"w{i}", deferred_limit=1)) is not None:
                slots[i] = (job, tick + 2)
                if job.id in enqueued:
                    waits.append(tick - enqueued[job.id])
        tick += 1
        assert tick < 20000, "the backlog never drained"
    assert len(waits) == 100
    assert max(waits) <= 2, waits  # at most one job's length, as with no backlog at all
    # Once normal work stopped (tick 300), one slot drained the backlog: about
    # 2 ticks per job.
    assert tick <= 300 + 2 * 5000 + 10, tick
    print(f"simulation: normal waits max={max(waits)} mean={sum(waits) / len(waits):.2f} ticks; "
          f"5000 deferred drained by tick {tick}")


def test_backfill_leaves_unprocessed_files_alone(conn, make_file):
    """A file uploaded with processing "none" waits for someone to open it;
    the re-extract backfill doesn't process it behind their back."""
    from drive_worker import backfill

    kept = make_file("tour.mp4", b"\x00" * 100, "video/mp4")
    skipped = make_file("frame.mp4", b"\x00" * 100, "video/mp4")
    conn.execute("UPDATE versions SET processing = 'none' WHERE id = %s", (skipped.version_id,))
    assert {str(v) for v, _ in backfill.plan(conn)} == {str(kept.version_id)}


@pytest.mark.parametrize("concurrency,k,want", [(2, 1, 1), (2, 2, 1), (4, 2, 2), (1, 1, 1), (2, 0, 0), (0, 1, 1)])
def test_k_keeps_a_slot_for_normal_work(concurrency, k, want):
    from drive_worker.config import Settings

    s = Settings.__new__(Settings)  # frozen; only the two fields matter
    object.__setattr__(s, "concurrency", concurrency)
    object.__setattr__(s, "deferred_concurrency", k)
    assert s.deferred_limit() == want
