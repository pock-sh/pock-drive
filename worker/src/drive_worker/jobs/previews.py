"""Storing what ``drive_worker.preview`` made: S3 objects under
``derived/{version_id}/`` and one ``derivatives`` row per kind."""

from __future__ import annotations

import logging
import uuid

import psycopg

from .. import preview
from ..storage import Storage

log = logging.getLogger(__name__)

Row = tuple[str, str, str, int]  # kind, object_key, mime, size


def generate(path: str, name: str, mime: str, settings, **kw) -> preview.Preview | None:
    """``preview.generate`` that can't take the job down with it."""
    try:
        return preview.generate(path, name, mime, settings, **kw)
    except Exception as exc:
        log.warning("preview failed", extra={"error_type": type(exc).__name__})
        return None


def store(storage: Storage, version_id: uuid.UUID, previewed: preview.Preview | None) -> list[Row]:
    rows: list[Row] = []
    if previewed is None:
        return rows
    for r in previewed.derivatives():
        key = preview.derivative_key(version_id, r.kind, r.ext)
        storage.put_bytes(key, r.data, r.mime)
        rows.append((r.kind, key, r.mime, len(r.data)))
    return rows


def record(conn: psycopg.Connection, version_id: uuid.UUID, rows: list[Row]) -> None:
    if not rows:
        return
    with conn.cursor() as cur:
        cur.executemany(
            "INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES (%s, %s, %s, %s, %s) "
            "ON CONFLICT (version_id, kind) DO UPDATE SET object_key = EXCLUDED.object_key, "
            "mime = EXCLUDED.mime, size = EXCLUDED.size, created_at = now()",
            [(version_id, *row) for row in rows],
        )
