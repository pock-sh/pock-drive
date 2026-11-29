"""Local capabilities, snapshotted once for planning and execution on this worker."""

import hashlib
import json
import logging
import math
import subprocess
import threading
import time
from functools import lru_cache, partial
from pathlib import Path

from psycopg.types.json import Jsonb

from ..preview import rosetta_component
from . import ffmpeg, magick, process_memory_mb, rosetta

log = logging.getLogger(__name__)
REFRESH_SECONDS = 30
# rosetta.material_export and rosetta.material_files: their own provider, so
# a material recipe or target change never changes a rosetta.convert key.
MATERIAL_PROVIDER = "rosetta-material"
MATERIAL_ATTEMPTS = 3
MATERIAL_BACKOFF = 2.0


def _operation(name, kind, props, required, timeout, memory, deps=False):
    inputs = [{"name": "in", "kind": kind, "set": False}]
    if deps:
        inputs.append({"name": "deps", "kind": "any", "set": True})
    return {"id": name, "inputs": inputs, "outputs": [{"name": "out", "kind": kind, "set": False}],
            "settings": {"type": "object", "properties": props, "required": required},
            "class": "inline", "timeout_seconds": timeout, "memory_mb": memory, "deterministic": True}


def _sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def _magick(settings):
    image = {"format": {"type": "string", "enum": list(magick.FORMATS)},
             "quality": {"type": "integer", "minimum": 1, "maximum": 100, "default": 85}}
    resize = {**image, "max_px": {"type": "integer", "minimum": 16, "maximum": 8192}}

    def channels(op):
        values = magick.CHANNELS[op]
        return {**resize, "channel": {"type": "string", "enum": list(values), "default": values[0]}}

    try:
        digest = magick.digest()
        magick.check_reads(settings.tmp_dir)
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        log.error("magick transform provider unavailable: %s", exc)
    else:
        memory = process_memory_mb(settings, magick.MEMORY_MB)
        ops = [_operation("magick.resize", "image", resize, ["format", "max_px"], magick.TIMEOUT, memory),
               _operation("magick.convert", "image", image, ["format"], magick.TIMEOUT, memory),
               # max_px is optional here: without it the size is kept.
               _operation("magick.negate", "image", channels("magick.negate"), ["format"], magick.TIMEOUT, memory),
               _operation("magick.grayscale", "image", channels("magick.grayscale"), ["format"], magick.TIMEOUT,
                          memory)]
        return {"digest": _with_operations(digest, ops), "manifest": {"operations": ops}, "execute": magick.execute}


def _with_operations(digest, ops):
    """digest folded with the operations' ids, ports and settings schemas, so
    two workers that offer different operations never share a digest (and
    one's heartbeat cannot rewrite the other's manifest under it). Limits
    (timeout, memory, class) are per-deployment settings and stay out."""
    shape = [{k: op[k] for k in ("id", "inputs", "outputs", "settings")} for op in ops]
    return hashlib.sha256(digest.encode() + b"\0" + json.dumps(shape, sort_keys=True).encode()).hexdigest()


def _rosetta(settings):
    path = Path(settings.rosetta_wasm)
    if path.is_file():
        # A native .cwasm alone cannot identify the portable wasm that produced it.
        if path.suffix == ".cwasm":
            proof = path.with_suffix(".sha256")
            try:
                hashes = proof.read_text(encoding="ascii").split()
            except (OSError, UnicodeError):
                hashes = []
            if len(hashes) != 2 or hashes[1] != _sha(path) or not rosetta.is_sha256(hashes[0]):
                log.warning(rosetta.MISSING_HASH)
                return None
            component_hash = hashes[0]
        else:
            component_hash = _sha(path)
        op = _operation("rosetta.convert", "any", {"target": {"type": "string", "enum": ["glb", "usdz"]}},
                        ["target"], max(1, math.ceil(settings.model_timeout)), settings.model_memory_mb, deps=True)
        component = rosetta_component(settings)
        # component and component_hash are for the rosetta-material provider;
        # only digest and manifest are registered.
        return {"digest": rosetta.digest(component_hash), "manifest": {"operations": [op]},
                "execute": partial(rosetta.execute, component), "component": component,
                "component_hash": component_hash}


def _ask_material(settings, base):
    """The rosetta-material provider for the advertised targets, or None when
    the component answered without one. Raises CapabilitiesUnknown."""
    component = base["component"]
    targets = rosetta.material_targets(rosetta.capabilities(component, settings))
    if not targets:
        return None
    timeout = max(1, math.ceil(settings.model_timeout))
    return {"digest": rosetta.material_digest(base["component_hash"], targets),
            "manifest": {"operations": _material_operations(timeout, settings.model_memory_mb, targets)},
            "execute": partial(rosetta.execute, component, targets=targets)}


