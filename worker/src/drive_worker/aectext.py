"""Searchable text from drawings and building models, read as streams (bounded
memory, any size):

- DXF: TEXT/MTEXT, attribute values (title blocks: "DRAWING_NO: A-101"),
  dimension overrides, multileader text, layer and block names. DWG gets the
  same after the preview's LibreDWG conversion.
- IFC: project/building/site names and address, storeys, spaces (number and
  name), door/window types, materials, zones and text-valued properties.

Each returns ``(section, text)`` pairs; the caller splits them into chunks."""

from __future__ import annotations

import re
import time
from collections import Counter
from typing import Iterator

# Stop collecting new distinct strings past this many per section (a drawing
# with 100k unique labels says what it is long before that).
MAX_ITEMS = 20_000
MAX_ITEM_CHARS = 2000

_UNICODE_ESC = re.compile(r"\\U\+([0-9A-Fa-f]{4})")


_PERCENT = {"%%c": "Ø", "%%d": "°", "%%p": "±", "%%u": "", "%%o": "", "%%%": "%"}


def _dxf_unescape(s: str) -> str:
    s = _UNICODE_ESC.sub(lambda m: chr(int(m.group(1), 16)), s)
    return re.sub(r"%%[cdpuo%]", lambda m: _PERCENT[m.group(0).lower()], s, flags=re.I)


def _plain_mtext(s: str) -> str:
    try:
        from ezdxf.tools.text import plain_mtext

        return plain_mtext(s, split=False)
    except Exception:  # ezdxf missing or text it can't parse: strip the obvious codes
        s = re.sub(r"\\[ACcFfHhQTWp][^;\\]*;", "", s)
        s = s.replace("\\P", "\n").replace("\\~", " ")
        return re.sub(r"[{}]|\\[LlOoKk]", "", s)


def _dxf_pairs(path: str, deadline: float) -> Iterator[tuple[str, str]]:
    with open(path, "rb") as fh:
        if fh.read(22).startswith(b"AutoCAD Binary DXF"):
            raise ValueError("binary DXF")
        fh.seek(0)
        n = 0
        while True:
            code = fh.readline()
            value = fh.readline()
            if not code or not value and not code.strip():
                return
            n += 1
            if n % 50_000 == 0 and time.monotonic() > deadline:
                return
            raw = value.rstrip(b"\r\n")
            try:
                text = raw.decode("utf-8")
            except UnicodeDecodeError:
                text = raw.decode("cp1252", "replace")
            yield code.strip().decode("ascii", "replace"), text


class _Seen:
    def __init__(self) -> None:
        self.items: list[str] = []
        self.keys: set[str] = set()

    def add(self, s: str) -> None:
        s = re.sub(r"[ \t]+", " ", s).strip()[:MAX_ITEM_CHARS]
        if not s or len(self.items) >= MAX_ITEMS:
            return
        key = s.lower()
        if key not in self.keys:
            self.keys.add(key)
            self.items.append(s)


SKIP_LAYERS = {"0", "defpoints"}
TEXT_ENTITIES = {"TEXT", "MTEXT", "ATTRIB", "ATTDEF", "DIMENSION", "MULTILEADER", "MLEADER"}


