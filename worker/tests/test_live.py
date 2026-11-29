"""Opt-in checks against the real embedder (DRIVE_EMBED_LIVE=1, tunnel up) and
the transcriber (DRIVE_TRANSCRIBE_LIVE=1 with DRIVE_TRANSCRIBE_URL/_KEY; it
speaks with macOS ``say`` unless DRIVE_TRANSCRIBE_SAMPLE names a recording of
someone saying "fire extinguisher")."""

from __future__ import annotations

import io
import os
import shutil
import subprocess

import pytest
from PIL import Image

import fixtures as fx
from conftest import cosine
from drive_worker.embedder import Embedder, Item, document_prompt, query_prompt
from drive_worker.thumbnails import embed_image

live_embed = pytest.mark.skipif(os.environ.get("DRIVE_EMBED_LIVE") != "1", reason="set DRIVE_EMBED_LIVE=1")
live_transcribe = pytest.mark.skipif(os.environ.get("DRIVE_TRANSCRIBE_LIVE") != "1", reason="set DRIVE_TRANSCRIBE_LIVE=1")


@pytest.fixture
def live():
    e = Embedder(os.environ["DRIVE_EMBED_URL"], os.environ.get("DRIVE_EMBED_KEY", ""), timeout=60)
    yield e
    e.close()


@live_embed
def test_text_query_ranks_matching_passage_first(live):
    q, timber, plumbing = live.embed([
        Item("text", text=query_prompt("timber cladding")),
        Item("text", text=document_prompt("Facade spec", fx.TIMBER)),
        Item("text", text=document_prompt("Services spec", fx.PLUMBING)),
    ])
    assert len(q) == 768 and abs(sum(x * x for x in q) - 1) < 1e-4
    assert cosine(q, timber) > cosine(q, plumbing) + 0.05


@live_embed
def test_image_embeds_in_shared_space(live):
    def solid(color):
        im = Image.new("RGB", (640, 480), color)
        out = io.BytesIO()
        im.save(out, "PNG")
        return embed_image(out.getvalue())

    red, blue = live.embed([Item("image", image=solid((220, 20, 20))), Item("image", image=solid((20, 20, 220)))])
    q_red, q_blue = live.embed([
        Item("text", text=query_prompt("a solid red picture")),
        Item("text", text=query_prompt("a solid blue picture")),
    ])
    assert cosine(red, q_red) > cosine(red, q_blue)
    assert cosine(blue, q_blue) > cosine(blue, q_red)


def _jpeg(color) -> bytes:
    out = io.BytesIO()
    Image.new("RGB", (512, 288), color).save(out, "JPEG", quality=85)
    return out.getvalue()


@live_embed
def test_frames_and_audio_embed_in_the_same_space(live):
    """A shot's frames pool into one vector; a sound window is a vector too."""
    import math
    import struct
    import wave

    shot, red = live.embed([Item("frames", frames=[_jpeg((200, 30, 30)), _jpeg((210, 40, 40))]),
                            Item("image", image=_jpeg((200, 30, 30)))])
    assert len(shot) == 768 and cosine(shot, red) > 0.8
    pcm = b"".join(struct.pack("<h", int(8000 * math.sin(2 * math.pi * 440 * i / 16000))) for i in range(16000 * 3))
    out = io.BytesIO()
    with wave.open(out, "wb") as w:
        w.setnchannels(1), w.setsampwidth(2), w.setframerate(16000), w.writeframes(pcm)
    (tone,) = live.embed([Item("audio", audio=out.getvalue())])
    assert len(tone) == 768 and abs(sum(x * x for x in tone) - 1) < 1e-3


def _speech(tmp_path) -> tuple[bytes, str]:
    sample = os.environ.get("DRIVE_TRANSCRIBE_SAMPLE")
    if sample:
        with open(sample, "rb") as f:
            return f.read(), os.path.basename(sample)
    if not shutil.which("say") or not shutil.which("ffmpeg"):
        pytest.skip("needs macOS say + ffmpeg, or DRIVE_TRANSCRIBE_SAMPLE")
    aiff, flac = tmp_path / "s.aiff", tmp_path / "s.flac"
    subprocess.run(["say", "-o", str(aiff), "Check the fire extinguisher on level three before Friday."], check=True)
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", str(aiff), "-ac", "1", "-ar", "16000", str(flac)], check=True)
    return flac.read_bytes(), "s.flac"


@live_transcribe
def test_transcriber_returns_timed_text(tmp_path):
    from drive_worker.config import Settings
    from drive_worker.transcriber import Transcriber

    audio, name = _speech(tmp_path)
    model = os.environ.get("DRIVE_TRANSCRIBE_MODEL") or Settings.transcribe_model
    t = Transcriber(os.environ["DRIVE_TRANSCRIBE_URL"], os.environ.get("DRIVE_TRANSCRIBE_KEY", ""), model, timeout=120)
    try:
        lang, segs = t.transcribe(audio, name, offset=100.0)
    finally:
        t.close()
    text = " ".join(s.text for s in segs).lower()
    assert lang.startswith("en") and "extinguisher" in text
    assert segs[0].start >= 100.0 and segs[-1].end > segs[0].start
