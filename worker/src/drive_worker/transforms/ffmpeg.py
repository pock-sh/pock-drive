"""Bounded, local-file-only media operations. One deadline covers probe and encode."""

import hashlib
import json
import math
import os
import select
import shutil
import subprocess
import sys
import tempfile
import time
from fractions import Fraction
from functools import cache
from pathlib import Path

from ..media import FORMATS
from ..preview import _kill
from . import MEMORY_ENV, check_stopping, child_memory_mb, process_memory_mb

MEMORY_MB = 2048
# Bump when changing encoder arguments, metadata selection or container defaults.
RECIPE = b"ffmpeg/2"
THREADS = 4
VIDEO = {"h264": "libx264", "hevc": "libx265", "vp9": "libvpx-vp9", "av1": "libsvtav1"}
AUDIO = {"aac": "aac", "opus": "libopus", "flac": "flac"}


def _enum(values, default=None):
    schema = {"type": "string", "enum": list(values)}
    if default is not None:
        schema["default"] = default
    return schema


def _range(low, high, default=None, kind="integer"):
    schema = {"type": kind, "minimum": low, "maximum": high}
    if default is not None:
        schema["default"] = default
    return schema


FRAME_SETTINGS = {"every_seconds": _range(.1, 3600, 1, "number"),
                  "format": _enum(["jpg", "png"], "jpg")}
PROPERTIES = {
    "frame_list": FRAME_SETTINGS,
    "frames": {**FRAME_SETTINGS, "max_px": _range(2, 8192, 1280)},
    "transcode": {"container": _enum(["mp4", "webm"], "mp4"), "video_codec": _enum(VIDEO),
                  "audio_codec": _enum(["aac", "opus"]), "max_height": _range(2, 8192, 1080),
                  "crf": _range(0, 51, 23), "fps": _range(1, 120, kind="number")},
    "poster": {"at_seconds": _range(0, 604800, 0, "number"), "max_px": _range(2, 8192, 1280),
               "format": _enum(["jpg", "png"], "jpg")},
    "audio": {"codec": _enum(AUDIO, "aac"), "bitrate": _range(8, 512, 128)},
    "probe": {},
}


def operations(job_timeout, memory_mb=MEMORY_MB):
    ops = []
    for name, source, target, run_class in (
        ("transcode", "video", "video", "job"), ("poster", "video", "image", "inline"),
        ("frame_list", "video", "any", "inline"), ("frames", "video", "image", "job"),
        ("audio", "any", "audio", "job"), ("probe", "any", "any", "inline"),
    ):
        port = {"frame_list": "list", "frames": "frames"}.get(name, "out")
        ops.append({"id": "ffmpeg." + name, "class": run_class, "deterministic": True,
                    "timeout_seconds": 30 if run_class == "inline" else max(1, math.ceil(job_timeout)),
                    "memory_mb": memory_mb, "inputs": [{"name": "in", "kind": source, "set": False}],
                    "outputs": [{"name": port, "kind": target, "set": name == "frames"}],
                    "settings": {"type": "object", "properties": PROPERTIES[name], "required": []}})
    return ops


def _environment():
    return {"PATH": os.environ["PATH"], "LC_ALL": "C", "HOME": "/nonexistent", "MALLOC_ARENA_MAX": "2"}


def _tool_lines(*args):
    return subprocess.check_output(args, text=True, env=_environment(), timeout=15).splitlines()


def _mac_libraries(binary):
    def expand(name, image):
        return name.replace("@loader_path", str(image.parent)).replace("@executable_path", str(binary.parent))

    @cache
    def rpaths(image):
        lines = _tool_lines("otool", "-l", image)
        return [Path(expand(line.strip()[5:].split(" (offset ", 1)[0], image))
                for line in lines if line.strip().startswith("path ")]

    libraries = set()
    pending = [(binary, ())]
    while pending:
        image, parents = pending.pop()
        lines = _tool_lines("otool", "-L", image)
        if not lines or not lines[0].endswith(":"):
            raise ValueError(f"could not inspect shared libraries of {image}")
        # otool lists a dylib's own install name before its dependencies.
        dependencies = lines[1:] if image == binary else lines[2:]
        for line in dependencies:
            name = line.strip().split(" (compatibility version", 1)[0]
            path = Path(expand(name, image))
            if name.startswith("@rpath/"):
                candidates = (directory / name[7:] for loader in (image, *parents) for directory in rpaths(loader))
                path = next((p for p in candidates if p.is_file()), path)
            if not path.is_absolute():
                raise ValueError(f"unresolved ffmpeg library {name} in {image}")
            path = path.resolve()
            if path not in libraries:
                libraries.add(path)
                if path.is_file():
                    pending.append((path, (image, *parents)))
    return libraries


def _shared_libraries(binary):
    if sys.platform == "darwin":
        return _mac_libraries(binary)
    libraries = set()
    for line in _tool_lines("ldd", binary):
        name = line.strip().split(" => ")[-1].rsplit(" (", 1)[0]
        if name.startswith("/"):
            libraries.add(Path(name).resolve(strict=True))
        elif "=>" in line:
            raise ValueError(f"unresolved ffmpeg shared library: {line.strip()}")
    return libraries


