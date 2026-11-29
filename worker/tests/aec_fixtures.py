"""Small AEC/photo files generated in code for the preview tests (no
committed binaries)."""

from __future__ import annotations

import io
import struct
import zlib

import numpy as np
from PIL import Image, ImageDraw


def pdf_pages(n: int) -> bytes:
    import pymupdf

    doc = pymupdf.open()
    for i in range(1, n + 1):
        page = doc.new_page(width=1191, height=842)  # A3 landscape
        page.draw_rect(pymupdf.Rect(20, 20, 1171, 822), color=(0, 0, 0), width=2)
        page.insert_text((60, 120), f"Sheet A-{i:03d}", fontsize=48)
    doc.set_metadata({"title": "Tender drawing set", "author": "Pock"})
    data = doc.tobytes()
    doc.close()
    return data


def _photo(size) -> Image.Image:
    im = Image.new("RGB", size, (235, 230, 220))
    d = ImageDraw.Draw(im)
    d.rectangle([0, 0, size[0] // 3, size[1] // 3], fill=(200, 30, 30))  # red: top-left as stored
    return im


def exif_bytes(orientation: int, make="Canon", model="Canon EOS R5", taken="2026:09:12 08:30:05") -> bytes:
    exif = Image.Exif()
    exif[0x0112] = orientation
    exif[0x010F] = make
    exif[0x0110] = model
    exif.get_ifd(0x8769)[0x9003] = taken
    return exif.tobytes()


def heic_bytes(size=(600, 400), orientation=6) -> bytes:
    from pillow_heif import register_heif_opener

    register_heif_opener()
    out = io.BytesIO()
    _photo(size).save(out, "HEIF", exif=exif_bytes(orientation), quality=70)
    return out.getvalue()


def tiff_bytes(size=(600, 400), orientation=6) -> bytes:
    out = io.BytesIO()
    _photo(size).save(out, "TIFF", exif=exif_bytes(orientation))
    return out.getvalue()


def jpeg_bytes(size=(1200, 800), exif: bytes | None = None) -> bytes:
    out = io.BytesIO()
    _photo(size).save(out, "JPEG", quality=85, **({"exif": exif} if exif else {}))
    return out.getvalue()


def dxf_bytes() -> bytes:
    import ezdxf

    doc = ezdxf.new("R2018", setup=True)
    doc.header["$INSUNITS"] = 4  # mm
    doc.layers.add("A-WALL", color=7)
    doc.layers.add("A-DOOR", color=2)
    msp = doc.modelspace()
    msp.add_lwpolyline([(0, 0), (12000, 0), (12000, 8000), (0, 8000)], close=True, dxfattribs={"layer": "A-WALL"})
    msp.add_line((6000, 0), (6000, 8000), dxfattribs={"layer": "A-WALL"})
    msp.add_arc((6000, 3000), 900, 0, 90, dxfattribs={"layer": "A-DOOR"})
    msp.add_text("LEVEL 1", dxfattribs={"height": 400}).set_placement((500, 8500))
    out = io.StringIO()
    doc.write(out)
    return out.getvalue().encode()


def dwg_stub(version: bytes = b"AC1032") -> bytes:
    return version + b"\x00" * 250


IFC = r"""ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('ViewDefinition [CoordinationView]'),'2;1');
FILE_NAME('tower.ifc','2026-10-26T10:00:00',('Ada'),('Pock'),'IfcOpenShell 0.8','Revit 2025','');
FILE_SCHEMA(('IFC4'));
ENDSEC;
DATA;
#1=IFCPROJECT('0YvctVUKr0kugbFTf53O9L',$,'Caf\X2\00E9\X0\ Tower',$,$,'Stage 3',$,(#20),#7);
#5=IFCSIUNIT(*,.LENGTHUNIT.,.MILLI.,.METRE.);
#6=IFCSIUNIT(*,.AREAUNIT.,$,.SQUARE_METRE.);
#10=IFCSITE('2',$,'Pyrmont',$,$,$,$,$,.ELEMENT.,$,$,$,$,$);
#11=IFCBUILDING('3',$,'Block A',$,$,$,$,$,.ELEMENT.,$,$,$);
#12=IFCBUILDINGSTOREY('4',$,'Level 2',$,$,$,$,$,.ELEMENT.,7200.);
#13=IFCBUILDINGSTOREY('5',$,'Ground',$,$,$,$,$,.ELEMENT.,0.);
#14=IFCBUILDINGSTOREY('6',$,'Level 1',$,$,$,$,$,.ELEMENT.,
  3600.);
#20=IFCWALL('7',$,'Wall ''north''',$,$,$,$,$,$);
#21=IFCWALLSTANDARDCASE('8',$,'Wall',$,$,$,$,$,$);
#22=IFCDOOR('9',$,'Door',$,$,$,$,$,$,$,$,$,$);
#23=IFCWINDOW('10',$,'Window',$,$,$,$,$,$,$,$,$,$);
#24=IFCWINDOW('11',$,'Window',$,$,$,$,$,$,$,$,$,$);
#25=IFCCARTESIANPOINT((0.,0.,0.));
ENDSEC;
END-ISO-10303-21;
"""


def las_bytes(n: int = 20_000, color: bool = True, epsg: int | None = 28356, compressed: bool = False) -> bytes:
    import laspy
    from laspy.vlrs.known import GeoKeyDirectoryVlr, GeoKeyEntryStruct

    header = laspy.LasHeader(point_format=3 if color else 1, version="1.4")
    header.scales = np.array([0.001, 0.001, 0.001])
    header.offsets = np.array([330000.0, 6250000.0, 0.0])
    if epsg:
        vlr = GeoKeyDirectoryVlr()
        key = GeoKeyEntryStruct()
        key.id, key.tiff_tag_location, key.count, key.value_offset = 3072, 0, 1, epsg
        vlr.geo_keys = [key]
        vlr.geo_keys_header.number_of_keys = 1
        header.vlrs.append(vlr)
    rng = np.random.default_rng(7)
    x = rng.uniform(0, 100, n)
    y = rng.uniform(0, 50, n)
    las = laspy.LasData(header)
    las.x = 330000 + x
    las.y = 6250000 + y
    las.z = 10 + 4 * np.sin(x / 8) + (x > 70) * 12  # a "building" at the east end
    if color:
        las.red = (x * 2.5).astype(np.uint16) * 256
        las.green = (y * 5).astype(np.uint16) * 256
        las.blue = np.full(n, 128 * 256, dtype=np.uint16)
    out = io.BytesIO()
    las.write(out, do_compress=compressed)
    return out.getvalue()


E57_NS = "http://www.astm.org/COMMITTEE/E57/2010-e57-v1.0"


def e57_xml_only(scans: list[dict]) -> bytes:
    """An E57 whose XML section describes ``scans`` (name, points, bounds,
    translation) but carries no point data: enough for the metadata reader."""
    parts = []
    for s in scans:
        (x0, x1), (y0, y1), (z0, z1) = s["bounds"]
        tx, ty, tz = s.get("translation", (0, 0, 0))
        parts.append(
            f'<vectorChild type="Structure"><name type="String"><![CDATA[{s["name"]}]]></name>'
            f'<pose type="Structure"><rotation type="Structure"><w type="Float">1</w><x type="Float">0</x>'
            f'<y type="Float">0</y><z type="Float">0</z></rotation><translation type="Structure">'
            f'<x type="Float">{tx}</x><y type="Float">{ty}</y><z type="Float">{tz}</z></translation></pose>'
            f'<cartesianBounds type="Structure"><xMinimum type="Float">{x0}</xMinimum><xMaximum type="Float">{x1}</xMaximum>'
            f'<yMinimum type="Float">{y0}</yMinimum><yMaximum type="Float">{y1}</yMaximum>'
            f'<zMinimum type="Float">{z0}</zMinimum><zMaximum type="Float">{z1}</zMaximum></cartesianBounds>'
            f'<points type="CompressedVector" fileOffset="0" recordCount="{s["points"]}"><prototype type="Structure">'
            f'<cartesianX type="Float"/><cartesianY type="Float"/><cartesianZ type="Float"/>'
            f'<colorRed type="Integer" minimum="0" maximum="255"/><colorGreen type="Integer" minimum="0" maximum="255"/>'
            f'<colorBlue type="Integer" minimum="0" maximum="255"/></prototype><codecs type="Vector"/></points>'
            f"</vectorChild>"
        )
    xml = (
        f'<?xml version="1.0" encoding="UTF-8"?><e57Root type="Structure" xmlns="{E57_NS}">'
        f'<formatName type="String"><![CDATA[ASTM E57 3D Imaging Data File]]></formatName>'
        f'<coordinateMetadata type="String"><![CDATA[PROJCS["GDA2020 / MGA zone 56",GEOGCS["GDA2020"]]]]></coordinateMetadata>'
        f'<data3D type="Vector" allowHeterogeneousChildren="1">{"".join(parts)}</data3D>'
        f'<images2D type="Vector" allowHeterogeneousChildren="1"/></e57Root>'
    ).encode()
    page, payload = 1024, 1020
    # Logical stream: 48-byte header, then the XML right after it.
    xml_logical = 48
    logical = bytearray(48) + xml
    physical = bytearray()
    for i in range(0, len(logical), payload):
        chunk = bytes(logical[i : i + payload]).ljust(payload, b"\x00")
        physical += chunk + struct.pack("<I", zlib.crc32(chunk))
    header = struct.pack("<8sIIQQQQ", b"ASTM-E57", 1, 0, len(physical), xml_logical, len(xml), page)
    physical[:48] = header
    return bytes(physical)
