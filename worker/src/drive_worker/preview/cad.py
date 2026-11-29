"""DXF plans (ezdxf's drawing add-on into PyMuPDF, so no matplotlib) and DWG,
converted to DXF first by LibreDWG's ``dwg2dxf`` or the ODA File Converter
when the image has one."""

from __future__ import annotations

import logging
import os
import shutil
import subprocess
from typing import Any

from .render import Output, Unavailable

log = logging.getLogger(__name__)

# Page the drawing is fitted into before rasterising; the PDF is vector, so
# only its aspect ratio and the relative line widths matter.
PAGE_MM = 400.0
MAX_LAYER_NAMES = 200


def _layout_to_draw(doc):
    msp = doc.modelspace()
    if len(msp):
        return msp
    for name in doc.layout_names_in_taborder():
        lay = doc.layouts.get(name)
        if name != "Model" and len(lay):
            return lay
    return msp


def _extents(doc, lay) -> tuple[list[float], list[float]] | None:
    lo, hi = doc.header.get("$EXTMIN"), doc.header.get("$EXTMAX")
    if lo is not None and hi is not None and all(a <= b and abs(a) < 1e19 for a, b in zip(lo, hi)):
        return [round(v, 4) for v in lo], [round(v, 4) for v in hi]
    from ezdxf import bbox

    box = bbox.extents(lay, fast=True)
    if not box.has_data:
        return None
    return [round(v, 4) for v in box.extmin], [round(v, 4) for v in box.extmax]


def dxf_metadata(doc, lay) -> dict[str, Any]:
    from ezdxf import units

    layers = [layer.dxf.name for layer in doc.layers]
    meta: dict[str, Any] = {
        "version": doc.acad_release,
        "units": units.unit_name(doc.header.get("$INSUNITS", 0)),
        "entities": len(doc.modelspace()),
        "layer_count": len(layers),
        "layers": layers[:MAX_LAYER_NAMES],
        "layouts": [n for n in doc.layout_names_in_taborder() if n != "Model"],
        "drawn": "model" if lay.name == "Model" else lay.name,
    }
    if ext := _extents(doc, lay):
        meta["extents"] = {"min": ext[0], "max": ext[1]}
    return meta


def draw(doc, lay, out: Output):
    """Record one layout for a white page (monochrome, so pale ACI colours like
    yellow stay visible). Entities left when the time budget runs out are
    skipped, so a huge drawing still gets a (partial) plan."""
    from ezdxf.addons.drawing import Frontend, RenderContext, config
    from ezdxf.addons.drawing.pymupdf import PyMuPdfBackend

    backend = PyMuPdfBackend()
    cfg = config.Configuration(
        background_policy=config.BackgroundPolicy.WHITE,
        color_policy=config.ColorPolicy.MONOCHROME_LIGHT_BG,
        lineweight_policy=config.LineweightPolicy.RELATIVE,
    )
    Frontend(RenderContext(doc), backend, config=cfg).draw_layout(
        lay, finalize=True, filter_func=lambda _e: not out.expired
    )
    return backend


def _page(lay):
    from ezdxf import bbox
    from ezdxf.addons.drawing import layout

    w = h = PAGE_MM
    box = bbox.extents(lay, fast=True)
    if box.has_data and box.size.x > 0 and box.size.y > 0:
        aspect = box.size.y / box.size.x
        if aspect > 1:
            w = max(PAGE_MM / 20, PAGE_MM / aspect)
        else:
            h = max(PAGE_MM / 20, PAGE_MM * aspect)
    return layout.Page(w, h, layout.Units.mm, margins=layout.Margins.all(PAGE_MM / 100))


def _rasterise(backend, lay, out: Output) -> None:
    """Replay the recording once per size: line widths are relative to the
    page, so each size gets widths that read at its own resolution."""
    import pymupdf
    from ezdxf.addons.drawing import layout

    from .raster import _page_image

    page = _page(lay)
    for kind, px, quality in (("preview", out.preview_px, 82), ("thumbnail", out.thumbnail_px, 80)):
        # ~2 px for the heaviest lines, ~0.75 px for hairlines.
        widest = 2.0 / px
        settings = layout.Settings(fit_page=True, max_stroke_width=widest, min_stroke_width=0.375)
        with pymupdf.open(stream=backend.get_pdf_bytes(page, settings=settings), filetype="pdf") as pdf:
            out.image(kind, _page_image(pdf[0], px), px, quality=quality)


def _render(dxf_path: str, out: Output, base: dict[str, Any]) -> None:
    from ezdxf import recover

    doc, _auditor = recover.readfile(dxf_path)
    lay = _layout_to_draw(doc)
    out.metadata = {**dxf_metadata(doc, lay), **base}  # a DWG keeps its own version
    _rasterise(draw(doc, lay, out), lay, out)


def render_dxf(path: str, out: Output) -> None:
    _render(path, out, {"format": "dxf"})


# --- DWG --------------------------------------------------------------------------


def dwg_version(path: str) -> str | None:
    from ezdxf.lldxf.const import acad_release

    with open(path, "rb") as fh:
        code = fh.read(6).decode("ascii", "replace")
    return acad_release.get(code, code if code.startswith("AC") else None)


def _oda() -> str | None:
    return os.environ.get("DRIVE_WORKER_ODA_CONVERTER") or shutil.which("ODAFileConverter")


def convert_dwg(src: str, dst: str, timeout: float) -> str:
    """DWG -> DXF at ``dst``; returns the converter used. LibreDWG's exit code
    is non-zero for many recoverable warnings, so the output file decides."""
    if exe := shutil.which("dwg2dxf"):
        subprocess.run([exe, "-y", "-o", dst, src], timeout=timeout, capture_output=True, stdin=subprocess.DEVNULL)
        if os.path.exists(dst) and os.path.getsize(dst) > 0:
            return "libredwg"
    if oda := _oda():
        # ODA converts folders, and wants a .dwg name.
        base = os.path.dirname(dst)
        src_dir, out_dir = os.path.join(base, "oda-in"), os.path.join(base, "oda-out")
        os.makedirs(src_dir, exist_ok=True)
        os.makedirs(out_dir, exist_ok=True)
        os.symlink(os.path.abspath(src), os.path.join(src_dir, "drawing.dwg"))
        env = {**os.environ, "QT_QPA_PLATFORM": "offscreen"}
        subprocess.run(
            [oda, src_dir, out_dir, "ACAD2018", "DXF", "0", "1", "*.DWG"],
            timeout=timeout, capture_output=True, stdin=subprocess.DEVNULL, env=env,
        )
        produced = os.path.join(out_dir, "drawing.dxf")
        if os.path.exists(produced) and os.path.getsize(produced) > 0:
            os.replace(produced, dst)
            return "oda"
    if shutil.which("dwg2dxf") or _oda():
        raise RuntimeError("DWG conversion produced no DXF")
    raise Unavailable("DWG previews need LibreDWG (dwg2dxf) or the ODA File Converter")


def render_dwg(path: str, out: Output) -> None:
    base: dict[str, Any] = {"format": "dwg"}
    if version := dwg_version(path):
        base["version"] = version
    out.metadata = dict(base)
    dxf = out.path("converted.dxf")
    base["converter"] = convert_dwg(path, dxf, out.remaining())
    # The drawing's words for search (aectext), before the slower drawing.
    try:
        from ..aectext import dxf_text

        out.text = [text for _, text in dxf_text(dxf, budget=min(60.0, out.remaining() / 3))]
        out.write()
    except Exception:  # text is a bonus; the preview still gets drawn
        log.debug("dwg text failed", exc_info=True)
    _render(dxf, out, base)