@cache
def digest():
    versions = [subprocess.check_output([binary, "-version"], env=_environment(), timeout=5)
                for binary in ("ffmpeg", "ffprobe")]
    parts = [RECIPE, FORMATS.encode(), *versions]
    binary = Path(shutil.which("ffmpeg")).resolve()
    for path in sorted(_shared_libraries(binary)):
        if sys.platform == "darwin" and not path.is_file() and (
                path.is_relative_to("/System/Library") or path.is_relative_to("/usr/lib")):
            # A cache image has no standalone file. Hash Apple's dump of its
            # immutable code and build UUID. DATA includes process-local fixups.
            command = ["dyld_info", "-uuid", "-section_bytes", "__TEXT", "__text", path]
            with subprocess.Popen(command, stdout=subprocess.PIPE, env=_environment()) as child:
                fingerprint = hashlib.file_digest(child.stdout, "sha256").digest()
                if child.wait():
                    raise ValueError(f"could not fingerprint cached system image {path}")
        else:
            with path.open("rb") as library:
                fingerprint = hashlib.file_digest(library, "sha256").digest()
        parts.extend((os.fsencode(path), fingerprint))
    return hashlib.sha256(b"\0".join(parts)).hexdigest()


def _settings(op, supplied):
    schema = PROPERTIES[op]
    if supplied.keys() - schema.keys():
        raise ValueError("unknown ffmpeg setting")
    values = {}
    for key, field in schema.items():
        if key not in supplied and "default" not in field:
            continue
        value = supplied.get(key, field.get("default"))
        if "enum" in field:
            valid = value in field["enum"]
        else:
            if field["type"] == "integer" and type(value) is float and value.is_integer():
                value = int(value)
            types = (int,) if field["type"] == "integer" else (float, int)
            valid = type(value) in types and field["minimum"] <= value <= field["maximum"]
        if not valid:
            raise ValueError(f"invalid {key}")
        values[key] = value
    return values


def _frame_count(duration, interval):
    try:
        seconds = Fraction(str(duration))
    except ValueError:
        raise ValueError("frame sampling needs a positive container duration") from None
    if seconds <= 0:
        raise ValueError("frame sampling needs a positive container duration")
    return min(10000, math.ceil(seconds / Fraction(str(interval))))


def _encoding(op, s, count=None):
    if op in ("poster", "frames"):
        px = s["max_px"]
        scale = f"scale='min(iw,{px})':'min(ih,{px})':force_original_aspect_ratio=decrease"
        if op == "frames":
            rate = 1 / Fraction(str(s["every_seconds"]))
            scale += f",fps={rate}:start_time=0:round=up:eof_action=pass,tpad=stop=-1:stop_mode=clone"
        args = ["-map", "0:V:0", "-an", "-frames:v", str(count or 1), "-vf", scale]
        return args, s["format"], {"png": "image/png", "jpg": "image/jpeg"}[s["format"]]
    if op == "audio":
        codec = s["codec"]
        args = ["-map", "0:a:0", "-vn", "-c:a", AUDIO[codec]]
        if codec != "flac":
            args += ["-b:a", f"{s['bitrate']}k"]
        ext, mime = {"aac": ("m4a", "audio/mp4"), "opus": ("opus", "audio/ogg"), "flac": ("flac", "audio/flac")}[codec]
        return args, ext, mime

    webm = s["container"] == "webm"
    video = s.get("video_codec", "vp9" if webm else "h264")
    audio = s.get("audio_codec", "opus" if webm else "aac")
    if webm and (video not in ("vp9", "av1") or audio != "opus"):
        raise ValueError("WebM requires VP9 or AV1 video and Opus audio")
    scale = f"scale=iw:'min(ih,{s['max_height']})':force_original_aspect_ratio=decrease:force_divisible_by=2"
    args = ["-map", "0:V:0", "-map", "0:a:0?", "-c:v", VIDEO[video], "-vf", scale,
            "-pix_fmt", "yuv420p", "-crf", str(s["crf"]), "-c:a", AUDIO[audio]]
    if video == "vp9":
        args += ["-b:v", "0"]
    if video == "hevc":
        args += ["-x265-params", "pools=2"]
    if video == "av1":
        args += ["-svtav1-params", "lp=2"]
    if "fps" in s:
        args += ["-r", str(s["fps"])]
    return args, s["container"], "video/" + s["container"]


