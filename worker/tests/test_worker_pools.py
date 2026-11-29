"""Each worker pool can be turned off on its own (a separate Deployment runs
the transform pools), and provider memory caps follow the container."""

from __future__ import annotations

import ast
import dataclasses
import os
import sys
import time

import pytest
from PIL import Image

from conftest import needs
from drive_worker import queue
from drive_worker.config import Settings
from drive_worker.runner import Runner
from drive_worker.transforms import container_memory_mb, magick, process_memory_mb


@pytest.mark.parametrize("ordinary,inline,jobs", [(2, 0, 0), (0, 2, 2), (0, 2, 0), (0, 0, 2), (1, 1, 1)])
def test_pools_turn_off_independently(conn, ctx, settings, ordinary, inline, jobs):
    config = dataclasses.replace(settings, concurrency=ordinary, inline_concurrency=inline,
                                 transform_concurrency=jobs, providers=())
    runner = Runner(config, dataclasses.replace(ctx, settings=config), queue.WORKER_KINDS)
    runner.start()
    try:
        names = [t.name for t in runner.threads]
        assert sum(n.startswith("extract-") for n in names) == ordinary
        assert sum(n.startswith(queue.INLINE_KIND + "-") for n in names) == inline
        assert sum(n.startswith(queue.TRANSFORM_KIND + "-") for n in names) == jobs
        transforms = inline or jobs
        assert (f"{queue.INLINE_CHANNEL}-listener" in names) == bool(transforms)
        assert (f"{queue.JOB_CHANNEL}-listener" in names) == bool(ordinary)
        if transforms:
            assert runner.registered.wait(10)
            kinds, = conn.execute("SELECT kinds FROM transform_workers WHERE id=%s", (config.worker_id,)).fetchone()
            assert set(kinds) == ({queue.INLINE_KIND} if inline else set()) | ({queue.TRANSFORM_KIND} if jobs else set())
        else:
            time.sleep(0.5)
            # No transform pool: no provider discovery, no registration.
            assert conn.execute("SELECT count(*) FROM transform_workers").fetchone() == (0,)
    finally:
        runner.shutdown(grace=10)
        conn.execute("DELETE FROM transform_workers")
        conn.execute("DELETE FROM transform_providers")


def test_pool_sizes_from_env(monkeypatch):
    for name, value in (("DRIVE_DATABASE_URL", "postgres://x"), ("DRIVE_S3_ENDPOINT", "http://x"),
                        ("DRIVE_S3_BUCKET", "b"), ("DRIVE_S3_ACCESS_KEY", "a"), ("DRIVE_S3_SECRET_KEY", "s"),
                        ("DRIVE_WORKER_CONCURRENCY", "0"), ("DRIVE_WORKER_INLINE_CONCURRENCY", "0"),
                        ("DRIVE_WORKER_TRANSFORM_CONCURRENCY", "3"), ("DRIVE_WORKER_TRANSFORM_MEMORY_MB", "1500")):
        monkeypatch.setenv(name, value)
    s = Settings.from_env()
    assert (s.concurrency, s.inline_concurrency, s.transform_concurrency, s.transform_memory_mb) == (0, 0, 3, 1500)


def test_provider_memory_follows_the_container(settings, tmp_path):
    s = dataclasses.replace(settings, inline_concurrency=2, transform_concurrency=2, transform_memory_mb=0)
    # A 6 GiB pod, four transform slots: (6144 - 1024) / 4 each.
    assert process_memory_mb(s, magick.MEMORY_MB, limit_mb=6144) == 1280
    assert process_memory_mb(s, 2048, limit_mb=6144) == 1280
    assert process_memory_mb(s, 2048, limit_mb=64 * 1024) == 2048  # never above the provider's own figure
    assert process_memory_mb(s, magick.MEMORY_MB, limit_mb=2048) == 768  # floor
    assert process_memory_mb(dataclasses.replace(s, transform_memory_mb=1000), magick.MEMORY_MB, limit_mb=6144) == 1000
    v2, v1 = tmp_path / "v2", tmp_path / "v1"
    v2.write_text("max\n")
    v1.write_text(str(6 << 30))
    assert container_memory_mb((str(v2),)) is None
    assert container_memory_mb((str(tmp_path / "missing"), str(v1))) == 6144
    assert container_memory_mb((str(tmp_path / "missing"),)) is None


def test_magick_smaller_cap_lowers_cache_limits(tmp_path, monkeypatch):
    src = tmp_path / "source"
    src.touch()
    binary = tmp_path / "magick"
    binary.write_text(f"#!{sys.executable}\nimport resource, sys\n"
                      "from pathlib import Path\n"
                      "if sys.argv[1] == 'identify': print('1 1'); sys.exit(0)\n"
                      "Path(sys.argv[-1]).write_text(str((sys.argv[1:], resource.getrlimit(resource.RLIMIT_AS)[0])))\n")
    binary.chmod(0o755)
    monkeypatch.setenv("PATH", f"{tmp_path}:{os.environ['PATH']}")
    out, _ = magick.convert("magick.convert", {"format": "png"}, src, tmp_path, 5, memory_mb=1280)
    argv, address = ast.literal_eval(out.read_text())
    assert argv[:4] == ["-limit", "memory", "240MiB", "-limit"] and argv[4:6] == ["map", "480MiB"]
    if sys.platform == "linux":
        assert address == 1280 << 20
    (tmp_path / "image").unlink()
    out, _ = magick.convert("magick.convert", {"format": "png"}, src, tmp_path, 5)
    argv, _ = ast.literal_eval(out.read_text())
    assert "-limit" not in argv  # the full cap keeps policy.xml's limits


@needs("magick")
def test_big_image_converts_under_a_small_cap(tmp_path):
    """An 8K 16-bit RGBA image (512 MiB of pixels) still converts with a
    1 GiB cap: the pixel cache spills to disk instead of failing."""
    from test_transforms import rgba16_png

    src = tmp_path / "source.png"
    rgba16_png(src, 8192, 8192, 8192)
    image, _ = magick.convert("magick.resize", {"max_px": 2048, "format": "jpg"}, src, tmp_path, magick.TIMEOUT,
                              memory_mb=1024)
    with Image.open(image) as im:
        assert im.size == (2048, 2048)
