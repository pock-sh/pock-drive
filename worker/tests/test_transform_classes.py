"""Stage 2 worker contracts against isolated Postgres and RustFS fixtures."""

import dataclasses
import hashlib
import io
import json
import os
import shutil
import signal
import subprocess
import sys
import threading
import time

from PIL import Image
import psycopg
import pytest

from conftest import add_job, needs, run_next
from drive_worker import queue
from drive_worker.runner import Runner, process
from drive_worker.transforms import ffmpeg, manifest
from test_transforms import enqueue, output, providers, source, step, storage

pytestmark = needs("magick", "ffmpeg")


@pytest.fixture(scope="module")
def clip(tmp_path_factory):
    path = tmp_path_factory.mktemp("clip") / "source.mp4"
    subprocess.run(["ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=96x64:r=8",
                    "-f", "lavfi", "-i", "sine=f=330", "-t", "1", "-c:v", "libx264",
                    "-threads", "1", "-c:a", "aac", str(path)], check=True)
    return path


def enqueue_kind(conn, steps, kind):
    run = enqueue(conn, steps)
    conn.execute("UPDATE jobs SET kind=%s WHERE payload->>'run_id'=%s", (kind, run))
    conn.execute("UPDATE transform_runs SET class=%s WHERE id=%s", (kind.split(".")[1], run))
    return run


def wait_until(check, timeout=20):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(0.05)
    pytest.fail("timed out waiting for worker")


def test_transform_pools(conn, ctx, monkeypatch):
    claim = queue.claim
    pool_kinds = set()

    def record_claim(conn, worker, kinds, **kwargs):
        pool_kinds.add((tuple(kinds), kwargs.get("foreground_only", False)))
        return claim(conn, worker, kinds, **kwargs)

    monkeypatch.setattr(queue, "claim", record_claim)
    for dedicated, expected in [(False, {"transform.job", "transform.inline"}),
                                (True, {"transform.dedicated.ffmpeg"})]:
        pool_kinds.clear()
        ctx = dataclasses.replace(ctx, stopping=threading.Event())
        monkeypatch.setenv("DRIVE_WORKER_PROVIDERS", " ffmpeg " if dedicated else "")
        monkeypatch.setenv("DRIVE_WORKER_DEDICATED_PROVIDERS", "ffmpeg")
        configured = type(ctx.settings).from_env()
        ctx.settings = dataclasses.replace(ctx.settings, providers=configured.providers,
                                           dedicated_providers=configured.dedicated_providers)
        conn.execute("DELETE FROM jobs")
        conn.execute("DELETE FROM transform_providers")
        for kind in ("transform.job", "transform.inline", "transform.dedicated.ffmpeg", "transform.dedicated.other"):
            # Unknown provider makes a terminal result as soon as a slot picks up the job.
            enqueue_kind(conn, [step({"missing": "x"}, "missing.op", [], {})], kind)
        add_job(conn, "pages", {})
        # Discover providers before the clock starts: first in a process,
        # that precompiles the rosetta component, which under emulation
        # alone can outlast the 20 s wait below.
        manifest.providers(ctx.settings)
        runner = Runner(ctx.settings, ctx)
        runner.start()
        try:
            def claimed():
                return set(dict(conn.execute("SELECT kind,status FROM jobs WHERE status IN ('done','failed')")))
            wait_until(lambda: expected <= claimed())
            assert claimed() & {"transform.job", "transform.inline", "transform.dedicated.ffmpeg",
                                "transform.dedicated.other"} == expected
            required = {((kind,), False) for kind in expected}
            required.update(((kind,), True) for kind in expected if kind != "transform.inline")
            wait_until(lambda: required <= pool_kinds)
            assert {(k, reserved) for k, reserved in pool_kinds if queue.is_transform(k[0])} == required
            kinds, available, slots = conn.execute("SELECT kinds,providers,eager_slots FROM transform_workers WHERE id=%s",
                                            (ctx.settings.worker_id,)).fetchone()
            assert set(kinds) == expected and available == dict(conn.execute("SELECT id,digest FROM transform_providers"))
            assert slots == {kind: ctx.settings.inline_concurrency if kind == "transform.inline"
                             else ctx.settings.transform_concurrency - 1 for kind in expected}
            ops = manifest.providers(ctx.settings)["ffmpeg"]["manifest"]["operations"]
            assert {op["class"] for op in ops} == {"inline", "dedicated"}
            if dedicated:
                assert claimed() == expected
                assert conn.execute("SELECT id FROM transform_providers").fetchall() == [("ffmpeg",)]
            else:
                for kind in expected:
                    owner, = conn.execute("SELECT worker FROM transform_runs WHERE id=(SELECT "
                                          "(payload->>'run_id')::uuid FROM jobs WHERE kind=%s)", (kind,)).fetchone()
                    assert owner == ctx.settings.worker_id
        finally:
            runner.shutdown(5)
        assert not conn.execute("SELECT 1 FROM transform_workers WHERE id=%s", (ctx.settings.worker_id,)).fetchone()


