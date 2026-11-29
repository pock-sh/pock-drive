from __future__ import annotations

import hashlib
import sqlite3
import uuid
from pathlib import Path

from drive_worker import db, queue, runner
from drive_worker.config import Settings
from drive_worker.jobs import Context
from drive_worker.storage import Storage

SCHEMA_SQL = Path(__file__).resolve().parents[2] / "api" / "migrations" / "sqlite" / "schema.sql"


def _init_db(path: Path) -> None:
    raw = sqlite3.connect(str(path))
    raw.executescript(SCHEMA_SQL.read_text())
    raw.commit()
    raw.close()


def test_settings_from_env_defaults_to_sqlite_and_disk(monkeypatch, tmp_path: Path):
    for k in (
        "DRIVE_DB",
        "DRIVE_DATABASE_URL",
        "DRIVE_STORAGE",
        "DRIVE_S3_ENDPOINT",
        "DRIVE_S3_BUCKET",
        "DRIVE_S3_ACCESS_KEY",
        "DRIVE_S3_SECRET_KEY",
    ):
        monkeypatch.delenv(k, raising=False)
    monkeypatch.setenv("DRIVE_DATA_DIR", str(tmp_path))

    s = Settings.from_env()
    assert s.db_driver == "sqlite"
    assert s.storage == "disk"
    assert s.database_url == f"file:{tmp_path / 'pock-drive.db'}"


def test_sqlite_worker_claims_and_runs_checksum_job(tmp_path: Path):
    db_path = tmp_path / "pock-drive.db"
    _init_db(db_path)

    settings = Settings(
        db_driver="sqlite",
        database_url=f"file:{db_path}",
        storage="disk",
        data_dir=str(tmp_path),
        worker_id="test-worker-1",
    )
    storage = Storage(settings)
    content = b"pock-drive sqlite worker checksum payload\n"
    expected_sha = hashlib.sha256(content).hexdigest()

    user_id = uuid.uuid4()
    node_id = uuid.uuid4()
    version_id = uuid.uuid4()
    obj_key = f"objects/{version_id}/blob.bin"
    storage.put_bytes(obj_key, content, "application/octet-stream")

    with db.connect(settings) as conn:
        assert conn.is_sqlite is True
        conn.execute(
            "INSERT INTO users (id, subject, email, name, username, base_role) VALUES (%s, %s, %s, %s, %s, %s)",
            (user_id, "local:1", "w@pock.local", "Worker", "worker", "admin"),
        )
        conn.execute(
            "INSERT INTO nodes (id, kind, name, created_by) VALUES (%s, 'file', 'blob.bin', %s)",
            (node_id, user_id),
        )
        conn.execute(
            """INSERT INTO versions
               (id, node_id, number, status, object_key, size, mime, claimed_sha256, checksum_state, created_by)
               VALUES (%s, %s, 1, 'ready', %s, %s, 'application/octet-stream', %s, 'claimed', %s)""",
            (version_id, node_id, obj_key, len(content), expected_sha, user_id),
        )
        conn.execute(
            "UPDATE nodes SET current_version_id = %s WHERE id = %s",
            (version_id, node_id),
        )

        job_id = queue.enqueue(conn, "checksum", {"version_id": str(version_id), "node_id": str(node_id)})
        assert job_id is not None

        depth = queue.queue_depth(conn)
        assert depth.get("checksum") == 1

        job = queue.claim(conn, settings.worker_id, ("checksum", "extract"))
        assert job is not None
        assert job.id == job_id
        assert job.kind == "checksum"

        ctx = Context(settings=settings, storage=storage)
        outcome = runner.process(conn, job, ctx)
        assert outcome == "done"

        row = conn.execute(
            "SELECT sha256, checksum_state FROM versions WHERE id = %s",
            (version_id,),
        ).fetchone()
        assert row[0] == expected_sha and row[1] in ("verified", "matched")

        status = conn.execute("SELECT status FROM jobs WHERE id = %s", (job_id,)).fetchone()[0]
        assert status == "done"

        # Queue is now empty and reap_stale returns 0 cleanly
        assert queue.claim(conn, settings.worker_id, ("checksum",)) is None
        assert queue.reap_stale(conn, 60, ("checksum",)) == 0
