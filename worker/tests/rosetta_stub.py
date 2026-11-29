"""A stand-in rosetta host child that answers materialExport in the shapes of
rosetta d24d71a.

Run as ``python rosetta_stub.py <config.json> <memory MiB> [capabilities]`` in
place of ``python -m drive_worker.transforms.rosetta``: it serves the same line
protocol through ``rosetta._serve`` with a fake host. The config file plays
the component:

- ``ops``: the operations its capabilities advertise (``materialExport.revit``…),
- ``index``: the task index its directories are numbered by (``NN-materialExport``),
- ``listOnlyFile``: whether a listOnly entry still carries ``file`` (default true),
- ``capabilities``: ``crash``, ``garbage`` or ``hang`` for a capabilities call
  that cannot answer, for the first ``capabilitiesFailures`` calls (default
  all); each call is counted in ``<config>.capabilities``.

A source with a line ``# scenario: {...}`` gets that scenario:

- ``write``: {name: text} written under ``directory`` (default the numbered one),
- ``files``: the report.files entries (default: each written name with its
  bytes and sha256), ``list``: report.files as bare paths instead,
- ``error``: a rosetta.error.v1 record; ``trap``: raise as a trap would
  (deadline, memory cap); ``sleep``: seconds before answering;
- ``symlink``: {name: target} written as symbolic links, ``hardlink``:
  {name: other written name} as hard links.

Without one the stub emulates rosetta 519ec66 on a usd-toolbox material
package (a usdz, or a usda with its textures/ beside it; see
test_material_component.package): no ``olsyn_manifestJson`` is
``operation.unsupported`` (missing required input `customLayerData`), a
texture tier not in the package is ``operation.unsupported`` (missing
required input `textures/<sha>.<ext>`), several materials are
``request.invalid``; target revit writes base_color.jpg, glossiness.png /
bump.png / cutout.png when roughness / normal-height-or-bump / opacity are
textured, and revit-material.json; target preview writes preview.jpg,
swatch.jpg and preview-material.json; target maps (rosetta 278eab3, only
when ``ops`` has ``materialExport.maps``) writes each textured slot's
highest tier, the package's own bytes, as ``<role>.<ext>`` (base_color,
roughness, normal, height, opacity, in that order), then maps.json, and
ignores maxPx.

Every request is appended to ``<config>.log`` with the store's memory cap,
the timeout and the staged input tree, for the tests to inspect.
"""

import hashlib
import json
import os
import re
import time
import zipfile
from pathlib import Path

from drive_worker.transforms import rosetta

# The revit files beside base_color.jpg, by the manifest inputs that, when
# textured, produce them.
SLOTS = (("glossiness.png", ("specular_roughness",)), ("bump.png", ("normal", "height", "bump")),
         ("cutout.png", ("opacity",)))
NOT_A_PACKAGE = "materialExport reads usd-toolbox material packages (usdz or usda with olsyn_manifestJson): "


def entry(name, data):
    return {"path": name, "bytes": len(data), "sha256": hashlib.sha256(data).hexdigest()}


def report_name(target):
    """The JSON file a target writes beside its images (and the entry's file)."""
    return "maps.json" if target == "maps" else f"{target}-material.json"