def test_read_priority_and_isolated_claims(conn):
    eager = add_job(conn, "transform.job", {"priority": "eager"})
    read = add_job(conn, "transform.job", {})
    inline = add_job(conn, "transform.inline", {})
    assert queue.claim(conn, "inline", ("transform.inline",)).id == inline
    assert queue.claim(conn, "inline", ("transform.inline",)) is None
    a = queue.claim(conn, "job", ("transform.job",))
    assert (a.id, a.max_attempts) == (read, 3)
    assert queue.claim(conn, "reserved", ("transform.job",), foreground_only=True) is None
    assert queue.claim(conn, "job", ("transform.job",)).id == eager


def test_inline_handoff(conn, ctx, monkeypatch):
    calls = []
    def produce(step, paths, root, out, ctx, timeout):
        calls.append(step["id"])
        if len(calls) == 1:
            time.sleep(1.05)
        dest = out / "result"
        dest.write_bytes(b"ok")
        return {"out": [(dest, "text/plain")]}

    op = {"id": "test.put", "timeout_seconds": 4, "outputs": [{"name": "out", "set": False}]}
    monkeypatch.setitem(manifest.providers(ctx.settings), "test",
                        {"manifest": {"inline_budget_seconds": 1, "operations": [op]},
                         "digest": "v", "execute": produce})
    steps = [step({"test": "v"}, "test.put", [], {}) for _ in range(2)]
    steps[1]["id"] = "again"
    run = enqueue(conn, steps)
    conn.execute("""UPDATE jobs SET payload=payload || '{"priority":"eager"}'::jsonb""")
    with psycopg.connect(ctx.settings.database_url, autocommit=True) as listener:
        listener.execute("LISTEN drive_transform")
        listener.execute("LISTEN drive_transform_done")
        outcome, first = run_next(conn, ctx, ("transform.inline",))
        assert outcome == "handed_off"
        assert [(n.channel, n.payload) for n in listener.notifies(timeout=.2)] == [("drive_transform", run)]
    assert conn.execute("SELECT state,class,worker FROM transform_runs WHERE id=%s", (run,)).fetchone() == (
        "queued", "job", None)
    assert conn.execute("SELECT queued_at <= started_at AND started_at <= handed_off_at FROM transform_runs "
                        "WHERE id=%s", (run,)).fetchone() == (True,)
    second = queue.claim(conn, "job", ("transform.job",))
    assert (second.id, second.attempts, second.payload) == (first.id, 1, {"run_id": run, "priority": "eager"})
    assert process(conn, first, ctx) == "skipped"  # stale attempt number reused after hand-off
    assert process(conn, second, ctx) == "done"
    assert calls == ["test.put", "again"]


