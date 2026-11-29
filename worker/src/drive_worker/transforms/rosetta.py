"""A reusable, killable component host per inline slot. Each call gets a fresh WASI store."""

import hashlib
import json
import os
import re
import select
import stat
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

from ..preview import _child_env, _kill
from . import PermanentFailure, Stopped, check_stopping

# Bump when changing the component request in _serve.
RECIPE_VERSION = "rosetta.convert/1"
# Bump when changing the material export request or how its files are read.
# Part of the digest only while the component advertises material export, so
# rosetta.convert keys are unchanged on a component without it.
MATERIAL_RECIPE_VERSION = "rosetta.material_export/2"
MISSING_HASH = ("rosetta skipped: precompiled component has no recorded wasm hash matching this file. "
                "Re-run scripts/rosetta.sh")
_slot = threading.local()
MIME = {"glb": "model/gltf-binary", "usdz": "model/vnd.usdz+zip"}
# The component operation behind rosetta.material_export and rosetta.material_files.
MATERIAL_OP = "materialExport"
# Targets the worker offers, in this order, each only when the component
# advertises materialExport.<target>. maps (rosetta 278eab3): each textured
# slot's highest tier unmodified as <slot>.<ext>, plus maps.json; the
# component ignores maxPx for it. A component without materialExport.maps
# (519ec66) offers only revit and preview, so its keys are unchanged.
MATERIAL_TARGETS = ("revit", "preview", "maps")
USD_FORMATS = ("usda", "usdc", "usdz")
# The largest material export the schema offers. The host's peak memory grows
# with it: rosetta 519ec66 on the 30 MB Claystone sample (revit) peaked at
# 254 MiB at 512, 528 MiB at 2048 and 1472 MiB at 4096, and with
# model_memory_mb 1024 (production's per-process cap) it aborts at 2560 and
# above. A failure there is transient, so a larger size would only retry:
# keep the schema where exports fit. maps ignores it: its memory follows the
# package size instead (rosetta 278eab3: 123 MiB of linear memory for that
# sample, listOnly the same; 537 MiB for a 134 MB package of five 4096 px
# incompressible maps).
MATERIAL_MAX_PX = 2048
# Bump when changing how the host stages a material export's input or reads
# and checks its output (material_export, _material, _files, _serve): part of
# the rosetta-material digest, so a host fix makes new keys.
HOST_RECIPE = "drive-worker.rosetta-material-host/1"
# materialExport failures decided by the file itself (see _package_problem):
# permanent, since the same key would fail again. Nothing else is.
NOT_A_PACKAGE = "operation.unsupported"
PACKAGE_INPUT = re.compile(r"materialExport reads usd-toolbox material packages \([^)]*\): "
                           r"missing required input `(?P<input>customLayerData|textures/[0-9a-f]{64}\.[a-z0-9]+)`")
SEVERAL_MATERIALS = "the package holds several materials"
# The host child's one-line JSON answer: names and a report fit in far less.
MAX_RESPONSE_BYTES = 1 << 20
# A material export's files: at most this many, one folder level deep, the
# whole set within settings.model_max_bytes.
MAX_FILES = 256
MAX_NAME_BYTES = 1024
# The output MIME type comes from the name, never from the component.
FILE_MIME = {".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp",
             ".tif": "image/tiff", ".tiff": "image/tiff", ".exr": "image/x-exr", ".json": "application/json",
             ".txt": "text/plain"}
CAPABILITIES_TIMEOUT = 60


def is_sha256(value):
    return re.fullmatch(r"[a-f0-9]{64}", value) is not None


def _request(target):
    return {"open": {"resolveDependencies": True}, "tasks": [{"op": "convert", "request": {"target": target}}]}


def _material_request(target, max_px, list_only=False):
    request = {"target": target, "maxPx": max_px}
    if list_only:
        request["listOnly"] = True
    return {"open": {"resolveDependencies": True}, "tasks": [{"op": MATERIAL_OP, "request": request}]}


