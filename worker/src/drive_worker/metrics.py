"""Prometheus metrics. Labels are low-cardinality enums only: never paths,
file names, node/version ids or user ids."""

from __future__ import annotations

from prometheus_client import Counter, Gauge, Histogram, start_http_server

JOBS = Counter(
    "drive_worker_jobs_total",
    "Jobs finished by this worker, by kind and outcome (done, skipped, retry, deferred, failed).",
    ["kind", "outcome"],
)
JOB_SECONDS = Histogram(
    "drive_worker_job_duration_seconds",
    "Wall time per job attempt.",
    ["kind", "outcome"],
    buckets=(0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 900),
)
BYTES_READ = Counter(
    "drive_worker_bytes_read_total", "Object bytes read from S3.", ["kind"]
)
CHUNKS_WRITTEN = Counter(
    "drive_worker_chunks_written_total", "Chunks written by extract jobs.", ["modality"]
)
EMBEDDINGS_WRITTEN = Counter(
    "drive_worker_embeddings_written_total", "Chunk embeddings written.", ["modality"]
)
EMBED_SKIPPED = Counter(
    "drive_worker_embed_skipped_total",
    "Chunks the embedder rejected (left without a vector).",
    ["modality"],
)
EMBED_SECONDS = Histogram(
    "drive_worker_embed_request_seconds",
    "Latency of one embedder HTTP request.",
    ["outcome"],
    buckets=(0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120),
)
THUMBNAILS = Counter(
    "drive_worker_thumbnails_total", "Thumbnails written.", ["source"]
)
QUEUE_DEPTH = Gauge(
    "drive_worker_queue_depth", "Queued jobs (any worker), sampled.", ["kind"]
)
EMBED_BACKLOG = Gauge(
    "drive_embed_backlog", "Chunks without an embedding, sampled."
)
INLINE_BUSY = Gauge("drive_worker_inline_busy", "Inline transform slots currently running a job.")
BUSY = Gauge("drive_worker_busy", "Job slots currently running a job.")


def serve(port: int) -> None:
    start_http_server(port)