@pytest.mark.parametrize("kind", ["transform.job", "transform.dedicated.test"])
def test_long_lease_and_recovery(conn, ctx, monkeypatch, kind):
    monkeypatch.setattr(queue, "TRANSFORM_LEASE", 1.5)
    def blocked(step, paths, root, out, ctx, timeout):
        with psycopg.connect(ctx.settings.database_url, autocommit=True) as observer:
            initial, = observer.execute("SELECT locked_at FROM jobs").fetchone()
            wait_until(lambda: observer.execute("SELECT locked_at > %s FROM jobs", (initial,)).fetchone()[0])
        ctx.stopping.set()
        return {}

    op = {"id": "test.wait", "timeout_seconds": 5, "outputs": []}
    monkeypatch.setitem(manifest.providers(ctx.settings), "test",
                        {"manifest": {"operations": [op]}, "digest": "v", "execute": blocked})
    run = enqueue_kind(conn, [step({"test": "v"}, "test.wait", [], {})], kind)
    outcome, job = run_next(conn, ctx, (kind,))
    assert outcome == "stopped"
    assert queue.reap_transforms(conn, (kind,)) == 0
    successor = queue.claim(conn, "pytest", (kind,))
    assert successor and successor.attempts == job.attempts
    assert process(conn, job, ctx) == "skipped"
    for attempt in (1, 2, 3):
        conn.execute("UPDATE jobs SET locked_at='epoch' WHERE id=%s", (job.id,))
        assert queue.reap_transforms(conn, (kind,)) == 1
        if attempt < 3:
            assert queue.claim(conn, "next", (kind,)).attempts == attempt + 1
    assert conn.execute("SELECT state,error FROM transform_runs WHERE id=%s", (run,)).fetchone() == (
        "failed", "worker lost")


@pytest.mark.parametrize("op,op_settings,kind", [
    ("probe", {}, "inline"), ("poster", {"at_seconds": .2, "max_px": 48, "format": "png"}, "inline"),
    ("transcode", {"container": "mp4", "max_height": 32, "video_codec": "h264", "audio_codec": "aac",
                   "fps": 4, "crf": 28}, "job"),
    ("transcode", {"container": "webm", "video_codec": "vp9", "audio_codec": "opus"}, "job"),
    ("transcode", {"video_codec": "hevc"}, "job"),
    ("transcode", {"container": "webm", "video_codec": "av1"}, "job"),
    ("audio", {"codec": "opus", "bitrate": 64}, "job"),
    ("audio", {"codec": "aac"}, "job"), ("audio", {"codec": "flac"}, "job"),
])
def test_media_operation(conn, ctx, providers, make_file, clip, tmp_path, op, op_settings, kind):
    operation = "ffmpeg." + op
    s = step(providers, operation, [source(make_file("clip.mov", clip.read_bytes()))], op_settings)
    ops = manifest.providers(ctx.settings)["ffmpeg"]["manifest"]["operations"]
    assert next(x["class"] for x in ops if x["id"] == operation) == kind
    run = enqueue_kind(conn, [s], "transform." + kind)
    # Observe committed percentage transitions, including the final publish.
    conn.execute("CREATE TEMP TABLE percents (p integer)")
    conn.execute("CREATE OR REPLACE FUNCTION pg_temp.record_percent() RETURNS trigger LANGUAGE plpgsql AS "
                 "$$ BEGIN INSERT INTO percents VALUES (NEW.percent); RETURN NEW; END $$")
    conn.execute("CREATE TRIGGER record_percent AFTER UPDATE OF percent ON transform_step_runs "
                 "FOR EACH ROW WHEN (NEW.percent IS DISTINCT FROM OLD.percent) "
                 "EXECUTE FUNCTION pg_temp.record_percent()")
    try:
        outcome, _ = run_next(conn, ctx, ("transform." + kind,))
        assert outcome == "done", conn.execute("SELECT error FROM transform_runs WHERE id=%s", (run,)).fetchone()
        reports = [p for p, in conn.execute("SELECT p FROM percents")]
    finally:
        conn.execute("DROP TRIGGER record_percent ON transform_step_runs")
    data = output(conn, ctx.storage, s)
    if op == "probe":
        meta = json.loads(data)
        assert {s["codec_type"] for s in meta["streams"]} == {"video", "audio"}
        assert float(meta["format"]["duration"]) == 1
        assert not reports
    elif op == "poster":
        assert Image.open(io.BytesIO(data)).size == (48, 32)
    else:
        assert reports == sorted(set(reports)) and len(reports) >= 2 and reports[-1] == 100
        dest = tmp_path / "media"
        dest.write_bytes(data)
        raw = subprocess.check_output(["ffprobe", "-v", "error", "-of", "json", "-show_streams", dest])
        streams = json.loads(raw)["streams"]
        if op == "audio":
            assert [s["codec_name"] for s in streams] == [op_settings["codec"]]
        else:
            default_audio = "opus" if op_settings.get("container") == "webm" else "aac"
            assert [s["codec_name"] for s in streams] == [
                op_settings["video_codec"], op_settings.get("audio_codec", default_audio)]
            if "max_height" in op_settings:
                assert (streams[0]["height"], streams[0]["r_frame_rate"]) == (32, "4/1")