def digest(component_hash):
    """The rosetta (convert) provider's digest: the component and the convert
    recipe only, so material export changes never rebuild conversions."""
    options = json.dumps(_request("{target}"), sort_keys=True).encode()
    return hashlib.sha256(bytes.fromhex(component_hash) + options + RECIPE_VERSION.encode()).hexdigest()


def material_digest(component_hash, targets):
    """The rosetta-material provider's digest: the component, the material
    requests, the offered targets, MATERIAL_RECIPE_VERSION and HOST_RECIPE."""
    requests = [_material_request("{target}", "{maxPx}", list_only) for list_only in (False, True)]
    parts = (b"rosetta-material\0" + bytes.fromhex(component_hash)
             + json.dumps([requests, list(targets)], sort_keys=True).encode() + MATERIAL_RECIPE_VERSION.encode()
             + b"\0" + HOST_RECIPE.encode())
    return hashlib.sha256(parts).hexdigest()


def material_targets(ops):
    """The targets of MATERIAL_TARGETS the component advertises, in order."""
    return tuple(t for t in MATERIAL_TARGETS if f"{MATERIAL_OP}.{t}" in ops)


def _command(component, memory_mb, *mode):
    """The host child. Tests replace this with a stub host."""
    return [sys.executable, "-m", __name__, component, str(memory_mb), *mode]


class CapabilitiesUnknown(Exception):
    """The component could not be asked (timeout, crash, memory cap, bad
    output). Never the same as an answer without material export."""


def capabilities(component, settings):
    """Component operations supported (fully or partly) for some USD format,
    asked of the component itself in a child process. Raises
    CapabilitiesUnknown when it cannot say."""
    try:
        result = subprocess.run(_command(component, settings.model_memory_mb, "capabilities"), env=_child_env(),
                                stdin=subprocess.DEVNULL, capture_output=True, timeout=CAPABILITIES_TIMEOUT)
    except (OSError, subprocess.SubprocessError) as exc:
        raise CapabilitiesUnknown(f"{type(exc).__name__}: {exc}"[:300]) from exc
    if result.returncode != 0:
        tail = result.stderr[-300:].decode("utf-8", "replace").strip()
        raise CapabilitiesUnknown(f"exit {result.returncode}: {tail}")
    try:
        ops = json.loads(result.stdout)
    except ValueError as exc:
        raise CapabilitiesUnknown("unreadable capabilities answer") from exc
    if not isinstance(ops, list) or not all(isinstance(op, str) for op in ops):
        raise CapabilitiesUnknown("unreadable capabilities answer")
    return frozenset(ops)


def _check_usd(main, op):
    if main.suffix.lower() not in (".usd", ".usda", ".usdc", ".usdz"):
        with main.open("rb") as f:
            if not f.read(8).startswith((b"#usda", b"PXR-USDC", b"PK\x03\x04")):
                raise ValueError(f"{op} needs a USD input")


def execute(component, step, paths, root, out, ctx, timeout, targets=()):
    main, = paths["in"]
    op, settings = step["op"], step["settings"]
    if op == "rosetta.convert":
        if main.suffix.lower() not in (".usd", ".usda", ".usdc", ".usdz", ".glb"):
            with main.open("rb") as f:
                if not f.read(8).startswith((b"glTF", b"#usda", b"PXR-USDC", b"PK\x03\x04")):
                    raise ValueError("rosetta.convert needs a USD or GLB input")
        return {"out": [convert(component, ctx.settings, main, root, out, settings["target"], timeout, ctx.stopping)]}
    if op not in ("rosetta.material_export", "rosetta.material_files"):
        raise ValueError("unknown rosetta operation")
    _check_usd(main, op)
    target = settings.get("target", targets[0] if targets else None)
    if target not in targets:
        raise ValueError("target must be one of the component's: " + ", ".join(targets))
    if op == "rosetta.material_files":
        names = material_names(component, ctx.settings, main, root, out, target, timeout, ctx.stopping)
        path = out / "list.json"
        path.write_bytes(json.dumps(names, separators=(",", ":")).encode())
        return {"list": [(path, "application/json")]}
    max_px = settings.get("max_px", 512)
    if type(max_px) is not int or not 64 <= max_px <= MATERIAL_MAX_PX:
        raise ValueError(f"max_px must be an integer in [64, {MATERIAL_MAX_PX}]")
    return {"files": material_export(component, ctx.settings, main, root, out, target, max_px, timeout, ctx.stopping)}


