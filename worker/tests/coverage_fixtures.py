"""Generated fixtures for the embedding-coverage tests: narrated/clipped media
(ffmpeg lavfi), a scanned PDF (rasterised text), pictures with and without
text, a DXF with a title block, an IFC with spaces and properties, iWork and
SketchUp/Blender files with saved thumbnails. Nothing binary is committed."""

from __future__ import annotations

import io
import struct
import subprocess
import zipfile
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

SCAN_LINES = [
    "SITE INSTRUCTION 14",
    "Replace the damaged balustrade on level four",
    "before the handover inspection on Friday.",
]


def text_picture(lines: list[str], size=(1400, 700), font_px=44) -> Image.Image:
    im = Image.new("RGB", size, (255, 255, 255))
    d = ImageDraw.Draw(im)
    font = ImageFont.load_default(size=font_px)
    y = 60
    for line in lines:
        d.text((60, y), line, fill=(10, 10, 10), font=font)
        y += int(font_px * 1.6)
    return im


def png(im: Image.Image) -> bytes:
    out = io.BytesIO()
    im.save(out, "PNG")
    return out.getvalue()


def scanned_pdf(lines: list[str] = SCAN_LINES) -> bytes:
    """One A4 page holding only a picture of the text (no text layer)."""
    import pymupdf

    doc = pymupdf.open()
    page = doc.new_page(width=595, height=842)
    page.insert_image(pymupdf.Rect(30, 30, 565, 300), stream=png(text_picture(lines)))
    data = doc.tobytes()
    doc.close()
    return data