@pytest.mark.parametrize("reference", ["concat", "file", "hls", "outside"])
def test_media_refuses_indirect_input(ctx, clip, tmp_path, reference):
    provider = manifest.providers(ctx.settings)["ffmpeg"]
    root = tmp_path / "inputs"
    root.mkdir()
    out = tmp_path / "output"
    out.mkdir()
    src = root / "clip"
    if reference == "hls":
        src.write_text(f"#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\n{clip.as_uri()}\n#EXT-X-ENDLIST\n")
    else:
        src = {"concat": "concat:" + str(clip), "file": clip.as_uri(), "outside": clip}[reference]
    with pytest.raises(ValueError):
        provider["execute"]({"op": "ffmpeg.probe", "settings": {}}, {"in": [src]}, root, out, ctx, 5)


def test_sigterm_job_step(conn, ctx, providers, make_file, clip, tmp_path):
    src = source(make_file("input.mp4", clip.read_bytes()))
    s = step(providers, "ffmpeg.audio", [src], {"codec": "flac"})
    probe = step(providers, "ffmpeg.probe", [src], {})
    run = enqueue_kind(conn, [probe, s], "transform.job")
    marker = tmp_path / "encoding"
    exe = tmp_path / "ffmpeg"
    # Keep version discovery real; hold only the encode until SIGTERM.
    system_ffmpeg = shutil.which("ffmpeg")
    exe.write_text(f'#!/bin/sh\nif [ "$1" = "-version" ]; then exec "{system_ffmpeg}" "$@"; fi\n'
                   f'echo $$ > "{marker}"\nexec sleep 120\n')
    exe.chmod(0o755)
    env = {**os.environ, "PATH": str(tmp_path) + os.pathsep + os.environ["PATH"],
           "DRIVE_DATABASE_URL": ctx.settings.database_url, "DRIVE_S3_BUCKET": ctx.storage.bucket,
           "DRIVE_WORKER_METRICS_PORT": "", "DRIVE_WORKER_PROVIDERS": "",
           "DRIVE_WORKER_INLINE_CONCURRENCY": "2", "DRIVE_WORKER_TRANSFORM_CONCURRENCY": "2"}
    # Snapshot the genuine media binaries before swapping in the blocking encode.
    bootstrap = ("import os; from drive_worker.transforms.ffmpeg import digest; "
                 f"os.environ['PATH'] = {os.environ['PATH']!r}; digest(); "
                 f"os.environ['PATH'] = {env['PATH']!r}; from drive_worker.main import main; main()")
    worker = subprocess.Popen([sys.executable, "-c", bootstrap], env=env)
    try:
        wait_until(marker.exists, timeout=120)  # a fresh worker process: startup checks + the probe step
        worker.send_signal(signal.SIGTERM)
        assert worker.wait(timeout=10) == 0
        with pytest.raises(ProcessLookupError):
            os.kill(int(marker.read_text()), 0)
    finally:
        if worker.poll() is None:
            worker.kill()
            worker.wait()
    assert conn.execute("SELECT status FROM jobs WHERE payload->>'run_id'=%s", (run,)).fetchone() == ("queued",)
    assert conn.execute("SELECT state,worker FROM transform_runs WHERE id=%s", (run,)).fetchone() == ("queued", None)
    assert not conn.execute("SELECT 1 FROM transform_results WHERE key=%s", (s["key"],)).fetchone()
    history = "SELECT started_at,finished_at,bytes_in,bytes_out FROM transform_step_runs WHERE run_id=%s AND step_id=%s"
    original = conn.execute(history, (run, probe["id"])).fetchone()
    assert original[2] == clip.stat().st_size
    outcome, recovered = run_next(conn, ctx, ("transform.job",))
    assert outcome == "done" and recovered.attempts == 1
    assert conn.execute(history, (run, probe["id"])).fetchone() == original
    assert output(conn, ctx.storage, s).startswith(b"fLaC")


