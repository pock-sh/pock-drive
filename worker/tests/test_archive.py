"""Archive tiers: the worker never fetches a deep-archived original that is not restored."""

from __future__ import annotations

import pytest

from conftest import add_job
from drive_worker import backfill, queue
from drive_worker.jobs import gather, load_version, skip_reason
from drive_worker.runner import HANDLERS


def mark(conn, version_id, tier, restore_status=None, expires=None, watch_class=None):
    """A tier row. expires is an SQL interval from now for restore_expires_at
    ('1 day', '-1 minute'); watch_class makes it a watch row (the API untagged
    it) that storage last saw in that class."""
    key = conn.execute("SELECT object_key FROM versions WHERE id = %s", (version_id,)).fetchone()[0]
    conn.execute(
        "INSERT INTO object_tiers (object_key, tier, reason, restore_status, restore_expires_at, "
        " release_after, confirmed_class, confirmed_at) "
        "VALUES (%s, %s, 'manual', %s, now() + %s::interval, "
        " CASE WHEN %s::text IS NULL THEN NULL ELSE now() + interval '48 hours' END, %s, now())",
        (key, tier, restore_status, expires, watch_class, watch_class),
    )


def count(conn, table, version_id):
    return conn.execute(f"SELECT count(*) FROM {table} WHERE version_id = %s", (version_id,)).fetchone()[0]


def test_load_version_reports_tier(conn, make_file):
    plain = make_file("a.txt", b"plain", "text/plain")
    arch = make_file("b.txt", b"arch", "text/plain")
    deep = make_file("c.txt", b"deep", "text/plain")
    mark(conn, arch.version_id, "archive")
    mark(conn, deep.version_id, "deep", "requested")
    row = load_version(conn, plain.version_id)
    assert row["tier"] is None and row["restore_status"] is None
    assert load_version(conn, arch.version_id)["tier"] == "archive"
    row = load_version(conn, deep.version_id)
    assert (row["tier"], row["restore_status"]) == ("deep", "requested")
    assert skip_reason(row) == "archived"
    assert skip_reason(load_version(conn, arch.version_id)) is None


@pytest.mark.parametrize("kind", ["extract", "pages", "embed", "media", "transcribe"])
def test_deep_is_skipped_by_every_job(conn, ctx, make_file, storage, monkeypatch, kind):
    f = make_file("deep.txt", b"hello deep archive", "text/plain")
    # What earlier jobs left must survive a skipped job untouched.
    conn.execute(
        "INSERT INTO chunks (node_id, version_id, ordinal, modality, locator, content) "
        "VALUES (%s, %s, 0, 'text', '{}', 'kept text')",
        (f.node_id, f.version_id),
    )
    conn.execute(
        "INSERT INTO derivatives (version_id, kind, object_key, mime, size) "
        "VALUES (%s, 'thumbnail', %s, 'image/webp', 10)",
        (f.version_id, f"derived/{f.version_id}/t.webp"),
    )
    events = conn.execute("SELECT count(*) FROM events WHERE node_id = %s", (f.node_id,)).fetchone()[0]
    mark(conn, f.version_id, "deep")
    touched = []
    # On the class: an instance attribute left behind by undo would shadow
    # later tests' class-level patches of the session-wide storage.
    for name in ("fetch", "get_bytes", "presign_get"):
        monkeypatch.setattr(type(storage), name, lambda *a, _n=name, **k: touched.append(_n))
    jid = add_job(conn, kind, {"version_id": str(f.version_id), "first": 1, "last": 1})
    job = queue.claim(conn, "pytest", (kind,))
    assert job is not None and job.id == jid
    assert HANDLERS[kind](conn, job, ctx) == "skipped"
    assert touched == []
    assert conn.execute(
        "SELECT content FROM chunks WHERE version_id = %s", (f.version_id,)
    ).fetchall() == [("kept text",)]
    assert conn.execute(
        "SELECT kind FROM derivatives WHERE version_id = %s", (f.version_id,)
    ).fetchall() == [("thumbnail",)]
    assert conn.execute("SELECT count(*) FROM events WHERE node_id = %s", (f.node_id,)).fetchone()[0] == events


