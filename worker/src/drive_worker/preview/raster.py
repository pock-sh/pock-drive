"""Raster formats: web images, HEIC/HEIF/TIFF photos, camera raw, and PDF pages."""

from __future__ import annotations

import io
import re
from typing import Any

from PIL import Image, ImageOps

from .. import geo
from ..thumbnails import image_thumbnail
from .render import Output, Unavailable

try:  # HEIC/HEIF
    from pillow_heif import register_heif_opener  # type: ignore

    register_heif_opener()
except Exception:  # pragma: no cover - optional
    pass

EXIF_MAKE, EXIF_MODEL, EXIF_DATETIME, EXIF_ORIENTATION = 0x010F, 0x0110, 0x0132, 0x0112
EXIF_IFD, EXIF_DATETIME_ORIGINAL, EXIF_LENS = 0x8769, 0x9003, 0xA434


def render_image(path: str, out: Output) -> None:
    out.add("thumbnail", image_thumbnail(path, out.thumbnail_px))
    # Web images get no metadata, except where a photo says it was taken.
    try:
        with Image.open(path) as im:
            loc = geo.from_exif(im.getexif())
    except Exception:
        loc = None
    if loc:
        out.metadata = {"format": "image", "location": loc}


# --- photos ---------------------------------------------------------------------


def _text(v: Any) -> str:
    if isinstance(v, bytes):
        v = v.decode("utf-8", "replace")
    return str(v or "").replace("\x00", "").strip()


def exif_metadata(exif: Image.Exif) -> dict[str, Any]:
    """Camera, lens, capture time and GPS location from EXIF (only the fields present)."""
    meta: dict[str, Any] = {}
    make, model = _text(exif.get(EXIF_MAKE)), _text(exif.get(EXIF_MODEL))
    if model and make and not model.lower().startswith(make.lower().split()[0]):
        model = f"{make} {model}"
    if model or make:
        meta["camera"] = model or make
    sub = exif.get_ifd(EXIF_IFD)
    if lens := _text(sub.get(EXIF_LENS)):
        meta["lens"] = lens
    taken = _text(sub.get(EXIF_DATETIME_ORIGINAL) or exif.get(EXIF_DATETIME))
    if m := re.match(r"(\d{4}):(\d{2}):(\d{2})[ T](\d{2}):(\d{2}):(\d{2})", taken):
        meta["taken_at"] = "{}-{}-{}T{}:{}:{}".format(*m.groups())
    if loc := geo.from_exif(exif):
        meta["location"] = loc
    return meta


def _rgb(im: Image.Image) -> Image.Image:
    if im.mode in ("I;16", "I;16B", "I;16L", "I"):
        im = im.convert("I").point(lambda v: v / 256).convert("L")
    if im.mode in ("RGB", "RGBA"):
        return im
    has_alpha = "A" in im.getbands() or "transparency" in im.info
    return im.convert("RGBA" if has_alpha else "RGB")


def render_photo(path: str, out: Output) -> None:
    """HEIC/HEIF/TIFF: EXIF orientation applied, preview + thumbnail."""
    with Image.open(path) as src:
        exif = src.getexif()
        fmt = src.format
        im = ImageOps.exif_transpose(src)
    out.metadata = {"format": (fmt or "image").lower(), "width": im.width, "height": im.height, **exif_metadata(exif)}
    out.thumbnail_and_preview(_rgb(im))


# --- camera raw -----------------------------------------------------------------

# LibRaw's sizes.flip is the rotation the image needs: 3 = 180, 5 = 90 CCW, 6 = 90 CW.
_FLIP = {3: Image.Transpose.ROTATE_180, 5: Image.Transpose.ROTATE_90, 6: Image.Transpose.ROTATE_270}


def _flip(im: Image.Image, flip: int) -> Image.Image:
    t = _FLIP.get(flip)
    return im.transpose(t) if t is not None else im


