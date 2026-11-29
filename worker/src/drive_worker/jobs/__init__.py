"""Job handlers. Each returns an outcome label ('done' or 'skipped') or raises."""

from __future__ import annotations

import threading
import uuid
from dataclasses import dataclass, field
from typing import Any, Callable

import psycopg
from psycopg.rows import dict_row

from ..config import Settings
from ..embedder import Embedder
from ..queue import PermanentError
from ..storage import Storage


@dataclass
class Context:
    settings: Settings
    storage: Storage
    make_embedder: Callable[[], Embedder] | None = None
    stopping: threading.Event = field(default_factory=threading.Event)


def tier_blocked_sql(t: str = "ot") -> str:
    """SQL: the object behind object_tiers alias t can't be read now (the API's
    tierRow.blocked). Deep and not restored, where a restore whose window has
    run out counts as not restored even before the API clears it; a watch row
    (release_after set: the API untagged it) follows the class storage last
    reported. False when there is no row."""
    return (
        f"coalesce(CASE WHEN {t}.release_after IS NOT NULL THEN {t}.confirmed_class = 'DEEP_ARCHIVE' "
        f"ELSE {t}.tier = 'deep' AND NOT coalesce({t}.restore_status = 'ready' AND {t}.restore_expires_at > now(), false) "
        "END, false)"
    )


def version_id_from(payload: dict[str, Any]) -> uuid.UUID:
    try:
        return uuid.UUID(str(payload["version_id"]))
    except (KeyError, ValueError, TypeError) as exc:
        raise PermanentError("payload needs a valid version_id") from exc


def load_version(conn: psycopg.Connection, version_id: uuid.UUID) -> dict[str, Any] | None:
    with conn.cursor(row_factory=dict_row) as cur:
        cur.execute(
            "SELECT v.id, v.node_id, v.object_key, v.size, v.mime AS version_mime, v.sha256, v.crc32, "
            "v.status, n.name, n.mime AS node_mime, n.trashed_at, "
            # Storage tier: a deep-archived original cannot be read until restored.
            f"ot.tier, ot.restore_status, {tier_blocked_sql('ot')} AS archived, "
            # The nearest folder policy above that says how to index (light: render frames).
            "(SELECT fp.indexing FROM node_paths np JOIN folder_policies fp ON fp.node_id = np.ancestor_id "
            " WHERE np.descendant_id = n.id AND fp.indexing IS NOT NULL ORDER BY np.depth LIMIT 1) AS indexing "
            "FROM versions v JOIN nodes n ON n.id = v.node_id "
            "LEFT JOIN object_tiers ot ON ot.object_key = v.object_key WHERE v.id = %s",
            (version_id,),
        )
        return cur.fetchone()


def skip_reason(row: dict[str, Any] | None) -> str | None:
    if row is None:
        return "version not found"
    if row["status"] != "ready":
        return "version not ready"
    if row["trashed_at"] is not None:
        return "node trashed"
    if row.get("archived"):
        return "archived"
    return None
