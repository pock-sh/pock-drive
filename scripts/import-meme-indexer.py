#!/usr/bin/env python3
"""Hydrate existing meme-indexer Postgres metadata, vectors, and people clusters
into Pock Drive's generalized Extension v2 SQLite tables for /Volumes/dock_m2/public/memes."""

import asyncio
import hashlib
import json
import sqlite3
import struct
import sys
import time
from pathlib import Path

sys.path.insert(0, "/Users/harrison/code/meme-indexer/backend")
from app.services.database import get_pool

POCK_DB = "/Users/harrison/code/pock-drive/.local/live-data/pock-drive.db"
MEMES_ROOT = Path("/Volumes/dock_m2/public/memes")
MEME_DATA_ROOT = Path("/Users/harrison/code/meme-indexer/data")
MOUNT_NAME = "public"
REL_PREFIX = "memes"


def parse_pgvec(raw) -> bytes | None:
    if raw is None:
        return None
    if isinstance(raw, (list, tuple)):
        vals = [float(x) for x in raw]
    elif isinstance(raw, str):
        s = raw.strip()
        if not s.startswith("[") or not s.endswith("]"):
            return None
        vals = [float(x) for x in s[1:-1].split(",") if x]
    else:
        return None
    if len(vals) < 64:
        return None
    return struct.pack(f"<{len(vals)}f", *vals)


def resolve_crop_path(raw: str | None) -> str:
    if not raw:
        return ""
    p = Path(raw)
    if p.is_absolute() and p.exists():
        return str(p)
    cand = MEME_DATA_ROOT / raw.lstrip("/")
    if cand.exists():
        return str(cand)
    cand2 = MEME_DATA_ROOT / "face_crops" / p.name
    if cand2.exists():
        return str(cand2)
    return raw


def guess_ext_id(name: str) -> str:
    ext = Path(name).suffix.lower().lstrip(".")
    if ext in ("mp4", "mov", "webm", "mkv", "m4v", "avi"):
        return "pock.video"
    if ext in ("jpg", "jpeg", "png", "webp", "gif", "avif"):
        return "pock.image"
    if ext in ("mp3", "wav", "ogg", "flac", "m4a"):
        return "pock.audio"
    return "pock.video"


def guess_mime(name: str) -> str:
    ext = Path(name).suffix.lower()
    return {
        ".mp4": "video/mp4",
        ".mov": "video/quicktime",
        ".webm": "video/webm",
        ".mkv": "video/x-matroska",
        ".jpg": "image/jpeg",
        ".jpeg": "image/jpeg",
        ".png": "image/png",
        ".webp": "image/webp",
        ".gif": "image/gif",
        ".mp3": "audio/mpeg",
    }.get(ext, "video/mp4")


