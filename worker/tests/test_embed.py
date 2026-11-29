"""embed job against the stub embedder."""

from __future__ import annotations

import base64
import io

from PIL import Image

import fixtures as fx
from conftest import STUB_KEY, add_job, job_row, run_next
from drive_worker.uuid7 import uuid7


def extract_then_embed(conn, ctx, f):
    add_job(conn, "extract", {"version_id": str(f.version_id)})
    assert run_next(conn, ctx, ("extract",))[0] == "done"
    outcome, job = run_next(conn, ctx, ("embed",))
    return outcome, job


def vectors(conn, version_id):
    return conn.execute(
        "SELECT modality, vector_dims(embedding), vector_norm(embedding), model_version "
        "FROM chunks WHERE version_id = %s ORDER BY ordinal",
        (version_id,),
    ).fetchall()


def test_embed_writes_normalized_768d_vectors(conn, ctx, make_file, stub):
    f = make_file("spec.txt", (fx.TIMBER * 150).encode(), "text/plain")
    outcome, job = extract_then_embed(conn, ctx, f)
    assert outcome == "done" and job_row(conn, job.id)["status"] == "done"
    rows = vectors(conn, f.version_id)
    assert len(rows) > 16  # needed more than one batch
    for modality, dims, norm, model in rows:
        assert modality == "text" and dims == 768 and abs(norm - 1.0) < 1e-5 and model == "test-model"
    # Batched, authenticated, with the EmbeddingGemma document prompt.
    assert len(stub.requests) == -(-len(rows) // 16)
    assert all(len(r["input"]) <= 16 for r in stub.requests)
    assert set(stub.auth) == {f"Bearer {STUB_KEY}"}
    assert stub.requests[0]["input"][0].startswith("title: spec.txt | text: Timber cladding")


def test_embed_event(conn, ctx, make_file, stub):
    f = make_file("spec.txt", fx.TIMBER.encode(), "text/plain")
    extract_then_embed(conn, ctx, f)
    rows = conn.execute("SELECT type, routine, data FROM events ORDER BY seq").fetchall()
    assert [r[2]["stage"] for r in rows] == ["extracted", "embedded"]
    t, routine, data = rows[1]
    assert t == "file.indexed" and routine is True
    assert data["version_id"] == str(f.version_id) and data["chunks"] == 1 and data["embedded"] == 1


def test_image_chunks_use_multimodal_input(conn, ctx, make_file, stub):
    f = make_file("site.webp", fx.image_bytes("WEBP", size=(2000, 1500)), "image/webp")
    outcome, _ = extract_then_embed(conn, ctx, f)
    assert outcome == "done"
    [(modality, dims, norm, _)] = vectors(conn, f.version_id)
    assert modality == "image" and dims == 768 and abs(norm - 1) < 1e-5
    [req] = stub.requests
    [item] = req["input"]
    [part] = item["content"]  # image only, no text prefix
    assert part["type"] == "image_url"
    url = part["image_url"]["url"]
    assert url.startswith("data:image/jpeg;base64,")
    im = Image.open(io.BytesIO(base64.b64decode(url.split(",", 1)[1])))
    assert im.format == "JPEG" and max(im.size) == 896


def test_embedder_down_defers_without_using_attempts(conn, ctx, make_file, stub):
    stub.mode = "down"
    f = make_file("spec.txt", fx.TIMBER.encode(), "text/plain")
    outcome, job = extract_then_embed(conn, ctx, f)
    row = job_row(conn, job.id)
    assert outcome == "deferred" and row["status"] == "queued" and row["attempts"] == 0
    assert "503" in row["last_error"]
    assert conn.execute("SELECT count(embedding) FROM chunks").fetchone()[0] == 0


def test_embedder_unreachable_defers(conn, ctx, make_file, settings):
    from drive_worker.embedder import Embedder

    ctx.make_embedder = lambda: Embedder("http://127.0.0.1:9", "", timeout=2)
    f = make_file("spec.txt", fx.TIMBER.encode(), "text/plain")
    outcome, job = extract_then_embed(conn, ctx, f)
    assert outcome == "deferred"
    assert "ConnectError" in job_row(conn, job.id)["last_error"]


def test_rejected_input_is_skipped_rest_written(conn, ctx, make_file, stub):
    text = fx.TIMBER * 3 + " POISON " + fx.PLUMBING * 30
    f = make_file("mixed.txt", text.encode(), "text/plain")
    stub.mode = "reject_word:POISON"
    outcome, _ = extract_then_embed(conn, ctx, f)
    assert outcome == "done"
    total, embedded = conn.execute(
        "SELECT count(*), count(embedding) FROM chunks WHERE version_id = %s", (f.version_id,)
    ).fetchone()
    poisoned = conn.execute(
        "SELECT count(*) FROM chunks WHERE version_id = %s AND content LIKE '%%POISON%%'", (f.version_id,)
    ).fetchone()[0]
    assert poisoned >= 1 and embedded == total - poisoned


def test_rejected_image_falls_back_to_its_name(conn, ctx, make_file, stub):
    stub.mode = "reject_images"
    f = make_file("site.png", fx.image_bytes("PNG"), "image/png")
    outcome, _ = extract_then_embed(conn, ctx, f)
    assert outcome == "done"
    [(modality, dims, _, _)] = vectors(conn, f.version_id)
    assert modality == "image" and dims == 768
    assert stub.requests[-1]["input"] == ["title: site.png | text: site.png"]


def test_embed_rerun_is_idempotent(conn, ctx, make_file, stub):
    f = make_file("spec.txt", (fx.TIMBER * 10).encode(), "text/plain")
    extract_then_embed(conn, ctx, f)
    before = conn.execute("SELECT id, embedding::text FROM chunks ORDER BY id").fetchall()
    n_requests = len(stub.requests)
    add_job(conn, "embed", {"version_id": str(f.version_id)})
    assert run_next(conn, ctx, ("embed",))[0] == "done"
    assert len(stub.requests) == n_requests  # nothing left to embed
    assert conn.execute("SELECT id, embedding::text FROM chunks ORDER BY id").fetchall() == before


def test_embed_skips_missing_version(conn, ctx, stub):
    jid = add_job(conn, "embed", {"version_id": str(uuid7())})
    assert run_next(conn, ctx, ("embed",))[0] == "skipped"
    assert job_row(conn, jid)["status"] == "done"
