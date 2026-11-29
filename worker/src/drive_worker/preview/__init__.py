"""Thumbnails, previews and metadata for the files a browser can't show.

``detect`` picks a preview format from the name, MIME and magic bytes.
``generate`` runs the conversion in a child process (``python -m
drive_worker.preview``) with a wall-clock timeout and an address-space limit, so
a hostile or enormous file costs a preview, never the worker. Any failure comes
back as a ``Preview`` with no files and a ``note``; it never raises.

Derivative kinds written per version (all ``image/webp`` except metadata):
``thumbnail`` (max ``thumbnail_px``), ``preview`` (max ``preview_px``, for
formats the browser can't display), ``page-N`` (PDF page N, max
``thumbnail_px``), ``poster`` (a video's still frame, max 1280), ``model``
(``model/gltf-binary``: a GLB copy of a Revit family or USD file for the 3D
viewer) and ``metadata`` (``application/json``).
"""

from __future__ import annotations

import json
import logging
import mimetypes
import os
import signal
import subprocess
import sys
import tempfile
import threading
from dataclasses import dataclass, field
from typing import Any

log = logging.getLogger(__name__)

WEBP = "image/webp"
JSON = "application/json"
GLB = "model/gltf-binary"
EXT_BY_MIME = {JSON: ".json", GLB: ".glb"}

# Formats the browser shows as they are: a thumbnail is enough.
IMAGE_EXT = {".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp"}
IMAGE_MIME = {"image/jpeg", "image/png", "image/webp", "image/gif", "image/bmp"}
# Photos that need a web-viewable preview as well.
PHOTO_EXT = {".heic", ".heif", ".hif", ".tif", ".tiff"}
PHOTO_MIME = {"image/heic", "image/heif", "image/heic-sequence", "image/heif-sequence", "image/tiff"}
RAW_EXT = {".cr2", ".cr3", ".nef", ".nrw", ".arw", ".srf", ".sr2", ".dng", ".raf", ".orf", ".rw2", ".pef"}
RAW_MIME = {
    "image/x-canon-cr2", "image/x-canon-cr3", "image/x-nikon-nef", "image/x-sony-arw",
    "image/x-adobe-dng", "image/dng", "image/x-dcraw", "image/x-fuji-raf", "image/x-olympus-orf",
    "image/x-panasonic-rw2", "image/x-pentax-pef",
}
DXF_MIME = {"image/vnd.dxf", "image/x-dxf", "application/dxf", "application/x-dxf"}
DWG_MIME = {"image/vnd.dwg", "image/x-dwg", "application/acad", "application/x-acad", "application/dwg", "application/x-dwg"}
IFC_MIME = {"application/x-step", "application/ifc", "model/ifc", "application/x-ifc"}
LAS_MIME = {"application/vnd.las", "application/vnd.laszip", "application/x-las", "application/x-laz"}
E57_MIME = {"model/e57", "application/e57"}
VIDEO_EXT = {".mp4", ".m4v", ".mov", ".mkv", ".webm", ".avi", ".wmv", ".mpg", ".mpeg", ".3gp"}
# Revit, USD and glTF: rosetta (preview/model.py).
MODEL_EXT = {".rvt", ".rfa", ".usd", ".usda", ".usdc", ".usdz", ".glb", ".gltf"}
MODEL_MIME = {GLB, "model/gltf+json", "model/vnd.usdz+zip", "model/vnd.usda", "model/vnd.pixar.usd"}
# Thumbnails saved inside the file by the authoring app (preview/embedded.py).
EMBEDDED_EXT = {".skp", ".3dm", ".blend"}
IWORK_EXT = {".pages", ".key", ".numbers"}
IWORK_MIME = {
    "application/vnd.apple.pages", "application/vnd.apple.keynote", "application/vnd.apple.numbers",
    "application/x-iwork-pages-sffpages", "application/x-iwork-keynote-sffkey", "application/x-iwork-numbers-sffnumbers",
}

BY_EXT = {
    **{e: "image" for e in IMAGE_EXT},
    **{e: "photo" for e in PHOTO_EXT},
    **{e: "raw" for e in RAW_EXT},
    ".pdf": "pdf",
    ".dxf": "dxf",
    ".dwg": "dwg",
    ".ifc": "ifc",
    ".las": "las",
    ".laz": "las",
    ".e57": "e57",
    **{e: "video" for e in VIDEO_EXT},
    **{e: "model" for e in MODEL_EXT},
    **{e: "embedded" for e in EMBEDDED_EXT},
    **{e: "iwork" for e in IWORK_EXT},
}
BY_MIME = {
    **{m: "image" for m in IMAGE_MIME},
    **{m: "photo" for m in PHOTO_MIME},
    **{m: "raw" for m in RAW_MIME},
    "application/pdf": "pdf",
    **{m: "dxf" for m in DXF_MIME},
    **{m: "dwg" for m in DWG_MIME},
    **{m: "ifc" for m in IFC_MIME},
    **{m: "las" for m in LAS_MIME},
    **{m: "e57" for m in E57_MIME},
    **{m: "model" for m in MODEL_MIME},
    **{m: "iwork" for m in IWORK_MIME},
}
# Formats worth keeping past max_fetch_bytes: big by nature, and never parsed
# for text, so the larger temp file is only read by the converter.
LARGE = {"dxf", "dwg", "ifc", "las", "e57", "model"}