class _Material:
    """rosetta-material for one Settings: unknown until the component answers.

    Asked in a background thread, never on the heartbeat path: up to
    MATERIAL_ATTEMPTS tries MATERIAL_BACKOFF seconds apart (doubling), then
    every REFRESH_SECONDS until it answers. While unknown the provider is
    absent from providers(): nothing is registered for it from this worker,
    and its steps here fail with `provider unavailable` (not remembered).
    """

    def __init__(self, settings, base):
        self.settings, self.base = settings, base
        self.answered = threading.Event()  # answered (with or without targets)
        self.tried = threading.Event()  # the first attempt finished, either way
        self.stopped = threading.Event()
        self.provider = None
        self.joined = False  # added to providers()'s dict (by providers())
        self.thread = threading.Thread(target=self._resolve, name="rosetta-material-capabilities", daemon=True)
        self.thread.start()

    def _resolve(self):
        delay, attempt = MATERIAL_BACKOFF, 0
        while not self.stopped.is_set():
            attempt += 1
            started = time.monotonic()
            try:
                self.provider = _ask_material(self.settings, self.base)
            except Exception as exc:
                # CapabilitiesUnknown, or a bug here: either way the answer
                # is unknown, so keep asking rather than let the thread die.
                if not isinstance(exc, rosetta.CapabilitiesUnknown):
                    log.exception("rosetta-material capabilities check failed unexpectedly")
                if attempt < MATERIAL_ATTEMPTS:
                    log.warning("rosetta capabilities unavailable (attempt %d): %s", attempt, exc)
                    wait, delay = delay, delay * 2
                else:
                    if attempt == MATERIAL_ATTEMPTS:
                        log.error("rosetta-material NOT registered: could not ask the rosetta component for its "
                                  "capabilities after %d attempts (%s); retrying every %s s", attempt, exc,
                                  REFRESH_SECONDS)
                    wait = REFRESH_SECONDS
                self.tried.set()
                self.stopped.wait(wait)
                continue
            seconds = time.monotonic() - started
            if self.provider:
                ops = self.provider["manifest"]["operations"][0]["settings"]["properties"]["target"]["enum"]
                log.info("rosetta-material registered for targets %s (capabilities in %.1f s)", ",".join(ops), seconds)
            else:
                log.info("rosetta component has no %s target: rosetta-material not registered (%.1f s)",
                         rosetta.MATERIAL_OP, seconds)
            self.answered.set()
            self.tried.set()
            return

    def stop(self):
        self.stopped.set()


_materials = {}
_materials_lock = threading.Lock()


def _material(settings, base, wait):
    with _materials_lock:
        state = _materials.get(settings)
        if state is None or state.base is not base:
            if state is not None:
                state.stop()
            state = _materials[settings] = _Material(settings, base)
    if wait:
        state.tried.wait(wait)
    return state


def _material_operations(timeout, memory, targets):
    target = {"type": "string", "enum": list(targets), "default": targets[0]}
    inputs = [{"name": "in", "kind": "usd", "set": False}, {"name": "deps", "kind": "any", "set": True}]

    def op(name, output, props):
        return {"id": name, "inputs": inputs, "outputs": [output],
                "settings": {"type": "object", "properties": props, "required": []},
                "class": "inline", "timeout_seconds": timeout, "memory_mb": memory, "deterministic": True}

    size = {"type": "integer", "minimum": 64, "maximum": rosetta.MATERIAL_MAX_PX, "default": 512}
    return [op("rosetta.material_export", {"name": "files", "kind": "any", "set": True},
               {"target": target, "max_px": size}),
            # The names material_export will write, for a probed listing.
            op("rosetta.material_files", {"name": "list", "kind": "json", "set": False}, {"target": target})]


def _ffmpeg(settings):
    try:
        digest = ffmpeg.digest()
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        log.warning("ffmpeg transform provider unavailable: %s", exc)
        return None
    memory = process_memory_mb(settings, ffmpeg.MEMORY_MB)
    return {"digest": digest, "manifest": {"operations": ffmpeg.operations(settings.media_timeout, memory)},
            "execute": ffmpeg.execute}


def providers(settings, wait=None):
    """This worker's providers: one dict per Settings, the same object on
    every call. rosetta-material joins it once the component has answered
    with a target (wait: seconds to wait for its first attempt). Callers that
    iterate take a snapshot (dict(...)): the entry can appear between calls."""
    available = _base(settings)
    base = available.get("rosetta")
    if base and (not settings.providers or "rosetta" in settings.providers or MATERIAL_PROVIDER in settings.providers):
        state = _material(settings, base, wait)
        if state.answered.is_set() and not state.joined:
            # Once: a test (or anything else) may replace the entry afterwards.
            with _materials_lock:
                if not state.joined:
                    state.joined = True
                    if state.provider:
                        available[MATERIAL_PROVIDER] = state.provider
    return available


