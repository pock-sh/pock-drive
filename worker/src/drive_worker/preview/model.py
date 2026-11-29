"""3D models and Revit files through rosetta (Nano112/olsyn-rosetta): Revit
projects (.rvt) and families (.rfa), USD (.usd/.usda/.usdc/.usdz) and glTF
(.glb/.gltf). One sandboxed WASI component gives the thumbnail, the preview,
metadata, a text summary for search and, for formats a browser can't open, a
GLB copy for the 3D viewer (the ``model`` derivative).

It runs in two calls so a slow file still gets its pictures: first the
images and quick metadata, then full metadata, the summary and the GLB.
Full metadata of a big Revit project can take most of a minute.

The component reserves ~4 GiB of address space, so this child runs without
RLIMIT_AS (``preview.generate``); the store's memory limit and the pod's
cgroup bound it instead."""

from __future__ import annotations

import io
import json
import logging
import os
import re
import shutil
from typing import Any

from PIL import Image

from .. import geo
from . import GLB
from .render import Output, Unavailable

log = logging.getLogger(__name__)

# Formats the viewer opens as they are: no GLB copy needed.
VIEWABLE = {"glb", "gltf"}
# Families and projects keep their parameters this short in the panel.
MAX_PARAMETERS = 40
FEET_TO_MM = 304.8
# Elements a Revit project's GLB may hold (rosetta's default, 400, leaves a big
# project walls only: hosts use it up before the furniture). 1,000 took 44 s
# and 23 MB on a sample office project.
MAX_CONVERT_ELEMENTS = 1500
# A Revit project render: symbols it may extract and the distinct triangles
# they may decode (rosetta's defaults, 400 and 1M, stop a small house). Renders
# are complete or refused, never partial: the stored picture is the fallback.
# racbasic (Revit 2026): 289 extractions, 2.8M triangles, ~30 s at 2048 px.
MAX_RENDER_ELEMENTS = 1500
MAX_RENDER_TRIANGLES = 5_000_000
# The viewer copy: KHR_mesh_quantization roughly halves it; three.js reads it.
# Per-element nodes and their extras stay (category, level, element id).
# Pictures and the viewer copy use rosetta's "viewer" detail: Revit curved
# surfaces at a 3 mm chord, about a tenth of the triangles (the Booth: 34 MB
# to 3.6 MB) with no visible change. The summary still describes the full
# detail.
VIEWER = {"detail": "viewer"}
# The empty tag list: the copy is what people on a public link open, and they
# never see tags, so tags written inside the source are left out of it.
CONVERT = {"target": "glb", "allowPartial": True, "glb": {"quantize": True}, "metadata": {"olsyn:tags": []}, **VIEWER}
# Warnings that don't mean anything was left out: a subdivision cage has its
# own row, and every composed USD scene says it was composed.
NOT_PARTIAL = {"usd.subdivision_cage", "usd.composed_projection"}


def _host(out: Output):
    wasm = out.req.get("rosetta") or ""
    if not wasm or not os.path.exists(wasm):
        raise Unavailable("3D previews need the rosetta component")
    try:
        from .rosetta_host import Rosetta
    except ImportError as exc:
        raise Unavailable("3D previews need wasmtime") from exc
    memory = int(out.req.get("model_memory_mb") or 2048) * 1024 * 1024
    return Rosetta(wasm, memory_bytes=memory, timeout_s=out.remaining())


def _stage(path: str, name: str, out: Output) -> str:
    """The source under its own extension (rosetta detects by name) in a folder
    of its own: the component can read only that folder."""
    ext = os.path.splitext(name.lower())[1] or ".bin"
    folder = out.path("source")
    os.makedirs(folder, exist_ok=True)
    staged = os.path.join(folder, "source" + ext)
    try:
        os.link(path, staged)
    except OSError:
        shutil.copyfile(path, staged)
    return staged


def _derive(host, source: str, tasks: list[dict], seconds: float, out_dir: str, resolve: bool = False) -> dict[str, dict]:
    """One rosetta call: its outputs by task, failures included. A trap (the
    deadline, the memory cap, an engine panic) loses only this call.
    ``resolve``: a USD scene's referenced files are read from its folder
    (staged there by ``jobs.gather``)."""
    from .rosetta_host import RosettaError, RosettaTrap

    # rosetta's own clock refuses a little before the store's deadline stops it,
    # so the tasks that finished are kept.
    limits = {"timeBudgetMs": int(max(1.0, seconds - 2) * 1000), "maxConvertElements": MAX_CONVERT_ELEMENTS,
              "maxRenderElements": MAX_RENDER_ELEMENTS, "maxRenderTriangles": MAX_RENDER_TRIANGLES}
    opening: dict[str, Any] = {"limits": limits}
    if resolve:
        opening["resolveDependencies"] = True
    request = {"open": opening, "tasks": tasks}
    try:
        manifest = host.derive_file(source, request, out_dir, timeout_s=seconds)
    except RosettaTrap as exc:
        log.info("rosetta stopped", extra={"error_type": "RosettaTrap", "detail": str(exc)[:200]})
        return {"_trap": {"ok": False, "error": {"code": "trap", "message": str(exc)[:200]}}}
    except RosettaError as exc:  # the source can't be opened at all
        return {"_open": {"ok": False, "error": exc.error}}
    return {o["task"]: o for o in manifest["outputs"]}


