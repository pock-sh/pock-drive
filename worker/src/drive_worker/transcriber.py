"""Client for an OpenAI-compatible speech-to-text server
(``POST /v1/audio/transcriptions``, multipart): speaches/faster-whisper in the
cluster (deploy/*/transcriber.yaml); whisper.cpp's server speaks the same with
``--inference-path /v1/audio/transcriptions``.

    file=<audio>, model=<id>, response_format=verbose_json,
    timestamp_granularities[]=segment
    -> {"language": "en", "duration": 8.7,
        "segments": [{"start": 0.0, "end": 8.7, "text": "...",
                      "no_speech_prob": 0.01, "avg_logprob": -0.2}, ...]}
"""

from __future__ import annotations

import logging
from dataclasses import dataclass

import httpx

log = logging.getLogger(__name__)

# Whisper "hears" words in silence and music; a segment it thinks is probably
# not speech and wasn't sure of either is dropped.
NO_SPEECH = 0.6
LOW_LOGPROB = -1.0


class TranscriberUnavailable(Exception):
    """Can't be reached or isn't serving (retry later)."""


class TranscriberRejected(Exception):
    """Refused this audio."""


@dataclass
class Segment:
    start: float
    end: float
    text: str


def keep(seg: dict) -> bool:
    text = (seg.get("text") or "").strip()
    if not text:
        return False
    no_speech = float(seg.get("no_speech_prob") or 0)
    logprob = float(seg.get("avg_logprob") or 0)
    return not (no_speech > NO_SPEECH and logprob < LOW_LOGPROB)


class Transcriber:
    def __init__(self, url: str, key: str = "", model: str = "", timeout: float = 300.0):
        if not url:
            raise ValueError("DRIVE_TRANSCRIBE_URL is not set")
        headers = {"Authorization": f"Bearer {key}"} if key else {}
        self.model = model
        self.client = httpx.Client(base_url=url, headers=headers, timeout=httpx.Timeout(timeout, connect=5.0))

    def close(self) -> None:
        self.client.close()

    def transcribe(self, audio: bytes, filename: str = "audio.flac", mime: str = "audio/flac",
                   offset: float = 0.0) -> tuple[str, list[Segment]]:
        """(language, segments with times shifted by ``offset``)."""
        data = {"response_format": "verbose_json", "timestamp_granularities[]": "segment", "temperature": "0"}
        if self.model:
            data["model"] = self.model
        try:
            resp = self.client.post("/v1/audio/transcriptions", data=data, files={"file": (filename, audio, mime)})
        except (httpx.TransportError, httpx.TimeoutException) as exc:
            raise TranscriberUnavailable(f"{type(exc).__name__}: {exc}") from exc
        if resp.status_code in (401, 403):
            log.error("transcriber rejected credentials", extra={"status": resp.status_code})
            raise TranscriberUnavailable(f"transcriber auth failed ({resp.status_code})")
        if resp.status_code in (404, 429, 502, 503, 504):
            raise TranscriberUnavailable(f"transcriber returned {resp.status_code}")
        if resp.status_code >= 400:
            raise TranscriberRejected(f"transcriber returned {resp.status_code}: {resp.text[:300]}")
        try:
            body = resp.json()
        except ValueError as exc:
            raise TranscriberUnavailable("malformed transcriber response") from exc
        out = []
        for seg in body.get("segments") or []:
            if not keep(seg):
                continue
            try:
                start, end = float(seg["start"]) + offset, float(seg["end"]) + offset
            except (KeyError, TypeError, ValueError):
                continue
            out.append(Segment(round(start, 2), round(max(start, end), 2), " ".join(seg["text"].split())))
        return str(body.get("language") or ""), out


def passages(segs: list[Segment], size: int) -> list[Segment]:
    """Consecutive segments merged into ~``size``-char passages, each keeping
    the start of its first segment and the end of its last."""
    out: list[Segment] = []
    cur: Segment | None = None
    for s in segs:
        if cur is not None and len(cur.text) + 1 + len(s.text) > size:
            out.append(cur)
            cur = None
        if cur is None:
            cur = Segment(s.start, s.end, s.text)
        else:
            cur.text += " " + s.text
            cur.end = s.end
    if cur is not None:
        out.append(cur)
    return out