def _clear():
    _base.cache_clear()
    with _materials_lock:
        for state in _materials.values():
            state.stop()
        _materials.clear()
    _claimed.clear()
    _conflicts.clear()


providers.cache_clear = _clear


@lru_cache(maxsize=4)
def _base(settings):
    available = {}
    for name, discover in (("magick", _magick), ("rosetta", _rosetta), ("ffmpeg", _ffmpeg)):
        if not settings.providers or name in settings.providers:
            if provider := discover(settings):
                doc = provider["manifest"]
                budget = doc.get("inline_budget_seconds", 20)
                if type(budget) is not int or not 1 <= budget <= 120:
                    log.error("%s provider rejected: inline_budget_seconds must be an integer from 1 to 120", name)
                    continue
                if name in settings.dedicated_providers:
                    for op in doc["operations"]:
                        if op["class"] != "inline":
                            op["class"] = "dedicated"
                available[name] = provider
    return available


# (worker id, provider id, digest) this process has made its claim for, won
# or lost; and the conflicts it has logged.
_claimed = set()
_conflicts = set()


def register(conn, settings, *, heartbeat=False, started_at=None, kinds=()):
    """Upsert this worker's provider rows and its transform_workers row.

    Who owns a provider row (docs/transforms-worker-contract.md, "Provider
    manifests"), among workers running this code: the same digest, or a row
    unseen for 5 minutes, is always refreshed. Otherwise only a claim may
    replace it, and a claim loses to another live worker (seen within 2
    minutes) that started later and advertises the row's digest: the newest
    worker incarnation wins. A claim is a startup or reconnect registration
    (heartbeat=False), or a heartbeat's first registration of a (worker,
    provider, digest) this process has not tried before, such as
    rosetta-material appearing after startup. Once tried, won or lost, plain
    heartbeats only refresh a row that already holds this digest.

    A worker on older code (main before rosetta-material) also refreshes on
    a heartbeat only when its digest matches or the row is unseen for 5
    minutes; only its startup or reconnect registration writes
    unconditionally. So during a rollout the new worker's startup claim
    normally wins and keeps the row. Only an old worker that reconnects
    while both run writes its old digest back; the row then sits on it until
    about 5 minutes after the last old worker stops, and a new worker's
    heartbeat then takes it.
    """
    available = dict(providers(settings))
    with conn.transaction():
        for name, provider in available.items():
            mine = (settings.worker_id, name, provider["digest"])
            claim = not heartbeat or mine not in _claimed
            _claimed.add(mine)
            condition = "transform_providers.digest=excluded.digest OR transform_providers.seen_at < now()-interval '5 minutes'"
            args = [name, provider["digest"], Jsonb(provider["manifest"])]
            if claim:
                condition += (" OR NOT EXISTS (SELECT FROM transform_workers w WHERE w.id<>%s"
                              " AND w.seen_at>=now()-interval '2 minutes' AND w.started_at>coalesce(%s::timestamptz,now())"
                              " AND w.providers->>%s=transform_providers.digest)")
                args += [settings.worker_id, started_at, name]
            won = conn.execute(
                "INSERT INTO transform_providers (id,digest,manifest) VALUES (%s,%s,%s) "
                "ON CONFLICT (id) DO UPDATE SET digest=excluded.digest,manifest=excluded.manifest,seen_at=now() "
                f"WHERE {condition} RETURNING digest", args).fetchone()
            if won:
                _conflicts.discard(mine)
            elif mine not in _conflicts:
                _conflicts.add(mine)
                registered = conn.execute("SELECT digest FROM transform_providers WHERE id=%s", (name,)).fetchone()
                log.warning("provider %s: not registered from this worker; a newer worker registered digest %s "
                            "(this worker has %s and refuses those steps with `provider digest changed`)",
                            name, registered and registered[0][:12], provider["digest"][:12])

        if started_at is not None:
            slots = {kind: settings.inline_concurrency if kind == "transform.inline" else settings.transform_concurrency - 1
                     for kind in kinds}
            digests = {name: provider["digest"] for name, provider in available.items()}
            conn.execute(
                "INSERT INTO transform_workers (id,kinds,providers,started_at,eager_slots) VALUES (%s,%s,%s,%s,%s) "
                "ON CONFLICT (id) DO UPDATE SET kinds=excluded.kinds,eager_slots=excluded.eager_slots,providers=excluded.providers,"
                "started_at=excluded.started_at,seen_at=now()",
                (settings.worker_id, list(kinds), Jsonb(digests), started_at, Jsonb(slots)))
