"""Embedding coverage: OCR (scans, text in pictures), DXF/DWG/IFC text, legacy
Office and iWork, saved thumbnails, picture chunks for drawings/models,
video/audio (media job), Whisper transcripts (transcribe job), backfill and
the stale failed-extract fix."""

from __future__ import annotations

import base64
import dataclasses
import io
import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest
from PIL import Image

import coverage_fixtures as cf
import fixtures as fx
from conftest import add_job, job_row, run_next
from drive_worker import extract as ex
from drive_worker import media, ocr
from drive_worker.aectext import dxf_text, ifc_text
from drive_worker.jobs import Context
from drive_worker.transcriber import Segment, passages

needs_tesseract = pytest.mark.skipif(not ocr.available(), reason="tesseract not installed")
needs_ffmpeg = pytest.mark.skipif(not media.available(), reason="ffmpeg not installed")
needs_soffice = pytest.mark.skipif(ex.soffice() is None, reason="LibreOffice not installed")


def chunks_of(conn, version_id):
    return conn.execute(
        "SELECT ordinal, modality, locator, content FROM chunks WHERE version_id = %s ORDER BY ordinal",
        (version_id,),
    ).fetchall()


def run_job(conn, ctx, f, kind="extract"):
    jid = add_job(conn, kind, {"version_id": str(f.version_id)})
    outcome, _ = run_next(conn, ctx, (kind,))
    return outcome, job_row(conn, jid)


def run_queued(conn, ctx, kind):
    """Run the job of ``kind`` an earlier job queued."""
    outcome, job = run_next(conn, ctx, (kind,))
    return outcome, job_row(conn, job.id)


def with_settings(ctx, **kw) -> Context:
    return dataclasses.replace(ctx, settings=dataclasses.replace(ctx.settings, **kw))


def derivative_kinds(conn, version_id) -> set[str]:
    return {k for (k,) in conn.execute("SELECT kind FROM derivatives WHERE version_id = %s", (version_id,))}


# --- OCR ----------------------------------------------------------------------------


def test_parse_tsv_keeps_confident_lines_only():
    head = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n"
    rows = [
        (1, 1, 1, 1, "Concrete", 96), (1, 1, 1, 2, "pour", 95), (1, 1, 1, 3, "Thursday", 93),
        (1, 1, 2, 1, "~~", 20), (1, 1, 2, 2, "lI1", 31),  # a guessed line: dropped
        (2, 1, 1, 1, "Level", 90), (2, 1, 1, 2, "3", 91),
    ]
    tsv = head + "".join(f"5\t1\t{b}\t{p}\t{ln}\t{w}\t0\t0\t1\t1\t{c}\t{t}\n" for b, p, ln, w, t, c in rows)
    got = ocr.parse_tsv(tsv)
    assert got is not None and got.text == "Concrete pour Thursday\n\nLevel 3" and got.words == 4
    assert ocr.parse_tsv(head + "5\t1\t1\t1\t1\t1\t0\t0\t1\t1\t40\tzz\n") is None


@needs_tesseract
def test_scanned_pdf_pages_are_ocred(conn, ctx, make_file):
    f = make_file("instruction-scan.pdf", cf.scanned_pdf(), "application/pdf")
    run_job(conn, ctx, f)
    [(_, modality, loc, text)] = chunks_of(conn, f.version_id)
    assert modality == "text" and loc == {"page": 1, "ocr": True}
    assert "balustrade" in text.lower() and "instruction 14" in text.lower()


@needs_tesseract
def test_pdf_text_layer_is_not_ocred(conn, ctx, make_file):
    f = make_file("spec.pdf", fx.pdf_bytes([fx.TIMBER]), "application/pdf")
    run_job(conn, ctx, f)
    assert all(not loc.get("ocr") for _, _, loc, _ in chunks_of(conn, f.version_id))