def dxf_text(path: str, budget: float = 120.0) -> list[tuple[str, str]]:
    """Text, title-block attributes, layer and block names of an ASCII DXF."""
    deadline = time.monotonic() + budget
    texts, attrs, layers, blocks = _Seen(), _Seen(), _Seen(), _Seen()
    inserts: Counter[str] = Counter()
    section = None
    entity: str | None = None
    fields: dict[str, list[str]] = {}
    expect_section = False
    insert_name: str | None = None
    insert_attrs: list[str] = []

    def flush_insert() -> None:
        nonlocal insert_name, insert_attrs
        if insert_name is not None and insert_attrs:
            prefix = "" if insert_name.startswith("*") else f"{insert_name}: "
            attrs.add(prefix + "; ".join(insert_attrs))
        insert_name, insert_attrs = None, []

    def finish() -> None:
        """Record what the entity that just ended said."""
        nonlocal insert_name
        if entity is None:
            return
        first = lambda c: (fields.get(c) or [""])[0]  # noqa: E731
        if section == "TABLES" and entity == "LAYER":
            name = first("2")
            if name and name.lower() not in SKIP_LAYERS:
                layers.add(name)
        elif section == "BLOCKS" and entity == "BLOCK":
            name = first("2")
            if name and not name.startswith("*"):
                blocks.add(name)
        elif entity == "INSERT":
            flush_insert()
            name = first("2")
            if name:
                inserts[name] += 1
                insert_name = name
        elif entity == "ATTRIB":
            tag, value = first("2"), _dxf_unescape(first("1")).strip()
            if value:
                if insert_name is not None:
                    insert_attrs.append(f"{tag}: {value}" if tag else value)
                else:
                    attrs.add(f"{tag}: {value}" if tag else value)
        elif entity in ("TEXT", "ATTDEF"):
            value = _dxf_unescape(first("1")).strip()
            if value:
                texts.add(value)
        elif entity == "MTEXT":
            raw = "".join(fields.get("3", [])) + first("1")
            texts.add(_plain_mtext(_dxf_unescape(raw)))
        elif entity == "DIMENSION":
            value = first("1").strip()
            if value and value != "<>":
                texts.add(_plain_mtext(_dxf_unescape(value.replace("<>", ""))))
        elif entity in ("MULTILEADER", "MLEADER"):
            value = first("304")
            if value:
                texts.add(_plain_mtext(_dxf_unescape(value)))
        if entity not in ("ATTRIB", "INSERT", "SEQEND"):
            flush_insert()

    for code, value in _dxf_pairs(path, deadline):
        if code == "0":
            finish()
            entity, fields = value.strip(), {}
            if entity == "SECTION":
                expect_section = True
            elif entity == "ENDSEC":
                section = None
            elif entity == "SEQEND":
                flush_insert()
            continue
        if expect_section and code == "2":
            section, expect_section = value.strip(), False
            continue
        if entity is None:
            continue
        keep = entity in TEXT_ENTITIES or entity in ("INSERT", "BLOCK", "LAYER")
        if keep and code in ("1", "2", "3", "304"):
            fields.setdefault(code, []).append(value)
    finish()
    flush_insert()

    out: list[tuple[str, str]] = []
    if attrs.items:
        out.append(("attributes", "Attributes:\n" + "\n".join(attrs.items)))
    if texts.items:
        out.append(("text", "\n".join(texts.items)))
    if layers.items:
        out.append(("layers", "Layers: " + ", ".join(layers.items)))
    names = [b for b in blocks.items] or [n for n in inserts if not n.startswith("*")]
    if names:
        used = sorted(names, key=lambda n: -inserts.get(n, 0))
        out.append(("blocks", "Blocks: " + ", ".join(
            f"{n} ×{inserts[n]}" if inserts.get(n, 0) > 1 else n for n in used)))
    return out


# --- IFC ---------------------------------------------------------------------------


def _ifc_value(arg: str) -> str | None:
    """A property's nominal value when it's text (IFCLABEL('...'), IFCTEXT,
    IFCIDENTIFIER) or a number; booleans and references say nothing."""
    from .preview.ifc import _str

    m = re.match(r"IFC([A-Z]+)\((.*)\)$", arg.strip(), re.S)
    if not m:
        return None
    kind, inner = m.group(1), m.group(2).strip()
    if kind in ("LABEL", "TEXT", "IDENTIFIER"):
        return _str(inner)
    if kind in ("BOOLEAN", "LOGICAL"):
        return None
    try:
        num = float(inner)
    except ValueError:
        return None
    return f"{num:g}"


_GUID = re.compile(r"^[0-9A-Za-z_$]{22}$|^[0-9a-fA-F-]{32,36}$")


