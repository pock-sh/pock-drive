"""Point clouds: LAS/LAZ (laspy + lazrs) and E57 (metadata from its XML
section in pure Python; points via pye57, which only the Docker image has).

The thumbnail is a top-down view: each cell shows its highest point, in the
scan's own colour when it has one, else coloured by height and shaded by
density. Points are read as a bounded sample (windows spread through a LAS
file, every k-th point of an E57), so a billion-point cloud costs the same
memory as a small one."""

from __future__ import annotations

import math
import os
import struct
import xml.etree.ElementTree as ET
from datetime import date
from typing import Any

import numpy as np
from PIL import Image, ImageFilter

from .render import Output, Unavailable

SAMPLE = 3_000_000  # points kept for drawing
WINDOWS = 96  # LAS: evenly spaced runs the sample is read from
CHUNK = 1_000_000
MAX_SCAN_NAMES = 50
# Height ramp (blue - cyan - green - yellow - red), a coarse "turbo".
RAMP = np.array(
    [(48, 18, 59), (65, 120, 240), (30, 200, 200), (120, 240, 90), (250, 200, 50), (230, 80, 20), (150, 20, 10)],
    dtype=np.float64,
)


class Sample:
    """Collects x/y/z (and 8-bit colour when every chunk has it)."""

    def __init__(self):
        self.xyz: list[np.ndarray] = []
        self.rgb: list[np.ndarray] | None = []
        self.count = 0

    def add(self, xyz: np.ndarray, rgb: np.ndarray | None = None) -> None:
        if len(xyz) == 0:
            return
        self.xyz.append(np.asarray(xyz, dtype=np.float64))
        if rgb is None or self.rgb is None:
            self.rgb = None
        else:
            self.rgb.append(rgb)
        self.count += len(xyz)

    def arrays(self) -> tuple[np.ndarray, np.ndarray | None]:
        xyz = np.concatenate(self.xyz) if self.xyz else np.empty((0, 3))
        rgb = np.concatenate(self.rgb) if self.rgb else None
        return xyz, rgb


def to_8bit(channels: np.ndarray) -> np.ndarray:
    """LAS colour is nominally 16-bit, but plenty of writers store 0-255."""
    channels = np.asarray(channels)
    peak = int(channels.max()) if channels.size else 0
    if peak > 255:
        channels = channels >> 8 if np.issubdtype(channels.dtype, np.integer) else channels / 256
    return np.clip(channels, 0, 255).astype(np.uint8)


def top_down(xyz: np.ndarray, rgb: np.ndarray | None, px: int) -> Image.Image | None:
    """RGBA image (transparent where empty) of the highest point per cell."""
    if len(xyz) == 0:
        return None
    x, y, z = xyz[:, 0], xyz[:, 1], xyz[:, 2]
    finite = np.isfinite(x) & np.isfinite(y) & np.isfinite(z)
    # Ignore the stray 0.05% at either end so a few far-off points don't shrink the cloud.
    lo_x, hi_x = np.quantile(x[finite], [0.0005, 0.9995])
    lo_y, hi_y = np.quantile(y[finite], [0.0005, 0.9995])
    keep = finite & (x >= lo_x) & (x <= hi_x) & (y >= lo_y) & (y <= hi_y)
    x, y, z = x[keep], y[keep], z[keep]
    if rgb is not None:
        rgb = rgb[keep]
    if len(x) == 0:
        return None
    span = max(hi_x - lo_x, hi_y - lo_y) or 1.0
    w = max(1, int(round(px * (hi_x - lo_x) / span)))
    h = max(1, int(round(px * (hi_y - lo_y) / span)))
    ix = np.clip(((x - lo_x) / span * px).astype(np.int64), 0, w - 1)
    iy = np.clip(h - 1 - ((y - lo_y) / span * px).astype(np.int64), 0, h - 1)
    cell = iy * w + ix
    order = np.lexsort((z, cell))  # by cell, then height
    cells = cell[order]
    last = np.r_[cells[1:] != cells[:-1], True]  # the highest point of each cell
    top, top_cells = order[last], cells[last]
    if rgb is not None:
        colour = rgb[top].astype(np.float64)
    else:
        z_lo, z_hi = np.quantile(z, [0.02, 0.98])
        t = np.clip((z[top] - z_lo) / ((z_hi - z_lo) or 1.0), 0, 1) * (len(RAMP) - 1)
        stops = np.arange(len(RAMP))
        colour = np.stack([np.interp(t, stops, RAMP[:, c]) for c in range(3)], axis=1)
        counts = np.bincount(cell, minlength=w * h)[top_cells]
        density = np.log1p(counts) / math.log1p(max(1, counts.max()))
        colour *= (0.6 + 0.4 * density)[:, None]
    pixels = np.zeros((w * h, 4), dtype=np.uint8)
    pixels[top_cells, :3] = np.clip(colour, 0, 255).astype(np.uint8)
    pixels[top_cells, 3] = 255
    im = Image.fromarray(pixels.reshape(h, w, 4), "RGBA")
    # Close the pinholes between sparse points without blurring real detail.
    return Image.alpha_composite(im.filter(ImageFilter.MaxFilter(3)), im)