def test_expired_restore_is_skipped(conn, ctx, make_file, storage, monkeypatch):
    """A restore window that ran out blocks, even before the API clears the row."""
    f = make_file("expired.txt", b"restored once, not any more", "text/plain")
    mark(conn, f.version_id, "deep", "ready", "-1 minute")
    assert skip_reason(load_version(conn, f.version_id)) == "archived"
    touched = []
    for name in ("fetch", "get_bytes", "presign_get"):
        monkeypatch.setattr(type(storage), name, lambda *a, _n=name, **k: touched.append(_n))
    assert _extract(conn, ctx, f) == "skipped"
    assert touched == []
    assert count(conn, "chunks", f.version_id) == 0
    no_expiry = make_file("noexpiry.txt", b"ready without an expiry", "text/plain")
    mark(conn, no_expiry.version_id, "deep", "ready")
    assert skip_reason(load_version(conn, no_expiry.version_id)) == "archived"


def test_watch_row_follows_reported_class(conn, make_file):
    """A row the API untagged (release_after) blocks only if storage last saw it deep."""
    standard = make_file("watch-std.txt", b"readable", "text/plain")
    moved = make_file("watch-deep.txt", b"moved anyway", "text/plain")
    mark(conn, standard.version_id, "deep", watch_class="STANDARD")
    mark(conn, moved.version_id, "archive", watch_class="DEEP_ARCHIVE")
    assert skip_reason(load_version(conn, standard.version_id)) is None
    assert skip_reason(load_version(conn, moved.version_id)) == "archived"


def _has_table(conn, name):
    return conn.execute("SELECT to_regclass(%s)", (name,)).fetchone()[0] is not None


def _extract(conn, ctx, f):
    from drive_worker.jobs import extract as extract_job

    add_job(conn, "extract", {"version_id": str(f.version_id)})
    job = queue.claim(conn, "pytest", ("extract",))
    return extract_job.run(conn, job, ctx)


def test_archive_tier_is_indexed_as_usual(conn, ctx, make_file):
    f = make_file("arch.txt", b"archived but readable text", "text/plain")
    mark(conn, f.version_id, "archive")
    assert _extract(conn, ctx, f) != "skipped"
    assert count(conn, "chunks", f.version_id) > 0


def test_restored_deep_is_indexed(conn, ctx, make_file):
    f = make_file("restored.txt", b"restored and readable text", "text/plain")
    mark(conn, f.version_id, "deep", "ready", "1 day")
    assert _extract(conn, ctx, f) != "skipped"
    assert count(conn, "chunks", f.version_id) > 0


def test_backfill_leaves_deep_alone(conn, make_file):
    deep = make_file("deep.mp4", b"\x00" * 100, "video/mp4")
    other = make_file("other.mp4", b"\x00" * 100, "video/mp4")
    restored = make_file("back.mp4", b"\x00" * 100, "video/mp4")
    expired = make_file("gone.mp4", b"\x00" * 100, "video/mp4")
    watched = make_file("watched.mp4", b"\x00" * 100, "video/mp4")
    mark(conn, deep.version_id, "deep", "requested")
    mark(conn, restored.version_id, "deep", "ready", "1 day")
    mark(conn, expired.version_id, "deep", "ready", "-1 minute")
    mark(conn, watched.version_id, "deep", watch_class="STANDARD")
    planned = {str(v) for v, _ in backfill.plan(conn)}
    assert str(deep.version_id) not in planned
    assert str(expired.version_id) not in planned
    assert {str(other.version_id), str(restored.version_id), str(watched.version_id)} <= planned


def test_gather_treats_deep_dependency_as_missing(conn, make_file):
    deep = make_file("deep_layer.usda", b"#usda 1.0\n", "")
    arch = make_file("arch_layer.usda", b"#usda 1.0\n", "")
    expired = make_file("expired_layer.usda", b"#usda 1.0\n", "")
    mark(conn, deep.version_id, "deep")
    mark(conn, arch.version_id, "archive")
    mark(conn, expired.version_id, "deep", "ready", "-1 minute")
    root = conn.execute("SELECT id FROM nodes WHERE parent_id IS NULL").fetchone()[0]
    assert gather._find(conn, root, "deep_layer.usda") is None
    assert gather._find(conn, root, "expired_layer.usda") is None
    hit = gather._find(conn, root, "arch_layer.usda")
    assert hit is not None and hit[0] == arch.object_key
