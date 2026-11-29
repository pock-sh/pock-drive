"""Thumbnails the authoring app saved inside the file, for formats we can't
draw ourselves: SketchUp (.skp: a PNG), Blender (.blend: the TEST block's
RGBA thumbnail), Rhino (.3dm: a PNG or a BMP-style preview), and Apple iWork
(.pages/.key/.numbers: zips with preview JPEGs or a QuickLook PDF). The
picture becomes the thumbnail and preview, and is embedded for search."""

from __future__ import annotations

import gzip
import io
import os
import struct
import zipfile

from PIL import Image

from .render import Output, Unavailable

SCAN_BYTES = 32 * 1024 * 1024
MIN_PX = 48
PNG_SIG = b"\x89PNG\r\n\x1a\n"


def _pngs(data: bytes):
    start = 0
    while (i := data.find(PNG_SIG, start)) != -1:
        end = data.find(b"IEND", i)
        if end == -1:
            return
        yield data[i : end + 8]
        start = end


def largest_png(data: bytes) -> Image.Image | None:
    best = None
    for blob in _pngs(data):
        try:
            im = Image.open(io.BytesIO(blob))
            im.load()
        except Exception:
            continue
        if min(im.size) >= MIN_PX and (best is None or im.width * im.height > best.width * best.height):
            best = im
    return best


def dib_preview(data: bytes) -> Image.Image | None:
    """A BITMAPINFOHEADER (40 bytes) + uncompressed 24/32-bit pixels, bottom-up:
    how Rhino writes its preview."""
    start = 0
    while (i := data.find(b"\x28\x00\x00\x00", start)) != -1:
        start = i + 1
        if i + 40 > len(data):
            return None
        _, w, h, planes, bits, compression = struct.unpack_from("<IiiHHI", data, i)
        if planes != 1 or bits not in (24, 32) or compression != 0 or not (MIN_PX <= w <= 4096 and MIN_PX <= abs(h) <= 4096):
            continue
        stride = (w * bits // 8 + 3) & ~3
        pixels = data[i + 40 : i + 40 + stride * abs(h)]
        if len(pixels) < stride * abs(h):
            continue
        mode = "BGRX" if bits == 32 else "BGR"
        im = Image.frombuffer("RGB", (w, abs(h)), pixels, "raw", mode, stride, -1 if h > 0 else 1)
        if im.getextrema() == ((0, 0), (0, 0), (0, 0)):
            continue  # all black: not a picture
        return im.copy()
    return None


def blend_thumbnail(path: str) -> Image.Image | None:
    with open(path, "rb") as fh:
        head = fh.read(4)
    opener = gzip.open if head[:2] == b"\x1f\x8b" else open
    if head == b"\x28\xb5\x2f\xfd":
        raise Unavailable("zstd-compressed .blend: no thumbnail without zstandard")
    with opener(path, "rb") as fh:
        data = fh.read(SCAN_BYTES)
    if not data.startswith(b"BLENDER"):
        return None
    if data[7:8] in (b"_", b"-"):  # 12-byte header, BHead with a 4-byte length
        ptr = 8 if data[7:8] == b"-" else 4
        little = data[8:9] == b"v"
        pos, large = 12, False
    else:  # Blender 5: "BLENDER17-01v0500", large BHead (64-bit lengths)
        ptr, little, pos, large = 8, data[12:13] == b"v", 17, True
    end = "<" if little else ">"
    while pos + 16 <= len(data):
        code = data[pos : pos + 4]
        if large:
            _sdna, _old, length, _nr = struct.unpack_from(end + "IQqq", data, pos + 4)
            body = pos + 4 + 4 + 8 + 8 + 8
        else:
            (length,) = struct.unpack_from(end + "i", data, pos + 4)
            body = pos + 4 + 4 + ptr + 4 + 4
        if code == b"TEST":
            w, h = struct.unpack_from(end + "ii", data, body)
            raw = data[body + 8 : body + 8 + w * h * 4]
            if MIN_PX <= w <= 1024 and MIN_PX <= h <= 1024 and len(raw) == w * h * 4:
                return Image.frombytes("RGBA", (w, h), raw).transpose(Image.Transpose.FLIP_TOP_BOTTOM)
            return None
        if code in (b"ENDB", b"DNA1") or length < 0:
            return None
        pos = body + length
    return None


IWORK_IMAGES = ("preview.jpg", "quicklook/thumbnail.jpg", "preview-web.jpg", "quicklook/thumbnail.png", "preview-micro.jpg")


def iwork_picture(path: str) -> Image.Image | None:
    if not zipfile.is_zipfile(path):
        raise Unavailable("not an iWork document")
    with zipfile.ZipFile(path) as zf:
        infos = {i.filename.lower(): i for i in zf.infolist()}
        for name in IWORK_IMAGES:
            info = infos.get(name)
            if info is not None and 0 < info.file_size < 64 * 1024 * 1024:
                with zf.open(info) as fh:
                    im = Image.open(io.BytesIO(fh.read()))
                    im.load()
                    return im
        pdf = infos.get("quicklook/preview.pdf") or infos.get("preview.pdf")
        if pdf is not None and pdf.file_size < 256 * 1024 * 1024:
            import pymupdf

            from .raster import _page_image

            with zf.open(pdf) as fh, pymupdf.open(stream=fh.read(), filetype="pdf") as doc:
                if doc.page_count:
                    return _page_image(doc[0], 2048)
    return None


def render_embedded(path: str, out: Output) -> None:
    ext = os.path.splitext(out.req.get("name", path).lower())[1]
    out.metadata = {"format": ext.lstrip(".") or "embedded"}
    if ext == ".blend":
        im = blend_thumbnail(path)
    else:
        with open(path, "rb") as fh:
            data = fh.read(SCAN_BYTES)
        im = largest_png(data) or (dib_preview(data) if ext == ".3dm" else None)
    if im is None:
        out.note = "no thumbnail saved in the file"
        return
    out.thumbnail_and_preview(im)


def render_iwork(path: str, out: Output) -> None:
    out.metadata = {"format": "iwork"}
    im = iwork_picture(path)
    if im is None:
        out.note = "no preview saved in the document"
        return
    out.thumbnail_and_preview(im)
