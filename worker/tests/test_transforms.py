"""Wire-level tests for the inline worker, using the same run plans as the API."""

import ast
import dataclasses
import hashlib
import io
import os
import struct
import subprocess
import sys
import threading
import zlib
import time
import uuid
from pathlib import Path

import psycopg
import pytest
from PIL import Image
from psycopg.types.json import Jsonb

from conftest import add_job, needs, run_next
from drive_worker import queue
from drive_worker.runner import Runner
from drive_worker.transforms import executor, magick, manifest, rosetta
from test_gather import BOX, scene

pytestmark = needs("magick", "ffmpeg")


@pytest.fixture
def storage(transforms_storage):
    # Content hashes have no test prefix: transform tests use their own bucket
    # (conftest.transforms_storage), one for the session, so results cached in
    # the database always find their objects whatever order tests run in.
    return transforms_storage


def png(width):
    stream = io.BytesIO()
    Image.new("RGB", (width, max(1, width // 4)), (50, 90, 140)).save(stream, "PNG")
    return stream.getvalue()


@pytest.fixture
def providers(conn, settings):
    manifest.register(conn, settings)
    return dict(conn.execute("SELECT id, digest FROM transform_providers").fetchall())


def source(file, rel=None, port="in"):
    return {"port": port, "name": file.name, "version_id": str(file.version_id), "rel": rel or "source/" + file.name}


def step(providers, op, inputs, settings):
    provider = op.split(".")[0]
    return {"id": op, "node_id": op, "op": op, "provider_id": provider, "digest": providers[provider],
            "key": uuid.uuid4().hex, "settings": settings, "element": "", "inputs": inputs}


def enqueue(conn, steps):
    run = str(uuid.uuid4())
    plan = {"key": uuid.uuid4().hex, "steps": steps,
            "outputs": [{"path": "result", "step_key": steps[-1]["key"], "output": "out", "open": False}]}
    conn.execute("INSERT INTO transform_runs (id,key,class,plan) VALUES (%s,%s,'inline',%s)",
                 (run, plan["key"], Jsonb(plan)))
    add_job(conn, "transform.inline", {"run_id": run})
    return run


def execute(conn, ctx, steps, expected="done"):
    run = enqueue(conn, steps)
    start = time.perf_counter()
    outcome, _ = run_next(conn, ctx, ("transform.inline",))
    elapsed = time.perf_counter() - start
    state, error = conn.execute("SELECT state,error FROM transform_runs WHERE id=%s", (run,)).fetchone()
    assert state == expected, error
    assert outcome == expected
    return run, elapsed


def output(conn, storage, s):
    entries, = conn.execute("SELECT outputs FROM transform_results WHERE key=%s", (s["key"],)).fetchone()
    entry, = entries
    sha = entry["sha256"]
    key = f"transforms/objects/{sha[:2]}/{sha[2:4]}/{sha}"
    row = conn.execute("SELECT object_key,size,mime FROM transform_objects WHERE sha256=%s", (sha,)).fetchone()
    assert row == (key, entry["size"], entry["mime"])
    data = storage.get_bytes(key, entry["size"])
    assert entry == {"name": "out", "sha256": hashlib.sha256(data).hexdigest(), "size": len(data), "mime": row[2]}
    return data


def test_resize_chain_progress_and_cache(conn, ctx, providers, make_file, db_url):
    src = make_file("picture.png", png(4000))
    first = step(providers, "magick.resize", [source(src)], {"max_px": 512, "format": "jpg"})
    second = step(providers, "magick.convert", [{"port": "in", "name": "out", "step_key": first["key"],
                                                 "output": "out"}], {"format": "webp"})
    with psycopg.connect(db_url, autocommit=True) as listener:
        listener.execute("LISTEN drive_transform_progress")
        listener.execute("LISTEN drive_transform_done")
        run, _ = execute(conn, ctx, [first, second])
        assert [(n.channel, n.payload) for n in listener.notifies(timeout=2, stop_after=3)] == [
            ("drive_transform_progress", run), ("drive_transform_progress", run), ("drive_transform_done", run)]
    jpeg = output(conn, ctx.storage, first)
    with Image.open(io.BytesIO(jpeg)) as im:
        assert (im.format, im.size) == ("JPEG", (512, 128))
    webp = output(conn, ctx.storage, second)
    assert Image.open(io.BytesIO(webp)).format == "WEBP"
    rows = conn.execute("SELECT step_id,state,bytes_in,bytes_out,finished_at >= started_at "
                        "FROM transform_step_runs WHERE run_id=%s ORDER BY started_at", (run,)).fetchall()
    assert rows == [(first["id"], "done", len(src.data), len(jpeg), True),
                    (second["id"], "done", len(jpeg), len(webp), True)]
    # Force a second execution using a different key and compare its encoded bytes.
    again = dict(first, key=uuid.uuid4().hex)
    execute(conn, ctx, [again])
    assert output(conn, ctx.storage, again) == jpeg
    # A cache hit must succeed even when the worker has since changed.
    cached, _ = execute(conn, ctx, [dict(first, digest="old"), second])
    assert conn.execute("SELECT count(*) FROM transform_step_runs WHERE run_id=%s AND state='done' AND cache_hit",
                        (cached,)).fetchone() == (2,)
    assert conn.execute("SELECT count(*) FROM transform_step_runs WHERE run_id=%s AND cache_hit",
                        (run,)).fetchone() == (0,)


def test_failure_backoff_and_digest(conn, ctx, providers, make_file):
    f = make_file("broken.png", b"invalid")
    s = step(providers, "magick.convert", [source(f)], {"format": "png"})
    for minutes in (1, 2):
        run, _ = execute(conn, ctx, [s], "failed")
        err, = conn.execute("SELECT error FROM transform_step_runs WHERE run_id=%s AND state='failed' "
                            "AND finished_at IS NOT NULL", (run,)).fetchone()
        assert conn.execute("SELECT error FROM transform_runs WHERE id=%s", (run,)).fetchone() == (err,)
        assert err and len(err) <= 2000
        assert conn.execute("SELECT step_id,error,extract(epoch FROM retry_after-failed_at) "
                            "FROM transform_failures WHERE key=%s", (s["key"],)).fetchone() == (s["id"], err, minutes*60)
    run, _ = execute(conn, ctx, [dict(s, digest="obsolete")], "failed")
    assert conn.execute("SELECT error FROM transform_step_runs WHERE run_id=%s",
                        (run,)).fetchone() == ("provider digest changed",)


def test_timeout_kills_process_group(conn, ctx, providers, make_file, tmp_path, monkeypatch):
    marker = tmp_path / "survived"
    binary = tmp_path / "magick"
    binary.write_text(f'#!/bin/sh\n(sleep 2.5; touch "{marker}") &\necho waiting >&2\nwait\n')
    binary.chmod(0o755)
    monkeypatch.setenv("PATH", f"{tmp_path}:{os.environ['PATH']}")
    op = manifest.providers(ctx.settings)["magick"]["manifest"]["operations"][0]
    monkeypatch.setitem(op, "timeout_seconds", 1.5)
    f = make_file("tiny.png", png(32))
    s = step(providers, "magick.resize", [source(f)], {"max_px": 16, "format": "jpg"})
    run, _ = execute(conn, ctx, [s], "failed")
    error, = conn.execute("SELECT error FROM transform_step_runs WHERE run_id=%s", (run,)).fetchone()
    assert "timed out" in error and "waiting" in error
    time.sleep(1.25)
    assert not marker.exists()


def test_manifest_upsert(conn, settings, providers):
    conn.execute("UPDATE transform_providers SET digest='obsolete'")
    manifest.register(conn, settings)
    rows = conn.execute("SELECT id,digest,manifest FROM transform_providers").fetchall()
    for provider, digest, doc in rows:
        assert providers[provider] == digest and len(bytes.fromhex(digest)) == 32
        assert set(doc) == {"operations"}
        for op in doc["operations"]:
            assert set(op) == {"id", "inputs", "outputs", "settings", "class", "timeout_seconds",
                               "memory_mb", "deterministic"}
            expected = "job" if op["id"] in ("ffmpeg.transcode", "ffmpeg.audio", "ffmpeg.frames") else "inline"
            assert op["class"] == expected and op["deterministic"]
            port_name = {"ffmpeg.frames": "frames", "ffmpeg.frame_list": "list", "rosetta.material_export": "files",
                         "rosetta.material_files": "list"}.get(op["id"], "out")
            assert op["outputs"] == [{"name": port_name, "kind": op["outputs"][0]["kind"],
                                      "set": op["id"] in ("ffmpeg.frames", "rosetta.material_export")}]
    assert "magick" in providers


def test_reserved_slots(conn, ctx, make_file, providers, db_url):
    f = make_file("tiny.png", png(32))
    s = step(providers, "magick.resize", [source(f)], {"max_px": 16, "format": "jpg"})
    run = enqueue(conn, [s])
    assert queue.claim(conn, "ordinary") is None
    add_job(conn, "extract", {})
    # A runner with no ordinary kinds still consumes inline notifications.
    runner = Runner(ctx.settings, ctx, ())
    runner.start()
    try:
        with psycopg.connect(db_url, autocommit=True) as listener:
            listener.execute("LISTEN drive_transform_done")
            time.sleep(0.25)
            second = enqueue(conn, [s])
            conn.execute("SELECT pg_notify('drive_transform', %s)", (second,))
            assert second in [n.payload for n in listener.notifies(timeout=3)]
        assert conn.execute("SELECT state FROM transform_runs WHERE id=%s", (run,)).fetchone() == ("done",)
        assert conn.execute("SELECT status FROM jobs WHERE kind='extract'").fetchone() == ("queued",)
    finally:
        runner.shutdown(grace=5)


def measure_provider(monkeypatch, provider):
    sample = []
    convert = provider.convert

    def measure(*args):
        start = time.perf_counter()
        output = convert(*args)
        sample.append(time.perf_counter() - start)
        return output

    monkeypatch.setattr(provider, "convert", measure)
    return sample


def test_small_resize_timing(conn, ctx, providers, make_file, monkeypatch):
    sample = measure_provider(monkeypatch, magick)
    f = make_file("tiny.png", png(32))
    s = step(providers, "magick.resize", [source(f)], {"max_px": 16, "format": "jpg"})
    _, elapsed = execute(conn, ctx, [s])
    assert Image.open(io.BytesIO(output(conn, ctx.storage, s))).size == (16, 4)
    print(f"magick.resize executor {elapsed*1000:.1f} ms, provider {sample[-1]*1000:.1f} ms")


def test_rosetta_convert(conn, ctx, make_file, monkeypatch):
    sample = measure_provider(monkeypatch, rosetta)
    wasm = Path(os.getenv("DRIVE_TEST_ROSETTA_WASM") or ctx.settings.rosetta_wasm)
    if not wasm.is_file():
        pytest.skip("rosetta component unavailable")
    ctx = dataclasses.replace(ctx, settings=dataclasses.replace(ctx.settings, rosetta_wasm=str(wasm)))
    manifest.register(conn, ctx.settings)
    if "rosetta" not in manifest.providers(ctx.settings):
        pytest.skip(rosetta.MISSING_HASH)
    digest, = conn.execute("SELECT digest FROM transform_providers WHERE id='rosetta'").fetchone()
    if wasm.suffix == ".wasm":
        assert digest == rosetta.digest(hashlib.sha256(wasm.read_bytes()).hexdigest())
    assembly = make_file("scene.usda", scene("./parts/box.usda"))
    box = make_file("box.usda", BOX)
    s = step({"rosetta": digest}, "rosetta.convert", [source(box, "source/parts/box.usda", "deps"),
                                                      source(assembly, port="deps"), source(assembly)], {"target": "glb"})
    for attempt in ("first", "warm"):
        if attempt == "warm":
            other = make_file("larger.usda", BOX.replace(b"(2, 1, 3)", b"(4, 1, 3)"))
            s["inputs"][0] = source(other, "source/parts/box.usda", "deps")
        s["key"] = uuid.uuid4().hex
        _, elapsed = execute(conn, ctx, [s])
        assert output(conn, ctx.storage, s).startswith(b"glTF")
        print(f"rosetta.convert executor ({attempt}) {elapsed*1000:.1f} ms, provider {sample[-1]*1000:.1f} ms")

    package = step({"rosetta": digest}, "rosetta.convert",
                   [{"port": "in", "name": "out", "step_key": s["key"], "output": "out"}], {"target": "usdz"})
    execute(conn, ctx, [package])
    assert output(conn, ctx.storage, package).startswith(b"PK")
    unpack = step({"rosetta": digest}, "rosetta.convert",
                  [{"port": "in", "name": "out", "step_key": package["key"], "output": "out"}], {"target": "glb"})
    execute(conn, ctx, [unpack])
    assert output(conn, ctx.storage, unpack).startswith(b"glTF")
    rosetta.close()


def test_replay_keeps_completed_step_history(conn, ctx, providers, make_file, monkeypatch):
    f = make_file("picture.png", png(60))
    s = step(providers, "magick.convert", [source(f)], {"format": "webp"})
    run = enqueue(conn, [s])
    job = queue.claim(conn, "lost", ("transform.inline",))
    completed = executor._step

    class WorkerLost(BaseException):
        pass

    def crash(*args):
        completed(*args)
        raise WorkerLost

    with monkeypatch.context() as m:
        m.setattr(executor, "_step", crash)
        with pytest.raises(WorkerLost):
            executor.run(conn, job, ctx)
    history = "SELECT started_at,finished_at,bytes_in,bytes_out FROM transform_step_runs WHERE run_id=%s"
    original = conn.execute(history, (run,)).fetchone()
    assert original[2] == len(f.data)
    conn.execute("UPDATE jobs SET locked_at=now()-interval '121 seconds' WHERE id=%s", (job.id,))
    assert queue.reap_inline(conn) == 1
    assert conn.execute("SELECT state FROM transform_runs WHERE id=%s", (run,)).fetchone() == ("queued",)
    outcome, replay = run_next(conn, ctx, ("transform.inline",))
    assert outcome == "done" and replay.attempts == 2
    assert conn.execute(history, (run,)).fetchone() == original


def test_failure_commits_job_with_run(conn, ctx, providers, make_file):
    s = step(providers, "magick.convert", [source(make_file("bad", b"x"))], {"format": "jpg"})
    run = enqueue(conn, [s])
    job = queue.claim(conn, "pytest", ("transform.inline",))
    # Simulate loss of the process immediately after the executor returns.
    assert executor.run(conn, job, ctx) == "failed"
    assert conn.execute("SELECT status FROM jobs WHERE id=%s", (job.id,)).fetchone() == ("failed",)
    assert conn.execute("SELECT state FROM transform_runs WHERE id=%s", (run,)).fetchone() == ("failed",)


def test_cancelled_run_wakes_waiters(conn, ctx, providers, make_file, db_url):
    s = step(providers, "magick.convert", [source(make_file("p.png", png(20)))], {"format": "jpg"})
    run = enqueue(conn, [s])
    conn.execute("UPDATE transform_runs SET state='cancelled' WHERE id=%s", (run,))
    with psycopg.connect(db_url, autocommit=True) as listener:
        listener.execute("LISTEN drive_transform_done")
        assert run_next(conn, ctx, ("transform.inline",))[0] == "skipped"
        assert [n.payload for n in listener.notifies(timeout=1, stop_after=1)] == [run]
    assert not conn.execute("SELECT 1 FROM transform_results WHERE key=%s", (s["key"],)).fetchone()


def test_policy_refuses_gif_and_unsafe_rel(conn, ctx, providers, make_file):
    stream = io.BytesIO()
    Image.new("RGB", (8, 8)).save(stream, "GIF")
    f = make_file("image.png", stream.getvalue())
    s = step(providers, "magick.convert", [source(f)], {"format": "png"})
    execute(conn, ctx, [s], "failed")
    s["inputs"] = [source(f, "../image.png")]
    run, _ = execute(conn, ctx, [s], "failed")
    assert "invalid staged input path" in conn.execute("SELECT error FROM transform_runs WHERE id=%s",
                                                      (run,)).fetchone()[0]


@pytest.mark.parametrize("running_step,queued", [(True, False), (False, False), (False, True)])
def test_attempts_exhausted(conn, ctx, db_url, running_step, queued):
    steps = [step({"lost": "digest"}, f"lost.step{i}", [], {}) for i in range(3)]
    run = enqueue(conn, steps)
    executor._checkpoint(conn, run, steps[0], "done")
    failed = steps[2] if running_step else steps[1]
    if running_step:
        executor._checkpoint(conn, run, failed, "running")
    if not queued:
        conn.execute("UPDATE transform_runs SET state='running' WHERE id=%s", (run,))
    conn.execute("UPDATE jobs SET attempts=3, status=%s, locked_at=now()-interval '121 seconds'",
                 ("queued" if queued else "running",))
    with psycopg.connect(db_url, autocommit=True) as listener:
        listener.execute("LISTEN drive_transform_done")
        assert queue.claim(conn, "next", (queue.INLINE_KIND,)) is None
        assert queue.reap_inline(conn) == 1
        assert conn.execute("SELECT state,error FROM transform_runs WHERE id=%s", (run,)).fetchone() == (
            "failed", "worker lost")
        assert [n.payload for n in listener.notifies(timeout=1, stop_after=1)] == [run]
    assert conn.execute("SELECT status,attempts FROM jobs").fetchone() == ("failed", 3)
    assert conn.execute("SELECT step_id,error FROM transform_failures WHERE key=%s",
                        (failed["key"],)).fetchone() == (failed["id"], "worker lost")


@pytest.mark.parametrize("provider,error", [("missing", "provider unavailable"), ("magick", "provider digest changed")])
def test_provider_error_does_not_poison_key(conn, ctx, provider, error):
    s = step({provider: "old"}, provider + ".convert", [], {})
    run, _ = execute(conn, ctx, [s], "failed")
    assert conn.execute("SELECT r.error,s.error FROM transform_runs r JOIN transform_step_runs s ON s.run_id=r.id "
                        "WHERE r.id=%s", (run,)).fetchone() == (error, error)
    assert not conn.execute("SELECT 1 FROM transform_failures WHERE key=%s", (s["key"],)).fetchone()


def rgba16_png(path, width, height, rows):
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    row = b"\0" + b"\x12\x34\x56\x78\x9a\xbc\xff\xff" * width
    compressor = zlib.compressobj(1)
    data = b"".join(compressor.compress(row) for _ in range(rows)) + compressor.flush()
    header = struct.pack(">IIBBBBB", width, height, 16, 6, 0, 0, 0)
    path.write_bytes(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) + chunk(b"IDAT", data) + chunk(b"IEND", b""))


def test_resize_8k_rgba16(tmp_path):
    src = tmp_path / "source.png"
    rgba16_png(src, 8192, 8192, 8192)
    image, _ = magick.convert("magick.resize", {"max_px": 4096, "format": "jpg"}, src, tmp_path, magick.TIMEOUT)
    with Image.open(image) as im:
        assert im.size == (4096, 4096)


@pytest.mark.parametrize("width,height", [(30000, 30000), (16384, 16000)])
def test_oversized_header_refused(tmp_path, width, height):
    src = tmp_path / "source.png"
    rgba16_png(src, width, height, 1)
    with pytest.raises(ValueError, match=r"(?i)(width|height|pixel limit|image dimensions)"):
        magick.convert("magick.resize", {"max_px": 64, "format": "jpg"}, src, tmp_path, 3)


def test_magick_limits_and_cache_dir(tmp_path, monkeypatch):
    src = tmp_path / "source"
    src.touch()
    binary = tmp_path / "magick"
    binary.write_text(f"#!{sys.executable}\nimport os, resource, sys\n"
                      "from pathlib import Path\n"
                      "if sys.argv[1] == 'identify': print('1 1'); sys.exit(0)\n"
                      "Path(sys.argv[-1]).write_text(str((os.getenv('MAGICK_TEMPORARY_PATH'), "
                      "resource.getrlimit(resource.RLIMIT_AS)[0], resource.getrlimit(resource.RLIMIT_CPU)[0])))\n")
    binary.chmod(0o755)
    monkeypatch.setenv("PATH", f"{tmp_path}:{os.environ['PATH']}")
    out, _ = magick.convert("magick.convert", {"format": "png"}, src, tmp_path, 5)
    cache_dir, address, cpu = ast.literal_eval(out.read_text())
    assert Path(cache_dir).is_relative_to(tmp_path)
    assert 0 < cpu <= 35
    if sys.platform == "linux":
        assert 0 < address <= magick.MEMORY_MB << 20


def test_only_shipped_policy():
    policies = subprocess.check_output(["magick", "-list", "policy"], env=magick.environment(), text=True)
    paths = [line for line in policies.splitlines() if line.startswith("Path: ") and "[built-in]" not in line]
    assert f"Path: {magick.POLICY}" in paths
    if len(paths) > 1:
        pytest.skip("this ImageMagick install (e.g. Homebrew) always loads its own policy file too")
    assert paths == [f"Path: {magick.POLICY}"]


@pytest.mark.parametrize("allowed", ["msl:", "text:", "label:", "url:", ".svg", ".ps", ".pdf"])
def test_registration_checks_each_denial(settings, monkeypatch, caplog, allowed):
    run = subprocess.run

    def allow_one(args, **kwargs):
        if any(str(arg).startswith(allowed) or str(arg).endswith(allowed) for arg in args):
            return subprocess.CompletedProcess(args, 0, b"", b"")
        return run(args, **kwargs)

    monkeypatch.setattr(subprocess, "run", allow_one)
    manifest.providers.cache_clear()
    try:
        assert "magick" not in manifest.providers(settings)
        assert any(r.levelname == "ERROR" and "magick" in r.message and allowed in r.message for r in caplog.records)
    finally:
        manifest.providers.cache_clear()


def test_recipe_digests(settings, monkeypatch, tmp_path):
    wasm = tmp_path / "mock.wasm"
    wasm.write_bytes(b"component")
    settings = dataclasses.replace(settings, rosetta_wasm=str(wasm))
    monkeypatch.setattr(manifest, "rosetta_component", lambda settings: str(wasm))
    first = manifest.providers(settings)
    for module in (magick, rosetta):
        monkeypatch.setattr(module, "RECIPE_VERSION", "another recipe")
    manifest.providers.cache_clear()
    second = manifest.providers(settings)
    for name in ("magick", "rosetta"):
        assert first[name]["digest"] != second[name]["digest"]


def test_extra_policy_allowed_only_when_asked(monkeypatch):
    listing = subprocess.check_output(["magick", "-list", "policy"], env=magick.environment())
    check_output = subprocess.check_output

    def extra(args, **kwargs):
        out = check_output(args, **kwargs)
        return out + b"\nPath: /etc/extra/policy.xml\n  Policy: Undefined\n" if args[-2:] == ["-list", "policy"] else out

    monkeypatch.setattr(subprocess, "check_output", extra)
    monkeypatch.delenv("DRIVE_WORKER_MAGICK_EXTRA_POLICY", raising=False)
    with pytest.raises(ValueError, match="/etc/extra/policy.xml"):
        magick.digest()
    monkeypatch.setenv("DRIVE_WORKER_MAGICK_EXTRA_POLICY", "allow")
    allowed = magick.digest()
    monkeypatch.setattr(subprocess, "check_output", check_output)
    if b"/etc/extra" not in listing and listing.count(b"Path: ") - listing.count(b"[built-in]") == 1:
        assert allowed != magick.digest()  # the extra policy is part of the digest


def test_extra_policy_refuses_registration(settings, monkeypatch, caplog):
    monkeypatch.delenv("DRIVE_WORKER_MAGICK_EXTRA_POLICY", raising=False)
    run = subprocess.run

    def extra(args, **kwargs):
        result = run(args, **kwargs)
        if args[-2:] == ["-list", "policy"]:
            result.stdout += b"\nPath: /etc/extra/policy.xml\n  Policy: Undefined\n"
        return result

    monkeypatch.setattr(subprocess, "run", extra)
    manifest.providers.cache_clear()
    try:
        assert "magick" not in manifest.providers(settings)
        assert "/etc/extra/policy.xml" in caplog.text
    finally:
        manifest.providers.cache_clear()


def test_effective_policy_in_digest(monkeypatch):
    original = magick.digest()
    run = subprocess.run

    def changed(args, **kwargs):
        result = run(args, **kwargs)
        if args[-2:] == ["-list", "policy"]:
            result.stdout += b"\n  Policy: Resource\n    name: thread\n    value: 1\n"
        return result

    monkeypatch.setattr(subprocess, "run", changed)
    assert magick.digest() != original


def test_missing_wasm_proof_warns_once(settings, tmp_path, caplog):
    path = tmp_path / "model.cwasm"
    path.touch()
    settings = dataclasses.replace(settings, rosetta_wasm=str(path))
    for _ in range(2):
        assert "rosetta" not in manifest.providers(settings)
    messages = [r.message for r in caplog.records if "rosetta" in r.message]
    assert len(messages) == 1 and "no recorded wasm hash" in messages[0] and "scripts/rosetta.sh" in messages[0]


def test_seen_at_refresh(conn, ctx, monkeypatch):
    monkeypatch.setattr(manifest, "REFRESH_SECONDS", 0.05, raising=False)
    runner = Runner(ctx.settings, ctx, ())
    runner.start()
    try:
        assert runner.registered.wait(5)
        conn.execute("UPDATE transform_providers SET seen_at='epoch'")
        deadline = time.monotonic() + 3
        while time.monotonic() < deadline:
            if conn.execute("SELECT seen_at > 'epoch' FROM transform_providers WHERE id='magick'").fetchone() == (True,):
                break
            time.sleep(0.05)
        else:
            pytest.fail("provider timestamp never refreshed")
    finally:
        runner.shutdown(5)


def test_set_outputs(conn, ctx, monkeypatch):
    def produce(step, paths, root, out, ctx, timeout):
        (out / "sub").mkdir()
        files = [out / "sub/a.txt", out / "a.txt"]
        for f in files:
            f.write_bytes(f.relative_to(out).as_posix().encode())
        return {"pages": [(f, "text/plain") for f in files]}

    op = {"id": "test.pages", "timeout_seconds": 5, "outputs": [{"name": "pages", "set": True}]}
    provider = {"digest": "test", "execute": produce, "manifest": {"operations": [op]}}
    monkeypatch.setitem(manifest.providers(ctx.settings), "test", provider)
    s = step({"test": "test"}, "test.pages", [], {})
    run, _ = execute(conn, ctx, [s])
    entries, = conn.execute("SELECT outputs FROM transform_results WHERE key=%s", (s["key"],)).fetchone()
    assert sorted(e["name"] for e in entries) == ["pages/a.txt", "pages/sub/a.txt"]
    for e in entries:
        data = e["name"].removeprefix("pages/").encode()
        sha = hashlib.sha256(data).hexdigest()
        assert e == {"name": e["name"], "size": len(data), "mime": "text/plain", "sha256": sha}
        assert ctx.storage.get_bytes(f"transforms/objects/{sha[:2]}/{sha[2:4]}/{sha}", len(data)) == data
    assert conn.execute("SELECT bytes_out FROM transform_step_runs WHERE run_id=%s", (run,)).fetchone() == (14,)


def test_broken_failure_handler_releases_key(conn, ctx):
    # Even failure bookkeeping cannot build a step row from this malformed plan.
    s = step({"missing": "old"}, "missing.convert", [], {})
    del s["id"]
    run, _ = execute(conn, ctx, [s], "failed")
    assert conn.execute("SELECT finished_at IS NOT NULL FROM transform_runs WHERE id=%s", (run,)).fetchone() == (True,)


def test_shutdown_between_steps(conn, ctx, monkeypatch):
    calls = []
    def stop_after(conn, ctx, job, run, step):
        calls.append(step["id"])
        ctx.stopping.set()

    monkeypatch.setattr(executor, "_step", stop_after)
    steps = [step({"test": "digest"}, "test." + name, [], {}) for name in ("a", "b")]
    run = enqueue(conn, steps)
    outcome, job = run_next(conn, ctx, (queue.INLINE_KIND,))
    assert calls == ["test.a"]
    assert conn.execute("SELECT state FROM transform_runs WHERE id=%s", (run,)).fetchone() == ("queued",)
    assert conn.execute("SELECT status FROM jobs WHERE id=%s", (job.id,)).fetchone() == ("queued",)


def test_shutdown_kills_active_magick(conn, ctx, providers, make_file, tmp_path, monkeypatch):
    marker = tmp_path / "started"
    binary = tmp_path / "magick"
    binary.write_text(f'#!/bin/sh\ntouch "{marker}"\nsleep 4\ntouch "{tmp_path}/survived"\n')
    binary.chmod(0o755)
    monkeypatch.setenv("PATH", f"{tmp_path}:{os.environ['PATH']}")
    s = step(providers, "magick.convert", [source(make_file("image.png", png(32)))], {"format": "png"})
    run = enqueue(conn, [s])
    def stop():
        deadline = time.monotonic() + 3
        while not marker.exists() and time.monotonic() < deadline:
            time.sleep(0.02)
        ctx.stopping.set()

    thread = threading.Thread(target=stop)
    thread.start()
    started = time.monotonic()
    _, job = run_next(conn, ctx, (queue.INLINE_KIND,))
    thread.join()
    assert marker.exists() and time.monotonic() - started < 3
    assert conn.execute("SELECT state FROM transform_runs WHERE id=%s", (run,)).fetchone() == ("queued",)
    assert conn.execute("SELECT status FROM jobs WHERE id=%s", (job.id,)).fetchone() == ("queued",)


def test_worker_image_magick_configuration():
    dockerfile = (Path(__file__).parents[1] / "Dockerfile").read_text()
    assert "FROM python:3.13-slim AS runtime\n" in dockerfile
    assert "imagemagick-7.q16=" not in dockerfile
    assert "magick -version" in dockerfile and "magick -list policy" in dockerfile


def test_failure_cache_error_still_finishes_step_and_run(conn, ctx, providers, db_url):
    s = step(providers, "magick.unknown", [], {})
    conn.execute("ALTER TABLE transform_failures ADD CONSTRAINT reject_test_failure "
                 "CHECK (error <> 'unknown provider operation') NOT VALID")
    try:
        with psycopg.connect(db_url, autocommit=True) as listener:
            listener.execute("LISTEN drive_transform_done")
            run, _ = execute(conn, ctx, [s], "failed")
            assert [n.payload for n in listener.notifies(timeout=1, stop_after=1)] == [run]
        assert conn.execute("SELECT status FROM jobs").fetchone() == ("failed",)
        assert conn.execute("SELECT state,error FROM transform_step_runs WHERE run_id=%s",
                            (run,)).fetchone() == ("failed", "unknown provider operation")
    finally:
        conn.execute("ALTER TABLE transform_failures DROP CONSTRAINT reject_test_failure")


def test_shutdown_kills_rosetta_during_partial_reply(settings, tmp_path):
    stopping = threading.Event()
    ready = tmp_path / "ready"
    child = ("import sys, time; from pathlib import Path; sys.stdin.readline(); "
             f"sys.stdout.write('{{'); sys.stdout.flush(); Path({str(ready)!r}).touch(); time.sleep(2.5)")
    with (tmp_path / "host.log").open("w+b") as log:
        proc = subprocess.Popen([sys.executable, "-c", child], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                stderr=log, start_new_session=True)
        rosetta._slot.host = proc, log, ("test", settings.model_memory_mb)
        def stop():
            deadline = time.monotonic() + 2
            while not ready.exists() and time.monotonic() < deadline:
                time.sleep(0.01)
            stopping.set()

        thread = threading.Thread(target=stop)
        thread.start()
        try:
            with pytest.raises(executor.Stopped):
                rosetta.convert("test", settings, tmp_path / "input", tmp_path, tmp_path, "glb", 6, stopping)
            assert proc.returncode is not None and proc.returncode < 0
        finally:
            thread.join()
            rosetta.close()


def test_claim_reports_inline_attempt_budget(conn):
    add_job(conn, queue.INLINE_KIND, {"run_id": str(uuid.uuid4())})
    job = queue.claim(conn, "first", (queue.INLINE_KIND,))
    assert job.max_attempts == 3


def test_heartbeat_recovers_stale_registration(conn, settings, providers):
    conn.execute("UPDATE transform_providers SET digest='elsewhere' WHERE id='magick'")
    manifest.register(conn, settings, heartbeat=True)
    assert conn.execute("SELECT digest FROM transform_providers WHERE id='magick'").fetchone() == ("elsewhere",)
    conn.execute("UPDATE transform_providers SET seen_at=now()-interval '6 minutes' WHERE id='magick'")
    manifest.register(conn, settings, heartbeat=True)
    assert conn.execute("SELECT digest FROM transform_providers WHERE id='magick'").fetchone() == (providers["magick"],)


def test_failure_log_hides_the_step_directory(conn, ctx, providers, make_file, monkeypatch, caplog):
    """The worker log names the run, step, provider and op, and carries a
    short error with staged paths shown relative to the step's temporary
    directory; transform_step_runs.error keeps the provider's full text."""
    real = manifest.providers(ctx.settings)

    def explode(step, paths, root, out, step_ctx, timeout):
        raise ValueError(f"cannot decode {paths['in'][0]} under {root}: " + "detail " * 200)

    fake = {**real, "magick": {**real["magick"], "execute": explode}}
    monkeypatch.setattr(manifest, "providers", lambda settings: fake)
    s = step(providers, "magick.convert", [source(make_file("Board Minutes.png", png(20)))], {"format": "jpg"})
    with caplog.at_level("WARNING", logger="drive_worker.transforms.executor"):
        run, _ = execute(conn, ctx, [s], expected="failed")
    record, = [r for r in caplog.records if r.getMessage() == "transform failed"]
    assert (record.run_id, record.step, record.provider, record.op) == (run, s["id"], "magick", "magick.convert")
    assert "drive-transform-" not in record.error and "\n" not in record.error
    assert record.error.startswith("cannot decode inputs/source/Board Minutes.png under inputs: detail")
    assert len(record.error) <= executor.LOG_ERROR_CHARS
    stored, = conn.execute("SELECT error FROM transform_step_runs WHERE run_id=%s", (run,)).fetchone()
    assert "drive-transform-" in stored and stored.rstrip().endswith("detail")
