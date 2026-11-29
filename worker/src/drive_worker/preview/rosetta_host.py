"""Load the rosetta WASI component from Python with wasmtime-py.

This is the shape the drive's content worker needs (``pip install wasmtime``,
tested with wasmtime 50 on CPython 3.14). One ``Rosetta`` per worker process
compiles the component once; every call gets a fresh ``Store`` with a memory
cap and a wall-clock deadline, and no filesystem, network or environment.

    host = Rosetta("rosetta.wasm", memory_bytes=2 << 30, timeout_s=90)
    outputs = host.derive(data, {
        "open": {"name": "chair.rfa"},
        "tasks": [
            {"op": "metadata", "request": {"tier": "full"}},
            {"op": "thumbnail", "request": {}},
            {"op": "preview", "request": {}},
            {"op": "embeddingText", "request": {}},
        ],
    })
    for out in outputs:
        if out.ok: ...  # out.mime, out.data (bytes), out.report (dict)
        else: ...       # out.error (rosetta.error.v1 dict)

A trap (deadline, memory cap, or a Rust panic, which aborts on wasm32) raises
``RosettaTrap``; the store is discarded, the worker keeps running.

Vendored from Nano112/olsyn-rosetta hosts/python/rosetta_host.py at ab9f15d.
Drive change: a ``.cwasm`` path loads a component precompiled by
``precompile`` (done once at image build), since the worker's root
filesystem is read-only and every preview child would otherwise compile it.
"""

from __future__ import annotations

import json
import threading
from dataclasses import dataclass, field
from typing import Any, Optional

import wasmtime
import wasmtime.component as wc

INTERFACE = "olsyn:rosetta/engine@1.0.0"
EPOCH_TICK_S = 0.05


class RosettaError(Exception):
    """A structured rosetta.error.v1 failure."""

    def __init__(self, error: dict):
        super().__init__(f"{error.get('code')}: {error.get('message')}")
        self.error = error
        self.code = error.get("code")


class RosettaTrap(Exception):
    """The WASM call trapped (deadline, memory limit, or engine panic)."""


@dataclass
class Output:
    op: str
    ok: bool
    mime: Optional[str] = None
    data: bytes = b""
    report: dict = field(default_factory=dict)
    error: Optional[dict] = None


def _result(v: Any) -> tuple[bool, Any]:
    """wasmtime-py lifts `result<T, E>` as a tagged Variant('ok'|'err') when
    T and E are both records, else as the bare payload."""
    if isinstance(v, wc.Variant) and v.tag in ("ok", "err"):
        return v.tag == "ok", v.payload
    if isinstance(v, wc.Record) and hasattr(v, "code") and hasattr(v, "json"):
        return False, v
    return True, v


def _unwrap(v: Any) -> Any:
    ok, payload = _result(v)
    if not ok:
        raise RosettaError(json.loads(payload.json))
    return payload


def _engine(cache: bool = True) -> wasmtime.Engine:
    cfg = wasmtime.Config()
    cfg.epoch_interruption = True
    if cache:
        cfg.cache = True  # compiled-code cache: later processes start fast
    return wasmtime.Engine(cfg)


def precompile(wasm_path: str, cwasm_path: str) -> None:
    """Drive change: compile once into a ``.cwasm`` for ``Rosetta`` to load.
    Only valid for this wasmtime version and engine config."""
    component = wc.Component.from_file(_engine(cache=False), wasm_path)
    with open(cwasm_path, "wb") as fh:
        fh.write(component.serialize())


