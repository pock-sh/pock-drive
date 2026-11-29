"""Where a file says it is: a photo's GPS, a video's location tag, an IFC
model's site, a USD scene's Cesium georeference. Each reader returns ``{"lat", "lon", "alt"?, "from"}`` (WGS 84
degrees) or None. The extract job records it for the drive's map
(``node_locations``, source 'file'); a location set by hand wins over it.

Defaults that mean "not set" are dropped: (0, 0), and what exporters write
when nobody located the model."""

from __future__ import annotations

import math
import re
from typing import Any

import psycopg

GPS_IFD = 0x8825
_LAT_REF, _LAT, _LON_REF, _LON, _ALT_REF, _ALT = 1, 2, 3, 4, 5, 6


def _point(lat: float, lon: float, alt: float | None, source: str) -> dict[str, Any] | None:
    if not (math.isfinite(lat) and math.isfinite(lon)) or not (-90 <= lat <= 90 and -180 <= lon <= 180):
        return None
    if abs(lat) < 1e-6 and abs(lon) < 1e-6:
        return None
    out: dict[str, Any] = {"lat": round(lat, 7), "lon": round(lon, 7), "from": source}
    if alt is not None and math.isfinite(alt) and -12000 < alt < 100000:
        out["alt"] = round(alt, 2)
    return out


def _ratio(v: Any) -> float:
    if isinstance(v, tuple) and len(v) == 2:  # older Pillow: (num, den)
        return v[0] / v[1] if v[1] else math.nan
    return float(v)


def _dms(v: Any) -> float:
    if isinstance(v, (tuple, list)):
        parts = [_ratio(x) for x in v][:3]
        while len(parts) < 3:
            parts.append(0.0)
        d, m, s = parts
        return d + m / 60 + s / 3600
    return _ratio(v)


def from_exif(exif) -> dict[str, Any] | None:
    """GPS from a Pillow ``Image.Exif`` (JPEG, HEIC, TIFF, most raws)."""
    try:
        gps = exif.get_ifd(GPS_IFD)
    except Exception:
        return None
    if not gps or _LAT not in gps or _LON not in gps:
        return None
    try:
        lat, lon = _dms(gps[_LAT]), _dms(gps[_LON])
        if str(gps.get(_LAT_REF, "N")).strip("\x00 ").upper().startswith("S"):
            lat = -lat
        if str(gps.get(_LON_REF, "E")).strip("\x00 ").upper().startswith("W"):
            lon = -lon
        alt = None
        if _ALT in gps:
            alt = _ratio(gps[_ALT])
            ref = gps.get(_ALT_REF, 0)
            if ref in (1, b"\x01"):
                alt = -alt
    except (TypeError, ValueError, ZeroDivisionError):
        return None
    return _point(lat, lon, alt, "photo")


# ISO 6709 as phones write it: "+37.3318-122.0312+012.345/" (degrees; the
# altitude and the CRS suffix are optional).
_ISO6709 = re.compile(r"^\s*([+-]\d{1,2}(?:\.\d+)?)([+-]\d{1,3}(?:\.\d+)?)([+-]\d+(?:\.\d+)?)?(?:CRS[^/]*)?/?\s*$")


def from_iso6709(text: str | None) -> dict[str, Any] | None:
    if not text:
        return None
    m = _ISO6709.match(text)
    if not m:
        return None
    lat, lon = float(m.group(1)), float(m.group(2))
    alt = float(m.group(3)) if m.group(3) else None
    return _point(lat, lon, alt, "video")


VIDEO_TAGS = ("com.apple.quicktime.location.ISO6709", "location", "location-eng")


def from_video_tags(tags: dict[str, Any] | None) -> dict[str, Any] | None:
    """A video's container tags, as ffprobe reports them."""
    if not tags:
        return None
    for k in VIDEO_TAGS:
        if p := from_iso6709(str(tags.get(k) or "")):
            return p
    return None


def _compound(arg: str) -> float | None:
    """An IfcCompoundPlaneAngleMeasure: (degrees, minutes, seconds[,
    millionths of a second]), every part carrying the sign."""
    arg = arg.strip()
    if not (arg.startswith("(") and arg.endswith(")")):
        return None
    try:
        parts = [int(x) for x in arg[1:-1].split(",") if x.strip()]
    except ValueError:
        return None
    if not 3 <= len(parts) <= 4:
        return None
    d, m, s = parts[:3]
    us = parts[3] if len(parts) == 4 else 0
    return d + m / 60 + (s + us / 1e6) / 3600


def from_ifc_site(args: list[str]) -> dict[str, Any] | None:
    """IFCSITE's RefLatitude, RefLongitude, RefElevation (attributes 9-11)."""
    if len(args) < 11:
        return None
    lat, lon = _compound(args[9]), _compound(args[10])
    if lat is None or lon is None:
        return None
    alt = None
    if len(args) > 11:
        try:
            alt = float(args[11])
        except ValueError:
            alt = None
    return _point(lat, lon, alt, "ifc")


def from_georeference(g: Any) -> dict[str, Any] | None:
    """rosetta's ``usd.georeference`` (a CesiumGeoreferencePrim): the WGS 84
    point the scene's origin sits on, its axes east-north-up. The map stands
    the model there by its own origin, unturned. Its height is above the
    ellipsoid, not the ground, so it isn't kept."""
    if not isinstance(g, dict) or g.get("frame", "east-north-up") != "east-north-up":
        return None
    try:
        lat, lon = float(g["latitude"]), float(g["longitude"])
    except (KeyError, TypeError, ValueError):
        return None
    return _point(lat, lon, None, "usd")


def record(conn: psycopg.Connection, node_id, version_id, loc: dict[str, Any] | None) -> None:
    """Keep the node's file location in step with its current version: set
    when this version says where it is, removed when it doesn't. A
    re-extract of an older version changes nothing."""
    current = conn.execute(
        "SELECT 1 FROM nodes WHERE id = %s AND current_version_id = %s", (node_id, version_id)
    ).fetchone()
    if current is None:
        return
    if loc is None:
        conn.execute("DELETE FROM node_locations WHERE node_id = %s AND source = 'file'", (node_id,))
        return
    conn.execute(
        "INSERT INTO node_locations (node_id, source, lat, lon, alt, read_from, version_id) "
        "VALUES (%s, 'file', %s, %s, %s, %s, %s) "
        "ON CONFLICT (node_id, source) DO UPDATE SET lat = EXCLUDED.lat, lon = EXCLUDED.lon, alt = EXCLUDED.alt, "
        "read_from = EXCLUDED.read_from, version_id = EXCLUDED.version_id, updated_at = now()",
        (node_id, loc["lat"], loc["lon"], loc.get("alt"), loc["from"], version_id),
    )