def close():
    if host := getattr(_slot, "host", None):
        proc, log, _ = host
        _kill(proc)
        proc.stdout.close()
        proc.stdin.close()
        log.close()
        del _slot.host


def _call(component, settings, request, timeout, stopping):
    """One request to this slot's host child, under the step deadline."""
    check_stopping(stopping)
    signature = (component, settings.model_memory_mb)
    host = getattr(_slot, "host", None)
    if not host or host[2] != signature or host[0].poll() is not None:
        close()
        log = tempfile.TemporaryFile(dir=settings.tmp_dir)
        try:
            proc = subprocess.Popen(_command(component, settings.model_memory_mb),
                                    stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=log,
                                    env=_child_env(), start_new_session=True)
        except BaseException:
            log.close()
            raise
        _slot.host = proc, log, signature
    proc, log, _ = _slot.host
    log.seek(0)
    log.truncate()
    try:
        proc.stdin.write(json.dumps({**request, "timeout": timeout}).encode() + b"\n")
        proc.stdin.flush()
        deadline = time.monotonic() + timeout
        line = bytearray()
        while not line.endswith(b"\n"):
            check_stopping(stopping)
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError("rosetta timed out")
            if select.select([proc.stdout], [], [], min(remaining, 0.2))[0]:
                chunk = os.read(proc.stdout.fileno(), 65536)
                if not chunk:
                    raise ValueError("rosetta child exited")
                line.extend(chunk)
                if len(line) > MAX_RESPONSE_BYTES:
                    raise ValueError(f"rosetta response exceeds {MAX_RESPONSE_BYTES} bytes")
        response = json.loads(line)
    except Stopped:
        close()
        raise
    except (OSError, ValueError) as exc:
        log.seek(max(0, log.tell() - 2000))
        tail = log.read(2000).decode("utf-8", "replace").strip()
        close()
        raise ValueError(f"{exc} {tail}".strip()) from exc
    if not isinstance(response, dict):
        raise ValueError("invalid rosetta response")
    if "error" in response:
        error = response["error"]
        if request.get("op") == MATERIAL_OP and (permanent := _package_problem(response.get("code"), error)):
            raise PermanentFailure(permanent)
        raise ValueError(error)
    return response


def _package_problem(code, error):
    """The words a generated folder shows when materialExport fails because
    of the file itself, or None. Only these, matched by code and message as
    rosetta 519ec66 words them, are permanent (the same file fails the same
    way); any other answer, including the same codes with other messages
    (the host's request, a component limit or bug), is an ordinary failure.

    - "operation.unsupported: materialExport reads usd-toolbox material
      packages (…): missing required input `customLayerData`": not a package.
    - the same with "`textures/<sha>.<ext>`": a package missing a texture.
    - "request.invalid: the package holds several materials; …"."""
    message = error.split(": ", 1)[1] if error.startswith(f"{code}: ") else ""
    if code == "request.invalid" and message.startswith(SEVERAL_MATERIALS):
        return error
    if code == NOT_A_PACKAGE and (found := PACKAGE_INPUT.fullmatch(message)):
        if found["input"] == "customLayerData":
            return "this file is not a material package"
        return f"this material package can't be read: missing required input `{found['input']}`"
    return None


