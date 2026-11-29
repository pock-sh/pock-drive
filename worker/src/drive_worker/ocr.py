"""OCR with the tesseract CLI (in the Docker image; optional locally): scanned
PDF pages and text in pictures (screenshots, photographed markups,
whiteboards).

Tesseract reads something into every photo (bark, brickwork, foliage), so the
result is filtered word by word on its confidence and only kept when enough
real words survive: a picture with no legible text adds nothing."""

from __future__ import annotations

import logging
import os
import re
import shutil
import subprocess
import tempfile
from dataclasses import dataclass

from PIL import Image, ImageOps

log = logging.getLogger(__name__)

# Below this a word is mostly a guess; a line keeps its words only when they
# average LINE_CONF; the page needs MIN_WORDS words of 2+ letters or digits.
WORD_CONF = 50.0
LINE_CONF = 70.0
MIN_WORDS = 3
MIN_CHARS = 12
# Tesseract wants ~10 px+ x-height: small screenshots are upscaled, huge scans
# (and phone photos) brought down to keep it quick.
SMALL_PX = 1400
MAX_PX = 4200

_WORD = re.compile(r"[^\W_]{2,}")


def available() -> bool:
    return shutil.which("tesseract") is not None


@dataclass
class OcrText:
    text: str
    confidence: float  # mean over the kept words, 0-100
    words: int


def _prepare(im: Image.Image) -> Image.Image:
    im = ImageOps.exif_transpose(im)
    if im.mode in ("RGBA", "LA") or (im.mode == "P" and "transparency" in im.info):
        im = im.convert("RGBA")
        bg = Image.new("RGBA", im.size, (255, 255, 255, 255))
        bg.alpha_composite(im)
        im = bg
    im = im.convert("L")
    side = max(im.size)
    if side < SMALL_PX:
        scale = min(2.0, SMALL_PX / max(1, side))
        if scale > 1.2:
            im = im.resize((round(im.width * scale), round(im.height * scale)), Image.Resampling.LANCZOS)
    elif side > MAX_PX:
        im.thumbnail((MAX_PX, MAX_PX), Image.Resampling.LANCZOS)
    return im


def parse_tsv(tsv: str) -> OcrText | None:
    """Tesseract's TSV (one row per word) to text, dropping unsure words and
    lines. None when what's left isn't worth indexing."""
    lines: dict[tuple[str, str, str, str], list[tuple[str, float]]] = {}
    order: list[tuple[str, str, str, str]] = []
    for row in tsv.splitlines()[1:]:
        cols = row.split("\t")
        if len(cols) < 12 or cols[0] != "5":
            continue
        text = cols[11].strip()
        try:
            conf = float(cols[10])
        except ValueError:
            continue
        if not text or conf < 0:
            continue
        key = (cols[1], cols[2], cols[3], cols[4])  # page, block, paragraph, line
        if key not in lines:
            lines[key] = []
            order.append(key)
        lines[key].append((text, conf))
    out: list[str] = []
    confs: list[float] = []
    words = 0
    last_block = None
    for key in order:
        kept = [(t, c) for t, c in lines[key] if c >= WORD_CONF]
        if not kept or sum(c for _, c in kept) / len(kept) < LINE_CONF:
            continue
        real = [t for t, _ in kept if _WORD.search(t)]
        if not real:
            continue
        if last_block is not None and key[:2] != last_block:
            out.append("")  # blank line between blocks
        last_block = key[:2]
        out.append(" ".join(t for t, _ in kept))
        confs.extend(c for _, c in kept)
        words += len(real)
    text = "\n".join(out).strip()
    if words < MIN_WORDS or len(text) < MIN_CHARS:
        return None
    return OcrText(text, sum(confs) / len(confs), words)


def ocr_image(im: Image.Image, lang: str = "eng", timeout: float = 60.0, tmp_dir: str | None = None) -> OcrText | None:
    """OCR one picture; None when tesseract is missing, fails, times out or
    finds nothing legible."""
    exe = shutil.which("tesseract")
    if exe is None:
        return None
    with tempfile.TemporaryDirectory(prefix="drive-ocr-", dir=tmp_dir) as tmp:
        src = os.path.join(tmp, "page.png")
        _prepare(im).save(src, "PNG")
        env = {**os.environ, "OMP_THREAD_LIMIT": "1"}
        env = {k: v for k, v in env.items() if not k.startswith("DRIVE_")}
        try:
            proc = subprocess.run(
                [exe, src, "stdout", "-l", lang, "--psm", "3", "tsv"],
                capture_output=True, timeout=timeout, stdin=subprocess.DEVNULL, env=env,
            )
        except subprocess.TimeoutExpired:
            log.info("ocr timed out", extra={"seconds": timeout})
            return None
        except OSError as exc:
            log.warning("ocr could not start", extra={"error_type": type(exc).__name__})
            return None
    if proc.returncode != 0:
        log.info("ocr failed", extra={"exit_code": proc.returncode})
        return None
    return parse_tsv(proc.stdout.decode("utf-8", "replace"))


def ocr_file(path: str, lang: str = "eng", timeout: float = 60.0, tmp_dir: str | None = None) -> OcrText | None:
    """OCR a picture file (first frame), None if it can't be read."""
    try:
        with Image.open(path) as im:
            im.seek(0)
            im.load()
            return ocr_image(im, lang, timeout, tmp_dir)
    except Exception as exc:  # undecodable picture: the caller keeps its other chunks
        log.info("ocr skipped: picture unreadable", extra={"error_type": type(exc).__name__})
        return None