def test_probe_listing_object(conn, ctx, monkeypatch):
    def produce(step, paths, root, out, ctx, timeout):
        listing = out / "pages.json"
        listing.write_bytes(b'["thumb.png","pages/2.png"]')
        return {"list": [(listing, "application/json")]}

    op = {"id": "test.list", "timeout_seconds": 5, "outputs": [{"name": "list", "set": False}]}
    monkeypatch.setitem(manifest.providers(ctx.settings), "test",
                        {"manifest": {"operations": [op]}, "digest": "v", "execute": produce})
    s = step({"test": "v"}, "test.list", [], {})
    s["probe_port"] = "list"
    enqueue(conn, [s])
    assert run_next(conn, ctx, ("transform.inline",))[0] == "done"
    entries, = conn.execute("SELECT outputs FROM transform_results WHERE key=%s", (s["key"],)).fetchone()
    assert conn.execute("SELECT probe_names FROM transform_results WHERE key=%s", (s["key"],)).fetchone() == (
        {"list": ["thumb.png", "pages/2.png"]},)
    entry, = entries
    assert (entry["name"], entry["mime"]) == ("list", "application/json")
    key, = conn.execute("SELECT object_key FROM transform_objects WHERE sha256=%s", (entry["sha256"],)).fetchone()
    assert json.loads(ctx.storage.get_bytes(key, entry["size"])) == ["thumb.png", "pages/2.png"]

    # A failed legacy blob read invalidates its result but leaves the hash registered.
    ctx.storage.client.remove_object(ctx.storage.bucket, key)
    conn.execute("DELETE FROM transform_results WHERE key=%s", (s["key"],))
    enqueue(conn, [s])
    assert run_next(conn, ctx, ("transform.inline",))[0] == "done"
    assert json.loads(ctx.storage.get_bytes(key, entry["size"])) == ["thumb.png", "pages/2.png"]


def test_live_percent(conn, ctx, monkeypatch):
    with psycopg.connect(ctx.settings.database_url, autocommit=True) as observer:
        observer.execute("LISTEN drive_transform_progress")

        def produce(step, paths, root, out, ctx, timeout):
            ctx.report_percent(65)
            ctx.report_percent(40)
            ctx.report_percent(65)
            assert observer.execute("SELECT state,percent FROM transform_step_runs WHERE run_id=%s",
                                    (run,)).fetchone() == ("running", 65)
            notices = list(observer.notifies(timeout=.2))
            assert [(n.channel, n.payload) for n in notices] == [("drive_transform_progress", run)] * 2
            return {}

        op = {"id": "test.measure", "timeout_seconds": 5, "outputs": []}
        monkeypatch.setitem(manifest.providers(ctx.settings), "test",
                            {"manifest": {"operations": [op]}, "digest": "v", "execute": produce})
        s = step({"test": "v"}, "test.measure", [], {})
        run = enqueue_kind(conn, [s], "transform.job")
        assert run_next(conn, ctx, ("transform.job",))[0] == "done"
        assert observer.execute("SELECT state,percent FROM transform_step_runs WHERE run_id=%s",
                                (run,)).fetchone() == ("done", 100)


