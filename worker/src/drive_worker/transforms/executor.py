"""Execute the ordered steps in a transform_runs.plan; keys are supplied by the API."""

import hashlib
import json
import logging
import os
import tempfile
import threading
import time
import uuid
from collections.abc import Callable
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path

import psycopg
from minio.error import S3Error
from psycopg.types.json import Jsonb

from .. import queue
from ..jobs import Context, load_version
from ..metrics import BYTES_READ
from ..storage import READ_CHUNK
from . import PermanentFailure, Stopped, check_stopping, fail_run, manifest

log = logging.getLogger(__name__)


class Superseded(Exception):
    """The job was reclaimed or the run cancelled while this worker was busy."""


class ProviderUnavailable(Exception):
    """This worker cannot run the provider version selected by the API."""


@dataclass(kw_only=True)
class StepContext(Context):
    report_percent: Callable[[int], None]


@contextmanager
def _lease(settings, job, stopping):
    # Most inline jobs never open the heartbeat connection. Long WASM calls or
    # blocked S3 transfers still need a heartbeat during the operation itself.
    finished = threading.Event()

    seconds = queue.INLINE_LEASE if job.kind == queue.INLINE_KIND else queue.TRANSFORM_LEASE

    def heartbeat():
        while not finished.wait(seconds / 3) and not stopping.is_set():
            try:
                with psycopg.connect(settings.database_url, connect_timeout=5) as conn:
                    updated = conn.execute("UPDATE jobs SET locked_at=now() WHERE id=%s AND attempts=%s "
                                           "AND kind=%s AND locked_by=%s AND status='running'",
                                           (job.id, job.attempts, job.kind, job.locked_by))
                    if not updated.rowcount:
                        return
            except psycopg.Error:
                log.warning("could not renew transform lease", extra={"job_id": job.id})

    thread = threading.Thread(target=heartbeat, daemon=True)
    thread.start()
    try:
        yield
    finally:
        finished.set()
        thread.join()


def _own(conn, job, run_id):
    # Serialize a checkpoint with lease reaping and API cancellation. Never let
    # a late result from an expired attempt overwrite its successor's state.
    owned = conn.execute("SELECT 1 FROM jobs WHERE id=%s AND attempts=%s AND kind=%s "
                         "AND locked_by=%s AND status='running' FOR UPDATE",
                         (job.id, job.attempts, job.kind, job.locked_by)).fetchone()
    if not owned:
        raise Superseded
    row = conn.execute("SELECT state FROM transform_runs WHERE id=%s FOR UPDATE", (run_id,)).fetchone()
    if not row or row[0] not in ("queued", "running"):
        raise Superseded


def _relative(name):
    if not isinstance(name, str) or "\\" in name or any(p in ("", ".", "..") for p in name.split("/")):
        raise ValueError("invalid staged input path")
    return Path(name)


def _input(conn, item):
    if "version_id" in item:
        row = load_version(conn, item["version_id"])
        if not row or row["status"] != "ready":
            raise ValueError("source version unavailable")
        if row["archived"]:
            raise ValueError("source is archived")
        return _relative(item["rel"]), row["object_key"], row["size"]
    row = conn.execute(
        "SELECT o.object_key,o.size FROM transform_results r CROSS JOIN jsonb_array_elements(r.outputs) e "
        "JOIN transform_objects o ON o.sha256=e->>'sha256' WHERE r.key=%s AND e->>'name'=%s",
        (item["step_key"], item["output"])).fetchone()
    if not row:
        raise ValueError("upstream output unavailable")
    return Path("_in") / _relative(item["port"]) / _relative(item["name"]), *row


def _stage(conn, storage, inputs, root, limit):
    paths = {}
    staged = {}
    total = 0
    for item in inputs:
        rel, key, size = _input(conn, item)
        path = root / rel
        paths.setdefault(item["port"], []).append(path)
        if rel in staged:
            if staged[rel] != key:
                raise ValueError("different objects at the same staged path")
            continue
        staged[rel] = key
        if total + size > limit:
            raise ValueError("transform inputs exceed byte limit")
        path.parent.mkdir(parents=True, exist_ok=True)
        with path.open("xb") as file:
            resp = storage.client.get_object(storage.bucket, key)
            try:
                for block in resp.stream(READ_CHUNK):
                    total += len(block)
                    if total > limit:
                        raise ValueError("transform inputs exceed byte limit")
                    file.write(block)
            finally:
                resp.close()
                resp.release_conn()
    return paths, total


