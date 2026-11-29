"""IFC models. Metadata comes from a streaming scan of the STEP text (no
dependency, bounded memory); the thumbnail is an axonometric view of the
tessellated model and needs ifcopenshell, which only the Docker image has."""

from __future__ import annotations

import math
import re
import time
from typing import Any, Callable, Iterator

import numpy as np
from PIL import Image

from .. import geo
from .render import Output, Unavailable

BLOCK = 4 * 1024 * 1024
MAX_STOREYS = 200
# The building elements worth counting, as written in STEP (upper case).
ELEMENTS = {
    "IFCWALL": "IfcWall", "IFCWALLSTANDARDCASE": "IfcWall", "IFCCURTAINWALL": "IfcCurtainWall",
    "IFCSLAB": "IfcSlab", "IFCROOF": "IfcRoof", "IFCDOOR": "IfcDoor", "IFCWINDOW": "IfcWindow",
    "IFCCOLUMN": "IfcColumn", "IFCBEAM": "IfcBeam", "IFCMEMBER": "IfcMember", "IFCPLATE": "IfcPlate",
    "IFCSTAIR": "IfcStair", "IFCSTAIRFLIGHT": "IfcStairFlight", "IFCRAMP": "IfcRamp",
    "IFCRAILING": "IfcRailing", "IFCCOVERING": "IfcCovering", "IFCFOOTING": "IfcFooting",
    "IFCPILE": "IfcPile", "IFCSPACE": "IfcSpace", "IFCFURNISHINGELEMENT": "IfcFurnishingElement",
    "IFCFURNITURE": "IfcFurniture", "IFCBUILDINGELEMENTPROXY": "IfcBuildingElementProxy",
    "IFCFLOWSEGMENT": "IfcFlowSegment", "IFCFLOWTERMINAL": "IfcFlowTerminal",
    "IFCFLOWFITTING": "IfcFlowFitting", "IFCPIPESEGMENT": "IfcPipeSegment",
    "IFCDUCTSEGMENT": "IfcDuctSegment", "IFCCABLESEGMENT": "IfcCableSegment",
}
NAMED = {"IFCPROJECT", "IFCSITE", "IFCBUILDING", "IFCBUILDINGSTOREY", "IFCSIUNIT"}
SI_PREFIX = {"MILLI": "m", "CENTI": "c", "DECI": "d", "KILO": "k"}

_RECORD = re.compile(rb"#(\d+)\s*=\s*([A-Z0-9_]+)\s*\(")
_SCHEMA = re.compile(rb"FILE_SCHEMA\s*\(\s*\(\s*'([^']*)'")
_ORIGIN = re.compile(rb"FILE_NAME\s*\((.*?)\)\s*;", re.S)


# --- STEP text --------------------------------------------------------------------


def decode_step_string(s: str) -> str:
    """STEP string escapes: '' quotes, \\X2\\hex\\X0\\ (UTF-16), \\X\\hh (Latin-1),
    \\S\\c (high half)."""

    def x2(m: re.Match) -> str:
        h = m.group(1)
        return "".join(chr(int(h[i : i + 4], 16)) for i in range(0, len(h) - len(h) % 4, 4))

    s = re.sub(r"\\X2\\([0-9A-Fa-f]*)\\X0\\", x2, s)
    s = re.sub(r"\\X\\([0-9A-Fa-f]{2})", lambda m: chr(int(m.group(1), 16)), s)
    s = re.sub(r"\\S\\(.)", lambda m: chr(ord(m.group(1)) + 128), s)
    return s.replace("''", "'")


def split_args(text: str) -> list[str]:
    """Top-level attributes of a STEP record's argument list."""
    out, depth, cur, i, n = [], 0, [], 0, len(text)
    while i < n:
        c = text[i]
        if c == "'":
            j = i + 1
            while j < n:
                if text[j] == "'" and j + 1 < n and text[j + 1] == "'":
                    j += 2
                    continue
                if text[j] == "'":
                    break
                j += 1
            cur.append(text[i : j + 1])
            i = j + 1
            continue
        if c == "(":
            depth += 1
        elif c == ")":
            if depth == 0:
                break
            depth -= 1
        elif c == "," and depth == 0:
            out.append("".join(cur).strip())
            cur = []
            i += 1
            continue
        cur.append(c)
        i += 1
    out.append("".join(cur).strip())
    return out


def _str(arg: str) -> str | None:
    if len(arg) >= 2 and arg[0] == "'" and arg[-1] == "'":
        return decode_step_string(arg[1:-1]).strip() or None
    return None


def _num(arg: str) -> float | None:
    try:
        return float(arg)
    except ValueError:
        return None


def _blocks(path: str) -> Iterator[bytes]:
    """The file in ~4 MB pieces cut just before a line starting a new record,
    so each piece holds whole records."""
    carry = b""
    with open(path, "rb") as fh:
        while True:
            block = fh.read(BLOCK)
            if not block:
                if carry:
                    yield carry
                return
            data = carry + block
            cut = data.rfind(b"\n#")
            if cut <= 0:
                carry = data
                continue
            yield data[:cut]
            carry = data[cut + 1 :]


