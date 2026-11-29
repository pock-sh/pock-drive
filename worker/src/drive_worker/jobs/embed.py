"""``embed`` job: vectors for a version's chunks that have none yet.
Payload: {"version_id": "<uuid>"}.

Progress is committed per batch, so a retry resumes where it stopped. An
unreachable embedder defers the job without using up an attempt."""

from __future__ import annotations

import logging
from typing import Any

import psycopg

from .. import events, preview, queue
from ..embedder import Embedder, EmbedderRejected, EmbedderUnavailable, Item, document_prompt
from ..metrics import EMBED_SKIPPED, EMBEDDINGS_WRITTEN
from ..thumbnails import embed_image
from .extract import thumbnail_key
from . import Context, load_version, skip_reason, version_id_from

log = logging.getLogger(__name__)

IMAGE_BATCH = 4
IMAGE_FETCH_LIMIT = 64 * 1024 * 1024


def vector_literal(vec: list[float]) -> str:
    return "[" + ",".join(f"{x:.8g}" for x in vec) + "]"


def _image_input(ctx: Context, row: dict[str, Any], job: queue.Job, picture: bool = False) -> bytes | None:
    """JPEG for the embedder: the original downscaled, else the thumbnail.
    For a ``picture`` chunk (a drawing's, model's or video's preview image)
    the original isn't a picture: the largest derivative image is used."""
    if picture:
        sources = [(preview.derivative_key(row["id"], kind, ".webp"), 16 * 1024 * 1024) for kind in ("preview", "poster")]
        sources.append((thumbnail_key(row["id"]), 8 * 1024 * 1024))
    else:
        sources = [(row["object_key"], IMAGE_FETCH_LIMIT), (thumbnail_key(row["id"]), 8 * 1024 * 1024)]
    for key, limit in sources:
        try:
            data = ctx.storage.get_bytes(key, limit)
            if data:
                return embed_image(data)
        except Exception as exc:
            log.info("image input unavailable", extra={"job_id": job.id, "kind": job.kind, "error_type": type(exc).__name__})
    return None


def _embed_group(emb: Embedder, items: list[Item]) -> list[list[float] | None]:
    """Embed a batch; if the server rejects it, retry one by one so a single
    bad input doesn't block the rest. None marks an input it refused."""
    try:
        return list(emb.embed(items))
    except EmbedderRejected:
        if len(items) == 1:
            return [None]
    out: list[list[float] | None] = []
    statuses: list[int] = []
    for it in items:
        try:
            out.append(emb.embed([it])[0])
        except EmbedderRejected as exc:
            out.append(None)
            statuses.append(exc.status)
    if len(statuses) == len(items) and all(code >= 500 for code in statuses):
        # Every input failed with a server error: the server is unwell, not the inputs.
        raise EmbedderUnavailable("embedder failed every input in the batch")
    return out


def run(conn: psycopg.Connection, job: queue.Job, ctx: Context) -> str:
    s = ctx.settings
    vid = version_id_from(job.payload)
    row = load_version(conn, vid)
    reason = skip_reason(row)
    if reason:
        log.info("skipping embed", extra={"job_id": job.id, "kind": job.kind, "reason": reason})
        return "skipped"
    if ctx.make_embedder is None:
        raise queue.RetryLater("no embedder configured", s.embed_unavailable_retry, consume_attempt=False)

    pending = conn.execute(
        "SELECT id, modality, content, locator ? 'thumbnail' FROM chunks "
        "WHERE version_id = %s AND embedding IS NULL ORDER BY ordinal",
        (vid,),
    ).fetchall()
    if not pending:
        log.info("nothing to embed", extra={"job_id": job.id, "kind": job.kind})
        return "done"

    title = row["name"]
    texts = [(cid, mod, Item("text", text=document_prompt(title, content))) for cid, mod, content, _ in pending if mod == "text"]
    images = [(cid, mod, content, pic) for cid, mod, content, pic in pending if mod == "image"]
    others = [(cid, mod) for cid, mod, _, _ in pending if mod not in ("text", "image")]
    for cid, mod in others:  # audio/video chunks are embedded by the media job itself
        EMBED_SKIPPED.labels(mod).inc()

    image_items: list[tuple[int, str, Item]] = []
    inputs: dict[bool, bytes | None] = {}
    for cid, mod, content, pic in images:
        if pic not in inputs:
            inputs[pic] = _image_input(ctx, row, job, picture=pic)
        image_bytes = inputs[pic]
        if image_bytes is not None:
            image_items.append((cid, mod, Item("image", image=image_bytes)))
        else:  # undecodable image: embed its name so it still has a vector
            texts.append((cid, "text", Item("text", text=document_prompt(title, content))))

    emb = ctx.make_embedder()
    written = skipped = 0
    try:
        groups = [texts[i : i + s.embed_batch] for i in range(0, len(texts), s.embed_batch)]
        groups += [image_items[i : i + IMAGE_BATCH] for i in range(0, len(image_items), IMAGE_BATCH)]
        image_names = {cid: content for cid, _, content, _ in images}
        while groups:
            group = groups.pop(0)
            if ctx.stopping.is_set():
                raise queue.RetryLater("worker shutting down", 0, consume_attempt=False)
            try:
                vectors = _embed_group(emb, [it for _, _, it in group])
            except EmbedderUnavailable as exc:
                raise queue.RetryLater(str(exc), s.embed_unavailable_retry, consume_attempt=False) from exc
            fallback = []
            with conn.transaction():
                for (cid, mod, it), vec in zip(group, vectors):
                    if vec is None and it.kind == "image":
                        # The server couldn't take the picture: embed its name instead.
                        fallback.append((cid, mod, Item("text", text=document_prompt(title, image_names[cid]))))
                        continue
                    if vec is None:
                        skipped += 1
                        EMBED_SKIPPED.labels(mod).inc()
                        continue
                    conn.execute(
                        "UPDATE chunks SET embedding = %s::vector, model_version = %s WHERE id = %s",
                        (vector_literal(vec), s.embed_model, cid),
                    )
                    written += 1
                    EMBEDDINGS_WRITTEN.labels(mod).inc()
                conn.execute("UPDATE jobs SET locked_at = now() WHERE id = %s", (job.id,))
            if fallback:
                groups.append(fallback)
    finally:
        emb.close()

    with conn.transaction():
        total = conn.execute(
            "SELECT count(*), count(embedding) FROM chunks WHERE version_id = %s", (vid,)
        ).fetchone()
        events.emit(
            conn,
            "file.indexed",
            row["node_id"],
            {
                "version_id": str(vid),
                "chunks": total[0],
                "embedded": total[1],
                "stage": "embedded",
                "model_version": s.embed_model,
            },
        )
    log.info("embedded", extra={"job_id": job.id, "kind": job.kind, "embedded": written, "skipped": skipped})
    return "done"