def test_ffprobe_child_limits_and_timeout(ctx, clip, tmp_path, monkeypatch):
    provider = manifest.providers(ctx.settings)["ffmpeg"]
    src = tmp_path / "staged"
    src.write_bytes(clip.read_bytes())
    marker = tmp_path / "limited"
    exe = tmp_path / "ffprobe"
    exe.write_text(f"#!{sys.executable}\nimport os, resource, time\n"
                   "assert 'DRIVE_DATABASE_URL' not in os.environ and 'AWS_SECRET_ACCESS_KEY' not in os.environ\n"
                   "assert resource.getrlimit(resource.RLIMIT_CPU)[0] in range(1, 60)\n"
                   f"assert resource.getrlimit(resource.RLIMIT_FSIZE)[0] == {ctx.settings.max_fetch_bytes}\n"
                   f"open({str(marker)!r}, 'w').write(str(os.getpid()))\ntime.sleep(60)\n")
    exe.chmod(0o755)
    monkeypatch.setenv("PATH", str(tmp_path) + os.pathsep + os.environ["PATH"])
    monkeypatch.setenv("AWS_SECRET_ACCESS_KEY", "test-sentinel")
    with pytest.raises(ValueError, match="timed out"):
        provider["execute"]({"op": "ffmpeg.probe", "settings": {}}, {"in": [src]}, tmp_path, tmp_path, ctx, 2)
    with pytest.raises(ProcessLookupError):
        os.kill(int(marker.read_text()), 0)


@pytest.mark.parametrize("op,options", [("transcode", {"container": "webm"}), ("audio", {"codec": "opus"})])
def test_deterministic_muxing(conn, ctx, providers, make_file, clip, op, options):
    inputs = [source(make_file("source.mp4", clip.read_bytes()))]
    outputs = []
    for _ in range(2):
        s = step(providers, "ffmpeg." + op, inputs, options)
        enqueue_kind(conn, [s], "transform.job")
        assert run_next(conn, ctx, ("transform.job",))[0] == "done"
        outputs.append(output(conn, ctx.storage, s))
    assert outputs[0] == outputs[1]


def test_worker_heartbeat(conn, ctx, monkeypatch):
    assert manifest.REFRESH_SECONDS == 30
    monkeypatch.setattr(manifest, "REFRESH_SECONDS", .05)
    runner = Runner(ctx.settings, ctx, ())
    runner.start()
    try:
        assert runner.registered.wait(30)
        started, = conn.execute("UPDATE transform_workers SET seen_at='epoch' WHERE id=%s RETURNING started_at",
                                (ctx.settings.worker_id,)).fetchone()
        wait_until(lambda: conn.execute("SELECT started_at=%s AND seen_at >= now()-interval '2 minutes' "
                                        "FROM transform_workers WHERE id=%s",
                                        (started, ctx.settings.worker_id)).fetchone() == (True,))
    finally:
        runner.shutdown(5)


@pytest.mark.parametrize("budget", [True, 0, -1, 20.5, 121, "20", None, 1, 120])
def test_manifest_budget(settings, monkeypatch, caplog, budget):
    config = dataclasses.replace(settings, providers=("ffmpeg",))
    provider = {"digest": "test", "manifest": {"inline_budget_seconds": budget, "operations": []}}
    monkeypatch.setattr(manifest, "_ffmpeg", lambda _: provider)
    manifest.providers.cache_clear()
    try:
        registered = manifest.providers(config)
        if type(budget) is int and 1 <= budget <= 120:
            assert "ffmpeg" in registered
        else:
            assert not registered
            assert "ffmpeg" in caplog.text and "inline_budget_seconds" in caplog.text
    finally:
        manifest.providers.cache_clear()


@pytest.mark.parametrize("interval,ext,count", [(.3, "png", 4), (3600, "jpg", 1), (.1, "jpg", 10)])
def test_probed_frames(conn, ctx, providers, make_file, clip, interval, ext, count):
    inputs = [source(make_file("video.mp4", clip.read_bytes()))]
    options = {"every_seconds": interval, "format": ext}
    listing = step(providers, "ffmpeg.frame_list", inputs, options)
    frames = step(providers, "ffmpeg.frames", inputs, {**options, "max_px": 48})
    for s, kind in [(listing, "transform.inline"), (frames, "transform.job")]:
        run = enqueue_kind(conn, [s], kind)
        assert run_next(conn, ctx, (kind,))[0] == "done", conn.execute(
            "SELECT error FROM transform_runs WHERE id=%s", (run,)).fetchone()

    def members(s):
        return [(name, ctx.storage.get_bytes(key, size)) for name, key, size in conn.execute(
            "SELECT e->>'name',o.object_key,o.size FROM transform_results r, jsonb_array_elements(r.outputs) e "
            "JOIN transform_objects o ON o.sha256=e->>'sha256' WHERE r.key=%s ORDER BY 1", (s["key"],))]

    (port, data), = members(listing)
    names = [f"frame_{i:06d}.{ext}" for i in range(1, count + 1)]
    assert port == "list" and json.loads(data) == names
    encoded = members(frames)
    assert [n for n, _ in encoded] == ["frames/" + n for n in names]
    assert all(Image.open(io.BytesIO(data)).size == (48, 32) for _, data in encoded)


