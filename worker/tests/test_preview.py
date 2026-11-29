"""Previews: detection, every format's thumbnail/preview/metadata, PDF page
thumbnails (eager and on demand), and failures recorded as "no preview"."""

from __future__ import annotations

import dataclasses
import io
import json
import os
import shutil
import stat
import subprocess
import sys
import time
import types

import numpy as np
import pytest
from PIL import Image

import aec_fixtures as ax
from conftest import add_job, job_row, run_next
from drive_worker import preview
from drive_worker.jobs import Context
from drive_worker.preview import ifc, pointcloud, render


def _installed(module: str) -> bool:
    try:
        __import__(module)
        return True
    except ImportError:
        return False


def extract(conn, ctx, f, kind="extract", payload=None):
    jid = add_job(conn, kind, payload or {"version_id": str(f.version_id)})
    outcome, _ = run_next(conn, ctx, (kind,))
    assert job_row(conn, jid)["status"] == "done"
    return outcome


def derivatives(conn, version_id) -> dict[str, tuple[str, str, int]]:
    rows = conn.execute(
        "SELECT kind, object_key, mime, size FROM derivatives WHERE version_id = %s", (version_id,)
    ).fetchall()
    return {k: (key, mime, size) for k, key, mime, size in rows}


def image_of(storage, deriv, kind) -> Image.Image:
    key, mime, size = deriv[kind]
    data = storage.get_bytes(key, 20_000_000)
    assert mime == "image/webp" and len(data) == size
    im = Image.open(io.BytesIO(data))
    assert im.format == "WEBP"
    return im


def metadata_of(storage, deriv) -> dict:
    key, mime, _ = deriv["metadata"]
    assert mime == "application/json" and key.endswith("/metadata.json")
    return json.loads(storage.get_bytes(key, 1_000_000))


def with_settings(ctx, **kw) -> Context:
    return dataclasses.replace(ctx, settings=dataclasses.replace(ctx.settings, **kw))


def build(fmt, data: bytes, tmp_path, **kw) -> render.Output:
    """Run a renderer in-process (no child), for unit tests."""
    src = tmp_path / "src"
    src.write_bytes(data)
    out = tmp_path / "out"
    out.mkdir(exist_ok=True)
    req = {"format": fmt, "path": str(src), "out": str(out), "thumbnail_px": 512, "preview_px": 2048,
           "preview_pages": 24, "budget": 60, **kw}
    return render.build(req)


def out_image(o: render.Output, kind: str) -> Image.Image:
    assert kind in [f["kind"] for f in o.files], (kind, o.files, o.note, o.error_type)
    return Image.open(o.path(f"{kind}.webp"))


# --- detection --------------------------------------------------------------------


@pytest.mark.parametrize("name,mime,fmt", [
    ("Level 1.dwg", "application/octet-stream", "dwg"),
    ("drawing", "image/vnd.dwg", "dwg"),
    ("site.DXF", "", "dxf"),
    ("model.ifc", "application/octet-stream", "ifc"),
    ("model", "application/x-step", "ifc"),
    ("scan.laz", "application/octet-stream", "las"),
    ("scan.las", "", "las"),
    ("scan.e57", "", "e57"),
    ("IMG_0001.CR3", "application/octet-stream", "raw"),
    ("DSC_1.nef", "", "raw"),
    ("photo", "image/x-adobe-dng", "raw"),
    ("IMG_2.HEIC", "", "photo"),
    ("ortho.tif", "image/tiff", "photo"),
    ("site.jpg", "image/jpeg", "image"),
    ("Plans", "application/pdf", "pdf"),
    ("notes.txt", "text/plain", None),
    ("model.rvt", "application/octet-stream", "model"),
    ("Chair.RFA", "", "model"),
    ("asset.usdz", "application/octet-stream", "model"),
    ("asset", "model/vnd.usdz+zip", "model"),
    ("scene.glb", "", "model"),
    ("scene", "model/gltf-binary", "model"),
    ("walkthrough.MOV", "", "video"),
    ("screen recording", "video/mp4", "video"),
    ("voice memo.m4a", "audio/mp4", None),
])
def test_detect_by_extension_then_mime(name, mime, fmt):
    assert preview.detect(name, mime) == fmt


@pytest.mark.parametrize("data,fmt", [
    (ax.dwg_stub(), "dwg"),
    (ax.las_bytes(100), "las"),
    (ax.e57_xml_only([{"name": "s", "points": 1, "bounds": ((0, 1), (0, 1), (0, 1))}]), "e57"),
    (ax.IFC.encode(), "ifc"),
    (b"%PDF-1.7\n", "pdf"),
    (b"glTF\x02\x00\x00\x00", "model"),
    (b"\x00\x01binary", None),
])
def test_detect_by_magic_bytes(tmp_path, data, fmt):
    p = tmp_path / "upload"
    p.write_bytes(data)
    assert preview.detect("upload", "application/octet-stream", str(p)) == fmt


# --- PDF ----------------------------------------------------------------------------


def test_pdf_page_thumbnails_page_count_and_info(conn, ctx, make_file, storage):
    f = make_file("Tender set.pdf", ax.pdf_pages(30), "application/pdf")
    extract(conn, ctx, f)
    d = derivatives(conn, f.version_id)
    pages = sorted(int(k.split("-")[1]) for k in d if k.startswith("page-"))
    assert pages == list(range(1, 25)) and "thumbnail" in d and "preview" not in d
    assert d["page-7"][0] == f"derived/{f.version_id}/page-7.webp"
    thumb = image_of(storage, d, "thumbnail")
    assert thumb.size == (512, 362)
    assert image_of(storage, d, "page-24").size == (512, 362)
    meta = metadata_of(storage, d)
    meta.pop("creator", None)
    assert meta == {"format": "pdf", "page_count": 30, "page_thumbnails": 24, "page_size_mm": [420, 297],
                    "title": "Tender drawing set", "author": "Pock", "preview": "ready"}
    # Text extraction is unaffected.
    assert conn.execute("SELECT count(*) FROM chunks WHERE version_id = %s", (f.version_id,)).fetchone()[0] == 30