def _read(o: dict) -> bytes:
    with open(o["path"], "rb") as fh:
        return fh.read()


def _note(error: dict | None, gathered: bool = False) -> str:
    if not error:
        return ""
    code = error.get("code") or ""
    if code == "trap":
        return "preview stopped at its time or memory limit"
    if code in ("source.too_large", "limit.exceeded"):
        return "model too large to preview"
    # A USD scene assembled from other files (sublayers, references,
    # payloads) that weren't supplied. ``gathered``: the drive looked for them
    # in the scene's folder (jobs.gather); these weren't there, were outside
    # it, or were in a restricted folder.
    if error.get("backendCode") in ("usd.incomplete", "usd.unsupported_composition"):
        missing = len((error.get("detail") or {}).get("missing") or [])
        if gathered:
            files = f"{missing} files" if missing > 1 else "a file"
            return f"{files} this USD scene references aren’t in its folder in the drive"
        files = f"{missing} other files" if missing > 1 else "other files"
        return f"this USD scene is assembled from {files} it references; those scenes can’t be previewed yet"
    # Subdivision surfaces before rosetta b8b53db, which draws their cage.
    if error.get("backendCode") == "usd.subdivision_unsupported":
        return "this model uses subdivision surfaces, which can’t be previewed yet"
    # A Revit build UnRevit has no profile for at all (not even the catalog).
    version = _unadmitted_revit(error)
    if version:
        return f"{version} files can’t be read yet"
    if code in ("source.unsupported", "operation.unsupported"):
        return str(error.get("message") or "this model isn’t supported yet")[:200]
    # Textures or other side files the model points at that weren't with it.
    if code == "source.incomplete":
        return "this model needs other files (textures or parts) that weren’t uploaded with it"
    if code == "source.corrupt":
        return "model unreadable"
    return "preview failed"


def _unadmitted_revit(error: dict | None) -> str | None:
    """"Revit 2026" when UnRevit has no profile for the file's build, else None."""
    message = str((error or {}).get("message") or "")
    if "SourceProfileUnsupported" not in message and "outside every admitted" not in message:
        return None
    version = re.search(r"Revit \d{4}", message)
    return version.group(0) if version else "this Revit version"


