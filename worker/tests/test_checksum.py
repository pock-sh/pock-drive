"""The ``checksum`` job: a SHA-256 a client sent with a large (multipart)
upload is settled promptly, ahead of the indexing queue, even for a file in
the trash, exactly once."""

from __future__ import annotations

import hashlib

import pytest

from conftest import add_job, run_next
from drive_worker import queue

DATA = b"arc reactor schematics, part one of many"


def _claim(conn, f, matches=True):
    claim = hashlib.sha256(DATA if matches else b"other bytes").hexdigest()
    conn.execute(
        "UPDATE versions SET claimed_sha256 = %s, checksum_state = 'claimed' WHERE id = %s", (claim, f.version_id)
    )
    return add_job(conn, "checksum", {"version_id": str(f.version_id)})


def _settled(conn, f):
    return conn.execute("SELECT sha256, checksum_state FROM versions WHERE id = %s", (f.version_id,)).fetchone()


def _events(conn):
    return conn.execute(
        "SELECT type, routine, node_id, data FROM events WHERE type LIKE 'file.checksum_%%' ORDER BY seq"
    ).fetchall()


@pytest.mark.parametrize("matches", [True, False])
def test_checksum_job_settles_a_claim(conn, ctx, make_file, matches):
    f = make_file("hull.bin", DATA, "application/octet-stream")
    _claim(conn, f, matches)
    outcome, job = run_next(conn, ctx, kinds=("checksum",))
    assert (outcome, job.kind) == ("done", "checksum")
    sha, state = _settled(conn, f)
    assert sha == hashlib.sha256(DATA).hexdigest()  # the bytes' own, never the claim
    assert state == ("verified" if matches else "mismatch")
    assert _events(conn) == [
        ("file.checksum_verified" if matches else "file.checksum_mismatch", matches, f.node_id,
         {"version_id": str(f.version_id)})
    ]


def test_a_retried_checksum_job_settles_once(conn, ctx, make_file):
    f = make_file("hull.bin", DATA, "application/octet-stream")
    _claim(conn, f)
    run_next(conn, ctx, kinds=("checksum",))
    add_job(conn, "checksum", {"version_id": str(f.version_id)})
    outcome, _ = run_next(conn, ctx, kinds=("checksum",))
    assert outcome == "skipped"
    assert len(_events(conn)) == 1


def test_checksum_job_settles_a_file_already_in_the_trash(conn, ctx, make_file):
    """Extract skips a trashed file; the claim must not stay 'claimed'."""
    f = make_file("hull.bin", DATA, "application/octet-stream", trashed=True)
    _claim(conn, f)
    assert run_next(conn, ctx, kinds=("checksum",))[0] == "done"
    assert _settled(conn, f)[1] == "verified"


def test_checksum_job_with_the_wrong_size_is_a_mismatch(conn, ctx, make_file):
    f = make_file("hull.bin", DATA, "application/octet-stream")
    conn.execute("UPDATE versions SET size = size + 1 WHERE id = %s", (f.version_id,))
    _claim(conn, f)
    run_next(conn, ctx, kinds=("checksum",))
    assert _settled(conn, f)[1] == "mismatch"


def test_checksum_jobs_are_claimed_before_the_indexing_queue(conn, make_file):
    for i in range(50):
        add_job(conn, "extract", {"version_id": f"00000000-0000-0000-0000-{i:012d}"})
    f = make_file("hull.bin", DATA, "application/octet-stream")
    jid = _claim(conn, f)
    job = queue.claim(conn, "w", queue.WORKER_KINDS)
    assert (job.id, job.kind) == (jid, "checksum")
    assert queue.claim(conn, "w", queue.WORKER_KINDS).kind == "extract"


def test_checksum_claim_reads_its_index_with_a_long_queue(conn):
    """The extra probe each claim makes must not walk the ordinary queue."""
    conn.execute("INSERT INTO jobs (kind, payload) SELECT CASE WHEN i % 2 = 0 THEN 'extract' ELSE 'embed' END, "
                 "jsonb_build_object('version_id', gen_random_uuid()) FROM generate_series(1, 200000) i")
    conn.execute("INSERT INTO jobs (kind, payload) SELECT 'checksum', jsonb_build_object('version_id', gen_random_uuid()) "
                 "FROM generate_series(1, 20)")
    conn.execute("ANALYZE jobs")
    plan = "\n".join(r[0] for r in conn.execute(
        "EXPLAIN " + queue.PRIORITY_CLAIM, queue.claim_params("plan", ("checksum",))).fetchall())
    assert "jobs_ready" in plan and "Sort" not in plan, plan