def test_pages_job_draws_later_pages_on_demand(conn, ctx, make_file, storage):
    f = make_file("Tender set.pdf", ax.pdf_pages(30), "application/pdf")
    extract(conn, ctx, f)
    before = metadata_of(storage, derivatives(conn, f.version_id))
    conn.execute("DELETE FROM jobs")
    extract(conn, ctx, f, "pages", {"version_id": str(f.version_id), "first": 25, "last": 100})
    d = derivatives(conn, f.version_id)
    assert sorted(int(k.split("-")[1]) for k in d if k.startswith("page-")) == list(range(1, 31))
    assert image_of(storage, d, "page-30").size == (512, 362)
    assert metadata_of(storage, d) == before  # an on-demand job leaves metadata alone


def test_pages_job_is_bounded_per_job(conn, ctx, make_file):
    f = make_file("set.pdf", ax.pdf_pages(12), "application/pdf")
    small = with_settings(ctx, preview_pages=3)
    extract(conn, small, f)
    extract(conn, small, f, "pages", {"version_id": str(f.version_id), "first": 4, "last": 12})
    d = derivatives(conn, f.version_id)
    assert sorted(int(k.split("-")[1]) for k in d if k.startswith("page-")) == [1, 2, 3, 4, 5, 6]


@pytest.mark.parametrize("payload", [{"first": 0, "last": 3}, {"first": 5, "last": 2}, {"first": "x", "last": 2}])
def test_pages_job_bad_range_fails_permanently(conn, ctx, make_file, payload):
    f = make_file("set.pdf", ax.pdf_pages(2), "application/pdf")
    jid = add_job(conn, "pages", {"version_id": str(f.version_id), **payload})
    outcome, _ = run_next(conn, ctx, ("pages",))
    assert outcome == "failed" and job_row(conn, jid)["status"] == "failed"


def test_large_pdf_is_bounded(tmp_path):
    """A 500-sheet set: only the first pages are drawn, quickly."""
    started = time.monotonic()
    o = build("pdf", ax.pdf_pages(500), tmp_path)
    assert time.monotonic() - started < 20
    assert o.metadata["page_count"] == 500 and o.metadata["page_thumbnails"] == 24
    assert len(o.files) == 25 and not o.note


def test_pdf_stops_at_its_time_budget(tmp_path):
    o = build("pdf", ax.pdf_pages(5), tmp_path, budget=0)
    assert o.files == [] and o.metadata["page_count"] == 5
    assert o.note == "preview stopped at its time limit"


# --- photos -------------------------------------------------------------------------


def _red_corner(im: Image.Image) -> str:
    im = im.convert("RGB")
    w, h = im.size
    corners = {"top-left": (2, 2), "top-right": (w - 3, 2), "bottom-left": (2, h - 3), "bottom-right": (w - 3, h - 3)}
    red = [k for k, xy in corners.items() if (p := im.getpixel(xy))[0] > 150 and p[1] < 100]
    assert len(red) == 1, red
    return red[0]


def test_heic_gets_oriented_preview_thumbnail_and_exif(conn, ctx, make_file, storage):
    f = make_file("IMG_0420.HEIC", ax.heic_bytes((600, 400), orientation=6), "image/heic")
    extract(conn, ctx, f)
    d = derivatives(conn, f.version_id)
    pv, th = image_of(storage, d, "preview"), image_of(storage, d, "thumbnail")
    assert pv.size == (400, 600) and th.size == (341, 512)  # portrait: orientation 6 applied
    assert _red_corner(pv) == "top-right"  # rotated 90 degrees clockwise
    meta = metadata_of(storage, d)
    assert meta["width"] == 400 and meta["height"] == 600 and meta["preview"] == "ready"
    assert meta["camera"] == "Canon EOS R5" and meta["taken_at"] == "2026-09-12T08:30:05"


def test_tiff_gets_preview_with_orientation(tmp_path):
    o = build("photo", ax.tiff_bytes((600, 400), orientation=8), tmp_path)
    pv = out_image(o, "preview")
    assert pv.size == (400, 600) and _red_corner(pv) == "bottom-left"  # 90 degrees anticlockwise
    assert o.metadata["format"] == "tiff" and o.metadata["camera"] == "Canon EOS R5"


def test_large_photo_preview_is_capped(tmp_path):
    o = build("photo", ax.tiff_bytes((3000, 2000), orientation=1), tmp_path)
    assert out_image(o, "preview").size == (2048, 1365)
    assert out_image(o, "thumbnail").size == (512, 341)


class _FakeRaw:
    """Just enough of rawpy for render_raw."""

    def __init__(self, flip, thumb=None, developed=None):
        self.sizes = types.SimpleNamespace(flip=flip, width=6000, height=4000)
        self._thumb, self._developed = thumb, developed

    def __enter__(self):
        return self

    def __exit__(self, *a):
        return False

    def extract_thumb(self):
        if self._thumb is None:
            raise _fake_rawpy.LibRawNoThumbnailError()
        return self._thumb

    def postprocess(self, **kw):
        assert kw["half_size"] and kw["output_bps"] == 8
        return self._developed


class _NoThumb(Exception):
    pass


_fake_rawpy = types.SimpleNamespace(
    LibRawNoThumbnailError=_NoThumb,
    LibRawUnsupportedThumbnailError=_NoThumb,
    ThumbFormat=types.SimpleNamespace(JPEG="jpeg", BITMAP="bitmap"),
)


@pytest.mark.parametrize("flip,size,corner", [(0, (1200, 800), "top-left"), (6, (800, 1200), "top-right"),
                                              (5, (800, 1200), "bottom-left"), (3, (1200, 800), "bottom-right")])
def test_raw_uses_embedded_jpeg_and_sensor_flip(tmp_path, monkeypatch, flip, size, corner):
    thumb = types.SimpleNamespace(format="jpeg", data=ax.jpeg_bytes((1200, 800)))
    monkeypatch.setitem(sys.modules, "rawpy", types.SimpleNamespace(**vars(_fake_rawpy), imread=lambda p: _FakeRaw(flip, thumb)))
    o = build("raw", b"not really raw", tmp_path)
    pv = out_image(o, "preview")
    assert pv.size == size and _red_corner(pv) == corner
    assert (o.metadata["width"], o.metadata["height"]) == ((4000, 6000) if flip in (5, 6) else (6000, 4000))


