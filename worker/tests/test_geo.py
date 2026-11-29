"""Locations read from files: photo GPS, video location tags, IFC sites, and
the extract job keeping node_locations in step with the current version."""

from __future__ import annotations

import io

import pytest
from PIL import Image

import aec_fixtures as ax
from conftest import add_job, job_row, run_next
from drive_worker import geo
from drive_worker.preview import ifc
from drive_worker.preview.raster import exif_metadata
from drive_worker.uuid7 import uuid7


def gps_exif(lat=(33, 52, 7.68), lat_ref="S", lon=(151, 11, 44.16), lon_ref="E", alt=25.5) -> Image.Exif:
    exif = Image.Exif()
    exif[0x010F] = "Apple"
    gps = exif.get_ifd(geo.GPS_IFD)
    gps[1], gps[2], gps[3], gps[4] = lat_ref, lat, lon_ref, lon
    if alt is not None:
        gps[5], gps[6] = 0, alt
    return exif


def geotagged_jpeg(**kw) -> bytes:
    exif = gps_exif(**kw)
    out = io.BytesIO()
    Image.new("RGB", (64, 48), (120, 140, 160)).save(out, "JPEG", exif=exif.tobytes())
    return out.getvalue()


# --- parsers -------------------------------------------------------------------


def test_exif_gps_to_degrees():
    loc = geo.from_exif(gps_exif())
    assert loc == {"lat": pytest.approx(-33.8688, abs=1e-4), "lon": pytest.approx(151.1956, abs=1e-4),
                   "alt": 25.5, "from": "photo"}
    # Read back from a real JPEG too (rationals, as cameras write them).
    with Image.open(io.BytesIO(geotagged_jpeg(lat_ref="N", lon_ref="W", alt=None))) as im:
        loc = geo.from_exif(im.getexif())
    assert loc["lat"] == pytest.approx(33.8688, abs=1e-4) and loc["lon"] == pytest.approx(-151.1956, abs=1e-4)
    assert "alt" not in loc


@pytest.mark.parametrize("kw", [
    {"lat": (0, 0, 0), "lon": (0, 0, 0)},  # unset GPS
    {"lat": (95, 0, 0)},  # out of range
])
def test_exif_gps_rejects_defaults_and_nonsense(kw):
    assert geo.from_exif(gps_exif(**kw)) is None


def test_exif_without_gps():
    assert geo.from_exif(Image.Exif()) is None
    meta = exif_metadata(Image.Exif())
    assert "location" not in meta


def test_exif_metadata_carries_the_location():
    meta = exif_metadata(gps_exif())
    assert meta["camera"] == "Apple" and meta["location"]["from"] == "photo"


@pytest.mark.parametrize("text,want", [
    ("+37.3318-122.0312+012.345/", (37.3318, -122.0312, 12.35)),  # altitude to the centimetre
    ("-33.8688+151.1956/", (-33.8688, 151.1956, None)),
    ("+51.5007-000.1246+011.000CRSWGS_84/", (51.5007, -0.1246, 11.0)),
])
def test_iso6709(text, want):
    loc = geo.from_iso6709(text)
    assert (loc["lat"], loc["lon"], loc.get("alt")) == want and loc["from"] == "video"


@pytest.mark.parametrize("text", ["", "nowhere", "+00.0000+000.0000/", "+91.0+10.0/"])
def test_iso6709_rejects(text):
    assert geo.from_iso6709(text) is None


def test_video_tags_prefer_apple_then_generic():
    assert geo.from_video_tags({"location": "-33.8688+151.1956/"})["lat"] == -33.8688
    tags = {"com.apple.quicktime.location.ISO6709": "+1.0+2.0/", "location": "+3.0+4.0/"}
    assert geo.from_video_tags(tags)["lat"] == 1.0
    assert geo.from_video_tags(None) is None and geo.from_video_tags({"title": "x"}) is None