def _magic(path: str) -> str | None:
    try:
        with open(path, "rb") as fh:
            head = fh.read(64)
    except OSError:
        return None
    if head.startswith(b"%PDF-"):
        return "pdf"
    if head.startswith(b"ASTM-E57"):
        return "e57"
    if head.startswith(b"LASF"):
        return "las"
    if head.startswith(b"glTF") or head.startswith(b"PXR-USDC"):
        return "model"
    if head[:4] == b"AC10" and head[4:6].isdigit():
        return "dwg"
    if head.startswith(b"ISO-10303-21;") and b"IFC" in _head(path, 4096):
        return "ifc"
    return None


def _head(path: str, n: int) -> bytes:
    with open(path, "rb") as fh:
        return fh.read(n).upper()


def detect(name: str, mime: str, path: str | None = None) -> str | None:
    """Preview format for a file: image, photo, raw, pdf, dxf, dwg, ifc, las,
    e57, video, model, embedded (.skp/.3dm/.blend), iwork or None. The extension wins (uploads often say application/octet-stream),
    then the MIME type, then magic bytes when ``path`` is given."""
    ext = os.path.splitext(os.path.basename(name).lower())[1]
    if ext in BY_EXT:
        return BY_EXT[ext]
    mime = (mime or "").split(";")[0].strip().lower()
    if not mime or mime == "application/octet-stream":
        mime = (mimetypes.guess_type(name)[0] or mime or "").lower()
    if mime in BY_MIME:
        return BY_MIME[mime]
    if mime.startswith("video/"):
        return "video"
    return _magic(path) if path is not None else None


@dataclass
class Rendition:
    kind: str  # thumbnail | preview | page-N | poster | model | metadata
    data: bytes
    mime: str

    @property
    def ext(self) -> str:
        return EXT_BY_MIME.get(self.mime, ".webp")


@dataclass
class Preview:
    format: str
    renditions: list[Rendition] = field(default_factory=list)
    metadata: dict[str, Any] | None = None
    note: str = ""
    # Text for search the converter found (a model's summary).
    text: list[str] = field(default_factory=list)

    @property
    def thumbnail(self) -> bool:
        return any(r.kind == "thumbnail" for r in self.renditions)

    def derivatives(self) -> list[Rendition]:
        """Everything to store: the images, plus metadata as JSON (with the
        preview outcome, so "no preview" is recorded too)."""
        out = list(self.renditions)
        if self.metadata is not None:
            meta = dict(self.metadata)
            meta["preview"] = "ready" if self.renditions else "none"
            if self.note:
                meta["note"] = self.note
            out.append(Rendition("metadata", json.dumps(meta, separators=(",", ":")).encode(), JSON))
        return out


def derivative_key(version_id, kind: str, ext: str) -> str:
    return f"derived/{version_id}/{kind}{ext}"


def _child_env() -> dict[str, str]:
    # The converters parse untrusted files: keep the worker's database and S3
    # credentials out of their environment.
    env = {k: v for k, v in os.environ.items() if not k.startswith("DRIVE_") or k == "DRIVE_WORKER_ODA_CONVERTER"}
    # One malloc arena per thread reserves 64 MB of address space each, which
    # would eat the RLIMIT_AS budget for nothing.
    env.setdefault("MALLOC_ARENA_MAX", "2")
    env.setdefault("OMP_NUM_THREADS", "1")
    return env


_rosetta_lock = threading.Lock()
_rosetta_cwasm: str | None = None