def render_model(path: str, out: Output) -> None:
    name = out.req.get("name") or os.path.basename(path)
    host = _host(out)
    # A gathered scene is already in a folder of its own, beside what it references.
    resolve = bool(out.req.get("resolve"))
    source = path if resolve else _stage(path, name, out)
    ext = os.path.splitext(source)[1].lstrip(".").lower()

    if out.req.get("dependencies"):
        _dependencies(host, source, ext, out)
        return

    # 1: pictures and the quick summary, with at most half the time.
    first = min(out.remaining(), max(30.0, out.remaining() / 2))
    got = _derive(
        host,
        source,
        [
            {"op": "metadata", "request": {"tier": "quick"}},
            {"op": "thumbnail", "request": VIEWER},
            {"op": "preview", "request": VIEWER},
        ],
        first,
        out.path("r1"),
        resolve,
    )
    if "_open" in got or "_trap" in got:
        err = got.get("_open", got.get("_trap"))["error"]
        out.metadata = {"format": ext}
        out.note = _note(err, resolve)
        return
    quick = got.get("metadata", {})
    meta = _read_json(quick) if quick.get("ok") else None
    project = (meta or {}).get("kind") == "project"
    thumb, preview = got.get("thumbnail", {}), got.get("preview", {})
    if thumb.get("ok"):
        out.add("thumbnail", _read(thumb))
    # A Revit project's stored picture is 128 px; a "preview" that size adds nothing.
    if preview.get("ok") and int(preview["report"].get("height") or 0) > out.thumbnail_px // 2:
        out.add("preview", _read(preview))
    out.metadata = summarize(meta, ext) if meta else {"format": ext}
    note = "" if thumb.get("ok") else _note(thumb.get("error"), resolve)

    # 2: everything slow. Projects try a render, which beats their 128 px picture
    # when the model is small enough (bigger ones refuse within seconds), and,
    # like families and USD, a GLB copy for the 3D viewer.
    if out.expired:
        out.note = note
        return
    tasks: list[dict[str, Any]] = [
        {"op": "metadata", "request": {"tier": "full"}},
        {"op": "embeddingText", "request": {"tier": "full"}},
    ]
    if project:
        tasks.append({"op": "preview", "request": {"source": "rendered", **VIEWER}})
    if ext not in VIEWABLE:
        tasks.append({"op": "convert", "request": CONVERT})
    got = _derive(host, source, tasks, out.remaining(), out.path("r2"), resolve)
    full = got.get("metadata", {})
    if full.get("ok"):
        meta = _read_json(full)
        out.metadata = summarize(meta, ext)
    text = got.get("embeddingText", {})
    if text.get("ok"):
        out.text = [_read(text).decode("utf-8", "replace")]
    rendered = got.get("preview", {})
    if rendered.get("ok"):
        # Same view as the stored picture, but sharp: it makes the thumbnail too.
        data = _read(rendered)
        out.add("preview", data)
        out.metadata["picture"] = "rendered"
        with Image.open(io.BytesIO(data)) as im:
            out.image("thumbnail", im, out.thumbnail_px)
    glb = got.get("convert")
    if glb is not None and glb.get("ok"):
        if int(glb.get("bytes") or 0) <= int(out.req.get("model_max_bytes") or 0):
            out.add("model", _read(glb), mime=GLB, ext=".glb")
            _model_summary(glb.get("report") or {}, out.metadata)
        else:
            out.metadata["model"] = "too_large"
    elif glb is not None:
        out.metadata["model"] = "unsupported"
        # Its picture and details were read, but not its geometry.
        version = _unadmitted_revit(glb.get("error"))
        if version and not note:
            note = f"{version} models can’t be shown in 3D yet"
    out.metadata["viewer"] = _viewer(ext, out)
    out.note = note or (_note(got["_trap"]["error"]) if "_trap" in got else "")
    out.write()


def _dependencies(host, source: str, ext: str, out: Output) -> None:
    """What the scene references that isn't beside it yet (``jobs.gather``):
    a quick metadata read, no geometry."""
    got = _derive(host, source, [{"op": "metadata", "request": {"tier": "quick"}}], out.remaining(), out.path("d"), True)
    quick = got.get("metadata", {})
    meta = _read_json(quick) if quick.get("ok") else None
    coverage = ((meta or {}).get("usd") or {}).get("coverage") or {}
    out.metadata = {"format": ext, "missing": coverage.get("missing") or [], "complete": bool(coverage.get("complete"))}
    out.write()


def _model_summary(report: dict[str, Any], meta: dict[str, Any]) -> None:
    """What the GLB copy holds: its triangles (the viewer's budget check) and,
    for a Revit project, its elements: included, refused by the reader, missing
    (over the element budget), and whether every one decoded whole."""
    geometry = report.get("geometry") or {}
    if not meta.get("triangles") and geometry.get("placedTriangles"):
        meta["triangles"] = geometry["placedTriangles"]
    coverage = report.get("coverage") or {}
    summary = coverage.get("summary") or {}
    if summary:
        counts = {k: summary[k] for k in ("included", "refused", "missing") if isinstance(summary.get(k), int)}
        meta["model_coverage"] = {**counts, "complete": bool(coverage.get("complete"))}


def _viewer(ext: str, out: Output) -> str:
    """Whether the browser can show this in 3D: the file itself (glTF), a GLB
    copy, or neither."""
    if ext in VIEWABLE or any(f["kind"] == "model" for f in out.files):
        return "ready"
    return out.metadata.get("model") or "unsupported"


def _read_json(o: dict) -> dict[str, Any] | None:
    try:
        with open(o["path"]) as fh:
            return json.load(fh)
    except (OSError, ValueError):
        return None


# --- the metadata panel ---------------------------------------------------------


