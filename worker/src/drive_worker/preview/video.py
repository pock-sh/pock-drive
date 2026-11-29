"""Video: a poster frame (thumbnail and preview) and the size and length, with
ffprobe and ffmpeg. ``path`` may be a presigned URL, so only the parts ffmpeg
needs are read, however big the file.

ffmpeg follows references inside some formats (HLS playlists, concat lists)
to other files and URLs, so it only gets the protocols the input itself needs
and only the demuxers for ordinary video files."""

from __future__ import annotations

import io
import json
import shutil
import subprocess
from typing import Any

from PIL import Image

from .. import geo
from .render import Output, Unavailable

# Demuxers for ordinary video files; nothing that reads a playlist or list.
FORMATS = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpeg,mpegts,asf,flv,ogg"
# Big enough for a link card (1200 wide) and a player's still frame.
POSTER_PX = 1280


def _protocols(src: str) -> str:
    return "https,tls,tcp,crypto" if src.startswith("https://") else ("http,tcp" if src.startswith("http://") else "file")


def _run(args: list[str], out: Output) -> bytes:
    proc = subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True, timeout=out.remaining())
    if proc.returncode != 0:
        raise ValueError(f"{args[0]} exited {proc.returncode}")
    return proc.stdout


def probe(src: str, out: Output) -> dict[str, Any]:
    """Width and height as shown (rotation applied), duration, codec and
    where it was filmed (when the phone tagged it)."""
    raw = _run(
        ["ffprobe", "-v", "error", "-protocol_whitelist", _protocols(src), "-format_whitelist", FORMATS,
         "-select_streams", "v:0", "-show_entries",
         "stream=width,height,codec_name:stream_tags=rotate:stream_side_data=rotation:format=duration"
         ":format_tags=" + ",".join(geo.VIDEO_TAGS),
         "-of", "json", src],
        out,
    )
    info = json.loads(raw or b"{}")
    streams = info.get("streams") or []
    if not streams:
        raise ValueError("no video stream")
    st = streams[0]
    w, h = int(st.get("width") or 0), int(st.get("height") or 0)
    rot = 0
    for sd in st.get("side_data_list") or []:
        if "rotation" in sd:
            rot = int(float(sd["rotation"]))
    rot = rot or int(float((st.get("tags") or {}).get("rotate") or 0))
    if abs(rot) % 180 == 90:
        w, h = h, w
    meta: dict[str, Any] = {"format": "video", "width": w, "height": h}
    if st.get("codec_name"):
        meta["codec"] = st["codec_name"]
    try:
        meta["duration_s"] = round(float((info.get("format") or {}).get("duration")), 2)
    except (TypeError, ValueError):
        pass
    if loc := geo.from_video_tags((info.get("format") or {}).get("tags")):
        meta["location"] = loc
    return meta


def frame(src: str, at: float, out: Output) -> Image.Image:
    """One frame at ``at`` seconds, rotated as players show it, as PNG."""
    data = _run(
        ["ffmpeg", "-v", "error", "-nostdin", "-protocol_whitelist", _protocols(src), "-format_whitelist", FORMATS,
         "-ss", f"{at:.2f}", "-i", src, "-frames:v", "1", "-an", "-sn", "-f", "image2pipe", "-vcodec", "png", "pipe:1"],
        out,
    )
    if not data:
        raise ValueError("no frame decoded")
    im = Image.open(io.BytesIO(data))
    im.load()
    return im


def render_video(path: str, out: Output) -> None:
    if not shutil.which("ffmpeg") or not shutil.which("ffprobe"):
        raise Unavailable("video previews need ffmpeg")
    meta = probe(path, out)
    out.metadata = meta
    out.write()
    # A second in (or a tenth of a short clip) skips black lead-in frames.
    dur = float(meta.get("duration_s") or 0)
    at = min(1.0, dur * 0.1) if dur > 0 else 0.0
    try:
        im = frame(path, at, out)
    except ValueError:
        if at == 0:
            raise
        im = frame(path, 0.0, out)
    im = im.convert("RGB")
    # "poster", not "preview": the browser plays the video itself, and the
    # web app shows a preview in place of the file. The poster is for link
    # unfurls and the player's still frame.
    out.image("poster", im, POSTER_PX, quality=82)
    out.image("thumbnail", im, out.thumbnail_px)