def test_cpu_limit_for_multithreaded_encode(tmp_path):
    # Inspect the actual kernel limit in the wrapper, then exec a short real encode.
    wrapper = tmp_path / "encoder"
    report = tmp_path / "limit"
    wrapper.write_text(f"#!{sys.executable}\nimport os, resource, sys\n"
                       f"open({str(report)!r}, 'w').write(str(resource.getrlimit(resource.RLIMIT_CPU)[0]))\n"
                       "os.execvp('ffmpeg', ['ffmpeg', *sys.argv[1:]])\n")
    wrapper.chmod(0o755)
    subprocess.run([sys.executable, "-m", "drive_worker.transforms.ffmpeg", "2.25", "10000000", str(wrapper),
                    "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=24", "-t", "0.5",
                    "-threads", "4", "-c:v", "libx265", "-x265-params", "pools=2", "-f", "null", "-"],
                   check=True, capture_output=True, timeout=10)
    assert int(report.read_text()) == 39


def test_stdout_eof_waits(ctx, tmp_path, monkeypatch):
    reads = 0
    read = os.read

    def counted(fd, size):
        nonlocal reads
        reads += 1
        return read(fd, size)

    monkeypatch.setattr(ffmpeg.os, "read", counted)
    ffmpeg._run([sys.executable, "-c", "import os,time; os.close(1); time.sleep(.4)"],
                tmp_path, time.monotonic() + 5, ctx, lambda _: None)
    assert reads < 10


def test_ffmpeg_library_digest(tmp_path, monkeypatch):
    lib = tmp_path / "libx265.so"
    lib.write_bytes(b"build A")
    monkeypatch.setattr(ffmpeg, "_shared_libraries", lambda _: {lib})
    ffmpeg.digest.cache_clear()
    try:
        first = ffmpeg.digest()
        lib.write_bytes(b"build B")
        assert ffmpeg.digest() == first
        ffmpeg.digest.cache_clear()
        assert ffmpeg.digest() != first
    finally:
        ffmpeg.digest.cache_clear()


@pytest.mark.parametrize("lost_ack", [False, True])
def test_interrupted_upload_keeps_orphan(conn, ctx, monkeypatch, lost_ack):
    put = ctx.storage.client.put_object

    def interrupt_after_put(*args, **kwargs):
        put(*args, **kwargs)
        if lost_ack:
            raise OSError("lost PUT acknowledgement")
        with psycopg.connect(ctx.settings.database_url) as observer:
            observer.execute("SELECT id FROM jobs FOR UPDATE NOWAIT")
            observer.execute("SELECT id FROM transform_runs WHERE id=%s FOR UPDATE NOWAIT", (run,))
            observer.execute("UPDATE transform_runs SET state='cancelled' WHERE id=%s", (run,))

    def produce(step, paths, root, out, ctx, timeout):
        path = out / "data"
        path.write_bytes(data)
        return {"out": [(path, "text/plain")]}

    monkeypatch.setattr(ctx.storage.client, "put_object", interrupt_after_put)
    op = {"id": "test.upload", "timeout_seconds": 2, "outputs": [{"name": "out", "set": False}]}
    monkeypatch.setitem(manifest.providers(ctx.settings), "test",
                        {"manifest": {"operations": [op]}, "digest": "v", "execute": produce})
    data = b"lost ack" if lost_ack else b"upload then cancel"
    s = step({"test": "v"}, "test.upload", [], {})
    run = enqueue_kind(conn, [s], "transform.job")
    assert run_next(conn, ctx, ("transform.job",))[0] == ("failed" if lost_ack else "skipped")
    assert not conn.execute("SELECT 1 FROM transform_results WHERE key=%s", (s["key"],)).fetchone()
    table = "transform_object_deletes" if lost_ack else "transform_objects"
    key, = conn.execute(f"SELECT object_key FROM {table} WHERE sha256=%s", (hashlib.sha256(data).hexdigest(),)).fetchone()
    assert ctx.storage.get_bytes(key, len(data)) == data