@needs_tesseract
def test_text_in_a_picture_becomes_a_passage(conn, ctx, make_file):
    f = make_file("whiteboard.png", cf.png(cf.text_picture(cf.SCAN_LINES)), "image/png")
    run_job(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    assert rows[0][1:] == ("image", {}, "whiteboard.png")
    [(_, modality, loc, text)] = rows[1:]
    assert modality == "text" and loc == {"ocr": True} and "handover inspection" in text.lower()


@needs_tesseract
def test_photo_without_words_gets_no_ocr_chunk(conn, ctx, make_file):
    f = make_file("texture.jpg", cf.noise_photo(), "image/jpeg")
    run_job(conn, ctx, f)
    assert [r[1] for r in chunks_of(conn, f.version_id)] == ["image"]


def test_ocr_can_be_switched_off(conn, ctx, make_file):
    f = make_file("whiteboard.png", cf.png(cf.text_picture(cf.SCAN_LINES)), "image/png")
    run_job(conn, with_settings(ctx, ocr=False), f)
    assert [r[1] for r in chunks_of(conn, f.version_id)] == ["image"]


# --- DXF / DWG / IFC ----------------------------------------------------------------


def test_dxf_text_has_words_not_group_codes(tmp_path):
    p = tmp_path / "plan.dxf"
    p.write_bytes(cf.dxf_with_title_block())
    got = dict(dxf_text(str(p)))
    assert "TITLEBLOCK: DRAWING_NO: A-101; TITLE: GROUND FLOOR PLAN" in got["attributes"]
    assert "MEETING ROOM 2.04" in got["text"] and "FIRE RATED WALL\nFRL 120/120/120" in got["text"]
    assert "Ø100 PIPE" in got["text"]
    assert "A-WALL" in got["layers"] and "A-ANNO-TEXT" in got["layers"] and "Defpoints" not in got["layers"]
    assert "DOOR-920 ×2" in got["blocks"] and "TITLEBLOCK" in got["blocks"]
    joined = "\n".join(got.values())
    assert "AcDbEntity" not in joined and "\n0\n" not in joined


def test_dxf_extract_chunks(conn, ctx, make_file):
    f = make_file("A-101 Ground.dxf", cf.dxf_with_title_block(), "application/octet-stream")
    run_job(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    # The drawing's picture (embedded as an image) first, then its words.
    assert rows[0][1:] == ("image", {"thumbnail": True}, "A-101 Ground.dxf")
    sections = {loc["section"]: text for _, mod, loc, text in rows[1:] if mod == "text"}
    assert set(sections) == {"attributes", "text", "layers", "blocks"}
    assert "GROUND FLOOR PLAN" in sections["attributes"]


def test_binary_or_broken_dxf_falls_back_to_its_name(conn, ctx, make_file):
    f = make_file("binary.dxf", b"AutoCAD Binary DXF\r\n\x1a\x00" + b"\x00" * 300, "")
    run_job(conn, ctx, f)
    assert [r[1:3] for r in chunks_of(conn, f.version_id)] == [("text", {"filename": True})]


def test_ifc_text(tmp_path):
    p = tmp_path / "tower.ifc"
    p.write_text(cf.IFC_TEXT)
    got = dict(ifc_text(str(p)))
    assert got["project"].splitlines() == [
        "Project: Café Tower - Stage 3", "Site: Pyrmont", "Building: Block A",
        "Address: 20 Pyrmont Bridge Road, Pyrmont, NSW, 2009, Australia",
    ]
    assert got["storeys"] == "Storeys: Level 2"
    assert got["spaces"] == "Spaces:\n2.04 Meeting Room\n2.05 Comms Room"
    assert got["doors"] == "Doors: Single-Flush:920x2040 ×2" and got["windows"] == "Windows: Fixed:1200x1500"
    assert "Concrete - Cast-in-Place 40 MPa" in got["materials"]
    assert "FireRating: FRL 120/120/120" in got["properties"] and "AcousticRating: Rw 45" in got["properties"]
    assert "IsExternal" not in got["properties"] and "Reference" not in got["properties"]  # booleans, GUIDs


def test_ifc_extract_chunks(conn, ctx, make_file):
    f = make_file("Tower.ifc", cf.IFC_TEXT.encode(), "application/x-step")
    run_job(conn, ctx, f)
    texts = [text for _, mod, loc, text in chunks_of(conn, f.version_id) if mod == "text"]
    assert any("Meeting Room" in t for t in texts) and any("FRL 120/120/120" in t for t in texts)


def test_dwg_text_comes_from_the_converted_dxf(tmp_path, monkeypatch):
    """The DWG renderer reads the words of the DXF LibreDWG wrote."""
    from drive_worker.preview import cad, render

    def fake_convert(src, dst, timeout):
        with open(dst, "wb") as fh:
            fh.write(cf.dxf_with_title_block())
        return "libredwg"

    monkeypatch.setattr(cad, "convert_dwg", fake_convert)
    src = tmp_path / "a.dwg"
    src.write_bytes(b"AC1032" + b"\x00" * 100)
    (tmp_path / "out").mkdir()
    out = render.build({"format": "dwg", "path": str(src), "out": str(tmp_path / "out"), "thumbnail_px": 256,
                        "preview_px": 512, "budget": 60})
    assert any("GROUND FLOOR PLAN" in t for t in out.text) and out.metadata["converter"] == "libredwg"


# --- Office / iWork / saved thumbnails ----------------------------------------------


def test_legacy_office_classified():
    assert ex.classify("spec.doc", "") == "office" and ex.classify("costs.xls", "application/vnd.ms-excel") == "office"
    assert ex.classify("x", "application/msword") == "office" and ex.classify("notes.odt", "") == "office"
    assert ex.classify("deck.key", "") == "iwork?" and ex.classify("letter.pages", "") == "iwork"


@pytest.mark.skipif(ex.soffice() is not None, reason="LibreOffice installed: conversion runs instead")
def test_legacy_office_without_libreoffice_keeps_its_name(conn, ctx, make_file):
    f = make_file("old spec.doc", b"\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1" + b"\x00" * 600, "application/msword")
    run_job(conn, ctx, f)
    assert chunks_of(conn, f.version_id) == [(0, "text", {"filename": True}, "old spec.doc")]


@needs_soffice
def test_legacy_office_converted_with_libreoffice(conn, ctx, make_file, tmp_path):
    import subprocess

    src = tmp_path / "spec.docx"
    src.write_bytes(fx.docx_bytes([fx.TIMBER]))
    subprocess.run([ex.soffice(), "--headless", "--convert-to", "doc", "--outdir", str(tmp_path), str(src)],
                   check=True, capture_output=True, timeout=120)
    f = make_file("spec.doc", (tmp_path / "spec.doc").read_bytes(), "application/msword")
    run_job(conn, ctx, f)
    assert any("timber" in r[3].lower() for r in chunks_of(conn, f.version_id))


def test_iwork_quicklook_pdf_gives_text_and_picture(conn, ctx, make_file):
    f = make_file("Budget.pages", cf.iwork_zip(pdf=fx.pdf_bytes([fx.TIMBER])), "")
    run_job(conn, ctx, f)
    rows = chunks_of(conn, f.version_id)
    assert rows[0][1:3] == ("image", {"thumbnail": True})
    assert any(loc.get("page") == 1 and "timber" in text.lower() for _, _, loc, text in rows[1:])
    assert {"thumbnail", "preview"} <= derivative_kinds(conn, f.version_id)


def test_iwork_preview_jpeg_becomes_the_picture(conn, ctx, make_file):
    f = make_file("Pitch.key", cf.iwork_zip(jpeg=cf.jpeg_of(cf.scene_picture((30, 90, 160), "x"))), "")
    run_job(conn, ctx, f)
    assert chunks_of(conn, f.version_id) == [(0, "image", {"thumbnail": True}, "Pitch.key")]


def test_pem_key_is_not_a_keynote(conn, ctx, make_file):
    f = make_file("server.key", b"-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----\n", "")
    run_job(conn, ctx, f)
    assert [r[1:3] for r in chunks_of(conn, f.version_id)] == [("text", {"filename": True})]


@pytest.mark.parametrize("name,maker", [
    ("tower.skp", cf.skp_with_png),
    ("scene.blend", cf.blend_with_thumbnail),
])
def test_saved_thumbnail_is_used_and_embedded(conn, ctx, make_file, storage, name, maker):
    pic = cf.scene_picture((200, 120, 40), name)
    f = make_file(name, maker(pic), "application/octet-stream")
    run_job(conn, ctx, f)
    assert chunks_of(conn, f.version_id) == [(0, "image", {"thumbnail": True}, name)]
    key = f"derived/{f.version_id}/thumbnail.webp"
    thumb = Image.open(io.BytesIO(storage.get_bytes(key, 10_000_000))).convert("RGB")
    assert thumb.size == (512, 288) and thumb.getpixel((5, 5)) == pytest.approx((200, 120, 40), abs=12)


def test_picture_chunk_is_embedded_from_the_preview(conn, ctx, make_file, stub):
    f = make_file("A-101 Ground.dxf", cf.dxf_with_title_block(), "")
    run_job(conn, ctx, f)
    assert run_next(conn, ctx, ("embed",))[0] == "done"
    pic = conn.execute(
        "SELECT embedding IS NOT NULL FROM chunks WHERE version_id = %s AND modality = 'image'", (f.version_id,)
    ).fetchone()[0]
    assert pic
    image_reqs = [r for r in stub.requests if any(isinstance(i, dict) for i in r["input"])]
    [part] = image_reqs[0]["input"][0]["content"]
    im = Image.open(io.BytesIO(base64.b64decode(part["image_url"]["url"].split(",", 1)[1])))
    assert im.format == "JPEG" and max(im.size) == 896  # the 2048 px preview, downscaled


# --- video and audio ----------------------------------------------------------------


def test_shots_group_alike_frames():
    a, b = [1.0, 0.0], [0.0, 1.0]
    frames = [media.Frame(t, f"f{t}") for t in (0, 5, 10, 15, 20, 70)]
    vecs = [a, a, a, b, b, b]
    got = media.shots(frames, vecs, duration=80, seconds=50, per_segment=8, similarity=0.85)
    assert [(s.start, s.end, len(s.frames)) for s in got] == [(0, 15, 3), (15, 70, 2), (70, 80, 1)]
    capped = media.shots(frames, [a] * 6, duration=80, seconds=60, per_segment=2, similarity=0.85)
    assert [len(s.frames) for s in capped] == [2, 2, 2]


def test_frame_spacing_spreads_frames_over_long_videos():
    assert media.frame_spacing(120, 5, 15, 300) == (5, 15)
    gap, max_gap = media.frame_spacing(3 * 3600, 5, 15, 300)
    assert gap == 36 and max_gap == 72


def test_windows_cover_the_cap():
    assert media.windows(250, 120, 10800) == [(0.0, 120), (120.0, 120), (240.0, 10.0)]
    assert len(media.windows(5 * 3600, 600, 3 * 3600)) == 18


def media_ctx(ctx, **kw):
    return with_settings(ctx, video_frame_gap=1.0, video_frame_max_gap=3.0, video_segment_frames=3, **kw)


@needs_ffmpeg
def test_media_job_makes_video_and_audio_chunks(conn, ctx, make_file, stub, tmp_path):
    f = make_file("walkthrough.mp4", cf.clip(tmp_path), "video/mp4")
    run_job(conn, ctx, f)  # extract: filename chunk, poster, picture chunk; queues embed + media
    outcome, row = run_queued(conn, media_ctx(ctx), "media")
    assert outcome == "done" and row["status"] == "done"
    rows = chunks_of(conn, f.version_id)
    video = [loc for _, mod, loc, _ in rows if mod == "video"]
    audio = [loc for _, mod, loc, _ in rows if mod == "audio"]
    assert video and video[0]["start"] == 0 and video[-1]["end"] == pytest.approx(12, abs=0.3)
    assert all(v["frames"] <= 3 for v in video)
    assert audio == [{"start": 0, "end": pytest.approx(12, abs=0.3)}]
    embedded = conn.execute(
        "SELECT count(*) FROM chunks WHERE version_id = %s AND modality IN ('video','audio') AND embedding IS NOT NULL",
        (f.version_id,)).fetchone()[0]
    assert embedded == len(video) + len(audio)
    kinds = derivative_kinds(conn, f.version_id)
    assert {f"frame-{v['frame']}" for v in video if "frame" in v} <= kinds
    # Native inputs: several frames in one input, and input_audio.
    parts = [p["type"] for r in stub.requests for i in r["input"] if isinstance(i, dict) for p in i["content"]]
    assert "input_audio" in parts
    assert any(len(i["content"]) > 1 for r in stub.requests for i in r["input"] if isinstance(i, dict))
    # No transcriber configured: no transcribe job.
    assert conn.execute("SELECT count(*) FROM jobs WHERE kind = 'transcribe'").fetchone()[0] == 0
    # A rerun replaces, not duplicates.
    run_job(conn, media_ctx(ctx), f, "media")
    assert len(chunks_of(conn, f.version_id)) == len(rows)


@needs_ffmpeg
def test_audio_file_gets_audio_chunks_only(conn, ctx, make_file, tmp_path, stub):
    f = make_file("interview.m4a", cf.clip(tmp_path, seconds=6, video=False), "audio/mp4")
    run_job(conn, ctx, f)
    assert run_queued(conn, media_ctx(ctx), "media")[0] == "done"
    mods = [r[1] for r in chunks_of(conn, f.version_id)]
    assert mods == ["text", "audio"]


@needs_ffmpeg
def test_media_job_defers_while_embedder_is_down(conn, ctx, make_file, stub, tmp_path):
    f = make_file("clip.mp4", cf.clip(tmp_path, seconds=3), "video/mp4")
    stub.mode = "down"
    outcome, row = run_job(conn, media_ctx(ctx), f, "media")
    assert outcome == "deferred" and row["status"] == "queued" and row["attempts"] == 0


# --- transcripts --------------------------------------------------------------------


class StubTranscriber:
    """Answers /v1/audio/transcriptions with two segments per window."""

    def __init__(self):
        self.requests: list[dict] = []
        self.mode = "ok"
        stub = self

        class H(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                stub.requests.append({"path": self.path, "auth": self.headers.get("Authorization"),
                                      "body": body, "type": self.headers.get("Content-Type", "")})
                if stub.mode == "down":
                    return self._send(503, {"detail": "loading"})
                n = len(stub.requests)
                self._send(200, {"language": "en", "duration": 4.0, "segments": [
                    {"start": 0.0, "end": 1.5, "text": f" The tower crane lifts the facade panels (window {n}).",
                     "no_speech_prob": 0.01, "avg_logprob": -0.2},
                    {"start": 1.5, "end": 3.0, "text": " Thank you.", "no_speech_prob": 0.9, "avg_logprob": -1.4},
                ]})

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


@pytest.fixture
def transcriber():
    t = StubTranscriber()
    yield t
    t.server.shutdown()


def test_transcript_passages_keep_times():
    segs = [Segment(0, 2, "a" * 50), Segment(2, 4, "b" * 50), Segment(4, 6, "c" * 50)]
    out = passages(segs, 110)
    assert [(p.start, p.end) for p in out] == [(0, 4), (4, 6)]


@needs_ffmpeg
def test_transcribe_job_writes_timed_passages(conn, ctx, make_file, tmp_path, transcriber, stub):
    f = make_file("briefing.mp4", cf.clip(tmp_path, seconds=6), "video/mp4")
    tctx = media_ctx(ctx, transcribe_url=transcriber.url, transcribe_key="tkey", transcribe_window=4.0)
    run_job(conn, tctx, f)
    run_queued(conn, tctx, "media")
    jobs = conn.execute("SELECT kind, status, last_error FROM jobs ORDER BY id").fetchall()
    assert ("transcribe", "queued", None) in jobs, jobs
    outcome, _ = run_next(conn, tctx, ("transcribe",))
    assert outcome == "done"
    assert len(transcriber.requests) == 2  # 6 s in 4 s windows
    req = transcriber.requests[0]
    assert req["path"] == "/v1/audio/transcriptions" and req["auth"] == "Bearer tkey"
    assert b'name="model"' in req["body"] and b"fLaC" in req["body"] and b"verbose_json" in req["body"]
    texts = [(loc, text) for _, mod, loc, text in chunks_of(conn, f.version_id) if loc.get("transcript")]
    [(loc, text)] = texts  # both windows fit one passage; "Thank you." (no speech) dropped
    assert loc == {"start": 0.0, "end": 5.5, "transcript": True, "lang": "en"}
    assert text == "The tower crane lifts the facade panels (window 1). The tower crane lifts the facade panels (window 2)."
    assert conn.execute("SELECT count(*) FROM jobs WHERE kind = 'embed' AND status = 'queued'").fetchone()[0] >= 1


@needs_ffmpeg
def test_transcriber_down_defers_without_attempts(conn, ctx, make_file, tmp_path, transcriber):
    transcriber.mode = "down"
    f = make_file("briefing.m4a", cf.clip(tmp_path, seconds=3, video=False), "audio/mp4")
    outcome, row = run_job(conn, media_ctx(ctx, transcribe_url=transcriber.url), f, "transcribe")
    assert outcome == "deferred" and row["attempts"] == 0 and "503" in row["last_error"]


def test_transcribe_skipped_without_url(conn, ctx, make_file):
    f = make_file("x.m4a", b"\x00" * 100, "audio/mp4")
    assert run_job(conn, ctx, f, "transcribe")[0] == "skipped"


# --- stale failed status ------------------------------------------------------------


def test_successful_extract_supersedes_earlier_failures(conn, ctx, make_file):
    f = make_file("notes.txt", fx.TIMBER.encode(), "text/plain")
    old = add_job(conn, "extract", {"version_id": str(f.version_id)}, status="failed", last_error="boom")
    other = make_file("other.txt", b"hello there", "text/plain")
    keep = add_job(conn, "extract", {"version_id": str(other.version_id)}, status="failed", last_error="boom")
    run_job(conn, ctx, f)
    row = job_row(conn, old)
    assert row["status"] == "done" and row["last_error"].startswith("superseded by job ") and row["last_error"].endswith("boom")
    assert job_row(conn, keep)["status"] == "failed"


# --- backfill -----------------------------------------------------------------------


def test_backfill_queues_only_types_that_gained_coverage(conn, ctx, make_file):
    from drive_worker import backfill

    video = make_file("tour.mp4", b"\x00" * 100, "video/mp4")
    dxf = make_file("plan.dxf", b"0\nEOF\n", "")
    scan = make_file("scan.pdf", b"%PDF-1.4", "application/pdf")
    text_pdf = make_file("spec.pdf", b"%PDF-1.4", "application/pdf")
    note = make_file("notes.txt", b"hello", "text/plain")
    # What the old worker left: the scan and the dxf name-only; the spec has page text.
    conn.execute("INSERT INTO chunks (node_id, version_id, ordinal, modality, locator, content) VALUES "
                 "(%s, %s, 0, 'text', '{\"filename\": true}', 'scan.pdf'), "
                 "(%s, %s, 0, 'text', '{\"page\": 1}', 'spec text')",
                 (scan.node_id, scan.version_id, text_pdf.node_id, text_pdf.version_id))
    plan = backfill.plan(conn)
    assert {str(v) for v, _ in plan} == {str(video.version_id), str(dxf.version_id), str(scan.version_id)}
    assert backfill.enqueue(conn, plan, spread=0) == 3
    queued = {j for (j,) in conn.execute("SELECT payload->>'version_id' FROM jobs WHERE kind = 'extract'")}
    assert str(note.version_id) not in queued and str(text_pdf.version_id) not in queued
    assert backfill.enqueue(conn, backfill.plan(conn), spread=0) == 0  # already queued: not twice
