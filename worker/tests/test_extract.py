"""extract job: every supported format, thumbnails, sha256, events, idempotency."""

from __future__ import annotations

import hashlib
import io
import json
import os
import zlib

import pytest
from PIL import Image

import fixtures as fx
from conftest import add_job, job_row, run_next
from drive_worker.extract import classify, split_passages


def chunks_of(conn, version_id):
    return conn.execute(
        "SELECT ordinal, modality, locator, content FROM chunks WHERE version_id = %s ORDER BY ordinal",
        (version_id,),
    ).fetchall()


def extract(conn, ctx, f):
    jid = add_job(conn, "extract", {"version_id": str(f.version_id)})
    outcome, _ = run_next(conn, ctx, ("extract",))
    assert job_row(conn, jid)["status"] == "done"
    return outcome


# --- unit: splitting / classification -----------------------------------------


def test_split_passages_overlap_and_offsets():
    text = " ".join(f"word{i}" for i in range(1000))  # ~6.9k chars
    parts = split_passages(text, 1200, 150)
    assert len(parts) >= 6
    for start, passage in parts:
        assert len(passage) <= 1200
        assert text[start:].startswith(passage)  # offsets point at the passage
    for (s1, p1), (s2, _) in zip(parts, parts[1:]):
        overlap = s1 + len(p1) - s2
        assert 50 <= overlap <= 200


@pytest.mark.parametrize(
    "name,mime,kind",
    [
        ("a.txt", "", "text"), ("README", "", "text"), ("x.py", "", "text"), ("d.csv", "text/csv", "text"),
        ("c.json", "application/json", "text"), ("p.pdf", "", "pdf"), ("p.bin", "application/pdf", "pdf"),
        ("w.docx", "", "docx"), ("s.xlsx", "", "xlsx"), ("k.pptx", "", "pptx"), ("i.HEIC", "", "image"),
        ("v.mp4", "video/mp4", "media"), ("a.mp3", "", "media"), ("z.zip", "", "other"), ("blob", "", "sniff"),
    ],
)
def test_classify(name, mime, kind):
    assert classify(name, mime) == kind


# --- formats ------------------------------------------------------------------