def _draw(sample: Sample, out: Output) -> None:
    xyz, rgb = sample.arrays()
    for kind, px in (("preview", min(out.preview_px, 1600)), ("thumbnail", out.thumbnail_px)):
        im = top_down(xyz, rgb, px)
        if im is None:
            out.note = "point cloud has no points"
            return
        out.image(kind, im, px, quality=82 if kind == "preview" else 80)


def _rounded(values) -> list[float]:
    return [round(float(v), 4) for v in values]


# --- LAS / LAZ ----------------------------------------------------------------------

GEOKEY_PROJECTED, GEOKEY_GEOGRAPHIC, GEOKEY_VERTICAL = 3072, 2048, 4096


def las_crs(header) -> dict[str, Any] | None:
    """EPSG codes from GeoTIFF keys, or the OGC WKT, without pyproj."""
    vlrs = list(header.vlrs) + list(header.evlrs or [])
    crs: dict[str, Any] = {}
    for vlr in vlrs:
        if type(vlr).__name__ == "WktCoordinateSystemVlr" and getattr(vlr, "string", ""):
            wkt = vlr.string.strip()
            crs["wkt"] = wkt[:4000]
            if name := _wkt_name(wkt):
                crs["name"] = name
        elif type(vlr).__name__ == "GeoKeyDirectoryVlr":
            for key in vlr.geo_keys:
                if key.tiff_tag_location == 0 and 1024 <= key.value_offset <= 32766:
                    if key.id == GEOKEY_PROJECTED or (key.id == GEOKEY_GEOGRAPHIC and "epsg" not in crs):
                        crs["epsg"] = int(key.value_offset)
                    elif key.id == GEOKEY_VERTICAL:
                        crs["vertical_epsg"] = int(key.value_offset)
    return crs or None


def _wkt_name(wkt: str) -> str | None:
    start = wkt.find('"')
    end = wkt.find('"', start + 1)
    return wkt[start + 1 : end] if 0 <= start < end else None


def _text(v: Any) -> str:
    if isinstance(v, bytes):
        v = v.decode("ascii", "replace")
    return str(v or "").replace("\x00", "").strip()


def las_metadata(header) -> dict[str, Any]:
    dims = set(header.point_format.dimension_names)
    meta: dict[str, Any] = {
        "format": "laz" if header.are_points_compressed else "las",
        "version": f"{header.version.major}.{header.version.minor}",
        "point_format": header.point_format.id,
        "point_count": int(header.point_count),
        "bounds": {"min": _rounded(header.mins), "max": _rounded(header.maxs)},
        "has_color": {"red", "green", "blue"} <= dims,
    }
    if crs := las_crs(header):
        meta["crs"] = crs
    if software := _text(header.generating_software):
        meta["software"] = software
    if isinstance(header.creation_date, date):
        meta["created"] = header.creation_date.isoformat()
    return meta


def _las_chunk(points, colour: bool, sample: Sample) -> None:
    xyz = np.column_stack((np.asarray(points.x), np.asarray(points.y), np.asarray(points.z)))
    rgb = None
    if colour:
        rgb = np.column_stack(
            (np.asarray(points.red), np.asarray(points.green), np.asarray(points.blue))
        )
    sample.add(xyz, rgb)