def ifc_text(path: str, budget: float = 180.0) -> list[tuple[str, str]]:
    from .preview.ifc import _RECORD, _blocks, _str, split_args

    deadline = time.monotonic() + budget
    header: dict[str, str] = {}
    storeys, spaces, zones, materials, props, addresses = _Seen(), _Seen(), _Seen(), _Seen(), _Seen(), _Seen()
    doors: Counter[str] = Counter()
    windows: Counter[str] = Counter()
    types: _Seen = _Seen()
    wanted = {
        "IFCPROJECT", "IFCSITE", "IFCBUILDING", "IFCBUILDINGSTOREY", "IFCSPACE", "IFCZONE", "IFCSPATIALZONE",
        "IFCDOOR", "IFCWINDOW", "IFCDOORTYPE", "IFCWINDOWTYPE", "IFCDOORSTYLE", "IFCWINDOWSTYLE",
        "IFCMATERIAL", "IFCPROPERTYSINGLEVALUE", "IFCPOSTALADDRESS",
    }
    for block in _blocks(path):
        if time.monotonic() > deadline:
            break
        for m in _RECORD.finditer(block):
            name = m.group(2).decode("ascii")
            if name not in wanted:
                continue
            end = block.find(b"\n#", m.end())
            args = split_args(block[m.end() : end if end != -1 else None].decode("latin-1"))
            at = lambda i: _str(args[i]) if len(args) > i else None  # noqa: E731
            if name in ("IFCPROJECT", "IFCSITE", "IFCBUILDING"):
                label = {"IFCPROJECT": "Project", "IFCSITE": "Site", "IFCBUILDING": "Building"}[name]
                long_name = at(5) if name == "IFCPROJECT" else at(7)
                value = " - ".join(v for v in (at(2), long_name, at(3)) if v)
                if value and label not in header:
                    header[label] = value
            elif name == "IFCBUILDINGSTOREY":
                storeys.add(" - ".join(v for v in (at(2), at(7)) if v))
            elif name == "IFCSPACE":
                spaces.add(" ".join(v for v in (at(2), at(7)) if v))
            elif name in ("IFCZONE", "IFCSPATIALZONE"):
                zones.add(" ".join(v for v in (at(2), at(7) if name == "IFCSPATIALZONE" else at(3)) if v))
            elif name in ("IFCDOOR", "IFCWINDOW"):
                label = at(4) or at(2)
                if label:
                    # "Single-Flush:900x2100:123456" (Revit): the type, not the instance id.
                    label = re.sub(r":\d+$", "", label)
                    (doors if name == "IFCDOOR" else windows)[label] += 1
            elif name in ("IFCDOORTYPE", "IFCWINDOWTYPE", "IFCDOORSTYLE", "IFCWINDOWSTYLE"):
                if v := at(2):
                    types.add(v)
            elif name == "IFCMATERIAL":
                if v := at(0):
                    materials.add(v)
            elif name == "IFCPOSTALADDRESS":
                lines = re.findall(r"'((?:[^']|'')*)'", args[4]) if len(args) > 4 else []
                parts = [*(_str(f"'{x}'") for x in lines), *(at(i) for i in (6, 7, 8, 9))]
                addresses.add(", ".join(p for p in parts if p))
            elif name == "IFCPROPERTYSINGLEVALUE":
                prop = at(0)
                value = _ifc_value(args[2]) if len(args) > 2 else None
                if prop and value and not _GUID.match(value) and value.lower() not in ("none", "default", "-"):
                    props.add(f"{prop}: {value}")

    out: list[tuple[str, str]] = []
    head = [f"{k}: {v}" for k, v in header.items()] + [f"Address: {a}" for a in addresses.items]
    if head:
        out.append(("project", "\n".join(head)))
    if storeys.items:
        out.append(("storeys", "Storeys: " + ", ".join(storeys.items)))
    if spaces.items:
        out.append(("spaces", "Spaces:\n" + "\n".join(spaces.items)))
    if zones.items:
        out.append(("zones", "Zones: " + ", ".join(zones.items)))
    for label, counter in (("Doors", doors), ("Windows", windows)):
        if counter:
            out.append((label.lower(), f"{label}: " + ", ".join(
                f"{n} ×{c}" if c > 1 else n for n, c in counter.most_common(500))))
    if types.items:
        out.append(("types", "Door and window types: " + ", ".join(types.items)))
    if materials.items:
        out.append(("materials", "Materials: " + ", ".join(materials.items)))
    if props.items:
        out.append(("properties", "Properties:\n" + "\n".join(props.items)))
    return out