def _upload(conn, storage, file, entry, *, refresh=False):
    sha, size, mime = entry["sha256"], entry["size"], entry["mime"]
    key = f"transforms/objects/{sha[:2]}/{sha[2:4]}/{sha}"
    while True:
        # Durable cleanup intent first. If PUT succeeds but the database or this
        # process dies before recording the object, housekeeping still has its key.
        with conn.transaction():
            conn.execute("SELECT pg_advisory_xact_lock(hashtextextended(%s,2))", (sha,))
            existing = conn.execute("SELECT object_key FROM transform_objects WHERE sha256=%s", (sha,)).fetchone()
            if existing:
                if refresh:
                    # A failed legacy probe read may mean its blob disappeared.
                    # Reuse healthy blobs shared by identical probe results.
                    try:
                        storage.client.stat_object(storage.bucket, existing[0])
                    except S3Error as exc:
                        if exc.code not in ("NoSuchKey", "NoSuchObject", "NotFound"):
                            raise
                        with file.open("rb") as stream:
                            storage.client.put_object(storage.bucket, existing[0], stream, size, content_type=mime)
                return
            conn.execute("INSERT INTO transform_object_deletes (sha256,object_key,next_attempt_at) "
                         "VALUES (%s,%s,now()+interval '1 hour') ON CONFLICT DO NOTHING", (sha, key))
        with conn.transaction():
            conn.execute("SELECT pg_advisory_xact_lock(hashtextextended(%s,2))", (sha,))
            if conn.execute("SELECT 1 FROM transform_objects WHERE sha256=%s", (sha,)).fetchone():
                return
            if not conn.execute("SELECT 1 FROM transform_object_deletes WHERE sha256=%s FOR UPDATE",
                                (sha,)).fetchone():
                continue  # A pending deletion just completed. Reserve again before PUT.
            with file.open("rb") as stream:
                storage.client.put_object(storage.bucket, key, stream, size, content_type=mime)
            # The insert trigger removes the delete intent in this transaction.
            conn.execute("INSERT INTO transform_objects (sha256,object_key,size,mime) VALUES (%s,%s,%s,%s)",
                         (sha, key, size, mime))
            return


def _outputs(ports, files, root):
    """Providers return a list of (file in the output directory, MIME type) per port."""
    outputs = []
    names = set()
    for port in ports:
        entries = files[port["name"]]
        if not port["set"] and len(entries) != 1:
            raise ValueError("expected one output file")
        for file, mime in sorted(entries):
            if not file.resolve().is_relative_to(root) or not file.is_file():
                raise ValueError("invalid transform output path")
            name = port["name"]
            if port["set"]:
                relative = file.relative_to(root).as_posix()
                _relative(relative)
                name = f"{name}/{relative}"
            if name in names:
                raise ValueError("duplicate transform output name")
            names.add(name)
            with file.open("rb") as stream:
                sha = hashlib.file_digest(stream, "sha256").hexdigest()
            outputs.append((file, {"name": name, "sha256": sha, "size": file.stat().st_size, "mime": mime}))
    return outputs


def _checkpoint(conn, run_id, step, state):
    conn.execute("INSERT INTO transform_step_runs (run_id,step_id,key,provider_id,digest,state,started_at) "
                 "VALUES (%s,%s,%s,%s,%s,%s,now()) ON CONFLICT (run_id,step_id) DO UPDATE "
                 "SET state=excluded.state,started_at=now(),finished_at=NULL,error=NULL,cache_hit=false",
                 (run_id, step["id"], step["key"], step["provider_id"], step["digest"], state))


def _step(conn, ctx, job, run_id, step):
    with conn.transaction():
        _own(conn, job, run_id)
        cached = conn.execute("SELECT 1 FROM transform_results WHERE key=%s", (step["key"],)).fetchone()
        if cached:
            completed = conn.execute(
                "INSERT INTO transform_step_runs (run_id,step_id,key,provider_id,digest,state,started_at,"
                "finished_at,bytes_in,bytes_out,cache_hit) VALUES (%s,%s,%s,%s,%s,'done',now(),now(),0,0,true) "
                "ON CONFLICT (run_id,step_id) DO UPDATE SET state='done',finished_at=now(),error=NULL,"
                "started_at=coalesce(transform_step_runs.started_at,now()),bytes_in=0,bytes_out=0,cache_hit=true,"
                "percent=CASE WHEN transform_step_runs.percent IS NOT NULL THEN 100 END "
                "WHERE transform_step_runs.state <> 'done' RETURNING percent",
                (run_id, step["id"], step["key"], step["provider_id"], step["digest"])).fetchone()
            if completed and completed[0] == 100:
                conn.execute("SELECT pg_notify('drive_transform_progress',%s)", (run_id,))
            return
        provider = manifest.providers(ctx.settings).get(step["provider_id"])
        if not provider:
            raise ProviderUnavailable("provider unavailable")
        if provider["digest"] != step["digest"]:
            raise ProviderUnavailable("provider digest changed")
        _checkpoint(conn, run_id, step, "running")
        conn.execute("SELECT pg_notify('drive_transform_progress',%s)", (run_id,))

    operation = next((op for op in provider["manifest"]["operations"] if op["id"] == step["op"]), None)
    if not operation:
        raise ValueError("unknown provider operation")
    with tempfile.TemporaryDirectory(dir=ctx.settings.tmp_dir, prefix="drive-transform-") as tmp:
        try:
            _work(conn, ctx, job, run_id, step, provider, operation, Path(tmp).resolve())
        except Exception as exc:
            try:
                exc.drive_step_dir = Path(tmp).resolve()  # for log_error: paths in its message
            except AttributeError:
                pass
            raise


