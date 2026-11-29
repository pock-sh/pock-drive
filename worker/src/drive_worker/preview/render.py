"""The child-process side of ``preview.generate``: limits, the output folder
and the per-format renderers."""

from __future__ import annotations

import importlib
import json
import logging
import os
import time
from typing import Any, Callable

from PIL import Image

from . import WEBP

log = logging.getLogger(__name__)


class Unavailable(Exception):
    """The converter for this format isn't installed: skip, not a failure."""


class Output:
    """Collects the files a renderer writes into ``out`` and its metadata.
    Renderers add files as they go, so a crash keeps what was done."""

    def __init__(self, req: dict[str, Any]):
        self.req = req
        self.dir = req["out"]
        self.thumbnail_px = int(req["thumbnail_px"])
        self.preview_px = int(req["preview_px"])
        self.preview_pages = int(req.get("preview_pages") or 0)
        self.pages = tuple(req["pages"]) if req.get("pages") else None
        self.deadline = time.monotonic() + float(req.get("budget", 90))
        self.files: list[dict[str, str]] = []
        self.metadata: dict[str, Any] | None = None
        # Text for search the renderer found (a model's summary), if any.
        self.text: list[str] = []
        self.note = ""
        self.error_type = ""

    @property
    def expired(self) -> bool:
        return time.monotonic() >= self.deadline

    def remaining(self) -> float:
        return max(1.0, self.deadline - time.monotonic())

    def path(self, name: str) -> str:
        return os.path.join(self.dir, name)

    def image(self, kind: str, im: Image.Image, max_px: int, quality: int = 80) -> None:
        """Save ``im`` (downscaled to ``max_px``, never up) as ``kind``.webp."""
        if max(im.size) > max_px:
            im = im.copy()
            im.thumbnail((max_px, max_px), Image.Resampling.LANCZOS)
        if im.mode not in ("RGB", "RGBA"):
            im = im.convert("RGBA" if "A" in im.getbands() or "transparency" in im.info else "RGB")
        name = f"{kind}.webp"
        im.save(self.path(name), "WEBP", quality=quality, method=4)
        self.files = [f for f in self.files if f["kind"] != kind]
        self.files.append({"kind": kind, "file": name, "mime": WEBP})
        self.write()  # if the parent kills us later, what's done is kept

    def add(self, kind: str, data: bytes, mime: str = WEBP, ext: str = ".webp") -> None:
        """Save already-encoded bytes as ``kind``, replacing an earlier one."""
        name = f"{kind}{ext}"
        with open(self.path(name), "wb") as fh:
            fh.write(data)
        self.files = [f for f in self.files if f["kind"] != kind]
        self.files.append({"kind": kind, "file": name, "mime": mime})
        self.write()

    def thumbnail_and_preview(self, im: Image.Image) -> None:
        """A preview (for formats the browser can't show) and the thumbnail."""
        if max(im.size) > self.preview_px:
            im = im.copy()
            im.thumbnail((self.preview_px, self.preview_px), Image.Resampling.LANCZOS)
        self.image("preview", im, self.preview_px, quality=82)
        self.image("thumbnail", im, self.thumbnail_px)

    def write(self) -> None:
        result = {"files": self.files, "metadata": self.metadata, "text": self.text, "note": self.note, "error_type": self.error_type}
        tmp = self.path("result.json.tmp")
        with open(tmp, "w") as fh:
            json.dump(result, fh)
        os.replace(tmp, self.path("result.json"))


# format -> (module, function); imported on use so a child loads only its converter.
RENDERERS = {
    "image": ("raster", "render_image"),
    "photo": ("raster", "render_photo"),
    "raw": ("raster", "render_raw"),
    "pdf": ("raster", "render_pdf"),
    "dxf": ("cad", "render_dxf"),
    "dwg": ("cad", "render_dwg"),
    "ifc": ("ifc", "render_ifc"),
    "las": ("pointcloud", "render_las"),
    "e57": ("pointcloud", "render_e57"),
    "video": ("video", "render_video"),
    "model": ("model", "render_model"),
    "embedded": ("embedded", "render_embedded"),
    "iwork": ("embedded", "render_iwork"),
}


def renderer(fmt: str) -> Callable[[str, Output], None]:
    module, func = RENDERERS[fmt]
    return getattr(importlib.import_module(f"{__package__}.{module}"), func)


def build(req: dict[str, Any]) -> Output:
    """Run one renderer, turning every failure into a note."""
    out = Output(req)
    fmt = req["format"]
    try:
        renderer(fmt)(req["path"], out)
    except Unavailable as exc:
        out.note = str(exc)
    except MemoryError:
        out.note, out.error_type = "preview ran out of memory", "MemoryError"
    except Exception as exc:  # corrupt or unsupported content
        out.note, out.error_type = f"{fmt} unreadable", type(exc).__name__
        log.debug("preview failure detail", exc_info=True)
    if out.expired and not out.note:
        out.note = "preview stopped at its time limit"
    return out


def limit(memory_mb: int, seconds: float) -> None:
    """Address-space and CPU limits for this process (Linux; macOS ignores
    RLIMIT_AS, so locally only the parent's timeout applies). When the pod runs
    short of memory, the kernel picks a preview to kill before the worker."""
    import resource

    try:
        with open("/proc/self/oom_score_adj", "w") as fh:
            fh.write("800")
    except OSError:
        pass
    for which, value in ((resource.RLIMIT_AS, memory_mb * 1024 * 1024), (resource.RLIMIT_CPU, int(seconds) + 30)):
        if value <= 0:
            continue
        try:
            resource.setrlimit(which, (value, value))
        except (ValueError, OSError):
            pass


def main(argv: list[str]) -> int:
    req = json.loads(argv[1])
    limit(int(req.get("memory_mb") or 0), float(req.get("budget") or 90))
    build(req).write()
    return 0
