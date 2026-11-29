"""Fixtures: a throwaway Postgres database with the API's migrations, the
local RustFS bucket, and a stub embedder speaking llama.cpp's /v1/embeddings."""

from __future__ import annotations

import dataclasses
import hashlib
import json
import math
import os
import re
import shutil
import subprocess
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlparse, urlunparse

import psycopg
import psycopg.rows
import pytest
from psycopg.types.json import Jsonb

from drive_worker import queue
from drive_worker.config import Settings
from drive_worker.jobs import Context
from drive_worker.embedder import Embedder
from drive_worker.storage import Storage
from drive_worker.uuid7 import uuid7

DRIVE_ROOT = Path(__file__).resolve().parents[2]
MIGRATIONS = DRIVE_ROOT / "api" / "migrations"
STUB_KEY = "stub-key"

# The transform tests drive the real tools (ImageMagick 7, ffmpeg, rosetta).
# Without them they skip; CI runs the suite inside the worker image with
# DRIVE_TEST_REQUIRE_TOOLS=1, where a missing tool stops the run instead.
REQUIRE_TOOLS = os.environ.get("DRIVE_TEST_REQUIRE_TOOLS") == "1"
ROSETTA_WASM = os.environ.get("DRIVE_TEST_ROSETTA_WASM") or "/opt/rosetta/rosetta_component.wasm"


def have(tool: str) -> bool:
    if tool == "rosetta":
        return os.path.isfile(ROSETTA_WASM)
    if not shutil.which(tool):
        return False
    if tool == "magick":
        out = subprocess.run(["magick", "-version"], capture_output=True, text=True).stdout
        return "ImageMagick 7." in out
    return True


def needs(*tools: str):
    """Skip the marked tests (or module, as pytestmark) without these tools."""
    missing = [t for t in tools if not have(t)]
    return pytest.mark.skipif(bool(missing) and not REQUIRE_TOOLS,
                              reason=f"needs {', '.join(missing)} (CI runs these in the worker image)")


def pytest_sessionstart(session):
    if REQUIRE_TOOLS:
        missing = [t for t in ("magick", "ffmpeg", "ffprobe", "rosetta") if not have(t)]
        if missing:
            raise pytest.UsageError(f"DRIVE_TEST_REQUIRE_TOOLS=1 but missing: {', '.join(missing)}")


def _load_env() -> None:
    """Pick up scripts/env.sh when the caller didn't source it."""
    if os.environ.get("DRIVE_DATABASE_URL") and os.environ.get("DRIVE_S3_ENDPOINT"):
        return
    out = subprocess.run(
        ["bash", "-c", f'source "{DRIVE_ROOT}/scripts/env.sh" >/dev/null && env -0'],
        check=True,
        capture_output=True,
    ).stdout
    for entry in out.split(b"\0"):
        if b"=" in entry:
            k, v = entry.decode().split("=", 1)
            if k.startswith("DRIVE_") and k not in os.environ:
                os.environ[k] = v


_load_env()


def _with_db(url: str, dbname: str) -> str:
    p = urlparse(url)
    return urlunparse(p._replace(path="/" + dbname))


# --- database -----------------------------------------------------------------


@pytest.fixture(scope="session")
def db_url() -> str:
    base = os.environ["DRIVE_DATABASE_URL"]
    name = f"drive_worker_test_{uuid.uuid4().hex[:10]}"
    admin_url = _with_db(base, "postgres")
    with psycopg.connect(admin_url, autocommit=True) as admin:
        admin.execute(f'CREATE DATABASE "{name}"')
    url = _with_db(base, name)
    try:
        with psycopg.connect(url, autocommit=True) as conn:
            for path in sorted(MIGRATIONS.glob("*.sql")):
                conn.execute(path.read_text())
            # The API owns migration 0028. The standalone Stage 2 worker branch
            # can run its suite before the corresponding Go migration lands.
            conn.execute("ALTER TABLE transform_step_runs ADD COLUMN IF NOT EXISTS percent integer "
                         "CHECK (percent BETWEEN 0 AND 100)")
        yield url
    finally:
        with psycopg.connect(admin_url, autocommit=True) as admin:
            admin.execute(f'DROP DATABASE IF EXISTS "{name}" WITH (FORCE)')