def rosetta_component(settings) -> str:
    """The component the model child loads. A ``.wasm`` is precompiled once per
    worker into the temp dir, for this machine's CPU (a build machine's
    ``.cwasm`` could be refused here), so previews don't each compile 18 MB.
    If that fails, the children compile it themselves."""
    global _rosetta_cwasm
    src = settings.rosetta_wasm
    if not src.endswith(".wasm") or not os.path.exists(src):
        return src
    with _rosetta_lock:
        if _rosetta_cwasm and os.path.exists(_rosetta_cwasm):
            return _rosetta_cwasm
        out = os.path.join(settings.tmp_dir or tempfile.gettempdir(), f"rosetta-{os.getpid()}.cwasm")
        code = "import sys; from drive_worker.preview.rosetta_host import precompile; precompile(sys.argv[1], sys.argv[2])"
        try:
            subprocess.run([sys.executable, "-c", code, src, out], env=_child_env(), timeout=300, check=True,
                           stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        except (OSError, subprocess.SubprocessError) as exc:
            log.warning("rosetta precompile failed", extra={"error_type": type(exc).__name__})
            return src
        _rosetta_cwasm = out
        return out


def generate(
    path: str,
    name: str,
    mime: str,
    settings,
    pages: tuple[int, int] | None = None,
    fmt: str | None = None,
    resolve: bool = False,
    dependencies: bool = False,
) -> Preview | None:
    """Render previews for the file at ``path`` in a bounded child process.
    ``pages`` (first, last) renders only those PDF pages. Returns None when the
    format has no preview.

    Models: ``resolve`` lets rosetta read the files a USD scene references
    from ``path``'s folder (``jobs.gather`` stages them there);
    ``dependencies`` only lists the ones still missing (see
    ``missing_dependencies``)."""
    fmt = fmt or detect(name, mime, path)
    if fmt is None:
        return None
    # Metadata is always recorded for the formats that have it, so a failed
    # preview still says why. On-demand page requests leave it alone.
    base = None if fmt == "image" or pages else {"format": fmt}
    model = fmt == "model"
    # rosetta's runtime reserves ~4 GiB of address space up front, so models
    # get no RLIMIT_AS: its store limit and the pod's cgroup cap them instead.
    timeout = settings.model_timeout if model else settings.preview_timeout
    if dependencies:
        timeout = min(timeout, DEPENDENCY_TIMEOUT)
    with tempfile.TemporaryDirectory(prefix="drive-preview-", dir=settings.tmp_dir) as out:
        request = {
            "format": fmt,
            "path": path,
            "name": name,
            "out": out,
            "thumbnail_px": settings.thumbnail_px,
            "preview_px": settings.preview_px,
            "preview_pages": settings.preview_pages,
            "pages": list(pages) if pages else None,
            # Leave the child time to write what it has before the hard kill.
            "budget": timeout * 0.75,
            "memory_mb": 0 if model else settings.preview_memory_mb,
        }
        if model:
            request.update(
                rosetta=rosetta_component(settings),
                model_memory_mb=settings.model_memory_mb,
                model_max_bytes=settings.model_max_bytes,
                resolve=resolve or dependencies,
                dependencies=dependencies,
            )
        try:
            proc = subprocess.Popen(
                [sys.executable, "-m", "drive_worker.preview", json.dumps(request)],
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.PIPE,
                env=_child_env(),
                start_new_session=True,  # so a timeout also kills converters it started
            )
        except OSError as exc:
            log.warning("preview could not start", extra={"format": fmt, "error_type": type(exc).__name__})
            return Preview(fmt, metadata=base, note="preview failed")
        note = ""
        try:
            _, err = proc.communicate(timeout=timeout)
        except subprocess.TimeoutExpired:
            _kill(proc)
            note = "preview timed out"
            log.warning("preview timed out", extra={"format": fmt, "seconds": timeout})
        else:
            if proc.returncode != 0:
                tail = (err or b"")[-2000:].decode("utf-8", "replace")
                oom = "MemoryError" in tail or proc.returncode == -signal.SIGKILL
                note = "preview ran out of memory" if oom else "preview failed"
                log.warning("preview failed", extra={"format": fmt, "exit_code": proc.returncode, "note": note})
                log.debug("preview failure detail", extra={"stderr": tail})
        # The child checkpoints result.json after every image, so a timeout or
        # crash still keeps the pages it finished.
        result = _read_result(out)
        if result is None:
            return Preview(fmt, metadata=base, note=note or "preview failed")
        renditions = []
        for r in result.get("files", []):
            with open(os.path.join(out, r["file"]), "rb") as fh:
                renditions.append(Rendition(r["kind"], fh.read(), r["mime"]))
        if result.get("error_type"):
            log.warning("preview failed", extra={"format": fmt, "error_type": result["error_type"], "note": result.get("note")})
        text = [t for t in result.get("text") or [] if isinstance(t, str) and t.strip()]
        return Preview(fmt, renditions, result.get("metadata") or base, note or result.get("note", ""), text)


# A dependency check reads no geometry (Kitchen_set's root: 0.1 s).
DEPENDENCY_TIMEOUT = 60.0


def missing_dependencies(path: str, name: str, settings) -> list[dict[str, Any]]:
    """The files the USD scene at ``path`` references that aren't beside it
    yet, as rosetta lists them (``{authored, resolved, from, kind}``,
    ``resolved`` under ``/in/``, the scene's folder). Empty when the scene is
    complete or can't be read."""
    previewed = generate(path, name, "", settings, fmt="model", dependencies=True)
    missing = ((previewed.metadata if previewed else None) or {}).get("missing")
    return [m for m in missing if isinstance(m, dict)] if isinstance(missing, list) else []


def _read_result(out: str) -> dict[str, Any] | None:
    try:
        with open(os.path.join(out, "result.json")) as fh:
            return json.load(fh)
    except (OSError, ValueError):
        return None


def _kill(proc: subprocess.Popen) -> None:
    try:
        os.killpg(proc.pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        proc.kill()
    proc.communicate()
