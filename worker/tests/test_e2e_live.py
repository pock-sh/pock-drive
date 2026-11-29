"""Opt-in end-to-end retrieval over the new coverage, with the real embedder
and transcriber (DRIVE_E2E_LIVE=1, plus DRIVE_EMBED_URL/_KEY and
DRIVE_TRANSCRIBE_URL/_KEY, e.g. port-forwards to drive-dev).

Uploads a narrated clip, a scanned PDF, a DXF with a title block, an IFC, a
picture of a sign and some distractors under meaningless names, runs every
job the worker would (extract, embed, media, transcribe), then ranks files by
their best chunk's cosine to each natural-language query, the way search's
vector arm does. Prints the table (run with -s) and checks each query's file
comes first.

DRIVE_E2E_CLIP swaps in a real narrated video; DRIVE_E2E_VISUAL adds visual
queries for it as JSON ``[["coral reef underwater", 17, 41], …]`` (the shot
must overlap that time range)."""

from __future__ import annotations

import dataclasses
import json
import os
import shutil
import subprocess

import pytest

import coverage_fixtures as cf
import fixtures as fx
from conftest import add_job, cosine
from drive_worker import queue
from drive_worker.embedder import Embedder, Item, query_prompt
from drive_worker.jobs import Context
from drive_worker.runner import process

pytestmark = pytest.mark.skipif(os.environ.get("DRIVE_E2E_LIVE") != "1", reason="set DRIVE_E2E_LIVE=1")

NARRATION = [
    "Good morning everyone. Before we start, the first aid kit and the defibrillator are now in the site office "
    "next to the sign-in book, and the muster point has moved to the car park on Harris Street.",
    "Tomorrow the mobile crane arrives at six. George Street will be closed between six and ten for the lift, "
    "so deliveries must come in through the back gate. Talk to Priya if your trucks are booked in that window.",
    "Finally, the client approved the chiller variation. It adds forty two thousand dollars and two weeks, "
    "and the mechanical drawings will be reissued on Thursday.",
]
SIGN = ["CAUTION", "WET CONCRETE", "NO ENTRY UNTIL 4PM"]

# (query, expected file name, optional (start, end) seconds the passage must
# overlap). Transcript passages run up to the chunk size (~1,200 characters,
# a minute or so of speech), so a short narration is one passage.
QUERIES = [
    ("where is the first aid kit and defibrillator", "VID_0412.mp4", None),
    ("when is George Street closed for the crane lift", "VID_0412.mp4", None),
    ("how much did the chiller variation cost", "VID_0412.mp4", None),
    ("replace the damaged balustrade before handover", "scan_0031.pdf", None),
    ("site instruction about the level four balustrade", "scan_0031.pdf", None),
    ("ground floor plan drawing A-101", "export-7.dxf", None),
    ("fire rated wall FRL 120 on the plan", "export-7.dxf", None),
    ("comms room on level 2 of block A in Pyrmont", "model-final.ifc", None),
    ("cast in place concrete 40 MPa material", "model-final.ifc", None),
    ("sign saying wet concrete keep out", "IMG_2291.png", None),
]


def _say(text: str, out) -> None:
    subprocess.run(["say", "-o", str(out), text], check=True)


def narrated_clip(tmp_path) -> bytes:
    """Three narrated topics (macOS say) over three synthetic scenes."""
    if not shutil.which("say") or not shutil.which("ffmpeg"):
        pytest.skip("needs macOS say + ffmpeg, or DRIVE_E2E_CLIP")
    parts = []
    for i, text in enumerate(NARRATION):
        p = tmp_path / f"n{i}.aiff"
        _say(text, p)
        parts.append(p)
    lst = tmp_path / "list.txt"
    lst.write_text("".join(f"file '{p}'\n" for p in parts))
    audio = tmp_path / "narr.wav"
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "concat", "-safe", "0", "-i", str(lst),
                    "-af", "apad=pad_dur=1", "-ar", "16000", "-ac", "1", str(audio)], check=True)
    out = tmp_path / "clip.mp4"
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=10",
                    "-i", str(audio), "-shortest", "-c:v", "libx264", "-g", "20", "-pix_fmt", "yuv420p",
                    "-c:a", "aac", "-b:a", "64k", str(out)], check=True)
    return out.read_bytes()


def drain(conn, ctx, limit: int = 200) -> list[str]:
    """Run queued jobs until none is due; the kinds run, in order."""
    ran = []
    for _ in range(limit):
        job = queue.claim(conn, "pytest-e2e", ("extract", "embed", "media", "transcribe"))
        if job is None:
            return ran
        process(conn, job, ctx)
        ran.append(job.kind)
    raise AssertionError(f"queue never drained: {ran[-10:]}")


def name_kind(name: str) -> str:
    return "video" if name.endswith(".mp4") else "file"