TABLES = ["chunks", "derivatives", "events", "jobs", "versions", "nodes"]
# Not reached by the cascade from TABLES. Registration and failure state:
# a row one test leaves (say a rosetta-material registration, or another
# worker's) would change what the next test registers or plans.
TRANSFORM_STATE = ["transform_providers", "transform_workers", "transform_failures", "transform_eager_backoff"]


def _reset_transform_state(c):
    from drive_worker.transforms import manifest

    c.execute("TRUNCATE " + ", ".join(TRANSFORM_STATE) + " CASCADE")
    manifest._claimed.clear()
    manifest._conflicts.clear()


@pytest.fixture
def conn(db_url):
    with psycopg.connect(db_url, autocommit=True) as c:
        c.execute("UPDATE nodes SET current_version_id = NULL")
        c.execute("TRUNCATE " + ", ".join(TABLES) + " RESTART IDENTITY CASCADE")
        _reset_transform_state(c)
        yield c
        # Leave the tables as the test found them.
        _reset_transform_state(c)


# --- stub embedder ------------------------------------------------------------


def fake_vector(text: str, dims: int = 768) -> list[float]:
    """Deterministic bag-of-words vector (unnormalized on purpose: the worker
    must normalize)."""
    vec = [0.0] * dims
    for word in re.findall(r"[a-z0-9]+", text.lower()):
        h = int.from_bytes(hashlib.sha256(word.encode()).digest()[:8], "big")
        vec[h % dims] += 1.0 if (h >> 63) else -1.0
    if not any(vec):
        vec[0] = 1.0
    return [x * 3.0 for x in vec]


class StubEmbedder:
    def __init__(self):
        self.requests: list[dict] = []
        self.auth: list[str | None] = []
        self.mode = "ok"  # ok | down | reject_images | reject_word:<w>
        self.lock = threading.Lock()
        stub = self

        class H(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_POST(self):
                length = int(self.headers.get("Content-Length", 0))
                body = json.loads(self.rfile.read(length))
                with stub.lock:
                    stub.requests.append(body)
                    stub.auth.append(self.headers.get("Authorization"))
                if self.path != "/v1/embeddings":
                    return self._send(404, {"error": "not found"})
                if stub.mode == "down":
                    return self._send(503, {"error": {"message": "Loading model"}})
                data = []
                for i, item in enumerate(body["input"]):
                    if isinstance(item, str):
                        if stub.mode.startswith("reject_word:") and stub.mode.split(":", 1)[1] in item:
                            return self._send(400, {"error": {"message": "input is too large"}})
                        vec = fake_vector(item)
                    else:
                        parts = item["content"]
                        if stub.mode == "reject_images" and any(p["type"] == "image_url" for p in parts):
                            return self._send(400, {"error": {"message": "failed to load image"}})
                        vec = fake_vector("image " + str(len(parts)))
                    data.append({"object": "embedding", "index": i, "embedding": vec})
                self._send(200, {"object": "list", "model": "stub", "data": data})

            def _send(self, code, obj):
                raw = json.dumps(obj).encode()
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), H)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def reset(self):
        self.requests.clear()
        self.auth.clear()
        self.mode = "ok"

    def close(self):
        self.server.shutdown()


@pytest.fixture(scope="session")
def _stub():
    s = StubEmbedder()
    yield s
    s.close()


@pytest.fixture
def stub(_stub):
    _stub.reset()
    return _stub


# --- settings, storage, context -----------------------------------------------


@pytest.fixture(scope="session")
def base_settings(db_url, _stub) -> Settings:
    env = Settings.from_env()
    return dataclasses.replace(
        env,
        database_url=db_url,
        embed_url=_stub.url,
        embed_key=STUB_KEY,
        embed_model="test-model",
        embed_unavailable_retry=30.0,
        transcribe_url="",  # tests that transcribe point this at their own stub
        transcribe_key="",
        inline_concurrency=2,  # production turns these on per Deployment
        transform_concurrency=2,
        poll_interval=30.0,  # long, so tests prove LISTEN/NOTIFY wakes workers
        queue_sample_interval=1.0,
        metrics_port=None,
        worker_id="pytest",
    )


@pytest.fixture
def settings(base_settings) -> Settings:
    return base_settings