def test_raw_embedded_jpeg_orientation_tag_wins(tmp_path, monkeypatch):
    thumb = types.SimpleNamespace(format="jpeg", data=ax.jpeg_bytes((1200, 800), exif=ax.exif_bytes(6)))
    monkeypatch.setitem(sys.modules, "rawpy", types.SimpleNamespace(**vars(_fake_rawpy), imread=lambda p: _FakeRaw(6, thumb)))
    pv = out_image(build("raw", b"x", tmp_path), "preview")
    assert pv.size == (800, 1200) and _red_corner(pv) == "top-right"  # turned once, not twice


def test_raw_without_thumbnail_is_developed(tmp_path, monkeypatch):
    developed = np.full((900, 1350, 3), 90, dtype=np.uint8)
    monkeypatch.setitem(sys.modules, "rawpy", types.SimpleNamespace(**vars(_fake_rawpy), imread=lambda p: _FakeRaw(0, None, developed)))
    o = build("raw", b"x", tmp_path)
    assert out_image(o, "preview").size == (1350, 900) and out_image(o, "thumbnail").size == (512, 341)


def test_raw_without_rawpy_is_skipped_cleanly(tmp_path, monkeypatch):
    monkeypatch.setitem(sys.modules, "rawpy", None)
    o = build("raw", b"x", tmp_path)
    assert o.files == [] and o.note == "camera raw previews need rawpy" and not o.error_type


# --- CAD ----------------------------------------------------------------------------


def test_dxf_plan_preview_and_metadata(conn, ctx, make_file, storage):
    f = make_file("Level 1 plan.dxf", ax.dxf_bytes(), "application/octet-stream")
    extract(conn, ctx, f)
    d = derivatives(conn, f.version_id)
    pv, th = image_of(storage, d, "preview"), image_of(storage, d, "thumbnail")
    assert pv.size[0] == 2048 and th.size[0] == 512 and 0.6 < th.size[1] / th.size[0] < 0.85
    assert min(th.convert("L").getdata()) < 80  # dark lines on white, visible at thumbnail size
    meta = metadata_of(storage, d)
    assert meta["format"] == "dxf" and meta["version"] == "R2018" and meta["units"] == "Millimeters"
    assert {"A-WALL", "A-DOOR"} <= set(meta["layers"]) and meta["entities"] == 4
    assert meta["extents"]["max"][:2] == [12000.0, 8900.0] and meta["preview"] == "ready"


def test_dwg_without_converter_records_no_preview(conn, ctx, make_file, storage, monkeypatch, tmp_path):
    monkeypatch.setenv("PATH", str(tmp_path))
    monkeypatch.delenv("DRIVE_WORKER_ODA_CONVERTER", raising=False)
    f = make_file("Level 1.dwg", ax.dwg_stub(), "application/octet-stream")
    assert extract(conn, ctx, f) == "done"
    d = derivatives(conn, f.version_id)
    assert list(d) == ["metadata"]
    assert metadata_of(storage, d) == {
        "format": "dwg", "version": "R2018", "preview": "none",
        "note": "DWG previews need LibreDWG (dwg2dxf) or the ODA File Converter",
    }


def test_dwg_is_converted_with_libredwg(conn, ctx, make_file, storage, monkeypatch, tmp_path):
    dxf = tmp_path / "converted.dxf"
    dxf.write_bytes(ax.dxf_bytes())
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    tool = bin_dir / "dwg2dxf"
    tool.write_text(
        '#!/bin/sh\nout=""\nwhile [ $# -gt 1 ]; do\n  [ "$1" = "-o" ] && out="$2"\n  shift\ndone\n'
        f'cp "{dxf}" "$out"\nexit 1  # LibreDWG often exits non-zero on warnings\n'
    )
    tool.chmod(tool.stat().st_mode | stat.S_IEXEC)
    monkeypatch.setenv("PATH", f"{bin_dir}:/usr/bin:/bin")
    f = make_file("Level 1.dwg", ax.dwg_stub(b"AC1027"), "application/octet-stream")
    extract(conn, ctx, f)
    d = derivatives(conn, f.version_id)
    assert {"thumbnail", "preview", "metadata"} <= set(d)
    meta = metadata_of(storage, d)
    assert meta["format"] == "dwg" and meta["version"] == "R2013" and meta["converter"] == "libredwg"
    assert "A-WALL" in meta["layers"] and meta["preview"] == "ready"


# --- IFC ----------------------------------------------------------------------------


EXPECTED_IFC = {
    "format": "ifc", "schema": "IFC4", "application": "Revit 2025", "project": "Café Tower",
    "site": "Pyrmont", "building": "Block A", "length_unit": "mm",
    "storeys": [{"name": "Ground", "elevation": 0.0}, {"name": "Level 1", "elevation": 3600.0},
                {"name": "Level 2", "elevation": 7200.0}],
    "elements": {"IfcWall": 2, "IfcWindow": 2, "IfcDoor": 1},
    "entities": 14,
}


@pytest.mark.skipif(_installed("ifcopenshell"), reason="ifcopenshell installed: thumbnail path runs instead")
def test_ifc_metadata_without_ifcopenshell(conn, ctx, make_file, storage):
    f = make_file("Tower.ifc", ax.IFC.encode(), "application/x-step")
    assert extract(conn, ctx, f) == "done"
    d = derivatives(conn, f.version_id)
    assert list(d) == ["metadata"]
    assert metadata_of(storage, d) == EXPECTED_IFC | {"preview": "none", "note": "IFC thumbnails need ifcopenshell"}


def test_ifc_scan_reads_in_blocks(tmp_path, monkeypatch):
    monkeypatch.setattr(ifc, "BLOCK", 64)  # records straddle every block boundary
    p = tmp_path / "m.ifc"
    p.write_text(ax.IFC)
    assert ifc.scan(str(p)) == EXPECTED_IFC


def test_step_strings():
    assert ifc.decode_step_string(r"Caf\X2\00E9\X0\ \S\a ''q''") == "Café á 'q'"
    assert ifc.split_args("'a,b',$,(1,2),'it''s'") == ["'a,b'", "$", "(1,2)", "'it''s'"]