class Rosetta:
    def __init__(self, wasm_path: str, memory_bytes: int = 2 << 30, timeout_s: float = 90.0):
        precompiled = wasm_path.endswith(".cwasm")
        self.engine = _engine(cache=not precompiled)
        if precompiled:
            self.component = wc.Component.deserialize_file(self.engine, wasm_path)
        else:
            self.component = wc.Component.from_file(self.engine, wasm_path)
        self.linker = wc.Linker(self.engine)
        self.linker.add_wasip2()
        self.memory_bytes = memory_bytes
        self.timeout_s = timeout_s
        self._stop = threading.Event()
        self._ticker = threading.Thread(target=self._tick, daemon=True)
        self._ticker.start()

    def _tick(self) -> None:
        while not self._stop.wait(EPOCH_TICK_S):
            self.engine.increment_epoch()

    def close(self) -> None:
        self._stop.set()

    def _instance(self, timeout_s: Optional[float], preopens: tuple = ()):
        store = wasmtime.Store(self.engine)
        wasi = wasmtime.WasiConfig()  # no env, no args, no network
        for host_dir, guest_dir, writable in preopens:
            wasi.preopen_dir(host_dir, guest_dir, writable)
        store.set_wasi(wasi)
        store.set_limits(memory_size=self.memory_bytes)
        ticks = max(1, int((timeout_s or self.timeout_s) / EPOCH_TICK_S))
        store.set_epoch_deadline(ticks)
        inst = self.linker.instantiate(store, self.component)
        iface = inst.get_export_index(store, INTERFACE)
        return store, inst, iface

    def _call(self, name: str, *args: Any, timeout_s: Optional[float] = None, preopens: tuple = ()) -> Any:
        store, inst, iface = self._instance(timeout_s, preopens)
        f = inst.get_func(store, inst.get_export_index(store, name, iface))
        try:
            r = f(store, *args)
            f.post_return(store)
        except (wasmtime.WasmtimeError, wasmtime.Trap) as e:  # deadline, memory cap, panic
            raise RosettaTrap(str(e)) from e
        return _unwrap(r)

    def about(self) -> dict:
        return json.loads(self._call("about"))

    def detect(self, name: Optional[str], head: bytes) -> dict:
        return json.loads(self._call("detect", name, head[:4096]))

    def capabilities(self, fmt: Optional[str] = None) -> dict:
        return json.loads(self._call("capabilities", fmt))

    def derive(self, data: bytes, request: dict, timeout_s: Optional[float] = None) -> list[Output]:
        results = self._call("derive", data, json.dumps(request), timeout_s=timeout_s)
        outs = []
        for r in results:
            ok, o = _result(r.output)
            if not ok:
                outs.append(Output(op=r.op, ok=False, error=json.loads(o.json)))
            else:
                outs.append(Output(op=r.op, ok=True, mime=o.mime, data=bytes(o.bytes), report=json.loads(o.report)))
        return outs

    def derive_file(self, source_path: str, request: dict, out_dir: str, timeout_s: Optional[float] = None,
                    input_root: Optional[str] = None) -> dict:
        """The drive's path: the worker already has the file in /scratch.
        Only the staged input tree (by default the source directory) and writable output are
        visible to the component. Returns the rosetta.derive.v1 manifest with
        each output's host path in `path`."""
        import os

        src = os.path.abspath(source_path)
        root = os.path.abspath(input_root or os.path.dirname(src))
        if os.path.commonpath([src, root]) != root:
            raise ValueError("source outside input root")
        out = os.path.abspath(out_dir)
        os.makedirs(out, exist_ok=True)
        manifest = json.loads(
            self._call(
                "derive-file",
                "/in/" + os.path.relpath(src, root),
                json.dumps(request),
                "/out",
                timeout_s=timeout_s,
                preopens=((root, "/in", False), (out, "/out", True)),
            )
        )
        for o in manifest["outputs"]:
            if o.get("ok"):
                o["path"] = os.path.join(out, o["file"])
        return manifest

    def open(self, data: bytes, options: Optional[dict] = None, timeout_s: Optional[float] = None) -> "Document":
        store, inst, iface = self._instance(timeout_s)
        fn = lambda n: inst.get_func(store, inst.get_export_index(store, n, iface))  # noqa: E731
        open_fn = fn("[static]document.open")
        try:
            r = open_fn(store, data, json.dumps(options or {}))
            open_fn.post_return(store)
        except (wasmtime.WasmtimeError, wasmtime.Trap) as e:
            raise RosettaTrap(str(e)) from e
        handle = _unwrap(r)
        return Document(store, fn, handle)


class Document:
    """A retained document (the WIT `document` resource) in its own store."""

    def __init__(self, store, fn, handle):
        self._store, self._fn, self._h = store, fn, handle

    def _m(self, method: str, request: dict) -> Any:
        f = self._fn(f"[method]document.{method}")
        try:
            r = f(self._store, self._h, json.dumps(request))
            f.post_return(self._store)
        except (wasmtime.WasmtimeError, wasmtime.Trap) as e:
            raise RosettaTrap(str(e)) from e
        return _unwrap(r)

    def metadata(self, tier: str = "quick") -> dict:
        return json.loads(self._m("metadata", {"tier": tier}))

    def thumbnail(self, **request) -> tuple[bytes, dict]:
        b = self._m("thumbnail", request)
        return bytes(b.bytes), json.loads(b.report)

    def preview(self, **request) -> tuple[bytes, dict]:
        b = self._m("preview", request)
        return bytes(b.bytes), json.loads(b.report)

    def embedding_text(self, **request) -> dict:
        return json.loads(self._m("embedding-text", request))

    def convert(self, target: str) -> tuple[bytes, dict]:
        b = self._m("convert", {"target": target})
        return bytes(b.bytes), json.loads(b.report)