def _work(conn, ctx, job, run_id, step, provider, operation, work):
    timeout = operation["timeout_seconds"]
    settings = ctx.settings
    root = work / "inputs"
    root.mkdir()
    model = step["provider_id"] == "rosetta"
    paths, n = _stage(conn, ctx.storage, step["inputs"], root,
                      settings.model_max_bytes if model else settings.max_fetch_bytes)
    BYTES_READ.labels(job.kind).inc(n)
    out = work / "output"
    out.mkdir()
    check_stopping(ctx.stopping)
    last_percent = -1

    def report(percent):
        nonlocal last_percent
        if type(percent) is not int or not 0 <= percent < 100:
            raise ValueError("in-progress percent must be an integer from 0 to 99")
        if percent <= last_percent:
            return
        with conn.transaction():
            check_stopping(ctx.stopping)
            _own(conn, job, run_id)
            updated = conn.execute(
                "UPDATE transform_step_runs SET percent=%s WHERE run_id=%s AND step_id=%s "
                "AND coalesce(percent,-1)<%s", (percent, run_id, step["id"], percent))
            if updated.rowcount:
                conn.execute("SELECT pg_notify('drive_transform_progress',%s)", (run_id,))
        last_percent = percent

    step_ctx = StepContext(settings=settings, storage=ctx.storage, make_embedder=ctx.make_embedder,
                           stopping=ctx.stopping, report_percent=report)
    files = provider["execute"](step, paths, root, out, step_ctx, timeout)
    outputs = _outputs(operation["outputs"], files, out)
    _publish(conn, ctx, job, run_id, step, outputs, n)


def _publish(conn, ctx, job, run_id, step, outputs, bytes_in):
    entries = [entry for _, entry in outputs]
    probe_names = {}
    port = step.get("probe_port")
    for path, entry in outputs:
        if port and entry["name"] == port:
            names = None
            if entry["size"] <= 64 << 20:
                try:
                    decoded = json.loads(path.read_text(encoding="utf-8"))
                    if (isinstance(decoded, list) and len(decoded) <= 10_000
                            and all(isinstance(n, str) and len(n.encode("utf-8")) <= 1024
                                    and "\x00" not in n for n in decoded)):
                        names = decoded
                except (ValueError, UnicodeError, RecursionError):
                    pass
            probe_names[port] = names
    hashes = {entry["sha256"] for entry in entries}
    written = sum(entry["size"] for entry in entries)
    missing = hashes
    while True:
        for path, entry in outputs:
            if entry["sha256"] in missing:
                check_stopping(ctx.stopping)
                _upload(conn, ctx.storage, path, entry, refresh=(port == entry["name"]))
        with conn.transaction():
            check_stopping(ctx.stopping)
            _own(conn, job, run_id)
            # Recheck under row locks: a slow upload might outlive the GC grace
            # period for an earlier member. Restore retired hashes outside the locks.
            present = conn.execute("SELECT sha256 FROM transform_objects WHERE sha256=ANY(%s) "
                                   "ORDER BY sha256 FOR UPDATE", (list(hashes),)).fetchall()
            missing = hashes.difference(sha for sha, in present)
            if missing:
                continue
            conn.execute("INSERT INTO transform_results (key,provider_id,digest,outputs,probe_names) VALUES (%s,%s,%s,%s,%s) "
                         "ON CONFLICT DO NOTHING", (step["key"], step["provider_id"], step["digest"], Jsonb(entries), Jsonb(probe_names)))
            percent, = conn.execute(
                "UPDATE transform_step_runs SET state='done',finished_at=now(),bytes_in=%s,bytes_out=%s,"
                "percent=CASE WHEN percent IS NOT NULL THEN 100 END WHERE run_id=%s AND step_id=%s RETURNING percent",
                (bytes_in, written, run_id, step["id"])).fetchone()
            if percent == 100:
                conn.execute("SELECT pg_notify('drive_transform_progress',%s)", (run_id,))
            conn.execute("DELETE FROM transform_failures WHERE key=%s", (step["key"],))
            return