def _cube(x0=0.0, y0=0.0, z0=0.0, s=1.0):
    v = [(x0 + dx * s, y0 + dy * s, z0 + dz * s) for dx in (0, 1) for dy in (0, 1) for dz in (0, 1)]
    quads = [(0, 1, 3, 2), (4, 6, 7, 5), (0, 4, 5, 1), (2, 3, 7, 6), (0, 2, 6, 4), (1, 5, 7, 3)]
    return [tri for a, b, c, d in quads for tri in ((v[a], v[b], v[c]), (v[a], v[c], v[d]))]


def test_render_triangles_draws_an_axonometric_view():
    tris = _cube() + _cube(3, 0, 0, 1)  # two blocks side by side
    im = ifc.render_triangles(tris, [(200, 200, 200)] * len(tris), 256)
    assert im is not None and im.mode == "RGBA" and max(im.size) == 256
    alpha = np.asarray(im)[:, :, 3]
    assert alpha[0, 0] == 0 and alpha.mean() > 20  # transparent background, solid model
    shades = {p[:3] for p in im.getdata() if p[3] == 255}
    assert len(shades) >= 3  # faces lit differently
    assert ifc.render_triangles([], [], 256) is None


def test_triangle_sample_thins_evenly():
    s = ifc.TriangleSample(100)
    for i in range(1000):
        s.add(((i, 0, 0), (i, 1, 0), (i, 0, 1)), (1, 1, 1))
    assert 50 <= len(s.tris) <= 100 and s.keep_every > 1
    xs = [t[0][0] for t in s.tris]
    assert min(xs) < 50 and max(xs) > 900  # spread over the whole stream


# --- point clouds -------------------------------------------------------------------


def test_las_top_down_thumbnail_and_metadata(conn, ctx, make_file, storage):
    f = make_file("site.las", ax.las_bytes(20_000, color=True), "application/octet-stream")
    extract(conn, ctx, f)
    d = derivatives(conn, f.version_id)
    th, pv = image_of(storage, d, "thumbnail"), image_of(storage, d, "preview")
    assert th.size == (512, 256) and pv.size == (1600, 800)  # 100 m x 50 m
    assert th.mode == "RGBA" and np.asarray(th)[:, :, 3].mean() > 128
    meta = metadata_of(storage, d)
    assert meta["format"] == "las" and meta["version"] == "1.4" and meta["point_count"] == 20_000
    assert meta["crs"] == {"epsg": 28356} and meta["has_color"] is True
    lo, hi = meta["bounds"]["min"], meta["bounds"]["max"]
    assert 330000 <= lo[0] < 330001 and 330099 < hi[0] <= 330100 and 6250049 < hi[1] <= 6250050
    assert meta["sampled_points"] == 20_000 and meta["preview"] == "ready"


def test_laz_without_colour_is_height_coloured(tmp_path):
    o = build("las", ax.las_bytes(5_000, color=False, epsg=None, compressed=True), tmp_path)
    assert o.metadata["format"] == "laz" and o.metadata["has_color"] is False and "crs" not in o.metadata
    th = np.asarray(out_image(o, "thumbnail").convert("RGBA"))
    solid = th[th[:, :, 3] == 255][:, :3]
    west, east = th[:, :100][th[:, :100, 3] == 255][:, :3], th[:, -100:][th[:, -100:, 3] == 255][:, :3]
    assert len(solid) and east[:, 0].mean() > west[:, 0].mean()  # the tall east end reads warmer


def test_huge_las_is_read_as_a_bounded_sample(tmp_path, monkeypatch):
    monkeypatch.setattr(pointcloud, "SAMPLE", 2_000)
    monkeypatch.setattr(pointcloud, "WINDOWS", 8)
    o = build("las", ax.las_bytes(20_000, compressed=True), tmp_path)
    assert o.metadata["point_count"] == 20_000 and o.metadata["sampled_points"] == 2_000
    assert out_image(o, "thumbnail").size == (512, 256)


E57_SCANS = [
    {"name": "Scan 001", "points": 1_000_000, "bounds": ((-10, 10), (-5, 5), (0, 3))},
    {"name": "Scan 002", "points": 250_000, "bounds": ((-10, 10), (-5, 5), (0, 3)), "translation": (100, 0, 1)},
]


@pytest.mark.skipif(_installed("pye57"), reason="pye57 installed: thumbnail path runs instead")
def test_e57_metadata_without_pye57(conn, ctx, make_file, storage):
    f = make_file("Warehouse.e57", ax.e57_xml_only(E57_SCANS), "application/octet-stream")
    assert extract(conn, ctx, f) == "done"
    d = derivatives(conn, f.version_id)
    assert list(d) == ["metadata"]
    assert metadata_of(storage, d) == {
        "format": "e57", "scans": 2, "point_count": 1_250_000, "scan_names": ["Scan 001", "Scan 002"],
        "bounds": {"min": [-10.0, -5.0, 0.0], "max": [110.0, 5.0, 4.0]},
        "has_color": True, "has_intensity": False,
        "crs": {"wkt": 'PROJCS["GDA2020 / MGA zone 56",GEOGCS["GDA2020"]]', "name": "GDA2020 / MGA zone 56"},
        "images": 0, "preview": "none", "note": "E57 thumbnails need pye57",
    }


def test_e57_with_pye57(tmp_path):
    pye57 = pytest.importorskip("pye57")
    path = tmp_path / "scan.e57"
    rng = np.random.default_rng(3)
    n = 20_000
    e57 = pye57.E57(str(path), mode="w")
    e57.write_scan_raw({
        "cartesianX": rng.uniform(0, 40, n), "cartesianY": rng.uniform(0, 20, n), "cartesianZ": rng.uniform(0, 5, n),
    })
    e57.close()
    o = build("e57", path.read_bytes(), tmp_path)
    assert o.metadata["point_count"] == n and o.metadata["sampled_points"] == n
    assert out_image(o, "thumbnail").size == (512, 256)


# --- failures ----------------------------------------------------------------------