def noise_photo(size=(900, 600)) -> bytes:
    """A 'photo' with texture and no words."""
    import numpy as np

    rng = np.random.default_rng(7)
    arr = (rng.random((size[1] // 8, size[0] // 8, 3)) * 255).astype("uint8")
    im = Image.fromarray(arr).resize(size, Image.Resampling.BICUBIC)
    out = io.BytesIO()
    im.save(out, "JPEG", quality=85)
    return out.getvalue()


def dxf_with_title_block() -> bytes:
    import ezdxf

    doc = ezdxf.new("R2018", setup=True)
    doc.layers.add("A-WALL")
    doc.layers.add("A-ANNO-TEXT")
    blk = doc.blocks.new(name="TITLEBLOCK")
    blk.add_line((0, 0), (420, 0))
    blk.add_attdef("DRAWING_NO", (10, 10), dxfattribs={"height": 5})
    blk.add_attdef("TITLE", (10, 20), dxfattribs={"height": 5})
    door = doc.blocks.new(name="DOOR-920")
    door.add_arc((0, 0), 920, 0, 90)
    msp = doc.modelspace()
    msp.add_lwpolyline([(0, 0), (12000, 0), (12000, 8000), (0, 8000)], close=True, dxfattribs={"layer": "A-WALL"})
    msp.add_text("MEETING ROOM 2.04", dxfattribs={"layer": "A-ANNO-TEXT", "height": 300}).set_placement((1000, 1000))
    msp.add_mtext("FIRE RATED WALL\\PFRL 120/120/120", dxfattribs={"layer": "A-ANNO-TEXT", "char_height": 200}).set_location((3000, 3000))
    msp.add_text("%%c100 PIPE", dxfattribs={"height": 200}).set_placement((5000, 500))
    msp.add_blockref("DOOR-920", (6000, 0))
    msp.add_blockref("DOOR-920", (8000, 0))
    tb = msp.add_blockref("TITLEBLOCK", (0, -1000))
    tb.add_attrib("DRAWING_NO", "A-101", (10, -990))
    tb.add_attrib("TITLE", "GROUND FLOOR PLAN", (10, -980))
    out = io.StringIO()
    doc.write(out)
    return out.getvalue().encode()


IFC_TEXT = r"""ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('ViewDefinition [CoordinationView]'),'2;1');
FILE_NAME('tower.ifc','2026-10-26T10:00:00',('Ada'),('Pock'),'IfcOpenShell 0.8','Revit 2025','');
FILE_SCHEMA(('IFC4'));
ENDSEC;
DATA;
#1=IFCPROJECT('0YvctVUKr0kugbFTf53O9L',$,'Caf\X2\00E9\X0\ Tower',$,$,'Stage 3',$,(#20),#7);
#10=IFCSITE('2',$,'Pyrmont',$,$,$,$,$,.ELEMENT.,$,$,$,$,$);
#11=IFCBUILDING('3',$,'Block A',$,$,$,$,$,.ELEMENT.,$,$,#90);
#12=IFCBUILDINGSTOREY('4',$,'Level 2',$,$,$,$,$,.ELEMENT.,7200.);
#30=IFCSPACE('5',$,'2.04',$,$,$,$,'Meeting Room',.ELEMENT.,.INTERNAL.,$);
#31=IFCSPACE('6',$,'2.05',$,$,$,$,'Comms Room',.ELEMENT.,.INTERNAL.,$);
#40=IFCDOOR('7',$,'Single-Flush:920x2040:345678',$,'Single-Flush:920x2040',$,$,'345678',2040.,920.,$,$,$);
#41=IFCDOOR('8',$,'Single-Flush:920x2040:345679',$,'Single-Flush:920x2040',$,$,'345679',2040.,920.,$,$,$);
#42=IFCWINDOW('9',$,'Fixed:1200x1500:1',$,'Fixed:1200x1500',$,$,'1',1500.,1200.,$,$,$);
#43=IFCDOORTYPE('10',$,'Single-Flush:920x2040',$,$,$,$,$,$,.DOOR.,.SINGLE_SWING_LEFT.,$,$);
#50=IFCMATERIAL('Concrete - Cast-in-Place 40 MPa',$,$);
#60=IFCPROPERTYSINGLEVALUE('FireRating',$,IFCLABEL('FRL 120/120/120'),$);
#61=IFCPROPERTYSINGLEVALUE('IsExternal',$,IFCBOOLEAN(.F.),$);
#62=IFCPROPERTYSINGLEVALUE('AcousticRating',$,IFCLABEL('Rw 45'),$);
#63=IFCPROPERTYSINGLEVALUE('Reference',$,IFCIDENTIFIER('0YvctVUKr0kugbFTf53O9L'),$);
#90=IFCPOSTALADDRESS($,$,$,$,('20 Pyrmont Bridge Road'),$,'Pyrmont','NSW','2009','Australia');
ENDSEC;
END-ISO-10303-21;
"""


def iwork_zip(pdf: bytes | None = None, jpeg: bytes | None = None) -> bytes:
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w") as zf:
        zf.writestr("Index/Document.iwa", b"\x00" * 64)
        if pdf is not None:
            zf.writestr("QuickLook/Preview.pdf", pdf)
        if jpeg is not None:
            zf.writestr("preview.jpg", jpeg)
    return out.getvalue()


def jpeg_of(im: Image.Image) -> bytes:
    out = io.BytesIO()
    im.convert("RGB").save(out, "JPEG", quality=85)
    return out.getvalue()


def skp_with_png(thumb: Image.Image) -> bytes:
    """SketchUp-like: a binary header, then the saved PNG thumbnail."""
    return b"\xff\xfe\xff\x0eS\x00k\x00e\x00t\x00c\x00h\x00U\x00p\x00" + b"\x00" * 200 + png(thumb) + b"\x01" * 500


def blend_with_thumbnail(thumb: Image.Image) -> bytes:
    """A minimal Blender 2.8+ file: header, TEST block (RGBA, bottom-up), ENDB."""
    w, h = thumb.size
    rgba = thumb.convert("RGBA").transpose(Image.Transpose.FLIP_TOP_BOTTOM).tobytes()
    body = struct.pack("<ii", w, h) + rgba
    head = b"BLENDER-v300"
    bhead = b"TEST" + struct.pack("<i", len(body)) + struct.pack("<Q", 0) + struct.pack("<ii", 0, 1)
    end = b"ENDB" + struct.pack("<i", 0) + struct.pack("<Q", 0) + struct.pack("<ii", 0, 0)
    return head + bhead + body + end


def scene_picture(color, label: str) -> Image.Image:
    im = Image.new("RGB", (640, 360), color)
    ImageDraw.Draw(im).rectangle([100, 80, 300, 260], fill=(255 - color[0], 255 - color[1], 255 - color[2]))
    return im


def clip(tmp: Path, seconds: int = 12, audio: bool = True, video: bool = True) -> bytes:
    """Three hard cuts (testsrc2 / smptebars / a solid colour), 4 s each,
    H.264 with keyframes every second, plus a 440 Hz tone. ``video=False``
    gives an .m4a-style audio-only file."""
    out = tmp / ("clip.mp4" if video else "clip.m4a")
    third = seconds // 3
    args = ["ffmpeg", "-v", "error", "-y"]
    if video:
        args += ["-f", "lavfi", "-i", f"testsrc2=size=320x180:rate=10:duration={third}",
                 "-f", "lavfi", "-i", f"smptebars=size=320x180:rate=10:duration={third}",
                 "-f", "lavfi", "-i", f"color=c=0x2266aa:size=320x180:rate=10:duration={seconds - 2 * third}"]
    if audio:
        args += ["-f", "lavfi", "-i", f"sine=frequency=440:duration={seconds}"]
    if video:
        args += ["-filter_complex", "[0:v][1:v][2:v]concat=n=3:v=1:a=0[v]", "-map", "[v]",
                 "-c:v", "libx264", "-g", "10", "-pix_fmt", "yuv420p"]
        if audio:
            args += ["-map", "3:a"]
    if audio:
        args += ["-c:a", "aac", "-b:a", "64k"]
    args += [str(out)]
    subprocess.run(args, check=True)
    return out.read_bytes()