def convert(component, settings, source, root, work, target, timeout, stopping=None):
    mime = MIME[target]
    request = {"op": "convert", "source": str(source), "root": str(root), "out": str(work), "target": target}
    response = _call(component, settings, request, timeout, stopping)
    output = (work / response["file"]).resolve()
    if not output.is_relative_to(work) or output.stat().st_size > settings.model_max_bytes:
        raise ValueError("invalid or oversized rosetta output")
    return output, mime


def _segment(part):
    return (part not in ("", ".", "..") and len(part.encode("utf-8")) <= 255
            and not any(c in "/\\:" or ord(c) < 0x20 or c == "\x7f" for c in part))


def check_names(names):
    """The component's relative file names: a file or one folder level, no
    traversal or absolute paths, unique ignoring case, bounded count."""
    if not isinstance(names, list) or len(names) > MAX_FILES:
        raise ValueError(f"rosetta material export must list at most {MAX_FILES} files")
    seen, folders = set(), set()
    for name in names:
        try:
            valid = isinstance(name, str) and len(name.encode("utf-8")) <= MAX_NAME_BYTES
        except UnicodeEncodeError:  # a lone surrogate from JSON
            valid = False
        if not valid:
            raise ValueError("invalid rosetta output name")
        parts = name.split("/")
        if len(parts) > 2 or not all(_segment(p) for p in parts):
            raise ValueError(f"invalid rosetta output name {name!r}")
        key = name.lower()
        if key in seen or key in folders:
            raise ValueError(f"duplicate rosetta output name {name!r}")
        seen.add(key)
        if len(parts) == 2:
            folders.add(parts[0].lower())
    if seen & folders:
        raise ValueError("rosetta output name used as both a file and a folder")
    return names


def _mime(name):
    return FILE_MIME.get(os.path.splitext(name)[1].lower(), "application/octet-stream")


def _material(component, settings, source, root, staging, target, max_px, timeout, stopping, list_only):
    """The task's directory (one segment under the output folder, as the
    component names it) and its report.files entries, checked."""
    request = {"op": MATERIAL_OP, "source": str(source), "root": str(root), "out": str(staging),
               "target": target, "maxPx": max_px, "listOnly": list_only}
    response = _call(component, settings, request, timeout, stopping)
    directory, files = response.get("directory"), response.get("files")
    if not isinstance(directory, str) or not _segment(directory):
        raise ValueError("invalid rosetta output directory")
    if not isinstance(files, list) or not all(isinstance(f, dict) for f in files):
        raise ValueError("rosetta material export has no files list")
    check_names([f.get("path") for f in files])
    for f in files:
        size, sha = f.get("bytes"), f.get("sha256")
        if size is not None and (type(size) is not int or size < 0) or sha is not None and (
                not isinstance(sha, str) or not is_sha256(sha)):
            raise ValueError(f"invalid rosetta file entry for {f['path']!r}")
    return directory, files


def material_names(component, settings, source, root, work, target, timeout, stopping=None):
    """The names material_export would write, without writing them."""
    staging = Path(tempfile.mkdtemp(prefix="rosetta-", dir=work.parent))
    _, files = _material(component, settings, source, root, staging, target, 512, timeout, stopping, True)
    return sorted(f["path"] for f in files)