def _requeue(conn, job, run_id, *, handoff=False):
    with conn.transaction():
        _own(conn, job, run_id)
        conn.execute("UPDATE jobs SET kind=%s,status='queued',attempts=attempts-1,locked_by=NULL,"
                     "locked_at=NULL,run_after=now() WHERE id=%s", (queue.TRANSFORM_KIND if handoff else job.kind, job.id))
        if handoff:
            conn.execute("UPDATE transform_runs SET class='job',handed_off_at=now() WHERE id=%s", (run_id,))
        conn.execute("UPDATE transform_runs SET state='queued',worker=NULL WHERE id=%s", (run_id,))
        conn.execute("UPDATE transform_step_runs SET state='queued' WHERE run_id=%s AND state='running'", (run_id,))
        conn.execute("SELECT pg_notify(%s,%s),pg_notify('drive_transform_progress',%s)",
                     (queue.INLINE_CHANNEL, run_id, run_id))


def _inline_budget(settings, steps):
    registry = manifest.providers(settings)
    return min((registry.get(s["provider_id"], {}).get("manifest", {}).get("inline_budget_seconds", 20)
                for s in steps), default=20)


LOG_ERROR_CHARS = 300


def log_error(error, step_dir=None):
    """The worker log's copy of a step failure: one line, at most
    LOG_ERROR_CHARS, with paths under the step's temporary directory shown
    relative to it. Provider messages name staged inputs, and the log is read
    more widely than the run's own record (transform_step_runs.error, behind
    the drive's access checks), which keeps the full text."""
    text = error
    if step_dir is not None:
        for prefix in sorted({str(step_dir), os.path.realpath(step_dir)}, key=len, reverse=True):
            text = text.replace(prefix + os.sep, "").replace(prefix, ".")
    text = " ".join(text.split())
    return text if len(text) <= LOG_ERROR_CHARS else text[:LOG_ERROR_CHARS - 1] + "…"


def run(conn, job, ctx):
    try:
        run_id = str(uuid.UUID(job.payload["run_id"]))
    except (KeyError, TypeError, ValueError) as exc:
        raise queue.PermanentError("payload needs a valid run_id") from exc
    started = time.monotonic()
    step = None
    with _lease(ctx.settings, job, ctx.stopping):
        try:
            with conn.transaction():
                _own(conn, job, run_id)
                row = conn.execute("UPDATE transform_runs SET state='running',started_at=coalesce(started_at,now()),worker=%s "
                                   "WHERE id=%s AND state='queued' RETURNING plan",
                                   (ctx.settings.worker_id, run_id)).fetchone()
                if not row:
                    raise Superseded
            try:
                steps = row[0]["steps"]
                deadline = started + _inline_budget(ctx.settings, steps) if job.kind == queue.INLINE_KIND else None
                for index, step in enumerate(steps):
                    check_stopping(ctx.stopping)
                    if index and deadline is not None and time.monotonic() >= deadline:
                        _requeue(conn, job, run_id, handoff=True)
                        return "handed_off"
                    _step(conn, ctx, job, run_id, step)
                check_stopping(ctx.stopping)
            except (Superseded, Stopped, psycopg.OperationalError):
                raise
            except Exception as exc:
                with conn.transaction():
                    _own(conn, job, run_id)
                    check_stopping(ctx.stopping)
                    error = str(exc).replace("\x00", "")[-2000:]
                    fail_run(conn, job.id, run_id, step, error, remember=not isinstance(exc, ProviderUnavailable),
                             permanent=isinstance(exc, PermanentFailure))
                log.warning("transform failed", extra={
                    "job_id": job.id, "run_id": run_id, "step": step and step.get("id"),
                    "provider": step and step.get("provider_id"), "op": step and step.get("op"),
                    "error": log_error(error, getattr(exc, "drive_step_dir", None))})
                return "failed"
            with conn.transaction():
                _own(conn, job, run_id)
                check_stopping(ctx.stopping)
                conn.execute("UPDATE transform_runs SET state='done',finished_at=now() WHERE id=%s", (run_id,))
                queue.mark_done(conn, job)
                conn.execute("SELECT pg_notify('drive_transform_done',%s)", (run_id,))
        except Stopped:
            try:
                _requeue(conn, job, run_id)
            except Superseded:
                return "skipped"
            return "stopped"
        except Superseded:
            with conn.transaction():
                run_state = conn.execute("SELECT state FROM transform_runs WHERE id=%s", (run_id,)).fetchone()
                if not run_state:
                    queue.mark_done(conn, job)
                elif run_state[0] in ("done", "failed", "cancelled"):
                    queue.mark_done(conn, job)
                    if run_state[0] == "cancelled":
                        conn.execute("UPDATE transform_step_runs SET state='cancelled',finished_at=now() "
                                     "WHERE run_id=%s AND state IN ('queued','running')", (run_id,))
                    conn.execute("SELECT pg_notify('drive_transform_done',%s)", (run_id,))
            return "skipped"
    return "done"