def test_timeout_records_no_preview(conn, ctx, make_file, storage):
    f = make_file("plan.dxf", ax.dxf_bytes(), "")
    assert extract(conn, with_settings(ctx, preview_timeout=0.05), f) == "done"
    d = derivatives(conn, f.version_id)
    assert list(d) == ["metadata"]
    assert metadata_of(storage, d) == {"format": "dxf", "preview": "none", "note": "preview timed out"}


@pytest.mark.parametrize("name,data,note", [
    ("broken.las", b"LASF" + os.urandom(400), "las unreadable"),
    ("broken.dxf", b"0\nSECTION\n2\nENTITIES\n0\nnonsense", None),
    ("broken.pdf", b"%PDF-1.7 not really", "pdf unreadable"),
    ("broken.e57", b"ASTM-E57" + os.urandom(100), "e57 unreadable"),
])
def test_corrupt_files_record_no_preview(conn, ctx, make_file, storage, name, data, note):
    f = make_file(name, data, "application/octet-stream")
    assert extract(conn, ctx, f) == "done"
    meta = metadata_of(storage, derivatives(conn, f.version_id))
    if note:
        assert meta["preview"] == "none" and meta["note"] == note


def test_too_large_to_preview(conn, ctx, make_file, storage):
    f = make_file("site.las", ax.las_bytes(2_000), "application/octet-stream")
    extract(conn, with_settings(ctx, max_fetch_bytes=100, preview_max_bytes=100), f)
    assert metadata_of(storage, derivatives(conn, f.version_id)) == {
        "format": "las", "preview": "none", "note": "too large to preview"}


def test_point_clouds_are_kept_past_the_text_fetch_cap(conn, ctx, make_file):
    f = make_file("site.laz", ax.las_bytes(2_000, compressed=True), "application/octet-stream")
    extract(conn, with_settings(ctx, max_fetch_bytes=100), f)
    assert "thumbnail" in derivatives(conn, f.version_id)


# --- video --------------------------------------------------------------------------

needs_ffmpeg = pytest.mark.skipif(not (shutil.which("ffmpeg") and shutil.which("ffprobe")), reason="ffmpeg not installed")


def clip(tmp_path, size="320x180", seconds=2, rotate=None) -> bytes:
    """A short H.264 test pattern; ``rotate`` sets the display matrix, as a phone does."""
    src = tmp_path / "pattern.mp4"
    subprocess.run(["ffmpeg", "-v", "error", "-f", "lavfi", "-i", f"testsrc=size={size}:rate=10:duration={seconds}",
                    "-pix_fmt", "yuv420p", "-y", str(src)], check=True)
    if rotate is None:
        return src.read_bytes()
    rot = tmp_path / "rotated.mp4"
    subprocess.run(["ffmpeg", "-v", "error", "-display_rotation", str(rotate), "-i", str(src), "-c", "copy", "-y", str(rot)], check=True)
    return rot.read_bytes()


@needs_ffmpeg
def test_video_poster_thumbnail_and_metadata(tmp_path):
    o = build("video", clip(tmp_path), tmp_path)
    assert out_image(o, "poster").size == (320, 180) and out_image(o, "thumbnail").size == (320, 180)
    assert "preview" not in [f["kind"] for f in o.files]  # the browser plays the video itself
    assert o.metadata["width"] == 320 and o.metadata["height"] == 180 and o.metadata["codec"] == "h264"
    assert 1.9 <= o.metadata["duration_s"] <= 2.1


@needs_ffmpeg
def test_portrait_phone_video_is_shown_upright(tmp_path):
    o = build("video", clip(tmp_path, size="640x360", rotate=90), tmp_path)
    assert (o.metadata["width"], o.metadata["height"]) == (360, 640)
    assert out_image(o, "poster").size == (360, 640)


@needs_ffmpeg
def test_large_video_poster_is_bounded(tmp_path):
    o = build("video", clip(tmp_path, size="1920x1080", seconds=1), tmp_path)
    assert out_image(o, "poster").size == (1280, 720) and out_image(o, "thumbnail").size == (512, 288)


@needs_ffmpeg
def test_video_reads_only_listed_protocols(tmp_path):
    # An HLS playlist pointing at a local file isn't followed.
    (tmp_path / "secret.mp4").write_bytes(clip(tmp_path))
    playlist = f"#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\nfile://{tmp_path}/secret.mp4\n#EXT-X-ENDLIST\n"
    o = build("video", playlist.encode(), tmp_path)
    assert o.files == [] and o.error_type


def test_video_without_ffmpeg_is_skipped_cleanly(tmp_path, monkeypatch):
    monkeypatch.setattr(shutil, "which", lambda name: None)
    o = build("video", b"x", tmp_path)
    assert o.files == [] and o.note == "video previews need ffmpeg" and not o.error_type


@needs_ffmpeg
def test_video_extract_reads_from_storage_url(conn, ctx, make_file, storage, tmp_path, monkeypatch):
    data = clip(tmp_path)
    f = make_file("site walk.mp4", data, "video/mp4")
    local = tmp_path / "presigned.mp4"
    local.write_bytes(data)
    asked = []
    monkeypatch.setattr(type(storage), "presign_get", lambda self, key, *a: asked.append(key) or str(local), raising=False)
    extract(conn, ctx, f)
    assert asked  # ffmpeg was given a storage URL, not a downloaded copy
    d = derivatives(conn, f.version_id)
    assert image_of(storage, d, "poster").size == (320, 180) and image_of(storage, d, "thumbnail").size == (320, 180)
    meta = metadata_of(storage, d)
    assert meta["format"] == "video" and meta["width"] == 320 and meta["preview"] == "ready"


# --- 3D models and Revit (rosetta) ----------------------------------------------------

ROSETTA = os.environ.get("DRIVE_TEST_ROSETTA_WASM", "")
needs_rosetta = pytest.mark.skipif(not os.path.exists(ROSETTA or "/nonexistent"), reason="set DRIVE_TEST_ROSETTA_WASM to the rosetta component")


