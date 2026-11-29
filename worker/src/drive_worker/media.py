"""ffmpeg/ffprobe for the media and transcribe jobs: what a file holds, its
keyframes by scene change, and its sound as 16 kHz mono windows. ``src`` is a
presigned URL, so only what's needed is read, however big the file.

Like the video preview (preview/video.py), ffmpeg only gets the protocols the
input needs and the demuxers for ordinary media files: nothing that follows a
playlist or a concat list to other files."""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import time
from dataclasses import dataclass, field
from typing import Any, Callable

from .preview.video import FORMATS as VIDEO_FORMATS
from .preview.video import _protocols

FORMATS = VIDEO_FORMATS + ",mp3,wav,flac,aac,aiff,caf,w64"


class Unavailable(Exception):
    """ffmpeg isn't installed here."""


def available() -> bool:
    return bool(shutil.which("ffmpeg") and shutil.which("ffprobe"))


def _input(src: str) -> list[str]:
    return ["-protocol_whitelist", _protocols(src), "-format_whitelist", FORMATS]


def _run(args: list[str], timeout: float, alive: Callable[[], None] | None = None) -> subprocess.CompletedProcess:
    """Run to completion within ``timeout``; ``alive`` is called every minute
    meanwhile (a long decode renews its job lease)."""
    proc = subprocess.Popen(args, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    until = time.monotonic() + max(1.0, timeout)
    while True:
        try:
            out, err = proc.communicate(timeout=max(0.1, min(60.0, until - time.monotonic())))
            break
        except subprocess.TimeoutExpired:
            if time.monotonic() >= until:
                proc.kill()
                proc.communicate()
                raise
            if alive is not None:
                alive()
    if proc.returncode != 0:
        tail = err[-300:].decode("utf-8", "replace").strip()
        raise ValueError(f"{os.path.basename(args[0])} exited {proc.returncode}: {tail}")
    return subprocess.CompletedProcess(args, proc.returncode, out, err)


@dataclass
class Probe:
    duration: float = 0.0
    video: bool = False
    audio: bool = False
    width: int = 0
    height: int = 0


def probe(src: str, timeout: float = 60.0) -> Probe:
    """Streams and length. Cover art in an audio file (an attached picture)
    is not video."""
    if not available():
        raise Unavailable("media indexing needs ffmpeg")
    raw = _run(
        ["ffprobe", "-v", "error", *_input(src), "-show_entries",
         "stream=codec_type,width,height:stream_disposition=attached_pic:format=duration", "-of", "json", src],
        timeout,
    ).stdout
    info: dict[str, Any] = json.loads(raw or b"{}")
    p = Probe()
    try:
        p.duration = max(0.0, float((info.get("format") or {}).get("duration") or 0))
    except (TypeError, ValueError):
        pass
    for st in info.get("streams") or []:
        kind = st.get("codec_type")
        if kind == "audio":
            p.audio = True
        elif kind == "video" and not (st.get("disposition") or {}).get("attached_pic"):
            if not p.video:
                p.width, p.height = int(st.get("width") or 0), int(st.get("height") or 0)
            p.video = True
    return p


# --- keyframes --------------------------------------------------------------------

FRAME_PX = 512
_PTS = re.compile(rb"\bn:\s*\d+\s+pts:\s*-?\d+\s+pts_time:\s*(-?[0-9.]+)")


@dataclass
class Frame:
    t: float
    path: str


def keyframes(src: str, out_dir: str, *, gap: float, max_gap: float, scene: float, limit: int,
              max_seconds: float, timeout: float, alive: Callable[[], None] | None = None) -> list[Frame]:
    """Up to ``limit`` frames (JPEG, longest side FRAME_PX) that start a new
    shot: a scene change at least ``gap`` seconds after the last pick, or any
    frame ``max_gap`` seconds after it (a long static shot still gets one).
    Only keyframes are decoded, so even a long video is read quickly; a codec
    that yields none that way is sampled every ``gap`` seconds instead."""
    pick = (f"select='isnan(prev_selected_t)+gte(t-prev_selected_t,{gap:g})"
            f"*(gt(scene,{scene:g})+gte(t-prev_selected_t,{max_gap:g}))'")
    scale = f"scale='if(gte(iw,ih),min({FRAME_PX},iw),-2)':'if(gte(iw,ih),-2,min({FRAME_PX},ih))'"
    started = time.monotonic()
    for attempt, (pre, vf) in enumerate(((["-skip_frame", "nokey"], pick), ([], f"fps=1/{gap:g}"))):
        for name in os.listdir(out_dir):
            if name.startswith("f") and name.endswith(".jpg"):
                os.remove(os.path.join(out_dir, name))
        proc = _run(
            ["ffmpeg", "-v", "info", "-nostdin", "-hide_banner", *pre, *_input(src), "-t", f"{max_seconds:g}",
             "-i", src, "-map", "0:v:0", "-an", "-sn", "-dn", "-vf", f"{vf},{scale},showinfo",
             "-fps_mode", "vfr", "-frames:v", str(limit), "-q:v", "4", os.path.join(out_dir, "f%05d.jpg")],
            timeout - (time.monotonic() - started),
            alive,
        )
        times = [float(m.group(1)) for m in _PTS.finditer(proc.stderr)]
        files = sorted(n for n in os.listdir(out_dir) if n.startswith("f") and n.endswith(".jpg"))
        frames = [Frame(max(0.0, t), os.path.join(out_dir, f)) for t, f in zip(times, files)]
        if frames or attempt == 1:
            return frames
    return []


@dataclass
class Segment:
    start: float
    end: float
    frames: list[Frame] = field(default_factory=list)

    @property
    def middle(self) -> Frame:
        return self.frames[len(self.frames) // 2]


def frame_spacing(duration: float, gap: float, max_gap: float, limit: int) -> tuple[float, float]:
    """(gap, max_gap) stretched so ``limit`` frames cover the whole video: a
    3-hour recording gets a frame every ~36 s at most, not 300 from its first
    hour."""
    if duration > 0 and limit > 0:
        gap = max(gap, duration / limit)
        max_gap = max(max_gap, 2 * gap)
    return gap, max_gap


def _cos(a: list[float], b: list[float]) -> float:
    return sum(x * y for x, y in zip(a, b))


def shots(frames: list[Frame], vectors: list[list[float]], duration: float, seconds: float,
          per_segment: int, similarity: float) -> list[Segment]:
    """Consecutive frames grouped into shots: a frame joins the current group
    while it looks like the previous one (cosine of their image embeddings >=
    ``similarity``), for at most ``seconds`` and ``per_segment`` frames. A
    segment ends where the next one starts, the last at the end of the video.
    Measured on test clips, this keeps per-frame precision (a group never
    mixes two scenes) with fewer, steadier chunks than fixed time windows."""
    out: list[Segment] = []
    prev: list[float] | None = None
    for f, vec in zip(frames, vectors):
        cur = out[-1] if out else None
        if (cur is None or f.t - cur.start >= seconds or len(cur.frames) >= per_segment
                or prev is None or _cos(prev, vec) < similarity):
            out.append(Segment(f.t, f.t, [f]))
        else:
            cur.frames.append(f)
        prev = vec
    for i, seg in enumerate(out):
        nxt = out[i + 1].start if i + 1 < len(out) else max(duration, seg.frames[-1].t)
        seg.end = max(seg.frames[-1].t, nxt)
    return out


# --- sound ------------------------------------------------------------------------

SAMPLE_RATE = 16000


def audio_window(src: str, start: float, length: float, codec: str, timeout: float) -> bytes:
    """``length`` seconds from ``start`` as 16 kHz mono ``codec`` (wav or
    flac) bytes; empty past the end."""
    fmt = {"wav": ["-c:a", "pcm_s16le", "-f", "wav"], "flac": ["-c:a", "flac", "-f", "flac"]}[codec]
    return _run(
        ["ffmpeg", "-v", "error", "-nostdin", *_input(src), "-ss", f"{start:.3f}", "-t", f"{length:.3f}",
         "-i", src, "-map", "0:a:0", "-vn", "-sn", "-dn", "-ac", "1", "-ar", str(SAMPLE_RATE), *fmt, "pipe:1"],
        timeout,
    ).stdout


def wav_loudness(wav: bytes) -> tuple[float, float]:
    """(seconds, peak dBFS) of 16-bit mono WAV bytes; -inf for silence."""
    import math

    import numpy as np

    pos = wav.find(b"data")
    if pos < 0:
        return 0.0, float("-inf")
    samples = np.frombuffer(wav[pos + 8 : len(wav) - (len(wav) - pos - 8) % 2], dtype="<i2")
    if samples.size == 0:
        return 0.0, float("-inf")
    peak = int(np.abs(samples.astype(np.int32)).max())
    return samples.size / SAMPLE_RATE, (20 * math.log10(peak / 32768) if peak else float("-inf"))


def windows(duration: float, length: float, cap: float) -> list[tuple[float, float]]:
    """(start, length) windows covering the first ``cap`` seconds."""
    end = min(duration, cap) if duration > 0 else cap
    out, t = [], 0.0
    while t < end - 0.05:
        out.append((t, min(length, end - t)))
        t += length
    return out