@pytest.fixture(scope="session")
def storage(base_settings):
    st = Storage(base_settings)
    st.ensure_bucket()
    yield st
    # Remove what the tests wrote.
    for prefix in ("test-worker/", "derived/"):
        try:
            for obj in st.client.list_objects(st.bucket, prefix=prefix, recursive=True):
                if prefix == "derived/" and not obj.object_name.split("/")[1] in _TEST_VERSIONS:
                    continue
                st.client.remove_object(st.bucket, obj.object_name)
        except Exception:
            pass


_TEST_VERSIONS: set[str] = set()


@pytest.fixture(scope="session")
def transforms_storage(base_settings):
    """The transform tests' bucket (test_transforms.storage), isolated from
    the dev drive. One per session: transform_results rows outlive a test, so
    a bucket made per module would lose objects they point to when tests from
    different modules interleave."""
    store = Storage(dataclasses.replace(base_settings, s3_bucket=f"test-transforms-{uuid.uuid4().hex}"))
    store.ensure_bucket()
    try:
        yield store
    finally:
        for obj in store.client.list_objects(store.bucket, recursive=True):
            store.client.remove_object(store.bucket, obj.object_name)
        store.client.remove_bucket(store.bucket)


@pytest.fixture
def ctx(settings, storage):
    def make():
        return Embedder(settings.embed_url, settings.embed_key, timeout=10, dims=settings.embed_dims)

    return Context(settings=settings, storage=storage, make_embedder=make)


# --- data helpers ---------------------------------------------------------------


@dataclasses.dataclass
class File:
    node_id: uuid.UUID
    version_id: uuid.UUID
    object_key: str
    name: str
    data: bytes


@pytest.fixture
def make_file(conn, storage):
    def make(name: str, data: bytes, mime: str = "", status: str = "ready", trashed: bool = False) -> File:
        root = conn.execute("SELECT id FROM nodes WHERE parent_id IS NULL").fetchone()
        if root is None:
            root_id = uuid7()
            conn.execute("INSERT INTO nodes (id, parent_id, kind, name) VALUES (%s, NULL, 'folder', '')", (root_id,))
        else:
            root_id = root[0]
        node_id, version_id = uuid7(), uuid7()
        key = f"test-worker/{version_id}"
        _TEST_VERSIONS.add(str(version_id))
        storage.put_bytes(key, data, mime or "application/octet-stream")
        with conn.transaction():
            conn.execute(
                "INSERT INTO nodes (id, parent_id, kind, name, size, mime, trashed_at) "
                "VALUES (%s, %s, 'file', %s, %s, %s, CASE WHEN %s THEN now() END)",
                (node_id, root_id, name, len(data), mime, trashed),
            )
            conn.execute(
                "INSERT INTO versions (id, node_id, number, object_key, size, mime, status, ready_at) "
                "VALUES (%s, %s, 1, %s, %s, %s, %s, CASE WHEN %s = 'ready' THEN now() END)",
                (version_id, node_id, key, len(data), mime, status, status),
            )
            conn.execute("UPDATE nodes SET current_version_id = %s WHERE id = %s", (version_id, node_id))
        return File(node_id, version_id, key, name, data)

    return make


def add_job(conn, kind: str, payload: dict, **cols) -> int:
    names = ["kind", "payload"] + list(cols)
    values = [kind, Jsonb(payload)] + list(cols.values())
    placeholders = ", ".join(["%s"] * len(values))
    return conn.execute(
        f"INSERT INTO jobs ({', '.join(names)}) VALUES ({placeholders}) RETURNING id", values
    ).fetchone()[0]


def cosine(a, b) -> float:
    return sum(x * y for x, y in zip(a, b)) / (math.sqrt(sum(x * x for x in a)) * math.sqrt(sum(y * y for y in b)))


def run_next(conn, ctx, kinds=("extract", "embed")):
    """Claim the next job and process it as the runner would."""
    from drive_worker.runner import process

    job = queue.claim(conn, "pytest", kinds)
    assert job is not None, "expected a queued job"
    return process(conn, job, ctx), job


def job_row(conn, job_id: int) -> dict:
    with conn.cursor(row_factory=psycopg.rows.dict_row) as cur:
        cur.execute("SELECT * FROM jobs WHERE id = %s", (job_id,))
        return cur.fetchone()