def test_dedicated_reaper_and_mixed_plan(conn, ctx, clip, make_file, monkeypatch):
    monkeypatch.delenv("DRIVE_WORKER_TRANSFORM_CONCURRENCY", raising=False)
    assert type(ctx.settings).from_env().transform_concurrency == 0  # off unless a Deployment turns it on
    ctx.settings = dataclasses.replace(ctx.settings, providers=("ffmpeg", "magick"),
                                       dedicated_providers=("ffmpeg", "missing"))
    registry = manifest.providers(ctx.settings)
    digests = {p: entry["digest"] for p, entry in registry.items()}
    # Encode a frame set on the dedicated pod, then consume one member with magick.
    frames = step(digests, "ffmpeg.frames", [source(make_file("clip.mp4", clip.read_bytes()))], {})
    downstream = step(digests, "magick.convert", [{"port": "in", "name": "first.jpg", "step_key": frames["key"],
                                                  "output": "frames/frame_000001.jpg"}], {"format": "png"})
    kind = "transform.dedicated.ffmpeg"
    run = enqueue_kind(conn, [frames, downstream], kind)
    expired = add_job(conn, "transform.dedicated.magick", {}, status="running", locked_at="epoch", attempts=1)
    runner = Runner(ctx.settings, ctx)
    runner.start()
    try:
        wait_until(lambda: conn.execute("SELECT state IN ('done','failed') FROM transform_runs WHERE id=%s",
                                        (run,)).fetchone()[0])
        assert Image.open(io.BytesIO(output(conn, ctx.storage, downstream))).format == "PNG"
        assert runner.transform_kinds == (kind,)
        assert conn.execute("SELECT status FROM jobs WHERE id=%s", (expired,)).fetchone() == ("running",)
    finally:
        runner.shutdown(5)


def test_frame_limit_and_invalid_duration():
    assert ffmpeg._frame_count("10000.001", .1) == 10000
    assert ffmpeg._frame_count("0.300000", .1) == 3
    for duration in (None, "N/A", "NaN", "-1", "0"):
        with pytest.raises(ValueError, match="duration"):
            ffmpeg._frame_count(duration, 1)


def test_library_resolution_linux(tmp_path, monkeypatch):
    library = tmp_path / "encoder.so"
    library.touch()
    monkeypatch.setattr(ffmpeg.sys, "platform", "linux")
    monkeypatch.setattr(ffmpeg, "_tool_lines", lambda *_: ["linux-vdso.so.1 (0x7)", f"lib => {library} (0xabc)"])
    assert ffmpeg._shared_libraries(tmp_path / "ffmpeg") == {library}
    monkeypatch.setattr(ffmpeg, "_tool_lines", lambda *_: ["libmissing.so => not found"])
    with pytest.raises(ValueError, match="libmissing.so"):
        ffmpeg._shared_libraries(tmp_path / "ffmpeg")


def test_library_resolution_mac_inherited_rpath(tmp_path, monkeypatch):
    binary = tmp_path / "ffmpeg"
    codec = tmp_path / "libavcodec.dylib"
    enc = tmp_path / "libx265.dylib"
    for path in (binary, codec, enc):
        path.touch()
    deps = {binary: [str(codec)], codec: ["@rpath/libx265.dylib"], enc: []}

    def otool(tool, flag, path):
        assert tool == "otool"
        if flag == "-l":
            return ["cmd LC_RPATH", "path @executable_path (offset 12)"] if path == binary else []
        names = ([] if path == binary else ["@rpath/install-name.dylib"]) + deps[path]
        return [f"{path}:"] + [f"  {name} (compatibility version 1.0.0)" for name in names]

    monkeypatch.setattr(ffmpeg, "_tool_lines", otool)
    assert ffmpeg._mac_libraries(binary) == {codec, enc}