def material_export(component, settings, source, root, work, target, max_px, timeout, stopping=None):
    """The component writes into a private folder beside work. Exactly the
    files it names move into work, each matching the bytes and sha256 it
    reports; anything else there fails the step."""
    staging = Path(tempfile.mkdtemp(prefix="rosetta-", dir=work.parent))
    directory, entries = _material(component, settings, source, root, staging, target, max_px, timeout, stopping,
                                   False)
    names = [f["path"] for f in entries]
    base = staging / directory
    if os.path.islink(base) or not base.is_dir() or os.listdir(staging) != [directory]:
        raise ValueError("rosetta output directory missing or not alone")
    found = set()
    for folder, dirs, files in os.walk(base):
        for name in dirs + files:
            path = os.path.join(folder, name)
            st = os.lstat(path)
            mode = st.st_mode
            if stat.S_ISLNK(mode) or not (stat.S_ISDIR(mode) or stat.S_ISREG(mode)):
                raise ValueError("rosetta output is not a regular file")
            if stat.S_ISREG(mode) and st.st_nlink != 1:
                raise ValueError("rosetta output is a hard link")
            if stat.S_ISREG(mode):
                found.add(Path(path).relative_to(base).as_posix())
    if found != set(names):
        raise ValueError("rosetta material export wrote different files than it listed")
    total = 0
    files = []
    for entry in sorted(entries, key=lambda f: f["path"]):
        name = entry["path"]
        path = base / name
        size = os.lstat(path).st_size
        total += size
        if total > settings.model_max_bytes:
            raise ValueError("rosetta material export exceeds the model byte limit")
        if entry.get("bytes") is not None and entry["bytes"] != size:
            raise ValueError(f"rosetta wrote {size} bytes for {name!r}, reported {entry['bytes']}")
        if entry.get("sha256") is not None:
            with path.open("rb") as f:
                if hashlib.file_digest(f, "sha256").hexdigest() != entry["sha256"]:
                    raise ValueError(f"rosetta output {name!r} does not match its reported sha256")
        target_path = work / name
        target_path.parent.mkdir(exist_ok=True)
        os.replace(path, target_path)
        files.append((target_path, _mime(name)))
    return files


def _supported(host):
    ops = set()
    for fmt in USD_FORMATS:
        for entry in host.capabilities(fmt).get("formats", []):
            if entry.get("available"):
                ops.update(name for name, op in (entry.get("operations") or {}).items()
                           if isinstance(op, dict) and op.get("state") in ("supported", "partial"))
    # "materialExport.revit" also counts as materialExport, as "convert.glb" does for convert.
    ops.update(name.split(".", 1)[0] for name in list(ops))
    return sorted(ops)


class _ComponentError(Exception):
    def __init__(self, error):
        error = error if isinstance(error, dict) else {"message": str(error)}
        self.code = error.get("code") if isinstance(error.get("code"), str) else None
        super().__init__(f"{self.code or 'rosetta'}: {error.get('message', '')}".strip())


def _files(manifest):
    """The materialExport entry's directory and report.files, as given: the
    entry's own file and bytes are ignored (a listOnly entry may omit them)."""
    result, = manifest["outputs"]
    if not result.get("ok"):
        raise _ComponentError(result.get("error"))
    files = (result.get("report") or {}).get("files")
    if not isinstance(files, list):
        raise ValueError("rosetta material export has no report.files")
    keep = ("path", "bytes", "sha256")
    return result.get("directory"), [{k: f[k] for k in keep if k in f} if isinstance(f, dict) else f for f in files]


def _serve(factory=None, argv=None):
    argv = sys.argv if argv is None else argv
    if factory is None:
        from ..preview.rosetta_host import Rosetta as factory
    host = factory(argv[1], memory_bytes=int(argv[2]) << 20)
    try:
        if argv[3:] == ["capabilities"]:
            print(json.dumps(_supported(host)), flush=True)
            return
        for line in sys.stdin:
            try:
                job = json.loads(line)
                if job.get("op", "convert") == "convert":
                    request = _request(job["target"])
                else:
                    request = _material_request(job["target"], job["maxPx"], job["listOnly"])
                manifest = host.derive_file(job["source"], request, job["out"], job["timeout"], input_root=job["root"])
                if request["tasks"][0]["op"] == "convert":
                    result, = manifest["outputs"]
                    if not result["ok"]:
                        raise ValueError(result["error"])
                    response = {"file": result["file"]}
                else:
                    directory, files = _files(manifest)
                    response = {"directory": directory, "files": files}
            except _ComponentError as exc:
                response = {"error": str(exc)[-2000:], "code": exc.code}
            except Exception as exc:
                response = {"error": str(exc)[-2000:]}
            print(json.dumps(response), flush=True)
    finally:
        host.close()


if __name__ == "__main__":
    _serve()