def triangle_glb() -> bytes:
    """The smallest useful GLB: one triangle."""
    import struct

    gltf = {
        "asset": {"version": "2.0"}, "scene": 0, "scenes": [{"nodes": [0]}],
        "nodes": [{"mesh": 0, "name": "Panel"}],
        "meshes": [{"name": "Panel", "primitives": [{"attributes": {"POSITION": 0}}]}],
        "accessors": [{"bufferView": 0, "componentType": 5126, "count": 3, "type": "VEC3", "min": [0, 0, 0], "max": [1, 1, 0]}],
        "bufferViews": [{"buffer": 0, "byteLength": 36}], "buffers": [{"byteLength": 36}],
    }
    js = json.dumps(gltf).encode()
    js += b" " * (-len(js) % 4)
    binary = struct.pack("<9f", 0, 0, 0, 1, 0, 0, 0, 1, 0)
    body = struct.pack("<I4s", len(js), b"JSON") + js + struct.pack("<I4s", len(binary), b"BIN\x00") + binary
    return struct.pack("<4sII", b"glTF", 2, 12 + len(body)) + body


CUBE_USDA = b"""#usda 1.0
(
    defaultPrim = "Box"
    metersPerUnit = 1
    upAxis = "Z"
)

def Mesh "Box"
{
    uniform token subdivisionScheme = "none"
    int[] faceVertexCounts = [4, 4, 4, 4, 4, 4]
    int[] faceVertexIndices = [0, 1, 3, 2, 4, 6, 7, 5, 0, 4, 5, 1, 2, 3, 7, 6, 0, 2, 6, 4, 1, 5, 7, 3]
    point3f[] points = [(0, 0, 0), (2, 0, 0), (0, 1, 0), (2, 1, 0), (0, 0, 3), (2, 0, 3), (0, 1, 3), (2, 1, 3)]
}
"""


GEO_USDA = b"""#usda 1.0
(
    defaultPrim = "World"
    metersPerUnit = 1
    upAxis = "Z"
)

def Xform "World"
{
    def CesiumGeoreferencePrim "CesiumGeoreference"
    {
        double cesium:georeferenceOrigin:latitude = -33.8688
        double cesium:georeferenceOrigin:longitude = 151.1956
        double cesium:georeferenceOrigin:height = 12.5
    }

    def Camera "Cam"
    {
        double3 xformOp:translate = (0, -50, 20)
        uniform token[] xformOpOrder = ["xformOp:translate"]
    }

    def Mesh "Box"
    {
        uniform token subdivisionScheme = "none"
        int[] faceVertexCounts = [4, 4, 4, 4, 4, 4]
        int[] faceVertexIndices = [0, 1, 3, 2, 4, 6, 7, 5, 0, 4, 5, 1, 2, 3, 7, 6, 0, 2, 6, 4, 1, 5, 7, 3]
        point3f[] points = [(10, 20, 0), (30, 20, 0), (10, 50, 0), (30, 50, 0), (10, 20, 40), (30, 20, 40), (10, 50, 40), (30, 50, 40)]
    }
}
"""


@needs_rosetta
def test_usd_georeference_places_the_model(tmp_path):
    o = build("model", GEO_USDA, tmp_path, name="site.usda", rosetta=ROSETTA, model_max_bytes=10 << 20)
    assert "model" in [f["kind"] for f in o.files]
    assert o.metadata["location"] == {"lat": -33.8688, "lon": 151.1956, "from": "usd"}


def test_model_without_component_is_skipped_cleanly(tmp_path):
    o = build("model", triangle_glb(), tmp_path, name="panel.glb", rosetta=str(tmp_path / "missing.cwasm"))
    assert o.files == [] and o.note == "3D previews need the rosetta component" and not o.error_type


REVIT_FAMILY = {
    "schema": "rosetta.metadata.v1", "format": "rfa", "kind": "family", "tier": "full", "title": "Banquette",
    "authoring": {"application": "Autodesk Revit", "version": "2024", "build": "20241105_1515(x64)"},
    "units": {"label": "foot", "metersPerUnit": 0.3048}, "upAxis": "Z",
    "bounds": {"min": [-0.52, -0.6, 0.0], "max": [0.61, 0.0, 0.71]},
    "counts": {"triangles": 150, "materials": 4, "instances": 0},
    "materials": [{"name": "Oak"}, {"id": "x"}], "levels": None,
    "thumbnails": {"rendered": {"available": True}, "stored": {"available": True}},
    "engine": {"backend": "unrevit", "rosetta": "0.1.0"},
    "diagnostics": [{"code": "revit.geometry.partial", "severity": "warning"}],
    "revit": {
        "partAtom": {"category": "Casework", "omniclass": "23.40.35.00", "typeNames": ["GENERIC"]},
        "familyParameters": {"parameters": [
            {"name": "SEAT_HEIGHT", "spec": "autodesk.spec.aec:length-1.0.0", "values": [
                {"scope": "familyDefaults", "state": "stored", "value": {"number": 1.0}},
                {"scope": "familyType", "state": "stored", "value": {"number": 1.5}}]},
            {"name": "BACK_REST", "label": "Back rest", "values": [{"scope": "familyType", "state": "stored", "value": {"boolean": True}}]},
            {"name": "SHELVES", "values": [{"scope": "familyType", "state": "stored", "value": {"integer": 4}}]},
            {"name": "SEAT_DEPTH", "spec": "autodesk.spec.aec:length-1.0.0", "values": [
                {"scope": "familyDefaults", "state": "stored", "formula": True, "value": {"number": 2.0}},
                {"scope": "familyType", "state": "stored", "value": {"number": 2.0}}]},
            {"name": "NOTE", "values": [{"scope": "familyType", "state": "stored", "value": {"text": "  "}}]},
            {"name": "MATERIAL", "values": [{"scope": "familyType", "state": "stored", "value": {"elementId": "-1"}}]},
            {"name": "FORMULA", "values": [{"scope": "familyType", "state": "unsupported"}]},
        ]},
    },
}


