"""Entry point: ``drive-worker`` (uv run drive-worker)."""

from __future__ import annotations

import logging
import signal
import threading

from . import log as logsetup
from . import metrics
from .config import Settings
from .embedder import Embedder
from .jobs import Context
from .runner import Runner
from .storage import Storage

log = logging.getLogger("drive_worker")


def build_context(settings: Settings) -> tuple[Context, tuple[str, ...]]:
    storage = Storage(settings)
    make_embedder = None
    # media and transcribe handle a missing embedder or transcriber themselves.
    kinds: tuple[str, ...] = ("extract", "pages", "media", "transcribe", "checksum")
    if settings.embed_url:
        def make_embedder() -> Embedder:
            return Embedder(
                settings.embed_url,
                settings.embed_key,
                timeout=settings.embed_timeout,
                dims=settings.embed_dims,
            )

        kinds = (*kinds, "embed")
    else:
        log.warning("DRIVE_EMBED_URL not set: embed jobs stay queued (keyword search only)")
    return Context(settings=settings, storage=storage, make_embedder=make_embedder), kinds


def main() -> None:
    settings = Settings.from_env()
    logsetup.setup(settings.log_level)
    if settings.metrics_port:
        metrics.serve(settings.metrics_port)
        log.info("metrics listening", extra={"port": settings.metrics_port})

    ctx, kinds = build_context(settings)
    try:
        ctx.storage.ensure_bucket()
    except Exception as exc:  # the API creates it too; don't refuse to start
        log.warning("could not check bucket", extra={"error_type": type(exc).__name__, "error": str(exc)[:300]})

    runner = Runner(settings, ctx, kinds)
    done = threading.Event()

    def on_signal(signum, _frame):
        log.info("signal received; draining", extra={"signal": signal.Signals(signum).name})
        done.set()

    signal.signal(signal.SIGTERM, on_signal)
    signal.signal(signal.SIGINT, on_signal)
    runner.start()
    while not done.wait(1.0):
        pass
    runner.shutdown(grace=60.0)


if __name__ == "__main__":
    main()