async def main():
    t0 = time.time()
    pool = await get_pool()
    async with pool.acquire() as pg:
        tcols = [r["column_name"] for r in await pg.fetch("SELECT column_name FROM information_schema.columns WHERE table_name = '''meme_templates'''")]
        tcol = "name" if "name" in tcols else ("label" if "label" in tcols else ("title" if "title" in tcols else None))
        templates = {
            r["id"]: r[tcol]
            for r in await pg.fetch(f"SELECT id, {tcol} FROM meme_templates")
        } if tcol else {}
        clusters = await pg.fetch(
            """SELECT id, name, auto_name, face_count, meme_count, representative_path, centroid::text AS centroid
               FROM face_clusters ORDER BY id"""
        )
        faces = await pg.fetch(
            """SELECT mf.meme_id, mf.cluster_id, mf.frame_idx, mf.bbox::text AS bbox,
                      mf.det_score, mf.crop_path, mf.rejected, mf.embedding::text AS emb,
                      m.filename
               FROM meme_faces mf
               JOIN memes m ON m.id = mf.meme_id
               WHERE m.deleted_at IS NULL AND mf.cluster_id IS NOT NULL"""
        )
        memes = await pg.fetch(
            """SELECT id, filename, file_size, duration_secs, video_width, video_height,
                      has_audio, loudness_lufs, transcript, transcript_lang,
                      transcript_segments::text AS segments, ocr_text, description,
                      tags::text AS tags, template_id, music_info::text AS music_info,
                      model_results::text AS model_results,
                      visual_embedding::text AS visual_vec,
                      gemma_embedding::text AS gemma_vec
               FROM memes WHERE deleted_at IS NULL"""
        )

    print(f"Fetched from Postgres in {time.time()-t0:.1f}s: {len(memes)} memes, {len(clusters)} clusters, {len(faces)} faces", flush=True)

    cluster_names = {}
    for c in clusters:
        nm = (c["name"] or c["auto_name"] or "").strip()
        if nm:
            cluster_names[c["id"]] = nm
    file_people: dict[str, set[str]] = {}
    for f in faces:
        if f["rejected"]:
            continue
        nm = cluster_names.get(f["cluster_id"])
        if nm:
            file_people.setdefault(f["filename"], set()).add(nm)

    con = sqlite3.connect(POCK_DB, timeout=60.0)
    con.execute("PRAGMA journal_mode=WAL")
    con.execute("PRAGMA synchronous=NORMAL")
    cur = con.cursor()
    now = int(time.time())

    cur.execute(
        """INSERT OR IGNORE INTO host_mount_tags (mount, rel_path, tag, created_at) VALUES (?, ?, ?, ?)""",
        (MOUNT_NAME, REL_PREFIX, "memes", now),
    )

    cur.execute("DELETE FROM node_entities WHERE mount = ? AND rel_path LIKE ?", (MOUNT_NAME, REL_PREFIX + "/%"))
    cur.execute("DELETE FROM entity_clusters WHERE mount = ?", (MOUNT_NAME,))
    cluster_id_map: dict[int, int] = {}
    for c in clusters:
        cvec = parse_pgvec(c["centroid"])
        crop = resolve_crop_path(c["representative_path"])
        cur.execute(
            """INSERT INTO entity_clusters (mount, name, auto_name, face_count, node_count, representative_crop, centroid, updated_at)
               VALUES (?, ?, ?, ?, ?, ?, ?, ?)""",
            (
                MOUNT_NAME,
                c["name"] or "",
                c["auto_name"] or "",
                int(c["face_count"] or 0),
                int(c["meme_count"] or 0),
                crop,
                cvec,
                now,
            ),
        )
        cluster_id_map[c["id"]] = cur.lastrowid

    face_rows = []
    for f in faces:
        new_cid = cluster_id_map.get(f["cluster_id"])
        if not new_cid:
            continue
        rel = f"{REL_PREFIX}/{f['filename']}"
        face_rows.append((
            MOUNT_NAME,
            rel,
            new_cid,
            int(f["frame_idx"] or 0),
            f["bbox"] or "[]",
            float(f["det_score"] or 0.0),
            resolve_crop_path(f["crop_path"]),
            1 if f["rejected"] else 0,
            parse_pgvec(f["emb"]),
        ))
    cur.executemany(
        """INSERT INTO node_entities (mount, rel_path, cluster_id, frame_idx, bbox_json, det_score, crop_path, rejected, embedding)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)""",
        face_rows,
    )
    con.commit()
    print(f"Imported {len(cluster_id_map)} entity clusters and {len(face_rows)} face detections", flush=True)

    imported = 0
    vis_cnt = 0
    txt_cnt = 0
    for m in memes:
        fname = m["filename"]
        fpath = MEMES_ROOT / fname
        if not fpath.exists():
            continue
        rel = f"{REL_PREFIX}/{fname}"
        st = fpath.stat()
        mtime = int(st.st_mtime)
        size = int(st.st_size)

        vlm_tags = []
        if m["tags"]:
            try:
                raw_t = json.loads(m["tags"])
                if isinstance(raw_t, list):
                    vlm_tags = [str(x).strip() for x in raw_t if str(x).strip()]
            except Exception:
                pass
        emotion = ""
        if m["model_results"]:
            try:
                mr = json.loads(m["model_results"])
                if isinstance(mr, dict):
                    emotion = str(mr.get("emotion") or mr.get("describe", {}).get("emotion") or "").strip()
            except Exception:
                pass

        music_clean = ""
        music_str = ""
        if m["music_info"]:
            try:
                mi = json.loads(m["music_info"])
                if isinstance(mi, dict) and (mi.get("title") or mi.get("artist")):
                    obj = {
                        "title": str(mi.get("title") or ""),
                        "artist": str(mi.get("artist") or ""),
                        "album": str(mi.get("album") or ""),
                        "genre": str(mi.get("genre") or ""),
                        "cover_url": str(mi.get("cover_url") or mi.get("coverart") or ""),
                        "source": str(mi.get("source") or "shazam"),
                    }
                    music_clean = json.dumps(obj)
                    music_str = f"{obj['artist']} - {obj['title']}".strip(" -")
            except Exception:
                pass

        desc = (m["description"] or "").strip()
        tx = (m["transcript"] or "").strip()
        ocr = (m["ocr_text"] or "").strip()
        tmpl = (templates.get(m["template_id"]) or "").strip() if m["template_id"] else ""
        people = sorted(file_people.get(fname, set()))

        doc_parts = []
        if desc:
            doc_parts.append(desc)
        if tx:
            doc_parts.append(tx)
        if ocr:
            doc_parts.append(ocr)
        if vlm_tags:
            doc_parts.append("Tags: " + ", ".join(vlm_tags))
        if tmpl:
            doc_parts.append("Template: " + tmpl)
        if emotion:
            doc_parts.append("Tone: " + emotion)
        if music_str:
            doc_parts.append("Music: " + music_str)
        if people:
            doc_parts.append("People: " + ", ".join(people))
        doc_text = "\n".join(doc_parts)
        doc_sha = hashlib.sha256(doc_text.encode("utf-8")).hexdigest()

        segs_json = m["segments"] if m["segments"] else "[]"
        ext_id = guess_ext_id(fname)

        cur.execute(
            """INSERT INTO node_enrichments (
                mount, rel_path, extension_id, status, duration_secs, width, height, has_audio, loudness_lufs,
                transcript, transcript_lang, transcript_segments_json, ocr_text, description,
                vlm_tags_json, emotion, template_name, music_json, stages_json, doc_sha256, updated_at
            ) VALUES (?,?,?,'done',?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
            ON CONFLICT(mount, rel_path) DO UPDATE SET
                extension_id=excluded.extension_id, status='done', duration_secs=excluded.duration_secs,
                width=excluded.width, height=excluded.height, has_audio=excluded.has_audio, loudness_lufs=excluded.loudness_lufs,
                transcript=excluded.transcript, transcript_lang=excluded.transcript_lang,
                transcript_segments_json=excluded.transcript_segments_json, ocr_text=excluded.ocr_text,
                description=excluded.description, vlm_tags_json=excluded.vlm_tags_json,
                emotion=excluded.emotion, template_name=excluded.template_name,
                music_json=excluded.music_json, stages_json=excluded.stages_json,
                doc_sha256=excluded.doc_sha256, updated_at=excluded.updated_at""",
            (
                MOUNT_NAME, rel, ext_id,
                float(m["duration_secs"] or 0.0),
                int(m["video_width"] or 0),
                int(m["video_height"] or 0),
                1 if m["has_audio"] else 0,
                float(m["loudness_lufs"]) if m["loudness_lufs"] is not None else None,
                tx, m["transcript_lang"] or "", segs_json, ocr, desc,
                json.dumps(vlm_tags), emotion, tmpl, music_clean,
                json.dumps({"imported_from": "meme-indexer"}),
                doc_sha, now,
            ),
        )

        g_blob = parse_pgvec(m["gemma_vec"])
        if g_blob:
            cur.execute(
                """INSERT INTO node_vectors (mount, rel_path, space, model, revision, dim, doc_sha256, vec, updated_at)
                   VALUES (?, ?, 'text_semantic', 'google/embeddinggemma-2', 'v2', ?, ?, ?, ?)
                   ON CONFLICT(mount, rel_path, space) DO UPDATE SET
                       model=excluded.model, dim=excluded.dim, doc_sha256=excluded.doc_sha256, vec=excluded.vec, updated_at=excluded.updated_at""",
                (MOUNT_NAME, rel, len(g_blob) // 4, doc_sha, g_blob, now),
            )
            txt_cnt += 1

        v_blob = parse_pgvec(m["visual_vec"])
        if v_blob:
            cur.execute(
                """INSERT INTO node_vectors (mount, rel_path, space, model, revision, dim, doc_sha256, vec, updated_at)
                   VALUES (?, ?, 'visual_clip', 'google/siglip2-base-patch16-256', 'v2', ?, '', ?, ?)
                   ON CONFLICT(mount, rel_path, space) DO UPDATE SET
                       model=excluded.model, dim=excluded.dim, vec=excluded.vec, updated_at=excluded.updated_at""",
                (MOUNT_NAME, rel, len(v_blob) // 4, v_blob, now),
            )
            vis_cnt += 1

        cur.execute(
            """INSERT INTO host_mount_index (mount, rel_path, name, kind, size, mtime_unix, mime, content)
               VALUES (?, ?, ?, 'file', ?, ?, ?, ?)
               ON CONFLICT(mount, rel_path) DO UPDATE SET
                   size=excluded.size, mtime_unix=excluded.mtime_unix, mime=excluded.mime, content=excluded.content""",
            (MOUNT_NAME, rel, fname, size, mtime, guess_mime(fname), doc_text[:65000]),
        )
        imported += 1
        if imported % 1000 == 0:
            con.commit()
            print(f"  ... {imported} memes imported", flush=True)

    print("Rebuilding host_mount_fts...", flush=True)
    cur.execute("INSERT INTO host_mount_fts(host_mount_fts) VALUES('rebuild')")
    con.commit()
    con.close()
    print(f"DONE in {time.time()-t0:.1f}s! Imported {imported} memes ({txt_cnt} Gemma 2 text vecs, {vis_cnt} SigLIP2 visual vecs, {len(cluster_id_map)} people clusters)", flush=True)


if __name__ == "__main__":
    asyncio.run(main())