def test_model_summary_for_the_panel():
    from drive_worker.preview.model import summarize

    s = summarize(REVIT_FAMILY, "rfa")
    assert s["format"] == "rfa" and s["kind"] == "family" and s["title"] == "Banquette"
    assert s["application"] == "Autodesk Revit 2024" and s["build"] == "20241105_1515(x64)"
    assert s["units"] == "foot" and s["up_axis"] == "Z" and s["size_m"] == [1.13, 0.6, 0.71]
    assert s["counts"] == {"triangles": 150, "materials": 4} and s["triangles"] == 150  # zero counts dropped
    assert s["materials"] == ["Oak"] and "levels" not in s
    assert s["category"] == "Casework" and s["omniclass"] == "23.40.35.00" and s["types"] == ["GENERIC"]
    assert s["parameters"] == [
        {"name": "SEAT_HEIGHT", "value": "457 mm"},  # the type's value, feet → mm
        {"name": "Back rest", "value": "Yes"},
        {"name": "SHELVES", "value": "4"},
        {"name": "SEAT_DEPTH", "value": "610 mm (formula, last saved)"},  # Revit's result, not ours
    ]
    assert s["partial"] is True and s["converter"] == "rosetta 0.1.0"
    assert s["picture"] == "rendered" and "geometry" not in s and "parameter_names" not in s
    assert "converter_revision" not in s  # this rosetta reports no revision


def test_model_summary_records_the_reader_revision_when_rosetta_reports_one():
    from drive_worker.preview.model import summarize

    meta = {**REVIT_FAMILY, "engine": {**REVIT_FAMILY.get("engine", {}), "rosetta": "0.1.0", "revision": {"commit": "a" * 40, "time": "2026-11-10T00:00:00Z", "extra": 1}}}
    assert summarize(meta, "rfa")["converter_revision"] == {"commit": "a" * 40, "time": "2026-11-10T00:00:00Z"}
    meta["engine"]["revision"] = {"commit": "a" * 40}  # incomplete: not recorded
    assert "converter_revision" not in summarize(meta, "rfa")


def test_project_glb_report_becomes_coverage_and_triangles():
    from drive_worker.preview.model import _model_summary

    meta = {"format": "rvt"}
    _model_summary(
        {
            "partial": True,
            "geometry": {"placedTriangles": 5368},
            "coverage": {"complete": False, "summary": {"included": 10, "refused": 0, "missing": 2, "note": "…"}},
        },
        meta,
    )
    assert meta["triangles"] == 5368
    assert meta["model_coverage"] == {"included": 10, "refused": 0, "missing": 2, "complete": False}
    family = {"format": "rfa", "triangles": 150}
    _model_summary({"geometry": {"placedTriangles": 999}}, family)
    assert family == {"format": "rfa", "triangles": 150}  # rosetta's own count kept; no coverage for families


def test_model_notes_say_why_in_plain_words():
    from drive_worker.preview.model import _note

    composed = {"code": "source.corrupt", "backendCode": "usd.unsupported_composition", "message": "references: supply a static, precomposed model at /Kitchen"}
    assert _note(composed) == "this USD scene is assembled from other files it references; those scenes can’t be previewed yet"
    incomplete = {"code": "source.incomplete", "backendCode": "usd.incomplete", "message": "76 referenced layer(s) were not supplied",
                  "detail": {"missing": [{"authored": f"./assets/{i}.usd"} for i in range(76)]}}
    assert _note(incomplete) == "this USD scene is assembled from 76 other files it references; those scenes can’t be previewed yet"
    revit = {"code": "source.unsupported", "message": 'UnRevit project render: open (SourceProfileUnsupported): source build "Autodesk Revit 2026 (Build: 20250227_1515(x64))" is outside every admitted catalog profile'}
    assert _note(revit) == "Revit 2026 files can’t be read yet"
    subdiv = {"code": "source.corrupt", "backendCode": "usd.subdivision_unsupported", "detail": {"path": "/Ball/Geom/Ball"},
              "message": "polygon profile requires subdivisionScheme = none at /Ball/Geom/Ball"}
    assert _note(subdiv) == "this model uses subdivision surfaces, which can’t be previewed yet"
    assert _note({"code": "source.corrupt", "message": "bad header"}) == "model unreadable"
    sidecar = {"code": "source.incomplete", "message": "texture ./wood.png was not supplied"}
    assert _note(sidecar) == "this model needs other files (textures or parts) that weren’t uploaded with it"


def test_revit_build_without_geometry_says_so(tmp_path, monkeypatch):
    """Revit 2026: picture and details read, geometry refused by build."""
    from drive_worker.preview import model

    refused = {"code": "source.unsupported", "message": 'source build "Autodesk Revit 2026 (Build: 20250227_1515(x64))" is outside every admitted catalog profile'}
    rounds = iter([
        {"thumbnail": {"ok": True, "path": "t"}, "metadata": {"ok": False}, "preview": {"ok": False}},
        {"metadata": {"ok": False}, "embeddingText": {"ok": False}, "convert": {"ok": False, "error": refused}},
    ])
    monkeypatch.setattr(model, "_host", lambda out: None)
    monkeypatch.setattr(model, "_stage", lambda path, name, out: "/x/house.rvt")
    monkeypatch.setattr(model, "_derive", lambda *a: next(rounds))
    monkeypatch.setattr(model, "_read", lambda o: b"png")

    class Out:
        req, metadata, note, expired, thumbnail_px = {"name": "house.rvt"}, {}, "", False, 512
        def __init__(self): self.added, self.files = [], []
        def remaining(self): return 60.0
        def path(self, name): return str(tmp_path / name)
        def add(self, kind, data, **kw):
            self.added.append(kind)
            self.files.append({"kind": kind})
        def write(self): pass

    out = Out()
    model.render_model("/x/house.rvt", out)
    assert out.added == ["thumbnail"] and out.metadata["model"] == "unsupported"
    assert out.note == "Revit 2026 models can’t be shown in 3D yet"


def test_catalog_only_revit_summary_says_why_there_is_no_render():
    from drive_worker.preview.model import summarize

    s = summarize(
        {
            "kind": "family",
            "title": "Booth",
            "authoring": {"application": "Autodesk Revit", "version": "2022"},
            "thumbnails": {"rendered": {"available": False}, "stored": {"available": True, "width": 128}},
            "revit": {
                "profile": "catalogOnly",
                "partAtom": {"category": "Furniture", "updated": "2023-09-24T21:14:36Z"},
                "familyParameters": {"refused": {"code": "operation.unsupported"}},
                "parameters": ["Manufacturer", "Model", "URL"],
                "catalog": {"familyNames": ["", "Seat_Straight", "Seat_Corner"]},
            },
        },
        "rfa",
    )
    assert s["picture"] == "stored" and s["geometry"] == "unsupported"
    assert s["application"] == "Autodesk Revit 2022" and s["updated"] == "2023-09-24T21:14:36Z"
    assert s["parameter_names"] == ["Manufacturer", "Model", "URL"] and "parameters" not in s
    assert s["families"] == ["Seat_Straight", "Seat_Corner"]  # the blank row dropped


