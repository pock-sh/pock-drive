"""The files a USD scene is assembled from (sublayers, references, payloads,
textures), gathered from its drive folder so rosetta can compose it.

rosetta reads a scene's dependencies from the folder it is opened in (``/in``)
and lists what it couldn't find (``usd.coverage.missing``, each with the path
it resolved to). The loop stages the root in a folder of its own, asks rosetta
what is missing (a quick metadata read in the preview child, no geometry),
fetches those files from the drive into the same relative paths, and asks
again: an assembly's root names its assets, each asset its payload, each
payload its geometry, so Pixar's Kitchen_set takes three rounds.

Only files inside the scene's own folder are gathered, and none from a
restricted folder below it: the GLB and pictures made from them are shown to
whoever can open the scene. Anything else stays missing, and rosetta draws
what composed (or says what is missing)."""

from __future__ import annotations

import contextlib
import logging
import os
import posixpath
import shutil
import tempfile
from dataclasses import dataclass
from typing import Any, Callable, Iterator
from urllib.parse import unquote

import psycopg

from .. import preview
from ..storage import Storage
from . import tier_blocked_sql

log = logging.getLogger(__name__)

# Layer formats whose dependencies are separate files (a .usdz package holds its own).
LAYERS = (".usd", ".usda", ".usdc")
MAX_ROUNDS = 6
MAX_FILES = 2000


@dataclass
class Staged:
    path: str  # the root, in the staging folder rosetta opens as /in
    files: int  # files gathered beside it


def wants(name: str) -> bool:
    return os.path.splitext(name.lower())[1] in LAYERS


def relative(resolved: Any) -> str | None:
    """The folder-relative path of a dependency rosetta resolved to
    ``/in/...``, or None when it points outside the folder or is a URL
    (rosetta maps those to ``/in/@urls/<scheme>/<host>/<path>``)."""
    if not isinstance(resolved, str) or not resolved.startswith("/in/"):
        return None
    rel = posixpath.normpath(unquote(resolved[len("/in/"):]))
    if rel in (".", "") or rel == "@urls" or rel.startswith("@urls/") or rel.startswith("../") or rel == ".." or rel.startswith("/"):
        return None
    return rel


def _find(conn: psycopg.Connection, folder_id, rel: str) -> tuple[str, int] | None:
    """(object_key, size) of the ready file at ``rel`` below ``folder_id``,
    passing through no restricted folder; None when there's none."""
    parent = folder_id
    parts = rel.split("/")
    for i, part in enumerate(parts):
        last = i == len(parts) - 1
        row = conn.execute(
            "SELECT id, kind, restricted, current_version_id FROM nodes "
            "WHERE parent_id = %s AND lower(name) = lower(%s) AND trashed_at IS NULL",
            (parent, part),
        ).fetchone()
        if row is None or row[2] or row[1] != ("file" if last else "folder"):
            return None
        parent = row[0]
        if last:
            v = conn.execute("SELECT v.object_key, v.size FROM versions v WHERE v.id = %s AND v.status = 'ready' "
                "AND NOT EXISTS (SELECT 1 FROM object_tiers ot WHERE ot.object_key = v.object_key "
                f"AND {tier_blocked_sql('ot')})", (row[3],)).fetchone()
            return (v[0], int(v[1])) if v else None
    return None


@contextlib.contextmanager
def staged(
    conn: psycopg.Connection,
    storage: Storage,
    row: dict[str, Any],
    path: str,
    settings,
    alive: Callable[[], None] | None = None,
) -> Iterator[Staged | None]:
    """The root at ``path`` staged with what it references from its folder,
    for ``preview.generate(..., resolve=True)``; None for other formats."""
    name = row["name"]
    if not wants(name):
        yield None
        return
    parent = conn.execute("SELECT parent_id FROM nodes WHERE id = %s", (row["node_id"],)).fetchone()
    with tempfile.TemporaryDirectory(prefix="drive-gather-", dir=settings.tmp_dir) as stage:
        root = os.path.join(stage, name)
        try:
            os.link(path, root)
        except OSError:
            shutil.copyfile(path, root)
        files = 0
        budget = int(settings.model_max_bytes)
        tried: set[str] = set()
        for _ in range(MAX_ROUNDS):
            try:
                missing = preview.missing_dependencies(root, name, settings)
            except Exception as exc:  # the preview then says what it can
                log.warning("dependency check failed", extra={"error_type": type(exc).__name__})
                break
            want = [r for r in dict.fromkeys(relative(m.get("resolved")) for m in missing) if r and r not in tried]
            if not want or parent is None:
                break
            got = 0
            for rel in want:
                tried.add(rel)
                hit = _find(conn, parent[0], rel)
                if hit is None:
                    continue
                key, size = hit
                if size > budget or files >= MAX_FILES:
                    log.info("gather stopped at its budget", extra={"files": files})
                    want = []
                    break
                dest = os.path.join(stage, *rel.split("/"))
                if not os.path.realpath(dest).startswith(os.path.realpath(stage) + os.sep):
                    continue
                os.makedirs(os.path.dirname(dest), exist_ok=True)
                try:
                    fetched = storage.fetch(key, keep_up_to=size, kind="gather", alive=alive)
                except Exception as exc:  # one missing part, not a failed extract
                    log.warning("gather fetch failed", extra={"error_type": type(exc).__name__})
                    continue
                try:
                    if fetched.file is None:
                        continue
                    shutil.copyfile(fetched.path, dest)
                finally:
                    fetched.close()
                budget -= size
                files += 1
                got += 1
            if not got:
                break
        if files:
            log.info("gathered", extra={"files": files, "bytes": int(settings.model_max_bytes) - budget})
        yield Staged(root, files)