def _run(args, work, deadline, ctx, consume):
    """Drain stdout as it arrives, including partial progress lines. Keep stderr on disk."""
    remaining = deadline - time.monotonic()
    if remaining <= 0:
        raise ValueError("ffmpeg timed out")
    cmd = [sys.executable, "-m", "drive_worker.transforms.ffmpeg", str(remaining),
           str(ctx.settings.max_fetch_bytes), *args]
    with tempfile.TemporaryFile(dir=work) as log:
        env = _environment()
        env[MEMORY_ENV] = str(process_memory_mb(ctx.settings, MEMORY_MB))
        proc = subprocess.Popen(cmd, env=env, cwd=work, start_new_session=True,
                                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=log)
        try:
            eof = False
            while True:
                check_stopping(ctx.stopping)
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise ValueError("ffmpeg timed out")
                if eof:
                    try:
                        proc.wait(timeout=min(.2, remaining))
                        break
                    except subprocess.TimeoutExpired:
                        continue
                if select.select([proc.stdout], [], [], min(.2, remaining))[0]:
                    chunk = os.read(proc.stdout.fileno(), 65536)
                    if chunk:
                        consume(chunk)
                    else:
                        eof = True
        finally:
            if proc.poll() is None:
                _kill(proc)
            proc.stdout.close()
        if proc.returncode:
            log.seek(max(0, log.tell() - 2000))
            raise ValueError(f"{args[0]} exited {proc.returncode}: {log.read().decode('utf8', 'replace').strip()}")


def execute(step, paths, root, out, ctx, timeout):
    deadline = time.monotonic() + timeout
    check_stopping(ctx.stopping)
    src, = paths["in"]
    src = Path(src).resolve()
    if not src.is_relative_to(root.resolve()) or not src.is_file():
        raise ValueError("ffmpeg requires a staged input file")
    op = step["op"].removeprefix("ffmpeg.")
    settings = _settings(op, step["settings"])
    local = ["-protocol_whitelist", "file", "-format_whitelist", FORMATS]
    info = bytearray()

    def metadata(chunk):
        if len(info) + len(chunk) > 4 * 1024 * 1024:
            raise ValueError("ffprobe metadata exceeds size limit")
        info.extend(chunk)

    select_video = ["-select_streams", "V:0"] if op in ("frames", "frame_list") else []
    _run(["ffprobe", "-v", "error", "-threads", str(THREADS), *local, *select_video, "-show_entries",
          "stream=index,codec_type,codec_name,width,height:format=format_name,duration",
          "-of", "json", "-i", str(src)], out, deadline, ctx, metadata)
    meta = json.loads(info)
    if op == "probe":
        path = out / "metadata.json"
        path.write_bytes(json.dumps({k: meta[k] for k in ("format", "streams")}, sort_keys=True).encode())
        return {"out": [(path, "application/json")]}

    count = None
    if op in ("frame_list", "frames"):
        if not any(stream["codec_type"] == "video" for stream in meta["streams"]):
            raise ValueError("frame sampling requires a video stream")
        count = _frame_count(meta["format"].get("duration"), settings["every_seconds"])
        names = [f"frame_{i:06d}.{settings['format']}" for i in range(1, count + 1)]
        if op == "frame_list":
            path = out / "list.json"
            path.write_bytes(json.dumps(names, separators=(",", ":")).encode())
            return {"list": [(path, "application/json")]}

    args, ext, mime = _encoding(op, settings, count)
    path = out / (("frame_%06d." if op == "frames" else "result.") + ext)
    try:
        duration = float(meta["format"].get("duration", 0))
    except (TypeError, ValueError):
        duration = 0
    pending = b""

    def progress(chunk):
        nonlocal pending
        *lines, pending = (pending + chunk).split(b"\n")
        if op != "poster" and math.isfinite(duration) and duration > 0:
            for line in lines:
                key, _, value = line.partition(b"=")
                if key == b"out_time_us" and value.lstrip(b"-").isdigit():
                    percent = int(int(value) / (duration * 10000))
                    ctx.report_percent(max(0, min(99, percent)))

    seek = ["-ss", str(settings["at_seconds"])] if op == "poster" else []
    # The bitexact muxer flag suppresses random WebM segment IDs and Ogg serials.
    _run(["ffmpeg", "-v", "error", "-nostdin", "-nostats", "-progress", "pipe:1",
          "-threads", str(THREADS), "-filter_threads", str(THREADS), *local, *seek, "-i", str(src), "-fflags", "+bitexact", "-map_metadata", "-1",
          "-map_chapters", "-1", "-sn", "-dn", *args, "-threads", str(THREADS), str(path)], out, deadline, ctx, progress)
    if op == "frames":
        files = [(out / name, mime) for name in names]
        if not all(file.is_file() and file.stat().st_size for file, _ in files):
            raise ValueError("ffmpeg produced an incomplete frame set")
        return {"frames": files}
    if not path.is_file() or not path.stat().st_size:
        raise ValueError("ffmpeg produced no output")
    return {"out": [(path, mime)]}


if __name__ == "__main__":
    # Set limits in this single-threaded child before replacing it with the
    # converter. preexec_fn is unsafe in the worker's threaded parent.
    import resource
    from ..preview.render import limit

    if sys.platform == "linux":
        allowed_cpus = sorted(os.sched_getaffinity(0))
        os.sched_setaffinity(0, allowed_cpus[:THREADS])
    limit(child_memory_mb(MEMORY_MB), math.ceil(float(sys.argv[1]) * THREADS))
    maximum = int(sys.argv[2])
    resource.setrlimit(resource.RLIMIT_FSIZE, (maximum, maximum))
    os.execvp(sys.argv[3], sys.argv[3:])