def test_plain_text_passages(conn, ctx, make_file):
    body = (fx.TIMBER * 30).encode()
    f = make_file("spec.md", body, "text/markdown")
    extract(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    assert len(rows) >= 3
    assert all(r[1] == "text" for r in rows)
    assert rows[0][2] == {"char": 0}
    assert all("char" in r[2] for r in rows)
    assert "spotted gum" in rows[0][3]


@pytest.mark.parametrize(
    "name,mime,data,needle",
    [
        ("data.csv", "text/csv", b"id,material\n1,spotted gum\n2,blackbutt\n", "blackbutt"),
        ("cfg.json", "application/json", json.dumps({"cladding": "spotted gum"}).encode(), "cladding"),
        ("main.go", "", b"package main\n\nfunc CladdingArea() float64 { return 42 }\n", "CladdingArea"),
        ("NOTES-final", "application/octet-stream", b"plain words inside an unknown file\n", "unknown"),
    ],
)
def test_text_like_formats(conn, ctx, make_file, name, mime, data, needle):
    f = make_file(name, data, mime)
    extract(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    assert rows and needle in rows[0][3]


def test_pdf_pages_and_thumbnail(conn, ctx, make_file, storage):
    long_page = fx.PLUMBING * 25  # forces a split within page 2
    f = make_file("plans.pdf", fx.pdf_bytes([fx.TIMBER, long_page]), "application/pdf")
    extract(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    pages = [r[2]["page"] for r in rows]
    assert pages[0] == 1 and rows[0][2] == {"page": 1}
    assert pages.count(2) >= 2 and all("char" in r[2] for r in rows if r[2]["page"] == 2)
    assert "spotted gum" in rows[0][3] and "Copper" in rows[1][3]

    deriv = conn.execute(
        "SELECT kind, object_key, mime, size FROM derivatives WHERE version_id = %s", (f.version_id,)
    ).fetchone()
    assert deriv[0] == "thumbnail" and deriv[1] == f"derived/{f.version_id}/thumbnail.webp" and deriv[2] == "image/webp"
    data = storage.get_bytes(deriv[1], 10_000_000)
    assert len(data) == deriv[3]
    im = Image.open(io.BytesIO(data))
    assert im.format == "WEBP" and max(im.size) <= 512 and max(im.size) >= 500


def test_docx_paragraphs_and_tables(conn, ctx, make_file):
    data = fx.docx_bytes(
        ["Project brief", fx.TIMBER, fx.PLUMBING],
        table=[["Item", "Finish"], ["Cladding", "Natural oil"]],
    )
    f = make_file("brief.docx", data)
    extract(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    text = "\n".join(r[3] for r in rows)
    assert "Project brief" in text and "spotted gum" in text and "Cladding | Natural oil" in text
    assert all("paragraph" in r[2] for r in rows)


def test_xlsx_sheets_and_rows(conn, ctx, make_file):
    data = fx.xlsx_bytes({
        "Finishes": [["Area", "Material", "m2"], ["Facade", "Spotted gum", 420.0]],
        "Services": [["Riser", "Copper"]],
    })
    f = make_file("schedule.xlsx", data)
    extract(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    assert [r[2]["sheet"] for r in rows] == ["Finishes", "Services"]
    assert rows[0][3].startswith("Sheet: Finishes\n") and "Facade\tSpotted gum\t420" in rows[0][3]
    assert rows[0][2]["row"] == 1


def test_pptx_slides_with_notes(conn, ctx, make_file):
    data = fx.pptx_bytes([
        ("Facade", "Spotted gum cladding", "Mention the oil finish"),
        ("Services", "Copper risers", ""),
    ])
    f = make_file("deck.pptx", data)
    extract(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    assert [r[2] for r in rows] == [{"slide": 1}, {"slide": 2}]
    assert "Spotted gum cladding" in rows[0][3] and "Notes: Mention the oil finish" in rows[0][3]


@pytest.mark.parametrize("fmt,name,mime", [
    ("PNG", "site.png", "image/png"),
    ("JPEG", "photo.jpg", "image/jpeg"),
    ("WEBP", "render.webp", "image/webp"),
    ("GIF", "anim.gif", "image/gif"),
])
def test_images_get_image_chunk_and_thumbnail(conn, ctx, make_file, storage, fmt, name, mime):
    f = make_file(name, fx.image_bytes(fmt, size=(1600, 900)), mime)
    extract(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    assert rows == [(0, "image", {}, name)]
    key = f"derived/{f.version_id}/thumbnail.webp"
    im = Image.open(io.BytesIO(storage.get_bytes(key, 10_000_000)))
    assert im.size == (512, 288)


def test_video_gets_its_name_and_a_media_job_and_is_hashed(conn, ctx, make_file):
    data = os.urandom(300_000)  # not a decodable video: no poster, so no picture chunk
    f = make_file("walkthrough.mp4", data, "video/mp4")
    extract(conn, ctx, f)
    assert chunks_of(conn, f.version_id) == [(0, "text", {"filename": True}, "walkthrough.mp4")]
    kinds = [k for (k,) in conn.execute("SELECT kind FROM jobs WHERE status = 'queued' ORDER BY id")]
    assert kinds == ["embed", "media"]
    sha, crc = conn.execute("SELECT sha256, crc32 FROM versions WHERE id = %s", (f.version_id,)).fetchone()
    assert sha == hashlib.sha256(data).hexdigest()
    assert crc == zlib.crc32(data)
    ev = conn.execute("SELECT data FROM events WHERE node_id = %s", (f.node_id,)).fetchone()[0]
    assert ev["chunks"] == 1


@pytest.fixture
def light_root(conn, make_file):
    """Light indexing on the drive root (a folder policy, as on /Renders)."""
    make_file("seed.txt", b"x")  # makes sure the root exists
    (root,) = conn.execute("SELECT id FROM nodes WHERE parent_id IS NULL").fetchone()
    conn.execute(
        "INSERT INTO folder_policies (node_id, indexing) VALUES (%s, 'light') "
        "ON CONFLICT (node_id) DO UPDATE SET indexing = 'light'",
        (root,),
    )
    yield root
    conn.execute("DELETE FROM folder_policies WHERE node_id = %s", (root,))


def under(conn, node_id, *ancestors):
    """node_paths rows (the API keeps them; tests insert nodes directly):
    ``ancestors`` from the nearest up."""
    for depth, a in enumerate((node_id, *ancestors)):
        conn.execute(
            "INSERT INTO node_paths (ancestor_id, descendant_id, depth) VALUES (%s, %s, %s) ON CONFLICT DO NOTHING",
            (a, node_id, depth),
        )


def test_light_indexing_frames_get_a_thumbnail_only(conn, ctx, make_file, storage, light_root):
    f = make_file("shot_010.0042.png", fx.image_bytes("PNG", size=(1600, 900)), "image/png")
    under(conn, f.node_id, light_root)
    extract(conn, ctx, f)
    assert chunks_of(conn, f.version_id) == []
    im = Image.open(io.BytesIO(storage.get_bytes(f"derived/{f.version_id}/thumbnail.webp", 10_000_000)))
    assert im.size == (512, 288)
    queued = [k for (k,) in conn.execute("SELECT kind FROM jobs WHERE status = 'queued'")]
    assert queued == []  # no embed
    ev = conn.execute("SELECT data FROM events WHERE node_id = %s AND type = 'file.indexed'", (f.node_id,)).fetchone()[0]
    assert ev["chunks"] == 0 and ev["light"] is True


def test_light_indexing_still_reads_videos_and_documents(conn, ctx, make_file, light_root):
    v = make_file("master.mp4", os.urandom(50_000), "video/mp4")
    under(conn, v.node_id, light_root)
    extract(conn, ctx, v)
    assert chunks_of(conn, v.version_id) == [(0, "text", {"filename": True}, "master.mp4")]
    d = make_file("notes.txt", b"Camera 3 uses the dusk lighting rig.", "text/plain")
    under(conn, d.node_id, light_root)
    extract(conn, ctx, d)
    assert "dusk lighting" in chunks_of(conn, d.version_id)[0][3]
    queued = sorted(k for (k,) in conn.execute("SELECT kind FROM jobs WHERE status = 'queued'"))
    assert queued == ["embed", "embed", "media"]


def test_a_full_policy_below_a_light_one_wins(conn, ctx, make_file, light_root):
    f = make_file("still.png", fx.image_bytes("PNG", size=(800, 600)), "image/png")
    sub = conn.execute("SELECT gen_random_uuid()").fetchone()[0]
    conn.execute("INSERT INTO nodes (id, parent_id, kind, name) VALUES (%s, %s, 'folder', 'stills')", (sub, light_root))
    conn.execute("UPDATE nodes SET parent_id = %s WHERE id = %s", (sub, f.node_id))
    under(conn, f.node_id, sub, light_root)
    conn.execute("INSERT INTO folder_policies (node_id, indexing) VALUES (%s, 'full')", (sub,))
    extract(conn, ctx, f)
    assert chunks_of(conn, f.version_id) == [(0, "image", {}, "still.png")]
    # Without the 'full' below it, the same picture is light.
    conn.execute("DELETE FROM folder_policies WHERE node_id = %s", (sub,))
    extract(conn, ctx, f)
    assert chunks_of(conn, f.version_id) == []


@pytest.mark.parametrize("name,data", [
    ("archive.zip", b"PK\x03\x04" + os.urandom(2000)),
    ("broken.pdf", b"%PDF-1.7 this is not really a pdf"),
    ("bad.png", b"\x89PNG\r\n\x1a\nnope"),
    ("blob", b"\x00\x01\x02" * 100),
])
def test_other_and_corrupt_files_get_a_filename_chunk(conn, ctx, make_file, name, data):
    f = make_file(name, data)
    extract(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    assert rows == [(0, "text", {"filename": True}, name)]


def test_caps_limit_chunks(conn, ctx, make_file, settings):
    import dataclasses

    ctx.settings = dataclasses.replace(settings, max_chunks=5)
    f = make_file("huge.txt", (fx.TIMBER * 400).encode(), "text/plain")
    extract(conn, ctx, f)
    assert len(chunks_of(conn, f.version_id)) == 5


def test_text_cap_limits_characters(conn, ctx, make_file, settings):
    import dataclasses

    ctx.settings = dataclasses.replace(settings, max_text_chars=5000)
    f = make_file("huge.txt", (fx.TIMBER * 400).encode(), "text/plain")
    extract(conn, ctx, f)
    total = conn.execute("SELECT sum(length(content)) FROM chunks WHERE version_id = %s", (f.version_id,)).fetchone()[0]
    assert total <= 5000


# --- side effects: sha256, embed job, event, idempotency ----------------------------


def test_long_fetch_renews_its_lease(conn, ctx, make_file):
    calls = []
    f = make_file("big.bin", os.urandom(3 * 1024 * 1024), "application/octet-stream")
    key = conn.execute("SELECT object_key FROM versions WHERE id = %s", (f.version_id,)).fetchone()[0]
    got = ctx.storage.fetch(key, keep_up_to=0, alive=lambda: calls.append(1), alive_every=0)
    assert got.size == 3 * 1024 * 1024 and len(calls) >= 2


def test_size_mismatch_fails_permanently(conn, ctx, make_file):
    f = make_file("short.txt", b"abc", "text/plain")
    conn.execute("UPDATE versions SET size = 99 WHERE id = %s", (f.version_id,))
    jid = add_job(conn, "extract", {"version_id": str(f.version_id)})
    run_next(conn, ctx, ("extract",))
    assert job_row(conn, jid)["status"] == "failed"


def test_extract_writes_sha_event_and_embed_job(conn, ctx, make_file):
    f = make_file("spec.txt", fx.TIMBER.encode(), "text/plain")
    extract(conn, ctx, f)
    sha = conn.execute("SELECT sha256 FROM versions WHERE id = %s", (f.version_id,)).fetchone()[0]
    assert sha == hashlib.sha256(fx.TIMBER.encode()).hexdigest()

    jobs = conn.execute("SELECT kind, payload, status FROM jobs WHERE kind = 'embed'").fetchall()
    assert jobs == [("embed", {"version_id": str(f.version_id)}, "queued")]

    ev = conn.execute(
        "SELECT id, type, routine, actor_id, actor_kind, channel, node_id, data FROM events"
    ).fetchall()
    assert len(ev) == 1
    eid, type_, routine, actor_id, actor_kind, channel, node_id, data = ev[0]
    assert (type_, routine, actor_id, actor_kind, channel, node_id) == (
        "file.indexed", True, None, "system", "system", f.node_id,
    )
    assert data == {"version_id": str(f.version_id), "chunks": 1, "stage": "extracted"}
    assert eid.version == 7


@pytest.mark.parametrize("matches", [True, False])
def test_extract_settles_a_claimed_checksum(conn, ctx, make_file, matches):
    data = b"arc reactor schematics"
    f = make_file("claimed.bin", data, "application/octet-stream")
    claim = hashlib.sha256(data if matches else b"other bytes").hexdigest()
    conn.execute(
        "UPDATE versions SET claimed_sha256 = %s, checksum_state = 'claimed' WHERE id = %s", (claim, f.version_id)
    )
    extract(conn, ctx, f)
    sha, state = conn.execute(
        "SELECT sha256, checksum_state FROM versions WHERE id = %s", (f.version_id,)
    ).fetchone()
    # sha256 is always the bytes' own, never the claim.
    assert sha == hashlib.sha256(data).hexdigest()
    assert state == ("verified" if matches else "mismatch")
    ev = conn.execute(
        "SELECT type, routine, node_id, data FROM events WHERE type LIKE 'file.checksum_%%'"
    ).fetchall()
    assert ev == [
        ("file.checksum_verified" if matches else "file.checksum_mismatch", matches, f.node_id,
         {"version_id": str(f.version_id)})
    ]
    # Settled once: a second extract doesn't emit again.
    extract(conn, ctx, f)
    assert conn.execute("SELECT count(*) FROM events WHERE type LIKE 'file.checksum_%%'").fetchone()[0] == 1


def test_extract_leaves_versions_without_a_claim_alone(conn, ctx, make_file):
    f = make_file("plain.txt", b"no claim", "text/plain")
    extract(conn, ctx, f)
    assert conn.execute("SELECT checksum_state FROM versions WHERE id = %s", (f.version_id,)).fetchone()[0] is None
    assert conn.execute("SELECT count(*) FROM events WHERE type LIKE 'file.checksum_%%'").fetchone()[0] == 0


def test_event_is_notified_on_drive_events(conn, ctx, make_file, db_url):
    import psycopg

    f = make_file("spec.txt", fx.TIMBER.encode(), "text/plain")
    with psycopg.connect(db_url, autocommit=True) as listener:
        listener.execute("LISTEN drive_events")
        extract(conn, ctx, f)
        notes = list(listener.notifies(timeout=5, stop_after=1))
    seq = conn.execute("SELECT seq FROM events").fetchone()[0]
    assert notes and notes[0].payload == str(seq)


def test_extract_is_idempotent(conn, ctx, make_file):
    f = make_file("spec.txt", (fx.TIMBER * 20).encode(), "text/plain")
    extract(conn, ctx, f)
    first = chunks_of(conn, f.version_id)
    extract(conn, ctx, f)
    second = chunks_of(conn, f.version_id)
    assert first == second
    assert conn.execute("SELECT count(*) FROM chunks").fetchone()[0] == len(first)
    # The still-queued embed job is reused, not duplicated.
    assert conn.execute("SELECT count(*) FROM jobs WHERE kind = 'embed'").fetchone()[0] == 1
    assert conn.execute("SELECT count(*) FROM derivatives").fetchone()[0] == 0


@pytest.mark.parametrize("status,trashed", [("pending", False), ("ready", True)])
def test_skips_unready_or_trashed(conn, ctx, make_file, status, trashed):
    f = make_file("x.txt", b"hello", "text/plain", status=status, trashed=trashed)
    assert extract(conn, ctx, f) == "skipped"
    assert chunks_of(conn, f.version_id) == []
    assert conn.execute("SELECT count(*) FROM events").fetchone()[0] == 0


def test_bad_payload_fails_permanently(conn, ctx):
    jid = add_job(conn, "extract", {"nope": 1})
    outcome, _ = run_next(conn, ctx, ("extract",))
    assert outcome == "failed" and job_row(conn, jid)["status"] == "failed"


def test_missing_object_retries(conn, ctx, make_file, storage):
    f = make_file("gone.txt", b"bye", "text/plain")
    storage.client.remove_object(storage.bucket, f.object_key)
    jid = add_job(conn, "extract", {"version_id": str(f.version_id)})
    outcome, _ = run_next(conn, ctx, ("extract",))
    row = job_row(conn, jid)
    assert outcome == "retry" and row["status"] == "queued" and row["last_error"]