class FakeRosetta:
    def __init__(self, path, memory_bytes):
        self.config_path = Path(path)
        self.memory_bytes = memory_bytes
        self.config = json.loads(self.config_path.read_text())

    def close(self):
        pass

    def capabilities(self, fmt=None):
        if fmt == "usda":  # once per capabilities call
            log = Path(str(self.config_path) + ".capabilities")
            calls = len(log.read_text().splitlines()) if log.exists() else 0
            with log.open("a") as f:
                f.write("asked\n")
            failure = self.config.get("capabilities")
            if failure and calls < self.config.get("capabilitiesFailures", 1 << 30):
                if failure == "hang":
                    time.sleep(3600)
                if failure == "garbage":
                    print("not json", flush=True)
                    os._exit(0)
                raise RuntimeError("component crashed")
        return {"schema": "rosetta.capabilities.v1", "formats": [{"available": True, "backend": "stub", "format": fmt,
                "operations": {op: {"state": "partial", "reason": "stub"} for op in self.config["ops"]}}]}

    def _fail(self, code, message):
        return {"schema": "rosetta.derive.v1", "outputs": [{"task": rosetta.MATERIAL_OP, "ok": False, "error": {
            "schema": "rosetta.error.v1", "code": code, "message": message}}]}

    def derive_file(self, source_path, request, out_dir, timeout_s=None, input_root=None):
        root = Path(input_root)
        if os.path.commonpath([source_path, root]) != str(root):
            raise ValueError("source outside input root")
        staged = sorted(p.relative_to(root).as_posix() for p in root.rglob("*") if p.is_file())
        with open(str(self.config_path) + ".log", "a") as log:
            log.write(json.dumps({"request": request, "memory_bytes": self.memory_bytes, "timeout": timeout_s,
                                  "source": Path(source_path).relative_to(root).as_posix(), "staged": staged}) + "\n")
        task, = request["tasks"]
        req = task["request"]
        if f"{task['op']}.{req.get('target')}" not in self.config["ops"]:
            return self._fail("operation.unsupported", f"no {task['op']} for target {req.get('target')!r}")
        source = Path(source_path)
        text = "" if zipfile.is_zipfile(source) else source.read_text(errors="replace")
        match = re.search(r"^# scenario: (.*)$", text, re.M)
        directory = f"{self.config.get('index', 0):02d}-materialExport"
        if match:
            scenario = json.loads(match.group(1))
            time.sleep(scenario.get("sleep", 0))
            if "trap" in scenario:
                raise RuntimeError(scenario["trap"])  # what RosettaTrap carries: the store's error
            if "error" in scenario:
                return self._fail(scenario["error"]["code"], scenario["error"]["message"])
            directory = scenario.get("directory", directory)
            write = {name: data.encode() for name, data in scenario.get("write", {}).items()}
            files = scenario.get("files") or [entry(n, d) for n, d in write.items()]
            if "list" in scenario:
                files = [{"path": n} for n in scenario["list"]]
        else:
            failure, write = self._emulate(source, req)
            if failure:
                return self._fail(*failure)
            files = [entry(n, d) if not n.endswith(".json") else {"path": n} for n, d in write.items()]
            scenario = {}
        json_name = report_name(req["target"])
        report = {"schema": f"rosetta.{req['target']}-material.v1", "target": req["target"], "files": files}
        result = {"task": task["op"], "ok": True, "directory": directory, "mime": "application/json"}
        if req.get("listOnly"):
            report["listOnly"] = True
            result["bytes"] = 0
            if self.config.get("listOnlyFile", True):
                result["file"] = f"{directory}/{json_name}"
        else:
            if req["target"] != "maps":  # maps ignores maxPx and does not report it
                report["maxPx"] = req["maxPx"]
            base = Path(out_dir, directory if isinstance(directory, str) else "")
            # A real component sees only its /out preopen: never write outside it.
            if isinstance(directory, str) and base.resolve().is_relative_to(Path(out_dir).resolve()):
                for name, data in write.items():
                    (base / name).parent.mkdir(parents=True, exist_ok=True)
                    (base / name).write_bytes(data)
                for name, target in scenario.get("symlink", {}).items():
                    base.mkdir(parents=True, exist_ok=True)
                    os.symlink(target, base / name)
                for name, target in scenario.get("hardlink", {}).items():
                    (base / name).unlink(missing_ok=True)
                    os.link(base / target, base / name)
            result["file"] = f"{directory}/{json_name}"
            result["bytes"] = len(write.get(json_name, b""))
        result["report"] = report
        return {"schema": "rosetta.derive.v1", "outputs": [result]}

    def _emulate(self, source, req):
        """rosetta 519ec66's rules for a usd-toolbox package (usdz, or usda with
        its textures/ beside it)."""
        if zipfile.is_zipfile(source):
            with zipfile.ZipFile(source) as z:
                present = set(z.namelist())
                text = z.read(next(n for n in z.namelist() if n.endswith(".usda"))).decode()

            def read(name):
                with zipfile.ZipFile(source) as z:
                    return z.read(name)
        else:
            text = source.read_text()
            present = {p.relative_to(source.parent).as_posix() for p in source.parent.rglob("*") if p.is_file()}

            def read(name):
                return (source.parent / name).read_bytes()
        found = re.search(r'string olsyn_manifestJson = "((?:[^"\\]|\\.)*)"', text)
        if not found:
            return ("operation.unsupported", NOT_A_PACKAGE + "missing required input `customLayerData`"), None
        materials = json.loads(json.loads('"' + found.group(1) + '"'))["materials"]
        textured, maps = [], {}
        for material in materials:
            for section in ("surface", "geometry"):
                for key, value in material[section].items():
                    if value and value.get("kind") == "texture":
                        textured.append(key)
                        tiers = value["texture"]["tiers"].values()
                        for tier in tiers:
                            path = f"textures/{tier['hash']}.{tier['extension']}"
                            if path not in present:
                                return ("operation.unsupported", NOT_A_PACKAGE + f"missing required input `{path}`"), None
                        top = max(tiers, key=lambda t: t["width"] * t["height"])
                        maps[f"{value['texture']['role']}.{top['extension']}"] = (
                            f"textures/{top['hash']}.{top['extension']}")
        if not materials:
            return ("material.package", "the package has no material"), None
        if len(materials) > 1:
            return ("request.invalid", "the package holds several materials; name one with `material`"), None
        if req["target"] == "maps":
            write = {name: read(path) for name, path in maps.items()}
            write["maps.json"] = json.dumps({"target": "maps", "files": sorted(write)}).encode()
            return None, write
        size = req["maxPx"]
        if req["target"] == "preview":
            names = {"preview.jpg": min(size, 1024), "swatch.jpg": size}
        else:
            names = {"base_color.jpg": size}
            for name, keys in SLOTS:
                if any(k in textured for k in keys):
                    names[name] = size
        write = {n: f"{n} {px}".encode() for n, px in names.items()}
        write[f"{req['target']}-material.json"] = json.dumps({"target": req["target"], "maxPx": size}).encode()
        return None, write


if __name__ == "__main__":
    rosetta._serve(FakeRosetta)