def test_summary_text_leads_and_replaces_the_filename():
    from drive_worker.extract import Extraction, Piece, with_summary

    s = types.SimpleNamespace(max_chunks=10, max_text_chars=10_000, chunk_chars=1200, chunk_overlap=150)
    named = Extraction("other", [Piece("text", "chair.rfa", {"filename": True})])
    out = with_summary(named, ["Revit family: Chair\nCategory: Furniture"], s)
    assert [(p.content, p.locator) for p in out.pieces] == [("Revit family: Chair\nCategory: Furniture", {})]
    usda = Extraction("text", [Piece("text", "#usda 1.0 ...", {"char": 0})])
    out = with_summary(usda, ["USD 3D model: Box"], s)
    assert [p.content for p in out.pieces] == ["USD 3D model: Box", "#usda 1.0 ..."]
    assert with_summary(named, [], s) is named


@needs_rosetta
def test_glb_gets_thumbnail_metadata_and_search_text(conn, ctx, make_file, storage):
    f = make_file("panel.glb", triangle_glb(), "model/gltf-binary")
    extract(conn, with_settings(ctx, rosetta_wasm=ROSETTA), f)
    d = derivatives(conn, f.version_id)
    assert image_of(storage, d, "thumbnail").size == (512, 512) and image_of(storage, d, "preview").size == (2048, 2048)
    assert "model" not in d  # the viewer opens a GLB itself
    meta = metadata_of(storage, d)
    assert meta["format"] == "glb" and meta["triangles"] == 1 and meta["viewer"] == "ready" and meta["preview"] == "ready"
    rows = conn.execute("SELECT modality, locator, content FROM chunks WHERE version_id = %s ORDER BY ordinal", (f.version_id,)).fetchall()
    # The rendered picture first (embedded as an image), then rosetta's summary.
    assert rows[0] == ("image", {"thumbnail": True}, "panel.glb")
    assert rows[1][2].startswith("glTF 3D model") and "Panel" in rows[1][2]


@needs_rosetta
def test_usd_gets_a_glb_copy_for_the_viewer(conn, ctx, make_file, storage):
    f = make_file("box.usda", CUBE_USDA, "application/octet-stream")
    extract(conn, with_settings(ctx, rosetta_wasm=ROSETTA), f)
    d = derivatives(conn, f.version_id)
    key, mime, size = d["model"]
    assert mime == "model/gltf-binary" and key.endswith("/model.glb")
    assert storage.get_bytes(key, size)[:4] == b"glTF"
    meta = metadata_of(storage, d)
    assert meta["format"] == "usda" and meta["size_m"] == [2.0, 1.0, 3.0] and meta["viewer"] == "ready"
    assert meta["triangles"] == 12


@needs_rosetta
def test_subdivision_surfaces_are_drawn_as_their_cage(tmp_path):
    """USD's default scheme (catmullClark): rosetta draws the control cage,
    unsmoothed, and the details say so instead of "partly read"."""
    smooth = CUBE_USDA.replace(b'    uniform token subdivisionScheme = "none"\n', b"")
    assert smooth != CUBE_USDA
    o = build("model", smooth, tmp_path, name="box.usda", rosetta=ROSETTA, model_max_bytes=10 << 20)
    kinds = [f["kind"] for f in o.files]
    assert "thumbnail" in kinds and "model" in kinds and not o.note
    assert o.metadata["surfaces"] == "cage"


@needs_rosetta
def test_model_glb_copy_leaves_out_tags_written_in_the_source(tmp_path):
    # Rosetta carries a source's own olsyn:tags into its output unless told
    # otherwise; the copy is open to public links, where tags are never shown.
    tagged = CUBE_USDA.replace(b'def Mesh "Box"\n{', b'def Mesh "Box" (\n    customData = {\n        string[] "olsyn:tags" = ["model.secret:internal-only"]\n    }\n)\n{')
    assert tagged != CUBE_USDA
    o = build("model", tagged, tmp_path, name="box.usda", rosetta=ROSETTA, model_max_bytes=1 << 20)
    assert "model" in [f["kind"] for f in o.files], (o.files, o.note)
    with open(o.path("model.glb"), "rb") as fh:
        data = fh.read()
    assert data[:4] == b"glTF" and b"internal-only" not in data and b"olsyn:tags" not in data


@needs_rosetta
def test_model_glb_copy_over_the_limit_is_left_out(tmp_path):
    o = build("model", CUBE_USDA, tmp_path, name="box.usda", rosetta=ROSETTA, model_max_bytes=10)
    assert "model" not in [f["kind"] for f in o.files]
    assert o.metadata["model"] == "too_large" and o.metadata["viewer"] == "too_large"


@needs_rosetta
def test_unreadable_model_records_why(tmp_path):
    o = build("model", b"glTF\x02\x00\x00\x00garbage", tmp_path, name="broken.glb", rosetta=ROSETTA)
    # The browser's viewer may still manage files rosetta can't draw (Draco, animation).
    assert o.files == [] and o.metadata["format"] == "glb" and o.metadata["viewer"] == "ready" and o.note


@needs_rosetta
def test_wasm_is_precompiled_once_per_worker(tmp_path, monkeypatch, settings):
    if not ROSETTA.endswith(".wasm"):
        pytest.skip("needs the .wasm, not a .cwasm")
    monkeypatch.setattr(preview, "_rosetta_cwasm", None)
    s = dataclasses.replace(settings, rosetta_wasm=ROSETTA, tmp_dir=str(tmp_path))
    first = preview.rosetta_component(s)
    assert first.startswith(str(tmp_path)) and first.endswith(".cwasm") and os.path.getsize(first) > 1_000_000
    assert preview.rosetta_component(s) == first
    missing = dataclasses.replace(s, rosetta_wasm=str(tmp_path / "none.wasm"))
    assert preview.rosetta_component(missing) == missing.rosetta_wasm