def _raw_exif(path: str) -> dict[str, Any]:
    """Most raws (CR2, NEF, ARW, DNG) are TIFF inside: read camera and capture
    time without decoding pixels. CR3 and others just have none."""
    try:
        with Image.open(path) as im:
            return exif_metadata(im.getexif())
    except Exception:
        return {}


def render_raw(path: str, out: Output) -> None:
    """Camera raw: the embedded full-size JPEG when there is one (fast, and what
    the camera showed), else a half-size development of the sensor data."""
    try:
        import rawpy
    except ImportError as exc:
        raise Unavailable("camera raw previews need rawpy") from exc

    meta: dict[str, Any] = {"format": "raw", **_raw_exif(path)}
    with rawpy.imread(path) as raw:
        flip = raw.sizes.flip
        w, h = raw.sizes.width, raw.sizes.height
        meta["width"], meta["height"] = (h, w) if flip in (5, 6) else (w, h)
        out.metadata = meta
        im = None
        try:
            thumb = raw.extract_thumb()
        except (rawpy.LibRawNoThumbnailError, rawpy.LibRawUnsupportedThumbnailError):
            thumb = None
        if thumb is not None and thumb.format == rawpy.ThumbFormat.JPEG:
            im = Image.open(io.BytesIO(thumb.data))
            im.load()
            # An embedded JPEG with its own orientation tag says how to turn
            # it; otherwise it is stored as the sensor saw it.
            if im.getexif().get(EXIF_ORIENTATION, 1) != 1:
                im = ImageOps.exif_transpose(im)
            else:
                im = _flip(im, flip)
        elif thumb is not None and thumb.format == rawpy.ThumbFormat.BITMAP:
            im = _flip(Image.fromarray(thumb.data), flip)
        if im is None or max(im.size) < out.thumbnail_px * 2:
            # LibRaw applies the flip itself when it develops.
            im = Image.fromarray(raw.postprocess(half_size=True, use_camera_wb=True, output_bps=8))
    out.thumbnail_and_preview(_rgb(im))


# --- PDF ------------------------------------------------------------------------


def _page_image(page, max_px: int) -> Image.Image:
    import pymupdf

    rect = page.rect
    zoom = max_px / (max(rect.width, rect.height) or 1)
    pix = page.get_pixmap(matrix=pymupdf.Matrix(zoom, zoom), alpha=False)
    im = Image.frombytes("RGB", (pix.width, pix.height), pix.samples)
    if max(im.size) > max_px:
        im.thumbnail((max_px, max_px), Image.Resampling.LANCZOS)
    return im


def render_pdf(path: str, out: Output) -> None:
    """Page count and document info, the first page as the thumbnail, and
    ``page-N`` images for the first ``preview_pages`` pages. With ``out.pages``
    (an on-demand request) only those pages are drawn and metadata is left as
    it was. Pages are drawn one at a time, so a 500-sheet set costs no more
    memory than one sheet, and drawing stops at the time budget."""
    import pymupdf

    with pymupdf.open(path) as doc:
        if doc.needs_pass and not doc.authenticate(""):
            out.metadata = {"format": "pdf", "encrypted": True}
            out.note = "password protected"
            return
        n = doc.page_count
        if out.pages:
            first, last = out.pages[0], min(out.pages[1], n)
        else:
            first, last = 1, min(n, max(1, out.preview_pages))
            meta: dict[str, Any] = {"format": "pdf", "page_count": n, "page_thumbnails": 0}
            if n:
                r = doc[0].rect
                meta["page_size_mm"] = [round(r.width * 25.4 / 72), round(r.height * 25.4 / 72)]
            for k in ("title", "author", "creator"):
                if v := _text((doc.metadata or {}).get(k)):
                    meta[k] = v[:500]
            out.metadata = meta
        for i in range(first, last + 1):
            if out.expired:
                break
            im = _page_image(doc[i - 1], out.thumbnail_px)
            if i == 1 and not out.pages:
                out.image("thumbnail", im, out.thumbnail_px)
            if out.pages or out.preview_pages:
                if out.metadata is not None:
                    out.metadata["page_thumbnails"] = i
                out.image(f"page-{i}", im, out.thumbnail_px)