def summarize(meta: dict[str, Any], ext: str) -> dict[str, Any]:
    """The drive's metadata record from rosetta.metadata.v1: what the details
    panel lists. Missing values are left out, never guessed."""
    s: dict[str, Any] = {"format": ext, "kind": meta.get("kind"), "tier": meta.get("tier")}
    s["title"] = meta.get("title") or meta.get("name")
    authoring = meta.get("authoring") or {}
    app = " ".join(str(x) for x in (authoring.get("application"), authoring.get("version")) if x)
    s["application"] = app or None
    s["build"] = authoring.get("build")
    units = meta.get("units") or {}
    s["units"] = units.get("label")
    s["up_axis"] = meta.get("upAxis")
    bounds = meta.get("bounds") or {}
    if isinstance(bounds.get("min"), list) and isinstance(bounds.get("max"), list):
        s["size_m"] = [round(abs(b - a), 3) for a, b in zip(bounds["min"], bounds["max"])]
    counts = {k: v for k, v in (meta.get("counts") or {}).items() if isinstance(v, int) and v > 0}
    s["counts"] = counts or None
    s["triangles"] = counts.get("triangles")
    s["levels"] = _names(meta.get("levels"))
    s["materials"] = _names(meta.get("materials"))
    engine = meta.get("engine") or {}
    s["converter"] = f"rosetta {engine['rosetta']}" if engine.get("rosetta") else "rosetta"
    # The build that read it (commit and commit time), when rosetta reports one: the 3D viewer reads in the
    # page anyway when its own rosetta is newer than this one and this one found no geometry.
    rev = engine.get("revision") or {}
    if isinstance(rev.get("commit"), str) and isinstance(rev.get("time"), str):
        s["converter_revision"] = {"commit": rev["commit"], "time": rev["time"]}
    revit = meta.get("revit") or {}
    atom = revit.get("partAtom") or {}
    s["category"] = atom.get("category")
    s["omniclass"] = atom.get("omniclass")
    s["types"] = atom.get("typeNames") or None
    info = revit.get("projectInformation") or {}
    for key in ("name", "number", "client", "address", "status"):
        s[f"project_{key}"] = info.get(key)
    s["updated"] = atom.get("updated")
    s["parameters"] = _parameters(revit.get("familyParameters"))
    # Without a typed reader (catalog-only builds) only the names are known.
    if not s["parameters"]:
        s["parameter_names"] = _names(revit.get("parameters"), 40)
    s["families"] = _names((revit.get("catalog") or {}).get("familyNames"))
    # Which picture the drive shows: rosetta's render, or the one Revit saved.
    pictures = meta.get("thumbnails") or {}
    if (pictures.get("rendered") or {}).get("available"):
        s["picture"] = "rendered"
    elif (pictures.get("stored") or {}).get("available"):
        s["picture"] = "stored"
    # A Revit build UnRevit reads only the catalog of: no geometry, so no render or 3D.
    if revit.get("profile") == "catalogOnly":
        s["geometry"] = "unsupported"
    # Subdivision surfaces drawn as their control cage, without smoothing:
    # the panel says so in its own row, so it doesn't count as partly read.
    if (meta.get("usd") or {}).get("subdivision") == "cage":
        s["surfaces"] = "cage"
    # A Cesium-georeferenced scene says where it stands (the drive's map).
    s["location"] = geo.from_georeference((meta.get("usd") or {}).get("georeference"))
    s["partial"] = any(d.get("severity") == "warning" and d.get("code") not in NOT_PARTIAL for d in meta.get("diagnostics") or []) or None
    return {k: v for k, v in s.items() if v not in (None, "", [], {})}


def _names(items: Any, limit: int = 50) -> list[str] | None:
    if not isinstance(items, list):
        return None
    names = [str(i["name"]) if isinstance(i, dict) else i for i in items if (i.get("name") if isinstance(i, dict) else isinstance(i, str) and i.strip())]
    return names[:limit] or None


def _parameters(fp: Any) -> list[dict[str, str]] | None:
    """A family's saved type values: text, numbers (lengths in mm), yes/no.
    Formulas aren't evaluated: those values are as last saved, and say so."""
    if not isinstance(fp, dict):
        return None
    rows = []
    for p in fp.get("parameters") or []:
        value = next((v for v in p.get("values") or [] if v.get("scope") == "familyType" and v.get("state") == "stored"), None)
        if value is None:
            continue
        shown = _value(value.get("value") or {}, p.get("spec") or "")
        # Worked out by a formula rosetta doesn't evaluate: the value is
        # Revit's last saved result, so say where it comes from.
        if shown and any(v.get("formula") for v in p.get("values") or []):
            shown += " (formula, last saved)"
        if shown:
            rows.append({"name": str(p.get("label") or p.get("name")), "value": shown})
        if len(rows) >= MAX_PARAMETERS:
            break
    return rows or None


def _value(v: dict[str, Any], spec: str) -> str | None:
    if "text" in v:
        return str(v["text"]).strip() or None
    if "boolean" in v:
        return "Yes" if v["boolean"] else "No"
    if "integer" in v:
        return str(v["integer"])
    if "number" in v and isinstance(v["number"], (int, float)):
        n = float(v["number"])
        if "length" in spec:  # Revit keeps lengths in feet
            return f"{round(n * FEET_TO_MM):,} mm"
        return f"{n:.4g}"
    return None
