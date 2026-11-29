"""WebP thumbnails (max edge N px) for images, plus the downscaled image the
embedder sees. Other formats are in ``drive_worker.preview``."""

from __future__ import annotations

import io

from PIL import Image, ImageOps

Image.MAX_IMAGE_PIXELS = 250_000_000  # refuse decompression bombs beyond ~250 MP


def _flatten(im: Image.Image, keep_alpha: bool) -> Image.Image:
    if im.mode in ("RGBA", "LA") or (im.mode == "P" and "transparency" in im.info):
        im = im.convert("RGBA")
        if keep_alpha:
            return im
        bg = Image.new("RGB", im.size, (255, 255, 255))
        bg.paste(im, mask=im.getchannel("A"))
        return bg
    if im.mode != "RGB":
        im = im.convert("RGB")
    return im


def _scaled(im: Image.Image, max_px: int) -> Image.Image:
    if im.format == "JPEG":
        im.draft("RGB", (max_px * 2, max_px * 2))  # fast DCT downscale
    im.seek(0)  # first frame of GIF/animated WebP
    out = ImageOps.exif_transpose(im)
    if out is im:
        out = im.copy()
    out.thumbnail((max_px, max_px), Image.Resampling.LANCZOS)
    return out


def _open_scaled(path: str, max_px: int) -> Image.Image:
    with Image.open(path) as im:
        return _scaled(im, max_px)


def image_thumbnail(path: str, max_px: int = 512) -> bytes:
    im = _flatten(_open_scaled(path, max_px), keep_alpha=True)
    out = io.BytesIO()
    im.save(out, "WEBP", quality=80, method=4)
    return out.getvalue()


def embed_image(data: bytes, max_px: int = 896) -> bytes:
    """JPEG bytes for the embedder (llama.cpp's stb_image reads JPEG/PNG, not
    WebP/HEIC), downscaled so the request stays small."""
    with Image.open(io.BytesIO(data)) as src:
        im = _flatten(_scaled(src, max_px), keep_alpha=False)
    out = io.BytesIO()
    im.save(out, "JPEG", quality=90)
    return out.getvalue()
