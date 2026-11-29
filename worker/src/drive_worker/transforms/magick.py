import logging
"""Inspect and convert the first image frame under one bounded step deadline."""

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from ..preview import _child_env, _kill
from . import MEMORY_ENV, Stopped, check_stopping, child_memory_mb, process_memory_mb

log = logging.getLogger(__name__)

POLICY = Path(__file__).with_name("policy.xml")
FORMATS = {"jpg": "image/jpeg", "png": "image/png", "webp": "image/webp"}
# Process address space includes mapped pixel caches, libraries and encoder scratch.
# The most a conversion is given; the worker may give less (process_memory_mb),
# and then lowers the pixel cache's memory and map limits in proportion, so a
# big image spills to disk instead of failing. Output does not change.
MEMORY_MB = 4096
CACHE_MEMORY_MB, CACHE_MAP_MB = 768, 1536  # policy.xml's resource limits
# Bump when the conversion arguments or their interpretation change.
# 2: magick.negate and magick.grayscale.
RECIPE_VERSION = "magick.convert/2"
TIMEOUT = 30
OPERATIONS = ("magick.resize", "magick.convert", "magick.negate", "magick.grayscale")
# Which values each channel-selecting operation accepts, its default first.
# "all" keeps every colour channel (and alpha, untouched); the others give
# one greyscale channel without alpha.
CHANNELS = {"magick.negate": ("all", "luminance", "r", "g", "b", "a"),
            "magick.grayscale": ("luminance", "r", "g", "b", "a")}
_SINGLE = {
    # Rec. 709 luma of the stored (gamma-encoded) values, alpha ignored:
    # Y' = 0.2126 R' + 0.7152 G' + 0.0722 B'.
    "luminance": ["-alpha", "off", "-grayscale", "Rec709Luma"],
    "r": ["-channel", "R", "-separate", "+channel"],
    "g": ["-channel", "G", "-separate", "+channel"],
    "b": ["-channel", "B", "-separate", "+channel"],
    # Opaque inputs (no alpha channel) give white.
    "a": ["-alpha", "extract"],
}


def environment(work=None):
    env = _child_env()
    # Never search the worker user's home for another policy or coder module.
    for name in ("MAGICK_HOME", "MAGICK_CODER_MODULE_PATH", "MAGICK_FILTER_MODULE_PATH"):
        env.pop(name, None)
    env.update(MAGICK_CONFIGURE_PATH=str(POLICY.parent), HOME="/nonexistent",
               XDG_CONFIG_HOME="/nonexistent", LC_ALL="C")
    if work is not None:
        env["MAGICK_TEMPORARY_PATH"] = str(work)
    return env


def _command(args, timeout):
    # A fresh interpreter sets limits before exec. preexec_fn is unsafe in the
    # multithreaded worker.
    return [sys.executable, "-m", "drive_worker.transforms.magick", str(timeout), *args]


def digest():
    env = environment()
    version = subprocess.check_output(_command(["-version"], 5), env=env, timeout=5)
    if b"ImageMagick 7." not in version:
        raise ValueError("magick requires ImageMagick 7")
    policy = subprocess.check_output(_command(["-list", "policy"], 5), env=env, timeout=5)
    paths = [line[6:] for line in policy.splitlines() if line.startswith(b"Path: ") and line != b"Path: [built-in]"]
    if paths != [os.fsencode(POLICY)]:
        loaded = os.fsdecode(b", ".join(paths))
        # A developer's machine (Homebrew) always loads its own policy file as
        # well. Local dev may allow that: the hostile-read probes still have to
        # pass before the provider registers, and the extra policy is part of
        # the digest. Production images must load the shipped policy alone.
        if os.environ.get("DRIVE_WORKER_MAGICK_EXTRA_POLICY") != "allow" or os.fsencode(POLICY) not in paths:
            raise ValueError("expected only the shipped ImageMagick policy; loaded " + loaded)
        log.warning("ImageMagick also loads %s (allowed by DRIVE_WORKER_MAGICK_EXTRA_POLICY)", loaded)
    # Installation directories do not change the policy or the resulting image.
    policy = policy.replace(b"Path: " + os.fsencode(POLICY), b"Path: policy.xml")
    recipe = [_arguments(op, "{size}", "{quality}", "{output}", channel)
              for op in OPERATIONS for channel in CHANNELS.get(op, (None,))]
    inputs = (version, POLICY.read_bytes(), policy, json.dumps(recipe).encode(), RECIPE_VERSION.encode())
    return hashlib.sha256(b"\0".join(inputs)).hexdigest()


def check_reads(tmp_dir):
    from PIL import Image

    with tempfile.TemporaryDirectory(dir=tmp_dir) as tmp:
        root = Path(tmp)
        # All probe references are private, harmless files in this directory.
        with Image.new("RGB", (1, 1)) as image:
            image.save(root / "local.png")
            image.save(root / "read.pdf")
        (root / "read.msl").write_text('<image><read filename="local.png"/></image>')
        (root / "read.txt").write_text("transform policy check")
        (root / "read.svg").write_text(
            '<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" '
            'width="1" height="1"><image width="1" height="1" xlink:href="local.png"/></svg>')
        (root / "read.ps").write_text("%!PS-Adobe-3.0\n%%BoundingBox: 0 0 1 1\nshowpage\n")
        for source in ("msl:read.msl", "text:read.txt", "label:probe", "url:" + (root / "local.png").as_uri(),
                       "read.svg", "read.ps", "read.pdf"):
            result = subprocess.run(_command([source, "out.png"], 5), env=environment(root), cwd=root,
                                    stdin=subprocess.DEVNULL, capture_output=True, timeout=5)
            if result.returncode == 0:
                raise ValueError(f"ImageMagick policy allowed {source}")
            if b"security policy" not in result.stderr and b"no decode delegate" not in result.stderr:
                raise ValueError(f"could not verify ImageMagick denial for {source}: {os.fsdecode(result.stderr[-500:])}")


