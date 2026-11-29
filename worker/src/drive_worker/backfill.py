"""Re-index files whose types gained coverage (video/audio, DXF/DWG/IFC text,
legacy Office, iWork, saved thumbnails, picture chunks for drawings and
models, OCR of scanned PDFs) by queueing ``extract`` for their current
version; extract then queues embed, media and transcribe as usual.

Only files the old worker left without any of the new chunks are picked, so
running it twice, or after new uploads, re-does nothing. Pictures (OCR of
text in images) are opt-in with ``--images``: every photo would be re-read
and re-embedded to find the few with words in them.

    python -m drive_worker.backfill --dry-run       # what would be queued, by type
    python -m drive_worker.backfill --spread 2      # queue, one job every 2 s

``--spread`` staggers ``run_after`` so the backlog trickles in between new
uploads instead of queueing ahead of them all at once. Needs only
DRIVE_DATABASE_URL (set in the worker pod)."""

from __future__ import annotations

import argparse
import os
import sys
import uuid
from collections import Counter
from typing import Iterable

import psycopg
from psycopg.types.json import Jsonb

from . import preview, queue
from .extract import PICTURE_FORMATS, classify
from .jobs import tier_blocked_sql

# Chunks only the new worker writes: their presence means a file is done.
NEW_MARKERS = (
    "c.modality IN ('video', 'audio') OR c.locator ? 'thumbnail' OR c.locator ? 'section' "
    "OR c.locator ? 'ocr' OR c.locator ? 'transcript'"
)
NEW_KINDS = {"media", "dxf", "ifc", "office", "iwork", "iwork?"}

_CANDIDATES = f"""
SELECT v.id, n.name, coalesce(nullif(v.mime, ''), n.mime, ''),
       EXISTS (SELECT 1 FROM chunks c WHERE c.version_id = v.id AND ({NEW_MARKERS})) AS covered,
       NOT EXISTS (SELECT 1 FROM chunks c WHERE c.version_id = v.id AND NOT (c.locator ? 'filename')) AS name_only,
       EXISTS (SELECT 1 FROM jobs j WHERE j.kind = 'extract' AND j.status IN ('queued', 'running')
                 AND j.payload->>'version_id' = v.id::text) AS open
  FROM nodes n JOIN versions v ON v.id = n.current_version_id
 WHERE n.kind = 'file' AND n.trashed_at IS NULL AND v.status = 'ready'
   -- Uploaded with processing "none": processed when someone opens it, not here.
   AND v.processing IS DISTINCT FROM 'none'
   AND NOT EXISTS (SELECT 1 FROM object_tiers ot WHERE ot.object_key = v.object_key
                     AND {tier_blocked_sql("ot")})
"""


def reason(name: str, mime: str, covered: bool, name_only: bool, images: bool = False) -> str | None:
    """Why this file should be re-extracted (its type, for the summary), or None."""
    if covered:
        return None
    kind = classify(name, mime)
    fmt = preview.detect(name, mime)
    if kind in NEW_KINDS:
        return kind.rstrip("?")
    if fmt in PICTURE_FORMATS:
        return fmt
    if kind == "pdf" and name_only:
        return "scanned pdf"
    if kind == "image" and images:
        return "image (ocr)"
    return None


def plan(conn: psycopg.Connection, images: bool = False, limit: int | None = None) -> list[tuple[uuid.UUID, str]]:
    """(version id, reason) for every current version worth re-extracting."""
    out = []
    for vid, name, mime, covered, name_only, open_job in conn.execute(_CANDIDATES):
        if open_job:
            continue
        why = reason(name, mime, covered, name_only, images)
        if why:
            out.append((vid, why))
            if limit is not None and len(out) >= limit:
                break
    return out


def enqueue(conn: psycopg.Connection, items: Iterable[tuple[uuid.UUID, str]], spread: float = 2.0) -> int:
    """Queue ``extract`` for each version, ``spread`` seconds apart."""
    n = 0
    with conn.transaction():
        for i, (vid, _) in enumerate(items):
            conn.execute(
                "INSERT INTO jobs (kind, payload, run_after) VALUES ('extract', %s, now() + make_interval(secs => %s))",
                (Jsonb({"version_id": str(vid)}), i * spread),
            )
            n += 1
        if n:
            conn.execute("SELECT pg_notify(%s, %s)", (queue.JOB_CHANNEL, "extract"))
    return n


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="python -m drive_worker.backfill", description=__doc__.split("\n\n")[0])
    ap.add_argument("--dry-run", action="store_true", help="only count what would be queued")
    ap.add_argument("--images", action="store_true", help="also re-read pictures for text (OCR)")
    ap.add_argument("--spread", type=float, default=2.0, help="seconds between queued jobs (default 2)")
    ap.add_argument("--limit", type=int, default=None, help="queue at most this many")
    args = ap.parse_args(argv)
    url = os.environ.get("DRIVE_DATABASE_URL", "").strip()
    if not url:
        print("DRIVE_DATABASE_URL is required", file=sys.stderr)
        return 2
    with psycopg.connect(url, autocommit=True) as conn:
        items = plan(conn, images=args.images, limit=args.limit)
        counts = Counter(why for _, why in items)
        for why, n in counts.most_common():
            print(f"{n:7d}  {why}")
        print(f"{len(items):7d}  total")
        if args.dry_run or not items:
            return 0
        n = enqueue(conn, items, args.spread)
        hours = n * args.spread / 3600
        print(f"queued {n} extract jobs, spread over {hours:.1f} h")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