def check_las_header(path: str) -> None:
    """Refuse a header whose counts don't fit the file before laspy trusts
    them (a corrupt VLR count or point count otherwise means a long, futile read)."""
    size = os.path.getsize(path)
    with open(path, "rb") as fh:
        head = fh.read(375)
    if len(head) < 227 or head[:4] != b"LASF" or head[24] != 1 or head[25] > 4:
        raise ValueError("not a LAS file")
    header_size, data_offset, vlrs = struct.unpack_from("<HII", head, 94)
    point_format, record_length, legacy_count = struct.unpack_from("<BHI", head, 104)
    count = struct.unpack_from("<Q", head, 247)[0] if head[25] >= 4 and len(head) >= 255 else legacy_count
    if header_size < 227 or data_offset > size or header_size + vlrs * 54 > data_offset:
        raise ValueError("LAS header doesn't fit the file")
    compressed = point_format & 0xC0
    if not compressed and data_offset + count * record_length > size:
        raise ValueError("LAS point count doesn't fit the file")


def render_las(path: str, out: Output) -> None:
    import laspy

    check_las_header(path)
    with laspy.open(path) as reader:
        meta = las_metadata(reader.header)
        out.metadata = meta
        n, colour = meta["point_count"], meta["has_color"]
        if n == 0:
            out.note = "point cloud has no points"
            return
        sample = Sample()
        if n <= SAMPLE:
            for points in reader.chunk_iterator(CHUNK):
                _las_chunk(points, colour, sample)
                if out.expired:
                    break
        else:
            per, step = SAMPLE // WINDOWS, n // WINDOWS
            for w in range(WINDOWS):
                if out.expired:
                    break
                reader.seek(w * step)
                _las_chunk(reader.read_points(per), colour, sample)
    if sample.rgb:
        sample.rgb = [to_8bit(np.concatenate(sample.rgb))]
    meta["sampled_points"] = sample.count
    _draw(sample, out)


# --- E57 ----------------------------------------------------------------------------


def _read_logical(fh, physical: int, length: int, page: int = 1024) -> bytes:
    """E57 stores data in pages that end in a 4-byte CRC; read ``length``
    logical bytes starting at a physical offset, skipping the CRCs."""
    payload = page - 4
    out = bytearray()
    while len(out) < length:
        start, within = physical - physical % page, physical % page
        if within >= payload:
            physical = start + page
            continue
        fh.seek(physical)
        chunk = fh.read(min(payload - within, length - len(out)))
        if not chunk:
            break
        out += chunk
        physical = start + page
    return bytes(out)


def e57_xml(path: str, limit: int = 64 * 1024 * 1024) -> ET.Element:
    with open(path, "rb") as fh:
        head = fh.read(48)
        sig, _major, _minor, _length, xml_offset, xml_length, page = struct.unpack("<8sIIQQQQ", head)
        if sig != b"ASTM-E57":
            raise ValueError("not an E57 file")
        if xml_length > limit:
            raise ValueError("E57 XML section too large")
        return ET.fromstring(_read_logical(fh, xml_offset, xml_length, page or 1024))


def _local(tag: str) -> str:
    return tag.rsplit("}", 1)[-1]


def _child(el: ET.Element | None, name: str) -> ET.Element | None:
    if el is None:
        return None
    for c in el:
        if _local(c.tag) == name:
            return c
    return None


def _float(el: ET.Element | None, name: str, default: float = 0.0) -> float:
    c = _child(el, name)
    try:
        return float((c.text or "").strip()) if c is not None and (c.text or "").strip() else default
    except ValueError:
        return default


def _string(el: ET.Element | None, name: str) -> str:
    c = _child(el, name)
    return (c.text or "").strip() if c is not None else ""


def quaternion_matrix(w: float, x: float, y: float, z: float) -> np.ndarray:
    n = math.sqrt(w * w + x * x + y * y + z * z) or 1.0
    w, x, y, z = w / n, x / n, y / n, z / n
    return np.array([
        [1 - 2 * (y * y + z * z), 2 * (x * y - z * w), 2 * (x * z + y * w)],
        [2 * (x * y + z * w), 1 - 2 * (x * x + z * z), 2 * (y * z - x * w)],
        [2 * (x * z - y * w), 2 * (y * z + x * w), 1 - 2 * (x * x + y * y)],
    ])


def _pose(scan: ET.Element) -> tuple[np.ndarray, np.ndarray]:
    pose = _child(scan, "pose")
    rot, tr = _child(pose, "rotation"), _child(pose, "translation")
    r = quaternion_matrix(_float(rot, "w", 1.0), _float(rot, "x"), _float(rot, "y"), _float(rot, "z")) if rot is not None else np.eye(3)
    t = np.array([_float(tr, "x"), _float(tr, "y"), _float(tr, "z")])
    return r, t


