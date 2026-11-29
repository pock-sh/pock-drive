"""Rows for the ``events`` log, written inside the caller's transaction."""

from __future__ import annotations

from typing import Any
from uuid import UUID

import psycopg
from psycopg.types.json import Jsonb

from .uuid7 import uuid7

EVENT_CHANNEL = "drive_events"


def emit(
    conn: psycopg.Connection,
    type_: str,
    node_id: UUID | str | None,
    data: dict[str, Any],
    routine: bool = True,
) -> int:
    """Insert a system event and pg_notify(drive_events, seq) — the notify is
    delivered when the surrounding transaction commits. Returns seq."""
    row = conn.execute(
        "INSERT INTO events (id, type, routine, actor_kind, channel, node_id, data) "
        "VALUES (%s, %s, %s, 'system', 'system', %s, %s) RETURNING seq",
        (uuid7(), type_, routine, node_id, Jsonb(data)),
    ).fetchone()
    seq = row[0]
    conn.execute("SELECT pg_notify(%s, %s::text)", (EVENT_CHANNEL, seq))
    return seq