def test_ifc_site_compound_angles():
    args = ifc.split_args("'2',$,'Pyrmont',$,$,$,$,$,.ELEMENT.,(-33,-52,-7,-680000),(151,11,44,160000),12.5,$,$)")
    loc = geo.from_ifc_site(args)
    assert loc["lat"] == pytest.approx(-33.8688, abs=1e-4)
    assert loc["lon"] == pytest.approx(151.1956, abs=1e-4)
    assert loc["alt"] == 12.5 and loc["from"] == "ifc"
    # Exporters' "not located" defaults and missing values.
    assert geo.from_ifc_site(ifc.split_args("'2',$,'S',$,$,$,$,$,.ELEMENT.,(0,0,0),(0,0,0),0.,$,$)")) is None
    assert geo.from_ifc_site(ifc.split_args("'2',$,'S',$,$,$,$,$,.ELEMENT.,$,$,$,$,$)")) is None


def test_ifc_scan_reads_the_site_location(tmp_path):
    p = tmp_path / "site.ifc"
    p.write_text(ax.IFC.replace(
        "#10=IFCSITE('2',$,'Pyrmont',$,$,$,$,$,.ELEMENT.,$,$,$,$,$);",
        "#10=IFCSITE('2',$,'Pyrmont',$,$,$,$,$,.ELEMENT.,(-33,-52,-7,-680000),(151,11,44,160000),$,$,$);",
    ))
    meta = ifc.scan(str(p))
    assert meta["site"] == "Pyrmont" and meta["location"]["from"] == "ifc"
    p.write_text(ax.IFC)
    assert "location" not in ifc.scan(str(p))


# --- the extract job -----------------------------------------------------------


def file_location(conn, node_id):
    return conn.execute(
        "SELECT lat, lon, read_from, version_id FROM node_locations WHERE node_id = %s AND source = 'file'",
        (node_id,),
    ).fetchone()


def extract(conn, ctx, version_id):
    jid = add_job(conn, "extract", {"version_id": str(version_id)})
    run_next(conn, ctx, ("extract",))
    assert job_row(conn, jid)["status"] == "done"


def new_version(conn, storage, f, data: bytes, number=2):
    vid = uuid7()
    key = f"test-worker/{vid}"
    storage.put_bytes(key, data, "image/jpeg")
    conn.execute(
        "INSERT INTO versions (id, node_id, number, object_key, size, mime, status, ready_at) "
        "VALUES (%s, %s, %s, %s, %s, 'image/jpeg', 'ready', now())",
        (vid, f.node_id, number, key, len(data)),
    )
    conn.execute("UPDATE nodes SET current_version_id = %s, size = %s WHERE id = %s", (vid, len(data), f.node_id))
    return vid


def test_extract_records_and_follows_the_current_version(conn, ctx, make_file, storage):
    f = make_file("site.jpg", geotagged_jpeg(), "image/jpeg")
    extract(conn, ctx, f.version_id)
    lat, lon, src, vid = file_location(conn, f.node_id)
    assert lat == pytest.approx(-33.8688, abs=1e-4) and lon == pytest.approx(151.1956, abs=1e-4)
    assert src == "photo" and vid == f.version_id

    # A new version without GPS: the old location goes.
    v2 = new_version(conn, storage, f, ax.jpeg_bytes((64, 48)))
    extract(conn, ctx, v2)
    assert file_location(conn, f.node_id) is None

    # Re-extracting the old version doesn't bring it back.
    extract(conn, ctx, f.version_id)
    assert file_location(conn, f.node_id) is None

    # A hand-set location is left alone throughout.
    conn.execute("INSERT INTO node_locations (node_id, source, lat, lon) VALUES (%s, 'manual', 1, 2)", (f.node_id,))
    v3 = new_version(conn, storage, f, geotagged_jpeg(lat_ref="N"), number=3)
    extract(conn, ctx, v3)
    assert file_location(conn, f.node_id)[0] == pytest.approx(33.8688, abs=1e-4)
    assert conn.execute("SELECT count(*) FROM node_locations WHERE node_id = %s", (f.node_id,)).fetchone()[0] == 2


def test_from_georeference():
    g = {"crs": "EPSG:4979", "frame": "east-north-up", "latitude": -33.8688, "longitude": 151.1956, "height": 12.5}
    assert geo.from_georeference(g) == {"lat": -33.8688, "lon": 151.1956, "from": "usd"}  # ellipsoid height not kept
    assert geo.from_georeference({**g, "frame": "fixed"}) is None
    assert geo.from_georeference({"latitude": 0, "longitude": 0}) is None  # Cesium's default origin: not located
    assert geo.from_georeference({"latitude": "x"}) is None
    assert geo.from_georeference(None) is None