def _vec(text: str) -> list[float]:
    return [float(x) for x in text.strip("[]").split(",")]


def test_new_types_are_found_by_what_is_in_them(conn, ctx, make_file, tmp_path, capsys):
    s = ctx.settings
    live = dataclasses.replace(
        s,
        embed_url=os.environ["DRIVE_EMBED_URL"].rstrip("/"),
        embed_key=os.environ.get("DRIVE_EMBED_KEY", ""),
        transcribe_url=os.environ["DRIVE_TRANSCRIBE_URL"].rstrip("/"),
        transcribe_key=os.environ.get("DRIVE_TRANSCRIBE_KEY", ""),
    )
    lctx = Context(settings=live, storage=ctx.storage,
                   make_embedder=lambda: Embedder(live.embed_url, live.embed_key, timeout=300, dims=live.embed_dims))

    clip_path = os.environ.get("DRIVE_E2E_CLIP")
    clip = open(clip_path, "rb").read() if clip_path else narrated_clip(tmp_path)
    files = [
        ("VID_0412.mp4", clip, "video/mp4"),
        ("scan_0031.pdf", cf.scanned_pdf(), "application/pdf"),
        ("export-7.dxf", cf.dxf_with_title_block(), "image/vnd.dxf"),
        ("model-final.ifc", cf.IFC_TEXT.encode(), "application/x-step"),
        ("IMG_2291.png", cf.png(cf.text_picture(SIGN, size=(1200, 600), font_px=72)), "image/png"),
        # distractors
        ("notes-a.txt", fx.TIMBER.encode(), "text/plain"),
        ("notes-b.txt", fx.PLUMBING.encode(), "text/plain"),
        ("IMG_2290.jpg", cf.noise_photo(), "image/jpeg"),
        ("scan_0032.pdf", cf.scanned_pdf(["DELIVERY DOCKET 5521", "40 bags of cement, 12 lengths of rebar,",
                                          "signed at the front gate."]), "application/pdf"),
    ]
    for name, data, mime in files:
        f = make_file(name, data, mime)
        add_job(conn, "extract", {"version_id": str(f.version_id)})
    ran = drain(conn, lctx)
    assert "media" in ran and "transcribe" in ran

    rows = conn.execute(
        "SELECT n.name, c.modality, c.locator, c.content, c.embedding::text FROM chunks c "
        "JOIN nodes n ON n.id = c.node_id WHERE c.embedding IS NOT NULL"
    ).fetchall()
    unembedded = conn.execute("SELECT count(*) FROM chunks WHERE embedding IS NULL").fetchone()[0]
    chunks = [(name, mod, loc or {}, content, _vec(e)) for name, mod, loc, content, e in rows]

    queries = list(QUERIES)
    for q, a, b in json.loads(os.environ.get("DRIVE_E2E_VISUAL", "[]")):
        queries.append((q, "VID_0412.mp4", (a, b)))
    emb = lctx.make_embedder()
    try:
        qvecs = emb.embed([Item("text", text=query_prompt(q)) for q, _, _ in queries])
    finally:
        emb.close()

    def overlaps(loc, span):
        if span is None:
            return True
        if loc.get("thumbnail"):  # a video's picture chunk is its poster, about a second in
            return span[0] <= 1 < span[1]
        start, end = loc.get("start"), loc.get("end", loc.get("start"))
        return start is not None and min(end, span[1]) - max(start, span[0]) > 0

    hits, lines = 0, []
    for (q, want, span), qv in zip(queries, qvecs):
        best: dict[str, tuple[float, dict, str]] = {}
        for name, mod, loc, content, v in chunks:
            c = cosine(qv, v)
            if c > best.get(name, (-2.0,))[0]:
                best[name] = (c, loc, mod)
        ranked = sorted(best, key=lambda n: -best[n][0])
        rank = ranked.index(want) + 1
        c, loc, mod = best[want]
        runner_up = max(best[n][0] for n in ranked if n != want)
        where = ("transcript" if loc.get("transcript") else "ocr" if loc.get("ocr") else
                 "poster" if loc.get("thumbnail") and name_kind(want) == "video" else loc.get("section") or mod)
        if "start" in loc:
            where += f" @{loc['start']:.0f}-{loc.get('end', loc['start']):.0f}s"
        ok = rank == 1 and overlaps(loc, span)
        hits += ok
        lines.append(f"{'ok ' if ok else 'MISS'} #{rank} {c:.3f} (next {runner_up:.3f}) {want:16s} via {where:28s} {q}")
    with capsys.disabled():
        print(f"\n{len(chunks)} embedded chunks ({unembedded} without vectors), jobs: "
              + ", ".join(f"{k}×{ran.count(k)}" for k in ("extract", "embed", "media", "transcribe")))
        print("\n".join(lines))
        print(f"hit@1 {hits}/{len(queries)}")
    assert hits == len(queries)