def e57_metadata(root: ET.Element) -> dict[str, Any]:
    meta: dict[str, Any] = {"format": "e57"}
    scans = [c for c in (_child(root, "data3D") or [])]
    names, total, lo, hi = [], 0, None, None
    fields: set[str] = set()
    for scan in scans:
        points = _child(scan, "points")
        if points is not None:
            total += int(points.get("recordCount", "0") or 0)
            fields |= {_local(c.tag) for c in (_child(points, "prototype") or [])}
        if (name := _string(scan, "name")) and len(names) < MAX_SCAN_NAMES:
            names.append(name)
        bounds = _child(scan, "cartesianBounds")
        if bounds is not None:
            r, t = _pose(scan)
            corners = np.array([
                (_float(bounds, f"x{a}"), _float(bounds, f"y{b}"), _float(bounds, f"z{c}"))
                for a in ("Minimum", "Maximum") for b in ("Minimum", "Maximum") for c in ("Minimum", "Maximum")
            ]) @ r.T + t
            lo = corners.min(axis=0) if lo is None else np.minimum(lo, corners.min(axis=0))
            hi = corners.max(axis=0) if hi is None else np.maximum(hi, corners.max(axis=0))
    meta["scans"] = len(scans)
    meta["point_count"] = total
    if names:
        meta["scan_names"] = names
    if lo is not None:
        meta["bounds"] = {"min": _rounded(lo), "max": _rounded(hi)}
    meta["has_color"] = {"colorRed", "colorGreen", "colorBlue"} <= fields
    meta["has_intensity"] = "intensity" in fields
    if crs := _string(root, "coordinateMetadata"):
        meta["crs"] = {"wkt": crs[:4000]}
        if name := _wkt_name(crs):
            meta["crs"]["name"] = name
    images = _child(root, "images2D")
    meta["images"] = len(list(images)) if images is not None else 0
    return meta


def _e57_points(path: str, total: int, out: Output) -> Sample:
    try:
        import pye57
    except ImportError as exc:
        raise Unavailable("E57 thumbnails need pye57") from exc

    every = max(1, math.ceil(total / SAMPLE))
    sample = Sample()
    e57 = pye57.E57(path)
    try:
        for i in range(e57.scan_count):
            if out.expired:
                break
            header = e57.get_header(i)
            fields = set(header.point_fields)
            if {"cartesianX", "cartesianY", "cartesianZ"} <= fields:
                coords, invalid = ["cartesianX", "cartesianY", "cartesianZ"], "cartesianInvalidState"
            elif {"sphericalRange", "sphericalAzimuth", "sphericalElevation"} <= fields:
                coords, invalid = ["sphericalRange", "sphericalAzimuth", "sphericalElevation"], "sphericalInvalidState"
            else:
                continue
            colour = ["colorRed", "colorGreen", "colorBlue"] if {"colorRed", "colorGreen", "colorBlue"} <= fields else []
            names = coords + colour + ([invalid] if invalid in fields else [])
            data, buffers = e57.make_buffers(names, min(CHUNK, max(1, header.point_count)))
            r, t = np.asarray(header.rotation_matrix), np.asarray(header.translation)
            reader = header.points.reader(buffers)
            try:
                while not out.expired:
                    got = reader.read()
                    if got == 0:
                        break
                    sl = slice(0, got, every)
                    a, b, c = (np.array(data[k][sl], dtype=np.float64) for k in coords)
                    ok = np.ones(len(a), dtype=bool)
                    if invalid in data:
                        ok = np.asarray(data[invalid][sl]) == 0
                    if coords[0] == "sphericalRange":
                        a, b, c = a * np.cos(c) * np.cos(b), a * np.cos(c) * np.sin(b), a * np.sin(c)
                    xyz = np.column_stack((a, b, c))[ok] @ r.T + t
                    rgb = np.column_stack([np.asarray(data[k][sl])[ok] for k in colour]) if colour else None
                    sample.add(xyz, rgb)
            finally:
                reader.close()
    finally:
        e57.close()
    if sample.rgb:
        sample.rgb = [to_8bit(np.concatenate(sample.rgb))]
    return sample


def render_e57(path: str, out: Output) -> None:
    meta = e57_metadata(e57_xml(path))
    out.metadata = meta
    if meta["point_count"] == 0:
        out.note = "point cloud has no points"
        return
    sample = _e57_points(path, meta["point_count"], out)
    meta["sampled_points"] = sample.count
    _draw(sample, out)
