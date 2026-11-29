"""Client for the llama.cpp ``llama-server`` embedding endpoint
(OpenAI-compatible ``POST /v1/embeddings``) serving EmbeddingGemma 2.

Text inputs are plain strings with the document prompt. Images use the
llama.cpp multimodal input shape (needs the server started with ``--mmproj``):

    {"input": [{"content": [{"type": "image_url",
                             "image_url": {"url": "data:image/jpeg;base64,..."}}]}],
     "encoding_format": "float"}

Each input object yields one embedding; images take no text prefix. The same
shape carries several pictures (a video segment's frames, pooled into one
vector) and audio (``input_audio``, 16 kHz mono WAV; ~25 tokens a second, so
an 8K context holds ~5 minutes):

    {"content": [{"type": "image_url", ...}, {"type": "image_url", ...}]}
    {"content": [{"type": "input_audio",
                  "input_audio": {"data": "<base64>", "format": "wav"}}]}
"""

from __future__ import annotations

import base64
import logging
import math
import time
from dataclasses import dataclass, field
from typing import Sequence

import httpx

from .metrics import EMBED_SECONDS

log = logging.getLogger(__name__)


class EmbedderUnavailable(Exception):
    """The embedder can't be reached or isn't serving (retry later)."""


class EmbedderRejected(Exception):
    """The embedder refused this input (bad image, too long, ...)."""

    def __init__(self, message: str, status: int = 400):
        super().__init__(message)
        self.status = status


def document_prompt(title: str, content: str) -> str:
    """EmbeddingGemma 2 document format (model card)."""
    title = (title or "").strip() or "none"
    return f"title: {title} | text: {content}"


def query_prompt(query: str) -> str:
    """EmbeddingGemma 2 query format (used by the Go API; here for tests)."""
    return f"task: search result | query: {query}"


def _image_part(data: bytes, mime: str) -> dict[str, object]:
    url = f"data:{mime};base64," + base64.b64encode(data).decode()
    return {"type": "image_url", "image_url": {"url": url}}


@dataclass
class Item:
    kind: str  # "text" | "image" | "frames" | "audio"
    text: str = ""
    image: bytes = b""
    image_mime: str = "image/jpeg"
    frames: list[bytes] = field(default_factory=list)  # JPEGs, one vector for all
    audio: bytes = b""
    audio_format: str = "wav"

    def wire(self) -> object:
        if self.kind == "image":
            return {"content": [_image_part(self.image, self.image_mime)]}
        if self.kind == "frames":
            return {"content": [_image_part(f, "image/jpeg") for f in self.frames]}
        if self.kind == "audio":
            data = base64.b64encode(self.audio).decode()
            return {"content": [{"type": "input_audio", "input_audio": {"data": data, "format": self.audio_format}}]}
        return self.text


def l2_normalize(vec: Sequence[float]) -> list[float]:
    norm = math.sqrt(sum(x * x for x in vec))
    if norm == 0 or not math.isfinite(norm):
        raise EmbedderRejected("zero or non-finite embedding")
    return [x / norm for x in vec]


class Embedder:
    def __init__(self, url: str, key: str = "", model: str = "", timeout: float = 120.0, dims: int = 768):
        if not url:
            raise ValueError("DRIVE_EMBED_URL is not set")
        headers = {"Content-Type": "application/json"}
        if key:
            headers["Authorization"] = f"Bearer {key}"
        self.model = model
        self.dims = dims
        self.client = httpx.Client(
            base_url=url,
            headers=headers,
            timeout=httpx.Timeout(timeout, connect=5.0),
        )

    def close(self) -> None:
        self.client.close()

    def embed(self, items: Sequence[Item]) -> list[list[float]]:
        """Embed ``items`` in one request; returns L2-normalized vectors in order."""
        if not items:
            return []
        body: dict[str, object] = {"input": [it.wire() for it in items], "encoding_format": "float"}
        if self.model:
            body["model"] = self.model
        started = time.perf_counter()
        outcome = "error"
        try:
            try:
                resp = self.client.post("/v1/embeddings", json=body)
            except (httpx.TransportError, httpx.TimeoutException) as exc:
                outcome = "unavailable"
                raise EmbedderUnavailable(f"{type(exc).__name__}: {exc}") from exc
            if resp.status_code in (401, 403):
                outcome = "unauthorized"
                log.error("embedder rejected credentials", extra={"status": resp.status_code})
                raise EmbedderUnavailable(f"embedder auth failed ({resp.status_code})")
            if resp.status_code in (404, 502, 503, 504):
                outcome = "unavailable"
                raise EmbedderUnavailable(f"embedder returned {resp.status_code}")
            if resp.status_code >= 400:
                outcome = "rejected"
                raise EmbedderRejected(f"embedder returned {resp.status_code}: {resp.text[:300]}", resp.status_code)
            try:
                data = resp.json()["data"]
            except Exception as exc:
                outcome = "bad_response"
                raise EmbedderUnavailable("malformed embedder response") from exc
            data = sorted(data, key=lambda d: d.get("index", 0))
            if len(data) != len(items):
                outcome = "bad_response"
                raise EmbedderUnavailable(f"expected {len(items)} embeddings, got {len(data)}")
            vectors = []
            for d in data:
                vec = d["embedding"]
                if vec and isinstance(vec[0], list):  # per-token output: not pooled
                    outcome = "bad_response"
                    raise EmbedderUnavailable("embedder returned unpooled embeddings")
                if len(vec) != self.dims:
                    outcome = "bad_response"
                    raise EmbedderUnavailable(f"expected {self.dims}-d vectors, got {len(vec)}")
                vectors.append(l2_normalize(vec))
            outcome = "ok"
            return vectors
        finally:
            EMBED_SECONDS.labels(outcome).observe(time.perf_counter() - started)