def execute(step, paths, root, out, ctx, timeout):
    main, = paths["in"]
    memory_mb = process_memory_mb(ctx.settings, MEMORY_MB)
    return {"out": [convert(step["op"], step["settings"], main, out, timeout, ctx.stopping, memory_mb)]}


def cache_limits(memory_mb):
    """-limit arguments that keep the pixel cache inside a smaller cap."""
    if memory_mb >= MEMORY_MB:
        return []
    return ["-limit", "memory", f"{CACHE_MEMORY_MB * memory_mb // MEMORY_MB}MiB",
            "-limit", "map", f"{CACHE_MAP_MB * memory_mb // MEMORY_MB}MiB"]


def _integer(settings, key, low, high, default=None):
    value = settings.get(key, default)
    if type(value) is not int or not low <= value <= high:
        raise ValueError(f"{key} must be an integer in [{low}, {high}]")
    return value


def _arguments(op, size, quality, output, channel=None):
    """size None means no resize (optional for negate and grayscale)."""
    args = ["image[0]"]
    if op in CHANNELS:
        # Channels are named in RGB: CMYK and greyscale inputs are read as
        # sRGB first (a greyscale result is still written as greyscale).
        args.extend(["-colorspace", "sRGB", *_SINGLE.get(channel, [])])
        if op == "magick.negate":
            # Colour channels only: a bare -negate also inverts some images' alpha.
            args.extend(["-channel", "RGB", "-negate", "+channel"])
    if size is not None:
        args.extend(["-resize", f"{size}x{size}>"])
    return [*args, "-strip", "-define", "png:exclude-chunk=date,time", "-quality", str(quality), str(output)]


def _channel(op, settings):
    if op not in CHANNELS:
        return None
    value = settings.get("channel", CHANNELS[op][0])
    if value not in CHANNELS[op]:
        raise ValueError(f"channel must be one of {', '.join(CHANNELS[op])}")
    return value


def convert(op, settings, source, work, timeout, stopping=None, memory_mb=MEMORY_MB):
    check_stopping(stopping)
    if op not in OPERATIONS:
        raise ValueError("unknown magick operation")
    fmt = settings["format"]
    mime = FORMATS[fmt]
    quality = _integer(settings, "quality", 1, 100, 85)
    channel = _channel(op, settings)
    size = None
    if op == "magick.resize" or op in CHANNELS and settings.get("max_px") is not None:
        size = _integer(settings, "max_px", 16, 8192)
    # ImageMagick interprets even quoted filenames (e.g. frame selectors).
    # Use a fixed filename with magic-byte detection, taking the first frame.
    os.link(source, work / "image")
    output = work / ("result.jpeg" if fmt == "jpg" else "result." + fmt)
    args = _arguments(op, size, quality, output, channel)
    env = environment(work)
    env[MEMORY_ENV] = str(memory_mb)
    with tempfile.TemporaryFile(dir=work) as log:
        proc = subprocess.Popen(_command(["--check-size", *args], timeout), env=env, cwd=work,
                                stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
        try:
            deadline = time.monotonic() + timeout
            while True:
                check_stopping(stopping)
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise subprocess.TimeoutExpired(args, timeout)
                try:
                    proc.wait(timeout=min(remaining, 0.2))
                    break
                except subprocess.TimeoutExpired:
                    continue
        except Stopped:
            _kill(proc)
            raise
        except subprocess.TimeoutExpired:
            _kill(proc)
            reason = "magick timed out"
        else:
            if proc.returncode == 0:
                return output, mime
            reason = f"magick exited {proc.returncode}"
        log.seek(max(0, log.tell() - 2000))
        raise ValueError(f"{reason}: {log.read().decode('utf-8', 'replace').strip()}")


if __name__ == "__main__":
    from ..preview.render import limit

    memory_mb = child_memory_mb(MEMORY_MB)
    limit(memory_mb, float(sys.argv[1]))
    args = sys.argv[2:]
    if args[0] == "--check-size":
        args = args[1:]
        # The ImageMagick area resource controls spill to disk. Enforce the
        # actual pixel ceiling on the first frame before decoding it.
        probe = subprocess.run(["magick", "identify", "-ping", "-format", "%w %h", args[0]], stdout=subprocess.PIPE)
        if probe.returncode:
            sys.exit(probe.returncode)
        width, height = map(int, probe.stdout.split())
        if width * height > 256_000_000 or max(width, height) > 16384:
            sys.exit("image dimensions exceed pixel limit")
        args = [*cache_limits(memory_mb), *args]
    os.execvp("magick", ["magick", *args])