def scan(path: str) -> dict[str, Any]:
    """Schema, project/site/building names, storeys (name + elevation), length
    unit and element counts, reading the file once in fixed-size blocks."""
    meta: dict[str, Any] = {"format": "ifc"}
    counts: dict[str, int] = {}
    storeys: list[dict[str, Any]] = []
    entities = 0
    head = True
    for block in _blocks(path):
        if head:
            head = False
            if m := _SCHEMA.search(block):
                meta["schema"] = m.group(1).decode("ascii", "replace")
            if m := _ORIGIN.search(block):
                args = split_args(m.group(1).decode("latin-1"))
                if len(args) > 5 and (app := _str(args[5])):
                    meta["application"] = app[:200]
        for m in _RECORD.finditer(block):
            entities += 1
            name = m.group(2).decode("ascii")
            if label := ELEMENTS.get(name):
                counts[label] = counts.get(label, 0) + 1
            if name not in NAMED:
                continue
            end = block.find(b");", m.end())  # split_args stops at the closing paren anyway
            args = split_args(block[m.end() : end + 1 if end != -1 else None].decode("latin-1"))
            if name == "IFCSIUNIT":
                if len(args) > 3 and args[1] == ".LENGTHUNIT." and "length_unit" not in meta:
                    prefix = SI_PREFIX.get(args[2].strip("."), "")
                    meta["length_unit"] = prefix + ("m" if args[3] == ".METRE." else args[3].strip(".").lower())
            elif name == "IFCBUILDINGSTOREY":
                if len(storeys) < MAX_STOREYS:
                    storeys.append({"name": _str(args[2]) if len(args) > 2 else None,
                                    "elevation": _num(args[9]) if len(args) > 9 else None})
            else:
                if name == "IFCSITE" and "location" not in meta and (loc := geo.from_ifc_site(args)):
                    meta["location"] = loc
                key = {"IFCPROJECT": "project", "IFCSITE": "site", "IFCBUILDING": "building"}[name]
                if key not in meta and len(args) > 2 and (v := _str(args[2])):
                    meta[key] = v[:500]
    storeys.sort(key=lambda s: (s["elevation"] is None, s["elevation"] or 0))
    meta["storeys"] = storeys
    meta["elements"] = dict(sorted(counts.items(), key=lambda kv: -kv[1]))
    meta["entities"] = entities
    return meta


# --- geometry ---------------------------------------------------------------------

SKIP_TYPES = {"IfcOpeningElement", "IfcSpace", "IfcAnnotation", "IfcGrid", "IfcVirtualElement", "IfcSite"}
COLOURS = {
    "IfcWall": (214, 210, 200), "IfcWallStandardCase": (214, 210, 200), "IfcCurtainWall": (150, 190, 215),
    "IfcSlab": (175, 172, 165), "IfcRoof": (170, 95, 75), "IfcWindow": (130, 180, 215),
    "IfcDoor": (160, 120, 80), "IfcColumn": (190, 190, 190), "IfcBeam": (165, 165, 170),
    "IfcPlate": (150, 190, 215), "IfcStair": (190, 180, 160), "IfcRailing": (110, 110, 115),
    "IfcFurnishingElement": (200, 170, 120), "IfcFurniture": (200, 170, 120),
}
DEFAULT_COLOUR = (200, 196, 188)
LIGHT = (0.35, -0.55, 0.76)  # from above, front-right


class TriangleSample:
    """Keeps at most ``limit`` triangles from a stream of shapes: when full it
    drops every other triangle and halves the rate for what follows, so a huge
    model is thinned evenly instead of being cut off."""

    def __init__(self, limit: int):
        self.limit = limit
        self.keep_every = 1
        self.seen = 0
        self.tris: list[tuple[tuple[float, float, float], ...]] = []
        self.colours: list[tuple[int, int, int]] = []

    def add(self, tri, colour) -> None:
        self.seen += 1
        if self.seen % self.keep_every:
            return
        self.tris.append(tri)
        self.colours.append(colour)
        if len(self.tris) >= self.limit:
            self.tris = self.tris[::2]
            self.colours = self.colours[::2]
            self.keep_every *= 2


def render_triangles(tris, colours, px: int, stop: Callable[[], bool] = lambda: False) -> Image.Image | None:
    """Axonometric view (from the south-east, 30 degrees up), flat shaded, on a
    transparent background. A z-buffer at twice the size, then downscaled, so
    big faces overlap correctly and edges are smooth. ``stop`` ends drawing
    early (the time budget)."""
    if len(tris) == 0:
        return None
    phi, el = math.radians(-45), math.radians(30)
    view = np.array([math.cos(el) * math.cos(phi), math.cos(el) * math.sin(phi), math.sin(el)])  # towards the viewer
    right = np.array([-math.sin(phi), math.cos(phi), 0.0])
    up = np.cross(view, right)

    t = np.asarray(tris, dtype=np.float64).reshape(-1, 3, 3)
    nrm = np.cross(t[:, 1] - t[:, 0], t[:, 2] - t[:, 0])
    nrm /= np.maximum(np.linalg.norm(nrm, axis=1), 1e-12)[:, None]
    nrm[nrm @ view < 0] *= -1  # two-sided: light the face we see
    shade = 0.55 + 0.45 * np.clip(nrm @ np.asarray(LIGHT), 0, None)
    fill = np.clip(np.asarray(colours, dtype=np.float64) * shade[:, None], 0, 255).astype(np.uint8)

    sx, sy, depth = t @ right, t @ up, t @ view  # (n, 3) each
    x0, x1, y0, y1 = sx.min(), sx.max(), sy.min(), sy.max()
    size = 2 * px
    scale = size * 0.94 / (max(x1 - x0, y1 - y0) or 1.0)
    w, h = max(2, int((x1 - x0) * scale + size * 0.06)), max(2, int((y1 - y0) * scale + size * 0.06))
    sx = (sx - x0) * scale + (w - (x1 - x0) * scale) / 2
    sy = h - ((sy - y0) * scale + (h - (y1 - y0) * scale) / 2)

    zbuf = np.full((h, w), -np.inf)
    rgba = np.zeros((h, w, 4), dtype=np.uint8)
    for i in range(len(t)):
        if i % 2048 == 0 and stop():
            break
        (ax, bx, cx), (ay, by, cy) = sx[i], sy[i]
        den = (by - cy) * (ax - cx) + (cx - bx) * (ay - cy)
        if abs(den) < 1e-9:  # edge-on
            continue
        lx, hx = max(int(min(ax, bx, cx)), 0), min(int(max(ax, bx, cx)) + 1, w)
        ly, hy = max(int(min(ay, by, cy)), 0), min(int(max(ay, by, cy)) + 1, h)
        if lx >= hx or ly >= hy:
            continue
        X, Y = np.meshgrid(np.arange(lx, hx) + 0.5, np.arange(ly, hy) + 0.5)
        w0 = ((by - cy) * (X - cx) + (cx - bx) * (Y - cy)) / den
        w1 = ((cy - ay) * (X - cx) + (ax - cx) * (Y - cy)) / den
        w2 = 1 - w0 - w1
        z = w0 * depth[i, 0] + w1 * depth[i, 1] + w2 * depth[i, 2]
        zb = zbuf[ly:hy, lx:hx]
        hit = (w0 >= -1e-6) & (w1 >= -1e-6) & (w2 >= -1e-6) & (z > zb)
        zb[hit] = z[hit]
        rgba[ly:hy, lx:hx][hit] = (*fill[i], 255)
    im = Image.fromarray(rgba, "RGBA")
    return im.resize((max(1, w // 2), max(1, h // 2)), Image.Resampling.LANCZOS)


def _geometry(path: str, limit: int, until: float) -> TriangleSample:
    try:
        import ifcopenshell
        import ifcopenshell.geom
    except ImportError as exc:
        raise Unavailable("IFC thumbnails need ifcopenshell") from exc

    model = ifcopenshell.open(path)
    settings = ifcopenshell.geom.settings()
    try:
        settings.set("use-world-coords", True)
    except Exception:
        settings.set(settings.USE_WORLD_COORDS, True)
    skip = [e for t in SKIP_TYPES for e in _by_type(model, t)]
    try:
        it = ifcopenshell.geom.iterator(settings, model, 1, exclude=skip)
    except TypeError:
        it = ifcopenshell.geom.iterator(settings, model, 1)
    sample = TriangleSample(limit)
    if not it.initialize():
        return sample
    while time.monotonic() < until:
        shape = it.get()
        kind = getattr(shape, "type", "")
        if kind not in SKIP_TYPES:
            g = shape.geometry
            v, f = g.verts, g.faces
            colour = COLOURS.get(kind, DEFAULT_COLOUR)
            for i in range(0, len(f) - 2, 3):
                a, b, c = f[i] * 3, f[i + 1] * 3, f[i + 2] * 3
                sample.add(((v[a], v[a + 1], v[a + 2]), (v[b], v[b + 1], v[b + 2]), (v[c], v[c + 1], v[c + 2])), colour)
        if not it.next():
            break
    return sample


def _by_type(model, t: str) -> list:
    try:
        return list(model.by_type(t))
    except Exception:  # not in this schema
        return []


def render_ifc(path: str, out: Output) -> None:
    out.metadata = scan(path)
    # Tessellation gets 60% of what's left; drawing the rest.
    sample = _geometry(path, limit=150_000, until=time.monotonic() + out.remaining() * 0.6)
    im = render_triangles(sample.tris, sample.colours, out.thumbnail_px, stop=lambda: out.expired)
    if im is None:
        out.note = "IFC has no visible geometry"
        return
    out.image("thumbnail", im, out.thumbnail_px)
